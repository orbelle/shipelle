package cli

import (
	"encoding/json"
	"strings"
	"testing"
)

const appsWithSandboxes = `{"env":"dev","apps":[{"name":"web","health":"Healthy","replicas":2,"access":"private","status":"Running"}],
	"sandboxes":[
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
		"\nweb private ", "\nSANDBOX GROUP LABELS CPU MEMORY DISK STATE AGE\n",
		"\nbox-1 workers job=b7,name=builder 4000m 8192Mi 81920Mi Running 1h12m\n", "\nbox-2 workers - - - - Hibernating -\n",
	} {
		if !strings.Contains(all, want) {
			t.Errorf("shipelle apps lacks %q:\n%s", want, out)
		}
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
	if err := json.Unmarshal([]byte(out), &list); err != nil || code != 0 || errOut != "" || len(list) != 4 {
		t.Fatalf("%d %v %q\n%s", code, err, errOut, out)
	}
	if _, marked := list[0]["kind"]; marked || list[0]["name"] != "web" {
		t.Errorf("the app: %v", list[0])
	}
	if list[1]["kind"] != "sandbox" || list[1]["id"] != "box-1" || list[1]["created"] != "2026-11-22T06:18:00Z" || list[2]["state"] != "Hibernating" {
		t.Errorf("the sandboxes: %v %v", list[1], list[2])
	}
	if list[3]["kind"] != "unreadSandboxGroup" || list[3]["group"] != "closed" || list[3]["error"] != "no access" {
		t.Errorf("the unread group: %v", list[3])
	}
}
