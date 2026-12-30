package server

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/orbelle/shipelle/internal/azfake"
)

func withBackups(az *azfake.Server, earliest string, completed ...string) {
	az.ARM[pgServersPath] = `{"value":[{"name":"dev-psql","properties":{"fullyQualifiedDomainName":"` + pgHost + `","backup":{"backupRetentionDays":7,"earliestRestoreDate":` + earliest + `}}}]}`
	az.ARM[pgServersPath+"/dev-psql/databases"] = `{"value":[{"name":"postgres"},{"name":"notes"},{"name":"orders"}]}`
	var items []string
	for i, at := range completed {
		items = append(items, `{"name":"backup_`+string(rune('a'+i))+`","properties":{"backupType":"Full","completedTime":"`+at+`","source":"Automatic"}}`)
	}
	az.ARM[pgServersPath+"/dev-psql/backups"] = `{"value":[` + strings.Join(items, ",") + `]}`
}

func ago(d time.Duration) string {
	return time.Now().UTC().Add(-d).Format(time.RFC3339Nano)
}

func TestDatabaseBackupsShowTheTimesAndChangeNothing(t *testing.T) {
	t.Parallel()
	e, az, fdb := newDBAPI(t)
	earliest, older, newer := ago(72*time.Hour), ago(48*time.Hour), ago(24*time.Hour)
	withBackups(az, `"`+earliest+`"`, older, newer, ago(96*time.Hour), "")
	before := time.Now()
	code, body := e.call(t, "GET", "/v1/databases/notes/backups", e.is.sign("k1", claims(nil)), "")
	var res dbBackups
	if code != 200 || json.Unmarshal([]byte(body), &res) != nil {
		t.Fatalf("list: %d %s", code, body)
	}
	if res.Env != "dev" || res.Database != "notes" || res.Server != "dev-psql" || res.Earliest.Format(time.RFC3339Nano) != earliest {
		t.Fatalf("answer: %s", body)
	}
	if lag := before.Sub(res.Latest); lag < 4*time.Minute || lag > 6*time.Minute {
		t.Fatalf("latest is %s before now: %s", lag, body)
	}
	if len(res.Backups) != 2 || res.Backups[0].Name != "backup_b" || res.Backups[0].Type != "Full" || res.Backups[0].Completed.Format(time.RFC3339Nano) != newer || res.Backups[1].Name != "backup_a" {
		t.Fatalf("backups: %s", body)
	}
	az.CheckReadOnlyInScope(t)
	if len(az.Writes()) != 0 || len(fdb.calls) != 0 {
		t.Fatalf("listing changed something: %+v %v", az.Writes(), fdb.calls)
	}
}

func TestDatabaseBackupsWithNoTimeYet(t *testing.T) {
	t.Parallel()
	e, az, _ := newDBAPI(t)
	for _, earliest := range []string{"null", `"` + ago(time.Minute) + `"`} {
		withBackups(az, earliest, ago(time.Minute))
		code, body := e.call(t, "GET", "/v1/databases/notes/backups", e.is.sign("k1", claims(nil)), "")
		if code != 200 || !strings.Contains(body, `"backups":[]`) || strings.Contains(body, "earliest") || strings.Contains(body, "latest") {
			t.Fatalf("%s: %d %s", earliest, code, body)
		}
	}
}

func TestDatabaseBackupsRefuses(t *testing.T) {
	t.Parallel()
	e, az, _ := newDBAPI(t)
	withBackups(az, `"`+ago(72*time.Hour)+`"`)
	tok := e.is.sign("k1", claims(nil))
	if code, body := e.call(t, "GET", "/v1/databases/ghost/backups", tok, ""); code != 404 || !strings.Contains(body, "database ghost not found in env dev") {
		t.Fatalf("missing database: %d %s", code, body)
	}
	if code, body := e.call(t, "GET", "/v1/databases/postgres/backups", tok, ""); code != 400 {
		t.Fatalf("platform database: %d %s", code, body)
	}
	if code, _ := e.call(t, "GET", "/v1/databases/notes/backups", e.is.sign("k1", claims(outsider)), ""); code != 403 {
		t.Fatalf("outsider: %d", code)
	}
	delete(az.ARM, pgServersPath+"/dev-psql/backups")
	if code, body := e.call(t, "GET", "/v1/databases/notes/backups", tok, ""); code != 502 {
		t.Fatalf("Azure refuses the backups: %d %s", code, body)
	}
	az.ARM[pgServersPath] = `{"value":[]}`
	if code, body := e.call(t, "GET", "/v1/databases/notes/backups", tok, ""); code != 409 || !strings.Contains(body, "no Postgres server in env dev") {
		t.Fatalf("no server: %d %s", code, body)
	}
}
