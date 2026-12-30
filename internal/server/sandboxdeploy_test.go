package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/orbelle/shipelle/internal/azfake"
	"github.com/orbelle/shipelle/internal/sandboxes"
)

const (
	sandboxTOML = `version = 1
type = "sandbox"
name = "hello"
image = "shipelle-hello"
cpu = 8
memory = "16Gi"
secrets = ["greeting"]

[vars]
MODE = "dev"

[tags]
group = "shop"
`
	pullSelfJSON = `{"name":"shipelle","location":"westeurope","tags":{"ManagedBy":"terraform"},"identity":{"userAssignedIdentities":{"` + pullIdentity + `":{"clientId":"pull-client"}}},"properties":{"environmentId":"` + envID + `","configuration":{"registries":[{"server":"sharedregistry.azurecr.io","identity":"` + pullIdentity + `"}]}}}`
	groupPath    = azfake.GroupPath + "/sandboxGroups/workers/"
)

const modeRequired = `{"errors":{"AutoSuspendPolicy.Mode":["Mode is required when auto-suspend is enabled."]}}`

func suspendsWithoutMode(raw map[string]any) bool {
	lifecycle, _ := raw["lifecycle"].(map[string]any)
	suspend, _ := lifecycle["autoSuspendPolicy"].(map[string]any)
	return suspend["enabled"] == true && suspend["mode"] == nil
}

type fakeSandboxGroup struct {
	t       *testing.T
	mu      sync.Mutex
	srv     *httptest.Server
	items   map[string]map[string]any
	calls   []string
	bodies  map[string][]map[string]any
	image   []string
	state   []string
	refuse  map[string]int
	held    int
	n       int
	message string
	answer  string
	power   []string
	ran     string
	slow    time.Duration
	hold    map[string]chan struct{}
	listEnd bool
	open    map[string]bool
}

func newFakeSandboxGroup(t *testing.T) *fakeSandboxGroup {
	f := &fakeSandboxGroup{t: t, items: map[string]map[string]any{}, bodies: map[string][]map[string]any{}, image: []string{"Ready"}, state: []string{"Running"}, refuse: map[string]int{}, hold: map[string]chan struct{}{}, open: map[string]bool{}}
	f.srv = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.srv.Close)
	return f
}

func next(q *[]string) string {
	s := (*q)[0]
	if len(*q) > 1 {
		*q = (*q)[1:]
	}
	return s
}

func (f *fakeSandboxGroup) add(kind, id, app, revision, disk string) {
	it := map[string]any{"id": id, "labels": map[string]any{sandboxes.EnvLabel: "dev", sandboxes.AppLabel: app, sandboxes.RevisionLabel: revision}}
	if kind == "sandboxes" {
		it["state"] = "Running"
		it["disk"] = disk
		it["resources"] = map[string]any{"cpu": "4000m", "memory": "8192Mi", "disk": "81920Mi"}
		it["createdAt"] = "2026-12-27T09:22:02Z"
	} else {
		it["image"] = map[string]any{"base": "reg.example/" + app + "@sha256:" + revision}
	}
	f.items[kind+"/"+id] = it
}

