package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"

	"github.com/orbelle/shipelle/internal/auth"
)

const (
	oldDigest = "sha256:1111111111111111111111111111111111111111111111111111111111111111"
	newDigest = "sha256:2222222222222222222222222222222222222222222222222222222222222222"
)

type fakeACR struct {
	mu        sync.Mutex
	srv       *httptest.Server
	images    map[string]bool
	digest    string
	exchange  int
	manifest  int
	clientIDs []string
	calls     []string
	scopes    []string
	services  []string
	accepts   []string
}

func newFakeACR(t *testing.T, images ...string) *fakeACR {
	f := &fakeACR{images: map[string]bool{}, digest: newDigest}
	for _, i := range images {
		f.images[i] = true
	}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.calls = append(f.calls, r.Method+" "+r.URL.Path)
		_ = r.ParseForm()
		switch {
		case r.Method == "POST" && r.URL.Path == "/oauth2/exchange":
			f.services = append(f.services, r.PostForm.Get("service"))
			if f.exchange != 0 {
				w.WriteHeader(f.exchange)
				return
			}
			if r.PostForm.Get("grant_type") != "access_token" || r.PostForm.Get("access_token") != "aad-pull-client" {
				w.WriteHeader(401)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]string{"refresh_token": "refresh"})
		case r.Method == "POST" && r.URL.Path == "/oauth2/token":
			f.scopes = append(f.scopes, r.PostForm.Get("scope"))
			if r.PostForm.Get("grant_type") != "refresh_token" || r.PostForm.Get("refresh_token") != "refresh" {
				w.WriteHeader(401)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]string{"access_token": "pull"})
		case r.Method == "HEAD" && strings.HasPrefix(r.URL.Path, "/v2/"):
			f.accepts = append(f.accepts, r.Header.Get("Accept"))
			if r.Header.Get("Authorization") != "Bearer pull" {
				w.WriteHeader(401)
				return
			}
			if f.manifest != 0 {
				w.WriteHeader(f.manifest)
				return
			}
			ref := strings.Replace(strings.TrimPrefix(r.URL.Path, "/v2/"), "/manifests/", ":", 1)
			if !f.images[ref] {
				w.WriteHeader(404)
				return
			}
			if f.digest != "" {
				w.Header().Set("Docker-Content-Digest", f.digest)
			}
			w.WriteHeader(200)
		default:
			w.WriteHeader(405)
		}
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeACR) check() ImageCheck {
	return ImageCheck{
		HTTP: f.srv.Client(),
		URL:  func(string) string { return f.srv.URL },
		Tokens: func(clientID string) auth.TokenSource {
			f.mu.Lock()
			f.clientIDs = append(f.clientIDs, clientID)
			f.mu.Unlock()
			return staticTokens("aad-" + clientID)
		},
	}
}

func newReleaseAPI(t *testing.T, acr *fakeACR) (*apiEnv, *fakeARM) {
	return newOperateAPIWith(t, "web", func(s *Server) { s.Images = acr.check() })
}

func TestReleasePatchesOnlyItsOwnImage(t *testing.T) {
	t.Parallel()
	acr := newFakeACR(t, "shipelle:v0.1.40")
	e, fa := newReleaseAPI(t, acr)
	tok := e.is.sign("k1", claims(nil))
	code, body := e.call(t, "POST", "/v1/release", tok, `{"tag":"v0.1.40"}`)
	if code != 200 || !strings.Contains(body, `"to":"reg.azurecr.io/shipelle:v0.1.40@`+newDigest+`"`) || !strings.Contains(body, `"from":"reg.azurecr.io/shipelle:v0.1.37"`) || !strings.Contains(body, `"app":"web"`) {
		t.Fatalf("release: %d %s", code, body)
	}
	if got := strings.Join(fa.calls, ","); got != "GET /providers/Microsoft.App/containerApps/web,PATCH /providers/Microsoft.App/containerApps/web" {
		t.Fatalf("calls: %s", got)
	}
	var patch map[string]any
	if err := json.Unmarshal([]byte(fa.bodies[1]), &patch); err != nil {
		t.Fatal(err)
	}
	if len(patch) != 1 || patch["identity"] != nil {
		t.Fatalf("patch carries more than properties: %s", fa.bodies[1])
	}
	props := patch["properties"].(map[string]any)
	if len(props) != 1 {
		t.Fatalf("patch touches more than the template: %s", fa.bodies[1])
	}
	tmpl := props["template"].(map[string]any)
	if len(tmpl) != 1 {
		t.Fatalf("patch touches more than containers: %s", fa.bodies[1])
	}
	cs := tmpl["containers"].([]any)
	first, second := cs[0].(map[string]any), cs[1].(map[string]any)
	if len(cs) != 2 || first["image"] != "reg.azurecr.io/shipelle:v0.1.40@"+newDigest || first["name"] != "shipelle" || first["command"].([]any)[0] != "/shipelle-server" || len(first["env"].([]any)) != 1 || second["image"] != "reg.azurecr.io/side:v1" {
		t.Fatalf("containers not preserved: %s", fa.bodies[1])
	}
	if !strings.Contains(e.logs.String(), `"msg":"app.release","caller":"dev@example.com"`) || !strings.Contains(e.logs.String(), `"to":"reg.azurecr.io/shipelle:v0.1.40@`+newDigest+`"`) {
		t.Fatalf("no audit line:\n%s", e.logs.String())
	}
}

