package server

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"
)

const (
	sharedLimit = 2 * time.Second
	oldBox      = "diskimages/old-image sandboxes/old-box"
)

type heldDeploy struct {
	*apiEnv
	f       *fakeSandboxGroup
	logs    *lockedBuffer
	release func()
}

func holding(t *testing.T, kind string, listEnd bool, opts ...func(*Server)) *heldDeploy {
	h := &heldDeploy{logs: &lockedBuffer{}}
	h.apiEnv, _, h.f = newSandboxDeployAPI(t, append(opts, func(s *Server) {
		s.Log = slog.New(slog.NewJSONHandler(h.logs, nil))
		s.Sandboxes.HTTP = &http.Client{Timeout: sharedLimit}
	})...)
	hold := make(chan struct{})
	h.release = sync.OnceFunc(func() { close(hold) })
	t.Cleanup(h.release)
	h.f.hold[kind], h.f.listEnd = hold, listEnd
	h.f.add("diskimages", "old-image", "hello", "hello--d0", "")
	h.f.add("sandboxes", "old-box", "hello", "hello--d0", "old-image")
	return h
}

func (h *heldDeploy) posts(kind string) int {
	n := 0
	for _, c := range h.f.writes() {
		if c == "POST "+kind {
			n++
		}
	}
	return n
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); !ok(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("not in time: %s", what)
		}
	}
}

func listedAtBothTimes(t *testing.T, test func(*testing.T, bool)) {
	t.Run("listed from the start", func(t *testing.T) { test(t, false) })
	t.Run("listed at the end", func(t *testing.T) { test(t, true) })
}

func TestARequestThatAzureHoldsOpenEndsWithinOneCall(t *testing.T) {
	t.Parallel()
	for _, kind := range []string{"diskimages", "sandboxes"} {
		for name, listEnd := range map[string]bool{"listed from the start": false, "listed at the end": true} {
			h := holding(t, kind, listEnd)
			t.Run(kind+", "+name, func(t *testing.T) {
				t.Parallel()
				time.AfterFunc(sharedLimit+sharedLimit/2, h.release)
				code, res, raw := deployHello(t, h.apiEnv, stepBody(sandboxTOML, "", 30))
				if code != 200 || res["state"] != "done" || h.posts("diskimages") != 1 || h.posts("sandboxes") != 1 {
					t.Fatalf("%d %s after %v", code, raw, h.f.writes())
				}
				if got := h.f.left(); got != "diskimages/diskimages-new1 sandboxes/sandboxes-new2" {
					t.Errorf("left: %s", got)
				}
			})
		}
	}
}

func TestARequestThatOutlastsACallGoesOnInTheNext(t *testing.T) {
	t.Parallel()
	for _, kind := range []string{"diskimages", "sandboxes"} {
		for name, limits := range map[string]SandboxLimits{"no limit": {}, "a limit": {Count: 1}} {
			t.Run(kind+", "+name, func(t *testing.T) {
				listedAtBothTimes(t, func(t *testing.T, listEnd bool) {
					h := holding(t, kind, listEnd, limited(limits))
					h.s.waits.sandboxStep = shortStep
					rev := ""
					for range 3 {
						start := time.Now()
						code, res, raw := deployHello(t, h.apiEnv, stepBody(sandboxTOML, rev, 600))
						if code != 200 || res["state"] != "building" || (rev != "" && res["revision"] != rev) {
							t.Fatalf("%d %s", code, raw)
						}
						if took := time.Since(start); took > h.s.waits.sandboxStep+10*time.Second {
							t.Errorf("a call took %s", took)
						}
						rev = res["revision"].(string)
					}
					h.release()
					h.s.waits.sandboxStep = time.Minute
					code, res, raw := deployHello(t, h.apiEnv, stepBody(sandboxTOML, rev, 600))
					if code != 200 || res["state"] != "done" || res["revision"] != rev || h.posts("diskimages") != 1 || h.posts("sandboxes") != 1 {
						t.Fatalf("%d %s after %v", code, raw, h.f.writes())
					}
				})
			})
		}
	}
}

func TestWhatAzureMakesAfterTheDeployFailedIsRemoved(t *testing.T) {
	t.Parallel()
	for kind, want := range map[string]string{"diskimages": "the build of its disk image took longer than --timeout", "sandboxes": "creating it: not yet in time"} {
		t.Run(kind, func(t *testing.T) {
			listedAtBothTimes(t, func(t *testing.T, listEnd bool) {
				h := holding(t, kind, listEnd)
				code, _, raw := deployHello(t, h.apiEnv, stepBody(sandboxTOML, "", shortTimeout))
				if code != 502 || !strings.Contains(raw, want) || !strings.Contains(raw, "sandbox hello--d0 stays") || !strings.Contains(raw, "removes what still comes of that") {
					t.Errorf("%d %s", code, raw)
				}
				if h.f.left() != oldBox {
					t.Errorf("left after the failure: %s", h.f.left())
				}
				h.release()
				eventually(t, "the late one is removed", func() bool { return strings.Contains(h.logs.String(), `"removed":true`) })
				if h.f.left() != oldBox {
					t.Errorf("left at the end: %s", h.f.left())
				}
			})
		})
	}
}

