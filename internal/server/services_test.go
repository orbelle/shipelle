package server

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/golang-jwt/jwt/v5"

	"github.com/orbelle/shipelle/internal/auth"
	"github.com/orbelle/shipelle/internal/azfake"
)

const (
	searchOID      = "c1c1c1c1-1111-4222-8333-999999999999"
	searchFQDN     = "search-api.internal.example.westeurope.azurecontainerapps.io"
	searchAudience = "api://" + dataTenant + "/dev-search-api"
	searchIndexMD  = "# search-api\n\n## Routes\n\n- `GET /search`: Search.\n- `POST /index`: Index a document.\n"
	searchJSON     = `{"name":"search-api","tags":{"ManagedBy":"shipelle","Access":"internal","Published":"true"},"identity":{"principalId":"` + searchOID + `"},"properties":{"configuration":{"ingress":{"external":false,"fqdn":"` + searchFQDN + `"}},"template":{"containers":[{"name":"search-api"}]}}}`
	publicPubJSON  = `{"name":"loud","tags":{"ManagedBy":"shipelle","Access":"public","Published":"true"},"identity":{"principalId":"d1d1d1d1-1111-4222-8333-999999999999"},"properties":{"configuration":{"ingress":{"external":true,"fqdn":"loud.example"}},"template":{"containers":[{"name":"loud"}]}}}`
	protectedJSON  = `{"name":"vault-api","tags":{"ManagedBy":"terraform","Access":"internal","Published":"true"},"identity":{"principalId":"e1e1e1e1-1111-4222-8333-999999999999"},"properties":{"configuration":{"ingress":{"external":false,"fqdn":"vault.internal"}},"template":{"containers":[{"name":"vault-api"}]}}}`
)

type seenRequest struct {
	Method, Host, Path, Query, Body string
	Header                          http.Header
}

type fakeUpstream struct {
	mu    sync.Mutex
	pages map[string]string
	seen  []seenRequest
	srv   *httptest.Server
}