func TestReleaseChecksAsThePullIdentity(t *testing.T) {
	t.Parallel()
	acr := newFakeACR(t, "shipelle:v0.1.40")
	e, _ := newReleaseAPI(t, acr)
	if code, body := e.call(t, "POST", "/v1/release", e.is.sign("k1", claims(nil)), `{"tag":"v0.1.40"}`); code != 200 {
		t.Fatalf("release: %d %s", code, body)
	}
	if strings.Join(acr.clientIDs, ",") != "pull-client" {
		t.Fatalf("token asked for %v, not the registry's pull identity", acr.clientIDs)
	}
	if strings.Join(acr.calls, ",") != "POST /oauth2/exchange,POST /oauth2/token,HEAD /v2/shipelle/manifests/v0.1.40" {
		t.Fatalf("registry calls: %v", acr.calls)
	}
	if acr.services[0] != "reg.azurecr.io" || acr.scopes[0] != "repository:shipelle:pull" {
		t.Fatalf("service %v, scope %v", acr.services, acr.scopes)
	}
	for _, want := range []string{"application/vnd.oci.image.index.v1+json", "application/vnd.docker.distribution.manifest.v2+json"} {
		if !strings.Contains(acr.accepts[0], want) {
			t.Fatalf("manifest Accept lacks %s: %q", want, acr.accepts[0])
		}
	}
}

func TestReleaseRefusesImageNotInRegistry(t *testing.T) {
	t.Parallel()
	acr := newFakeACR(t, "shipelle:v0.1.39", "other/shipelle:v0.1.40")
	e, fa := newReleaseAPI(t, acr)
	code, body := e.call(t, "POST", "/v1/release", e.is.sign("k1", claims(nil)), `{"tag":"v0.1.40"}`)
	if code != 409 || !strings.Contains(body, "image reg.azurecr.io/shipelle:v0.1.40 is not in the registry: its tag build has not pushed it; nothing released") {
		t.Fatalf("release of an unbuilt tag: %d %s", code, body)
	}
	if strings.Join(fa.calls, ",") != "GET /providers/Microsoft.App/containerApps/web" {
		t.Fatalf("ARM calls for a refused release: %v", fa.calls)
	}
	if !strings.Contains(e.logs.String(), `"msg":"app.release refused"`) || strings.Contains(e.logs.String(), `"msg":"app.release","caller"`) {
		t.Fatalf("logs:\n%s", e.logs.String())
	}
}

func TestReleaseFailsClosedWhenRegistryUnreadable(t *testing.T) {
	t.Parallel()
	for name, set := range map[string]func(*fakeACR){
		"exchange refused": func(f *fakeACR) { f.exchange = 401 },
		"manifest error":   func(f *fakeACR) { f.manifest = 500 },
	} {
		acr := newFakeACR(t, "shipelle:v0.1.40")
		set(acr)
		e, fa := newReleaseAPI(t, acr)
		code, body := e.call(t, "POST", "/v1/release", e.is.sign("k1", claims(nil)), `{"tag":"v0.1.40"}`)
		if code != 502 || !strings.Contains(body, "could not tell whether image reg.azurecr.io/shipelle:v0.1.40 is in the registry") || !strings.Contains(body, "nothing released") {
			t.Fatalf("%s: %d %s", name, code, body)
		}
		if len(fa.calls) != 1 {
			t.Fatalf("%s: ARM calls %v", name, fa.calls)
		}
	}
	e, fa := newOperateAPIAs(t, "web")
	code, body := e.call(t, "POST", "/v1/release", e.is.sign("k1", claims(nil)), `{"tag":"v0.1.40"}`)
	if code != 502 || !strings.Contains(body, "no registry check configured") || len(fa.calls) != 1 {
		t.Fatalf("no image check: %d %s %v", code, body, fa.calls)
	}
}

