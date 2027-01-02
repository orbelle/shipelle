package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/orbelle/shipelle/internal/auth"
)

var parts = []string{"SHIPELLE_SERVER_SANDBOX_GROUPS", "SHIPELLE_SERVER_STORAGE_ACCOUNT", "SHIPELLE_SERVER_REDIS_URL", "SHIPELLE_SERVER_POSTGRES_SERVER"}

func verdictsOf(t *testing.T, out string) map[string][2]string {
	t.Helper()
	rows := map[string][2]string{}
	lines := strings.Split(out, "\n")
	for n, line := range lines {
		for _, v := range []verdict{holds, broken, untried} {
			if cell, ok := strings.CutPrefix(line, "  "+string(v)); ok && n+1 < len(lines) {
				rows[strings.TrimSpace(cell)] = [2]string{string(v), strings.TrimSpace(lines[n+1])}
			}
		}
	}
	return rows
}

func brokenRows(t *testing.T, out string) []string {
	t.Helper()
	var cells []string
	for cell, got := range verdictsOf(t, out) {
		if got[0] == string(broken) {
			cells = append(cells, cell)
		}
	}
	slices.Sort(cells)
	return cells
}

func rowWith(t *testing.T, out, start string) [2]string {
	t.Helper()
	for cell, got := range verdictsOf(t, out) {
		if strings.HasPrefix(cell, start) {
			return got
		}
	}
	t.Fatalf("the report has no row %q", start)
	return [2]string{}
}

func needAll(t *testing.T, text string, wanted ...string) {
	t.Helper()
	for _, w := range wanted {
		if !strings.Contains(text, w) {
			t.Errorf("%q is not in: %s", w, text)
		}
	}
}

