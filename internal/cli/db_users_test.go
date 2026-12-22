package cli

import (
	"strings"
	"testing"
)

func TestDBUsersAdd(t *testing.T) {
	f := newFakeDBServer(t)
	f.answer = `{"env":"dev","database":"notes","who":"owner@example.com","kind":"person","role":"schema_admin","previous":""}`
	code, out, errOut := runRead(f.deps(), "db", "users", "add", "notes", "Owner@example.com", "--role", "schema_admin")
	if code != 0 || !strings.Contains(out, "owner@example.com is schema_admin on database notes in env dev") || !strings.Contains(out, "no password") {
		t.Fatalf("add: %d %q %q", code, out, errOut)
	}
	if f.calls[0] != "POST /v1/databases/notes/users" || f.bodies[0]["who"] != "owner@example.com" || f.bodies[0]["role"] != "schema_admin" {
		t.Fatalf("request %v %v", f.calls, f.bodies)
	}
	if code, _, _ := runRead(f.deps(), "db", "users", "add", "notes", "worker"); code != 0 || f.bodies[1]["role"] != "writer" || f.bodies[1]["who"] != "worker" {
		t.Fatalf("app, default role: %d %v", code, f.bodies)
	}
	f.status, f.answer = 409, `{"error":"owner@example.com already has role schema_admin on database notes: shipelle db users set-role notes owner@example.com <role>"}`
	if code, _, errOut := runRead(f.deps(), "db", "users", "add", "notes", "owner@example.com"); code != 1 || !strings.Contains(errOut, "shipelle db users set-role") {
		t.Fatalf("already: %d %q", code, errOut)
	}
}

func TestDBUsersList(t *testing.T) {
	f := newFakeDBServer(t)
	f.answer = `{"env":"dev","database":"notes","users":[{"name":"owner@example.com","role":"schema_admin","kind":"person","attached":false},{"name":"notes","role":"writer","kind":"app","attached":true}]}`
	code, out, errOut := runRead(f.deps(), "db", "users", "list", "notes")
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if code != 0 || len(lines) != 3 || strings.Join(strings.Fields(lines[0]), " ") != "WHO ROLE KIND ATTACHED" || strings.Join(strings.Fields(lines[1]), " ") != "owner@example.com schema_admin person -" || strings.Join(strings.Fields(lines[2]), " ") != "notes writer app yes" {
		t.Fatalf("list: %d %q %q", code, out, errOut)
	}
	if f.calls[0] != "GET /v1/databases/notes/users" {
		t.Fatalf("calls %v", f.calls)
	}
	if code, out, _ := runRead(f.deps(), "db", "users", "list", "notes", "--json"); code != 0 || !strings.Contains(out, `"kind": "app"`) {
		t.Fatalf("json: %d %q", code, out)
	}
	f.answer = `{"env":"dev","database":"notes","users":null}`
	if code, out, _ := runRead(f.deps(), "db", "users", "list", "notes"); code != 0 || out != "nobody has a role on database notes in env dev\n" {
		t.Fatalf("empty: %d %q", code, out)
	}
}

func TestDBUsersSetRole(t *testing.T) {
	f := newFakeDBServer(t)
	f.answer = `{"env":"dev","database":"notes","who":"dev@example.com","kind":"person","role":"reader","previous":"writer"}`
	code, out, errOut := runRead(f.deps(), "db", "users", "set-role", "notes", "dev@example.com", "reader")
	if code != 0 || !strings.Contains(out, "dev@example.com is now reader on database notes in env dev (was writer)") {
		t.Fatalf("set-role: %d %q %q", code, out, errOut)
	}
	if f.calls[0] != "PUT /v1/databases/notes/users/dev@example.com" || f.bodies[0]["role"] != "reader" {
		t.Fatalf("request %v %v", f.calls, f.bodies)
	}
}

func TestDBUsersRemove(t *testing.T) {
	f := newFakeDBServer(t)
	f.answer = `{"env":"dev","database":"notes","who":"dev@example.com","kind":"person","previous":"reader"}`
	code, out, errOut := runRead(f.deps(), "db", "users", "remove", "notes", "dev@example.com")
	if code != 0 || !strings.Contains(out, "dev@example.com has no role on database notes in env dev any more (was reader)") {
		t.Fatalf("remove: %d %q %q", code, out, errOut)
	}
	if f.calls[0] != "DELETE /v1/databases/notes/users/dev@example.com" {
		t.Fatalf("calls %v", f.calls)
	}
}

func TestDBUsersUsage(t *testing.T) {
	f := newFakeDBServer(t)
	for _, args := range [][]string{
		{"db", "users"},
		{"db", "users", "drop", "notes", "x"},
		{"db", "users", "list"},
		{"db", "users", "add", "notes"},
		{"db", "users", "add", "notes", "Not_App"},
		{"db", "users", "add", "notes", "a b@example.com"},
		{"db", "users", "add", "notes", "dev@example.com", "--role", "owner"},
		{"db", "users", "set-role", "notes", "dev@example.com"},
		{"db", "users", "set-role", "notes", "dev@example.com", "root"},
		{"db", "users", "remove", "notes"},
		{"db", "users", "remove", "notes", "dev@example.com", "--role", "reader"},
		{"db", "users", "list", "Notes"},
	} {
		if code, _, errOut := runRead(f.deps(), args...); code != 2 || !strings.Contains(errOut, "shipelle") {
			t.Errorf("%v: %d %q", args, code, errOut)
		}
	}
	if len(f.calls) != 0 {
		t.Fatalf("requests made: %v", f.calls)
	}
}
