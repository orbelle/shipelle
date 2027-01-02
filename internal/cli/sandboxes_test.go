package cli

import (
	"encoding/json"
	"io"
	"net/http"
	"reflect"
	"strings"
	"testing"
)

const appsWithSandboxes = `{"env":"dev","apps":[{"name":"api","health":"Healthy","replicas":1,"access":"internal","status":"Running"},{"name":"web","health":"Healthy","replicas":2,"access":"private","status":"Running"}],
	"sandboxes":[
		{"name":"mail","image":"reg.example/mail@sha256:1","revision":"mail--d1","id":"box-3","group":"workers","region":"westeurope","labels":{"shipelle-app":"mail"},"cpu":"1000m","state":"Stopped","created":"2026-11-22T06:18:00Z"},
		{"id":"box-1","group":"workers","region":"westeurope","labels":{"name":"builder","job":"b7"},"cpu":"4000m","memory":"8192Mi","disk":"81920Mi","state":"Running","created":"2026-11-22T06:18:00Z"},
		{"id":"box-2","group":"workers","region":"westeurope","state":"Hibernating"}],
	"unreadSandboxGroups":[{"group":"closed","error":"no access"}]}`

func TestAppsShowsSandboxes(t *testing.T) {
	f := newFakeReadServer(t)
	f.apps = appsWithSandboxes
	code, out, errOut := runRead(f.deps(), "apps")
	var rows []string
	for _, l := range strings.Split(out, "\n") {
		rows = append(rows, strings.Join(strings.Fields(l), " "))
	}
	all := strings.Join(rows, "\n")
	for _, want := range []string{
		"NAME TYPE ACCESS PROTECTED IMAGE REVISION HEALTH REPLICAS URL\napi container internal - - - Healthy 1 internal\nmail sandbox - - reg.example/mail@sha256:1 mail--d1 Stopped - -\nweb container private - - - Healthy 2 -\n",
		"\nSandboxes that shipelle did not deploy:\nSANDBOX GROUP LABELS CPU MEMORY DISK STATE AGE\n",
		"\nbox-1 workers job=b7,name=builder 4000m 8192Mi 81920Mi Running 1h12m\n", "\nbox-2 workers - - - - Hibernating -\n",
	} {
		if !strings.Contains(all, want) {
			t.Errorf("shipelle apps lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "box-3") {
		t.Errorf("a sandbox that shipelle deployed is also in the second table:\n%s", out)
	}
	if code != 0 || errOut != "shipelle: sandbox group closed could not be read: no access\n" {
		t.Errorf("exit %d, stderr %q", code, errOut)
	}
}

func TestAppsJSONMarksSandboxes(t *testing.T) {
	f := newFakeReadServer(t)
	f.apps = appsWithSandboxes
	code, out, errOut := runRead(f.deps(), "apps", "--json")
	var list []map[string]any
	if err := json.Unmarshal([]byte(out), &list); err != nil || code != 0 || errOut != "" || len(list) != 6 {
		t.Fatalf("%d %v %q\n%s", code, err, errOut, out)
	}
	if _, marked := list[1]["kind"]; marked || list[1]["name"] != "web" || list[1]["type"] != "container" || list[1]["replicas"] != 2.0 || list[1]["status"] != "Running" {
		t.Errorf("the container: %v", list[1])
	}
	mail := map[string]any{
		"name": "mail", "type": "sandbox", "image": "reg.example/mail@sha256:1", "revision": "mail--d1", "kind": "sandbox", "id": "box-3", "group": "workers", "region": "westeurope",
		"labels": map[string]any{"shipelle-app": "mail"}, "cpu": "1000m", "state": "Stopped", "created": "2026-11-22T06:18:00Z",
	}
	if !reflect.DeepEqual(list[2], mail) {
		t.Errorf("the app that is a sandbox: %v", list[2])
	}
	if list[3]["kind"] != "sandbox" || list[3]["id"] != "box-1" || list[3]["created"] != "2026-11-22T06:18:00Z" || list[4]["state"] != "Hibernating" {
		t.Errorf("the sandboxes: %v %v", list[3], list[4])
	}
	for _, k := range []string{"name", "type"} {
		if _, has := list[3][k]; has {
			t.Errorf("a sandbox that shipelle did not deploy has a %s: %v", k, list[3])
		}
	}
	if list[5]["kind"] != "unreadSandboxGroup" || list[5]["group"] != "closed" || list[5]["error"] != "no access" {
		t.Errorf("the unread group: %v", list[5])
	}
}

func TestAppsWithSandboxesOfShipelleOnly(t *testing.T) {
	f := newFakeReadServer(t)
	f.apps = `{"env":"dev","apps":[],"sandboxes":[{"name":"mail","id":"box-3","group":"workers"}],"unreadSandboxGroups":[]}`
	code, out, errOut := runRead(f.deps(), "apps")
	if got := strings.Join(strings.Fields(out), " "); code != 0 || errOut != "" || got != "NAME TYPE ACCESS PROTECTED IMAGE REVISION HEALTH REPLICAS URL mail sandbox - - - - - - -" {
		t.Errorf("%d %q\n%s", code, errOut, out)
	}
}

const workerStatus = `{"env":"dev","app":{"name":"worker","type":"sandbox","image":"reg.example/worker@sha256:1","revision":"worker--d1","sandbox":{"id":"box-1","group":"workers","region":"westeurope","labels":{"shipelle-app":"worker"},"cpu":"4000m","memory":"8192Mi","disk":"81920Mi","state":"Stopped","created":"2026-11-22T06:18:00Z"}}}`

func TestStatusShowsASandbox(t *testing.T) {
	f := newFakeReadServer(t)
	f.statuses["worker"] = workerStatus
	code, out, errOut := runRead(f.deps(), "status", "worker")
	const want = `app          worker
type         sandbox
state        Stopped
image        reg.example/worker@sha256:1
size         cpu 4000m, memory 8192Mi, disk 81920Mi
age          1h12m
group        workers
sandbox      box-1
revision     worker--d1
`
	if code != 0 || out != want || errOut != "" {
		t.Errorf("%d %q\n%s", code, errOut, out)
	}
	code, out, _ = runRead(f.deps(), "status", "worker", "--json")
	var got map[string]any
	if err := json.Unmarshal([]byte(out), &got); err != nil || code != 0 || got["type"] != "sandbox" || got["replicas"] != nil {
		t.Fatalf("%d %v %s", code, err, out)
	}
	if box, _ := got["sandbox"].(map[string]any); box["state"] != "Stopped" || box["group"] != "workers" || box["created"] != "2026-11-22T06:18:00Z" {
		t.Errorf("%s", out)
	}
	if _, out, _ = runRead(f.deps(), "status", "web", "--json"); strings.Contains(out, "sandbox") {
		t.Errorf("a container app: %s", out)
	}
}

func sandboxServer(t *testing.T, ran string) (deps, *[]string) {
	t.Helper()
	var calls []string
	srv := newNamedHealthServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		calls = append(calls, r.Method+" "+r.URL.Path+" "+strings.TrimSpace(string(body)))
		if r.Method == "POST" && r.URL.Path == "/v1/apps/worker/exec" {
			_, _ = w.Write([]byte(ran))
			return
		}
		w.Header().Set("X-Shipelle-Sandbox", "true")
		w.WriteHeader(409)
		_, _ = w.Write([]byte(`{"error":"worker runs as a sandbox, and that is the reason"}`))
	}))
	t.Cleanup(srv.Close)
	return (&fakeRelease{srv: srv}).deps(), &calls
}

