package server

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

const (
	testIssuer    = "https://clerk.test"
	testCLIClient = "shipelle_cli_test"
	testWebClient = "shipelle_dashboard_test"
)

func init() {
	http.DefaultTransport.(*http.Transport).DisableKeepAlives = true
}

func outage() *http.Client {
	return &http.Client{Transport: toServer{"127.0.0.1:1"}}
}

type issuerServer struct{ *httptest.Server }

type toServer struct{ addr string }

func (t toServer) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.URL.Scheme, r.URL.Host = "http", t.addr
	return http.DefaultTransport.RoundTrip(r)
}

func (s issuerServer) Client() *http.Client {
	return &http.Client{Transport: toServer{s.Listener.Addr().String()}}
}

type issuer struct {
	t         *testing.T
	mu        sync.Mutex
	keys      map[string]*rsa.PrivateKey
	hits      int
	userinfos int
	revoked   map[string]bool
	srv       issuerServer
	extra     http.HandlerFunc
}

func newIssuer(t *testing.T) *issuer {
	return newIssuerWith(t, "k1")
}

func newIssuerWith(t *testing.T, key string) *issuer {
	is := &issuer{t: t, keys: map[string]*rsa.PrivateKey{}, revoked: map[string]bool{}}
	is.keys["k1"] = testKey(t, key)
	is.srv = issuerServer{httptest.NewServer(http.HandlerFunc(is.serve))}
	t.Cleanup(is.srv.Close)
	return is
}

func (is *issuer) serve(w http.ResponseWriter, r *http.Request) {
	is.mu.Lock()
	defer is.mu.Unlock()
	switch r.URL.Path {
	case "/.well-known/openid-configuration":
		_ = json.NewEncoder(w).Encode(map[string]string{
			"issuer": testIssuer, "authorization_endpoint": testIssuer + "/oauth/authorize", "token_endpoint": testIssuer + "/oauth/token",
			"revocation_endpoint": testIssuer + "/oauth/token/revoke", "device_authorization_endpoint": testIssuer + "/oauth/device_authorization",
			"userinfo_endpoint": testIssuer + "/oauth/userinfo", "jwks_uri": testIssuer + "/.well-known/jwks.json",
		})
	case "/.well-known/jwks.json":
		is.hits++
		var keys []map[string]string
		for kid, k := range is.keys {
			keys = append(keys, map[string]string{
				"kid": kid, "kty": "RSA", "use": "sig",
				"n": base64.RawURLEncoding.EncodeToString(k.N.Bytes()),
				"e": base64.RawURLEncoding.EncodeToString(big.NewInt(int64(k.E)).Bytes()),
			})
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"keys": keys})
	case "/oauth/userinfo":
		is.userinfos++
		raw, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		var c jwt.MapClaims
		_, err := jwt.NewParser().ParseWithClaims(raw, &c, func(t *jwt.Token) (any, error) {
			kid, _ := t.Header["kid"].(string)
			if k := is.keys[kid]; k != nil {
				return &k.PublicKey, nil
			}
			return nil, jwt.ErrTokenUnverifiable
		})
		if err != nil || is.revoked[raw] {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":"invalid_token"}`))
			return
		}
		sub := c["sub"]
		if s, ok := c["userinfo_sub"]; ok {
			sub = s
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"sub": sub, "email": c["email"], "email_verified": c["email_verified"]})
	default:
		if is.extra != nil {
			is.mu.Unlock()
			defer is.mu.Lock()
			is.extra(w, r)
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}
}

var testKeys = map[string]func() (*rsa.PrivateKey, error){
	"k1":    sync.OnceValues(newTestKey),
	"k2":    sync.OnceValues(newTestKey),
	"entra": sync.OnceValues(newTestKey),
	"other": sync.OnceValues(newTestKey),
}

func newTestKey() (*rsa.PrivateKey, error) { return rsa.GenerateKey(rand.Reader, 2048) }

func copyOf[T any](v T) *T { return &v }