func TestReleaseRefusesATagWithoutAValidDigest(t *testing.T) {
	t.Parallel()
	for name, digest := range map[string]string{
		"none":      "",
		"short":     "sha256:abcd",
		"long":      newDigest + "2",
		"uppercase": "sha256:" + strings.Repeat("A", 64),
		"sha512":    "sha512:" + strings.Repeat("a", 128),
	} {
		acr := newFakeACR(t, "shipelle:v0.1.40")
		acr.digest = digest
		e, fa := newReleaseAPI(t, acr)
		code, body := e.call(t, "POST", "/v1/release", e.is.sign("k1", claims(nil)), `{"tag":"v0.1.40"}`)
		if code != 502 || !strings.Contains(body, "image reg.azurecr.io/shipelle:v0.1.40 cannot be pinned: the registry gave no valid sha256 digest for the tag; nothing released") {
			t.Errorf("%s: %d %s", name, code, body)
		}
		if strings.Join(fa.calls, ",") != "GET /providers/Microsoft.App/containerApps/web" {
			t.Errorf("%s: ARM calls %v", name, fa.calls)
		}
		if !strings.Contains(e.logs.String(), `"msg":"app.release refused"`) || strings.Contains(e.logs.String(), `"msg":"app.release","caller"`) {
			t.Errorf("%s: logs:\n%s", name, e.logs.String())
		}
	}
}

func TestReleaseWorksFromATagADigestOrBoth(t *testing.T) {
	t.Parallel()
	for _, from := range []string{
		"reg.azurecr.io/shipelle:v0.1.37",
		"reg.azurecr.io/shipelle@" + oldDigest,
		"reg.azurecr.io/shipelle:v0.1.37@" + oldDigest,
	} {
		e, fa := newReleaseAPI(t, newFakeACR(t, "shipelle:v0.1.40"))
		fa.image = from
		code, body := e.call(t, "POST", "/v1/release", e.is.sign("k1", claims(nil)), `{"tag":"v0.1.40"}`)
		if code != 200 || !strings.Contains(body, `"from":"`+from+`"`) {
			t.Errorf("from %s: %d %s", from, code, body)
			continue
		}
		if len(fa.bodies) != 2 || !strings.Contains(fa.bodies[1], `"image":"reg.azurecr.io/shipelle:v0.1.40@`+newDigest+`"`) {
			t.Errorf("from %s: patches %v", from, fa.bodies)
		}
	}
}

func TestDocsSayReleaseKeepsTheDigest(t *testing.T) {
	t.Parallel()
	b, err := os.ReadFile("../../docs/install.md")
	if err != nil {
		t.Fatal(err)
	}
	install, settings := string(b), settingsDoc(t)
	server, update := docSection(install, "8. The server"), docSection(install, "11. Update and go back")
	for name, c := range map[string]struct{ section, want string }{
		"settings.md":        {docSection(settings, "Running a server"), "sets the image of the server's own app to the tag and the digest"},
		"install.md, update": {update, "sets its own image to the tag and the digest"},
	} {
		if !strings.Contains(c.section, c.want) {
			t.Errorf("%s lacks %q", name, c.want)
		}
	}
	for name, section := range map[string]string{"8": server, "11": update} {
		for _, want := range []string{
			"If your infrastructure code owns ",
			"choose one of two ways",
			"- **The code updates the server.** ",
			"holds the tag and the digest, and does not ignore changes to the image",
			"never run `shipelle release`",
			"- **`shipelle release` updates the server.** ",
			"ignores changes to the image after the first install",
		} {
			if !strings.Contains(section, want) {
				t.Errorf("section %s of install.md lacks %q", name, want)
			}
		}
	}
}

