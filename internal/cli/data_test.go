package cli

import (
	"encoding/json"
	"strings"
	"testing"
)

const dataListAnswer = `{"env":"dev","service":"data-api","url":"https://data-api.internal.example","datasets":[
	{"name":"search","routes":[{"method":"POST","path":"/search/{region}","summary":"A query in one region."}]},
	{"name":"users","routes":[{"method":"GET","path":"/users","summary":"List users."},{"method":"GET","path":"/users/{id}","summary":"One user."}]}]}`

func TestDataList(t *testing.T) {
	f := newFakeDBServer(t)
	f.answer = dataListAnswer
	code, out, errOut := runRead(f.deps(), "data", "list")
	if code != 0 {
		t.Fatalf("list: %d %q", code, errOut)
	}
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if len(lines) != 5 || strings.Join(strings.Fields(lines[0]), " ") != "DATASET METHOD PATH" || strings.Join(strings.Fields(lines[1]), " ") != "search POST /search/{region}" || strings.Join(strings.Fields(lines[3]), " ") != "users GET /users/{id}" || !strings.HasPrefix(lines[4], "next: shipelle data describe") {
		t.Fatalf("table %q", out)
	}
	if len(f.calls) != 1 || f.calls[0] != "GET /v1/data" {
		t.Fatalf("calls %v", f.calls)
	}
	code, out, _ = runRead(f.deps(), "data", "list", "--json")
	var res struct {
		Service  string `json:"service"`
		Datasets []struct {
			Name   string `json:"name"`
			Routes []struct {
				Method, Path string
			} `json:"routes"`
		} `json:"datasets"`
	}
	if code != 0 || json.Unmarshal([]byte(out), &res) != nil || res.Service != "data-api" || len(res.Datasets) != 2 || res.Datasets[1].Routes[1].Path != "/users/{id}" {
		t.Fatalf("json: %d %q", code, out)
	}
	f.answer = `{"env":"dev","service":"data-api","url":"https://x","datasets":null}`
	if code, out, _ := runRead(f.deps(), "data", "list"); code != 0 || out != "the data service data-api serves no data set yet in env dev\n" {
		t.Fatalf("none: %d %q", code, out)
	}
	if code, out, _ := runRead(f.deps(), "data", "list", "--json"); code != 0 || !strings.Contains(out, `"datasets": []`) {
		t.Fatalf("none json: %d %q", code, out)
	}
}

func TestDataDescribe(t *testing.T) {
	f := newFakeDBServer(t)
	f.answer = `{"env":"dev","service":"data-api","dataset":"users","routes":[{"method":"GET","path":"/users","summary":"List users."}],"markdown":"# Data set: users\n\n- GET /users: List users."}`
	code, out, errOut := runRead(f.deps(), "data", "describe", "users")
	if code != 0 || out != "# Data set: users\n\n- GET /users: List users.\n" {
		t.Fatalf("describe: %d %q %q", code, out, errOut)
	}
	if len(f.calls) != 1 || f.calls[0] != "GET /v1/data/users" {
		t.Fatalf("calls %v", f.calls)
	}
	if code, out, _ := runRead(f.deps(), "data", "describe", "users", "--json"); code != 0 || !strings.Contains(out, `"dataset": "users"`) || !strings.Contains(out, `"path": "/users"`) {
		t.Fatalf("json: %d %q", code, out)
	}
	f.status, f.answer = 404, `{"error":"the data service data-api serves no data set orders: the data sets are search, users"}`
	if code, _, errOut := runRead(f.deps(), "data", "describe", "orders"); code != 1 || !strings.Contains(errOut, "the data sets are search, users") {
		t.Fatalf("unknown: %d %q", code, errOut)
	}
	f.status, f.answer = 404, "404 page not found"
	if code, _, errOut := runRead(f.deps(), "data", "describe", "users"); code != 1 || !strings.Contains(errOut, "needs a newer shipelle server release") {
		t.Fatalf("old server: %d %q", code, errOut)
	}
}

