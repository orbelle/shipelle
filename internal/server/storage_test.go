package server

import (
	"bytes"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"encoding/xml"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/orbelle/shipelle/internal/arm"
	"github.com/orbelle/shipelle/internal/azfake"
	"github.com/orbelle/shipelle/internal/env"
)

const (
	testAccount = "devstorage"
	accountRel  = azfake.GroupPath + "/providers/Microsoft.Storage/storageAccounts/" + testAccount
	storageApp  = `{"tags":{"ManagedBy":"shipelle"},"properties":{"configuration":{"activeRevisionsMode":"Single"},"template":{"containers":[{"name":"web","image":"reg/web:v1","env":[{"name":"MODE","value":"dev"}]}]}}}`
)

type fakeBlob struct {
	t        *testing.T
	key      []byte
	mu       sync.Mutex
	srv      *httptest.Server
	acls     map[string][]string
	bodies   map[string][]byte
	leases   map[string]string
	requests []string
	badSig   int
}

func newFakeBlob(t *testing.T, key []byte) *fakeBlob {
	b := &fakeBlob{t: t, key: key, acls: map[string][]string{}, bodies: map[string][]byte{}, leases: map[string]string{}}
	b.srv = httptest.NewServer(http.HandlerFunc(b.serve))
	t.Cleanup(b.srv.Close)
	return b
}

