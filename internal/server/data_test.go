package server

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"github.com/orbelle/shipelle/internal/azfake"
)

const (
	dataTenant   = "11111111-2222-3333-4444-555555555555"
	dataAudience = "api://" + dataTenant + "/dev-data-api"
	serviceOID   = "0a0a0a0a-1111-4222-8333-444444444444"
	helloOID     = "b0b0b0b0-1111-4222-8333-555555555555"
	dataFQDN     = "data-api.internal.example.westeurope.azurecontainerapps.io"
	dataIndexMD  = "# data-api\n\nVersion: v0.0.1\n\nThe shipelle data service.\n\n## Attach\n\n    shipelle data attach <dataset> -a <app>\n\n## Service routes\n\n- `GET /healthz`: Health.\n- `GET /`: This index.\n- `GET /whoami`: Who is calling. Needs the app's managed identity token and an attachment to the data set.\n  - `dataset` (query): the data set\n\n## Data sets\n\n- [search](/docs/search)\n- [users](/docs/users)\n"
	usersMD      = "# Data set: users\n\nAttach first: `shipelle data attach users -a <app>`.\n\n## Routes\n\n- `GET /users`: List users. Needs the app's managed identity token and an attachment to the data set.\n  - `q` (query): search text\n- `GET /users/{id}`: One user. Needs the app's managed identity token and an attachment to the data set.\n"
	searchMD     = "# Data set: search\n\n## Routes\n\n- `POST /search/{region}`: A query in one region.\n"
	helloAppJSON = `{"name":"hello","tags":{"Environment":"dev","App":"hello","ManagedBy":"shipelle","Access":"public"},"identity":{"type":"SystemAssigned,UserAssigned","principalId":"` + helloOID + `"},"properties":{"template":{"containers":[{"name":"hello","image":"sharedregistry.azurecr.io/apps/hello:v1","env":[{"name":"MODE","value":"dev"},{"name":"PGHOST","value":"db.example"},{"name":"GREETING","secretRef":"greeting"}]}]}}}`
	serviceJSON  = `{"name":"data-api","tags":{"ManagedBy":"shipelle","Access":"internal"},"identity":{"type":"SystemAssigned,UserAssigned","principalId":"` + serviceOID + `"},"properties":{"configuration":{"ingress":{"external":false,"fqdn":"` + dataFQDN + `"}},"template":{"containers":[{"name":"data-api"}]}}}`
)

type fakeDataService struct {
	mu    sync.Mutex
	pages map[string]string
	fail  int
	hits  []string
	srv   *httptest.Server
}

func newFakeDataService(t *testing.T) *fakeDataService {
	f := &fakeDataService{pages: map[string]string{"/": dataIndexMD, "/docs/users": usersMD, "/docs/search": searchMD}}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.hits = append(f.hits, r.Method+" "+r.URL.Path)
		if r.Header.Get("Authorization") != "" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if f.fail != 0 {
			w.WriteHeader(f.fail)
			return
		}
		page, ok := f.pages[r.URL.Path]
		w.Header().Set("Content-Type", "text/markdown; charset=utf-8")
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte("# Unknown data set\n"))
			return
		}
		_, _ = w.Write([]byte(page))
	}))
	t.Cleanup(f.srv.Close)
	return f
}

type dataEnv struct {
	*apiEnv
	az    *azfake.Server
	svc   *fakeDataService
	entra *issuer
	s     *Server
}

func newDataAPI(t *testing.T, opts ...func(*DataService)) *dataEnv {
	svc := newFakeDataService(t)
	entra := newIssuerWith(t, "entra")
	d := NewDataService(Config{DataApp: "data-api", ServiceAudiencePrefix: testAudiencePrefix, EntraTenantID: dataTenant, EntraLoginURL: "https://login.example"}, http.DefaultClient)
	d.KeysURL = entra.srv.URL + "/.well-known/jwks.json"
	d.URL = svc.srv.URL
	for _, o := range opts {
		o(d)
	}
	var srv *Server
	e, az := newDeployAPI(t, "shipelle", func(s *Server) { s.Data = d; srv = s })
	az.ARM[appsPath+"hello"] = helloAppJSON
	az.ARM[appsPath+"data-api"] = serviceJSON
	az.ARM[azfake.GroupPath+"/providers/Microsoft.App/containerApps"] = `{"value":[` + selfJSON + "," + helloAppJSON + "," + serviceJSON + `]}`
	return &dataEnv{apiEnv: e, az: az, svc: svc, entra: entra, s: srv}
}