func TestDataAttach(t *testing.T) {
	f := newFakeDBServer(t)
	f.answer = `{"env":"dev","dataset":"users","app":"hello","role":"reader","url":"https://x","vars":["DATA_URL","DATA_AUDIENCE"],"attached":true,"revision":"hello--d1","state":"done"}`
	code, out, errOut := runRead(f.deps(), "data", "attach", "users", "-a", "hello")
	if code != 0 || !strings.Contains(out, "attached data set users to app hello in env dev as reader") || !strings.Contains(out, "set DATA_URL, DATA_AUDIENCE; new revision hello--d1") || !strings.Contains(out, "next: shipelle data describe users") {
		t.Fatalf("attach: %d %q %q", code, out, errOut)
	}
	if len(f.calls) != 1 || f.calls[0] != "POST /v1/data/users/attach" || f.bodies[0]["app"] != "hello" || f.bodies[0]["role"] != "reader" {
		t.Fatalf("calls %v %v", f.calls, f.bodies)
	}
	if code, out, _ := runRead(f.deps(), "data", "attach", "users", "-a", "hello", "--role", "reader", "--json"); code != 0 || !strings.Contains(out, `"revision": "hello--d1"`) {
		t.Fatalf("json: %d %q", code, out)
	}
	f.answer = `{"env":"dev","dataset":"users","app":"hello","role":"reader","attached":false}`
	if code, out, _ := runRead(f.deps(), "data", "attach", "users", "-a", "hello"); code != 0 || !strings.Contains(out, "already attached") {
		t.Fatalf("again: %d %q", code, out)
	}
	f.status, f.answer = 409, `{"error":"app hello has no managed identity of its own yet: run shipelle deploy for it once, then attach"}`
	if code, _, errOut := runRead(f.deps(), "data", "attach", "users", "-a", "hello"); code != 1 || !strings.Contains(errOut, "no managed identity") {
		t.Fatalf("refused: %d %q", code, errOut)
	}
}

func TestDataDetach(t *testing.T) {
	f := newFakeDBServer(t)
	f.answer = `{"env":"dev","dataset":"users","app":"hello","datasets":[],"vars":[],"revision":"hello--d2"}`
	code, out, errOut := runRead(f.deps(), "data", "detach", "users", "-a", "hello")
	if code != 0 || !strings.Contains(out, "DATA_URL and DATA_AUDIENCE are removed in new revision hello--d2") {
		t.Fatalf("detach: %d %q %q", code, out, errOut)
	}
	if f.calls[0] != "POST /v1/data/users/detach" || f.bodies[0]["app"] != "hello" {
		t.Fatalf("calls %v %v", f.calls, f.bodies)
	}
	f.answer = `{"env":"dev","dataset":"users","app":"hello","datasets":[{"dataset":"search","role":"reader"}],"vars":["DATA_URL","DATA_AUDIENCE"],"revision":"hello--d3"}`
	if code, out, _ := runRead(f.deps(), "data", "detach", "users", "-a", "hello"); code != 0 || !strings.Contains(out, "DATA_URL stays for its other data sets") {
		t.Fatalf("detach one of two: %d %q", code, out)
	}
}

func TestDataUsage(t *testing.T) {
	f := newFakeDBServer(t)
	for _, args := range [][]string{{"data"}, {"data", "drop"}, {"data", "list", "extra"}, {"data", "describe"}, {"data", "describe", "Users"}, {"data", "attach", "users"}, {"data", "attach", "users", "-a", "Hello"}, {"data", "attach", "users", "-a", "hello", "--role", "writer"}, {"data", "attach", "bad_name", "-a", "hello"}, {"data", "detach", "users"}} {
		code, _, errOut := runRead(f.deps(), args...)
		if code != 2 || !strings.Contains(errOut, "shipelle") {
			t.Fatalf("%v: %d %q", args, code, errOut)
		}
	}
	if len(f.calls) != 0 {
		t.Fatalf("requests made: %v", f.calls)
	}
}
