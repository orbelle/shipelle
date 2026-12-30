package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"
)

type fakeCanary struct {
	fails   time.Duration
	first   string
	refuses map[string]string
	problem string
	undone  string
	at      func() time.Time
	start   time.Time
	calls   []string
	shared  time.Time
	all     time.Time
}

func (f *fakeCanary) deps(t *testing.T) deps {
	t.Helper()
	srv := newNamedHealthServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "POST /v1/apps/hello/canary":
			var b struct {
				Tag, Config, Revision string
				Share                 int
			}
			_ = json.NewDecoder(r.Body).Decode(&b)
			call := fmt.Sprintf("%s %q %d", b.Tag, b.Revision, b.Share)
			f.calls = append(f.calls, call)
			if msg := f.refuses[call]; msg != "" {
				w.WriteHeader(409)
				_, _ = io.WriteString(w, `{"error":"`+msg+`"}`)
				return
			}
			state := "done"
			switch {
			case b.Revision == "":
				state = f.first
			case b.Share > 0:
				f.shared = f.at()
			default:
				f.all = f.at()
			}
			_, _ = io.WriteString(w, `{"image":"reg.example/hello:v2","revision":"hello--d2","previous":"hello--d1","state":"`+state+`","problem":"`+f.problem+`"}`)
		case "POST /v1/apps/hello/rollback":
			raw, _ := io.ReadAll(r.Body)
			f.calls = append(f.calls, "rollback "+string(raw))
			_, _ = io.WriteString(w, f.undone)
		case "GET /v1/apps/hello":
			health := "Healthy"
			if f.fails > 0 && f.at().Sub(f.start) >= f.fails {
				health = "Unhealthy"
			}
			_, _ = io.WriteString(w, `{"env":"dev","app":{"name":"hello","url":"https://hello.example.com","revisions":[{"name":"hello--d2","health":"`+health+`","state":"Running"}]}}`)
		default:
			w.WriteHeader(404)
			_, _ = io.WriteString(w, `{"error":"not found"}`)
		}
	}))
	t.Cleanup(srv.Close)
	d := (&fakeRelease{srv: srv}).deps()
	f.at, f.start = d.now, d.now()
	if f.undone == "" {
		f.undone = `{"serving":"hello--d1","deactivated":true}`
	}
	if f.first == "" {
		f.first = "staged"
	}
	return d
}

var canaryArgs = []string{"--dir", exampleDir, "--tag", "v2", "--canary", "10", "--canary-for", "3m"}

const (
	stageCall   = `v2 "" 10`
	shareCall   = `v2 "hello--d2" 10`
	promoteCall = `v2 "hello--d2" 0`
	undoCall    = `rollback {"failed":"hello--d2"}`
)

func TestACanaryThatStaysHealthyGetsAllTraffic(t *testing.T) {
	f := &fakeCanary{}
	code, out, errOut := runDeploy(f.deps(t), canaryArgs...)
	if code != 0 || errOut != "" || !strings.Contains(out, "revision hello--d2 is healthy and takes 10% of the traffic for 3m0s; revision hello--d1 takes the rest\n") || !strings.Contains(out, "deployed reg.example/hello:v2 to hello in env dev: revision hello--d2 is healthy") {
		t.Fatalf("%d %q %q", code, out, errOut)
	}
	if want := []string{stageCall, shareCall, promoteCall}; !reflect.DeepEqual(f.calls, want) {
		t.Fatalf("%v", f.calls)
	}
	if held := f.all.Sub(f.shared); held < 3*time.Minute || held > 3*time.Minute+deployPoll {
		t.Fatalf("all traffic after %s", held)
	}
	code, out, _ = runDeploy((&fakeCanary{}).deps(t), append(canaryArgs, "--json")...)
	var got map[string]any
	if err := json.Unmarshal([]byte(out), &got); code != 0 || err != nil || got["canary"] != 10.0 || got["healthy"] != true || got["previous"] != "hello--d1" {
		t.Fatalf("%d %s", code, out)
	}
}

func TestACanaryThatBecomesUnhealthyIsTakenBack(t *testing.T) {
	f := &fakeCanary{fails: time.Minute}
	code, out, errOut := runDeploy(f.deps(t), canaryArgs...)
	if code != 1 || strings.Contains(out, "deployed") || !strings.Contains(errOut, "revision hello--d2 is not healthy with 10% of the traffic: it is Unhealthy (state Running); rolled back: revision hello--d1 serves all traffic; hello--d2 is deactivated") {
		t.Fatalf("%d %q %q", code, out, errOut)
	}
	if want := []string{stageCall, shareCall, undoCall}; !reflect.DeepEqual(f.calls, want) {
		t.Fatalf("%v", f.calls)
	}
	code, out, _ = runDeploy((&fakeCanary{fails: time.Minute}).deps(t), append(canaryArgs, "--json")...)
	var got map[string]any
	if err := json.Unmarshal([]byte(out), &got); code != 1 || err != nil || got["healthy"] != false || got["serving"] != "hello--d1" || got["rolledBack"] != true {
		t.Fatalf("%d %s", code, out)
	}
}