func (e *dataEnv) entraToken(mod func(jwt.MapClaims)) string {
	now := time.Now()
	c := jwt.MapClaims{"iss": "https://sts.windows.net/" + dataTenant + "/", "aud": dataAudience, "oid": serviceOID, "appid": "x", "exp": now.Add(10 * time.Minute).Unix(), "nbf": now.Add(-time.Minute).Unix(), "iat": now.Unix()}
	if mod != nil {
		mod(c)
	}
	return e.entra.sign("k1", c)
}

func patchOf(t *testing.T, az *azfake.Server, app string) map[string]any {
	t.Helper()
	w := az.Writes()
	if len(w) != 1 || w[0].Method != "PATCH" || w[0].Path != appsPath+app {
		t.Fatalf("writes: %+v", w)
	}
	var body map[string]any
	if err := json.Unmarshal([]byte(w[0].Body), &body); err != nil {
		t.Fatal(err)
	}
	return body
}

func withDataTags(app, sets, url string, env bool) string {
	j := strings.Replace(app, `"Access":"public"`, `"Access":"public","DataSets":"`+sets+`","DataURL":"`+url+`","DataAudience":"`+dataAudience+`"`, 1)
	if env {
		j = strings.Replace(j, `{"name":"MODE","value":"dev"}`, `{"name":"MODE","value":"dev"},{"name":"DATA_URL","value":"`+url+`"},{"name":"DATA_AUDIENCE","value":"`+dataAudience+`"}`, 1)
	}
	return j
}

func TestParseIndex(t *testing.T) {
	t.Parallel()
	if got := parseIndex(dataIndexMD); strings.Join(got, ",") != "search,users" {
		t.Fatalf("data sets: %v", got)
	}
	none := "# data-api\n\n## Service routes\n\n- [users](/docs/users)\n\n## Data sets\n\nNo data set is served yet.\n"
	if got := parseIndex(none); len(got) != 0 {
		t.Fatalf("no data set: %v", got)
	}
	odd := "## Data sets\n\n- [users](/docs/other)\n- [Bad](/docs/Bad)\n- [ok](/docs/ok)\r\n- [ok](/docs/ok)\n"
	if got := parseIndex(odd); strings.Join(got, ",") != "ok" {
		t.Fatalf("odd lines: %v", got)
	}
}

func TestParseDatasetRoutes(t *testing.T) {
	t.Parallel()
	got := parseRoutes(usersMD)
	if len(got) != 2 || got[0] != (DataRoute{"GET", "/users", "List users. Needs the app's managed identity token and an attachment to the data set."}) || got[1].Path != "/users/{id}" {
		t.Fatalf("routes: %+v", got)
	}
	if got := parseRoutes("# Data set: empty\n\n## Routes\n\n"); got == nil || len(got) != 0 {
		t.Fatalf("no routes: %#v", got)
	}
}

func TestNewDataServiceDefaults(t *testing.T) {
	t.Parallel()
	d := NewDataService(Config{DataApp: "data-api", ServiceAudiencePrefix: testAudiencePrefix, EntraTenantID: dataTenant}, nil)
	if d.App != "data-api" || d.Audience != dataAudience || d.KeysURL != DefaultEntraLogin+"/"+dataTenant+"/discovery/keys" || !d.identityConfigured() {
		t.Fatalf("defaults: %+v", d)
	}
	if d.Issuers[0] != "https://sts.windows.net/"+dataTenant+"/" || d.Issuers[1] != DefaultEntraLogin+"/"+dataTenant+"/v2.0" {
		t.Fatalf("issuers: %v", d.Issuers)
	}
	if d := NewDataService(Config{EntraTenantID: dataTenant}, nil); d.Audience != "" || d.audienceFor("search-api") != "" || d.identityConfigured() {
		t.Fatalf("an audience without SHIPELLE_SERVER_SERVICE_AUDIENCE_PREFIX: %+v", d)
	}
	d = NewDataService(Config{DataApp: "data", DataAudience: "api://x/y", DataURL: "http://data"}, nil)
	if d.App != "data" || d.Audience != "api://x/y" || d.URL != "http://data" || d.identityConfigured() {
		t.Fatalf("settings: %+v", d)
	}
	cfg, err := ConfigFromEnv(func(k string) string {
		return map[string]string{"SHIPELLE_SERVER_VAULT_URL": "v", "SHIPELLE_SERVER_ENV": "dev", "AZURE_CLIENT_ID": "c", "SHIPELLE_SERVER_SUBSCRIPTION": "s", "SHIPELLE_SERVER_RESOURCE_GROUP": "r", "SHIPELLE_SERVER_PUBLIC_URL": "https://shipelle.example.com", "SHIPELLE_SERVER_ALLOWED_EMAIL_DOMAIN": testDomain, "SHIPELLE_SERVER_REGISTRY": testRegistry, "SHIPELLE_SERVER_STORAGE_ACCOUNT": testStorageAccount, "SHIPELLE_SERVER_SERVICE_AUDIENCE_PREFIX": testAudiencePrefix, "SHIPELLE_SERVER_DATA_APP": " data ", "SHIPELLE_SERVER_DATA_AUDIENCE": "api://a", "SHIPELLE_SERVER_DATA_URL": "http://d/"}[k]
	})
	if err != nil || cfg.DataApp != "data" || cfg.DataAudience != "api://a" || cfg.DataURL != "http://d" {
		t.Fatalf("config: %+v %v", cfg, err)
	}
}