func (b *fakeBlob) serve(w http.ResponseWriter, r *http.Request) {
	b.mu.Lock()
	defer b.mu.Unlock()
	raw, _ := io.ReadAll(r.Body)
	b.requests = append(b.requests, r.Method+" "+r.URL.Path+"?"+r.URL.RawQuery)
	q := r.URL.Query()
	comp := q.Get("comp")
	if q.Get("restype") != "container" || comp != "acl" && comp != "lease" || r.Method != http.MethodPut && (r.Method != http.MethodGet || comp != "acl") {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	if r.Header.Get("Authorization") != "SharedKey "+testAccount+":"+b.sharedKey(r, len(raw)) {
		b.badSig++
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte("<Error><Code>AuthenticationFailed</Code></Error>"))
		return
	}
	name, held := strings.TrimPrefix(r.URL.Path, "/"), r.Header.Get("X-Ms-Lease-Id")
	if comp == "lease" {
		b.lease(w, r, name, held)
		return
	}
	if r.Method == http.MethodGet {
		w.Header().Set("Content-Type", "application/xml")
		body := b.bodies[name]
		if len(body) == 0 {
			body = []byte("<SignedIdentifiers></SignedIdentifiers>")
		}
		_, _ = w.Write(body)
		return
	}
	if held != "" && held != b.leases[name] {
		b.refuse(w, http.StatusPreconditionFailed, "LeaseLost")
		return
	}
	var acl struct {
		IDs  []string `xml:"SignedIdentifier>Id"`
		Perm []string `xml:"SignedIdentifier>AccessPolicy>Permission"`
	}
	if err := xml.Unmarshal(raw, &acl); err != nil && len(bytes.TrimSpace(raw)) > 0 {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	for _, p := range acl.Perm {
		if p != "racwdl" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
	}
	b.acls[name], b.bodies[name] = acl.IDs, raw
	w.WriteHeader(http.StatusOK)
}

func (b *fakeBlob) refuse(w http.ResponseWriter, status int, code string) {
	w.Header().Set("X-Ms-Error-Code", code)
	w.WriteHeader(status)
}

func (b *fakeBlob) lease(w http.ResponseWriter, r *http.Request, name, held string) {
	switch action := r.Header.Get("X-Ms-Lease-Action"); {
	case action == "acquire" && b.leases[name] != "":
		b.refuse(w, http.StatusConflict, "LeaseAlreadyPresent")
	case action == "acquire":
		b.leases[name] = r.Header.Get("X-Ms-Proposed-Lease-Id")
		w.WriteHeader(http.StatusCreated)
	case held == "" || held != b.leases[name]:
		b.refuse(w, http.StatusConflict, "LeaseIdMismatchWithLeaseOperation")
	case action == "release":
		delete(b.leases, name)
	}
}

func (b *fakeBlob) sharedKey(r *http.Request, n int) string {
	length := ""
	if n > 0 {
		length = itoa(n)
	}
	h := r.Header
	var xms []string
	for k := range h {
		if lk := strings.ToLower(k); strings.HasPrefix(lk, "x-ms-") {
			xms = append(xms, lk+":"+strings.Join(h.Values(k), ","))
		}
	}
	sort.Strings(xms)
	var qs []string
	for k, v := range r.URL.Query() {
		qs = append(qs, strings.ToLower(k)+":"+strings.Join(v, ","))
	}
	sort.Strings(qs)
	resource := "/" + testAccount + r.URL.EscapedPath() + "\n" + strings.Join(qs, "\n")
	parts := []string{r.Method, h.Get("Content-Encoding"), h.Get("Content-Language"), length, h.Get("Content-MD5"), h.Get("Content-Type"), h.Get("Date"),
		h.Get("If-Modified-Since"), h.Get("If-Match"), h.Get("If-None-Match"), h.Get("If-Unmodified-Since"), h.Get("Range"), strings.Join(xms, "\n"), resource}
	return b.sign(strings.Join(parts, "\n"))
}

func (b *fakeBlob) sign(s string) string {
	m := hmac.New(sha256.New, b.key)
	m.Write([]byte(s))
	return base64.StdEncoding.EncodeToString(m.Sum(nil))
}

func (b *fakeBlob) acl(name string) ([]string, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	ids, ok := b.acls[name]
	return ids, ok
}

func (b *fakeBlob) verifySAS(t *testing.T, container, token string) url.Values {
	t.Helper()
	q, err := url.ParseQuery(token)
	if err != nil {
		t.Fatalf("SAS %q: %v", token, err)
	}
	want := strings.Join([]string{q.Get("sp"), q.Get("st"), q.Get("se"), "/blob/" + testAccount + "/" + container, q.Get("si"), q.Get("sip"), q.Get("spr"), q.Get("sv"), q.Get("sr"), "", q.Get("ses"), "", "", "", "", ""}, "\n")
	if q.Get("sig") != b.sign(want) {
		t.Fatalf("the SAS signature does not verify with the account key: %v", q)
	}
	return q
}

type storageEnv struct {
	*apiEnv
	az   *azfake.Server
	blob *fakeBlob
	key  string
}

func newStorageAPI(t *testing.T, opts ...func(*Server)) *storageEnv {
	key := make([]byte, 64)
	if _, err := rand.Read(key); err != nil {
		t.Fatal(err)
	}
	is := newIssuer(t)
	fv := newFakeVault(t)
	az := azfake.New(t)
	blob := newFakeBlob(t, key)
	az.ARM[azfake.GroupPath+"/providers/Microsoft.Storage/storageAccounts"] = `{"value":[{"name":"` + testAccount + `","properties":{"primaryEndpoints":{"blob":"` + blob.srv.URL + `/"}}}]}`
	az.ARM[accountRel] = `{"name":"` + testAccount + `","properties":{"primaryEndpoints":{"blob":"` + blob.srv.URL + `/"}}}`
	az.ARM[accountRel+"/listKeys"] = `{"keys":[{"keyName":"key1","value":"` + base64.StdEncoding.EncodeToString(key) + `"}]}`
	az.ARM[azfake.GroupPath+"/providers/Microsoft.App/containerApps/web"] = storageApp
	az.ARM[azfake.GroupPath+"/providers/Microsoft.App/containerApps/api"] = storageApp
	logs := &bytes.Buffer{}
	s := &Server{
		Env:   "dev",
		Auth:  NewAuthenticator(is.config(), is.srv.Client()),
		Vault: Vault{URL: fv.URL(), Tokens: staticTokens("vault-tok"), HTTP: fv.Client(), RecoverWait: time.Millisecond},
		ARM:   arm.Client{BaseURL: az.URL, Scope: env.Scope{Name: "dev", Subscription: "11111111-2222-3333-4444-555555555555", ResourceGroup: "dev-rg"}, Tokens: staticTokens("arm-tok"), HTTP: az.Client()},
		Log:   slog.New(slog.NewJSONHandler(logs, nil)),
		Self:  "shipelle",
		Storage: Storage{Account: testAccount, HTTP: blob.srv.Client(), Now: func() time.Time {
			return time.Date(2026, 12, 7, 10, 0, 0, 0, time.UTC)
		}},
	}
	for _, o := range opts {
		o(s)
	}
	srv := httptest.NewServer(s.Handler())
	t.Cleanup(srv.Close)
	return &storageEnv{apiEnv: &apiEnv{is: is, fv: fv, srv: srv, logs: logs}, az: az, blob: blob, key: base64.StdEncoding.EncodeToString(key)}
}

func (e *storageEnv) writes(prefix string) []string {
	var out []string
	for _, r := range e.az.Writes() {
		if strings.HasPrefix(r.Path, prefix) {
			out = append(out, r.Method+" "+strings.TrimPrefix(r.Path, prefix))
		}
	}
	return out
}

func (e *storageEnv) appPatch(t *testing.T, app string) map[string]any {
	t.Helper()
	var last string
	for _, r := range e.az.Writes() {
		if r.Method == http.MethodPatch && strings.HasSuffix(r.Path, "/containerApps/"+app) {
			last = r.Body
		}
	}
	if last == "" {
		t.Fatalf("no PATCH of %s", app)
	}
	var body struct {
		Properties map[string]any `json:"properties"`
	}
	if err := json.Unmarshal([]byte(last), &body); err != nil {
		t.Fatal(err)
	}
	return body.Properties
}

func TestStorageCreateSetsAccessAsAppSecrets(t *testing.T) {
	t.Parallel()
	e := newStorageAPI(t)
	code, body := e.call(t, "POST", "/v1/storage/web", e.is.sign("k1", claims(nil)), `{"app":"web"}`)
	if code != 200 || !strings.Contains(body, `"bucket":"web"`) || !strings.Contains(body, `"created":true`) || !strings.Contains(body, `"vars":["BUCKET_NAME","AZURE_STORAGE_ACCOUNT","AZURE_STORAGE_BLOB_ENDPOINT","AZURE_STORAGE_SAS_TOKEN"]`) || !strings.Contains(body, `"revision":"web--`) {
		t.Fatalf("create: %d %s", code, body)
	}
	put := e.writes(accountRel)
	if strings.Join(put, ",") != "PUT /blobServices/default/containers/web,POST /listKeys" {
		t.Fatalf("storage writes: %v", put)
	}
	var meta struct {
		Properties struct {
			PublicAccess string            `json:"publicAccess"`
			Metadata     map[string]string `json:"metadata"`
		} `json:"properties"`
	}
	_ = json.Unmarshal([]byte(e.az.ARM[accountRel+"/blobServices/default/containers/web"]), &meta)
	if meta.Properties.PublicAccess != "None" || meta.Properties.Metadata["app"] != "web" || meta.Properties.Metadata["managedby"] != "shipelle" || meta.Properties.Metadata["createdby"] != "dev@example.com" {
		t.Fatalf("container: %+v", meta)
	}
	ids, ok := e.blob.acl("web")
	if !ok || len(ids) != 1 || ids[0] != "shipelle-20261207T100000Z" || e.blob.badSig != 0 {
		t.Fatalf("access policy: %v %v (bad signatures %d)", ids, ok, e.blob.badSig)
	}
	want := map[string]string{"web--bucket-name": "web", "web--azure-storage-account": testAccount, "web--azure-storage-blob-endpoint": e.blob.srv.URL + "/"}
	for k, v := range want {
		if got, _ := e.fv.value(k); got != v {
			t.Errorf("vault %s = %q, want %q", k, got, v)
		}
	}
	token, _ := e.fv.value("web--azure-storage-sas-token")
	q := e.blob.verifySAS(t, "web", token)
	if q.Get("sr") != "c" || q.Get("si") != "shipelle-20261207T100000Z" || q.Get("spr") != "https" || q.Get("sp") != "" || q.Get("se") != "" {
		t.Fatalf("SAS: %v", q)
	}
	props := e.appPatch(t, "web")
	env, _ := json.Marshal(props["template"].(map[string]any)["containers"].([]any)[0].(map[string]any)["env"])
	for _, v := range []string{`{"name":"BUCKET_NAME","secretRef":"bucket-name"}`, `{"name":"AZURE_STORAGE_SAS_TOKEN","secretRef":"azure-storage-sas-token"}`, `{"name":"AZURE_STORAGE_ACCOUNT","secretRef":"azure-storage-account"}`, `{"name":"AZURE_STORAGE_BLOB_ENDPOINT","secretRef":"azure-storage-blob-endpoint"}`} {
		if !strings.Contains(string(env), v) {
			t.Errorf("env lacks %s: %s", v, env)
		}
	}
	logs := e.logs.String()
	for _, secret := range []string{e.key, token, q.Get("sig")} {
		if strings.Contains(body, secret) || strings.Contains(logs, secret) {
			t.Fatalf("a key or SAS reached the response or the log:\n%s\n%s", body, logs)
		}
	}
	if !strings.Contains(logs, `"msg":"storage.create","caller":"dev@example.com"`) || !strings.Contains(logs, `"bucket":"web"`) {
		t.Fatalf("audit:\n%s", logs)
	}
}

func TestStorageCreateAgainRotatesTheKey(t *testing.T) {
	t.Parallel()
	e := newStorageAPI(t)
	tok := e.is.sign("k1", claims(nil))
	if code, body := e.call(t, "POST", "/v1/storage/web", tok, `{"app":"web"}`); code != 200 {
		t.Fatalf("create: %d %s", code, body)
	}
	first, _ := e.fv.value("web--azure-storage-sas-token")
	later := newStorageClock(e, time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC))
	code, body := later.call(t, "POST", "/v1/storage/web", tok, `{"app":"web"}`)
	if code != 200 || !strings.Contains(body, `"created":false`) {
		t.Fatalf("again: %d %s", code, body)
	}
	second, _ := e.fv.value("web--azure-storage-sas-token")
	ids, _ := e.blob.acl("web")
	if first == second || len(ids) != 1 || ids[0] != "shipelle-20261208T100000Z" {
		t.Fatalf("not rotated: policies %v", ids)
	}
	if n := len(e.writes(accountRel + "/blobServices")); n != 1 {
		t.Fatalf("the container was written again: %d", n)
	}
}

