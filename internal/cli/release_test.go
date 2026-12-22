package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/orbelle/shipelle/internal/auth"
)

type fakeRelease struct {
	mu       sync.Mutex
	versions []string
	health   int
	status   int
	requests []string
	bodies   []string
	refusal  string
	srv      *httptest.Server
}

func newFakeRelease(t *testing.T, versions ...string) *fakeRelease {
	f := &fakeRelease{versions: versions}
	f.srv = newNamedHealthServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.requests = append(f.requests, r.Method+" "+r.URL.Path)
		switch {
		case r.Method == "POST" && r.URL.Path == "/v1/release":
			var b struct {
				Tag string `json:"tag"`
			}
			_ = json.NewDecoder(r.Body).Decode(&b)
			f.bodies = append(f.bodies, b.Tag)
			if f.status != 0 {
				w.WriteHeader(f.status)
				msg := f.refusal
				if msg == "" {
					msg = "caller is not in the developers group"
				}
				_ = json.NewEncoder(w).Encode(map[string]string{"error": msg})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"app": "shipelle", "tag": b.Tag, "from": "reg/shipelle:v0.1.37", "to": "reg/shipelle:" + b.Tag, "state": "accepted"})
		case r.Method == "GET" && r.URL.Path == "/healthz":
			i := f.health
			if i >= len(f.versions) {
				i = len(f.versions) - 1
			}
			f.health++
			_ = json.NewEncoder(w).Encode(map[string]string{"status": "ok", "env": "dev", "version": f.versions[i]})
		default:
			w.WriteHeader(404)
		}
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeRelease) deps() deps {
	env := map[string]string{"SHIPELLE_SERVER_URL": f.srv.URL + "/"}
	clock := time.Date(2026, 11, 23, 6, 0, 0, 0, time.UTC)
	return deps{
		stdin:  strings.NewReader(""),
		http:   f.srv.Client(),
		getenv: func(k string) string { return env[k] },
		serverTokens: func() (auth.TokenSource, error) {
			return auth.Static("server-token"), nil
		},
		now: func() time.Time { return clock },
		wait: func(_ context.Context, d time.Duration) bool {
			clock = clock.Add(d)
			return true
		},
	}
}

func runRelease(d deps, args ...string) (int, string, string) {
	var out, errOut bytes.Buffer
	code := runWith(d, append([]string{"release"}, args...), &out, &errOut)
	return code, out.String(), errOut.String()
}

func TestReleaseWaitsForTheVersion(t *testing.T) {
	f := newFakeRelease(t, "v0.1.37", "v0.1.37", "v0.1.40")
	code, out, errOut := runRelease(f.deps(), "v0.1.40")
	if code != 0 || !strings.Contains(out, "released v0.1.40: the shipelle server in env dev reports it (was reg/shipelle:v0.1.37)") {
		t.Fatalf("%d %q %q", code, out, errOut)
	}
	if f.bodies[0] != "v0.1.40" || f.health != 3 {
		t.Fatalf("bodies %v, health polls %d", f.bodies, f.health)
	}
}

func TestReleaseJSON(t *testing.T) {
	f := newFakeRelease(t, "v0.1.40")
	code, out, _ := runRelease(f.deps(), "v0.1.40", "--json")
	var res map[string]any
	if err := json.Unmarshal([]byte(out), &res); err != nil || code != 0 {
		t.Fatalf("%d %q %v", code, out, err)
	}
	if res["app"] != "shipelle" || res["to"] != "reg/shipelle:v0.1.40" || res["version"] != "v0.1.40" || res["live"] != true || res["env"] != "dev" {
		t.Fatalf("%v", res)
	}
}

func TestReleaseTimesOut(t *testing.T) {
	f := newFakeRelease(t, "v0.1.37")
	code, out, errOut := runRelease(f.deps(), "v0.1.40", "--timeout", "1m", "--json")
	if code != 1 || !strings.Contains(errOut, `still reports version "v0.1.37" after 1m0s, not v0.1.40`) || !strings.Contains(out, `"live": false`) {
		t.Fatalf("%d %q %q", code, out, errOut)
	}
}

func TestReleaseNoWait(t *testing.T) {
	f := newFakeRelease(t, "v0.1.37")
	code, out, _ := runRelease(f.deps(), "v0.1.40", "--no-wait")
	if code != 0 || !strings.Contains(out, "releasing v0.1.40") || f.health != 0 {
		t.Fatalf("%d %q health %d", code, out, f.health)
	}
}

func TestReleaseRefuses(t *testing.T) {
	f := newFakeRelease(t, "v0.1.37")
	for _, args := range [][]string{{"main"}, {"v1.2"}, {}, {"v1.2.3", "v1.2.4"}} {
		if code, _, _ := runRelease(f.deps(), args...); code != 2 {
			t.Errorf("%v: %d", args, code)
		}
	}
	if len(f.requests) != 0 {
		t.Fatalf("called the server for a bad tag: %v", f.requests)
	}
	for _, status := range []int{403, 409} {
		f.status = status
		code, _, errOut := runRelease(f.deps(), "v0.1.40")
		if code != 1 || !strings.Contains(errOut, "developers group") {
			t.Fatalf("%d: %d %q", status, code, errOut)
		}
	}
}

func TestReleaseOfAnUnbuiltTagFails(t *testing.T) {
	f := newFakeRelease(t, "v0.1.37")
	f.status = 409
	f.refusal = "image reg/shipelle:v0.1.40 is not in the registry: its tag build has not pushed it; nothing released"
	code, out, errOut := runRelease(f.deps(), "v0.1.40", "--json")
	if code != 1 || out != "" || !strings.Contains(errOut, "shipelle: release v0.1.40: ") || !strings.Contains(errOut, "is not in the registry: its tag build has not pushed it; nothing released") {
		t.Fatalf("%d %q %q", code, out, errOut)
	}
	if f.health != 0 {
		t.Fatalf("waited on a refused release: %d health polls", f.health)
	}
}
