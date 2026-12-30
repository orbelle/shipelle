package server

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/orbelle/shipelle/internal/azfake"
)

const helloDelete = "DELETE " + appsPath + "hello"

type refusingVault struct {
	next   http.RoundTripper
	refuse func(*http.Request) bool
}

func (v refusingVault) RoundTrip(r *http.Request) (*http.Response, error) {
	if v.refuse(r) {
		return &http.Response{StatusCode: http.StatusForbidden, Status: "403 Forbidden", Header: http.Header{}, Body: http.NoBody, Request: r}, nil
	}
	return v.next.RoundTrip(r)
}

type goneApp struct {
	*apiEnv
	az          *azfake.Server
	dp          *fakeDataPlane
	boxes       *fakeSandboxGroup
	refuseVault func(*http.Request) bool
}

func newGoneApp(t *testing.T, sandboxGroups bool) *goneApp {
	t.Helper()
	g := &goneApp{dp: newFakeDataPlane(t), refuseVault: func(*http.Request) bool { return false }}
	with := func(s *Server) {
		withStorage(s)
		s.Registry = Registry{Server: testRegistry, DataURL: g.dp.srv.URL, HTTP: g.dp.srv.Client(), Every: time.Millisecond, Now: func() time.Time { return regNow }}
		s.TokenCache = NewTokenCache()
		s.Vault.HTTP = &http.Client{Transport: refusingVault{s.Vault.HTTP.Transport, func(r *http.Request) bool { return g.refuseVault(r) }}}
	}
	if sandboxGroups {
		g.apiEnv, g.az, g.boxes = newSandboxDeployAPI(t, with)
	} else {
		g.apiEnv, g.az = newDeployAPI(t, "shipelle", with)
	}
	delete(g.fv.secrets, "hello--greeting")
	delete(g.fv.secrets, "hello--other")
	g.az.ARM[regPath+"/generateCredentials"] = `{"username":"shipelledel-x","passwords":[{"name":"password1","value":"s3cret-del"}]}`
	g.az.ARM[stKeysPath] = `{"keys":[{"keyName":"key1","value":"` + fakeAccountKey + `","permissions":"FULL"}]}`
	g.az.ARM[stSharesPath] = `{"value":[]}`
	g.az.Fail[helloDelete] = http.StatusNoContent
	return g
}

func (g *goneApp) destroyHello(t *testing.T) (int, string) {
	t.Helper()
	return g.call(t, "DELETE", "/v1/apps/hello", g.is.sign("k1", claims(nil)), `{"confirm":"hello"}`)
}

func (g *goneApp) addVolume() {
	g.az.ARM[stSharesPath] = `{"value":[{"name":"hello-data"}]}`
	g.az.ARM[stSharesPath+"/hello-data"] = ownShare("data")
	g.az.ARM[envStoragesDir+"/hello-data"] = ownStorage("hello-data")
}

func eachGroupSetting(t *testing.T, run func(t *testing.T, sandboxGroups bool)) {
	t.Run("with sandbox groups", func(t *testing.T) { run(t, true) })
	t.Run("without sandbox groups", func(t *testing.T) { run(t, false) })
}

func TestDestroyOfAGoneAppIsNotFoundWhenAzureAnswers204(t *testing.T) {
	t.Parallel()
	eachGroupSetting(t, func(t *testing.T, sandboxGroups bool) {
		g := newGoneApp(t, sandboxGroups)
		code, body := g.destroyHello(t)
		if code != 404 || !strings.Contains(body, "app hello not found in env dev") {
			t.Fatalf("204: %d %s", code, body)
		}
		if strings.Contains(g.logs.String(), `"msg":"app.destroy"`) {
			t.Errorf("a destroy that removed nothing is recorded:\n%s", g.logs.String())
		}
		delete(g.az.Fail, helloDelete)
		if c, b := g.destroyHello(t); c != code || b != body {
			t.Errorf("404 gives %d %s, 204 gives %d %s", c, b, code, body)
		}
	})
}

