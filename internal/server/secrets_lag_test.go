package server

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/orbelle/shipelle/internal/azfake"
)

const (
	always     = 1 << 30
	runningApp = `{"tags":{"ManagedBy":"shipelle"},"properties":{"configuration":{"secrets":[{"name":"greeting"}]},"template":{"containers":[{"name":"hello","image":"reg/hello:v1","env":[{"name":"GREETING","secretRef":"greeting"}]}]}}}`
)

func (v *fakeVault) unlisted(name, value string) {
	v.mu.Lock()
	delete(v.secrets, name)
	v.mu.Unlock()
	v.lagFor(always)
	v.mu.Lock()
	v.secrets[name] = value
	v.mu.Unlock()
}

func (v *fakeVault) caughtUp() {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.views = nil
}

func (e *apiEnv) fastSecrets() {
	e.s.waits.secretEvery, e.s.waits.secretRead, e.s.waits.secretListed = 5*time.Millisecond, 100*time.Millisecond, 100*time.Millisecond
}

func givenTo(t *testing.T, az *azfake.Server, path string) map[string]string {
	t.Helper()
	got := map[string]string{}
	for _, w := range az.Writes() {
		if w.Path != path {
			continue
		}
		var body struct {
			Properties struct {
				Configuration struct {
					Secrets []struct{ Name, Value string }
				}
				Template struct {
					Containers []struct {
						Env []struct{ SecretRef string }
					}
				}
			}
		}
		if err := json.Unmarshal([]byte(w.Body), &body); err != nil {
			t.Fatal(err)
		}
		got = map[string]string{}
		for _, s := range body.Properties.Configuration.Secrets {
			for _, c := range body.Properties.Template.Containers {
				if slices.ContainsFunc(c.Env, func(e struct{ SecretRef string }) bool { return e.SecretRef == s.Name }) {
					got[s.Name] = s.Value
				}
			}
		}
	}
	return got
}

func TestADeclaredSecretThatTheVaultDoesNotListReachesTheApp(t *testing.T) {
	t.Parallel()
	deploy := func(config string) string { return deployBody(config, "v1") }
	for _, c := range []struct{ name, app, path, body string }{
		{"container app", "", "deploy", deploy(helloTOML + nightlyTOML)},
		{"container app again", runningApp, "deploy", deploy(helloTOML + nightlyTOML)},
		{"secrets sync", strings.Replace(runningApp, `{"name":"greeting"}`, "", 1), "secrets/sync", `{"names":["greeting"]}`},
		{"secrets deploy", runningApp, "secrets/deploy", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			e, az := newDeployAPI(t, "shipelle")
			withJobs(az, nightlyJSON)
			if c.app != "" {
				az.ARM[appsPath+"hello"] = c.app
			}
			e.fv.unlisted("hello--greeting", "hi there")
			code, body := e.as(t, "POST", "/v1/apps/hello/"+c.path, c.body)
			if code != 200 || strings.Contains(body, "hi there") {
				t.Fatalf("%d %s", code, body)
			}
			for _, path := range []string{appsPath + "hello", nightlyPath} {
				if got := givenTo(t, az, path); got["greeting"] != "hi there" || got["other"] != "not-declared" {
					t.Errorf("%s got %v", path, got)
				}
			}
		})
	}
	t.Run("sandbox", func(t *testing.T) {
		t.Parallel()
		e, _, f := newSandboxDeployAPI(t)
		e.fv.unlisted("hello--greeting", "hi there")
		code, _, raw := deployHello(t, e, deployBody(sandboxTOML, "v1"))
		if code != 200 {
			t.Fatalf("%d %s", code, raw)
		}
		if env := f.bodies["sandboxes"][0]["environment"].(map[string]any); env["GREETING"] != "hi there" || env["OTHER"] != "not-declared" {
			t.Errorf("the sandbox got %v", env)
		}
	})
	t.Run("secrets deploy of an app that lost it", func(t *testing.T) {
		t.Parallel()
		e, az := newDeployAPI(t, "shipelle")
		if code, body := e.as(t, "POST", "/v1/apps/hello/deploy", deployBody(helloTOML, "v1")); code != 200 {
			t.Fatalf("%d %s", code, body)
		}
		az.ARM[appsPath+"hello"] = strings.ReplaceAll(runningApp, "greeting", "lost")
		e.fv.unlisted("hello--greeting", "hi there")
		if code, body := e.as(t, "POST", "/v1/apps/hello/secrets/deploy", ""); code != 200 {
			t.Fatalf("%d %s", code, body)
		}
		if got := givenTo(t, az, appsPath+"hello"); got["greeting"] != "hi there" {
			t.Errorf("got %v", got)
		}
	})
}

