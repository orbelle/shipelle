package server

import (
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/orbelle/shipelle/internal/azfake"
	"github.com/orbelle/shipelle/internal/pgadmin"
)

const newHelloOID = "e0e0e0e0-1111-4222-8333-888888888888"

var unattachedAgain = strings.NewReplacer(helloOID, newHelloOID, `"Database":"orders","DatabaseRole":"writer","DatabaseHost":"`+pgHost+`"`, `"Port":"8080"`).Replace(attachedJSON)

func (e *apiEnv) mustAs(t *testing.T, method, path, body string) string {
	t.Helper()
	code, answer := e.as(t, method, path, body)
	if code != 200 {
		t.Fatalf("%s %s: %d %s", method, path, code, answer)
	}
	return answer
}

func scheduleRoles(db *fakeDB) []string {
	var out []string
	for name := range db.roles["orders"] {
		if kindOf(name) == "schedule" {
			out = append(out, name)
		}
	}
	return out
}

func madeAgain(t *testing.T) (*apiEnv, *azfake.Server, *fakeDB) {
	t.Helper()
	e, az, db := newScheduleAPI(t, unattachedAgain)
	az.Then[nightlyPath] = []string{nightlyJSON}
	return e, az, db
}

func TestAScheduleOfAnAppMadeAgainGetsNoOldRight(t *testing.T) {
	t.Parallel()
	e, _, db := madeAgain(t)
	db.roles["orders"]["hello.nightly.d0"] = "writer"
	e.mustAs(t, "POST", "/v1/apps/hello/deploy", deployBody(helloTOML+nightlyTOML, "v2"))
	if got := scheduleRoles(db); len(got) != 0 {
		t.Fatalf("schedules with a right: %v", got)
	}
	if db.oids["hello"] != helloOID {
		t.Fatalf("a deploy changed the old role: %v", db.oids)
	}
}

func TestAnAttachGivesAnAppMadeAgainItsOwnRole(t *testing.T) {
	t.Parallel()
	e, _, db := newScheduleAPI(t, unattachedAgain, nightlyJSON)
	db.created["other"] = true
	db.roles["other"] = map[string]string{"hello": "writer"}
	db.roles["orders"]["hello.nightly.d0"] = "writer"
	e.mustAs(t, "POST", "/v1/databases/orders/attach", `{"app":"hello","role":"reader"}`)
	if db.oids["hello"] != newHelloOID || len(db.roles["other"]) != 0 {
		t.Fatalf("role of %v, other %v", db.oids, db.roles["other"])
	}
	if got := db.roles["orders"]; len(got) != 2 || got["hello"] != "reader" || got[nightlyUser] != "reader" {
		t.Fatalf("roles: %v", got)
	}
}

func TestAnAttachSaysWhyTheOldRoleStays(t *testing.T) {
	t.Parallel()
	e, az, db := newScheduleAPI(t, unattachedAgain, nightlyJSON)
	db.dropErr = fmt.Errorf("%w hello, because objects depend on it", pgadmin.ErrRoleStays)
	code, body := e.as(t, "POST", "/v1/databases/orders/attach", `{"app":"hello"}`)
	if code != http.StatusConflict || !strings.Contains(body, "objects depend on it") || len(az.Writes()) != 0 || len(scheduleRoles(db)) != 0 {
		t.Fatalf("attach: %d %s %+v %v", code, body, az.Writes(), db.roles)
	}
}

func TestDatabaseUsersKnowAnAppMadeAgain(t *testing.T) {
	t.Parallel()
	e, _, db := newScheduleAPI(t, unattachedAgain, nightlyJSON)
	if code, body := e.as(t, "PUT", "/v1/databases/orders/users/hello", `{"role":"reader"}`); code != 404 || !strings.Contains(body, "shipelle db users add") {
		t.Fatalf("set-role: %d %s", code, body)
	}
	e.mustAs(t, "POST", "/v1/databases/orders/users", `{"who":"hello","role":"reader"}`)
	if db.oids["hello"] != newHelloOID || db.roles["orders"][nightlyUser] != "reader" {
		t.Fatalf("roles: %v of %v", db.roles, db.oids)
	}
}