func TestALaterCallThatCannotGoOnDropsTheOpenBuild(t *testing.T) {
	t.Parallel()
	h := holding(t, "diskimages", true)
	h.s.waits.sandboxStep = shortStep
	_, first, _ := deployHello(t, h.apiEnv, stepBody(sandboxTOML, "", 600))
	delete(h.fv.secrets, "hello--greeting")
	if code, _, raw := deployHello(t, h.apiEnv, stepBody(sandboxTOML, first["revision"].(string), 600)); code != 409 || !strings.Contains(raw, `"missing":["greeting"]`) {
		t.Fatalf("%d %s", code, raw)
	}
	h.release()
	eventually(t, "the late disk image is removed", func() bool { return strings.Contains(h.logs.String(), `"removed":true`) })
	if h.f.left() != oldBox {
		t.Errorf("left: %s", h.f.left())
	}
}

func TestALateDiskImageThatStaysIsLogged(t *testing.T) {
	t.Parallel()
	h := holding(t, "diskimages", true)
	h.f.refuse["DELETE diskimages"] = 500
	if code, _, raw := deployHello(t, h.apiEnv, stepBody(sandboxTOML, "", shortTimeout)); code != 502 {
		t.Fatalf("%d %s", code, raw)
	}
	h.release()
	rev := h.f.bodies["diskimages"][0]["labels"].(map[string]any)["shipelle-revision"].(string)
	eventually(t, "the log names the app and the revision", func() bool {
		return strings.Contains(h.logs.String(), `"msg":"app.deploy.late","app":"hello","type":"sandbox","revision":"`+rev+`","late":"disk image","error":"what Azure made of it`)
	})
}

func TestABuildThatTheServerLosesIsLogged(t *testing.T) {
	t.Parallel()
	h := holding(t, "diskimages", true)
	h.s.waits.sandboxStep = shortStep
	_, first, _ := deployHello(t, h.apiEnv, stepBody(sandboxTOML, "", 600))
	rev := first["revision"].(string)
	h.s.LogOpenPosts()
	if !strings.Contains(h.logs.String(), `"app":"hello","type":"sandbox","revision":"`+rev+`","late":"disk image","error":"the server stops`) {
		t.Errorf("when the server stops: %s", h.logs.String())
	}
	h.s.posts.forget(postKey{imagePost, rev})
	if code, _, raw := deployHello(t, h.apiEnv, stepBody(sandboxTOML, rev, 600)); code != 409 {
		t.Errorf("%d %s", code, raw)
	}
	if !strings.Contains(h.logs.String(), `"app":"hello","type":"sandbox","revision":"`+rev+`","error":"no such deploy is under way`) {
		t.Errorf("after the start: %s", h.logs.String())
	}
}

func TestADeployThatFailedWhileItWaitedForItsTurnMakesNoSandbox(t *testing.T) {
	t.Parallel()
	h := holding(t, "", false, limited(SandboxLimits{Count: 5}))
	h.s.Sandboxes.Creating.Lock()
	code, _, raw := deployHello(t, h.apiEnv, stepBody(sandboxTOML, "", shortTimeout))
	h.s.Sandboxes.Creating.Unlock()
	if code != 502 {
		t.Errorf("%d %s", code, raw)
	}
	eventually(t, "the turn is over", func() bool { return strings.Contains(h.logs.String(), "failed before the sandbox was made") })
	if h.posts("sandboxes") != 0 || h.f.left() != oldBox {
		t.Errorf("left %s after %v", h.f.left(), h.f.writes())
	}
}

func TestADeployGoesOnOnlyWithARevisionOfItsOwnApp(t *testing.T) {
	t.Parallel()
	hold := func(t *testing.T, app string) (*heldDeploy, func(string, string) (int, map[string]any, string), string) {
		h := holding(t, "diskimages", false)
		h.fv.secrets[app+"--greeting"] = h.fv.secrets["hello--greeting"]
		deploy := func(name, revision string) (int, map[string]any, string) {
			config := strings.Replace(sandboxTOML, `name = "hello"`, `name = "`+name+`"`, 1)
			code, raw := h.call(t, "POST", "/v1/apps/"+name+"/deploy", h.is.sign("k1", claims(nil)), stepBody(config, revision, 600))
			var res map[string]any
			_ = json.Unmarshal([]byte(raw), &res)
			return code, res, raw
		}
		h.s.waits.sandboxStep = shortStep
		code, res, raw := deploy(app, "")
		rev, _ := res["revision"].(string)
		if code != 200 || res["state"] != "building" || !strings.HasPrefix(rev, app+"--") {
			t.Fatalf("%d %s", code, raw)
		}
		eventually(t, "Azure has the request for the disk image", func() bool { return h.posts("diskimages") == 1 })
		return h, deploy, rev
	}
	for _, app := range []string{"other", "hello-admin"} {
		t.Run(app, func(t *testing.T) {
			h, deploy, rev := hold(t, app)
			h.f.mu.Lock()
			h.f.calls = nil
			h.f.mu.Unlock()
			code, _, refusal := deploy("hello", rev)
			if code != 400 || strings.Contains(refusal, app) {
				t.Errorf("%d %s", code, refusal)
			}
			if code, _, raw := deploy("hello", app+"--dgone"); code != 400 || raw != refusal {
				t.Errorf("a revision that does not exist: %d %s, want %s", code, raw, refusal)
			}
			h.f.mu.Lock()
			calls := strings.Join(h.f.calls, ", ")
			h.f.mu.Unlock()
			if calls != "GET sandboxes, GET sandboxes" {
				t.Errorf("more than the check of the path of each request: %s", calls)
			}
			h.release()
			h.s.waits.sandboxStep = time.Minute
			if code, res, raw := deploy(app, rev); code != 200 || res["state"] != "done" || res["revision"] != rev || h.posts("sandboxes") != 1 {
				t.Errorf("the build of %s: %d %s after %v", app, code, raw, h.f.writes())
			}
		})
	}
}
