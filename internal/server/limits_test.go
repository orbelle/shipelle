package server

import (
	"encoding/json"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"net/http"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/orbelle/shipelle/internal/azfake"
)

const (
	limitedList = peopleList + ", bob@example.com=deployer:web+hello, cat@example.com=reader:web+hello, agent:deploy-bot=deployer:web+hello"
	limitedTo   = " is limited to the apps hello, web in env dev by SHIPELLE_SERVER_DEPLOYERS, and "
	notFinished = "Limits are not finished. Do not use them to separate teams."
)

func manyApps(n int) string {
	names := make([]string, n)
	for i := range names {
		names[i] = fmt.Sprintf("app-%d", i)
	}
	return strings.Join(names, "+")
}

func TestAnEntryNamesItsApps(t *testing.T) {
	t.Parallel()
	got := people(t, "ann@example.com=admin, bob@example.com=deployer: Web + orders-api ,cat@example.com=reader:web,agent:deploy-bot=deployer:web,dev@example.com=deployer")
	for who, want := range map[string]Person{
		"ann@example.com":  {Level: Admin},
		"bob@example.com":  {Level: Deployer, Apps: []string{"orders-api", "web"}},
		"cat@example.com":  {Level: Reader, Apps: []string{"web"}},
		"agent:deploy-bot": {Level: Deployer, Apps: []string{"web"}},
		"dev@example.com":  {Level: Deployer},
	} {
		p, ok := got[who]
		if !ok || p.Level != want.Level || !slices.Equal(p.Apps, want.Apps) || (p.Apps == nil) != (want.Apps == nil) {
			t.Errorf("%s: %+v, want %+v", who, p, want)
		}
	}
	if p := people(t, "bob@example.com=deployer:"+manyApps(100)); len(p["bob@example.com"].Apps) != 100 {
		t.Errorf("100 apps: %+v", p)
	}
}

func TestALimitThatCannotBeReadIsRefused(t *testing.T) {
	t.Parallel()
	for _, level := range []string{
		"deployer:", "deployer:web+", "deployer:+web", "deployer:web++api", "deployer: ", "deployer:web_1", "deployer:web*", "deployer:*", "deployer:web:api",
		"deployer:web api", "deployer:global", "deployer:shipelletoken", "deployer:shipellesetting", "deployer:shipelle", "deployer:web+Web", "deployer:web+api+web",
		"admin:web", "admin:", "deployer:" + manyApps(101),
	} {
		entry := "bob@example.com=" + level
		_, err := ParsePeople("ann@example.com=admin,"+entry, "shipelle")
		if err == nil || !strings.HasPrefix(err.Error(), PeopleSetting+": ") || !strings.Contains(err.Error(), strings.ToLower(strings.TrimSpace(entry))) || strings.Contains(err.Error(), "\n") {
			t.Errorf("%q: %v", entry, err)
		}
	}
	if _, err := ParsePeople("bob@example.com=owner:web", "shipelle"); err == nil || !strings.Contains(err.Error(), "bob@example.com") {
		t.Errorf("an unknown level with a limit: %v", err)
	}
}

func routeSubjects(t *testing.T) map[string]string {
	t.Helper()
	file, err := parser.ParseFile(token.NewFileSet(), "server.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	ast.Inspect(file, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok || len(call.Args) != 2 {
			return true
		}
		if sel, ok := call.Fun.(*ast.SelectorExpr); !ok || sel.Sel.Name != "HandleFunc" {
			return true
		}
		pattern, err := strconv.Unquote(call.Args[0].(*ast.BasicLit).Value)
		if err != nil {
			t.Fatal(err)
		}
		out[pattern] = ""
		ast.Inspect(call.Args[1], func(n ast.Node) bool {
			if id, ok := n.(*ast.Ident); ok && strings.HasPrefix(id.Name, "about") {
				out[pattern] = id.Name
			}
			return true
		})
		return true
	})
	return out
}

