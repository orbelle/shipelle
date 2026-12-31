package server

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/golang-jwt/jwt/v5"

	"github.com/orbelle/shipelle/internal/azfake"
)

const (
	jobsList     = azfake.GroupPath + "/providers/Microsoft.App/jobs"
	nightlyPath  = jobsList + "/hello-nightly"
	nightlyOID   = "c0c0c0c0-1111-4222-8333-666666666666"
	nightlyUser  = "hello.nightly.d1"
	nightlyTOML  = "\n[[schedules]]\nname = \"nightly\"\nschedule = \"0 2 * * *\"\ncommand = [\"/app\", \"clean\"]\n"
	hourlyTOML   = "\n[[schedules]]\nname = \"hourly\"\nschedule = \"0 * * * *\"\ncommand = [\"/app\", \"sum\"]\n"
	nightlyJSON  = `{"name":"hello-nightly","tags":{"Environment":"dev","App":"hello","ManagedBy":"shipelle","Schedule":"nightly","DatabaseUser":"` + nightlyUser + `"},"identity":{"type":"SystemAssigned,UserAssigned","principalId":"` + nightlyOID + `"},"properties":{"configuration":{"triggerType":"Schedule","replicaTimeout":3600,"scheduleTriggerConfig":{"cronExpression":"0 2 * * *"},"secrets":[{"name":"old"}]},"template":{"containers":[{"name":"schedule","image":"old","command":["/app","clean"]}]}}}`
	foreignJSON  = `{"name":"theirs","tags":{"App":"hello","Schedule":"nightly"},"identity":{"principalId":"d0d0d0d0-1111-4222-8333-777777777777"},"properties":{}}`
	attachedJSON = `{"name":"hello","tags":{"Environment":"dev","App":"hello","ManagedBy":"shipelle","Access":"public","Database":"orders","DatabaseRole":"writer","DatabaseHost":"` + pgHost + `"},"identity":{"type":"SystemAssigned,UserAssigned","principalId":"` + helloOID + `","userAssignedIdentities":{"` + pullIdentity + `":{},"/x/reports":{}}},"properties":{"template":{"containers":[{"name":"hello","image":"sharedregistry.azurecr.io/hello:v1","env":[{"name":"MODE","value":"dev"},{"name":"PGUSER","value":"hello"},{"name":"DATABASE_URL","value":"postgres://hello@x"}]}]}}}`
)

var errRefused = errors.New("refused by the fake database")

func withJobs(az *azfake.Server, jobs ...string) {
	az.ARM[jobsList] = `{"value":[` + strings.Join(jobs, ",") + `]}`
	az.ARM[nightlyPath] = nightlyJSON
}

func newScheduleAPI(t *testing.T, app string, jobs ...string) (*apiEnv, *azfake.Server, *fakeDB) {
	t.Helper()
	e, az, db := newDBAPI(t)
	e.fastOps()
	az.ARM[appsPath+"hello"] = app
	az.ARM[pgServersPath+"/dev-psql/databases"] = `{"value":[{"name":"postgres"},{"name":"orders"},{"name":"Other"},{"name":"unmade"}]}`
	db.created["orders"] = true
	db.roles["orders"] = map[string]string{"hello": "writer"}
	db.oids["hello"] = helloOID
	withJobs(az, jobs...)
	return e, az, db
}

func jobWrites(az *azfake.Server) []azfake.Request {
	return slices.DeleteFunc(az.Writes(), func(r azfake.Request) bool { return !strings.HasPrefix(r.Path, jobsList+"/") })
}

func oneJobWrite(t *testing.T, az *azfake.Server, method string) map[string]any {
	t.Helper()
	w := jobWrites(az)
	if len(w) != 1 || w[0].Method != method || w[0].Path != nightlyPath {
		t.Fatalf("job writes: %+v", w)
	}
	var body map[string]any
	if w[0].Body != "" {
		if err := json.Unmarshal([]byte(w[0].Body), &body); err != nil {
			t.Fatal(err)
		}
	}
	return body
}

func (e *apiEnv) as(t *testing.T, method, path, body string) (int, string) {
	t.Helper()
	return e.call(t, method, path, e.is.sign("k1", claims(nil)), body)
}

