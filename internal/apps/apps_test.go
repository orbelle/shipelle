package apps

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/orbelle/shipelle/internal/arm"
	"github.com/orbelle/shipelle/internal/auth"
	"github.com/orbelle/shipelle/internal/azfake"
	"github.com/orbelle/shipelle/internal/loganalytics"
)

func dev(t *testing.T) (*azfake.Server, arm.Client) {
	s := azfake.New(t)
	azfake.Dev(s)
	scope := azfake.Scope
	return s, arm.Client{BaseURL: s.URL, Scope: scope, Tokens: auth.Static("tok"), HTTP: s.Client()}
}

func TestListApps(t *testing.T) {
	s, c := dev(t)
	list, err := List(context.Background(), c, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 2 || list[0].Name != "api" || list[1].Name != "web" {
		t.Fatalf("apps %+v", list)
	}
	web, api := list[1], list[0]
	if web.Image != "sharedregistry.azurecr.io/web:1.2.0" || web.Revision != "web--r2" || web.Health != "Healthy" || web.Replicas != 2 || web.URL != "https://web.dev.example.com" {
		t.Fatalf("web %+v", web)
	}
	if api.URL != "" || api.Health != "unknown" || api.Replicas != 0 {
		t.Fatalf("api %+v", api)
	}
	if web.Access != "public" || api.Access != "internal" {
		t.Fatalf("access from ingress: web %s api %s", web.Access, api.Access)
	}
	s.CheckReadOnlyInScope(t)
}

func TestAccessFromTag(t *testing.T) {
	for tag, want := range map[string]string{"private": "private", "public": "public", "internal": "internal", "other": "public", "": "public"} {
		a := containerApp{Tags: map[string]string{"Access": tag}}
		a.Properties.Configuration.Ingress = &ingress{External: true}
		if got := a.access(); got != want {
			t.Errorf("tag %q: %s, want %s", tag, got, want)
		}
	}
	s, c := dev(t)
	s.ARM[azfake.GroupPath+"/providers/Microsoft.App/containerApps/web"] = `{"name":"web","tags":{"Access":"private"},"properties":{"configuration":{"ingress":{"external":true,"fqdn":"web.dev.example.com"}}}}`
	s.ARM[azfake.GroupPath+"/providers/Microsoft.App/containerApps/web/revisions"] = `{"value":[]}`
	st, err := GetStatus(context.Background(), c, "web", "")
	if err != nil || st.Access != "private" {
		t.Fatalf("status access %+v %v", st, err)
	}
	s.CheckReadOnlyInScope(t)
}

func TestStatus(t *testing.T) {
	s, c := dev(t)
	st, err := GetStatus(context.Background(), c, "web", "")
	if err != nil {
		t.Fatal(err)
	}
	if st.URL != "https://web.dev.example.com" || st.Access != "public" || st.Identity != "00000000-0000-0000-0000-00000000beef" || len(st.Revisions) != 2 {
		t.Fatalf("status %+v", st)
	}
	if st.Revisions[0].Name != "web--r2" || st.Revisions[0].Traffic != 90 || st.Revisions[1].Traffic != 10 {
		t.Fatalf("traffic %+v", st.Revisions)
	}
	if !st.LastDeploy.Equal(time.Date(2026, 11, 22, 6, 0, 0, 0, time.UTC)) {
		t.Fatalf("last deploy %v", st.LastDeploy)
	}
	s.CheckReadOnlyInScope(t)
}

func TestStatusAfterRollback(t *testing.T) {
	s, c := dev(t)
	s.ARM[azfake.GroupPath+"/providers/Microsoft.App/containerApps/vol"] = `{"name":"vol","properties":{"latestRevisionName":"vol--r3","configuration":{"activeRevisionsMode":"Multiple","ingress":{"external":true,"fqdn":"vol.dev.example.com","traffic":[{"revisionName":"vol--r2","weight":100}]}}}}`
	s.ARM[azfake.GroupPath+"/providers/Microsoft.App/containerApps/vol/revisions"] = `{"value":[
		{"name":"vol--r1","properties":{"createdTime":"2026-12-07T21:00:00Z","active":false,"trafficWeight":0,"healthState":"None","runningState":"Stopped"}},
		{"name":"vol--r2","properties":{"createdTime":"2026-12-07T22:00:00Z","active":true,"trafficWeight":100,"healthState":"Healthy","runningState":"Running"}},
		{"name":"vol--r3","properties":{"createdTime":"2026-12-07T22:10:00Z","active":false,"trafficWeight":0,"healthState":"None","runningState":"Activating"}}]}`
	st, err := GetStatus(context.Background(), c, "vol", "")
	if err != nil || len(st.Revisions) != 3 {
		t.Fatalf("status %+v %v", st, err)
	}
	got := map[string]Revision{}
	for _, r := range st.Revisions {
		got[r.Name] = r
	}
	if r := got["vol--r2"]; r.Traffic != 100 || !r.Active || r.Health != "Healthy" {
		t.Fatalf("the last healthy revision: %+v", r)
	}
	if r := got["vol--r3"]; r.Traffic != 0 || r.Active {
		t.Fatalf("the failing revision: %+v", r)
	}
	s.CheckReadOnlyInScope(t)
}

func TestStatusUnknown(t *testing.T) {
	_, c := dev(t)
	if _, err := GetStatus(context.Background(), c, "nope", ""); err == nil || err.Error() != "app nope not found in env dev" {
		t.Fatalf("unknown app: %v", err)
	}
}

func TestCheckName(t *testing.T) {
	for _, ok := range []string{"web", "a1", "orders-api"} {
		if CheckName(ok) != nil {
			t.Errorf("%q refused", ok)
		}
	}
	for _, bad := range []string{"", "a", "Web", "web/../x", "x' or 1==1 //", "-web", strings.Repeat("a", 33)} {
		if CheckName(bad) == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestWorkspace(t *testing.T) {
	_, c := dev(t)
	ws, err := Workspace(context.Background(), c)
	if err != nil || ws != azfake.Workspace {
		t.Fatalf("workspace %q %v", ws, err)
	}
	s := azfake.New(t)
	scope := azfake.Scope
	empty := arm.Client{BaseURL: s.URL, Scope: scope, Tokens: auth.Static("tok"), HTTP: s.Client()}
	s.ARM[azfake.GroupPath+"/providers/Microsoft.App/managedEnvironments"] = `{"value":[]}`
	if _, err := Workspace(context.Background(), empty); err == nil {
		t.Fatal("no environment accepted")
	}
}

func TestLogs(t *testing.T) {
	s, _ := dev(t)
	var queries []string
	s.Logs = func(q string) (int, string) {
		queries = append(queries, q)
		return 200, azfake.Rows(
			[]any{"2026-11-22T07:00:02Z", "web--r2", "stdout", "second\n"},
			[]any{"2026-11-22T07:00:01Z", "web--r2", "stderr", "first"},
		)
	}
	q := loganalytics.Client{BaseURL: s.URL, Tokens: auth.Static("tok"), HTTP: s.Client()}
	after := time.Date(2026, 11, 22, 6, 0, 0, 0, time.UTC)
	lines, err := Logs(context.Background(), q, azfake.Workspace, "web", after, 50)
	if err != nil {
		t.Fatal(err)
	}
	if len(lines) != 2 || lines[0].Line != "first" || lines[1].Line != "second" || lines[0].Stream != "stderr" {
		t.Fatalf("lines %+v", lines)
	}
	want := "ContainerAppConsoleLogs_CL | where ContainerAppName_s == 'web' | where TimeGenerated > datetime(2026-11-22T06:00:00Z) | project TimeGenerated, RevisionName_s, Stream_s, Log_s | top 50 by TimeGenerated desc"
	if len(queries) != 1 || queries[0] != want {
		t.Fatalf("query %q", queries)
	}
	if _, err := Logs(context.Background(), q, azfake.Workspace, "x' | take 1 //", after, 50); err == nil {
		t.Fatal("bad name reached the query")
	}
	s.Logs = func(string) (int, string) { return 400, "Failed to resolve table or column expression" }
	if _, err := Logs(context.Background(), q, azfake.Workspace, "web", after, 50); !errors.Is(err, loganalytics.ErrNoLogs) {
		t.Fatalf("no table: %v", err)
	}
	s.CheckReadOnlyInScope(t)
}

const urlsList = `{"value":[
		{"name":"shipelle","tags":{"Access":"public"},"properties":{"latestRevisionName":"shipelle--1","runningStatus":"Running","managedEnvironmentId":"/subscriptions/s/resourceGroups/rg/providers/Microsoft.App/managedEnvironments/dev-cae",
			"configuration":{"ingress":{"external":true,"fqdn":"shipelle.env.example.com","customDomains":[{"name":"shipelle.example.org","bindingType":"SniEnabled","certificateId":"/c/shipelle-example-org"},{"name":"pending.example.org","bindingType":"Disabled"},{"name":"nocert.example.org","bindingType":"SniEnabled"}]}},
			"template":{"containers":[{"image":"reg/shipelle:1"}]}}},
		{"name":"web","tags":{"Access":"private"},"properties":{"latestRevisionName":"web--r2","runningStatus":"Running","managedEnvironmentId":"/subscriptions/s/resourceGroups/rg/providers/Microsoft.App/managedEnvironments/dev-cae",
			"configuration":{"ingress":{"external":true,"fqdn":"web.env.example"}},
			"template":{"containers":[{"image":"reg/web:1"}]}}},
		{"name":"api","tags":{"Access":"internal"},"properties":{"latestRevisionName":"api--r1","runningStatus":"Running","managedEnvironmentId":"/subscriptions/s/resourceGroups/rg/providers/Microsoft.App/managedEnvironments/dev-cae",
			"configuration":{"ingress":{"external":false,"fqdn":"api.internal.env.example"}},
			"template":{"containers":[{"image":"reg/api:1"}]}}}
	]}`

func envWithSuffix(suffix string) string {
	return `{"value":[{"name":"dev-cae","properties":{"customDomainConfiguration":{"dnsSuffix":"` + suffix + `"}}}]}`
}

func urlsServer(t *testing.T, suffix string) (*azfake.Server, arm.Client) {
	s, c := dev(t)
	apps := azfake.GroupPath + "/providers/Microsoft.App/containerApps"
	s.ARM[apps] = urlsList
	envs := azfake.GroupPath + "/providers/Microsoft.App/managedEnvironments"
	s.ARM[envs] = envWithSuffix(suffix)
	s.ARM[envs+"/dev-cae"] = `{"name":"dev-cae","properties":{"customDomainConfiguration":{"dnsSuffix":"` + suffix + `"}}}`
	s.ARM[apps+"/shipelle"] = `{"name":"shipelle","tags":{"Access":"public"},"properties":{"managedEnvironmentId":"/x/managedEnvironments/dev-cae","configuration":{"ingress":{"external":true,"fqdn":"shipelle.env.example.com","customDomains":[{"name":"shipelle.example.org","bindingType":"SniEnabled","certificateId":"/c/shipelle-example-org"}]}}}}`
	s.ARM[apps+"/shipelle/revisions"] = `{"value":[]}`
	return s, c
}

func byName(list []App) map[string]App {
	out := map[string]App{}
	for _, a := range list {
		out[a.Name] = a
	}
	return out
}

func TestURLsCustomDomainAndDefault(t *testing.T) {
	s, c := urlsServer(t, "")
	list, err := List(context.Background(), c, "")
	if err != nil {
		t.Fatal(err)
	}
	got := byName(list)
	if u := strings.Join(got["shipelle"].URLs, " "); u != "https://shipelle.example.org https://shipelle.env.example.com" || got["shipelle"].URL != "https://shipelle.env.example.com" {
		t.Fatalf("shipelle urls %q url %q", u, got["shipelle"].URL)
	}
	if u := strings.Join(got["web"].URLs, " "); u != "https://web.env.example" {
		t.Fatalf("web urls %q", u)
	}
	if got["api"].URLs == nil || len(got["api"].URLs) != 0 {
		t.Fatalf("internal api urls %#v", got["api"].URLs)
	}
	st, err := GetStatus(context.Background(), c, "shipelle", "")
	if err != nil || strings.Join(st.URLs, " ") != "https://shipelle.example.org https://shipelle.env.example.com" {
		t.Fatalf("status urls %v %v", st.URLs, err)
	}
	s.CheckReadOnlyInScope(t)
}

func TestURLsWithEnvironmentSuffix(t *testing.T) {
	_, c := urlsServer(t, "shipelle.example.org.")
	list, err := List(context.Background(), c, "")
	if err != nil {
		t.Fatal(err)
	}
	got := byName(list)
	if u := strings.Join(got["web"].URLs, " "); u != "https://web.shipelle.example.org https://web.env.example" {
		t.Fatalf("web urls with suffix %q", u)
	}
	if u := strings.Join(got["shipelle"].URLs, " "); u != "https://shipelle.example.org https://shipelle.shipelle.example.org https://shipelle.env.example.com" {
		t.Fatalf("shipelle urls with suffix %q", u)
	}
	if len(got["api"].URLs) != 0 {
		t.Fatalf("internal api gained urls %v", got["api"].URLs)
	}
	st, err := GetStatus(context.Background(), c, "shipelle", "")
	if err != nil || strings.Join(st.URLs, " ") != "https://shipelle.example.org https://shipelle.shipelle.example.org https://shipelle.env.example.com" {
		t.Fatalf("status with suffix %v %v", st.URLs, err)
	}
	a := containerApp{Name: "web"}
	a.Properties.Configuration.Ingress = &ingress{External: true, FQDN: "web.shipelle.example.org"}
	if u := strings.Join(a.urls("shipelle.example.org"), " "); u != "https://web.shipelle.example.org" {
		t.Fatalf("fqdn on the suffix listed twice: %q", u)
	}
	a.Properties.Configuration.Ingress = nil
	if len(a.urls("shipelle.example.org")) != 0 {
		t.Fatal("an app with no ingress has urls")
	}
}

func TestURLsEnvironmentUnreadable(t *testing.T) {
	s, c := urlsServer(t, "shipelle.example.org")
	envs := azfake.GroupPath + "/providers/Microsoft.App/managedEnvironments"
	s.Fail["GET "+envs] = 500
	s.Fail["GET "+envs+"/dev-cae"] = 500
	list, err := List(context.Background(), c, "")
	if err != nil {
		t.Fatalf("an unreadable environment failed the list: %v", err)
	}
	if u := strings.Join(byName(list)["web"].URLs, " "); u != "https://web.env.example" {
		t.Fatalf("web urls without the environment %q", u)
	}
	st, err := GetStatus(context.Background(), c, "shipelle", "")
	if err != nil || strings.Join(st.URLs, " ") != "https://shipelle.example.org https://shipelle.env.example.com" {
		t.Fatalf("status without the environment %v %v", st.URLs, err)
	}
}

func TestProtection(t *testing.T) {
	for _, c := range []struct {
		name string
		tags map[string]string
		self string
		want string
	}{
		{"shipelle", map[string]string{"ManagedBy": "terraform", "Protected": "true"}, "shipelle", BySelf},
		{"web", map[string]string{"Protected": "true"}, "shipelle", ByProtectedTag},
		{"web", map[string]string{"Protected": " TRUE "}, "", ByProtectedTag},
		{"infra", map[string]string{"ManagedBy": "Terraform"}, "shipelle", ByTerraformTag},
		{"web", map[string]string{"ManagedBy": "shipelle", "Protected": "false"}, "shipelle", ""},
		{"web", nil, "", ByAnotherOwner},
		{"web", map[string]string{"ManagedBy": "other"}, "shipelle", ByAnotherOwner},
	} {
		if got := Protection(c.name, c.tags, c.self); got != c.want {
			t.Errorf("Protection(%s, %v, %q) = %q, want %q", c.name, c.tags, c.self, got, c.want)
		}
	}
}

func TestListAndStatusMarkProtected(t *testing.T) {
	az, c := dev(t)
	az.ARM[azfake.GroupPath+"/providers/Microsoft.App/containerApps"] = `{"value":[{"name":"shipelle","tags":{"ManagedBy":"terraform"}},{"name":"guarded","tags":{"Protected":"true"}},{"name":"web","tags":{"ManagedBy":"shipelle"}}]}`
	az.ARM[azfake.GroupPath+"/providers/Microsoft.App/containerApps/guarded"] = `{"name":"guarded","tags":{"Protected":"true"}}`
	az.ARM[azfake.GroupPath+"/providers/Microsoft.App/containerApps/guarded/revisions"] = `{"value":[]}`
	list, err := List(context.Background(), c, "shipelle")
	if err != nil || len(list) != 3 {
		t.Fatalf("list: %v %v", list, err)
	}
	got := map[string]string{}
	for _, a := range list {
		if a.Protected != (a.ProtectedBy != "") {
			t.Fatalf("%s: protected %v by %q", a.Name, a.Protected, a.ProtectedBy)
		}
		got[a.Name] = a.ProtectedBy
	}
	if got["shipelle"] != BySelf || got["guarded"] != ByProtectedTag || got["web"] != "" {
		t.Fatalf("protection: %v", got)
	}
	st, err := GetStatus(context.Background(), c, "guarded", "shipelle")
	if err != nil || !st.Protected || st.ProtectedBy != ByProtectedTag {
		t.Fatalf("status: %+v %v", st, err)
	}
}

func TestListAndStatusAppTags(t *testing.T) {
	az, c := dev(t)
	az.ARM[azfake.GroupPath+"/providers/Microsoft.App/containerApps"] = `{"value":[{"name":"web","tags":{"ManagedBy":"shipelle","Access":"public","ShipelleTag.group":"acme","ShipelleTag.team":"platform","ShipelleTag.":"x","Other":"y"}},{"name":"api","tags":{"ManagedBy":"shipelle"}}]}`
	az.ARM[azfake.GroupPath+"/providers/Microsoft.App/containerApps/web"] = `{"name":"web","tags":{"ShipelleTag.group":"acme"}}`
	az.ARM[azfake.GroupPath+"/providers/Microsoft.App/containerApps/web/revisions"] = `{"value":[]}`
	list, err := List(context.Background(), c, "")
	if err != nil || len(list) != 2 {
		t.Fatalf("list: %v %v", list, err)
	}
	api, web := list[0], list[1]
	if len(web.Tags) != 2 || web.Tags["group"] != "acme" || web.Tags["team"] != "platform" {
		t.Fatalf("web tags %v", web.Tags)
	}
	if api.Tags != nil {
		t.Fatalf("api tags %v", api.Tags)
	}
	raw, _ := json.Marshal(list)
	if !strings.Contains(string(raw), `"tags":{"group":"acme","team":"platform"}`) || strings.Count(string(raw), `"tags"`) != 1 {
		t.Fatalf("json: %s", raw)
	}
	st, err := GetStatus(context.Background(), c, "web", "")
	if err != nil || st.Tags["group"] != "acme" {
		t.Fatalf("status tags %+v %v", st, err)
	}
	az.CheckReadOnlyInScope(t)
}