func newStorageClock(e *storageEnv, at time.Time) *apiEnv {
	s := &Server{
		Env:     "dev",
		Auth:    NewAuthenticator(e.is.config(), e.is.srv.Client()),
		Vault:   Vault{URL: e.fv.URL(), Tokens: staticTokens("vault-tok"), HTTP: e.fv.Client(), RecoverWait: time.Millisecond},
		ARM:     arm.Client{BaseURL: e.az.URL, Scope: env.Scope{Name: "dev", Subscription: "11111111-2222-3333-4444-555555555555", ResourceGroup: "dev-rg"}, Tokens: staticTokens("arm-tok"), HTTP: e.az.Client()},
		Log:     slog.New(slog.NewJSONHandler(e.logs, nil)),
		Self:    "shipelle",
		Storage: Storage{Account: testAccount, HTTP: e.blob.srv.Client(), Now: func() time.Time { return at }},
	}
	srv := httptest.NewServer(s.Handler())
	e.blob.t.Cleanup(srv.Close)
	return &apiEnv{is: e.is, fv: e.fv, srv: srv, logs: e.logs}
}

func TestStorageCreateRefuses(t *testing.T) {
	t.Parallel()
	e := newStorageAPI(t)
	tok := e.is.sign("k1", claims(nil))
	e.az.ARM[azfake.GroupPath+"/providers/Microsoft.App/containerApps/tf"] = `{"tags":{"ManagedBy":"Terraform"},"properties":{"template":{"containers":[{"name":"tf"}]}}}`
	e.az.ARM[accountRel+"/blobServices/default/containers/taken"] = `{"name":"taken","properties":{"metadata":{"app":"api","managedby":"shipelle"}}}`
	e.az.ARM[accountRel+"/blobServices/default/containers/platform"] = `{"name":"platform","properties":{"metadata":{}}}`
	e.fv.secrets["api--bucket-name"] = "taken"
	cases := []struct {
		name, path, body string
		status           int
		want             string
	}{
		{"self", "/v1/storage/shipelle", `{"app":"shipelle"}`, 409, "protected"},
		{"terraform", "/v1/storage/tf", `{"app":"tf"}`, 409, "Terraform"},
		{"no app", "/v1/storage/ghost", `{"app":"ghost"}`, 404, "not found"},
		{"another app's bucket", "/v1/storage/taken", `{"app":"web"}`, 409, "belongs to app api"},
		{"not dev's", "/v1/storage/platform", `{"app":"web"}`, 409, "not made by shipelle"},
		{"second bucket", "/v1/storage/more", `{"app":"api"}`, 409, "already has bucket taken"},
		{"bad name", "/v1/storage/Bad_Name", `{"app":"web"}`, 400, "bucket name"},
		{"no app given", "/v1/storage/web", `{}`, 400, "app"},
	}
	for _, c := range cases {
		code, body := e.call(t, "POST", c.path, tok, c.body)
		if code != c.status || !strings.Contains(body, c.want) {
			t.Errorf("%s: %d %s", c.name, code, body)
		}
	}
	if code, _ := e.call(t, "POST", "/v1/storage/web", e.is.sign("k1", claims(outsider)), `{"app":"web"}`); code != 403 {
		t.Errorf("outsider: %d", code)
	}
	if code, _ := e.call(t, "POST", "/v1/storage/web", "", `{"app":"web"}`); code != 401 {
		t.Errorf("anonymous: %d", code)
	}
	if w := e.az.Writes(); len(w) != 0 {
		t.Fatalf("a refused create wrote: %+v", w)
	}
	if len(e.blob.requests) != 0 {
		t.Fatalf("a refused create reached the blob service: %v", e.blob.requests)
	}
}