func TestEveryRouteSaysWhatItIsAbout(t *testing.T) {
	t.Parallel()
	asksNoEntry := []string{"GET /healthz", "GET /v1/auth/config", "GET /v1/data/attachments", "GET /download/{$}", "GET /download/{file}", "GET /download/{version}/{file}"}
	subjects := routeSubjects(t)
	if len(subjects) < 70 {
		t.Fatalf("found only %d routes", len(subjects))
	}
	for pattern, about := range subjects {
		switch about {
		case "aboutNoApp", "aboutRequestApp", "aboutEnv":
			if strings.Contains(pattern, "{app}") {
				t.Errorf("%s has an app in its path and says %s", pattern, about)
			}
		case "aboutPathApp":
			if !strings.Contains(pattern, "{app}") {
				t.Errorf("%s has no app in its path and says %s", pattern, about)
			}
		default:
			if !slices.Contains(asksNoEntry, pattern) {
				t.Errorf("%s does not say what it is about: name it where it is registered in server.go", pattern)
			}
		}
	}
	for pattern := range limitedRoutes {
		if subjects[pattern] == "" {
			t.Errorf("%s is open to a limited entry but no route that says what it is about", pattern)
		}
	}
	s := &Server{Env: "dev", People: people(t, limitedList)}
	if err := s.allow("bob@example.com", Reader, target{app: "web", open: true}); err == nil {
		t.Error("a limited entry may use a route that does not say what it is about")
	}
}