func TestDataList(t *testing.T) {
	t.Parallel()
	e := newDataAPI(t, func(d *DataService) { d.URL = "" })
	e.s.Data.HTTP = &http.Client{Transport: toServer{e.svc.srv.Listener.Addr().String()}}
	code, body := e.call(t, "GET", "/v1/data", e.is.sign("k1", claims(nil)), "")
	if code != 200 {
		t.Fatalf("list: %d %s", code, body)
	}
	var res struct {
		Service  string    `json:"service"`
		URL      string    `json:"url"`
		Datasets []DataSet `json:"datasets"`
	}
	if err := json.Unmarshal([]byte(body), &res); err != nil {
		t.Fatal(err)
	}
	if res.Service != "data-api" || res.URL != "https://"+dataFQDN || len(res.Datasets) != 2 || res.Datasets[0].Name != "search" || res.Datasets[1].Name != "users" {
		t.Fatalf("list: %s", body)
	}
	if len(res.Datasets[1].Routes) != 2 || res.Datasets[1].Routes[1].Path != "/users/{id}" || res.Datasets[0].Routes[0].Method != "POST" {
		t.Fatalf("routes: %+v", res.Datasets)
	}
	if strings.Join(e.svc.hits, ",") != "GET /,GET /docs/search,GET /docs/users" {
		t.Fatalf("service hits: %v", e.svc.hits)
	}
	if len(e.az.Writes()) != 0 {
		t.Fatalf("ARM written by a read: %+v", e.az.Writes())
	}
}

func TestDataListNoDataSet(t *testing.T) {
	t.Parallel()
	e := newDataAPI(t)
	e.svc.pages["/"] = "# data-api\n\n## Data sets\n\nNo data set is served yet.\n"
	code, body := e.call(t, "GET", "/v1/data", e.is.sign("k1", claims(nil)), "")
	if code != 200 || !strings.Contains(body, `"datasets":[]`) {
		t.Fatalf("none: %d %s", code, body)
	}
}

func TestDataListNoService(t *testing.T) {
	t.Parallel()
	e := newDataAPI(t, func(d *DataService) { d.URL = "" })
	delete(e.az.ARM, appsPath+"data-api")
	if code, body := e.call(t, "GET", "/v1/data", e.is.sign("k1", claims(nil)), ""); code != 404 || !strings.Contains(body, "the data service data-api is not deployed in env dev") {
		t.Fatalf("no service: %d %s", code, body)
	}
	e.s.Data = nil
	if code, body := e.call(t, "GET", "/v1/data", e.is.sign("k1", claims(nil)), ""); code != 503 || !strings.Contains(body, "no data service is configured") {
		t.Fatalf("no data service: %d %s", code, body)
	}
}

func TestDataListServiceDown(t *testing.T) {
	t.Parallel()
	e := newDataAPI(t)
	e.svc.fail = 500
	if code, body := e.call(t, "GET", "/v1/data", e.is.sign("k1", claims(nil)), ""); code != 502 || !strings.Contains(body, "data-api answered 500") {
		t.Fatalf("down: %d %s", code, body)
	}
	e.s.Data.HTTP = outage()
	if code, body := e.call(t, "GET", "/v1/data", e.is.sign("k1", claims(nil)), ""); code != 502 || !strings.Contains(body, "cannot be reached") {
		t.Fatalf("unreachable: %d %s", code, body)
	}
	if code, _ := e.call(t, "GET", "/v1/data", "", ""); code != 401 {
		t.Fatalf("no token: %d", code)
	}
}