func TestStorageRefusesWithoutAnAccount(t *testing.T) {
	t.Parallel()
	e, az := newDeployAPI(t, "shipelle")
	az.ARM[azfake.GroupPath+"/providers/Microsoft.Storage/storageAccounts"] = `{"value":[{"name":"someone-elses"}]}`
	az.ARM[appsPath+"hello"] = storageApp
	tok := e.is.sign("k1", claims(nil))
	for _, c := range [][3]string{
		{"GET", "/v1/storage", ""},
		{"POST", "/v1/storage/hello", `{"app":"hello"}`},
		{"DELETE", "/v1/storage/hello", ""},
		{"GET", "/v1/apps/hello/volumes", ""},
		{"POST", "/v1/apps/hello/volumes", `{"name":"data"}`},
		{"DELETE", "/v1/apps/hello/volumes/data", `{"confirm":"data"}`},
		{"POST", "/v1/apps/hello/deploy", deployBody(helloTOML+"\n[[mounts]]\nsource = \"data\"\ndestination = \"/data\"\n", "v1")},
	} {
		if code, body := e.call(t, c[0], c[1], tok, c[2]); code != 409 || !strings.Contains(body, "SHIPELLE_SERVER_STORAGE_ACCOUNT is unset") {
			t.Errorf("%s %s: %d %s", c[0], c[1], code, body)
		}
	}
	if w := az.Writes(); len(w) != 0 {
		t.Fatalf("a refused command wrote: %+v", w)
	}
	for _, r := range az.Requests {
		if strings.Contains(r.Path, "Microsoft.Storage") {
			t.Fatalf("a storage account was looked for: %s", r.Path)
		}
	}
	if code, body := e.call(t, "DELETE", "/v1/apps/hello", tok, `{"confirm":"hello"}`); code != 200 {
		t.Fatalf("destroying an app needs no storage account: %d %s", code, body)
	}
}