func TestALimitedCallerIsRefusedEveryOtherRoute(t *testing.T) {
	t.Parallel()
	e, az, _ := newDBAPI(t, withStorage, func(s *Server) {
		s.People = people(t, limitedList)
		s.Registry = Registry{Server: testRegistry}
		s.Data = NewDataService(Config{}, http.DefaultClient)
	})
	withBackups(az, "null")
	az.ARM[strings.TrimSuffix(appsPath, "/")] = `{"value":[{"name":"web","tags":{"Database":"hello","DatabaseHost":"` + pgHost + `"}}]}`
	e.giveAgents("deploy-bot")
	open := []string{"GET /v1/requests", "GET /v1/requests/{request}", "GET /v1/me", "GET /v1/env", "GET /v1/settings", "POST /v1/checks/login", "GET /v1/apps", "GET /v1/secrets", "GET /v1/secrets-access", "GET /v1/storage", "POST /v1/storage/{bucket}", "DELETE /v1/storage/{bucket}", "POST /v1/registry/token",
		"GET /v1/databases", "POST /v1/databases/{db}/detach", "GET /v1/databases/{db}/backups", "GET /v1/databases/{db}/users", "GET /v1/databases/{db}/connect",
		"GET /v1/services", "GET /v1/services/{service}", "GET /v1/services/{service}/{dataset}", "POST /v1/services/{service}/attach", "POST /v1/services/{service}/detach",
		"GET /v1/data", "GET /v1/data/{dataset}", "POST /v1/data/{dataset}/attach", "POST /v1/data/{dataset}/detach"}
	inside := []string{
		"GET /v1/apps/{app}", "GET /v1/apps/{app}/logs", "GET /v1/apps/{app}/runs", "GET /v1/apps/{app}/releases",
		"POST /v1/apps/{app}/create", "POST /v1/apps/{app}/scale", "POST /v1/apps/{app}/restart", "POST /v1/apps/{app}/stop", "POST /v1/apps/{app}/start", "DELETE /v1/apps/{app}", "POST /v1/apps/{app}/images/prune",
		"GET /v1/apps/{app}/secrets", "GET /v1/apps/{app}/secrets-export", "GET /v1/apps/{app}/secrets-access", "PUT /v1/apps/{app}/secrets-access", "GET /v1/apps/{app}/secrets/{name}", "PUT /v1/apps/{app}/secrets/{name}", "DELETE /v1/apps/{app}/secrets/{name}", "POST /v1/apps/{app}/secrets/sync", "POST /v1/apps/{app}/secrets/deploy",
		"POST /v1/apps/{app}/certs/{domain}", "DELETE /v1/apps/{app}/certs/{domain}", "GET /v1/apps/{app}/volumes", "POST /v1/apps/{app}/volumes", "DELETE /v1/apps/{app}/volumes/{volume}", "POST /v1/apps/{app}/redis", "DELETE /v1/apps/{app}/redis",
		"POST /v1/apps/{app}/deploy", "POST /v1/apps/{app}/canary", "POST /v1/apps/{app}/rollback", "POST /v1/apps/{app}/releases/{version}/rollback", "GET /v1/apps/{app}/exec", "POST /v1/apps/{app}/exec",
		"POST /v1/apps/{app}/proof", "POST /v1/apps/{app}/tokens", "GET /v1/apps/{app}/tokens", "DELETE /v1/apps/{app}/tokens/{id}",
		"/v1/proxy/{service}/{app}/{path...}",
	}
	subjects := routeSubjects(t)
	callers := map[string]string{"bob@example.com": e.is.person("bob@example.com"), "cat@example.com": e.is.person("cat@example.com"), "agent:deploy-bot": agentCredential("deploy-bot")}
	refused := 0
	for _, r := range routeRules {
		if !strings.Contains(r.pattern, "/v1/") || slices.Contains(notForAPerson, r.pattern) {
			continue
		}
		for _, app := range []string{"hello", "notes", "ghost", "shipelle"} {
			path := r.pattern[strings.Index(r.pattern, "/"):]
			path = routeWildcard.ReplaceAllString(strings.ReplaceAll(path, "{app}", app), "hello")
			want := "this is not open to a limited entry"
			switch {
			case subjects[r.pattern] == "aboutEnv":
				want = "this is about the whole environment"
			case subjects[r.pattern] == "aboutPathApp" && app != "hello":
				want = "this is about " + app + `"`
			}
			may := slices.Contains(open, r.pattern) || app == "hello" && slices.Contains(inside, r.pattern)
			for who, cred := range callers {
				azure, vault := len(az.Requests), len(e.fv.tokens)
				e.logs.Reset()
				code, body := e.call(t, r.method(), path, cred, "{}")
				if may {
					if who == "cat@example.com" && routeNeeds(r) == "deployer" {
						if code != 403 || !strings.Contains(body, "has the level reader in env dev, and this needs the level deployer") || len(az.Requests) != azure {
							t.Errorf("%s %s by a limited reader: %d %s", r.method(), path, code, body)
						}
					} else if code == 401 || code == 403 {
						t.Errorf("%s %s by %s: %d %s", r.method(), path, who, code, body)
					}
					continue
				}
				refused++
				if code != http.StatusForbidden || !strings.Contains(body, who+limitedTo+want) {
					t.Errorf("%s %s by %s, want %q: %d %s", r.method(), path, who, want, code, body)
				}
				if strings.HasPrefix(who, AgentPrefix) {
					vault++
				}
				if len(az.Requests) != azure || len(e.fv.tokens) != vault {
					t.Errorf("%s %s by %s read something before it was refused", r.method(), path, who)
				}
				if log := e.logs.String(); !strings.Contains(log, `"msg":"denied","caller":"`+who+`"`) || !strings.Contains(log, limitedTo) {
					t.Errorf("%s %s by %s was not logged as denied: %s", r.method(), path, who, log)
				}
			}
		}
	}
	if refused < 500 {
		t.Fatalf("only %d refusals", refused)
	}
}