func TestDestroyNamesWhatAGoneAppLeftWhenAzureAnswers204(t *testing.T) {
	t.Parallel()
	leftovers := map[string]func(t *testing.T, g *goneApp) string{
		"sandbox": func(t *testing.T, g *goneApp) string {
			g.boxes.add("sandboxes", "box-1", "hello", "hello--d0", "x")
			return `"sandboxRemoved":["box-1"]`
		},
		"disk image": func(t *testing.T, g *goneApp) string {
			g.boxes.add("diskimages", "disk-1", "hello", "hello--d0", "")
			return `"sandboxRemoved":["disk-1"]`
		},
		"secret": func(t *testing.T, g *goneApp) string {
			seedSecrets(g.fv, "hello--left")
			return `"secretsRemoved":["left"]`
		},
		"repository": func(t *testing.T, g *goneApp) string {
			g.dp.repos["apps/hello"] = true
			return `"repositoryRemoved":"exampleregistry.azurecr.io/apps/hello"`
		},
		"deploy token": func(t *testing.T, g *goneApp) string {
			tok := (&tokenEnv{apiEnv: g.apiEnv}).create(t, "hello", "")
			return `"tokensRevoked":["` + tok["id"] + `"]`
		},
		"volume": func(t *testing.T, g *goneApp) string {
			g.addVolume()
			return `"volumesRemoved":["data"]`
		},
	}
	for name, leave := range leftovers {
		t.Run(name, func(t *testing.T) {
			g := newGoneApp(t, true)
			want := leave(t, g)
			code, body := g.destroyHello(t)
			if code != 200 || !strings.Contains(body, `"destroyed":true`) || !strings.Contains(body, `"state":"done"`) || !strings.Contains(body, want) {
				t.Fatalf("%d %s, want %s", code, body, want)
			}
			g.az.ARM[stSharesPath] = `{"value":[]}`
			if code, body := g.destroyHello(t); code != 404 {
				t.Errorf("again, with nothing left: %d %s", code, body)
			}
		})
	}
}

func TestDestroyOfAnAppThatIsThereSaysDestroyed(t *testing.T) {
	t.Parallel()
	for status, state := range map[int]string{200: "done", 202: "accepted", 204: "done"} {
		eachGroupSetting(t, func(t *testing.T, sandboxGroups bool) {
			g := newGoneApp(t, sandboxGroups)
			g.az.ARM[appsPath+"hello"] = ourHello
			g.az.Fail[helloDelete] = status
			code, body := g.destroyHello(t)
			if code != 200 || !strings.Contains(body, `"destroyed":true`) || !strings.Contains(body, `"state":"`+state+`"`) {
				t.Errorf("%d: %d %s", status, code, body)
			}
		})
	}
}

func TestDestroyOfAGoneAppNamesAProblem(t *testing.T) {
	t.Parallel()
	problems := map[string]struct {
		cause func(g *goneApp)
		want  string
	}{
		"sandboxes":   {func(g *goneApp) { g.boxes.refuse["GET sandboxes"] = 500 }, "could not be read"},
		"disk images": {func(g *goneApp) { g.boxes.refuse["GET diskimages"] = 500 }, "the disk images of hello could not be read"},
		"secrets": {func(g *goneApp) {
			seedSecrets(g.fv, "hello--stuck")
			g.refuseVault = func(r *http.Request) bool {
				return r.Method == http.MethodDelete && strings.HasSuffix(r.URL.Path, "/hello--stuck")
			}
		}, "its secrets stuck are not removed"},
		"vault list":     {func(g *goneApp) { g.refuseVault = func(r *http.Request) bool { return r.Method == http.MethodGet } }, "its deploy tokens are not all revoked"},
		"repository":     {func(g *goneApp) { g.dp.tokenStatus = http.StatusForbidden }, "its registry repository exampleregistry.azurecr.io/apps/hello is not removed"},
		"push scope map": {func(g *goneApp) { g.az.Fail["GET "+regPath+"/tokens"] = 403 }, "its push scope map shipelle-app-hello-push is not removed"},
		"volume list":    {func(g *goneApp) { g.az.Fail["GET "+stSharesPath] = 403 }, "its volumes are not all removed"},
		"volume": {func(g *goneApp) {
			g.addVolume()
			g.az.Fail["DELETE "+stSharesPath+"/hello-data"] = 500
		}, "its volumes data are not removed"},
	}
	for name, p := range problems {
		for _, azure := range []int{204, 404} {
			t.Run(name+" "+itoa(azure), func(t *testing.T) {
				g := newGoneApp(t, true)
				g.az.Fail[helloDelete] = azure
				p.cause(g)
				code, body := g.destroyHello(t)
				if code != 502 || !strings.Contains(body, p.want) || strings.Contains(body, "not found in env") {
					t.Errorf("%d %s, want 502 and %q", code, body, p.want)
				}
			})
		}
	}
}
