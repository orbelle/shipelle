package server

import (
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/orbelle/shipelle/internal/arm"
	"github.com/orbelle/shipelle/internal/azfake"
	"github.com/orbelle/shipelle/internal/dashpb"
	"github.com/orbelle/shipelle/internal/loganalytics"
)

func dashServer(t *testing.T) (*Server, *azfake.Server, *fakeVault, *lockedBuffer) {
	t.Helper()
	is := newIssuer(t)
	az := azfake.New(t)
	azfake.Dev(az)
	fv := newFakeVault(t)
	logs := &lockedBuffer{}
	cfg := is.config()
	cfg.Subscription, cfg.ResourceGroup = "11111111-2222-3333-4444-555555555555", "dev-rg"
	s := &Server{
		Env:   "dev",
		Auth:  NewAuthenticator(cfg, is.srv.Client()),
		Vault: Vault{URL: fv.URL(), Tokens: staticTokens("vault-tok"), HTTP: fv.Client()},
		ARM:   arm.Client{BaseURL: az.URL, Scope: Scope(cfg), Tokens: staticTokens("arm-tok"), HTTP: az.Client()},
		Logs:  loganalytics.Client{BaseURL: az.URL, Tokens: staticTokens("logs-tok"), HTTP: az.Client()},
		Log:   slog.New(slog.NewJSONHandler(logs, nil)),
	}
	return s, az, fv, logs
}

func TestDashboardSource(t *testing.T) {
	t.Parallel()
	s, az, fv, logs := dashServer(t)
	fv.mu.Lock()
	fv.secrets["web--db-password"] = "never-shown"
	fv.secrets["web--api-key"] = "never-shown-either"
	fv.secrets["api--token"] = "x"
	fv.secrets["webby--other"] = "y"
	fv.mu.Unlock()
	got, err := s.DashboardSource(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].GetApp().GetName() != "api" || got[1].GetApp().GetName() != "web" {
		t.Fatalf("collected %v", got)
	}
	web := got[1]
	if web.GetApp().GetHealth() != "Healthy" || web.GetApp().GetReplicas() != 2 || len(web.GetRevisions()) != 2 {
		t.Fatalf("web detail %v", web)
	}
	if strings.Join(web.GetSecretNames(), ",") != "api-key,db-password" || strings.Join(got[0].GetSecretNames(), ",") != "token" {
		t.Fatalf("secret names: web %v api %v", web.GetSecretNames(), got[0].GetSecretNames())
	}
	if strings.Contains(web.String(), "never-shown") || strings.Contains(logs.String(), "never-shown") {
		t.Fatal("a secret value reached the collection or the log")
	}
	if w := az.Writes(); len(w) != 0 {
		t.Fatalf("a collect wrote to ARM: %+v", w)
	}
}

func TestDashboardSourceVaultDown(t *testing.T) {
	t.Parallel()
	s, _, _, _ := dashServer(t)
	s.Vault.HTTP = outage()
	got, err := s.DashboardSource(context.Background())
	if err != nil || len(got) != 2 || !strings.HasPrefix(got[1].GetSecretsError(), "Could not list the secrets") {
		t.Fatalf("a vault failure: %v %v", err, got)
	}
}

func TestDashActionsRefuse(t *testing.T) {
	t.Parallel()
	s, _, _, _ := dashServer(t)
	a := DashActions{S: s}
	caller := &dashpb.Caller{Name: "dev@example.com"}
	cases := []struct {
		app, action string
		min, max    int
		code        codes.Code
	}{
		{"web", "explode", 0, 0, codes.NotFound},
		{"Bad_Name", "stop", 0, 0, codes.InvalidArgument},
		{"web", "scale", 3, 1, codes.InvalidArgument},
		{"web", "destroy", 0, 0, codes.InvalidArgument},
	}
	for _, c := range cases {
		_, err := a.Act(context.Background(), caller, c.app, c.action, c.min, c.max, "")
		if status.Code(err) != c.code {
			t.Errorf("%s %s: %v, want %s", c.app, c.action, err, c.code)
		}
	}
}

func TestDashActionsLogs(t *testing.T) {
	t.Parallel()
	s, az, _, logs := dashServer(t)
	az.Logs = func(string) (int, string) {
		return 200, azfake.Rows([]any{"2026-11-22T06:00:01Z", "web--r2", "stdout", "hello"})
	}
	lines, err := DashActions{S: s}.Logs(context.Background(), &dashpb.Caller{Name: "dev@example.com"}, "web", "6h")
	if err != nil || len(lines) != 1 || lines[0].GetLine() != "hello" {
		t.Fatalf("logs: %v %v", err, lines)
	}
	if !strings.Contains(logs.String(), `"msg":"app.logs","caller":"dev@example.com"`) {
		t.Fatalf("logs read not audited: %s", logs.String())
	}
}

func TestKicksAfterChange(t *testing.T) {
	t.Parallel()
	s, _, _, _ := dashServer(t)
	var kicked []string
	s.Kick = func(r string) { kicked = append(kicked, r) }
	ok := s.kicks("api:stop", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusAccepted) })
	refused := s.kicks("api:stop", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusConflict) })
	written := s.kicks("api:deploy", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("{}")) })
	for _, h := range []http.HandlerFunc{ok, refused, written} {
		h(httptest.NewRecorder(), httptest.NewRequest("POST", "/", nil))
	}
	if strings.Join(kicked, ",") != "api:stop,api:deploy" {
		t.Fatalf("kicks: %v", kicked)
	}
	srv := httptest.NewServer(s.Handler())
	defer srv.Close()
	kicked = nil
	req, _ := http.NewRequest(http.MethodPost, srv.URL+"/v1/apps/web/stop", nil)
	req.Header.Set(ClientHeader, "v1.0.0")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized || len(kicked) != 0 {
		t.Fatalf("an unauthenticated stop: %d kicks %v", resp.StatusCode, kicked)
	}
}
