package cli

import (
	"strings"
	"testing"
)

const deletionJSON = `{"env":"dev","database":"notes","server":"dev-psql","deleted":true,"users":[{"name":"dev@example.com","role":"writer","kind":"person"},{"name":"old-app","role":"reader","kind":"app"}],"connections":[{"name":"dev@example.com","count":2},{"name":"old-app","count":1}]}`

func TestDBDeleteWithConfirm(t *testing.T) {
	f := newFakeDBServer(t)
	f.answer = deletionJSON
	if code, _, errOut := runRead(f.deps(), "db", "delete", "notes"); code != 2 || !strings.Contains(errOut, "shipelle db delete notes --confirm notes") {
		t.Fatalf("no confirm: %d %q", code, errOut)
	}
	if code, _, errOut := runRead(f.deps(), "db", "delete", "notes", "--confirm", "orders"); code != 2 || !strings.Contains(errOut, "nothing destroyed") {
		t.Fatalf("wrong confirm: %d %q", code, errOut)
	}
	for _, args := range [][]string{{"db", "delete"}, {"db", "delete", "a1", "b1"}, {"db", "delete", "postgres", "--confirm", "postgres"}} {
		if code, _, _ := runRead(f.deps(), args...); code != 2 {
			t.Errorf("%v: %d", args, code)
		}
	}
	if len(f.calls) != 0 {
		t.Fatalf("requests made: %v", f.calls)
	}
	code, out, errOut := runRead(f.deps(), "db", "delete", "notes", "--confirm", "notes")
	if code != 0 || out != "deleted database notes on dev-psql in env dev\n" || strings.Join(f.calls, ",") != "DELETE /v1/databases/notes" || f.bodies[0]["confirm"] != "notes" {
		t.Fatalf("delete: %d %q %q %v %v", code, out, errOut, f.calls, f.bodies)
	}
	if code, out, _ := runRead(f.deps(), "db", "delete", "notes", "--confirm", "notes", "--json"); code != 0 || !strings.Contains(out, `"deleted": true`) {
		t.Fatalf("json: %d %q", code, out)
	}
}

func TestDBDeletePromptSaysWhoAndWhatIsLost(t *testing.T) {
	f := newFakeDBServer(t)
	f.answer = deletionJSON
	d := f.deps()
	d.stdinTerminal = func() bool { return true }
	d.stdin = strings.NewReader("other\n")
	code, _, errOut := runRead(d, "db", "delete", "notes")
	if code != 2 || strings.Join(f.calls, ",") != "GET /v1/databases/notes/deletion" {
		t.Fatalf("a wrong name: %d %q %v", code, errOut, f.calls)
	}
	asked, _, _ := strings.Cut(errOut, "Type the database's name to confirm")
	for _, want := range []string{"2 user(s) with a role", "dev@example.com (writer), old-app (reader)", "3 open connection(s)", "dev@example.com (2), old-app (1)", "shipelle cannot bring the database back", "Azure can only restore the whole server to an earlier time, while its backups last", "shipelle db backup list notes"} {
		if !strings.Contains(asked, want) {
			t.Errorf("the prompt does not say %q first: %q", want, errOut)
		}
	}
	d.stdin = strings.NewReader("notes\n")
	if code, out, _ := runRead(d, "db", "delete", "notes"); code != 0 || !strings.Contains(out, "deleted database notes") || f.calls[len(f.calls)-1] != "DELETE /v1/databases/notes" {
		t.Fatalf("typed: %d %q %v", code, out, f.calls)
	}
}

func TestDBDeleteRefused(t *testing.T) {
	f := newFakeDBServer(t)
	d := f.deps()
	d.stdinTerminal = func() bool { return true }
	d.stdin = strings.NewReader("notes\n")
	f.status, f.answer = 409, `{"error":"database notes is in use, so it is not deleted: app web is attached to it"}`
	if code, _, errOut := runRead(d, "db", "delete", "notes"); code != 1 || !strings.Contains(errOut, "app web is attached") || strings.Contains(errOut, "Type the") {
		t.Fatalf("in use: %d %q", code, errOut)
	}
	f.status, f.answer = 405, "Method Not Allowed"
	if code, _, errOut := runRead(f.deps(), "db", "delete", "notes", "--confirm", "notes"); code != 1 || !strings.Contains(errOut, "needs a newer shipelle server release") {
		t.Fatalf("old server: %d %q", code, errOut)
	}
	f.status, f.answer = 200, `{"server":"dev-psql","deleted":true,"rolesLeft":"notes_reader (held)"}`
	if code, out, errOut := runRead(f.deps(), "db", "delete", "notes", "--confirm", "notes"); code != 1 || !strings.Contains(out, "deleted database notes") || !strings.Contains(errOut, "notes_reader (held)") {
		t.Fatalf("roles left: %d %q %q", code, out, errOut)
	}
}

func TestDBDeleteHelp(t *testing.T) {
	_, out, _ := runRead(newFakeDBServer(t).deps(), "help", "deploy")
	for _, want := range []string{"shipelle db delete <db>", "--confirm <db>", "shipelle cannot bring the database back", "Azure can only restore the whole server to an earlier time, while its backups last", "`shipelle db backup list <db>` shows these times"} {
		if !strings.Contains(out, want) {
			t.Errorf("the help does not say %q", want)
		}
	}
}