func TestAttachGivesSecretsThatTheVaultDoesNotListYet(t *testing.T) {
	t.Parallel()
	e, az, _ := newRedisAPI(t)
	e.fv.lagFor(always)
	if code, body := e.as(t, "POST", "/v1/apps/web/redis", ""); code != 200 {
		t.Fatalf("%d %s", code, body)
	}
	if got := givenTo(t, az, appsPath+"web"); got["redis-url"] == "" || got["redis-key-prefix"] != "web:" {
		t.Errorf("redis: %d secrets", len(got))
	}
	st := newStorageAPI(t)
	st.fv.lagFor(always)
	if code, body := st.as(t, "POST", "/v1/storage/files", `{"app":"web"}`); code != 200 {
		t.Fatalf("%d %s", code, body)
	}
	if got := givenTo(t, st.az, appsPath+"web"); len(got) != 4 || got["bucket-name"] != "files" {
		t.Errorf("storage: %d secrets", len(got))
	}
}

func TestSetReportsSuccessOnceADeployGivesTheSecret(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name string
		lag  func(*testing.T, *apiEnv)
	}{
		{"new", func(_ *testing.T, e *apiEnv) { e.fv.lagFor(3) }},
		{"recovered", func(t *testing.T, e *apiEnv) {
			e.fv.secrets["hello--late"] = "before"
			if code, body := e.as(t, "DELETE", "/v1/apps/hello/secrets/late", ""); code != 204 {
				t.Fatalf("unset: %d %s", code, body)
			}
			e.fv.lagFor(3)
		}},
		{"recovered while the list still has the removed one", func(t *testing.T, e *apiEnv) {
			e.fv.secrets["hello--late"] = "before"
			e.fv.lagFor(2)
			if code, body := e.as(t, "DELETE", "/v1/apps/hello/secrets/late", ""); code != 204 {
				t.Fatalf("unset: %d %s", code, body)
			}
			e.fv.lagFor(2)
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			e, az := newDeployAPI(t, "shipelle")
			e.fastSecrets()
			e.s.waits.secretListed = time.Minute
			c.lag(t, e)
			if code, body := e.as(t, "PUT", "/v1/apps/hello/secrets/late", `{"value":"now"}`); code != 204 {
				t.Fatalf("set: %d %s", code, body)
			}
			if n := len(e.fv.views); n != 0 {
				t.Fatalf("success is reported while the list lags: %d", n)
			}
			if code, body := e.as(t, "POST", "/v1/apps/hello/deploy", deployBody(helloTOML, "v1")); code != 200 {
				t.Fatalf("deploy: %d %s", code, body)
			}
			if got := givenTo(t, az, appsPath+"hello"); got["late"] != "now" {
				t.Errorf("got %v", got)
			}
		})
	}
}

func TestSetSaysThatADeployCouldLeaveTheSecretOut(t *testing.T) {
	t.Parallel()
	e, _ := newDeployAPI(t, "shipelle")
	e.fastSecrets()
	e.fv.lagFor(always)
	for _, path := range []string{"/v1/apps/hello/secrets/late", "/v1/secrets/late"} {
		code, body := e.as(t, "PUT", path, `{"value":"s3cret"}`)
		if code != 503 || !strings.Contains(body, "secret late of ") || !strings.Contains(body, "is stored, but") || !strings.Contains(body, "run the same command again") || strings.Contains(body+e.logs.String(), "s3cret") {
			t.Errorf("%s: %d %s", path, code, body)
		}
	}
	if v, _ := e.fv.value("hello--late"); v != "s3cret" {
		t.Errorf("stored %q", v)
	}
	e.fv.caughtUp()
	if code, body := e.as(t, "PUT", "/v1/apps/hello/secrets/late", `{"value":"s3cret"}`); code != 204 {
		t.Errorf("again: %d %s", code, body)
	}
	e.fv.lagFor(always)
	if code, body := e.as(t, "PUT", "/v1/apps/hello/secrets/late", `{"value":"other"}`); code != 204 {
		t.Errorf("a new value of a listed secret: %d %s", code, body)
	}
}