func TestDataDescribe(t *testing.T) {
	t.Parallel()
	e := newDataAPI(t)
	code, body := e.call(t, "GET", "/v1/data/users", e.is.sign("k1", claims(nil)), "")
	var res struct {
		Dataset  string      `json:"dataset"`
		Routes   []DataRoute `json:"routes"`
		Markdown string      `json:"markdown"`
	}
	if code != 200 || json.Unmarshal([]byte(body), &res) != nil || res.Dataset != "users" || res.Markdown != usersMD || len(res.Routes) != 2 {
		t.Fatalf("describe: %d %s", code, body)
	}
}

func TestDataDescribeUnknown(t *testing.T) {
	t.Parallel()
	e := newDataAPI(t)
	tok := e.is.sign("k1", claims(nil))
	if code, body := e.call(t, "GET", "/v1/data/orders", tok, ""); code != 404 || !strings.Contains(body, "serves no data set orders: the data sets are search, users") {
		t.Fatalf("unknown: %d %s", code, body)
	}
	if code, body := e.call(t, "GET", "/v1/data/Bad_Name", tok, ""); code != 400 || !strings.Contains(body, "data set name") {
		t.Fatalf("bad name: %d %s", code, body)
	}
	e.svc.pages["/"] = "## Data sets\n\nNo data set is served yet.\n"
	if code, body := e.call(t, "GET", "/v1/data/users", tok, ""); code != 404 || !strings.Contains(body, "serves no data set yet") {
		t.Fatalf("none: %d %s", code, body)
	}
}

func TestDataAttach(t *testing.T) {
	t.Parallel()
	e := newDataAPI(t)
	tok := e.is.sign("k1", claims(nil))
	code, body := e.call(t, "POST", "/v1/data/users/attach", tok, `{"app":"hello"}`)
	if code != 200 || !strings.Contains(body, `"role":"reader"`) || !strings.Contains(body, `"attached":true`) {
		t.Fatalf("attach: %d %s", code, body)
	}
	patch := patchOf(t, e.az, "hello")
	tmpl := patch["properties"].(map[string]any)["template"].(map[string]any)
	if suffix, _ := tmpl["revisionSuffix"].(string); suffix == "" || !strings.Contains(body, `"revision":"hello--`+suffix+`"`) {
		t.Fatalf("no new revision: %v %s", tmpl["revisionSuffix"], body)
	}
	env := envOf(patch)
	if env["DATA_URL"]["value"] != e.svc.srv.URL || env["DATA_AUDIENCE"]["value"] != dataAudience || env["MODE"]["value"] != "dev" || env["PGHOST"]["value"] != "db.example" || env["GREETING"]["secretRef"] != "greeting" || len(env) != 5 {
		t.Fatalf("env: %v", env)
	}
	tags := patch["tags"].(map[string]any)
	if tags["DataSets"] != "users:reader" || tags["DataURL"] != e.svc.srv.URL || tags["DataAudience"] != dataAudience || tags["ManagedBy"] != "shipelle" || tags["Access"] != "public" {
		t.Fatalf("tags: %v", tags)
	}
	logs := e.logs.String()
	if !strings.Contains(logs, `"msg":"data.attach","caller":"dev@example.com"`) || !strings.Contains(logs, `"dataset":"users"`) || !strings.Contains(logs, `"principalId":"`+helloOID) {
		t.Fatalf("no audit:\n%s", logs)
	}
	if strings.Contains(logs, tok) || strings.Contains(logs, "Bearer") || strings.Contains(logs, "Authorization") {
		t.Fatal("a token is logged")
	}
	attached := withDataTags(helloAppJSON, "users:reader", e.svc.srv.URL, true)
	e.az.ARM[azfake.GroupPath+"/providers/Microsoft.App/containerApps"] = `{"value":[` + attached + "," + serviceJSON + `]}`
	code, body = e.call(t, "GET", "/v1/data/attachments?principal="+helloOID, e.entraToken(nil), "")
	if code != 200 || body != `{"app":"hello","attachments":[{"dataset":"users","role":"reader"}]}`+"\n" {
		t.Fatalf("lookup after attach: %d %s", code, body)
	}
}

