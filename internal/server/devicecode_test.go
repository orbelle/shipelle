package server

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"
)

type fakeEntra struct {
	mu       sync.Mutex
	srv      *httptest.Server
	answers  []string
	token    string
	starts   int
	polls    int
	forms    []url.Values
	paths    []string
	refuse   bool
	interval string
}

func newFakeEntra(t *testing.T, token string, answers ...string) *fakeEntra {
	f := &fakeEntra{token: token, answers: answers, interval: "1"}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		f.mu.Lock()
		defer f.mu.Unlock()
		f.forms = append(f.forms, r.PostForm)
		f.paths = append(f.paths, r.URL.Path)
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasSuffix(r.URL.Path, "/oauth2/v2.0/devicecode"):
			f.starts++
			if f.refuse {
				w.WriteHeader(400)
				_, _ = w.Write([]byte(`{"error":"invalid_client"}`))
				return
			}
			_, _ = w.Write([]byte(`{"device_code":"dev-code-1","user_code":"ABCD-EFGH","verification_uri":"https://microsoft.com/devicelogin","expires_in":900,"interval":` + f.interval + `,"message":"To sign in, use a web browser to open the page https://microsoft.com/devicelogin and enter the code ABCD-EFGH to authenticate."}`))
		case strings.HasSuffix(r.URL.Path, "/oauth2/v2.0/token"):
			f.polls++
			if len(f.answers) > 0 {
				a := f.answers[0]
				f.answers = f.answers[1:]
				w.WriteHeader(400)
				_, _ = w.Write([]byte(`{"error":"` + a + `"}`))
				return
			}
			_, _ = w.Write([]byte(`{"token_type":"Bearer","access_token":"` + f.token + `","expires_in":3600}`))
		default:
			w.WriteHeader(404)
		}
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeEntra) startCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.starts
}

func (f *fakeEntra) signIn(waits *[]time.Duration) DeviceSignIn {
	return DeviceSignIn{
		ClientID: "db-connect-client",
		TenantID: "tenant-1",
		LoginURL: f.srv.URL,
		HTTP:     f.srv.Client(),
		Wait: func(ctx context.Context, d time.Duration) bool {
			if waits != nil {
				*waits = append(*waits, d)
			}
			return ctx.Err() == nil
		},
	}
}

func TestDeviceSignInToken(t *testing.T) {
	t.Parallel()
	f := newFakeEntra(t, "person-token", "authorization_pending", "authorization_pending")
	var waits []time.Duration
	var prompts []string
	tok, err := f.signIn(&waits).Token(context.Background(), PostgresUserScope, func(m string) error {
		prompts = append(prompts, m)
		return nil
	})
	if err != nil || tok != "person-token" {
		t.Fatalf("token %q, err %v", tok, err)
	}
	if len(prompts) != 1 || !strings.Contains(prompts[0], "ABCD-EFGH") || !strings.Contains(prompts[0], "https://microsoft.com/devicelogin") {
		t.Fatalf("prompt %q", prompts)
	}
	if f.polls != 3 || len(waits) != 3 || waits[0] != time.Second {
		t.Fatalf("polls %d waits %v", f.polls, waits)
	}
	start, poll := f.forms[0], f.forms[1]
	if f.paths[0] != "/tenant-1/oauth2/v2.0/devicecode" || start.Get("client_id") != "db-connect-client" || start.Get("scope") != "https://ossrdbms-aad.database.windows.net/user_impersonation" {
		t.Fatalf("devicecode request %s %v", f.paths[0], start)
	}
	if f.paths[1] != "/tenant-1/oauth2/v2.0/token" || poll.Get("grant_type") != "urn:ietf:params:oauth:grant-type:device_code" || poll.Get("device_code") != "dev-code-1" || poll.Get("client_id") != "db-connect-client" {
		t.Fatalf("token request %s %v", f.paths[1], poll)
	}
}

func TestDeviceSignInSlowDown(t *testing.T) {
	t.Parallel()
	f := newFakeEntra(t, "tok", "slow_down", "authorization_pending")
	var waits []time.Duration
	if _, err := f.signIn(&waits).Token(context.Background(), PostgresUserScope, func(string) error { return nil }); err != nil {
		t.Fatal(err)
	}
	if len(waits) != 3 || waits[1] != 6*time.Second || waits[2] != 6*time.Second {
		t.Fatalf("waits %v, want slow_down to add 5s", waits)
	}
}

func TestDeviceSignInEnds(t *testing.T) {
	t.Parallel()
	for answer, want := range map[string]error{
		"authorization_declined": errSignInDeclined,
		"access_denied":          errSignInDeclined,
		"expired_token":          errSignInExpired,
	} {
		f := newFakeEntra(t, "tok", answer)
		tok, err := f.signIn(nil).Token(context.Background(), PostgresUserScope, func(string) error { return nil })
		if !errors.Is(err, want) || tok != "" {
			t.Fatalf("%s: token %q err %v, want %v", answer, tok, err, want)
		}
	}
	f := newFakeEntra(t, "tok", "invalid_grant")
	if _, err := f.signIn(nil).Token(context.Background(), PostgresUserScope, func(string) error { return nil }); err == nil || !strings.Contains(err.Error(), "invalid_grant") {
		t.Fatalf("other error: %v", err)
	}
	f = newFakeEntra(t, "tok")
	f.refuse = true
	if _, err := f.signIn(nil).Token(context.Background(), PostgresUserScope, func(string) error { t.Fatal("no prompt when Entra refuses"); return nil }); err == nil || !strings.Contains(err.Error(), "refused to start") {
		t.Fatalf("refused start: %v", err)
	}
	f = newFakeEntra(t, "tok")
	if _, err := f.signIn(nil).Token(context.Background(), PostgresUserScope, func(string) error { return errors.New("client gone") }); err == nil || f.polls != 0 {
		t.Fatalf("a failed prompt must stop before polling: %v polls %d", err, f.polls)
	}
}

func TestDeviceSignInMalformed(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("<html>"))
	}))
	defer srv.Close()
	d := DeviceSignIn{ClientID: "c", TenantID: "t", LoginURL: srv.URL, HTTP: srv.Client()}
	if _, err := d.Token(context.Background(), PostgresUserScope, func(string) error { return nil }); err == nil || !strings.Contains(err.Error(), "no JSON") {
		t.Fatalf("malformed: %v", err)
	}
}

func TestDeviceSignInDefaultLogin(t *testing.T) {
	t.Parallel()
	d := DeviceSignIn{TenantID: "11111111-2222-3333-4444-555555555555"}
	if got := d.endpoint("token"); got != "https://login.microsoftonline.com/11111111-2222-3333-4444-555555555555/oauth2/v2.0/token" {
		t.Fatalf("endpoint %s", got)
	}
}
