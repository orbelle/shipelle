package cli

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/orbelle/shipelle/internal/auth"
)

func domainsDeps(t *testing.T, status int, body string, calls *[]string) deps {
	srv := newNamedHealthServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		*calls = append(*calls, r.Method+" "+r.URL.Path)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	env := map[string]string{"SHIPELLE_SERVER_URL": srv.URL}
	return deps{
		http:         srv.Client(),
		getenv:       func(k string) string { return env[k] },
		serverTokens: func() (auth.TokenSource, error) { return auth.Static("server-token"), nil },
		now:          func() time.Time { return time.Date(2026, 12, 1, 7, 0, 0, 0, time.UTC) },
	}
}

const syncedBody = `{"env":"dev","domain":"shipelle.example.org","certificateId":"/c/wildcard","failed":0,"apps":[
	{"app":"api","state":"skipped","reason":"internal"},
	{"app":"old","state":"bound","host":"old.shipelle.example.org"},
	{"app":"priv","state":"bound","host":"priv.shipelle.example.org","callback":"registered"},
	{"app":"web","state":"unchanged","host":"web.shipelle.example.org"}]}`

func TestDomainsSync(t *testing.T) {
	var calls []string
	code, out, errOut := runRead(domainsDeps(t, 200, syncedBody, &calls), "domains", "sync")
	if code != 0 || strings.Join(calls, ",") != "POST /v1/domains/sync" {
		t.Fatalf("sync: %d %q %q %v", code, out, errOut, calls)
	}
	for _, want := range []string{"apps answer at https://<app>.shipelle.example.org in env dev (certificate /c/wildcard)", "api: skipped (internal)", "old: bound https://old.shipelle.example.org", "priv: bound https://priv.shipelle.example.org, sign-in callback registered", "web: unchanged https://web.shipelle.example.org"} {
		if !strings.Contains(out, want) {
			t.Fatalf("output lacks %q:\n%s", want, out)
		}
	}
	calls = nil
	code, out, _ = runRead(domainsDeps(t, 200, syncedBody, &calls), "domains", "sync", "--json")
	if code != 0 || !strings.Contains(out, `"state": "bound"`) || !strings.Contains(out, `"domain": "shipelle.example.org"`) {
		t.Fatalf("json: %d %q", code, out)
	}
}

func TestDomainsSyncFailures(t *testing.T) {
	var calls []string
	failed := `{"env":"dev","domain":"shipelle.example.org","certificateId":"/c/wildcard","failed":1,"apps":[{"app":"web","state":"failed","host":"web.shipelle.example.org","error":"Azure refused"}]}`
	if code, _, errOut := runRead(domainsDeps(t, 200, failed, &calls), "domains", "sync"); code != 1 || !strings.Contains(errOut, "web: web.shipelle.example.org failed: Azure refused") {
		t.Fatalf("failed app: %d %q", code, errOut)
	}
	if code, _, errOut := runRead(domainsDeps(t, 409, `{"error":"this shipelle server has no wildcard certificate (SHIPELLE_WILDCARD_CERTIFICATE_ID)"}`, &calls), "domains", "sync"); code != 1 || !strings.Contains(errOut, "SHIPELLE_WILDCARD_CERTIFICATE_ID") {
		t.Fatalf("no certificate: %d %q", code, errOut)
	}
	for _, args := range [][]string{{"domains"}, {"domains", "list"}, {"domains", "sync", "extra"}} {
		if code, _, _ := runRead(domainsDeps(t, 200, syncedBody, &calls), args...); code != 2 {
			t.Errorf("%v: %d", args, code)
		}
	}
}