func TestDataAttachTwice(t *testing.T) {
	t.Parallel()
	e := newDataAPI(t)
	e.az.ARM[appsPath+"hello"] = withDataTags(helloAppJSON, "users:reader", e.svc.srv.URL, true)
	code, body := e.call(t, "POST", "/v1/data/users/attach", e.is.sign("k1", claims(nil)), `{"app":"hello","role":"reader"}`)
	if code != 200 || !strings.Contains(body, `"attached":false`) {
		t.Fatalf("again: %d %s", code, body)
	}
	if len(e.az.Writes()) != 0 {
		t.Fatalf("rolled again: %+v", e.az.Writes())
	}
	code, body = e.call(t, "POST", "/v1/data/search/attach", e.is.sign("k1", claims(nil)), `{"app":"hello"}`)
	if code != 200 {
		t.Fatalf("second data set: %d %s", code, body)
	}
	patch := patchOf(t, e.az, "hello")
	if tags := patch["tags"].(map[string]any); tags["DataSets"] != "search:reader,users:reader" {
		t.Fatalf("tags: %v", tags)
	}
	if env := envOf(patch); len(env) != 5 || env["DATA_URL"]["value"] != e.svc.srv.URL {
		t.Fatalf("env: %v", env)
	}
}

func TestDataAttachRefusals(t *testing.T) {
	t.Parallel()
	e := newDataAPI(t)
	tok := e.is.sign("k1", claims(nil))
	e.az.ARM[appsPath+"fresh"] = `{"name":"fresh","tags":{"ManagedBy":"shipelle"},"identity":{"type":"UserAssigned"},"properties":{"template":{"containers":[{"name":"fresh"}]}}}`
	e.az.ARM[appsPath+"sec"] = `{"name":"sec","tags":{"ManagedBy":"shipelle"},"identity":{"principalId":"z"},"properties":{"template":{"containers":[{"name":"sec","env":[{"name":"DATA_URL","secretRef":"data-url"}]}]}}}`
	e.az.ARM[appsPath+"terra"] = `{"name":"terra","tags":{"ManagedBy":"terraform"},"identity":{"principalId":"x"},"properties":{"template":{"containers":[{"name":"terra"}]}}}`
	for name, c := range map[string]struct {
		path, body string
		code       int
		msg        string
	}{
		"unknown data set": {"/v1/data/orders/attach", `{"app":"hello"}`, 404, "serves no data set orders: the data sets are search, users"},
		"bad data set":     {"/v1/data/Users/attach", `{"app":"hello"}`, 400, "data set name"},
		"writer":           {"/v1/data/users/attach", `{"app":"hello","role":"writer"}`, 400, "reader is the only data role"},
		"bad app":          {"/v1/data/users/attach", `{"app":"Hello"}`, 400, "app name"},
		"no body":          {"/v1/data/users/attach", `x`, 400, "body must be"},
		"missing app":      {"/v1/data/users/attach", `{"app":"ghost"}`, 404, "shipelle deploy it first"},
		"the server":       {"/v1/data/users/attach", `{"app":"shipelle"}`, 409, "protected"},
		"terraform app":    {"/v1/data/users/attach", `{"app":"terra"}`, 409, "protected"},
		"no identity":      {"/v1/data/users/attach", `{"app":"fresh"}`, 409, "no managed identity of its own"},
		"secret DATA_URL":  {"/v1/data/users/attach", `{"app":"sec"}`, 409, "shipelle secrets unset"},
		"the data app":     {"/v1/data/users/attach", `{"app":"data-api"}`, 400, "the data service itself"},
	} {
		if code, body := e.call(t, "POST", c.path, tok, c.body); code != c.code || !strings.Contains(body, c.msg) {
			t.Errorf("%s: %d %s", name, code, body)
		}
	}
	if code, _ := e.call(t, "POST", "/v1/data/users/attach", e.is.sign("k1", claims(outsider)), `{"app":"hello"}`); code != 403 {
		t.Errorf("outsider: %d", code)
	}
	if code, _ := e.call(t, "POST", "/v1/data/users/attach", e.entraToken(nil), `{"app":"hello"}`); code != 401 {
		t.Errorf("the data service's own token: %d", code)
	}
	e.s.Data.URL = ""
	delete(e.az.ARM, appsPath+"data-api")
	if code, body := e.call(t, "POST", "/v1/data/users/attach", tok, `{"app":"hello"}`); code != 404 || !strings.Contains(body, "not deployed in env dev") {
		t.Errorf("no data service: %d %s", code, body)
	}
	e.s.Data.Audience = ""
	if code, body := e.call(t, "POST", "/v1/data/users/attach", tok, `{"app":"hello"}`); code != 503 || !strings.Contains(body, "has no audience") {
		t.Errorf("no audience: %d %s", code, body)
	}
	if len(e.az.Writes()) != 0 {
		t.Fatalf("ARM written by a refused attach: %+v", e.az.Writes())
	}
}