func (f *fakeSandboxGroup) serve(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	p, ok := strings.CutPrefix(r.URL.Path, groupPath)
	if !ok || r.Header.Get("Authorization") != "Bearer sandbox-tok" {
		f.t.Errorf("%s %s with %q", r.Method, r.URL.Path, r.Header.Get("Authorization"))
	}
	f.calls = append(f.calls, r.Method+" "+p)
	kind, id, _ := strings.Cut(p, "/")
	var raw map[string]any
	_ = json.NewDecoder(r.Body).Decode(&raw)
	if status := f.refuse[r.Method+" "+kind]; status != 0 {
		w.WriteHeader(status)
		if f.answer != "" {
			_, _ = w.Write([]byte(f.answer))
			return
		}
		_, _ = fmt.Fprintf(w, `{"error":{"code":"Refused","message":%q}}`, f.message)
		return
	}
	id, action, _ := strings.Cut(id, "/")
	if box := f.items["sandboxes/"+id]; r.Method == "POST" && action != "" && box != nil {
		f.bodies[action] = append(f.bodies[action], raw)
		switch action {
		case "stop":
			box["state"], f.state = "Stopping", append([]string{}, f.power...)
			f.items["snapshots/snap-"+id] = map[string]any{"id": "snap-" + id, "sandboxId": id}
		case "resume":
			box["state"], f.state = "Creating", append([]string{}, f.power...)
		case "executeCommand":
			select {
			case <-time.After(f.slow):
			case <-r.Context().Done():
			}
			_, _ = w.Write([]byte(f.ran))
			return
		}
		_, _ = w.Write([]byte("{}"))
		return
	}
	switch {
	case r.Method == "GET" && id == "":
		list := []any{}
		for k, it := range f.items {
			if strings.HasPrefix(k, kind+"/") {
				list = append(list, it)
			}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"value": list})
	case r.Method == "POST" && kind == "sandboxes" && id == "" && suspendsWithoutMode(raw):
		w.WriteHeader(400)
		_, _ = w.Write([]byte(modeRequired))
	case r.Method == "POST" && id == "":
		f.n++
		f.bodies[kind] = append(f.bodies[kind], raw)
		id = fmt.Sprintf("%s-new%d", kind, f.n)
		it := map[string]any{"id": id, "labels": raw["labels"], "state": "Creating"}
		if src, ok := raw["sourcesRef"].(map[string]any); ok {
			it["disk"] = src["diskImage"].(map[string]any)["id"]
		}
		if hold := f.hold[kind]; hold != nil {
			if !f.listEnd {
				f.items[p+"/"+id] = it
			}
			f.open[p+"/"+id] = true
			f.mu.Unlock()
			<-hold
			f.mu.Lock()
			delete(f.open, p+"/"+id)
		}
		if f.hold[kind] == nil || f.listEnd {
			f.items[p+"/"+id] = it
		}
		w.WriteHeader(201)
		_ = json.NewEncoder(w).Encode(it)
	case f.items[p] == nil:
		w.WriteHeader(404)
	case r.Method == "GET":
		if kind == "diskimages" {
			state, msg := "Building", ""
			if !f.open[p] {
				state = next(&f.image)
			}
			if state == "Failed" {
				msg = "no such platform"
			}
			f.items[p]["status"] = map[string]any{"state": state, "errorMessage": msg}
		} else if !f.open[p] {
			f.items[p]["state"] = next(&f.state)
		}
		_ = json.NewEncoder(w).Encode(f.items[p])
	case r.Method == "DELETE":
		if kind == "diskimages" {
			for _, it := range f.items {
				if it["disk"] == id {
					f.t.Errorf("disk image %s is deleted before its sandbox", id)
				}
			}
			if f.held > 0 {
				f.held--
				w.WriteHeader(409)
				return
			}
		}
		delete(f.items, p)
		w.WriteHeader(204)
	}
}

func (f *fakeSandboxGroup) left() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for k := range f.items {
		out = append(out, k)
	}
	slices.Sort(out)
	return strings.Join(out, " ")
}

func (f *fakeSandboxGroup) writes() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for _, c := range f.calls {
		if !strings.HasPrefix(c, "GET ") {
			out = append(out, c)
		}
	}
	return out
}

func fastSandboxes(s *Server) {
	s.waits = copyOf(normalWaits)
	s.waits.sandboxStep, s.waits.sandboxEvery = time.Minute, 5*time.Millisecond
}

const (
	shortStep    = 300 * time.Millisecond
	shortTimeout = 3
)

func newSandboxDeployAPI(t *testing.T, opts ...func(*Server)) (*apiEnv, *azfake.Server, *fakeSandboxGroup) {
	f := newFakeSandboxGroup(t)
	acr := newFakeACR(t, "shipelle-hello:v1", "apps/hello:v1")
	e, az := newDeployAPI(t, "shipelle", append([]func(*Server){fastSandboxes, func(s *Server) {
		g, _ := sandboxes.ParseGroups("westeurope/workers")
		s.Sandboxes = NewSandboxes(Config{Env: "dev", Subscription: s.ARM.Scope.Subscription, ResourceGroup: s.ARM.Scope.ResourceGroup, SandboxGroups: g, SandboxURL: f.srv.URL}, staticTokens("sandbox-tok"), f.srv.Client())
		s.Images = acr.check()
	}}, opts...)...)
	az.ARM[appsPath+"shipelle"] = pullSelfJSON
	return e, az, f
}