func TestACanaryThatIsTakenBackNamesTheNewerOneThatHasTraffic(t *testing.T) {
	for undone, want := range map[string][2]string{
		`{"serving":"hello--d1","deactivated":true,"newer":"hello--d3","newerShare":10}`:  {"hello--d1", "a newer change, revision hello--d3, has 10% of the traffic, which is left as it is: revision hello--d1 serves the rest; hello--d2 is deactivated"},
		`{"serving":"hello--d3","deactivated":true,"newer":"hello--d3","newerShare":100}`: {"hello--d3", "a newer change, revision hello--d3, took its place and the traffic is left as it is: revision hello--d3 serves; hello--d2 is deactivated"},
		`{"serving":"hello--d1","newer":"hello--d3","newerShare":0}`:                      {"hello--d1", "a newer change, revision hello--d3, took its place and the traffic is left as it is: revision hello--d1 serves"},
	} {
		code, _, errOut := runDeploy((&fakeCanary{fails: time.Minute, undone: undone}).deps(t), canaryArgs...)
		if code != 1 || !strings.Contains(errOut, want[1]) || strings.Contains(errOut, "rolled back") || strings.Contains(errOut, "all traffic") {
			t.Errorf("%d %q", code, errOut)
		}
		code, out, _ := runDeploy((&fakeCanary{fails: time.Minute, undone: undone}).deps(t), append(canaryArgs, "--json")...)
		var got map[string]any
		if err := json.Unmarshal([]byte(out), &got); code != 1 || err != nil || got["serving"] != want[0] || got["rolledBack"] != false || got["newer"] != "hello--d3" {
			t.Errorf("%d %s", code, out)
		}
	}
}

func TestAReleaseThatIsNotHealthyGetsNoShare(t *testing.T) {
	f := &fakeCanary{fails: time.Nanosecond}
	d := f.deps(t)
	f.start = f.start.Add(-time.Second)
	code, _, errOut := runDeploy(d, canaryArgs...)
	if want := []string{stageCall, undoCall}; code != 1 || !reflect.DeepEqual(f.calls, want) || !strings.Contains(errOut, "revision hello--d2 is not healthy: it is Unhealthy") {
		t.Fatalf("%d %q %v", code, errOut, f.calls)
	}
}

func TestACanaryThatTheServerRefusesIsTakenBack(t *testing.T) {
	for call, want := range map[string]string{
		shareCall:   "is healthy but could not take 10% of the traffic: shipelle server: a newer change took its place",
		promoteCall: "is healthy but could not take all traffic: shipelle server: a newer change took its place",
	} {
		f := &fakeCanary{refuses: map[string]string{call: "a newer change took its place"}}
		code, _, errOut := runDeploy(f.deps(t), canaryArgs...)
		if code != 1 || !strings.Contains(errOut, want) || f.calls[len(f.calls)-1] != undoCall {
			t.Errorf("%s: %d %q %v", call, code, errOut, f.calls)
		}
	}
}

func TestACanaryThatLeavesAScheduleSaysSo(t *testing.T) {
	f := &fakeCanary{problem: "its schedules are not in line"}
	code, _, errOut := runDeploy(f.deps(t), canaryArgs...)
	if code != 1 || !strings.Contains(errOut, "revision hello--d2 serves all traffic of hello in env dev, but not all of the deploy is done: its schedules are not in line") || len(f.calls) != 3 {
		t.Fatalf("%d %q %v", code, errOut, f.calls)
	}
}

func TestACanaryWithNoEarlierReleaseIsAnOrdinaryDeploy(t *testing.T) {
	f := &fakeCanary{first: "accepted"}
	code, out, errOut := runDeploy(f.deps(t), append(canaryArgs, "--json")...)
	var got map[string]any
	if err := json.Unmarshal([]byte(out), &got); code != 0 || err != nil || got["canary"] != 0.0 || len(f.calls) != 1 || !strings.Contains(errOut, "the new one gets all traffic at once") {
		t.Fatalf("%d %q %q %v", code, out, errOut, f.calls)
	}
}

func TestACanaryIsRefusedBeforeTheServerIsAsked(t *testing.T) {
	f := &fakeCanary{}
	d := f.deps(t)
	base := []string{"--dir", exampleDir, "--tag", "v2"}
	for _, args := range [][]string{{"--canary", "0"}, {"--canary", "100"}, {"--canary", "ten"}, {"--canary-for", "3m"}, {"--canary", "10", "--canary-for", "0s"}, {"--canary", "10", "--no-wait"}} {
		if code, _, _ := runDeploy(d, append(base, args...)...); code != 2 || len(f.calls) != 0 {
			t.Errorf("%v: %d %v", args, code, f.calls)
		}
	}
	old := newFakeDeploy(t, "Healthy")
	if code, _, errOut := runDeploy(old.deps(), canaryArgs...); code != 1 || !strings.Contains(errOut, "does not serve deploy --canary yet: it needs a newer shipelle server release") || len(old.bodies) != 0 {
		t.Errorf("an older server: %d %q", code, errOut)
	}
}