func TestDataDetach(t *testing.T) {
	t.Parallel()
	e := newDataAPI(t)
	url := "https://" + dataFQDN
	tok := e.is.sign("k1", claims(nil))
	e.az.ARM[appsPath+"hello"] = withDataTags(helloAppJSON, "search:reader,users:reader", url, true)
	code, body := e.call(t, "POST", "/v1/data/users/detach", tok, `{"app":"hello"}`)
	if code != 200 {
		t.Fatalf("detach one: %d %s", code, body)
	}
	patch := patchOf(t, e.az, "hello")
	env := envOf(patch)
	if env["DATA_URL"]["value"] != url || env["DATA_AUDIENCE"]["value"] != dataAudience || patch["tags"].(map[string]any)["DataSets"] != "search:reader" {
		t.Fatalf("detach one kept: %v %v", env, patch["tags"])
	}
	e.az.Requests = nil
	e.az.ARM[appsPath+"hello"] = withDataTags(helloAppJSON, "users:reader", url, true)
	code, body = e.call(t, "POST", "/v1/data/users/detach", tok, `{"app":"hello"}`)
	if code != 200 || !strings.Contains(body, `"vars":[]`) {
		t.Fatalf("detach last: %d %s", code, body)
	}
	patch = patchOf(t, e.az, "hello")
	env = envOf(patch)
	if _, ok := env["DATA_URL"]; ok || env["DATA_AUDIENCE"] != nil || env["MODE"]["value"] != "dev" || env["PGHOST"]["value"] != "db.example" || len(env) != 3 {
		t.Fatalf("env after detach: %v", env)
	}
	tags := patch["tags"].(map[string]any)
	if tags["DataSets"] != nil || tags["DataURL"] != nil || tags["DataAudience"] != nil || tags["ManagedBy"] != "shipelle" {
		t.Fatalf("tags after detach: %v", tags)
	}
	if s, _ := patch["properties"].(map[string]any)["template"].(map[string]any)["revisionSuffix"].(string); s == "" {
		t.Fatal("no new revision")
	}
	if !strings.Contains(e.logs.String(), `"msg":"data.detach","caller":"dev@example.com"`) {
		t.Fatalf("no audit:\n%s", e.logs.String())
	}
	e.az.Requests = nil
	e.az.ARM[appsPath+"hello"] = helloAppJSON
	if code, body := e.call(t, "POST", "/v1/data/users/detach", tok, `{"app":"hello"}`); code != 404 || !strings.Contains(body, "shipelle data attach users -a hello") {
		t.Fatalf("not attached: %d %s", code, body)
	}
	if len(e.az.Writes()) != 0 {
		t.Fatalf("rolled for nothing: %+v", e.az.Writes())
	}
}

func TestDeployKeepsDataAttachment(t *testing.T) {
	t.Parallel()
	e, az := newDeployAPI(t, "shipelle")
	az.ARM[appsPath+"hello"] = `{"name":"hello","tags":{"ManagedBy":"shipelle","Access":"public","Database":"hello","DatabaseRole":"writer","DatabaseHost":"` + pgHost + `","DataSets":"users:reader","DataURL":"https://` + dataFQDN + `","DataAudience":"` + dataAudience + `"},"identity":{"type":"SystemAssigned,UserAssigned","principalId":"p","userAssignedIdentities":{"` + pullIdentity + `":{}}},"properties":{"latestReadyRevisionName":"hello--r1"}}`
	toml := strings.Replace(helloTOML, `ingress = "external"`, `access = "public"`, 1)
	toml = strings.Replace(toml, `MODE = "dev"`, "MODE = \"dev\"\nDATA_URL = \"from-the-file\"", 1)
	if code, body := e.call(t, "POST", "/v1/apps/hello/deploy", e.is.sign("k1", claims(nil)), deployBody(toml, "v2")); code != 200 {
		t.Fatalf("deploy: %d %s", code, body)
	}
	_, patch := onlyWrite(t, az)
	env := envOf(patch)
	if env["DATA_URL"]["value"] != "https://"+dataFQDN || env["DATA_AUDIENCE"]["value"] != dataAudience || env["PGHOST"]["value"] != pgHost || env["DATABASE_URL"] == nil {
		t.Fatalf("env after redeploy: %v", env)
	}
	tags := patch["tags"].(map[string]any)
	if tags["DataSets"] != "users:reader" || tags["DataURL"] != "https://"+dataFQDN || tags["DataAudience"] != dataAudience || tags["Database"] != "hello" {
		t.Fatalf("tags after redeploy: %v", tags)
	}
}