func stepBody(config, revision string, seconds int) string {
	b, _ := json.Marshal(map[string]any{"config": config, "tag": "v1", "revision": revision, "timeoutSeconds": seconds})
	return string(b)
}

func deployHello(t *testing.T, e *apiEnv, body string) (int, map[string]any, string) {
	t.Helper()
	code, raw := e.call(t, "POST", "/v1/apps/hello/deploy", e.is.sign("k1", claims(nil)), body)
	var res map[string]any
	_ = json.Unmarshal([]byte(raw), &res)
	return code, res, raw
}

func noSecret(t *testing.T, e *apiEnv, f *fakeSandboxGroup, answers ...string) {
	t.Helper()
	for _, a := range append(answers, e.logs.String()) {
		if strings.Contains(a, "hi there") {
			t.Errorf("the value of a secret is in %s", a)
		}
	}
	for kind, bodies := range f.bodies {
		for _, b := range bodies {
			if raw, _ := json.Marshal(b["labels"]); strings.Contains(string(raw), "hi there") {
				t.Errorf("the value of a secret is in a label of %s: %s", kind, raw)
			}
		}
	}
}

func TestDeployRunsTheImageAsASandbox(t *testing.T) {
	t.Parallel()
	e, az, f := newSandboxDeployAPI(t)
	f.image, f.state = []string{"Building", "Ready"}, []string{"Creating", "Running"}
	code, res, raw := deployHello(t, e, deployBody(sandboxTOML, "v1"))
	rev, _ := res["revision"].(string)
	image := "sharedregistry.azurecr.io/shipelle-hello@" + newDigest
	if code != 200 || res["state"] != "done" || res["image"] != image || res["created"] != true || res["group"] != "workers" || res["sandbox"] != "sandboxes-new2" || !strings.HasPrefix(rev, "hello--d") {
		t.Fatalf("%d %s", code, raw)
	}
	src := f.bodies["diskimages"][0]["source"].(map[string]any)
	id := src["authentication"].(map[string]any)["identity"].(map[string]any)
	if src["kind"] != "registry" || src["imageUrl"] != image || id["type"] != "UserAssigned" || id["identityResourceId"] != pullIdentity {
		t.Errorf("the disk image's source: %v", src)
	}
	got, _ := json.Marshal(f.bodies["sandboxes"][0])
	want := `{"environment":{"GREETING":"hi there","MODE":"dev","OTHER":"not-declared"},` +
		`"identitySettings":[{"identity":"` + pullIdentity + `","lifecycle":"None"}],` +
		`"labels":{"group":"shop","shipelle-app":"hello","shipelle-env":"dev","shipelle-revision":"` + rev + `"},` +
		`"lifecycle":{"autoDeletePolicy":{"enabled":false},"autoSuspendPolicy":{"enabled":false}},` +
		`"resources":{"cpu":"8000m","memory":"16384Mi"},"sourcesRef":{"diskImage":{"id":"diskimages-new1","isPublic":false}}}`
	if string(got) != want {
		t.Errorf("the sandbox is asked for as\n%s, want\n%s", got, want)
	}
	if w := az.Writes(); len(w) != 0 {
		t.Errorf("container apps changed: %+v", w)
	}
	_, list := e.call(t, "GET", "/v1/apps", e.is.sign("k1", claims(nil)), "")
	noSecret(t, e, f, raw, list)
}

func TestAPushedImageRunsAsASandbox(t *testing.T) {
	t.Parallel()
	e, _, _ := newSandboxDeployAPI(t, func(s *Server) { s.Registry.Server = "sharedregistry.azurecr.io" })
	code, res, raw := deployHello(t, e, `{"source":"shipelle",`+deployBody(sandboxTOML, "v1")[1:])
	if code != 200 || res["image"] != "sharedregistry.azurecr.io/apps/hello@"+newDigest {
		t.Fatalf("%d %s", code, raw)
	}
}