func TestStorageListShowsOwnBuckets(t *testing.T) {
	t.Parallel()
	e := newStorageAPI(t)
	e.az.ARM[accountRel+"/blobServices/default/containers"] = `{"value":[
		{"name":"gone","properties":{"lastModifiedTime":"2026-12-07T09:00:00Z"}},
		{"name":"platform","properties":{"lastModifiedTime":"2026-12-07T09:00:00Z"}},
		{"name":"web","properties":{"lastModifiedTime":"2026-12-07T10:00:00Z"}}
	]}`
	e.az.ARM[accountRel+"/blobServices/default/containers/web"] = `{"name":"web","properties":{"lastModifiedTime":"2026-12-07T10:00:00Z","metadata":{"app":"web","managedby":"shipelle","createdby":"dev@example.com"}}}`
	e.az.ARM[accountRel+"/blobServices/default/containers/platform"] = `{"name":"platform","properties":{"metadata":{}}}`
	code, body := e.call(t, "GET", "/v1/storage", e.is.sign("k1", claims(nil)), "")
	if code != 200 || !strings.Contains(body, `"account":"devstorage"`) || !strings.Contains(body, `{"name":"web","app":"web","created":"2026-12-07T10:00:00Z","createdBy":"dev@example.com","renewal":"the bucket has no key that shipelle made"}`) || strings.Contains(body, "platform") || strings.Contains(body, "gone") {
		t.Fatalf("list: %d %s", code, body)
	}
	if w := e.writes(""); strings.Join(w, ",") != "POST "+accountRel+"/listKeys" {
		t.Fatalf("list wrote: %+v", w)
	}
}