func TestDataAttachmentsLookup(t *testing.T) {
	t.Parallel()
	e := newDataAPI(t)
	lookup := func(tok, principal string) (int, string) {
		return e.call(t, "GET", "/v1/data/attachments?principal="+principal, tok, "")
	}
	e.az.ARM[azfake.GroupPath+"/providers/Microsoft.App/containerApps"] = `{"value":[
		{"name":"shipelle","tags":{"ManagedBy":"terraform"},"identity":{"principalId":"c0c0c0c0-1111-4222-8333-666666666666"}},
		{"name":"hello","tags":{"ManagedBy":"shipelle","DataSets":"users:reader,search:reader"},"identity":{"principalId":"` + strings.ToUpper(helloOID) + `"}},
		{"name":"web","tags":{"ManagedBy":"shipelle"},"identity":{"principalId":"d0d0d0d0-1111-4222-8333-777777777777"}},
		` + serviceJSON + `]}`
	ok := e.entraToken(nil)
	if code, body := lookup(ok, helloOID); code != 200 || body != `{"app":"hello","attachments":[{"dataset":"search","role":"reader"},{"dataset":"users","role":"reader"}]}`+"\n" {
		t.Fatalf("attached: %d %s", code, body)
	}
	if code, body := lookup(ok, "d0d0d0d0-1111-4222-8333-777777777777"); code != 200 || body != `{"app":"web","attachments":[]}`+"\n" {
		t.Fatalf("not attached: %d %s", code, body)
	}
	if code, body := lookup(ok, "e0e0e0e0-1111-4222-8333-888888888888"); code != 404 || !strings.Contains(body, "no app has the managed identity") {
		t.Fatalf("unknown principal: %d %s", code, body)
	}
	if code, _ := lookup(ok, "c0c0c0c0-1111-4222-8333-666666666666"); code != 404 {
		t.Fatalf("the shipelle server's own principal: %d", code)
	}
	if code, body := lookup(ok, "hello"); code != 400 || !strings.Contains(body, "GUID") {
		t.Fatalf("not a GUID: %d %s", code, body)
	}
	if code, body := lookup(e.entraToken(func(c jwt.MapClaims) { c["oid"] = helloOID }), helloOID); code != 403 || !strings.Contains(body, "only a published service's own identity") {
		t.Fatalf("another identity: %d %s", code, body)
	}
	v2 := e.entraToken(func(c jwt.MapClaims) { c["iss"] = "https://login.example/" + dataTenant + "/v2.0" })
	if code, body := lookup(v2, helloOID); code != 200 {
		t.Fatalf("v2 issuer: %d %s", code, body)
	}
	none := "eyJhbGciOiJub25lIiwidHlwIjoiSldUIn0." + base64.RawURLEncoding.EncodeToString([]byte(`{"iss":"https://sts.windows.net/`+dataTenant+`/","aud":"`+dataAudience+`","oid":"`+serviceOID+`","exp":9999999999}`)) + "."
	valid := func() jwt.MapClaims {
		return jwt.MapClaims{"iss": "https://sts.windows.net/" + dataTenant + "/", "aud": dataAudience, "oid": serviceOID, "exp": time.Now().Add(time.Hour).Unix()}
	}
	for name, tok := range map[string]string{
		"no token":       "",
		"wrong audience": e.entraToken(func(c jwt.MapClaims) { c["aud"] = "https://management.azure.com/" }),
		"wrong issuer":   e.entraToken(func(c jwt.MapClaims) { c["iss"] = "https://sts.windows.net/00000000-0000-0000-0000-000000000000/" }),
		"expired":        e.entraToken(func(c jwt.MapClaims) { c["exp"] = time.Now().Add(-time.Hour).Unix() }),
		"not yet valid":  e.entraToken(func(c jwt.MapClaims) { c["nbf"] = time.Now().Add(time.Hour).Unix() }),
		"no oid":         e.entraToken(func(c jwt.MapClaims) { delete(c, "oid") }),
		"bad signature":  e.is.sign("k1", valid()),
		"unknown kid":    e.entra.sign("k9", valid()),
		"alg none":       none,
		"clerk token":    e.is.sign("k1", claims(nil)),
		"deploy token":   "shipelledt_0123456789abcdef_" + strings.Repeat("A", 43),
	} {
		if code, body := lookup(tok, helloOID); code != 401 {
			t.Errorf("%s: %d %s", name, code, body)
		}
	}
	logs := e.logs.String()
	if !strings.Contains(logs, `"msg":"data.lookup","caller":"data-api","oid":"`+serviceOID) || !strings.Contains(logs, `"principal":"`+helloOID) || strings.Contains(logs, ok) {
		t.Fatalf("lookup logs:\n%s", logs)
	}
	e.s.Data.Issuers = nil
	if code, body := lookup(ok, helloOID); code != 503 || !strings.Contains(body, "has no audience") {
		t.Fatalf("unconfigured: %d %s", code, body)
	}
	e.s.Data = nil
	if code, _ := lookup(ok, helloOID); code != 503 {
		t.Fatalf("no data service: %d", code)
	}
	if len(e.az.Writes()) != 0 {
		t.Fatalf("ARM written by a lookup: %+v", e.az.Writes())
	}
}