func TestASandboxIsSuspendedOnlyWhenTheFileAsks(t *testing.T) {
	t.Parallel()
	e, _, f := newSandboxDeployAPI(t)
	if code, _, raw := deployHello(t, e, deployBody(sandboxTOML+"\n[sandbox]\nsuspend_after = \"30m\"\n", "v1")); code != 200 {
		t.Fatalf("%d %s", code, raw)
	}
	got, _ := json.Marshal(f.bodies["sandboxes"][0]["lifecycle"])
	if string(got) != `{"autoDeletePolicy":{"enabled":false},"autoSuspendPolicy":{"enabled":true,"interval":1800,"mode":"Memory"}}` {
		t.Fatalf("%s", got)
	}
}

func TestTheNewSandboxRunsBeforeTheOldOneIsRemoved(t *testing.T) {
	t.Parallel()
	e, _, f := newSandboxDeployAPI(t)
	f.add("diskimages", "old-image", "hello", "hello--d0", "")
	f.add("sandboxes", "old-box", "hello", "hello--d0", "old-image")
	f.add("diskimages", "other-image", "other", "other--d0", "")
	f.add("sandboxes", "other-box", "other", "other--d0", "other-image")
	f.items["sandboxes/foreign"] = map[string]any{"id": "foreign", "state": "Running", "labels": map[string]any{"name": "hello"}}
	f.state, f.held = []string{"Creating", "Creating", "Running"}, 2
	code, res, raw := deployHello(t, e, deployBody(sandboxTOML, "v1"))
	if code != 200 || res["previous"] != "hello--d0" || res["created"] != false {
		t.Fatalf("%d %s", code, raw)
	}
	if got := f.left(); got != "diskimages/diskimages-new1 diskimages/other-image sandboxes/foreign sandboxes/other-box sandboxes/sandboxes-new2" {
		t.Errorf("left: %s", got)
	}
	running := 0
	for i, c := range f.calls {
		if c == "GET sandboxes/sandboxes-new2" {
			running = i
		}
	}
	if del := slices.Index(f.calls, "DELETE sandboxes/old-box"); running == 0 || del < running {
		t.Errorf("the old sandbox is removed before the new one runs: %v", f.calls)
	}
}

func TestASandboxThatDoesNotComeUpIsRemovedAndTheOldOneStays(t *testing.T) {
	t.Parallel()
	const old = "diskimages/old-image sandboxes/old-box"
	for name, c := range map[string]struct {
		set  func(*fakeSandboxGroup)
		want string
	}{
		"image fails":        {func(f *fakeSandboxGroup) { f.image = []string{"Building", "Failed"} }, "no such platform"},
		"image never ready":  {func(f *fakeSandboxGroup) { f.image = []string{"Building"} }, "not yet in time: its state is Building"},
		"sandbox stops":      {func(f *fakeSandboxGroup) { f.state = []string{"Creating", "Stopped"} }, "its state is Stopped"},
		"sandbox never runs": {func(f *fakeSandboxGroup) { f.state = []string{"Creating"} }, "its state is Creating"},
		"sandbox refused":    {func(f *fakeSandboxGroup) { f.refuse["POST sandboxes"] = 400 }, "400 Bad Request"},
		"image refused":      {func(f *fakeSandboxGroup) { f.refuse["POST diskimages"] = 403 }, "no access to "},
	} {
		t.Run(name, func(t *testing.T) {
			e, _, f := newSandboxDeployAPI(t)
			f.message = "environment GREETING=hi there is wrong"
			f.add("diskimages", "old-image", "hello", "hello--d0", "")
			f.add("sandboxes", "old-box", "hello", "hello--d0", "old-image")
			c.set(f)
			code, _, raw := deployHello(t, e, stepBody(sandboxTOML, "", shortTimeout))
			if code != 502 || !strings.Contains(raw, c.want) || !strings.Contains(raw, "is removed, and sandbox hello--d0 stays") {
				t.Errorf("%d %s", code, raw)
			}
			if f.left() != old {
				t.Errorf("left: %s", f.left())
			}
			noSecret(t, e, f, raw)
		})
	}
}