func TestALimitedCallerReadsTheStatusAndLogsInside(t *testing.T) {
	t.Parallel()
	e, az := newReadAPIWith(t, func(s *Server) { s.People = people(t, "bob@example.com=reader:web") })
	az.Logs = func(string) (int, string) {
		return 200, azfake.Rows([]any{"2026-11-22T06:00:01Z", "web--r2", "stdout", "first"})
	}
	bob := e.is.person("bob@example.com")
	if code, body := e.call(t, "GET", "/v1/apps/web", bob, ""); code != 200 || !strings.Contains(body, `"name":"web--r2"`) {
		t.Errorf("status: %d %s", code, body)
	}
	if code, body := e.call(t, "GET", "/v1/apps/web/logs", bob, ""); code != 200 || !strings.Contains(body, `"line":"first"`) {
		t.Errorf("logs: %d %s", code, body)
	}
	if code, body := e.call(t, "GET", "/v1/me", bob, ""); code != 200 || !strings.Contains(body, `"apps":["web"]`) {
		t.Errorf("me: %d %s", code, body)
	}
	az.ARM[azfake.GroupPath] = `{"location":"westeurope","tags":{"Environment":"dev"}}`
	if code, body := e.call(t, "GET", "/v1/env", bob, ""); code != 200 || !strings.Contains(body, `"apps":["web"]`) {
		t.Errorf("env: %d %s", code, body)
	}
}

func rowsByName(t *testing.T, body, list string) map[string]map[string]any {
	t.Helper()
	var got map[string]json.RawMessage
	var rows []map[string]any
	if err := json.Unmarshal([]byte(body), &got); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(got[list], &rows); err != nil {
		t.Fatal(err)
	}
	out := map[string]map[string]any{}
	for _, r := range rows {
		name, _ := r["name"].(string)
		out[name] = r
	}
	return out
}

func TestALimitedCallerSeesAReducedRowOfWhatIsOutside(t *testing.T) {
	t.Parallel()
	e, az := newReadAPIWith(t, func(s *Server) { s.People = people(t, "dev@example.com=deployer, bob@example.com=deployer:web") })
	az.ARM[appsPath+"api"] = `{}`
	az.ARM[strings.TrimSuffix(appsPath, "/")] = `{"value":[
		{"name":"api","tags":{"ManagedBy":"terraform","ShipelleTag.team":"orders"},"properties":{"latestRevisionName":"api--r1","runningStatus":"Running","provisioningState":"Succeeded","configuration":{"ingress":{"external":true,"fqdn":"api.dev.example.com"}},"template":{"containers":[{"image":"reg/api:1@sha256:abc"}]}}},
		{"name":"web","tags":{"ManagedBy":"shipelle"},"properties":{"latestRevisionName":"web--r2","runningStatus":"Running","configuration":{"ingress":{"external":true,"fqdn":"web.dev.example.com"}},"template":{"containers":[{"image":"reg/web:1"}]}}}]}`
	az.ARM[appsPath+"api/revisions/api--r1"] = `{"name":"api--r1","properties":{"replicas":3,"healthState":"Healthy","runningState":"Running"}}`
	list := func(who string) map[string]map[string]any {
		code, body := e.call(t, "GET", "/v1/apps", e.is.person(who), "")
		if code != 200 {
			t.Fatalf("%s: %d %s", who, code, body)
		}
		return rowsByName(t, body, "apps")
	}
	full, limited := list("dev@example.com"), list("bob@example.com")
	if len(limited) != 2 || fmt.Sprint(limited["web"]) != fmt.Sprint(full["web"]) || full["api"]["image"] != "reg/api:1@sha256:abc" || full["api"]["tag"] != "1" || full["api"]["digest"] != "sha256:abc" {
		t.Errorf("inside: %v, without a limit: %v", limited, full)
	}
	want := map[string]any{
		"name": "api", "replicas": 3.0, "status": "Running", "health": "Healthy", "provisioning": "Succeeded", "revisionState": "Running", "protected": true, "tags": map[string]any{"team": "orders"},
		"image": "", "revision": "", "url": "", "urls": []any{}, "access": "",
	}
	if fmt.Sprint(limited["api"]) != fmt.Sprint(want) {
		t.Errorf("outside:\n%v\nwant\n%v", limited["api"], want)
	}
}