func TestExecRunsACommandInASandbox(t *testing.T) {
	long := strings.Repeat("x", 200_000)
	d, calls := sandboxServer(t, `{"env":"dev","app":"worker","sandbox":"box-1","revision":"worker--d1","exitCode":3,"stdout":"`+long+`","stderr":"oops"}`)
	code, out, errOut := runCmd(d, "exec", "worker", "--", "ls", "a b")
	if code != 3 || out != long || errOut != "oops" {
		t.Errorf("%d, %d bytes, %q", code, len(out), errOut)
	}
	if last := (*calls)[len(*calls)-1]; last != `POST /v1/apps/worker/exec {"command":["ls","a b"]}` {
		t.Errorf("sent %s", last)
	}
	code, out, _ = runCmd(d, "exec", "worker", "--json", "--", "ls")
	var got map[string]any
	if err := json.Unmarshal([]byte(out), &got); err != nil || code != 3 || got["exit_code"] != 3.0 || got["output"] != long || got["stderr"] != "oops" || got["sandbox"] != "box-1" {
		t.Errorf("%d %v", code, err)
	}
	if code, _, errOut := runCmd(d, "exec", "worker", "--shell", "/bin/sh", "--", "ls"); code != 3 || errOut != "oops" {
		t.Errorf("the default shell: %d %q", code, errOut)
	}
	*calls = nil
	for _, flag := range []string{"--replica", "--container", "--shell"} {
		if code, _, errOut := runCmd(d, "exec", "worker", flag, "/bin/x", "--", "ls"); code != 2 || !strings.Contains(errOut, "leave out --replica, --container and --shell") {
			t.Errorf("%s: %d %q", flag, code, errOut)
		}
	}
	if code, _, errOut := runCmd(d, "exec", "worker"); code != 1 || !strings.Contains(errOut, "that is the reason") {
		t.Errorf("a shell: %d %q", code, errOut)
	}
	if strings.Contains(strings.Join(*calls, "\n"), "POST") {
		t.Errorf("a refused exec ran something: %v", *calls)
	}
}

func TestTheReasonOfARefusalOnASandboxIsShown(t *testing.T) {
	d, _ := sandboxServer(t, "")
	for _, args := range [][]string{{"logs", "worker"}, {"scale", "worker", "--min", "0", "--max", "1"}, {"restart", "worker"}, {"secrets", "deploy", "worker"}, {"secrets", "deploy", "worker", "--json"}} {
		if code, out, errOut := runCmd(d, args...); code != 1 || out != "" || !strings.Contains(errOut, "worker runs as a sandbox, and that is the reason") {
			t.Errorf("%v: %d %q %q", args, code, out, errOut)
		}
	}
}

func TestASecretOfASandboxWaitsForItsNextDeploy(t *testing.T) {
	srv := newNamedHealthServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "PUT" {
			w.WriteHeader(204)
			return
		}
		w.Header().Set("X-Shipelle-Sandbox", "true")
		w.WriteHeader(409)
		_, _ = w.Write([]byte(`{"error":"refusing"}`))
	}))
	t.Cleanup(srv.Close)
	d := (&fakeRelease{srv: srv}).deps()
	d.stdin = strings.NewReader("v")
	if code, out, errOut := runCmd(d, "secrets", "set", "worker", "KEY"); code != 0 || !strings.Contains(out, "worker runs as a sandbox, which gets it with the next shipelle deploy") {
		t.Errorf("%d %q %q", code, out, errOut)
	}
}