func (i *install) debug(path string) string {
	resp, err := http.Get(i.fake + path)
	if err != nil {
		i.t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return string(b)
}

func (i *install) onlyPaymentsIsLeft() {
	i.t.Helper()
	i.azure.mu.Lock()
	left := len(i.azure.apps)
	kept := i.azure.apps["payments"] != nil
	jobs, dbs := len(i.azure.jobs), fmt.Sprint(slices.Collect(maps.Keys(i.azure.databases)))
	repos := len(i.azure.tags)
	i.azure.mu.Unlock()
	if !kept || left != 1 || jobs != 0 || dbs != "[shipelle_dashboard]" || repos != 1 {
		i.t.Errorf("payments kept: %v, %d apps, %d jobs, the databases %s and %d repositories are left", kept, left, jobs, dbs, repos)
	}
	if names := i.vaultNames(); strings.Contains(names, "trylimit") {
		i.t.Errorf("secrets are left: %s", names)
	}
	var registry struct {
		Tokens    map[string]any `json:"tokens"`
		ScopeMaps map[string]any `json:"scopeMaps"`
	}
	if err := json.Unmarshal([]byte(i.debug("/debug/registry")), &registry); err != nil {
		i.t.Fatal(err)
	}
	for name := range registry.Tokens {
		if strings.HasPrefix(name, "shipellepush-") {
			i.t.Errorf("the registry sign-in %s is left", name)
		}
	}
	for name := range registry.ScopeMaps {
		if strings.HasPrefix(name, "shipelle-limit-") || strings.Contains(name, "trylimit") {
			i.t.Errorf("the scope map %s is left", name)
		}
	}
	if boxes := i.debug("/debug/sandboxes"); strings.Contains(boxes, "trylimit") {
		i.t.Errorf("a sandbox is left: %s", boxes)
	}
	if _, err := os.Stat(i.journal()); !os.IsNotExist(err) {
		i.t.Error("the record is left")
	}
}

func (i *install) showsNoSecret() {
	i.t.Helper()
	for _, folder := range []string{"admin", "person"} {
		c, err := auth.LoadCredentials(auth.CredentialsPath(i.dir+"/"+folder), i.server.URL)
		if err != nil {
			i.t.Fatal(err)
		}
		if strings.Contains(i.proof, c.AccessToken) {
			i.t.Errorf("the output has the token of the %s", folder)
		}
	}
	for _, secret := range []string{agentCredential, i.session, scriptAzure, redisPassword, globalValue, entraSecret, "e2e-push-", "secret-token-of", "eyJ", "shipelledt_", "sig="} {
		if strings.Contains(i.proof, secret) {
			i.t.Errorf("the output has %q", secret)
		}
	}
	if found := regexp.MustCompile(`try[A-Z2-7]{26}`).FindString(i.proof); found != "" {
		i.t.Errorf("the output has the value of a secret, %s", found)
	}
}

func TestARunSaysOfEachRowWhatHolds(t *testing.T) {
	i := newInstall(t, breakage{})
	code, out := i.run(context.Background(), "--confirm", i.server.URL)
	if code != exitHeld {
		t.Fatalf("exit %d: %s", code, out)
	}
	design, err := os.ReadFile("../../" + designFile)
	if err != nil {
		t.Fatal(err)
	}
	shown := verdictsOf(t, out)
	for _, r := range designRows(string(design)) {
		got, ok := shown[r.cell]
		excused := slices.ContainsFunc(needsMore, func(n struct{ key, why string }) bool { return r.section == n.key || r.is(n.key) })
		switch {
		case !ok:
			t.Errorf("%s: no word about %s", r.section, r.cell)
		case got[1] == "":
			t.Errorf("%s: no answer for %s", r.section, r.cell)
		case !excused && got[0] != string(holds):
			t.Errorf("%s: %s %s: %s", r.section, r.cell, got[0], got[1])
		case excused && got[0] != string(untried):
			t.Errorf("%s: %s %s, and nothing tried it", r.section, r.cell, got[0])
		}
	}
	needAll(t, rowWith(t, out, "`GET /v1/apps/{app}/logs`")[1], "person, on an app outside: 403", "agent, on an app outside: 403", "person, reads them: 200", "agent, reads them: 200")
	needAll(t, rowWith(t, out, "That `identitySettings`")[1], "before the change", "after the change and a restart", "a new image after the change")
	needAll(t, rowWith(t, out, "Whether a replica that already runs")[1], "at once")
	needAll(t, rowWith(t, out, "Whether a later change")[1], "with 2025-01-01", "with the older version 2024-03-01")
	i.onlyPaymentsIsLeft()
	i.showsNoSecret()
	for _, cell := range []string{"`GET /v1/databases/{db}/deletion`", "`DELETE /v1/databases/{db}`"} {
		needAll(t, rowWith(t, out, cell)[1], "person, asks for the whole environment: 403", "agent, asks for the whole environment: 403", "admin, a database that no app uses: 200")
	}
	if strings.Contains(out, "COULD NOT REMOVE") {
		t.Errorf("something is left: %s", out)
	}
	i.azure.mu.Lock()
	defer i.azure.mu.Unlock()
	for _, w := range i.azure.writes {
		if strings.Contains(w, "/list") {
			continue
		}
		if strings.Contains(w, "payments") || !strings.Contains(w, "trylimit") && !strings.Contains(w, "ContainerRegistry") {
			t.Errorf("the run changed something that is not its own: %s", w)
		}
	}
}

func TestAnInstallWithFewPartsIsTriedAsFarAsItGoes(t *testing.T) {
	i := newInstall(t, breakage{}, parts...)
	i.session = ""
	i.azure.pulls, i.azure.noPostgres = "otherregistry", true
	code, out := i.run(context.Background(), "--confirm", i.server.URL)
	if code != exitHeld {
		t.Fatalf("exit %d: %s", code, out)
	}
	for start, why := range map[string]string{
		"`POST /v1/storage/{bucket}`":     "the admin could not make what it needs",
		"`POST /v1/apps/{app}/redis`":     "the admin could not make what it needs",
		"`GET /v1/databases`":             "the admin could not make what it needs",
		"What a sandbox can reach":        "no sandbox runs",
		"`POST /settings/global-access`":  sessionVar,
		"`image`":                         "pulls from another registry",
		"The repository of an app inside": "could not run an image of it",
	} {
		got := rowWith(t, out, start)
		if got[0] != string(untried) || !strings.Contains(got[1], why) {
			t.Errorf("%s: %s", start, got)
		}
	}
	i.onlyPaymentsIsLeft()
}

func TestNothingIsMadeWithoutTheFlagThatNamesTheInstall(t *testing.T) {
	i := newInstall(t, breakage{}, parts...)
	for _, more := range [][]string{nil, {"--confirm", "https://shipelle.example.com"}, {"--remove"}} {
		code, out := i.run(context.Background(), more...)
		if code != exitNoStart {
			t.Errorf("%q: exit %d", more, code)
		}
		needAll(t, out, i.server.URL, "e2e-sub", "dev-e2e-rg", "nothing is made", "--confirm "+i.server.URL)
		if !slices.Contains(more, "--remove") {
			needAll(t, out, "trylimit-box, trylimit-in, trylimit-two", "trylimit-out", "trylimit_in", "trylimit_out")
		}
	}
	refused := func(why string, more ...string) {
		t.Helper()
		code, out := i.run(context.Background(), append(more, "--confirm", i.server.URL)...)
		if code != exitNoStart || !strings.Contains(out, why) {
			t.Errorf("exit %d without %q: %s", code, why, out)
		}
	}
	refused("the entry of the person must be deployer:other-box+other-in+other-two", "--prefix", "other")
	refused("--prefix must be", "--prefix", "Pay-")
	i.azure.push("apps/trylimit-two", "v1", []byte("{}"))
	i.azure.mu.Lock()
	i.azure.apps["trylimit-two"] = i.azure.apps["payments"]
	i.azure.apps["trylimit-two"].doc["name"] = "trylimit-two"
	i.azure.mu.Unlock()
	refused("there is an app trylimit-two already")
	i.save("admin", "dev@example.com")
	refused("the sign-in of --admin has a limit")
	i.azure.mu.Lock()
	defer i.azure.mu.Unlock()
	if len(i.azure.writes) > 0 || len(i.azure.apps) != 2 {
		t.Errorf("something is changed: %q", i.azure.writes)
	}
	if _, err := os.Stat(i.journal()); !os.IsNotExist(err) {
		t.Error("there is a record")
	}
}

func onRequest(method, path string, do func(w http.ResponseWriter, r *http.Request, next http.Handler)) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method == method && r.URL.Path == path {
				do(w, r, next)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

func TestAStopByHandRemovesWhatWasMade(t *testing.T) {
	i := newInstall(t, breakage{}, parts...)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	i.turn = onRequest(http.MethodPost, "/v1/apps/trylimit-in/canary", func(w http.ResponseWriter, r *http.Request, next http.Handler) {
		next.ServeHTTP(w, r)
		cancel()
	})
	code, out := i.run(ctx, "--confirm", i.server.URL)
	if code != exitLeft {
		t.Errorf("exit %d", code)
	}
	needAll(t, out, "it was stopped", "removing the app trylimit-in", "removing the app trylimit-out", "is removed")
	i.onlyPaymentsIsLeft()
}

func TestAFailureRemovesWhatWasMadeAndNamesWhatIsLeft(t *testing.T) {
	i := newInstall(t, breakage{keepsApp: "trylimit-out"}, parts...)
	i.turn = onRequest(http.MethodPost, "/v1/apps/trylimit-in/deploy", func(w http.ResponseWriter, r *http.Request, _ http.Handler) {
		say(w, 500, map[string]string{"error": "broken: " + strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ") + " " + agentCredential})
	})
	code, out := i.run(context.Background(), "--confirm", i.server.URL)
	if code != exitLeft {
		t.Errorf("exit %d", code)
	}
	needAll(t, out, "the person cannot deploy trylimit-in", hiddenText, "COULD NOT REMOVE the app trylimit-out", "Run the script again with --remove")
	i.showsNoSecret()
	b, err := os.ReadFile(i.journal())
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), "trylimit-out") || strings.Contains(string(b), "trylimit-in") {
		t.Errorf("the record is %s", b)
	}
	if code, out = i.run(context.Background(), "--confirm", i.server.URL); code != exitNoStart || !strings.Contains(out, "Run the script with --remove first") {
		t.Errorf("a second run goes on, exit %d: %s", code, out)
	}
	i.azure.mu.Lock()
	i.azure.breaks.keepsApp = ""
	i.azure.mu.Unlock()
	if code, out = i.run(context.Background(), "--remove", "--confirm", i.server.URL); code != exitHeld {
		t.Errorf("--remove: exit %d: %s", code, out)
	}
	needAll(t, out, "removing the app trylimit-out")
	if strings.Contains(out, "making the app") {
		t.Error("--remove does more than the removing")
	}
	i.onlyPaymentsIsLeft()
	j := &journal{path: i.journal(), Server: i.server.URL, Items: []item{{kindApp, "payments"}, {kindBucket, "payments"}, {kindDatabase, "payments"}, {kindSignIn, "payments"}, {kindScopeMap, "shipelle-apps-push"}}}
	if err := j.save(); err != nil {
		t.Fatal(err)
	}
	if code, out = i.run(context.Background(), "--remove", "--confirm", i.server.URL); code != exitLeft || strings.Count(out, "COULD NOT REMOVE") != 5 {
		t.Errorf("exit %d: %s", code, out)
	}
	if i.azure.apps["payments"] == nil {
		t.Error("--remove took an app that is not its own")
	}
}

func TestRolesThatPostgresKeepsAreNamed(t *testing.T) {
	i := newInstall(t, breakage{}, "SHIPELLE_SERVER_SANDBOX_GROUPS", "SHIPELLE_SERVER_STORAGE_ACCOUNT", "SHIPELLE_SERVER_REDIS_URL")
	i.azure.rolesLeft = "trylimit_writer (it owns something)"
	i.turn = onRequest(http.MethodPost, "/v1/apps/trylimit-in/deploy", func(w http.ResponseWriter, _ *http.Request, _ http.Handler) {
		say(w, 500, map[string]string{"error": "broken"})
	})
	code, out := i.run(context.Background(), "--confirm", i.server.URL)
	if code != exitLeft {
		t.Errorf("exit %d", code)
	}
	needAll(t, out, "COULD NOT REMOVE the database trylimit_in", "DROP ROLE: trylimit_writer (it owns something)")
	if code, out = i.run(context.Background(), "--remove", "--confirm", i.server.URL); code != exitHeld {
		t.Errorf("--remove: exit %d: %s", code, out)
	}
	i.onlyPaymentsIsLeft()
}

func (i *install) adminToken() string {
	c, err := auth.LoadCredentials(auth.CredentialsPath(i.dir+"/admin"), i.server.URL)
	if err != nil {
		i.t.Fatal(err)
	}
	return c.AccessToken
}

func TestARuleThatIsBrokenIsReported(t *testing.T) {
	i := newInstall(t, breakage{otherIDs: true, crossPrivate: true}, parts...)
	admin := "Bearer " + i.adminToken()
	open := []string{
		"GET /v1/apps", "GET /v1/apps/trylimit-out/logs", "GET /v1/secrets-export", "POST /v1/registry/token", "POST /v1/services/trylimit-out/attach",
		"GET /v1/proxy/trylimit-two/trylimit-in/go", "DELETE /v1/secrets/limits-try", "GET /v1/databases/trylimit_out/deletion", "DELETE /v1/databases/trylimit_out", "GET /data-sources", "POST /apps/trylimit-out/start",
	}
	var opened atomic.Int32
	i.turn = func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if slices.Contains(open, r.Method+" "+r.URL.Path) {
				opened.Add(1)
				if r.URL.Path == "/data-sources" {
					_, _ = io.WriteString(w, `<tr data-kind="bucket" data-name="trylimit-out">`)
					return
				}
				if strings.HasPrefix(r.URL.Path, "/apps/") {
					http.Redirect(w, r, "/", http.StatusSeeOther)
					return
				}
				r.Header.Set("Authorization", admin)
			}
			next.ServeHTTP(w, r)
		})
	}
	code, out := i.run(context.Background(), "--confirm", i.server.URL)
	if code != exitBroken {
		t.Errorf("exit %d", code)
	}
	if opened.Load() == 0 {
		t.Fatal("no rule was broken")
	}
	got := strings.Join(brokenRows(t, out), "\n")
	needAll(t, got,
		"`GET /v1/apps`", "`GET /v1/apps/{app}/logs`", "`GET /v1/secrets-export`", "`POST /v1/registry/token`", "`POST /v1/services/{service}/attach`",
		"A published app that answers with a redirect", "`DELETE /v1/secrets/{name}`", "`GET /v1/databases/{db}/deletion`", "`DELETE /v1/databases/{db}`", "`GET /data-sources`", "`POST /apps/{app}/{action}`", "Attaching a service or data set",
		"`apps/<app>`, for each app inside", "Whether code in one private app", "Whether the verification id")
	for _, fine := range []string{"`GET /v1/apps/{app}/runs`", "`GET /v1/secrets/{name}`", "The pull identity"} {
		if strings.Contains(got, fine) {
			t.Errorf("%s is reported as broken, and it holds", fine)
		}
	}
	i.onlyPaymentsIsLeft()
	i.showsNoSecret()
}