func testKey(t *testing.T, name string) *rsa.PrivateKey {
	t.Helper()
	k, err := testKeys[name]()
	if err != nil {
		t.Fatal(err)
	}
	return k
}

func (is *issuer) addKey(kid string) {
	k := testKey(is.t, kid)
	is.mu.Lock()
	is.keys[kid] = k
	is.mu.Unlock()
}

const (
	testDomain         = "example.com"
	testRegistry       = "exampleregistry.azurecr.io"
	testStorageAccount = "devstorage"
	testAudiencePrefix = "dev-"
)

func (is *issuer) config() Config {
	return Config{
		VaultURL: "http://vault", Env: "dev", ClientID: "mi-client", Addr: ":0",
		ClerkIssuer: testIssuer, ClerkCLIClientID: testCLIClient, ClerkDashboardClientID: testWebClient, Domain: testDomain,
	}
}

func claims(mod func(jwt.MapClaims)) jwt.MapClaims {
	now := time.Now()
	c := jwt.MapClaims{
		"iss": testIssuer, "sub": "oid-dev", "sid": "session_01", "client_id": testCLIClient,
		"exp": now.Add(5 * time.Minute).Unix(), "iat": now.Unix(),
		"email": "dev@example.com", "email_verified": true,
	}
	if mod != nil {
		mod(c)
	}
	return c
}

func outsider(c jwt.MapClaims) { c["email"] = "someone@customer.example" }

func (is *issuer) sign(kid string, c jwt.MapClaims) string {
	is.mu.Lock()
	k := is.keys[kid]
	is.mu.Unlock()
	if k == nil {
		k = testKey(is.t, "other")
	}
	tok := jwt.NewWithClaims(jwt.SigningMethodRS256, c)
	tok.Header["kid"] = kid
	s, err := tok.SignedString(k)
	if err != nil {
		is.t.Fatal(err)
	}
	return s
}

type vaultView struct {
	listed map[string]int64
	lists  int
}

type fakeVault struct {
	mu          sync.Mutex
	secrets     map[string]string
	deleted     map[string]string
	recovering  map[string]int
	updated     map[string]int64
	clock       int64
	clockStops  bool
	untimed     bool
	views       []vaultView
	tokens      []string
	pageSize    int
	srv         *httptest.Server
	foreignNext bool
	nextBase    string
}

const fakeVaultHost = "dev-test-kv.vault.azure.net"

func (v *fakeVault) URL() string { return "https://" + fakeVaultHost }

func (v *fakeVault) Client() *http.Client {
	return &http.Client{Transport: toServer{v.srv.Listener.Addr().String()}}
}

func fakeSkipToken(n int) string {
	return base64.RawURLEncoding.EncodeToString([]byte("offset:" + itoa(n)))
}

func fakeSkip(token string) int {
	raw, err := base64.RawURLEncoding.DecodeString(token)
	if err != nil {
		return 0
	}
	n := 0
	for _, c := range strings.TrimPrefix(string(raw), "offset:") {
		n = n*10 + int(c-'0')
	}
	return n
}

func newFakeVault(t *testing.T) *fakeVault {
	v := &fakeVault{secrets: map[string]string{}, deleted: map[string]string{}, recovering: map[string]int{}, updated: map[string]int64{}, pageSize: 2}
	v.srv = httptest.NewServer(http.HandlerFunc(v.serve))
	t.Cleanup(v.srv.Close)
	return v
}