func TestDeployRunsACommandOnASchedule(t *testing.T) {
	t.Parallel()
	e, az, db := newScheduleAPI(t, attachedJSON)
	az.Then[nightlyPath] = []string{nightlyJSON}
	code, body := e.as(t, "POST", "/v1/apps/hello/deploy", deployBody(helloTOML+nightlyTOML, "v2"))
	if code != 200 || !strings.Contains(body, `"schedules":["nightly"]`) {
		t.Fatalf("deploy: %d %s", code, body)
	}
	put := oneJobWrite(t, az, "PUT")
	tags := put["tags"].(map[string]any)
	user, _ := tags["DatabaseUser"].(string)
	if tags["ManagedBy"] != "shipelle" || tags["App"] != "hello" || tags["Schedule"] != "nightly" || !strings.HasPrefix(user, "hello.nightly.d") {
		t.Fatalf("tags: %v", tags)
	}
	ids := put["identity"].(map[string]any)
	named := ids["userAssignedIdentities"].(map[string]any)
	if ids["type"] != "SystemAssigned,UserAssigned" || len(named) != 2 || named[pullIdentity] == nil || named["/x/reports"] == nil {
		t.Fatalf("identity: %v", ids)
	}
	props := put["properties"].(map[string]any)
	if put["location"] != "westeurope" || props["environmentId"] != envID || props["workloadProfileName"] != "Consumption" {
		t.Fatalf("place: %v", put)
	}
	cfg := props["configuration"].(map[string]any)
	trigger, _ := json.Marshal(cfg["scheduleTriggerConfig"])
	if cfg["triggerType"] != "Schedule" || cfg["replicaTimeout"] != float64(3600) || cfg["replicaRetryLimit"] != float64(0) || string(trigger) != `{"cronExpression":"0 2 * * *","parallelism":1,"replicaCompletionCount":1}` {
		t.Fatalf("configuration: %v", cfg)
	}
	secrets, _ := json.Marshal(cfg["secrets"])
	if string(secrets) != `[{"name":"greeting","value":"hi there"},{"name":"other","value":"not-declared"}]` {
		t.Fatalf("secrets: %d", len(secrets))
	}
	tmpl := props["template"].(map[string]any)
	c := tmpl["containers"].([]any)[0].(map[string]any)
	command, _ := json.Marshal(c["command"])
	if c["image"] != "sharedregistry.azurecr.io/shipelle-hello:v2" || string(command) != `["/app","clean"]` || c["probes"] != nil {
		t.Fatalf("container: %v", c)
	}
	if len(tmpl["volumes"].([]any)) != 1 || len(c["volumeMounts"].([]any)) != 1 {
		t.Fatalf("declared secrets are not mounted: %v", tmpl)
	}
	env := map[string]string{}
	for _, v := range c["env"].([]any) {
		m := v.(map[string]any)
		env[m["name"].(string)], _ = m["value"].(string)
		if ref, ok := m["secretRef"].(string); ok {
			env[m["name"].(string)] = "ref " + ref
		}
	}
	if env["MODE"] != "dev-override" || env["GREETING"] != "ref greeting" || env["PGDATABASE"] != "orders" || env["PGUSER"] != user || !strings.Contains(env["DATABASE_URL"], "postgres://"+user+"@"+pgHost) {
		t.Fatalf("env: %v", env)
	}
	if db.roles["orders"][user] != "writer" || !slices.Contains(db.calls, "attach orders "+user+" "+nightlyOID+" service writer") {
		t.Fatalf("roles: %v, calls %v", db.roles, db.calls)
	}
	for _, w := range az.Writes() {
		if w.Path == appsPath+"hello" && !strings.Contains(w.Body, `{"name":"PGUSER","value":"hello"}`) {
			t.Fatalf("the app signs in as its schedule: %s", w.Body)
		}
	}
	if strings.Contains(e.logs.String(), "hi there") || strings.Contains(body, "hi there") {
		t.Fatal("a secret value is shown")
	}
}

func TestDeployKeepsTheUserOfASchedule(t *testing.T) {
	t.Parallel()
	e, az, db := newScheduleAPI(t, attachedJSON, nightlyJSON)
	db.roles["orders"][nightlyUser] = "writer"
	if code, body := e.as(t, "POST", "/v1/apps/hello/deploy", deployBody(helloTOML+nightlyTOML, "v2")); code != 200 {
		t.Fatalf("deploy: %d %s", code, body)
	}
	if user := oneJobWrite(t, az, "PUT")["tags"].(map[string]any)["DatabaseUser"]; user != nightlyUser {
		t.Fatalf("user: %v", user)
	}
	if db.roles["orders"][nightlyUser] != "writer" || slices.Contains(db.calls, "detach orders "+nightlyUser) {
		t.Fatalf("roles: %v, calls %v", db.roles, db.calls)
	}
}