func TestReleaseNeedsThePullIdentity(t *testing.T) {
	t.Parallel()
	app := serverApp{}
	if _, _, ok := app.pullClient("reg.azurecr.io"); ok {
		t.Fatal("an app with no registries has a pull identity")
	}
	raw := `{"identity":{"userAssignedIdentities":{"/subs/x/resourcegroups/rg/providers/Microsoft.ManagedIdentity/userAssignedIdentities/pull":{"clientId":"cid"},"/subs/x/rg/other":{"clientId":"other"}}},"properties":{"configuration":{"registries":[{"server":"other.azurecr.io","identity":"/subs/x/rg/other"},{"server":"reg.azurecr.io","identity":"/subs/x/resourceGroups/rg/providers/Microsoft.ManagedIdentity/userAssignedIdentities/pull"}]}}}`
	if err := json.Unmarshal([]byte(raw), &app); err != nil {
		t.Fatal(err)
	}
	if server, cid, ok := app.pullClient("reg.azurecr.io:443"); !ok || server != "reg.azurecr.io" || cid != "cid" {
		t.Fatalf("pullClient: %q %q %v", server, cid, ok)
	}
	if _, _, ok := app.pullClient("elsewhere.azurecr.io"); ok {
		t.Fatal("a pull identity for a registry the app does not name")
	}
}

func TestReleaseRefuses(t *testing.T) {
	t.Parallel()
	e, fa := newOperateAPIAs(t, "web")
	tok := e.is.sign("k1", claims(nil))
	for _, b := range []string{`{"tag":"main"}`, `{"tag":"v1.2"}`, `{"tag":"v1.2.3;x"}`, `{}`, `x`} {
		if code, _ := e.call(t, "POST", "/v1/release", tok, b); code != 400 {
			t.Errorf("tag %s: %d", b, code)
		}
	}
	outsider := e.is.sign("k1", claims(outsider))
	if code, _ := e.call(t, "POST", "/v1/release", outsider, `{"tag":"v0.1.40"}`); code != 403 {
		t.Errorf("outsider: %d", code)
	}
	unnamed, fb := newOperateAPIAs(t, "")
	if code, body := unnamed.call(t, "POST", "/v1/release", unnamed.is.sign("k1", claims(nil)), `{"tag":"v0.1.40"}`); code != 409 || !strings.Contains(body, "CONTAINER_APP_NAME") {
		t.Errorf("no self: %d %s", code, body)
	}
	if len(fa.calls) != 0 || len(fb.calls) != 0 {
		t.Fatalf("ARM called for a refused release: %v %v", fa.calls, fb.calls)
	}
}

func TestServerImage(t *testing.T) {
	t.Parallel()
	for in, want := range map[string][2]string{
		"reg.azurecr.io/shipelle:v0.1.37":         {"shipelle", "reg.azurecr.io/shipelle:v9.9.9"},
		"reg.azurecr.io/orbelle/shipelle:v0.1.37": {"orbelle/shipelle", "reg.azurecr.io/orbelle/shipelle:v9.9.9"},
		"reg.azurecr.io/shipelle":                 {"shipelle", "reg.azurecr.io/shipelle:v9.9.9"},
		"reg.azurecr.io:443/shipelle:v1":          {"shipelle", "reg.azurecr.io:443/shipelle:v9.9.9"},
		"reg.azurecr.io/shipelle@sha256:abcd":     {"shipelle", "reg.azurecr.io/shipelle:v9.9.9"},
		"reg.azurecr.io/shipelle:v1@sha256:abcd":  {"shipelle", "reg.azurecr.io/shipelle:v9.9.9"},
		"localhost/shipelle:v1":                   {"shipelle", "localhost/shipelle:v9.9.9"},
	} {
		if _, repo, got, ok := serverImage(in, "v9.9.9"); !ok || repo != want[0] || got != want[1] {
			t.Errorf("serverImage(%q) = %q %q %v, want %q %q", in, repo, got, ok, want[0], want[1])
		}
	}
	for _, in := range []string{"", "shipelle:v1", "library/shipelle:v1", "/shipelle:v1", "reg.azurecr.io/", "reg.azurecr.io/:v1"} {
		if _, _, got, ok := serverImage(in, "v1.0.0"); ok {
			t.Errorf("serverImage(%q) = %q, want a refusal", in, got)
		}
	}
}

func TestImageCheckTokenError(t *testing.T) {
	t.Parallel()
	c := ImageCheck{Tokens: func(string) auth.TokenSource { return tokenError{errors.New("no identity endpoint")} }}
	if _, err := c.Digest(context.Background(), "reg.azurecr.io", "cid", "shipelle", "v1.0.0"); err == nil || !strings.Contains(err.Error(), "no identity endpoint") || errors.Is(err, errImageAbsent) {
		t.Fatalf("token error: %v", err)
	}
}

func TestHealthzVersion(t *testing.T) {
	t.Parallel()
	s := &Server{Env: "dev", Version: "v0.1.40"}
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"version":"v0.1.40"`) || !strings.Contains(rec.Body.String(), `"status":"ok"`) {
		t.Fatalf("%d %s", rec.Code, rec.Body.String())
	}
}