func TestWithoutADataAppTheDataCommandsSayNoneIsConfigured(t *testing.T) {
	t.Parallel()
	e := newServicesAPI(t)
	e.s.Data = NewDataService(Config{ServiceAudiencePrefix: testAudiencePrefix, EntraTenantID: dataTenant, PublishedApps: "search-api", DataAudience: "api://x/y", DataURL: "http://data"}, e.s.Data.HTTP)
	if d := e.s.Data; d.App != "" || d.Audience != "" || d.URL != "" {
		t.Fatalf("a data service nobody named: %+v", d)
	}
	tok := e.is.sign("k1", claims(nil))
	for _, c := range [][3]string{
		{"GET", "/v1/data", ""},
		{"GET", "/v1/data/users", ""},
		{"POST", "/v1/data/users/attach", `{"app":"hello"}`},
		{"POST", "/v1/data/users/detach", `{"app":"hello"}`},
	} {
		if code, body := e.call(t, c[0], c[1], tok, c[2]); code != 503 || !strings.Contains(body, "no data service is configured in env dev: SHIPELLE_SERVER_DATA_APP is unset") {
			t.Errorf("%s %s: %d %s", c[0], c[1], code, body)
		}
	}
	if code, body := e.call(t, "GET", "/v1/services/search-api", tok, ""); code != 200 || !strings.Contains(body, searchAudience) {
		t.Errorf("a published service needs no data service: %d %s", code, body)
	}
	if len(e.az.Writes()) != 0 {
		t.Fatalf("writes: %+v", e.az.Writes())
	}
}

func TestWithoutAnAudiencePrefixAttachAndProxyNameTheSetting(t *testing.T) {
	t.Parallel()
	e := newServicesAPI(t)
	e.s.Data = NewDataService(Config{EntraTenantID: dataTenant, PublishedApps: "search-api"}, e.s.Data.HTTP)
	tok := e.is.sign("k1", claims(nil))
	for _, c := range [][3]string{
		{"POST", "/v1/services/search-api/attach", `{"app":"hello"}`},
		{"POST", "/v1/services/search-api/detach", `{"app":"hello"}`},
		{"GET", "/v1/proxy/search-api/hello/whoami", ""},
	} {
		if code, body := e.call(t, c[0], c[1], tok, c[2]); code != 503 || !strings.Contains(body, "SHIPELLE_SERVER_SERVICE_AUDIENCE_PREFIX is unset") {
			t.Errorf("%s %s: %d %s", c[0], c[1], code, body)
		}
	}
	if len(e.az.Writes()) != 0 {
		t.Fatalf("writes: %+v", e.az.Writes())
	}
}