func TestALongBuildGoesOnInTheNextCall(t *testing.T) {
	t.Parallel()
	e, _, f := newSandboxDeployAPI(t)
	f.image, e.s.waits.sandboxStep = []string{"Building"}, shortStep
	code, first, raw := deployHello(t, e, stepBody(sandboxTOML, "", 600))
	rev, _ := first["revision"].(string)
	if code != 200 || first["state"] != "building" || rev == "" {
		t.Fatalf("%d %s", code, raw)
	}
	eventually(t, "the disk image is made", func() bool { return f.left() == "diskimages/diskimages-new1" })
	f.image, f.state = []string{"Ready"}, []string{"Creating"}
	if code, res, raw := deployHello(t, e, stepBody(sandboxTOML, rev, 600)); code != 200 || res["state"] != "building" {
		t.Fatalf("%d %s", code, raw)
	}
	f.state, e.s.waits.sandboxStep = []string{"Running"}, time.Minute
	code, res, raw := deployHello(t, e, stepBody(sandboxTOML, rev, 600))
	if code != 200 || res["state"] != "done" || res["revision"] != rev || len(f.bodies["diskimages"]) != 1 || len(f.bodies["sandboxes"]) != 1 {
		t.Fatalf("%d %s after %v", code, raw, f.writes())
	}
	if code, _, raw := deployHello(t, e, stepBody(sandboxTOML, "hello--dgone", 600)); code != 409 || !strings.Contains(raw, "no deploy hello--dgone") {
		t.Errorf("an unknown deploy: %d %s", code, raw)
	}
}

func TestADeployThatCannotGoOnLeavesNothing(t *testing.T) {
	t.Parallel()
	e, _, f := newSandboxDeployAPI(t)
	f.add("diskimages", "old-image", "hello", "hello--d0", "")
	f.add("sandboxes", "old-box", "hello", "hello--d0", "old-image")
	f.image, e.s.waits.sandboxStep = []string{"Building"}, shortStep
	_, first, _ := deployHello(t, e, stepBody(sandboxTOML, "", 600))
	eventually(t, "the disk image is made", func() bool { return strings.Contains(f.left(), "diskimages/diskimages-new1") })
	delete(e.fv.secrets, "hello--greeting")
	if code, _, raw := deployHello(t, e, stepBody(sandboxTOML, first["revision"].(string), 600)); code != 409 || !strings.Contains(raw, `"missing":["greeting"]`) {
		t.Errorf("%d %s", code, raw)
	}
	if f.left() != "diskimages/old-image sandboxes/old-box" {
		t.Errorf("left: %s", f.left())
	}
}

func TestADeployCallNeverRemovesASandboxThatCameUp(t *testing.T) {
	t.Parallel()
	noKey := strings.Replace(sandboxTOML, `"greeting"`, `"1key"`, 1)
	for name, c := range map[string]struct {
		config string
		set    func(*apiEnv, *azfake.Server, *fakeSandboxGroup)
		code   int
	}{
		"missing secret":   {sandboxTOML, func(e *apiEnv, _ *azfake.Server, _ *fakeSandboxGroup) { delete(e.fv.secrets, "hello--greeting") }, 409},
		"bad secret name":  {noKey, nil, 400},
		"no registry":      {sandboxTOML, func(_ *apiEnv, az *azfake.Server, _ *fakeSandboxGroup) { delete(az.ARM, appsPath+"shipelle") }, 502},
		"no sandbox list":  {sandboxTOML, func(_ *apiEnv, _ *azfake.Server, f *fakeSandboxGroup) { f.refuse["GET sandboxes"] = 500 }, 502},
		"no image list":    {sandboxTOML, func(_ *apiEnv, _ *azfake.Server, f *fakeSandboxGroup) { f.refuse["GET diskimages"] = 500 }, 502},
		"image fails":      {sandboxTOML, func(_ *apiEnv, _ *azfake.Server, f *fakeSandboxGroup) { f.image = []string{"Failed"} }, 502},
		"state in doubt":   {sandboxTOML, func(_ *apiEnv, _ *azfake.Server, f *fakeSandboxGroup) { f.state = []string{"Creating"} }, 502},
		"stops":            {sandboxTOML, func(_ *apiEnv, _ *azfake.Server, f *fakeSandboxGroup) { f.state = []string{"Stopped"} }, 502},
		"is stopped":       {noKey, func(_ *apiEnv, _ *azfake.Server, f *fakeSandboxGroup) { f.items["sandboxes/box"]["state"] = "Stopped" }, 400},
		"is idle":          {noKey, func(_ *apiEnv, _ *azfake.Server, f *fakeSandboxGroup) { f.items["sandboxes/box"]["state"] = "Idle" }, 400},
		"nothing is wrong": {sandboxTOML, nil, 200},
	} {
		t.Run(name, func(t *testing.T) {
			e, az, f := newSandboxDeployAPI(t)
			f.add("diskimages", "image", "hello", "hello--d0", "")
			f.add("sandboxes", "box", "hello", "hello--d0", "image")
			if c.set != nil {
				c.set(e, az, f)
			}
			if code, _, raw := deployHello(t, e, stepBody(c.config, "hello--d0", shortTimeout)); code != c.code {
				t.Errorf("%d %s, want %d", code, raw, c.code)
			}
			if w := f.writes(); len(w) != 0 {
				t.Errorf("changed: %v", w)
			}
		})
	}
}