func TestThePullIdentityIsTriedInsideTheApp(t *testing.T) {
	keptRow, running, later, way := "That `identitySettings`", "Whether a replica that already runs", "Whether a later change", "The pull identity"
	for _, c := range []struct {
		name   string
		breaks breakage
		want   map[string][2]string
	}{
		{"the setting does nothing", breakage{ignored: true}, map[string][2]string{
			keptRow: {string(broken), "after the change and a restart: the code gets a token"},
			running: {string(broken), "its code still gets a token"},
			way:     {string(broken), "the code gets a token"},
		}},
		{"a running replica keeps it, and the older version drops the setting", breakage{untilRestart: true, olderDrops: true}, map[string][2]string{
			keptRow: {string(holds), "after the change and a restart: the code gets no token"},
			running: {string(broken), "so the app has to start again"},
			later:   {string(broken), "DOES NOT HOLD, after a change with the older version 2024-03-01, the setting: it is gone"},
			way:     {string(broken), "after a change with the older version 2024-03-01 and a restart: the code gets a token"},
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			i := newInstall(t, c.breaks, parts...)
			code, out := i.run(context.Background(), "--confirm", i.server.URL)
			if code != exitBroken {
				t.Errorf("exit %d", code)
			}
			for start, want := range c.want {
				got := rowWith(t, out, start)
				if got[0] != want[0] || !strings.Contains(got[1], want[1]) {
					t.Errorf("%s: %s", start, got)
				}
			}
			i.onlyPaymentsIsLeft()
		})
	}
}