func newFakeUpstream(t *testing.T) *fakeUpstream {
	f := &fakeUpstream{pages: map[string]string{
		dataFQDN + "/":            dataIndexMD,
		dataFQDN + "/docs/users":  usersMD,
		dataFQDN + "/docs/search": searchMD,
		searchFQDN + "/":          searchIndexMD,
	}}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		f.mu.Lock()
		defer f.mu.Unlock()
		f.seen = append(f.seen, seenRequest{r.Method, r.Host, r.URL.EscapedPath(), r.URL.RawQuery, string(body), r.Header.Clone()})
		if r.Header.Get("Authorization") == "" {
			page, ok := f.pages[r.Host+r.URL.Path]
			if !ok {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			w.Header().Set("Content-Type", "text/markdown; charset=utf-8")
			_, _ = w.Write([]byte(page))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Upstream-Secret", "never-passed")
		w.WriteHeader(http.StatusTeapot)
		_, _ = w.Write([]byte(`{"app":"from the service"}`))
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeUpstream) last() seenRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.seen[len(f.seen)-1]
}

type fakeTokens struct {
	mu     sync.Mutex
	scopes []string
	err    error
}

func (f *fakeTokens) source(scope string) auth.TokenSource {
	f.mu.Lock()
	f.scopes = append(f.scopes, scope)
	f.mu.Unlock()
	return tokenFunc(func(context.Context) (string, error) {
		if f.err != nil {
			return "", f.err
		}
		return "shipelle-server-token-for-" + scope, nil
	})
}

type tokenFunc func(context.Context) (string, error)

func (t tokenFunc) Token(ctx context.Context) (string, error) { return t(ctx) }

type internalHosts struct{ to toServer }

func (h internalHosts) RoundTrip(r *http.Request) (*http.Response, error) {
	if strings.Contains(r.URL.Host, ".internal") {
		return h.to.RoundTrip(r)
	}
	return http.DefaultTransport.RoundTrip(r)
}

type servicesEnv struct {
	*dataEnv
	up     *fakeUpstream
	tokens *fakeTokens
}

func newServicesAPI(t *testing.T) *servicesEnv {
	e := newDataAPI(t, func(d *DataService) { d.URL = "" })
	up := newFakeUpstream(t)
	e.s.Data.HTTP = &http.Client{Transport: internalHosts{toServer{up.srv.Listener.Addr().String()}}}
	tokens := &fakeTokens{}
	e.s.ServiceTokens = tokens.source
	e.az.ARM[appsPath+"search-api"] = searchJSON
	e.az.ARM[azfake.GroupPath+"/providers/Microsoft.App/containerApps"] = `{"value":[` + selfJSON + "," + helloAppJSON + "," + serviceJSON + "," + searchJSON + "," + publicPubJSON + "," + protectedJSON + `]}`
	return &servicesEnv{dataEnv: e, up: up, tokens: tokens}
}

func TestPublishedSetting(t *testing.T) {
	t.Parallel()
	if got := publishedList(" data-api, search-api ,,"); strings.Join(got, "|") != "data-api|search-api" {
		t.Fatalf("list: %v", got)
	}
	d := NewDataService(Config{DataApp: "data-api", ServiceAudiencePrefix: testAudiencePrefix, EntraTenantID: dataTenant}, nil)
	if !d.published("data-api") || d.published("search-api") {
		t.Fatal("unset: the data app alone is published by the setting")
	}
	d = NewDataService(Config{DataApp: "data-api", ServiceAudiencePrefix: testAudiencePrefix, EntraTenantID: dataTenant, PublishedApps: "search-api"}, nil)
	if d.published("data-api") || !d.published("search-api") {
		t.Fatal("set: the setting is the list")
	}
	if d.audienceFor("search-api") != searchAudience || d.audienceFor("data-api") != dataAudience {
		t.Fatalf("audiences: %s %s", d.audienceFor("search-api"), d.audienceFor("data-api"))
	}
	cfg, err := ConfigFromEnv(func(k string) string {
		return map[string]string{"SHIPELLE_SERVER_VAULT_URL": "v", "SHIPELLE_SERVER_ENV": "dev", "AZURE_CLIENT_ID": "c", "SHIPELLE_SERVER_SUBSCRIPTION": "s", "SHIPELLE_SERVER_RESOURCE_GROUP": "r", "SHIPELLE_SERVER_PUBLIC_URL": "https://shipelle.example.com", "SHIPELLE_SERVER_ALLOWED_EMAIL_DOMAIN": testDomain, "SHIPELLE_SERVER_REGISTRY": testRegistry, "SHIPELLE_SERVER_STORAGE_ACCOUNT": testStorageAccount, "SHIPELLE_SERVER_SERVICE_AUDIENCE_PREFIX": testAudiencePrefix, "SHIPELLE_SERVER_PUBLISHED_APPS": " data-api,search-api "}[k]
	})
	if err != nil || cfg.PublishedApps != "data-api,search-api" {
		t.Fatalf("config: %+v %v", cfg.PublishedApps, err)
	}
}

func TestServicesList(t *testing.T) {
	t.Parallel()
	e := newServicesAPI(t)
	code, body := e.call(t, "GET", "/v1/services", e.is.sign("k1", claims(nil)), "")
	if code != 200 {
		t.Fatalf("list: %d %s", code, body)
	}
	var res struct {
		Services []ServiceIndex `json:"services"`
	}
	if err := json.Unmarshal([]byte(body), &res); err != nil {
		t.Fatal(err)
	}
	if len(res.Services) != 2 || res.Services[0].Name != "data-api" || res.Services[1].Name != "search-api" {
		t.Fatalf("published: %s", body)
	}
	data, search := res.Services[0], res.Services[1]
	if search.URL != "https://"+searchFQDN || search.Audience != searchAudience || strings.Join(search.Vars, ",") != "SEARCH_API_URL,SEARCH_API_AUDIENCE" || len(search.Routes) != 2 || len(search.Datasets) != 0 || search.Markdown != "" {
		t.Fatalf("search-api: %+v", search)
	}
	if data.URL != "https://"+dataFQDN || data.Audience != dataAudience || strings.Join(data.Vars, ",") != "DATA_URL,DATA_AUDIENCE" || strings.Join(data.Datasets, ",") != "search,users" || len(data.Routes) != 3 {
		t.Fatalf("data-api: %+v", data)
	}
	if strings.Contains(body, "loud") || strings.Contains(body, "vault-api") {
		t.Fatalf("a public or protected app is listed: %s", body)
	}
	if len(e.az.Writes()) != 0 {
		t.Fatal("ARM written by a read")
	}
	if code, _ := e.call(t, "GET", "/v1/services", "", ""); code != 401 {
		t.Fatalf("no sign-in: %d", code)
	}
}

func TestServicesDescribe(t *testing.T) {
	t.Parallel()
	e := newServicesAPI(t)
	tok := e.is.sign("k1", claims(nil))
	code, body := e.call(t, "GET", "/v1/services/data-api", tok, "")
	var res struct {
		Service ServiceIndex `json:"service"`
	}
	if code != 200 || json.Unmarshal([]byte(body), &res) != nil || res.Service.Markdown != dataIndexMD || res.Service.Name != "data-api" {
		t.Fatalf("describe: %d %s", code, body)
	}
	code, body = e.call(t, "GET", "/v1/services/data-api/users", tok, "")
	if code != 200 || !strings.Contains(body, `"markdown":"# Data set: users`) || !strings.Contains(body, `"path":"/users/{id}"`) {
		t.Fatalf("data set: %d %s", code, body)
	}
	for path, want := range map[string]struct {
		code int
		msg  string
	}{
		"/v1/services/ghost":            {404, "no published service ghost in env dev: the published services are data-api, search-api"},
		"/v1/services/loud":             {404, "no published service loud"},
		"/v1/services/vault-api":        {404, "no published service vault-api"},
		"/v1/services/data-api/order":   {404, "serves no data set order: the data sets are search, users"},
		"/v1/services/search-api/users": {404, "the service search-api serves no data set users: the service search-api serves no data set"},
		"/v1/services/Bad":              {400, "app name"},
	} {
		if code, body := e.call(t, "GET", path, tok, ""); code != want.code || !strings.Contains(body, want.msg) {
			t.Errorf("%s: %d %s", path, code, body)
		}
	}
}

func TestServicesAttachSecondService(t *testing.T) {
	t.Parallel()
	e := newServicesAPI(t)
	tok := e.is.sign("k1", claims(nil))
	code, body := e.call(t, "POST", "/v1/services/search-api/attach", tok, `{"app":"hello"}`)
	if code != 200 || !strings.Contains(body, `"dataset":"*"`) || !strings.Contains(body, `"vars":["SEARCH_API_URL","SEARCH_API_AUDIENCE"]`) {
		t.Fatalf("attach: %d %s", code, body)
	}
	patch := patchOf(t, e.az, "hello")
	env := envOf(patch)
	if env["SEARCH_API_URL"]["value"] != "https://"+searchFQDN || env["SEARCH_API_AUDIENCE"]["value"] != searchAudience || env["DATA_URL"] != nil || env["GREETING"]["secretRef"] != "greeting" {
		t.Fatalf("env: %v", env)
	}
	tags := patch["tags"].(map[string]any)
	if tags["Uses-search-api"] != "*:reader" || tags["Uses-search-api-url"] != "https://"+searchFQDN || tags["Uses-search-api-audience"] != searchAudience || tags["DataSets"] != nil {
		t.Fatalf("tags: %v", tags)
	}
	if !strings.Contains(e.logs.String(), `"msg":"services.attach","caller":"dev@example.com"`) {
		t.Fatalf("no audit:\n%s", e.logs.String())
	}
	e.az.Requests = nil
	code, body = e.call(t, "POST", "/v1/services/search-api/attach", tok, `{"app":"hello","dataset":"users"}`)
	if code != 404 || !strings.Contains(body, "serves no data set users") {
		t.Fatalf("a data set of a service with none: %d %s", code, body)
	}
}

func TestServicesAttachDataService(t *testing.T) {
	t.Parallel()
	e := newServicesAPI(t)
	tok := e.is.sign("k1", claims(nil))
	if code, body := e.call(t, "POST", "/v1/services/data-api/attach", tok, `{"app":"hello"}`); code != 400 || !strings.Contains(body, "name one, shipelle attach data-api/") {
		t.Fatalf("no data set named: %d %s", code, body)
	}
	code, body := e.call(t, "POST", "/v1/services/data-api/attach", tok, `{"app":"hello","dataset":"users"}`)
	if code != 200 {
		t.Fatalf("attach: %d %s", code, body)
	}
	patch := patchOf(t, e.az, "hello")
	env := envOf(patch)
	if env["DATA_URL"]["value"] != "https://"+dataFQDN || env["DATA_AUDIENCE"]["value"] != dataAudience {
		t.Fatalf("env: %v", env)
	}
	if tags := patch["tags"].(map[string]any); tags["DataSets"] != "users:reader" || tags["DataURL"] != "https://"+dataFQDN {
		t.Fatalf("the data service keeps its tags: %v", tags)
	}
	for name, c := range map[string]struct {
		path, body string
		code       int
		msg        string
	}{
		"itself":    {"/v1/services/data-api/attach", `{"app":"data-api","dataset":"users"}`, 400, "is the data service data-api itself"},
		"writer":    {"/v1/services/data-api/attach", `{"app":"hello","dataset":"users","role":"writer"}`, 400, "reader is the only role"},
		"protected": {"/v1/services/data-api/attach", `{"app":"shipelle","dataset":"users"}`, 409, "protected"},
		"unknown":   {"/v1/services/ghost/attach", `{"app":"hello"}`, 404, "no published service ghost"},
		"bad set":   {"/v1/services/data-api/attach", `{"app":"hello","dataset":"Bad"}`, 400, "data set name"},
	} {
		e.az.Requests = nil
		if code, body := e.call(t, "POST", c.path, tok, c.body); code != c.code || !strings.Contains(body, c.msg) {
			t.Errorf("%s: %d %s", name, code, body)
		}
		if len(e.az.Writes()) != 0 {
			t.Errorf("%s: ARM written", name)
		}
	}
}

func TestServicesDetach(t *testing.T) {
	t.Parallel()
	e := newServicesAPI(t)
	tok := e.is.sign("k1", claims(nil))
	e.az.ARM[appsPath+"hello"] = strings.Replace(helloAppJSON, `"Access":"public"`, `"Access":"public","Uses-search-api":"*:reader","Uses-search-api-url":"https://`+searchFQDN+`","Uses-search-api-audience":"`+searchAudience+`"`, 1)
	code, body := e.call(t, "POST", "/v1/services/search-api/detach", tok, `{"app":"hello"}`)
	if code != 200 {
		t.Fatalf("detach: %d %s", code, body)
	}
	patch := patchOf(t, e.az, "hello")
	tags := patch["tags"].(map[string]any)
	if tags["Uses-search-api"] != nil || tags["Uses-search-api-url"] != nil || tags["Uses-search-api-audience"] != nil {
		t.Fatalf("tags: %v", tags)
	}
	if env := envOf(patch); env["SEARCH_API_URL"] != nil || env["MODE"]["value"] != "dev" {
		t.Fatalf("env: %v", env)
	}
	e.az.Requests = nil
	e.az.ARM[appsPath+"hello"] = helloAppJSON
	if code, body := e.call(t, "POST", "/v1/services/search-api/detach", tok, `{"app":"hello"}`); code != 404 || !strings.Contains(body, "shipelle attach search-api -a hello attaches it") {
		t.Fatalf("not attached: %d %s", code, body)
	}
}

func TestServiceAttachmentsAnswerEachServiceAboutItsOwn(t *testing.T) {
	t.Parallel()
	e := newServicesAPI(t)
	both := strings.Replace(helloAppJSON, `"Access":"public"`, `"Access":"public","DataSets":"users:reader","Uses-search-api":"*:reader"`, 1)
	e.az.ARM[azfake.GroupPath+"/providers/Microsoft.App/containerApps"] = `{"value":[` + selfJSON + "," + both + "," + serviceJSON + "," + searchJSON + `]}`
	lookup := func(tok string) (int, string) {
		return e.call(t, "GET", "/v1/data/attachments?principal="+helloOID, tok, "")
	}
	asSearch := e.entraToken(func(c jwt.MapClaims) { c["aud"], c["oid"] = searchAudience, searchOID })
	if code, body := lookup(asSearch); code != 200 || body != `{"app":"hello","attachments":[{"dataset":"*","role":"reader"}]}`+"\n" {
		t.Fatalf("search-api: %d %s", code, body)
	}
	if code, body := lookup(e.entraToken(nil)); code != 200 || body != `{"app":"hello","attachments":[{"dataset":"users","role":"reader"}]}`+"\n" {
		t.Fatalf("data-api: %d %s", code, body)
	}
	for name, tok := range map[string]string{
		"search audience, data identity": e.entraToken(func(c jwt.MapClaims) { c["aud"] = searchAudience }),
		"data audience, search identity": e.entraToken(func(c jwt.MapClaims) { c["oid"] = searchOID }),
		"an app's own identity":          e.entraToken(func(c jwt.MapClaims) { c["aud"], c["oid"] = searchAudience, helloOID }),
	} {
		if code, body := lookup(tok); code != 403 || !strings.Contains(body, "only a published service's own identity") {
			t.Errorf("%s: %d %s", name, code, body)
		}
	}
	if code, _ := lookup(e.entraToken(func(c jwt.MapClaims) { c["aud"] = "api://" + dataTenant + "/dev-hello" })); code != 401 {
		t.Errorf("an unpublished app's audience: %d", code)
	}
	if !strings.Contains(e.logs.String(), `"msg":"data.lookup","caller":"search-api","oid":"`+searchOID) {
		t.Fatalf("lookup logs:\n%s", e.logs.String())
	}
}

func TestDeployPublishedAndServiceAttachment(t *testing.T) {
	t.Parallel()
	e, az := newDeployAPI(t, "shipelle")
	az.ARM[appsPath+"hello"] = `{"name":"hello","tags":{"ManagedBy":"shipelle","Access":"internal","Uses-search-api":"*:reader","Uses-search-api-url":"https://` + searchFQDN + `","Uses-search-api-audience":"` + searchAudience + `"},"identity":{"type":"SystemAssigned,UserAssigned","principalId":"p","userAssignedIdentities":{"` + pullIdentity + `":{}}},"properties":{"latestReadyRevisionName":"hello--r1"}}`
	toml := strings.Replace(helloTOML, `ingress = "external"`, "access = \"internal\"\npublish = true", 1)
	toml = strings.Replace(toml, `MODE = "dev"`, "MODE = \"dev\"\nSEARCH_API_URL = \"from-the-file\"", 1)
	if code, body := e.call(t, "POST", "/v1/apps/hello/deploy", e.is.sign("k1", claims(nil)), deployBody(toml, "v2")); code != 200 {
		t.Fatalf("deploy: %d %s", code, body)
	}
	_, patch := onlyWrite(t, az)
	env := envOf(patch)
	if env["SEARCH_API_URL"]["value"] != "https://"+searchFQDN || env["SEARCH_API_AUDIENCE"]["value"] != searchAudience {
		t.Fatalf("env after redeploy: %v", env)
	}
	tags := patch["tags"].(map[string]any)
	if tags["Published"] != "true" || tags["Uses-search-api"] != "*:reader" || tags["Uses-search-api-url"] != "https://"+searchFQDN {
		t.Fatalf("tags after redeploy: %v", tags)
	}
	az.Requests = nil
	az.ARM[appsPath+"hello"] = `{"name":"hello","tags":{"ManagedBy":"shipelle","Access":"internal","Published":"true"},"identity":{"type":"SystemAssigned,UserAssigned","principalId":"p","userAssignedIdentities":{"` + pullIdentity + `":{}}},"properties":{"latestReadyRevisionName":"hello--r2"}}`
	plain := strings.Replace(helloTOML, `ingress = "external"`, `access = "internal"`, 1)
	if code, body := e.call(t, "POST", "/v1/apps/hello/deploy", e.is.sign("k1", claims(nil)), deployBody(plain, "v3")); code != 200 {
		t.Fatalf("deploy: %d %s", code, body)
	}
	_, patch = onlyWrite(t, az)
	if tags := patch["tags"].(map[string]any); tags["Published"] != nil {
		t.Fatalf("publish dropped from the file keeps the tag: %v", tags)
	}
	az.Requests = nil
	public := strings.Replace(helloTOML, `ingress = "external"`, "access = \"public\"\npublish = true", 1)
	if code, body := e.call(t, "POST", "/v1/apps/hello/deploy", e.is.sign("k1", claims(nil)), deployBody(public, "v4")); code != 400 || !strings.Contains(body, "a published API is internal only") {
		t.Fatalf("public publish: %d %s", code, body)
	}
}

func TestProxy(t *testing.T) {
	t.Parallel()
	e := newServicesAPI(t)
	tok := e.is.sign("k1", claims(nil))
	req, _ := http.NewRequest("POST", e.srv.URL+"/v1/proxy/data-api/hello/whoami/a%2Fb?dataset=users&q=x", strings.NewReader(`{"q":1}`))
	req.Header.Set("Authorization", "Bearer "+tok)
	req.Header.Set(ClientHeader, "v1.0.0")
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("X-Shipelle-As-Principal", "spoofed")
	req.Header.Set("X-Shipelle-Person", "spoofed@example.com")
	req.Header.Set("Cookie", "c=1")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusTeapot || string(body) != `{"app":"from the service"}` || resp.Header.Get("Content-Type") != "application/json" || resp.Header.Get("X-Upstream-Secret") != "" {
		t.Fatalf("answer: %d %s %v", resp.StatusCode, body, resp.Header)
	}
	got := e.up.last()
	if got.Method != "POST" || got.Host != dataFQDN || got.Path != "/whoami/a%2Fb" || got.Query != "dataset=users&q=x" || got.Body != `{"q":1}` {
		t.Fatalf("forwarded: %+v", got)
	}
	h := got.Header
	if h.Get("Authorization") != "Bearer shipelle-server-token-for-"+dataAudience+"/.default" || h.Get("X-Shipelle-As-Principal") != helloOID || h.Get("X-Shipelle-Person") != "dev@example.com" || h.Get("Content-Type") != "application/json" || h.Get("Accept") != "application/json" || h.Get("Cookie") != "" {
		t.Fatalf("headers: %v", h)
	}
	if len(h.Values("X-Shipelle-As-Principal")) != 1 || len(h.Values("X-Shipelle-Person")) != 1 {
		t.Fatalf("a caller's dev header passed: %v", h)
	}
	logs := e.logs.String()
	if !strings.Contains(logs, `"msg":"proxy","person":"dev@example.com"`) || !strings.Contains(logs, `"service":"data-api","app":"hello"`) || !strings.Contains(logs, `"status":418`) {
		t.Fatalf("no proxy log:\n%s", logs)
	}
	if strings.Contains(logs, tok) || strings.Contains(logs, "shipelle-server-token") {
		t.Fatal("a token is logged")
	}
	if len(e.az.Writes()) != 0 {
		t.Fatal("ARM written by a proxied call")
	}
}

func TestProxyRefusals(t *testing.T) {
	t.Parallel()
	e := newServicesAPI(t)
	tok := e.is.sign("k1", claims(nil))
	e.az.ARM[appsPath+"fresh"] = `{"name":"fresh","tags":{"ManagedBy":"shipelle"},"identity":{"type":"UserAssigned"},"properties":{"template":{"containers":[{"name":"fresh"}]}}}`
	n := len(e.up.seen)
	for name, c := range map[string]struct {
		path, tok string
		code      int
		msg       string
	}{
		"no sign-in":      {"/v1/proxy/data-api/hello/whoami", "", 401, "shipelle login"},
		"not a developer": {"/v1/proxy/data-api/hello/whoami", e.is.sign("k1", claims(outsider)), 403, ""},
		"deploy token":    {"/v1/proxy/data-api/hello/whoami", "shipelledt_0123456789abcdef_" + strings.Repeat("A", 43), 401, ""},
		"unknown service": {"/v1/proxy/ghost/hello/whoami", tok, 404, "no published service ghost"},
		"public app":      {"/v1/proxy/loud/hello/whoami", tok, 404, "no published service loud"},
		"unknown app":     {"/v1/proxy/data-api/ghost/whoami", tok, 404, "shipelle deploy it first"},
		"protected app":   {"/v1/proxy/data-api/shipelle/whoami", tok, 409, "protected"},
		"no identity":     {"/v1/proxy/data-api/fresh/whoami", tok, 409, "no managed identity of its own"},
		"the service":     {"/v1/proxy/data-api/data-api/whoami", tok, 400, "is the data service data-api itself"},
		"bad app name":    {"/v1/proxy/data-api/Bad/whoami", tok, 400, "app name"},
	} {
		if code, body := e.call(t, "GET", c.path, c.tok, ""); code != c.code || !strings.Contains(body, c.msg) {
			t.Errorf("%s: %d %s", name, code, body)
		}
	}
	if code, body := e.call(t, "POST", "/v1/proxy/data-api/hello/x", tok, strings.Repeat("a", maxProxyBody+1)); code != 413 || !strings.Contains(body, "at most 4 MiB") {
		t.Errorf("big body: %d %s", code, body)
	}
	e.tokens.err = errors.New("identity endpoint down")
	if code, body := e.call(t, "GET", "/v1/proxy/data-api/hello/whoami", tok, ""); code != 502 || !strings.Contains(body, "could not get its token") {
		t.Errorf("no token: %d %s", code, body)
	}
	e.s.ServiceTokens = nil
	if code, body := e.call(t, "GET", "/v1/proxy/data-api/hello/whoami", tok, ""); code != 503 || !strings.Contains(body, "not configured") {
		t.Errorf("unconfigured: %d %s", code, body)
	}
	for _, r := range e.up.seen[n:] {
		if r.Header.Get("Authorization") != "" {
			t.Fatalf("a refused call reached the service: %+v", r)
		}
	}
}
