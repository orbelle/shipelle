package cli

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
)

type fakePutBack struct {
	health  string
	first   string
	refusal string
	newer   string
	problem string
	calls   []string
	bodies  []string
}

func (f *fakePutBack) deps(t *testing.T) deps {
	t.Helper()
	srv := newNamedHealthServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		if r.Method == "POST" {
			f.calls = append(f.calls, r.URL.Path)
			f.bodies = append(f.bodies, string(raw))
		}
		switch r.Method + " " + r.URL.Path {
		case "POST /v1/apps/web/releases/1/rollback":
			if strings.Contains(string(raw), `"revision":""`) {
				_, _ = io.WriteString(w, f.first)
				return
			}
			if f.refusal != "" {
				w.WriteHeader(409)
				_, _ = io.WriteString(w, `{"error":"`+f.refusal+`"}`)
				return
			}
			_, _ = io.WriteString(w, `{"revision":"web--d4","state":"done","sandbox":"box-1","group":"workers","problem":"`+f.problem+`"}`)
		case "POST /v1/apps/web/releases/9/rollback":
			w.WriteHeader(409)
			_, _ = io.WriteString(w, `{"error":"app web has no release v9 in env dev"}`)
		case "POST /v1/apps/web/rollback":
			if f.newer != "" {
				_, _ = io.WriteString(w, `{"serving":"`+f.newer+`","newer":"`+f.newer+`"}`)
				return
			}
			_, _ = io.WriteString(w, `{"serving":"web--d3","deactivated":true}`)
		case "GET /v1/apps/web":
			_, _ = io.WriteString(w, `{"env":"dev","app":{"name":"web","url":"https://web.example.com","revisions":[{"name":"web--d4","health":"`+f.health+`","state":"Running"}]}}`)
		default:
			w.WriteHeader(404)
			_, _ = io.WriteString(w, `{"error":"not found"}`)
		}
	}))
	t.Cleanup(srv.Close)
	return (&fakeRelease{srv: srv}).deps()
}

const (
	stagedAnswer   = `{"image":"reg.example/web:v1.0@sha256:aaa","revision":"web--d4","previous":"web--d3","state":"staged"}`
	buildingAnswer = `{"image":"reg.example/web@sha256:aaa","revision":"web--d4","previous":"web--d3","state":"building"}`
	presentSecrets = "it uses the present secrets of web, not those of the time of v1"
)

func TestReleasesRollback(t *testing.T) {
	f := &fakePutBack{health: "Healthy", first: stagedAnswer}
	code, out, errOut := runCmd(f.deps(t), "releases", "rollback", "v1", "-a", "web")
	if code != 0 || out != "put v1 of web back in env dev: revision web--d4 runs reg.example/web:v1.0@sha256:aaa and is healthy at https://web.example.com; "+presentSecrets+"\n" {
		t.Fatalf("%d %q %q", code, out, errOut)
	}
	if len(f.calls) != 2 || f.calls[1] != "/v1/apps/web/releases/1/rollback" || !strings.Contains(f.bodies[1], `"revision":"web--d4"`) {
		t.Fatalf("%v %v", f.calls, f.bodies)
	}
	code, out, _ = runCmd(f.deps(t), "releases", "rollback", "1", "-a", "web", "--json")
	var got map[string]any
	if err := json.Unmarshal([]byte(out), &got); code != 0 || err != nil || got["secrets"] != "present" || got["revision"] != "web--d4" || got["previous"] != "web--d3" || got["healthy"] != true || got["version"] != 1.0 {
		t.Fatalf("%d %s", code, out)
	}
}

func TestReleasesRollbackOfASandbox(t *testing.T) {
	f := &fakePutBack{first: buildingAnswer}
	code, out, errOut := runCmd(f.deps(t), "releases", "rollback", "v1", "-a", "web")
	if code != 0 || !strings.Contains(out, "sandbox box-1 in group workers is Running reg.example/web@sha256:aaa as web--d4") || !strings.Contains(out, presentSecrets) {
		t.Fatalf("%d %q %q", code, out, errOut)
	}
}