func TestSetDoesNotTakeTheEntryOfTheRemovedSecretForTheNewOne(t *testing.T) {
	t.Parallel()
	for name, prepare := range map[string]func(*fakeVault){
		"the vault gives no time": func(v *fakeVault) { v.untimed = true },
		"set in the same second":  func(v *fakeVault) { v.clockStops = true },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e, _ := newDeployAPI(t, "shipelle")
			e.fastSecrets()
			if code, body := e.as(t, "PUT", "/v1/apps/hello/secrets/late", `{"value":"before"}`); code != 204 {
				t.Fatalf("set: %d %s", code, body)
			}
			e.fv.lagFor(always)
			if code, body := e.as(t, "DELETE", "/v1/apps/hello/secrets/late", ""); code != 204 {
				t.Fatalf("unset: %d %s", code, body)
			}
			prepare(e.fv)
			if code, body := e.as(t, "PUT", "/v1/apps/hello/secrets/late", `{"value":"now"}`); code != 503 || !strings.Contains(body, "is stored, but") {
				t.Errorf("%d %s", code, body)
			}
		})
	}
}

func TestSecretsDeployNamesOnlyWhatTheAppCanRead(t *testing.T) {
	t.Parallel()
	const mount = `"volumes":[{"name":"shipelle-secrets","storageType":"Secret"}],"containers":[{"volumeMounts":[{"volumeName":"shipelle-secrets","mountPath":"/mnt/secrets"}],`
	for _, c := range []struct{ app, want string }{
		{runningApp, `"secrets":["greeting","other"]`},
		{strings.Replace(runningApp, `"containers":[{`, mount, 1), `"secrets":["1x","greeting","other"]`},
	} {
		e, az := newDeployAPI(t, "shipelle")
		az.ARM[appsPath+"hello"] = c.app
		e.fv.secrets["hello--1x"] = "no variable"
		if code, body := e.as(t, "POST", "/v1/apps/hello/secrets/deploy", ""); code != 200 || !strings.Contains(body, c.want) || strings.Contains(body, "no variable") {
			t.Errorf("%d %s, not %s", code, body, c.want)
		}
	}
}

func (v *fakeVault) ghost(name string) {
	v.mu.Lock()
	v.secrets[name] = "gone"
	v.mu.Unlock()
	v.lagFor(always)
	v.mu.Lock()
	delete(v.secrets, name)
	v.mu.Unlock()
}

func TestADeployFailsWithTheNameOfASecretThatCannotBeRead(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"hello--ghost", "global--ghost"} {
		e, az := newDeployAPI(t, "shipelle")
		e.fastSecrets()
		e.fv.ghost(name)
		code, body := e.as(t, "POST", "/v1/apps/hello/deploy", deployBody(helloTOML, "v1"))
		if code != 502 || !strings.Contains(body, "secret ghost of "+strings.TrimSuffix(name, "--ghost")) || !strings.Contains(body, "nothing is changed") || len(az.Writes()) != 0 {
			t.Errorf("%s: %d %s %v", name, code, body, az.Writes())
		}
		e.fv.caughtUp()
		if code, body := e.as(t, "POST", "/v1/apps/hello/deploy", deployBody(helloTOML, "v1")); code != 200 {
			t.Errorf("once it is off the list: %d %s", code, body)
		}
	}
	e, _, f := newSandboxDeployAPI(t)
	e.fastSecrets()
	e.fv.ghost("hello--ghost")
	if code, _, raw := deployHello(t, e, deployBody(sandboxTOML, "v1")); code != 502 || !strings.Contains(raw, "secret ghost of hello") || len(f.writes()) != 0 {
		t.Errorf("sandbox: %d %s %v", code, raw, f.writes())
	}
}

type failingReads struct {
	next  http.RoundTripper
	path  string
	fails int
}

func (f *failingReads) RoundTrip(r *http.Request) (*http.Response, error) {
	resp, err := f.next.RoundTrip(r)
	if err == nil && r.Method == http.MethodGet && r.URL.Path == f.path && f.fails > 0 {
		f.fails--
		resp.StatusCode, resp.Status = http.StatusNotFound, "404 Not Found"
	}
	return resp, err
}