func TestDeployRemovesAScheduleThatLeftTheFile(t *testing.T) {
	t.Parallel()
	e, az, db := newScheduleAPI(t, attachedJSON, nightlyJSON, foreignJSON)
	db.roles["orders"][nightlyUser] = "writer"
	db.roles["orders"]["hello.gone.d0"] = "reader"
	db.roles["orders"]["hello-two.nightly.d0"] = "reader"
	if code, body := e.as(t, "POST", "/v1/apps/hello/deploy", deployBody(helloTOML, "v2")); code != 200 {
		t.Fatalf("deploy: %d %s", code, body)
	}
	oneJobWrite(t, az, "DELETE")
	if _, held := az.ARM[nightlyPath]; held {
		t.Fatal("the job is still there")
	}
	if got := db.roles["orders"]; len(got) != 2 || got["hello"] != "writer" || got["hello-two.nightly.d0"] != "reader" {
		t.Fatalf("roles: %v", got)
	}
}

func TestScheduleRolesLeavePeopleAlone(t *testing.T) {
	t.Parallel()
	e, _, db := newScheduleAPI(t, attachedJSON, nightlyJSON)
	kept := []string{"hello.ops@example.com", "hello.ops.d1@example.com", "hello.ops"}
	for _, who := range kept {
		db.roles["orders"][who] = "reader"
	}
	db.roles["orders"][nightlyUser] = "writer"
	for _, c := range [][3]string{
		{"POST", "/v1/databases/orders/attach", `{"app":"hello","role":"reader"}`},
		{"POST", "/v1/databases/orders/detach", `{"app":"hello"}`},
		{"POST", "/v1/apps/hello/deploy", deployBody(helloTOML, "v2")},
	} {
		if code, body := e.as(t, c[0], c[1], c[2]); code != 200 {
			t.Fatalf("%s: %d %s", c[1], code, body)
		}
		for _, who := range kept {
			if db.roles["orders"][who] != "reader" {
				t.Fatalf("%s took the role of %s: %v", c[1], who, db.roles)
			}
		}
	}
	if db.roles["orders"][nightlyUser] != "" {
		t.Fatalf("roles: %v", db.roles)
	}
}

func TestAnAppWithoutSchedulesOnlyReadsJobs(t *testing.T) {
	t.Parallel()
	e, az, _ := newScheduleAPI(t, attachedJSON)
	for _, c := range [][3]string{
		{"POST", "/v1/apps/hello/deploy", deployBody(helloTOML, "v2")},
		{"POST", "/v1/databases/orders/attach", `{"app":"hello","role":"reader"}`},
		{"DELETE", "/v1/apps/hello", `{"confirm":"hello"}`},
	} {
		if code, body := e.as(t, c[0], c[1], c[2]); code != 200 || len(jobWrites(az)) != 0 {
			t.Fatalf("%s: %d %s %+v", c[1], code, body, jobWrites(az))
		}
	}
}

func TestDeployRefusesAJobThatShipelleDidNotMake(t *testing.T) {
	t.Parallel()
	theirs := strings.Replace(nightlyJSON, `"ManagedBy":"shipelle",`, "", 1)
	e, az, _ := newScheduleAPI(t, attachedJSON, theirs)
	code, body := e.as(t, "POST", "/v1/apps/hello/deploy", deployBody(helloTOML+nightlyTOML, "v2"))
	if code != 409 || !strings.Contains(body, "a job that shipelle did not make for it has that name") || len(az.Writes()) != 0 {
		t.Fatalf("foreign job: %d %s %+v", code, body, az.Writes())
	}
}

