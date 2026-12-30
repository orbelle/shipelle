package cli

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestDBBackupList(t *testing.T) {
	f := newFakeDBServer(t)
	f.answer = `{"env":"dev","database":"notes","server":"dev-psql","earliest":"2026-11-25T01:02:03.5Z","latest":"2026-12-02T07:25:00Z","backups":[{"name":"backup_b","type":"Full","completed":"2026-12-01T01:02:03.25Z"}]}`
	code, out, errOut := runRead(f.deps(), "db", "backup", "list", "notes")
	if code != 0 || !strings.Contains(out, "database notes in env dev can be restored to any time from 2026-11-25T01:02:03.5Z to 2026-12-02T07:25:00Z\n") || !strings.Contains(strings.Join(strings.Fields(out), " "), "BACKUP COMPLETED TYPE backup_b 2026-12-01T01:02:03.25Z Full") || !strings.Contains(out, "the operator restores it in Azure: all of server dev-psql, as a new server") {
		t.Fatalf("list: %d %q %q", code, out, errOut)
	}
	if len(f.calls) != 1 || f.calls[0] != "GET /v1/databases/notes/backups" {
		t.Fatalf("calls %v", f.calls)
	}
	code, out, errOut = runRead(f.deps(), "db", "backup", "list", "notes", "--json")
	var got map[string]any
	if code != 0 || json.Unmarshal([]byte(out), &got) != nil || got["earliest"] != "2026-11-25T01:02:03.5Z" || got["latest"] != "2026-12-02T07:25:00Z" || len(got["backups"].([]any)) != 1 {
		t.Fatalf("json: %d %q %q", code, out, errOut)
	}
	f.answer = `{"env":"dev","database":"notes","server":"dev-psql","backups":[]}`
	if code, out, _ := runRead(f.deps(), "db", "backup", "list", "notes"); code != 0 || out != "database notes in env dev has no time it can be restored to yet\n" {
		t.Fatalf("none: %d %q", code, out)
	}
}

func TestDBBackupListFails(t *testing.T) {
	f := newFakeDBServer(t)
	for _, args := range [][]string{{}, {"list"}, {"create", "notes"}, {"restore", "notes"}, {"list", "notes", "extra"}, {"list", "postgres"}} {
		if code, _, _ := runRead(f.deps(), append([]string{"db", "backup"}, args...)...); code != 2 {
			t.Errorf("%v: %d", args, code)
		}
	}
	if len(f.calls) != 0 {
		t.Fatalf("calls %v", f.calls)
	}
	f.status, f.answer = 404, "404 page not found"
	if code, _, errOut := runRead(f.deps(), "db", "backup", "list", "notes"); code != 1 || !strings.Contains(errOut, "does not serve db backup list yet") {
		t.Fatalf("older server: %d %q", code, errOut)
	}
}