func TestAnUnknownDeployRemovesNothing(t *testing.T) {
	t.Parallel()
	e, _, f := newSandboxDeployAPI(t)
	f.add("sandboxes", "box", "hello", "hello--d0", "image")
	code, _, raw := deployHello(t, e, stepBody(sandboxTOML, "hello--d0", 600))
	if code != 409 || !strings.Contains(raw, "no deploy hello--d0") || len(f.writes()) != 0 || strings.Contains(e.logs.String(), "is removed") {
		t.Errorf("%d %s, changed %v, logs %s", code, raw, f.writes(), e.logs.String())
	}
}

func TestANewSandboxThatStopsBetweenTwoCallsIsRemoved(t *testing.T) {
	t.Parallel()
	e, _, f := newSandboxDeployAPI(t)
	f.add("diskimages", "old-image", "hello", "hello--d0", "")
	f.add("sandboxes", "old-box", "hello", "hello--d0", "old-image")
	f.add("diskimages", "image", "hello", "hello--d1", "")
	f.add("sandboxes", "box", "hello", "hello--d1", "image")
	f.items["sandboxes/box"]["state"] = "Stopped"
	f.state = []string{"Stopped"}
	code, _, raw := deployHello(t, e, stepBody(sandboxTOML, "hello--d1", 600))
	if code != 502 || f.left() != "diskimages/old-image sandboxes/old-box" {
		t.Errorf("%d %s, left %s", code, raw, f.left())
	}
}

func TestADeployThatANewerOneOvertookIsRemoved(t *testing.T) {
	t.Parallel()
	e, _, f := newSandboxDeployAPI(t)
	f.add("diskimages", "newer-image", "hello", "hello--dzzzzzzzzz", "")
	f.add("sandboxes", "newer-box", "hello", "hello--dzzzzzzzzz", "newer-image")
	if code, _, raw := deployHello(t, e, deployBody(sandboxTOML, "v1")); code != 502 || !strings.Contains(raw, "a newer deploy, hello--dzzzzzzzzz, took its place") {
		t.Errorf("%d %s", code, raw)
	}
	if f.left() != "diskimages/newer-image sandboxes/newer-box" {
		t.Errorf("left: %s", f.left())
	}
}