func TestStorageDestroyRevokesAndRemovesSecrets(t *testing.T) {
	t.Parallel()
	e := newStorageAPI(t)
	tok := e.is.sign("k1", claims(nil))
	if code, body := e.call(t, "POST", "/v1/storage/web", tok, `{"app":"web"}`); code != 200 {
		t.Fatalf("create: %d %s", code, body)
	}
	e.fv.secrets["web--other"] = "keep"
	patches := len(e.writes(azfake.GroupPath + "/providers/Microsoft.App"))
	code, body := e.call(t, "DELETE", "/v1/storage/web", tok, "")
	if code != 200 || !strings.Contains(body, `"state":"destroyed"`) || !strings.Contains(body, `"secretsRemoved":["BUCKET_NAME","AZURE_STORAGE_ACCOUNT","AZURE_STORAGE_BLOB_ENDPOINT","AZURE_STORAGE_SAS_TOKEN"]`) || !strings.Contains(body, `"revision":"web--`) {
		t.Fatalf("destroy: %d %s", code, body)
	}
	if ids, _ := e.blob.acl("web"); len(ids) != 0 {
		t.Fatalf("access policy left: %v", ids)
	}
	w := e.writes(accountRel)
	if w[len(w)-1] != "DELETE /blobServices/default/containers/web" {
		t.Fatalf("storage writes: %v", w)
	}
	for _, k := range []string{"web--bucket-name", "web--azure-storage-account", "web--azure-storage-blob-endpoint", "web--azure-storage-sas-token"} {
		if _, ok := e.fv.value(k); ok {
			t.Errorf("%s left in the vault", k)
		}
	}
	if v, _ := e.fv.value("web--other"); v != "keep" {
		t.Errorf("another secret removed")
	}
	if n := len(e.writes(azfake.GroupPath + "/providers/Microsoft.App")); n != patches+1 {
		t.Fatalf("no new revision: %d -> %d", patches, n)
	}
	if !strings.Contains(e.logs.String(), `"msg":"storage.destroy"`) {
		t.Fatalf("audit:\n%s", e.logs.String())
	}
}

func TestStorageDestroyRefuses(t *testing.T) {
	t.Parallel()
	e := newStorageAPI(t)
	tok := e.is.sign("k1", claims(nil))
	e.az.ARM[accountRel+"/blobServices/default/containers/platform"] = `{"name":"platform","properties":{"metadata":{}}}`
	if code, body := e.call(t, "DELETE", "/v1/storage/platform", tok, ""); code != 409 || !strings.Contains(body, "not made by shipelle") {
		t.Errorf("not dev's: %d %s", code, body)
	}
	if code, body := e.call(t, "DELETE", "/v1/storage/ghost", tok, ""); code != 404 || !strings.Contains(body, "no bucket ghost") {
		t.Errorf("missing: %d %s", code, body)
	}
	if code, _ := e.call(t, "DELETE", "/v1/storage/web", e.is.sign("k1", claims(outsider)), ""); code != 403 {
		t.Errorf("outsider: %d", code)
	}
	if w := e.az.Writes(); len(w) != 0 {
		t.Fatalf("a refused destroy wrote: %+v", w)
	}
}

func TestStorageNamedAccount(t *testing.T) {
	t.Parallel()
	e := newStorageAPI(t)
	e.az.ARM[azfake.GroupPath+"/providers/Microsoft.Storage/storageAccounts"] = `{"value":[{"name":"a"},{"name":"b"}]}`
	s := &Server{
		Env:     "dev",
		Auth:    NewAuthenticator(e.is.config(), e.is.srv.Client()),
		ARM:     arm.Client{BaseURL: e.az.URL, Scope: env.Scope{Name: "dev", Subscription: "11111111-2222-3333-4444-555555555555", ResourceGroup: "dev-rg"}, Tokens: staticTokens("arm-tok"), HTTP: e.az.Client()},
		Log:     slog.New(slog.NewJSONHandler(e.logs, nil)),
		Storage: Storage{Account: testAccount},
	}
	srv := httptest.NewServer(s.Handler())
	t.Cleanup(srv.Close)
	named := &apiEnv{is: e.is, fv: e.fv, srv: srv, logs: e.logs}
	tok := e.is.sign("k1", claims(nil))
	if code, body := named.call(t, "GET", "/v1/storage", tok, ""); code != 200 || !strings.Contains(body, `"account":"devstorage"`) {
		t.Fatalf("named: %d %s", code, body)
	}
	s.Storage.Account = "gone"
	if code, body := named.call(t, "GET", "/v1/storage", tok, ""); code != 409 || !strings.Contains(body, "SHIPELLE_SERVER_STORAGE_ACCOUNT") {
		t.Fatalf("missing: %d %s", code, body)
	}
}