func TestALimitedCallerSeesAReducedRowOfASandboxOutside(t *testing.T) {
	t.Parallel()
	limit := "bob@example.com=reader:other, cat@example.com=reader:hello"
	e, f, _ := newSandboxAPI(t, func(s *Server) { s.People = people(t, limit+", dev@example.com=reader") })
	f.items["sandboxes/foreign"] = map[string]any{"id": "foreign", "state": "Running", "labels": map[string]any{"team": "theirs", "shipelle-revision": "x--1"}}
	list := func(who string) map[string]map[string]any {
		code, body := e.call(t, "GET", "/v1/apps", e.is.person(who), "")
		if code != 200 {
			t.Fatalf("%s: %d %s", who, code, body)
		}
		return rowsByName(t, body, "sandboxes")
	}
	full, outside, inside := list("dev@example.com"), list("bob@example.com"), list("cat@example.com")
	if len(outside) != 2 || full["hello"]["revision"] != "hello--d1" || full["hello"]["digest"] != "sha256:hello--d1" || fmt.Sprint(inside["hello"]) != fmt.Sprint(full["hello"]) {
		t.Fatalf("without a limit %v, outside %v, inside %v", full, outside, inside)
	}
	row := outside["hello"]
	for _, k := range []string{"cpu", "memory", "disk", "state", "created"} {
		if row[k] == nil || row[k] != full["hello"][k] {
			t.Errorf("%s of a sandbox outside: %v", k, row[k])
		}
	}
	if row["id"] != "" || row["group"] != "" || row["region"] != "" || row["image"] != nil || row["tag"] != nil || row["digest"] != nil || row["revision"] != nil || strings.Contains(fmt.Sprint(row), "hello--d1") {
		t.Errorf("a sandbox outside: %v", row)
	}
	other := outside[""]
	if other["id"] != "foreign" || other["group"] != "workers" || other["region"] == "" || fmt.Sprint(other["labels"]) != "map[team:theirs]" {
		t.Errorf("a sandbox of someone else: %v", other)
	}
	if again := list("dev@example.com"); fmt.Sprint(again) != fmt.Sprint(full) {
		t.Errorf("a limited read changed what others see: %v", again)
	}
}

func TestWithoutALimitNothingChanges(t *testing.T) {
	t.Parallel()
	e, _ := newReadAPI(t, UI{})
	r, raz := newReadAPIWith(t, func(s *Server) { s.People = people(t, peopleList) })
	raz.ARM[azfake.GroupPath] = `{"location":"westeurope","tags":{"Environment":"dev"}}`
	dev := r.is.person("dev@example.com")
	for path, want := range map[string]string{
		"/v1/me":  `{"developer":true,"env":"dev","name":"dev@example.com"}`,
		"/v1/env": `{"account":"dev@example.com","env":"dev","location":"westeurope","registry":"exampleregistry.azurecr.io","resourceGroup":"dev-rg","subscription":"11111111-2222-3333-4444-555555555555"}`,
	} {
		if code, body := r.call(t, "GET", path, dev, ""); code != 200 || strings.TrimSpace(body) != want {
			t.Errorf("%s: %d %s", path, code, body)
		}
	}
	if code, body := e.call(t, "GET", "/v1/me", e.is.person("dev@example.com"), ""); code != 200 || strings.Contains(body, `"apps"`) {
		t.Errorf("without a list: %d %s", code, body)
	}
}