func TestSchedulesKeepTheirRightsWhenAnAppIsDeployedAgain(t *testing.T) {
	t.Parallel()
	for name, toml := range map[string]string{
		"deployed again":  nightlyTOML,
		"changed":         strings.Replace(nightlyTOML, "0 2", "5 3", 1),
		"another is made": nightlyTOML + hourlyTOML,
	} {
		e, az, db := newScheduleAPI(t, attachedJSON, nightlyJSON)
		db.oids["hello"] = strings.ToUpper(helloOID)
		db.roles["orders"][nightlyUser] = "writer"
		az.Then[jobsList+"/hello-hourly"] = []string{strings.NewReplacer("nightly", "hourly", nightlyOID, "c1c1c1c1-1111-4222-8333-666666666666").Replace(nightlyJSON)}
		e.mustAs(t, "POST", "/v1/apps/hello/deploy", deployBody(helloTOML+toml, "v2"))
		if db.roles["orders"][nightlyUser] != "writer" || slices.Contains(db.calls, "detach orders "+nightlyUser) || len(scheduleRoles(db)) != strings.Count(toml, "[[schedules]]") {
			t.Errorf("%s: roles %v, calls %v", name, db.roles, db.calls)
		}
	}
}

func TestDestroyRemovesTheDatabaseRole(t *testing.T) {
	t.Parallel()
	for name, app := range map[string]string{"attached": attachedJSON, "given by db users": strings.Replace(attachedJSON, `"Database":"orders",`, "", 1)} {
		e, _, db := newScheduleAPI(t, app)
		e.mustAs(t, "DELETE", "/v1/apps/hello", `{"confirm":"hello"}`)
		if len(db.roles["orders"]) != 0 || db.oids["hello"] != "" {
			t.Errorf("%s: roles %v of %v", name, db.roles, db.oids)
		}
	}
	e, _, db := newScheduleAPI(t, unattachedAgain)
	e.mustAs(t, "DELETE", "/v1/apps/hello", `{"confirm":"hello"}`)
	if db.oids["hello"] != helloOID {
		t.Fatal("the role of another identity is removed")
	}
}

func TestDestroySaysThatTheDatabaseRoleIsLeft(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		breaks func(*fakeDB)
		want   string
	}{
		"unreachable": {func(db *fakeDB) { db.down = errors.New("dial tcp: no answer") }, "dial tcp: no answer"},
		"owns tables": {func(db *fakeDB) {
			db.dropErr = fmt.Errorf("%w hello, because objects depend on it", pgadmin.ErrRoleStays)
		}, "objects depend on it"},
	} {
		e, az, db := newScheduleAPI(t, attachedJSON, nightlyJSON)
		db.roles["orders"][nightlyUser] = "writer"
		c.breaks(db)
		code, body := e.as(t, "DELETE", "/v1/apps/hello", `{"confirm":"hello"}`)
		if code != 502 || !strings.Contains(body, "the app hello is destroyed, but its Postgres role hello") || !strings.Contains(body, c.want) || !strings.Contains(body, "no table is removed") || strings.Contains(body, "run shipelle destroy") {
			t.Fatalf("%s: %d %s", name, code, body)
		}
		if _, held := az.ARM[nightlyPath]; held {
			t.Fatalf("%s: the job keeps the identity that has the rights", name)
		}
		db.down, db.dropErr = nil, nil
		az.ARM[appsPath+"hello"] = unattachedAgain
		withJobs(az)
		az.Then[nightlyPath] = []string{nightlyJSON}
		e.mustAs(t, "POST", "/v1/apps/hello/deploy", deployBody(strings.Replace(helloTOML, `secrets = ["greeting"]`, "", 1)+nightlyTOML, "v3"))
		if got := scheduleRoles(db); len(got) != 0 {
			t.Fatalf("%s: a schedule of the new app has a right: %v", name, got)
		}
	}
}
