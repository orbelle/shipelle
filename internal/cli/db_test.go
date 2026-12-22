package cli

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestDBListCommand(t *testing.T) {
	f := newFakeReadServer(t)
	code, out, errOut := runRead(f.deps(), "db", "list")
	if code != 0 {
		t.Fatalf("db list: %d %s", code, errOut)
	}
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if len(lines) != 3 || strings.Join(strings.Fields(lines[0]), " ") != "SERVER DATABASE CHARSET" {
		t.Fatalf("table %q", out)
	}
	if strings.Join(strings.Fields(lines[1]), " ") != "dev-psql orders UTF8" || strings.Join(strings.Fields(lines[2]), " ") != "dev-psql web UTF8" {
		t.Fatalf("rows %q", out)
	}
	if p := f.paths(); len(p) != 1 || p[0] != "GET /v1/databases" {
		t.Fatalf("requests %v", p)
	}
	f.checkOnlyServerReads(t)
}

func TestDBListJSON(t *testing.T) {
	f := newFakeReadServer(t)
	code, out, _ := runRead(f.deps(), "db", "list", "--json")
	var dbs []map[string]string
	if code != 0 || json.Unmarshal([]byte(out), &dbs) != nil || len(dbs) != 2 || dbs[0]["name"] != "orders" || dbs[0]["server"] != "dev-psql" || dbs[0]["collation"] != "en_US.utf8" {
		t.Fatalf("json: %d %q", code, out)
	}
}

func TestDBListNoServer(t *testing.T) {
	f := newFakeReadServer(t)
	f.dbs = `{"env":"dev","servers":0,"databases":[]}`
	if code, out, _ := runRead(f.deps(), "db", "list"); code != 0 || out != "no Postgres server in env dev\n" {
		t.Fatalf("no server: %d %q", code, out)
	}
	if code, out, _ := runRead(f.deps(), "db", "list", "--json"); code != 0 || strings.TrimSpace(out) != "[]" {
		t.Fatalf("no server json: %d %q", code, out)
	}
}

func TestDBListNoAppDatabases(t *testing.T) {
	f := newFakeReadServer(t)
	f.dbs = `{"env":"dev","servers":1,"databases":null}`
	if code, out, _ := runRead(f.deps(), "db", "list"); code != 0 || out != "no app databases in env dev\n" {
		t.Fatalf("no app dbs: %d %q", code, out)
	}
	if code, out, _ := runRead(f.deps(), "db", "list", "--json"); code != 0 || strings.TrimSpace(out) != "[]" {
		t.Fatalf("no app dbs json: %d %q", code, out)
	}
}

func TestDBUnknownSubcommand(t *testing.T) {
	f := newFakeReadServer(t)
	for _, args := range [][]string{{"db"}, {"db", "drop", "orders"}, {"db", "list", "extra"}, {"db", "create"}, {"db", "create", "Orders"}, {"db", "create", "postgres"}, {"db", "attach", "orders"}, {"db", "attach", "orders", "-a", "Web"}, {"db", "attach", "orders", "-a", "web", "--role", "owner"}, {"db", "detach", "orders"}} {
		code, _, errOut := runRead(f.deps(), args...)
		if code != 2 || !strings.Contains(errOut, "shipelle") {
			t.Fatalf("%v: %d %q", args, code, errOut)
		}
	}
	if p := f.paths(); len(p) != 0 {
		t.Fatalf("requests made: %v", p)
	}
}

func TestDBListRefusesOtherEnv(t *testing.T) {
	f := newFakeReadServer(t)
	if code, _, errOut := runRead(f.deps(), "db", "list", "--env", "qa"); code != 1 || !strings.Contains(errOut, `says it is environment "dev", not "qa"`) {
		t.Fatalf("qa: %d %q", code, errOut)
	}
	if p := f.paths(); len(p) != 0 {
		t.Fatalf("requests made: %v", p)
	}
}

func TestDBListServerError(t *testing.T) {
	f := newFakeReadServer(t)
	f.fail, f.failBody = 502, `{"error":"no access to Microsoft.DBforPostgreSQL in env dev"}`
	if code, out, errOut := runRead(f.deps(), "db", "list", "--json"); code != 1 || out != "" || !strings.Contains(errOut, "no access to Microsoft.DBforPostgreSQL") {
		t.Fatalf("server error: %d %q %q", code, out, errOut)
	}
}