func TestTheStandInRunsTheNewestRevisionOfAName(t *testing.T) {
	s := &standin{}
	a := &standApp{name: "web", doc: map[string]any{}, secrets: map[string]string{}}
	for range 2 {
		s.change(a, map[string]any{"properties": map[string]any{
			"configuration": map[string]any{},
			"template":      map[string]any{"revisionSuffix": "same", "containers": []any{map[string]any{"name": "web"}}},
		}}, appsAPI)
	}
	if rev := a.revision("web--same"); rev == nil || !rev.active || rev.replica.name != "web--same-2" {
		t.Errorf("the revision is %+v", rev)
	}
}

func TestAFailureInTheScriptItselfIsSaid(t *testing.T) {
	rep, err := newReport("## Apps\n\n| Route | May |\n|---|---|\n| `GET /v1/apps` | See |\n")
	if err != nil {
		t.Fatal(err)
	}
	s := &try{report: rep, out: &cleanWriter{report: rep, to: io.Discard}}
	s.guarded(context.Background())
	if !rep.anyLost() {
		t.Error("the script fails and does not say it")
	}
}

func TestTheOutputHidesSecrets(t *testing.T) {
	var out strings.Builder
	rep := &report{}
	w := &cleanWriter{report: rep, to: &out}
	rep.hide("plain-value-of-a-secret")
	w.line("%s", errors.New("a plain-value-of-a-secret b shipelledt_0123_abc c eyJhbGciOi.eyJzdWIi.c2ln d postgres://u:pw@host/db e https://x/y?sig=abc%2F&se=1 f Bearer abc.def"))
	for _, secret := range []string{"plain-value", "0123_abc", "eyJ", ":pw@", "sig=abc", "abc.def"} {
		if strings.Contains(out.String(), secret) {
			t.Errorf("%q is in: %s", secret, out.String())
		}
	}
}

