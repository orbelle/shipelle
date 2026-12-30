package server

import (
	"context"
	"encoding/base64"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

type fixedToken string

func (f fixedToken) Token(context.Context) (string, error) { return string(f), nil }

func TestGraphRefusalLogsStatusCodeAndClaims(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusForbidden)
		fmt.Fprint(w, `{"error":{"code":"Authorization_RequestDenied","message":"Insufficient privileges to complete the operation."}}`)
	}))
	defer srv.Close()
	payload := base64.RawURLEncoding.EncodeToString([]byte(`{"aud":"https://graph.microsoft.com","appid":"app-1","oid":"oid-1","roles":["Application.ReadWrite.OwnedBy"],"iat":1796320000,"exp":1796406400}`))
	tok := "hdr." + payload + ".sig-secret"
	g := Graph{URL: srv.URL, Tokens: fixedToken(tok)}
	_, err := g.person(context.Background(), "dev@example.com")
	if !graphDenied(err) {
		t.Fatalf("not denied: %v", err)
	}
	kv := graphRefusal(err)
	got := map[string]any{}
	for i := 0; i+1 < len(kv); i += 2 {
		got[kv[i].(string)] = kv[i+1]
	}
	if got["graph_status"] != 403 || got["graph_code"] != "Authorization_RequestDenied" || !strings.Contains(fmt.Sprint(got["graph_message"]), "Insufficient privileges") {
		t.Fatalf("graph answer not logged: %v", got)
	}
	if fmt.Sprint(got["token_roles"]) != "[Application.ReadWrite.OwnedBy]" || got["token_aud"] != "https://graph.microsoft.com" || got["token_oid"] != "oid-1" || got["token_appid"] != "app-1" {
		t.Fatalf("token claims not logged: %v", got)
	}
	if got["token_issued"] != "2026-12-03T17:46:40Z" || got["token_expires"] != "2026-12-04T17:46:40Z" {
		t.Fatalf("token times: %v", got)
	}
	if s := fmt.Sprint(kv); strings.Contains(s, "sig-secret") || strings.Contains(s, payload) {
		t.Fatalf("token logged: %s", s)
	}
}

func TestGraphRefusalNotAToken(t *testing.T) {
	t.Parallel()
	if f := claimsOf("opaque"); f.Audience != "" || f.Roles != nil {
		t.Fatalf("claims from an opaque token: %+v", f)
	}
	if graphRefusal(fmt.Errorf("other")) != nil {
		t.Fatal("refusal fields for a non-Graph error")
	}
}
