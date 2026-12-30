package server

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/orbelle/shipelle/internal/azfake"
)

const appsList = azfake.GroupPath + "/providers/Microsoft.App/containerApps"

func TestNewestCredential(t *testing.T) {
	t.Parallel()
	now := time.Now()
	creds := []passwordCredential{
		{KeyID: "a", DisplayName: credentialName, EndDateTime: now.Add(time.Hour)},
		{KeyID: "b", DisplayName: "someone-else", EndDateTime: now.Add(1000 * time.Hour)},
		{KeyID: "c", DisplayName: credentialName, EndDateTime: now.Add(10 * time.Hour)},
	}
	if c, ok := newestCredential(creds); !ok || c.KeyID != "c" {
		t.Fatalf("newest %+v %v", c, ok)
	}
	if _, ok := newestCredential(creds[1:2]); ok {
		t.Fatal("a credential the shipelle server did not make was taken as its own")
	}
}

func signInServer(t *testing.T) (*Server, *apiEnv, *azfake.Server, *fakeGraph) {
	g := newFakeGraph(t)
	var srv *Server
	e, az := newDeployAPI(t, "shipelle", withEntra(g), func(s *Server) { srv = s })
	return srv, e, az, g
}

func TestSignInSecretFresh(t *testing.T) {
	t.Parallel()
	s, e, az, g := signInServer(t)
	e.fv.secrets[DefaultEntraSecret] = "current"
	v, err := s.ensureSignInSecret(context.Background())
	if err != nil || v != "current" {
		t.Fatalf("fresh: %q %v", v, err)
	}
	if g.minted != 0 || len(g.removed) != 0 || len(az.Writes()) != 0 {
		t.Fatalf("a fresh secret was rotated: minted %d removed %v writes %+v", g.minted, g.removed, az.Writes())
	}
}

func TestSignInSecretMintedWhenMissing(t *testing.T) {
	t.Parallel()
	s, e, az, g := signInServer(t)
	az.ARM[appsList] = `{"value":[]}`
	v, err := s.ensureSignInSecret(context.Background())
	if err != nil || v != "minted-1" {
		t.Fatalf("mint: %q %v", v, err)
	}
	if stored, _ := e.fv.value(DefaultEntraSecret); stored != "minted-1" {
		t.Fatalf("vault holds %q", stored)
	}
	c := g.creds[len(g.creds)-1]
	if c.DisplayName != credentialName || c.EndDateTime.Before(time.Now().Add(179*24*time.Hour)) {
		t.Fatalf("credential %+v", c)
	}
	if strings.Contains(e.logs.String(), "minted-1") {
		t.Fatal("the secret was logged")
	}
}

func TestSignInSecretRotates(t *testing.T) {
	t.Parallel()
	s, e, az, g := signInServer(t)
	e.fv.secrets[DefaultEntraSecret] = "old"
	g.creds[0].EndDateTime = time.Now().Add(10 * 24 * time.Hour)
	g.creds = append(g.creds, passwordCredential{KeyID: "00000000-0000-0000-0000-0000000000ff", DisplayName: "not-ours", EndDateTime: time.Now().Add(time.Hour)})
	az.ARM[appsList] = `{"value":[{"name":"notes","tags":{"Access":"private","ManagedBy":"shipelle"}},{"name":"hello","tags":{"Access":"public","ManagedBy":"shipelle"}},{"name":"theirs","tags":{"Access":"private"}},{"name":"infra","tags":{"Access":"private","ManagedBy":"terraform"}},{"name":"shipelle","tags":{"Access":"private"}}]}`
	az.ARM[appsPath+"notes"] = `{"name":"notes","tags":{"Access":"private"},"properties":{"configuration":{"ingress":{"external":true,"targetPort":8080},"secrets":[{"name":"db"},{"name":"` + authSecret + `"}]}}}`
	az.ARM[appsPath+"notes/listSecrets"] = `{"value":[{"name":"db","value":"db-value"},{"name":"` + authSecret + `","value":"old"}]}`
	az.ARM[appsPath+"notes/revisions"] = `{"value":[{"name":"notes--r1","properties":{"active":true}}]}`
	az.ARM[appsPath+"notes/revisions/notes--r1/restart"] = `{}`
	v, err := s.ensureSignInSecret(context.Background())
	if err != nil || v != "minted-1" {
		t.Fatalf("rotate: %q %v", v, err)
	}
	if stored, _ := e.fv.value(DefaultEntraSecret); stored != "minted-1" {
		t.Fatalf("vault holds %q", stored)
	}
	var patched, restarted bool
	for _, w := range az.Writes() {
		switch {
		case w.Method == "PATCH" && w.Path == appsPath+"notes":
			body := decode(t, w.Body)
			raw := w.Body
			if !strings.Contains(raw, `{"name":"`+authSecret+`","value":"minted-1"}`) || !strings.Contains(raw, `{"name":"db","value":"db-value"}`) || external(body) != true {
				t.Fatalf("notes patch: %s", raw)
			}
			patched = true
		case w.Method == "POST" && w.Path == appsPath+"notes/revisions/notes--r1/restart":
			restarted = true
		case w.Method == "POST" && strings.HasSuffix(w.Path, "/listSecrets"):
		default:
			t.Fatalf("unexpected write %s %s", w.Method, w.Path)
		}
	}
	if !patched || !restarted {
		t.Fatalf("notes not carried: patched %v restarted %v", patched, restarted)
	}
	if len(g.removed) != 1 || g.removed[0] != "00000000-0000-0000-0000-00000000000a" {
		t.Fatalf("removed %v", g.removed)
	}
	if strings.Contains(e.logs.String(), "minted-1") || !strings.Contains(e.logs.String(), `"rotated":true`) {
		t.Fatalf("logs:\n%s", e.logs.String())
	}
}

func TestSignInSecretKeepsOldOnFailure(t *testing.T) {
	t.Parallel()
	s, e, az, g := signInServer(t)
	e.fv.secrets[DefaultEntraSecret] = "old"
	g.creds[0].EndDateTime = time.Now().Add(24 * time.Hour)
	az.ARM[appsList] = `{"value":[{"name":"notes","tags":{"Access":"private","ManagedBy":"shipelle"}}]}`
	az.ARM[appsPath+"notes"] = `{"name":"notes","tags":{"Access":"private"},"properties":{"configuration":{}}}`
	az.ARM[appsPath+"notes/listSecrets"] = `{"value":[]}`
	az.Fail["PATCH "+appsPath+"notes"] = 409
	if v, err := s.ensureSignInSecret(context.Background()); err != nil || v != "minted-1" {
		t.Fatalf("rotate: %q %v", v, err)
	}
	if len(g.removed) != 0 || len(g.creds) != 2 {
		t.Fatalf("old credential removed while an app lacks the new one: removed %v creds %d", g.removed, len(g.creds))
	}
}

func TestSignInSecretMintFails(t *testing.T) {
	t.Parallel()
	s, e, _, g := signInServer(t)
	g.failAdd = true
	if _, err := s.ensureSignInSecret(context.Background()); err == nil {
		t.Fatal("a refused mint passed")
	}
	if _, ok := e.fv.value(DefaultEntraSecret); ok {
		t.Fatal("vault written without a minted secret")
	}
}

func TestKeepSignInSecretUnconfigured(t *testing.T) {
	t.Parallel()
	s := &Server{}
	done := make(chan struct{})
	go func() { s.KeepSignInSecret(context.Background(), time.Hour); close(done) }()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("KeepSignInSecret runs with no registration")
	}
}