func TestTheProbeAnswersAsAnApp(t *testing.T) {
	srv := httptest.NewServer(probeServer(func(k string) string {
		return map[string]string{nameVar: "web", outVar: "http://payments"}[k]
	}))
	defer srv.Close()
	p := newProber(func(string) string { return "" })
	ask := func(q question) finding {
		b, err := json.Marshal(q)
		if err != nil {
			t.Fatal(err)
		}
		var out strings.Builder
		if err := p.answer(strings.NewReader(string(b)+"\n"), &out); err != nil {
			t.Fatal(err)
		}
		f, ok := answered(out.String())
		if !ok {
			t.Fatalf("no answer in %q", out.String())
		}
		return f
	}
	if f := ask(question{Do: "get", URL: srv.URL + "/healthz"}); f.App != "web" || !f.Got {
		t.Errorf("%+v", f)
	}
	if f := ask(question{Do: "get", URL: srv.URL + "/go"}); f.Status != http.StatusFound {
		t.Errorf("the probe follows a redirect: %+v", f)
	}
	for _, do := range []string{"token", "bucket", "redis", "postgres"} {
		if f := ask(question{Do: do}); f.Got || f.Why == "" {
			t.Errorf("%s: %+v", do, f)
		}
	}
}

func TestTheDesignSaysHowToRunTheScript(t *testing.T) {
	b, err := os.ReadFile("../../" + designFile)
	if err != nil {
		t.Fatal(err)
	}
	_, section, ok := strings.Cut(string(b), "\n## Trying it in a real environment\n")
	if !ok {
		t.Fatal("the design has no section about the script")
	}
	section, _, _ = strings.Cut(section, "\n## ")
	needAll(t, section, "go run ./tests/limits", "--server", "--confirm", "--admin", "--person", "--remove", "--prefix", agentVar, sessionVar,
		"az login", "deployer:trylimit-box+trylimit-in+trylimit-two", "How long it takes", "What it can cost", "US$", "shipelle db delete", "DROP ROLE")
}