func TestDocsSayHowAnEntryIsLimited(t *testing.T) {
	t.Parallel()
	for name, wants := range map[string][]string{
		"../../docs/SPEC.md":      {"to named apps", "runs the image by digest", "the identity that Azure pulls images with", "pushes and pulls the images of the named apps", "shared images", "may only name identities that the app already has", "`shipelle exec` in a container app is refused while", "makes, lists and revokes the app tokens of the named apps", "A token that someone without a limit made is not held by a limit", "sees the databases that a named app is attached to", "gives or takes no role", "only when the app and the service are both named", "only as a named app", "follows no redirect", "a database or a service that does not exist"},
		"../../docs/settings.md":  {"`bob@example.com=deployer:web+orders-api`", "`agent:deploy-bot=deployer:web`", "at most 100", "`GET /v1/me`", "runs its image by digest", "`pull identity kept from the code`", "| `SHIPELLE_SERVER_SHARED_IMAGES` |", "pushes and pulls the images of the apps inside", "`leftOut`", "### What a limited entry may deploy", "- **`image`** must be", "- **`identities`** may only name what the app already has", "### App tokens and a limit", "**A token carries the limit of the one who made it.**", "**A token that someone without a limit made is not held by a limit, whoever holds it.**", "| Uses databases | Those that an app inside is attached to", "when the app and the service are both inside", "as an app inside to a service that is inside or that the app is attached to", "### Databases, services and proxy of a limited entry", "is the same when there is none of that name", "**No redirect.**", "`shipelle db create`, `shipelle db attach`"},
		"../../docs/install.md":   {"`bob@example.com=deployer:web+orders-api`", "A limit does not reach the dashboard's agent key", "API version `" + appsAPI + "`", "runs its image by digest", "keeps the pull identity from the code", "| `SHIPELLE_SERVER_SHARED_IMAGES` |", "push the images of its own apps", "works for up to an hour more", "may deploy only images of the app's own repository", "403 that names `image` or `identities`", "makes, lists and revokes app tokens for its own apps", "A token that someone without a limit made is not held by a limit", "begin with `shipellepush-`", "| Basic | 100 | 100 |", "| Standard | 500 | 500 |", "| Premium | 50,000 | 50,000 |", "sees the databases that its own apps are attached to", "Someone without a limit creates and attaches databases", "### A database and an app that is made again", "**`shipelle destroy` removes the Postgres role of the app**", "**A schedule gets only the rights of its own app.**", "**`shipelle db attach` replaces a role that an old app left.**", "`shipelle db users remove <database> <app>`", "`DROP ROLE \"<app>\";`"},
		"../cli/docs/auth.md":     {"`bob@example.com=deployer:web+orders-api`", "runs the image by its digest", "the identity that pulls its image", "pushes and pulls the images of the named apps", "`leftOut`", "may only name `identities` that the app already has", "makes, lists and revokes the tokens of the named apps", "A token that someone without a limit made is not held by a limit, and neither is whoever holds it", "sees the databases that a named app is attached to", "creates or attaches none and gives no role", "when the app and the service are both named", "a service that is named or that the app is attached to"},
		"../cli/docs/services.md": {"someone without a limit attaches the others", "a redirect of the service is not followed"},
		"../cli/docs/data.md":     {"someone without a limit attaches the others"},
		"../cli/docs/apps.md":     {"the repository stays and the output says so", "nothing is removed"},
		"../cli/docs/deploy.md":   {"attached to with `shipelle db attach`", "someone without a limit creates"},
	} {
		b, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		start := "So far a limited "
		if strings.HasSuffix(name, "settings.md") {
			start = "### Limiting an entry to named apps\n\n**Limits are not finished."
		}
		if strings.HasPrefix(name, "../cli/docs/") && !strings.HasSuffix(name, "auth.md") {
			for _, want := range wants {
				if !strings.Contains(string(b), want) {
					t.Errorf("%s lacks %q", name, want)
				}
			}
			continue
		}
		for _, want := range append(wants, notFinished) {
			if !strings.Contains(string(b), want) {
				t.Errorf("%s lacks %q", name, want)
			}
		}
		_, allowed, _ := strings.Cut(string(b), start)
		allowed, _, _ = strings.Cut(allowed, "Limits are not finished")
		for _, want := range []string{"`shipelle env`", "`shipelle check login`", "`shipelle settings`", "status and logs", "in the dashboard", "their own setting for agents", "tokens", "scale", "destroy", "domains, volumes, buckets and redis", "canary`", "release", "`shipelle exec`", "databases", "services", "data set", "proxy", "`shipelle auth docker`"} {
			if !strings.Contains(strings.ToLower(allowed), want) {
				t.Errorf("%s does not say %q of what a limited entry may do", name, want)
			}
		}
	}
}