func TestDeployReportsASchedulesFailure(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		toml, want string
		breaks     func(*azfake.Server, *fakeDB)
	}{
		"no right":     {nightlyTOML, "schedule nightly is not set up: no access", func(az *azfake.Server, _ *fakeDB) { az.Fail["PUT "+nightlyPath] = 403 }},
		"Azure fails":  {nightlyTOML, "Azure failed to set up job hello-nightly: Refused", func(az *azfake.Server, _ *fakeDB) { az.Async["PUT "+nightlyPath] = "Failed" }},
		"role":         {nightlyTOML, "are not in line with the app's", func(_ *azfake.Server, db *fakeDB) { db.err = errRefused }},
		"removal":      {"", "schedule nightly is not removed", func(az *azfake.Server, _ *fakeDB) { az.Fail["DELETE "+nightlyPath] = 403 }},
		"not finished": {"", "Azure has not finished removing job hello-nightly", func(az *azfake.Server, _ *fakeDB) { az.Async["DELETE "+nightlyPath] = "InProgress" }},
	} {
		e, az, db := newScheduleAPI(t, attachedJSON, nightlyJSON)
		c.breaks(az, db)
		code, body := e.as(t, "POST", "/v1/apps/hello/deploy", deployBody(helloTOML+c.toml, "v2"))
		if code != 502 || !strings.Contains(body, c.want) || !strings.Contains(body, "app hello is deployed as revision hello--d") || !strings.Contains(body, "run shipelle deploy again") {
			t.Errorf("%s: %d %s", name, code, body)
		}
	}
}

func TestDeployKeepsAJobWhoseRoleIsNotTaken(t *testing.T) {
	t.Parallel()
	e, az, db := newScheduleAPI(t, attachedJSON, nightlyJSON)
	db.roles["orders"][nightlyUser] = "writer"
	db.err = errRefused
	if code, body := e.as(t, "POST", "/v1/apps/hello/deploy", deployBody(helloTOML, "v2")); code != 502 || len(jobWrites(az)) != 0 {
		t.Fatalf("deploy: %d %s %+v", code, body, jobWrites(az))
	}
}

func TestDestroyRemovesTheSchedules(t *testing.T) {
	t.Parallel()
	e, az, db := newScheduleAPI(t, attachedJSON, nightlyJSON, foreignJSON)
	db.roles["orders"][nightlyUser] = "writer"
	code, body := e.as(t, "DELETE", "/v1/apps/hello", `{"confirm":"hello"}`)
	if code != 200 || !strings.Contains(body, `"schedulesRemoved":["nightly"]`) {
		t.Fatalf("destroy: %d %s", code, body)
	}
	oneJobWrite(t, az, "DELETE")
	if db.roles["orders"][nightlyUser] != "" {
		t.Fatalf("roles: %v", db.roles)
	}
	e, az, _ = newScheduleAPI(t, attachedJSON, nightlyJSON)
	az.Fail["DELETE "+nightlyPath] = 403
	if code, body := e.as(t, "DELETE", "/v1/apps/hello", `{"confirm":"hello"}`); code != 502 || !strings.Contains(body, "its schedules are not all removed (schedule nightly is not removed") {
		t.Fatalf("failed removal: %d %s", code, body)
	}
	delete(az.Fail, "DELETE "+nightlyPath)
	if code, body := e.as(t, "DELETE", "/v1/apps/hello", `{"confirm":"hello"}`); code != 200 || !strings.Contains(body, `"schedulesRemoved":["nightly"]`) {
		t.Fatalf("second destroy: %d %s", code, body)
	}
}

func TestDatabaseAccessReachesTheSchedules(t *testing.T) {
	t.Parallel()
	e, az, db := newScheduleAPI(t, attachedJSON, nightlyJSON)
	db.roles["orders"][nightlyUser] = "writer"
	if code, body := e.as(t, "POST", "/v1/databases/orders/attach", `{"app":"hello","role":"reader"}`); code != 200 {
		t.Fatalf("attach: %d %s", code, body)
	}
	want := []string{"detach orders " + nightlyUser, "attach orders hello " + helloOID + " service reader", "attach orders " + nightlyUser + " " + nightlyOID + " service reader"}
	if !slices.Equal(db.calls, want) {
		t.Fatalf("calls: %q", db.calls)
	}
	patch := oneJobWrite(t, az, "PATCH")
	c := patch["properties"].(map[string]any)["template"].(map[string]any)["containers"].([]any)[0].(map[string]any)
	command, _ := json.Marshal(c["command"])
	if envOf(patch)["PGUSER"]["value"] != nightlyUser || envOf(patch)["PGDATABASE"]["value"] != "orders" || string(command) != `["/app","clean"]` {
		t.Fatalf("job: %v", c)
	}
	db.calls = nil
	if code, body := e.as(t, "POST", "/v1/databases/orders/detach", `{"app":"hello"}`); code != 200 {
		t.Fatalf("detach: %d %s", code, body)
	}
	if !slices.Equal(db.calls, []string{"detach orders " + nightlyUser, "detach orders hello"}) || len(db.roles["orders"]) != 0 {
		t.Fatalf("calls: %q, roles %v", db.calls, db.roles)
	}
	w := jobWrites(az)
	if last := w[len(w)-1]; last.Method != "PATCH" || strings.Contains(last.Body, "PGUSER") || strings.Contains(last.Body, "DATABASE_URL") {
		t.Fatalf("the job keeps the database: %+v", last)
	}
}