func (v *fakeVault) serve(w http.ResponseWriter, r *http.Request) {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.tokens = append(v.tokens, r.Header.Get("Authorization"))
	if r.URL.Query().Get("api-version") != "7.4" {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
	switch {
	case r.Method == http.MethodGet && len(parts) == 1 && parts[0] == "secrets":
		var names []string
		listed := v.view()
		if len(v.views) > 0 {
			listed = v.views[0].listed
		}
		for n := range listed {
			names = append(names, n)
		}
		sortStrings(names)
		skip := fakeSkip(r.URL.Query().Get("$skiptoken"))
		end := skip + v.pageSize
		if end > len(names) {
			end = len(names)
		}
		var value []map[string]any
		for _, n := range names[skip:end] {
			value = append(value, map[string]any{"id": v.URL() + "/secrets/" + n, "attributes": map[string]int64{"updated": listed[n]}})
		}
		out := map[string]any{"value": value}
		if end < len(names) {
			base := "https://" + fakeVaultHost + ":443"
			if v.foreignNext {
				base = "https://evil.example:443"
			}
			if v.nextBase != "" {
				base = v.nextBase
			}
			out["nextLink"] = base + "/secrets?api-version=7.4&$skiptoken=" + fakeSkipToken(end) + "&maxresults=25"
		} else if len(v.views) > 0 {
			if v.views[0].lists--; v.views[0].lists == 0 {
				v.views = v.views[1:]
			}
		}
		_ = json.NewEncoder(w).Encode(out)
	case r.Method == http.MethodGet && len(parts) == 2 && parts[0] == "secrets":
		val, ok := v.secrets[parts[1]]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"value": val, "id": parts[1], "attributes": map[string]int64{"updated": v.updated[parts[1]]}})
	case r.Method == http.MethodPut && len(parts) == 2 && parts[0] == "secrets":
		name := parts[1]
		if _, gone := v.deleted[name]; gone {
			w.WriteHeader(http.StatusConflict)
			_, _ = w.Write([]byte(`{"error":{"code":"Conflict","message":"Secret is currently in a deleted but recoverable state"}}`))
			return
		}
		if n, ok := v.recovering[name]; ok && n > 0 {
			v.recovering[name] = n - 1
			w.WriteHeader(http.StatusConflict)
			return
		}
		var body struct {
			Value string `json:"value"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		v.secrets[name] = body.Value
		if !v.clockStops {
			v.clock++
		}
		v.updated[name] = v.clock
		if v.untimed {
			_, _ = w.Write([]byte("{"))
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"id": "x", "attributes": map[string]int64{"updated": v.clock}})
	case r.Method == http.MethodDelete && len(parts) == 2 && parts[0] == "secrets":
		name := parts[1]
		val, ok := v.secrets[name]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		delete(v.secrets, name)
		v.deleted[name] = val
		_ = json.NewEncoder(w).Encode(map[string]string{})
	case r.Method == http.MethodGet && len(parts) == 2 && parts[0] == "deletedsecrets":
		if _, ok := v.deleted[parts[1]]; !ok {
			w.WriteHeader(http.StatusNotFound)
		}
	case r.Method == http.MethodPost && len(parts) == 3 && parts[0] == "deletedsecrets" && parts[2] == "recover":
		name := parts[1]
		val, ok := v.deleted[name]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		delete(v.deleted, name)
		v.secrets[name] = val
		v.recovering[name] = 1
		_ = json.NewEncoder(w).Encode(map[string]string{})
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

func (v *fakeVault) view() map[string]int64 {
	out := map[string]int64{}
	for n := range v.secrets {
		out[n] = v.updated[n]
	}
	return out
}

func (v *fakeVault) lagFor(lists int) {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.views = append(v.views, vaultView{v.view(), lists})
}

func (v *fakeVault) value(name string) (string, bool) {
	v.mu.Lock()
	defer v.mu.Unlock()
	s, ok := v.secrets[name]
	return s, ok
}

type staticTokens string

func (s staticTokens) Token(context.Context) (string, error) { return string(s), nil }

func sortStrings(s []string) {
	for i := 1; i < len(s); i++ {
		for j := i; j > 0 && s[j] < s[j-1]; j-- {
			s[j], s[j-1] = s[j-1], s[j]
		}
	}
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b []byte
	for n > 0 {
		b = append([]byte{byte('0' + n%10)}, b...)
		n /= 10
	}
	return string(b)
}