func TestASandboxDeployThatIsRefusedChangesNothing(t *testing.T) {
	t.Parallel()
	cases := map[string]struct {
		config string
		set    func(*apiEnv, *azfake.Server, *fakeSandboxGroup)
		code   int
		want   string
	}{
		"no secret":       {sandboxTOML, func(e *apiEnv, _ *azfake.Server, _ *fakeSandboxGroup) { delete(e.fv.secrets, "hello--greeting") }, 409, `"missing":["greeting"]`},
		"container app":   {sandboxTOML, func(_ *apiEnv, az *azfake.Server, _ *fakeSandboxGroup) { az.ARM[appsPath+"hello"] = ourHello }, 409, "is a container app in env dev"},
		"not in registry": {strings.Replace(sandboxTOML, "shipelle-hello", "absent", 1), nil, 409, "absent:v1: not in the registry"},
		"no image right":  {sandboxTOML, func(_ *apiEnv, _ *azfake.Server, f *fakeSandboxGroup) { f.refuse["GET diskimages"] = 403 }, 502, "no access to "},
		"secret, no var":  {strings.Replace(sandboxTOML, `"greeting"`, `"1key"`, 1), nil, 400, "secret 1key cannot be the name of an environment variable"},
		"container of ours": {helloTOML, func(_ *apiEnv, _ *azfake.Server, f *fakeSandboxGroup) {
			f.add("sandboxes", "box", "hello", "hello--d0", "image")
		}, 409, "runs as a sandbox in env dev"},
	}
	for _, line := range []string{"port = 8080", `health = "/healthz"`, `access = "public"`, `ingress = "external"`, "publish = true", `database = "x"`, "redis = false", `identities = ["abc"]`, "scale = { min = 1 }", `deploy = { release_command = ["x"] }`, "ports = [{ port = 1 }]", `mounts = [{ source = "data", destination = "/data" }]`} {
		key, _, _ := strings.Cut(line, " ")
		cases[key] = struct {
			config string
			set    func(*apiEnv, *azfake.Server, *fakeSandboxGroup)
			code   int
			want   string
		}{line + "\n" + sandboxTOML, nil, 400, key + ": only a container app has this setting"}
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			e, az, f := newSandboxDeployAPI(t)
			if c.set != nil {
				c.set(e, az, f)
			}
			code, _, raw := deployHello(t, e, deployBody(c.config, "v1"))
			if code != c.code || !strings.Contains(raw, c.want) {
				t.Errorf("%d %s, want %d %s", code, raw, c.code, c.want)
			}
			if len(f.writes())+len(az.Writes()) != 0 {
				t.Errorf("changed: %v %v", f.writes(), az.Writes())
			}
		})
	}
}

const ourHello = `{"name":"hello","tags":{"ManagedBy":"shipelle"},"properties":{}}`

func TestASandboxNeedsASandboxGroup(t *testing.T) {
	t.Parallel()
	e, az := newDeployAPI(t, "shipelle")
	code, _, raw := deployHello(t, e, deployBody(sandboxTOML, "v1"))
	if code != 409 || !strings.Contains(raw, sandboxes.Setting) || len(az.Writes()) != 0 {
		t.Fatalf("%d %s", code, raw)
	}
}

func TestDestroyRemovesTheSandboxAndItsDiskImages(t *testing.T) {
	t.Parallel()
	e, az, f := newSandboxDeployAPI(t)
	tok := e.is.sign("k1", claims(nil))
	az.Fail["DELETE "+appsPath+"hello"] = 204
	if code, _, raw := deployHello(t, e, deployBody(sandboxTOML, "v1")); code != 200 {
		t.Fatalf("%d %s", code, raw)
	}
	f.add("diskimages", "left-over", "hello", "hello--d0", "")
	f.add("sandboxes", "other-box", "other", "other--d0", "x")
	f.refuse["DELETE sandboxes"] = 500
	if code, raw := e.call(t, "DELETE", "/v1/apps/hello", tok, `{"confirm":"hello"}`); code != 502 || e.fv.secrets["hello--greeting"] == "" {
		t.Errorf("a sandbox that Azure keeps: %d %s", code, raw)
	}
	delete(f.refuse, "DELETE sandboxes")
	code, raw := e.call(t, "DELETE", "/v1/apps/hello", tok, `{"confirm":"hello"}`)
	if code != 200 || !strings.Contains(raw, `"state":"done"`) || !strings.Contains(raw, `"sandboxes-new2"`) || !strings.Contains(raw, `"left-over"`) {
		t.Fatalf("%d %s", code, raw)
	}
	if f.left() != "sandboxes/other-box" || e.fv.secrets["hello--greeting"] != "" {
		t.Errorf("left: %s, secrets %v", f.left(), e.fv.secrets)
	}
	delete(az.Fail, "DELETE "+appsPath+"hello")
	f.refuse["GET diskimages"] = 403
	if code, raw := e.call(t, "DELETE", "/v1/apps/hello", tok, `{"confirm":"hello"}`); code != 404 {
		t.Errorf("an app that is gone, without the right to read disk images: %d %s", code, raw)
	}
}