func TestAttachReportsASchedulesFailure(t *testing.T) {
	t.Parallel()
	e, az, _ := newScheduleAPI(t, attachedJSON, nightlyJSON)
	az.Fail["PATCH "+nightlyPath] = 400
	code, body := e.as(t, "POST", "/v1/databases/orders/attach", `{"app":"hello"}`)
	if code != 502 || !strings.Contains(body, "app hello is changed, but its schedules are not: schedule nightly") {
		t.Fatalf("attach: %d %s", code, body)
	}
}

func TestDatabaseUsersReachTheSchedules(t *testing.T) {
	t.Parallel()
	app := strings.Replace(attachedJSON, `"Database":"orders",`, "", 1)
	e, az, db := newScheduleAPI(t, app, nightlyJSON)
	az.ARM[azfake.GroupPath+"/providers/Microsoft.App/containerApps"] = `{"value":[` + app + `]}`
	db.roles["orders"] = map[string]string{}
	if code, body := e.as(t, "POST", "/v1/databases/orders/users", `{"who":"hello","role":"writer"}`); code != 200 || db.roles["orders"][nightlyUser] != "writer" {
		t.Fatalf("add: %d %s %v", code, body, db.roles)
	}
	if code, body := e.as(t, "PUT", "/v1/databases/orders/users/hello", `{"role":"reader"}`); code != 200 || db.roles["orders"][nightlyUser] != "reader" {
		t.Fatalf("set-role: %d %s %v", code, body, db.roles)
	}
	if code, body := e.as(t, "GET", "/v1/databases/orders/users", ""); code != 200 || !strings.Contains(body, `{"name":"`+nightlyUser+`","role":"reader","kind":"schedule"`) {
		t.Fatalf("list: %d %s", code, body)
	}
	if code, body := e.as(t, "DELETE", "/v1/databases/orders/users/hello", ""); code != 200 || len(db.roles["orders"]) != 0 {
		t.Fatalf("remove: %d %s %v", code, body, db.roles)
	}
}

func TestSecretsReachTheSchedules(t *testing.T) {
	t.Parallel()
	for _, c := range [][2]string{{"/v1/apps/hello/secrets/deploy", ""}, {"/v1/apps/hello/secrets/sync", `{"names":["greeting"]}`}} {
		e, az, _ := newScheduleAPI(t, attachedJSON, nightlyJSON)
		if code, body := e.as(t, "POST", c[0], c[1]); code != 200 {
			t.Fatalf("%s: %d %s", c[0], code, body)
		}
		patch := oneJobWrite(t, az, "PATCH")
		cfg := patch["properties"].(map[string]any)["configuration"].(map[string]any)
		secrets, _ := json.Marshal(cfg["secrets"])
		if cfg["triggerType"] != "Schedule" || !strings.Contains(string(secrets), `"greeting"`) || strings.Contains(string(secrets), `"old"`) || envOf(patch)["GREETING"]["secretRef"] != "greeting" || envOf(patch)["PGUSER"]["value"] != nightlyUser {
			t.Fatalf("%s: %v", c[0], envOf(patch))
		}
	}
}

func TestRollbackPutsTheSchedulesBack(t *testing.T) {
	t.Parallel()
	revs := strings.Replace(revisionsJSON(revR2, revR3), `"active":true`, `"template":{"containers":[{"name":"hello","image":"registry/hello:good"}]},"active":true`, 2)
	e, az := rollbackAPI(t, rollbackAppJSON, revs)
	e.fastOps()
	withJobs(az, nightlyJSON)
	if code, body := e.as(t, "POST", "/v1/apps/hello/rollback", `{"failed":"hello--r3"}`); code != 200 {
		t.Fatalf("rollback: %d %s", code, body)
	}
	c := oneJobWrite(t, az, "PATCH")["properties"].(map[string]any)["template"].(map[string]any)["containers"].([]any)[0].(map[string]any)
	if c["image"] != "registry/hello:good" {
		t.Fatalf("job: %v", c)
	}
}

