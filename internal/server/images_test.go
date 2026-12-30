package server

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/orbelle/shipelle/internal/azfake"
)

type fakeImage struct {
	day     int
	tags    []string
	parts   []string
	subject string
	locked  bool
}

type fakeImages struct {
	mu      sync.Mutex
	t       *testing.T
	images  map[string]fakeImage
	page    int
	refuse  map[string]int
	scopes  []string
	deletes []string
}

func sha(name string) string {
	return "sha256:" + fmt.Sprintf("%064x", []byte(name))
}

func (f *fakeImages) serve(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	scope := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	may := func(action string) bool {
		actions, ok := strings.CutPrefix(scope, "repository:apps/web:")
		if ok && slices.Contains(strings.Split(actions, ","), action) {
			return true
		}
		f.t.Errorf("%s %s needs %s, the token has %q", r.Method, r.URL.Path, action, scope)
		w.WriteHeader(http.StatusUnauthorized)
		return false
	}
	digests := slices.Sorted(maps.Keys(f.images))
	digest := strings.TrimPrefix(r.URL.Path, "/v2/apps/web/manifests/")
	switch {
	case r.URL.Path == "/oauth2/token":
		if user, pass, _ := r.BasicAuth(); user != "shipelledel-x" || pass != "s3cret-del" {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		scope = r.URL.Query().Get("scope")
		f.scopes = append(f.scopes, scope)
		_ = json.NewEncoder(w).Encode(map[string]string{"access_token": scope})
	case r.Method == "GET" && r.URL.Path == "/acr/v1/apps/web/_manifests":
		if !may("metadata_read") {
			return
		}
		if len(f.images) == 0 {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		list := []any{}
		for _, d := range digests {
			if d > r.URL.Query().Get("last") && len(list) < f.page {
				i := f.images[d]
				list = append(list, map[string]any{"digest": d, "tags": i.tags, "createdTime": time.Date(2026, 11, i.day, 0, 0, 0, 0, time.UTC), "changeableAttributes": map[string]bool{"deleteEnabled": !i.locked}})
			}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"manifests": list})
	case r.Method == "GET" && f.images[digest].day != 0:
		if !may("pull") {
			return
		}
		out := map[string]any{}
		if i := f.images[digest]; i.parts != nil {
			list := []any{}
			for _, p := range i.parts {
				list = append(list, map[string]string{"digest": p})
			}
			out["manifests"] = list
		} else if i.subject != "" {
			out["subject"] = map[string]string{"digest": i.subject}
		}
		_ = json.NewEncoder(w).Encode(out)
	case r.Method == "DELETE" && f.images[digest].day != 0:
		if !may("delete") {
			return
		}
		if status := f.refuse[digest]; status != 0 {
			w.WriteHeader(status)
			return
		}
		f.deletes = append(f.deletes, digest)
		delete(f.images, digest)
		w.WriteHeader(http.StatusAccepted)
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

func (f *fakeImages) left() string {
	var out []string
	for d := range f.images {
		var name []byte
		_, _ = fmt.Sscanf(strings.TrimLeft(strings.TrimPrefix(d, "sha256:"), "0"), "%x", &name)
		out = append(out, string(name))
	}
	slices.Sort(out)
	return strings.Join(out, " ")
}

func newImagesAPI(t *testing.T, images map[string]fakeImage, opts ...func(*Server)) (*apiEnv, *azfake.Server, *fakeImages, func(body string) (int, string)) {
	t.Helper()
	f := &fakeImages{t: t, images: map[string]fakeImage{}, page: 2, refuse: map[string]int{}}
	for name, i := range images {
		f.images[sha(name)] = i
	}
	srv := httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(srv.Close)
	e, az := newDeployAPI(t, "shipelle", append([]func(*Server){func(s *Server) {
		s.Registry = Registry{Server: testRegistry, DataURL: srv.URL, HTTP: srv.Client(), Every: time.Millisecond, Now: func() time.Time { return regNow }}
	}}, opts...)...)
	az.ARM[regPath+"/generateCredentials"] = `{"username":"shipelledel-x","passwords":[{"name":"password1","value":"s3cret-del"}]}`
	az.ARM[strings.TrimSuffix(appsPath, "/")] = `{"value":[]}`
	az.ARM[azfake.GroupPath+"/providers/Microsoft.App/jobs"] = `{"value":[]}`
	tok := e.is.sign("k1", claims(nil))
	return e, az, f, func(body string) (int, string) {
		t.Helper()
		return e.call(t, "POST", "/v1/apps/web/images/prune", tok, body)
	}
}

func fiveImages() map[string]fakeImage {
	out := map[string]fakeImage{}
	for day := 1; day <= 5; day++ {
		name := fmt.Sprintf("v%d", day)
		out[name] = fakeImage{day: day, tags: []string{name}}
	}
	return out
}

func appOf(name, image string) string {
	return `{"name":"` + name + `","tags":{"ManagedBy":"shipelle"},"properties":{"latestRevisionName":"` + name + `--r3","template":{"containers":[{"image":"` + image + `"}]}}}`
}

func TestPruneKeepsTheNewestImages(t *testing.T) {
	t.Parallel()
	e, az, f, prune := newImagesAPI(t, fiveImages())
	code, raw := prune(`{"keep":2}`)
	if code != 200 || f.left() != "v4 v5" {
		t.Fatalf("%d %s, left %s", code, raw, f.left())
	}
	var res struct{ Kept, Removed, WouldRemove []prunedImage }
	if err := json.Unmarshal([]byte(raw), &res); err != nil || len(res.Kept) != 2 || res.Kept[0].Reason != "newest" || len(res.Removed) != 3 || res.Removed[0].Tags[0] != "v3" || res.WouldRemove == nil || len(res.WouldRemove) != 0 {
		t.Errorf("answer: %s", raw)
	}
	if puts, dels := tokenWrites(az); len(puts) != 1 || len(dels) != 1 || puts[0].Path != dels[0].Path {
		t.Errorf("the delete token does not end with the command: %v %v", puts, dels)
	}
	logs := e.logs.String()
	if !strings.Contains(logs, `"msg":"images.prune","caller":"dev@example.com"`) || !strings.Contains(logs, sha("v1")) || strings.Contains(logs, "s3cret-del") {
		t.Errorf("audit: %s", logs)
	}
	if code, raw := prune(`{"keep":2}`); code != 200 || f.left() != "v4 v5" {
		t.Errorf("a second run: %d %s, left %s", code, raw, f.left())
	}
}

func TestPruneKeepsImagesInUseAndNamed(t *testing.T) {
	t.Parallel()
	const repo = testRegistry + "/apps/web"
	list := strings.TrimSuffix(appsPath, "/")
	jobs := azfake.GroupPath + "/providers/Microsoft.App/jobs"
	revisions := func(images ...string) string {
		var out []string
		for i, image := range images {
			out = append(out, fmt.Sprintf(`{"name":"other--r%d","properties":{"createdTime":"2026-11-0%dT00:00:00Z","active":%t,"healthState":"Healthy","template":{"containers":[{"image":"%s"}]}}}`, i+1, i+1, i == len(images)-1, image))
		}
		return `{"value":[` + strings.Join(out, ",") + `]}`
	}
	for name, c := range map[string]struct {
		body string
		set  func(az *azfake.Server)
		left string
	}{
		"run by another app, by tag": {`{"keep":1}`, func(az *azfake.Server) { az.ARM[list] = `{"value":[` + appOf("other", repo+":v2") + `]}` }, "v2 v5"},
		"run by digest beside a tag": {`{"keep":1}`, func(az *azfake.Server) {
			az.ARM[list] = `{"value":[` + appOf("other", repo+":v3@"+sha("v2")) + `]}`
		}, "v2 v5"},
		"an init container": {`{"keep":1}`, func(az *azfake.Server) {
			az.ARM[list] = `{"value":[{"name":"other","properties":{"template":{"initContainers":[{"image":"` + repo + `:v1"}]}}}]}`
		}, "v1 v5"},
		"active and the one to go back to": {`{"keep":1}`, func(az *azfake.Server) {
			az.ARM[list] = `{"value":[` + appOf("other", "x") + `]}`
			az.ARM[list+"/other/revisions"] = revisions(repo+":v1", repo+":v2", repo+":v3")
		}, "v2 v3 v5"},
		"a job": {`{"keep":1}`, func(az *azfake.Server) { az.ARM[jobs] = `{"value":[` + appOf("smoke", repo+":v1") + `]}` }, "v1 v5"},
		"another repository or registry": {`{"keep":1}`, func(az *azfake.Server) {
			az.ARM[list] = `{"value":[` + appOf("a", testRegistry+"/apps/api:v1") + "," + appOf("b", "other.example/apps/web:v2") + `]}`
		}, "v5"},
		"named by tag and digest": {`{"keep":1,"images":["v1","` + sha("v3") + `"]}`, func(*azfake.Server) {}, "v1 v3 v5"},
	} {
		t.Run(name, func(t *testing.T) {
			_, az, f, prune := newImagesAPI(t, fiveImages())
			c.set(az)
			if code, raw := prune(c.body); code != 200 || f.left() != c.left {
				t.Errorf("%d %s, left %q, want %q", code, raw, f.left(), c.left)
			}
		})
	}
}

func TestPruneKeepsTheImageOfASandbox(t *testing.T) {
	t.Parallel()
	group := newFakeSandboxGroup(t)
	group.add("sandboxes", "box-1", "other", "other--d1", "image-1")
	group.add("diskimages", "image-1", "other", "other--d1", "")
	images := []func(*Server){withSandboxes("westeurope/workers"), func(s *Server) { s.Sandboxes.URL = group.srv.URL }}
	_, _, f, prune := newImagesAPI(t, fiveImages(), images...)
	group.items["diskimages/image-1"]["image"] = map[string]any{"base": testRegistry + "/apps/web@" + sha("v2")}
	if code, raw := prune(`{"keep":1}`); code != 200 || f.left() != "v2 v5" {
		t.Errorf("%d %s, left %s", code, raw, f.left())
	}
	disk := group.items["diskimages/image-1"]
	for name, breakIt := range map[string]func(){
		"no image":        func() { delete(group.items, "diskimages/image-1") },
		"no disk images":  func() { group.refuse["GET diskimages"] = 403 },
		"no sandbox list": func() { group.refuse["GET sandboxes"] = 403 },
	} {
		_, _, f, prune = newImagesAPI(t, fiveImages(), images...)
		group.items["diskimages/image-1"] = disk
		clear(group.refuse)
		breakIt()
		if code, raw := prune(`{"keep":1}`); code != 502 || len(f.deletes) != 0 {
			t.Errorf("%s: %d %s, removed %v", name, code, raw, f.deletes)
		}
	}
}

func TestPruneNeedsNoRightToDiskImagesWithoutADeployedSandbox(t *testing.T) {
	t.Parallel()
	group := newFakeSandboxGroup(t)
	group.items["sandboxes/box-1"] = map[string]any{"id": "box-1", "state": "Running", "labels": map[string]string{"owner": "someone"}}
	_, _, f, prune := newImagesAPI(t, fiveImages(), withSandboxes("westeurope/workers"), func(s *Server) { s.Sandboxes.URL = group.srv.URL })
	group.refuse["GET diskimages"] = 500
	if code, raw := prune(`{"keep":1}`); code != 502 || len(f.deletes) != 0 {
		t.Errorf("disk images that fail to read: %d %s, removed %v", code, raw, f.deletes)
	}
	group.refuse["GET diskimages"] = 403
	if code, raw := prune(`{"keep":1}`); code != 200 || f.left() != "v5" {
		t.Errorf("no right to read disk images: %d %s, left %s", code, raw, f.left())
	}
}

func TestPruneDryRunRemovesNothing(t *testing.T) {
	t.Parallel()
	e, _, f, prune := newImagesAPI(t, fiveImages())
	code, raw := prune(`{"keep":2,"dryRun":true}`)
	var res struct{ Removed, WouldRemove []prunedImage }
	if err := json.Unmarshal([]byte(raw), &res); code != 200 || err != nil || res.Removed == nil || len(res.Removed) != 0 || len(res.WouldRemove) != 3 || res.WouldRemove[2].Digest != sha("v1") {
		t.Fatalf("%d %s", code, raw)
	}
	if f.left() != "v1 v2 v3 v4 v5" || len(f.deletes) != 0 || strings.Contains(e.logs.String(), `"msg":"images.prune"`) {
		t.Errorf("a dry run removed %v", f.deletes)
	}
	if strings.Join(f.scopes, " ") != "repository:apps/web:pull,metadata_read" {
		t.Errorf("a dry run asked for %v", f.scopes)
	}
}

func platformImages() map[string]fakeImage {
	return map[string]fakeImage{
		"old":       {day: 2, tags: []string{"old"}, parts: []string{sha("old-amd"), sha("shared"), sha("not-there")}},
		"old-amd":   {day: 1},
		"shared":    {day: 1},
		"old-sig":   {day: 9, subject: sha("old")},
		"new":       {day: 5, tags: []string{"new"}, parts: []string{sha("new-amd"), sha("shared")}},
		"new-amd":   {day: 5},
		"new-sig":   {day: 9, subject: sha("new")},
		"untagged":  {day: 3},
		"protected": {day: 1, tags: []string{"protected"}, locked: true},
	}
}

func TestPruneRemovesAMultiPlatformImageWithItsUnsharedParts(t *testing.T) {
	t.Parallel()
	_, _, f, prune := newImagesAPI(t, platformImages())
	code, raw := prune(`{"keep":1}`)
	if code != 200 || f.left() != "new new-amd new-sig protected shared" {
		t.Fatalf("%d %s, left %s", code, raw, f.left())
	}
	if len(f.deletes) != 4 || slices.Index(f.deletes, sha("old")) > slices.Index(f.deletes, sha("old-amd")) {
		t.Errorf("a part went before its image: %v", f.deletes)
	}
}

func TestPruneThatStopsHalfwayIsFinishedByTheNextRun(t *testing.T) {
	t.Parallel()
	_, az, f, prune := newImagesAPI(t, platformImages())
	f.refuse[sha("old-amd")] = 500
	code, raw := prune(`{"keep":1}`)
	if code != 502 || !strings.Contains(raw, "run it again for the rest") || f.images[sha("old-amd")].day == 0 {
		t.Fatalf("%d %s, left %s", code, raw, f.left())
	}
	if puts, dels := tokenWrites(az); len(puts) != len(dels) {
		t.Errorf("the delete token stays after a failure")
	}
	delete(f.refuse, sha("old-amd"))
	if code, raw := prune(`{"keep":1}`); code != 200 || f.left() != "new new-amd new-sig protected shared" {
		t.Errorf("%d %s, left %s", code, raw, f.left())
	}
}

func TestPruneRemovesNothingWhenItIsNotSure(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		body string
		set  func(az *azfake.Server, f *fakeImages)
		code int
		want string
	}{
		"a kept image that is not there": {`{"keep":1,"images":["v1","v9"]}`, nil, 409, "has no image v9"},
		"keep nothing":                   {`{"keep":0}`, nil, 400, "at least 1"},
		"no keep":                        {`{}`, nil, 400, "at least 1"},
		"an unknown field":               {`{"keep":1,"dry_run":true}`, nil, 400, "body must be"},
		"no list of apps":                {`{"keep":1}`, func(az *azfake.Server, _ *fakeImages) { az.Fail["GET "+strings.TrimSuffix(appsPath, "/")] = 500 }, 502, "images in use"},
		"no revisions": {`{"keep":1}`, func(az *azfake.Server, _ *fakeImages) {
			az.ARM[strings.TrimSuffix(appsPath, "/")] = `{"value":[` + appOf("other", "x") + `]}`
			az.Fail["GET "+appsPath+"other/revisions"] = 500
		}, 502, "images in use"},
		"an empty repository": {`{"keep":1}`, func(_ *azfake.Server, f *fakeImages) { clear(f.images) }, 409, "holds no images"},
	} {
		t.Run(name, func(t *testing.T) {
			_, az, f, prune := newImagesAPI(t, fiveImages())
			if c.set != nil {
				c.set(az, f)
			}
			if code, raw := prune(c.body); code != c.code || !strings.Contains(raw, c.want) || len(f.deletes) != 0 {
				t.Errorf("%d %s, removed %v", code, raw, f.deletes)
			}
		})
	}
}

func TestPruneLeavesThePushSignInAsItIs(t *testing.T) {
	t.Parallel()
	e, az, f, prune := newImagesAPI(t, fiveImages())
	if code, raw := prune(`{"keep":1}`); code != 200 || f.left() != "v5" {
		t.Fatalf("%d %s", code, raw)
	}
	tok := e.is.sign("k1", claims(nil))
	if code, raw := e.call(t, "POST", "/v1/registry/token", tok, ""); code != 200 {
		t.Fatalf("push sign-in: %d %s", code, raw)
	}
	push := az.ARM[regPath+"/scopeMaps/"+PushScopeMap]
	if !strings.Contains(push, `"actions":["repositories/apps/*/content/read","repositories/apps/*/content/write","repositories/apps/*/metadata/read"]`) || strings.Contains(push, "delete") {
		t.Errorf("the push scope map: %s", push)
	}
	puts, _ := tokenWrites(az)
	if len(puts) != 2 || !strings.Contains(puts[0].Path, DeleteTokenPrefix) || !strings.Contains(puts[0].Body, "/scopeMaps/"+DeleteScopeMap) || !strings.Contains(puts[1].Path, PushTokenPrefix) || !strings.Contains(puts[1].Body, "/scopeMaps/"+PushScopeMap) {
		t.Errorf("tokens: %+v", puts)
	}
}