func TestReleasesRollbackThatFails(t *testing.T) {
	for name, c := range map[string]struct {
		fake fakePutBack
		want string
	}{
		"not healthy": {fakePutBack{health: "Unhealthy", first: stagedAnswer}, "revision web--d4 is not healthy"},
		"refused":     {fakePutBack{health: "Healthy", first: stagedAnswer, refusal: "secrets are not set"}, "could not take the traffic: shipelle server: secrets are not set"},
	} {
		code, out, errOut := runCmd(c.fake.deps(t), "releases", "rollback", "v1", "-a", "web")
		if code != 1 || out != "" || !strings.Contains(errOut, c.want) || !strings.Contains(errOut, "revision web--d3 serves all traffic; web--d4 is deactivated") || !strings.Contains(errOut, presentSecrets) {
			t.Errorf("%s: %d %q %q", name, code, out, errOut)
		}
		if last := len(c.fake.calls) - 1; c.fake.calls[last] != "/v1/apps/web/rollback" || c.fake.bodies[last] != `{"failed":"web--d4"}` {
			t.Errorf("%s: %v %v", name, c.fake.calls, c.fake.bodies)
		}
		code, out, _ = runCmd(c.fake.deps(t), "releases", "rollback", "v1", "-a", "web", "--json")
		var got map[string]any
		if err := json.Unmarshal([]byte(out), &got); code != 1 || err != nil || got["serving"] != "web--d3" || got["rolledBack"] != true {
			t.Errorf("%s: %d %s", name, code, out)
		}
	}
}

func TestReleasesRollbackLeavesTheTrafficToANewerChange(t *testing.T) {
	f := &fakePutBack{health: "Healthy", first: stagedAnswer, refusal: "a newer change took its place", newer: "web--d5"}
	code, out, errOut := runCmd(f.deps(t), "releases", "rollback", "v1", "-a", "web")
	if code != 1 || out != "" || !strings.Contains(errOut, "a newer change, revision web--d5, took its place and the traffic is left as it is: revision web--d5 serves") || strings.Contains(errOut, "rolled back") {
		t.Fatalf("%d %q %q", code, out, errOut)
	}
	code, out, _ = runCmd(f.deps(t), "releases", "rollback", "v1", "-a", "web", "--json")
	var got map[string]any
	if err := json.Unmarshal([]byte(out), &got); code != 1 || err != nil || got["serving"] != "web--d5" || got["rolledBack"] != false {
		t.Fatalf("%d %s", code, out)
	}
}

func TestReleasesRollbackThatLeavesAScheduleSaysSo(t *testing.T) {
	f := &fakePutBack{health: "Healthy", first: stagedAnswer, problem: "its schedules are not in line"}
	code, out, errOut := runCmd(f.deps(t), "releases", "rollback", "v1", "-a", "web")
	if code != 1 || out != "" || !strings.Contains(errOut, "v1 of web serves all traffic in env dev, but not all of it is put back: its schedules are not in line; "+presentSecrets) || len(f.calls) != 2 {
		t.Fatalf("%d %q %q %v", code, out, errOut, f.calls)
	}
	code, out, _ = runCmd(f.deps(t), "releases", "rollback", "v1", "-a", "web", "--json")
	var got map[string]any
	if err := json.Unmarshal([]byte(out), &got); code != 1 || err != nil || got["problem"] != f.problem || got["healthy"] != true {
		t.Fatalf("%d %s", code, out)
	}
}

func TestReleasesRollbackRefuses(t *testing.T) {
	f := &fakePutBack{}
	if code, out, errOut := runCmd(f.deps(t), "releases", "rollback", "v9", "-a", "web"); code != 1 || out != "" || !strings.Contains(errOut, "app web has no release v9") || len(f.calls) != 1 {
		t.Errorf("%d %q %q %v", code, out, errOut, f.calls)
	}
	if code, _, errOut := runCmd(f.deps(t), "releases", "rollback", "v1", "-a", "gone"); code != 1 || !strings.Contains(errOut, "app gone not found in env dev") {
		t.Errorf("%d %q", code, errOut)
	}
	f.calls = nil
	for _, args := range [][]string{{}, {"v1"}, {"-a", "web"}, {"latest", "-a", "web"}, {"v0", "-a", "web"}, {"v1", "-a", "Bad"}, {"v1", "-a", "web", "--timeout", "0s"}} {
		if code, _, _ := runCmd(f.deps(t), append([]string{"releases", "rollback"}, args...)...); code != 2 || len(f.calls) != 0 {
			t.Errorf("%v: %d %v", args, code, f.calls)
		}
	}
}