func TestDataAccessReachesTheSchedules(t *testing.T) {
	t.Parallel()
	e := newDataAPI(t)
	e.fastOps()
	withJobs(e.az, nightlyJSON, foreignJSON)
	attached := false
	for range 2 {
		if code, body := e.as(t, "POST", "/v1/data/users/attach", `{"app":"hello"}`); code != 200 {
			t.Fatalf("attach: %d %s", code, body)
		}
		w := jobWrites(e.az)
		if last := w[len(w)-1]; last.Method != "PATCH" || !strings.Contains(last.Body, `"DATA_URL"`) {
			t.Fatalf("job: %+v", last)
		}
		if attached && len(w) != 2 {
			t.Fatalf("an attach that is there already leaves the schedule behind: %+v", w)
		}
		attached = true
		e.az.ARM[appsPath+"hello"] = withDataTags(helloAppJSON, "users:reader", e.svc.srv.URL, true)
	}
	list := azfake.GroupPath + "/providers/Microsoft.App/containerApps"
	e.az.ARM[list] = `{"value":[` + withDataTags(helloAppJSON, "users:reader", e.svc.srv.URL, true) + "," + serviceJSON + `]}`
	ask := func(oid string) (int, string) {
		return e.call(t, "GET", "/v1/data/attachments?principal="+oid, e.entraToken(func(jwt.MapClaims) {}), "")
	}
	if code, body := ask(nightlyOID); code != 200 || !strings.Contains(body, `"app":"hello"`) || !strings.Contains(body, `"dataset":"users"`) {
		t.Fatalf("lookup: %d %s", code, body)
	}
	if code, body := ask("d0d0d0d0-1111-4222-8333-777777777777"); code != 404 {
		t.Fatalf("a job that shipelle did not make has the app's access: %d %s", code, body)
	}
	e.az.ARM[list] = `{"value":[` + helloAppJSON + "," + serviceJSON + `]}`
	if code, body := ask(nightlyOID); code != 200 || !strings.Contains(body, `"attachments":[]`) {
		t.Fatalf("lookup after detach: %d %s", code, body)
	}
}

func TestServiceAttachReachesTheSchedules(t *testing.T) {
	t.Parallel()
	e := newServicesAPI(t)
	e.fastOps()
	withJobs(e.az, nightlyJSON)
	if code, body := e.as(t, "POST", "/v1/services/search-api/attach", `{"app":"hello"}`); code != 200 {
		t.Fatalf("attach: %d %s", code, body)
	}
	if got := envOf(oneJobWrite(t, e.az, "PATCH"))["SEARCH_API_URL"]["value"]; got != "https://"+searchFQDN {
		t.Fatalf("job: %v", got)
	}
}

func TestRedisReachesTheSchedules(t *testing.T) {
	t.Parallel()
	e, az, _ := newRedisAPI(t)
	e.fastOps()
	az.ARM[appsPath+"hello"] = strings.Replace(attachedJSON, `"Database":"orders",`, "", 1)
	withJobs(az, nightlyJSON)
	if code, body := e.as(t, "POST", "/v1/apps/hello/redis", ""); code != 200 {
		t.Fatalf("attach: %d %s", code, body)
	}
	env := envOf(oneJobWrite(t, az, "PATCH"))
	if env["REDIS_URL"]["secretRef"] != "redis-url" || env["REDIS_KEY_PREFIX"]["secretRef"] != "redis-key-prefix" {
		t.Fatalf("job after attach: %v", env)
	}
	if code, body := e.as(t, "DELETE", "/v1/apps/hello/redis", ""); code != 200 {
		t.Fatalf("detach: %d %s", code, body)
	}
	w := jobWrites(az)
	var last map[string]any
	if err := json.Unmarshal([]byte(w[len(w)-1].Body), &last); err != nil {
		t.Fatal(err)
	}
	if env := envOf(last); len(w) != 2 || env["REDIS_URL"] != nil || env["REDIS_KEY_PREFIX"] != nil {
		t.Fatalf("job after detach: %d writes, %v", len(w), env)
	}
}

func TestScheduleJobName(t *testing.T) {
	t.Parallel()
	app := strings.Repeat("a", 32)
	long, other := scheduleJobName(app, "nightly"), scheduleJobName(app, "hourly")
	if scheduleJobName("web", "nightly") != "web-nightly" || len(long) > 32 || long == other || !strings.HasPrefix(long, "s-") {
		t.Fatalf("names: %s %s", long, other)
	}
	if user := scheduleUser(app, strings.Repeat("b", 15)); len(user) > 63 {
		t.Fatalf("%s is longer than a Postgres role name", user)
	}
}
