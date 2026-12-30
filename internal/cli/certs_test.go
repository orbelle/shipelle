package cli

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"
)

func certsDeps(t *testing.T, calls *[]string, answers ...string) deps {
	d := domainsDeps(t, 200, "", calls)
	next := 0
	srv := newNamedHealthServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		*calls = append(*calls, r.Method+" "+r.URL.Path)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(answers[min(next, len(answers)-1)]))
		next++
	}))
	t.Cleanup(srv.Close)
	d.http = srv.Client()
	d.getenv = func(k string) string { return map[string]string{"SHIPELLE_SERVER_URL": srv.URL}[k] }
	d.wait = func(context.Context, time.Duration) bool { return next < 5 }
	return d
}

const pendingCert = `{"app":"web","domain":"www.example.com","state":"pending"}`

func TestCertsAddWaitsForTheCertificate(t *testing.T) {
	var calls []string
	d := certsDeps(t, &calls, pendingCert, pendingCert, `{"app":"web","domain":"www.example.com","state":"bound"}`)
	code, out, errOut := runRead(d, "certs", "add", "www.example.com", "-a", "web")
	if code != 0 || !strings.Contains(out, "app web answers at https://www.example.com in env dev") || len(calls) != 3 || calls[2] != "POST /v1/apps/web/certs/www.example.com" {
		t.Fatalf("add: %d %q %q %v", code, out, errOut, calls)
	}
	calls = nil
	code, out, errOut = runRead(certsDeps(t, &calls, pendingCert), "certs", "add", "www.example.com", "-a", "web", "--json")
	if code != 1 || !strings.Contains(out, `"state": "pending"`) || !strings.Contains(errOut, "to go on") {
		t.Fatalf("not finished: %d %q %q", code, out, errOut)
	}
}

func TestCertsAddPrintsTheMissingRecords(t *testing.T) {
	body := `{"app":"web","domain":"www.example.com","state":"records","reason":"www.example.com does not point at app web","records":[{"type":"CNAME","name":"www.example.com","value":"web.region.example.net"},{"type":"TXT","name":"asuid.www.example.com","value":"VERIFY"}]}`
	var calls []string
	code, out, errOut := runRead(certsDeps(t, &calls, body), "certs", "add", "www.example.com", "-a", "web")
	if code != 1 || len(calls) != 1 || !strings.Contains(errOut, "is not added") {
		t.Fatalf("add: %d %q %q %v", code, out, errOut, calls)
	}
	rows := strings.Split(strings.TrimSpace(out), "\n")
	if len(rows) != 3 || strings.Join(strings.Fields(rows[1]), " ") != "CNAME www.example.com web.region.example.net" || strings.Join(strings.Fields(rows[2]), " ") != "TXT asuid.www.example.com VERIFY" {
		t.Fatalf("records: %q", out)
	}
	if code, out, _ := runRead(certsDeps(t, &calls, body), "certs", "add", "www.example.com", "-a", "web", "--json"); code != 1 || !strings.Contains(out, `"value": "VERIFY"`) {
		t.Fatalf("json: %d %q", code, out)
	}
}

func TestCertsRemove(t *testing.T) {
	var calls []string
	code, out, errOut := runRead(certsDeps(t, &calls, `{"app":"web","domain":"www.example.com","state":"removed"}`), "certs", "remove", "www.example.com", "-a", "web")
	if code != 0 || !strings.Contains(out, "removed www.example.com from app web") || strings.Join(calls, ",") != "DELETE /v1/apps/web/certs/www.example.com" {
		t.Fatalf("remove: %d %q %q %v", code, out, errOut, calls)
	}
	for _, args := range [][]string{{"certs"}, {"certs", "list"}, {"certs", "add", "www.example.com"}, {"certs", "remove", "-a", "web"}} {
		if code, _, _ := runRead(certsDeps(t, &calls, pendingCert), args...); code != 2 {
			t.Errorf("%v: %d", args, code)
		}
	}
}