func TestADeployReadsASecretAgainThatCannotBeReadAtFirst(t *testing.T) {
	t.Parallel()
	e, az := newDeployAPI(t, "shipelle", func(s *Server) {
		s.Vault.HTTP = &http.Client{Transport: &failingReads{s.Vault.HTTP.Transport, "/secrets/hello--other", 2}}
	})
	e.fastSecrets()
	e.s.waits.secretRead = time.Minute
	if code, body := e.as(t, "POST", "/v1/apps/hello/deploy", deployBody(helloTOML, "v1")); code != 200 {
		t.Fatalf("%d %s", code, body)
	}
	if got := givenTo(t, az, appsPath+"hello"); got["other"] != "not-declared" {
		t.Errorf("got %v", got)
	}
}

func TestADeployNamesTheSecretsThatTheAppWasGiven(t *testing.T) {
	t.Parallel()
	const want = `"secrets":["greeting","log-level","other"]`
	e, _ := newDeployAPI(t, "shipelle")
	e.fv.secrets["global--log-level"] = "info"
	if code, body := e.as(t, "POST", "/v1/apps/hello/deploy", deployBody(helloTOML, "v1")); code != 200 || !strings.Contains(body, want) || strings.Contains(body, "hi there") {
		t.Errorf("container app: %d %s", code, body)
	}
	box, _, f := newSandboxDeployAPI(t)
	box.fv.secrets["global--log-level"], box.fv.secrets["hello--1x"] = "info", "no variable"
	f.state, box.s.waits.sandboxStep = []string{"Creating"}, shortStep
	code, first, raw := deployHello(t, box, stepBody(sandboxTOML, "", 600))
	if code != 200 || first["state"] != "building" {
		t.Fatalf("%d %s", code, raw)
	}
	box.fv.mu.Lock()
	box.fv.secrets["hello--later"] = "after the sandbox was made"
	box.fv.mu.Unlock()
	f.mu.Lock()
	f.state = []string{"Running"}
	f.mu.Unlock()
	code, res, raw := deployHello(t, box, stepBody(sandboxTOML, first["revision"].(string), 600))
	if code != 200 || res["state"] != "done" || !strings.Contains(raw, want) || strings.Contains(raw, "hi there") {
		t.Errorf("sandbox: %d %s", code, raw)
	}
}

func TestAnUnsetSecretStaysAwayWhileTheVaultStillListsIt(t *testing.T) {
	t.Parallel()
	unset := func(t *testing.T, e *apiEnv) {
		t.Helper()
		e.fv.lagFor(always)
		if code, body := e.as(t, "DELETE", "/v1/apps/hello/secrets/other", ""); code != 204 {
			t.Fatalf("unset: %d %s", code, body)
		}
	}
	for _, path := range []string{"deploy", "secrets/deploy"} {
		e, az := newDeployAPI(t, "shipelle")
		az.ARM[appsPath+"hello"] = strings.Replace(runningApp, `[{"name":"greeting"}]`, `[{"name":"greeting"},{"name":"other"}]`, 1)
		unset(t, e)
		if code, body := e.as(t, "POST", "/v1/apps/hello/"+path, deployBody(helloTOML, "v1")); code != 200 || strings.Contains(body, "other") {
			t.Errorf("%s: %d %s", path, code, body)
		}
		if got := givenTo(t, az, appsPath+"hello"); len(got) != 1 || got["greeting"] != "hi there" {
			t.Errorf("%s gave %v", path, got)
		}
		if !strings.Contains(e.logs.String(), `"msg":"secrets.removed","app":"hello","name":"other"`) {
			t.Errorf("%s says nothing in the log", path)
		}
	}
	e, _, f := newSandboxDeployAPI(t)
	unset(t, e)
	if code, _, raw := deployHello(t, e, deployBody(sandboxTOML, "v1")); code != 200 || strings.Contains(raw, "other") {
		t.Errorf("sandbox: %d %s", code, raw)
	}
	if env := f.bodies["sandboxes"][0]["environment"].(map[string]any); env["OTHER"] != nil || env["GREETING"] != "hi there" {
		t.Errorf("the sandbox got %v", env)
	}
}
