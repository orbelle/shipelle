package server

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/orbelle/shipelle/internal/front"
)

type UI struct {
	Clerk        *Clerk
	Front        *front.Front
	AgentKeyNote string
}

func LoadUI(ctx context.Context, cfg Config, v Vault, hc *http.Client, a *Authenticator) (UI, error) {
	if cfg.PublicURL == "" {
		return UI{}, fmt.Errorf("env %s has no public URL: set SHIPELLE_SERVER_PUBLIC_URL", cfg.Env)
	}
	if cfg.ClerkIssuer == "" || cfg.ClerkDashboardClientID == "" {
		return UI{}, errors.New("this shipelle server has no Clerk dashboard client (SHIPELLE_SERVER_CLERK_ISSUER, SHIPELLE_SERVER_CLERK_DASHBOARD_CLIENT_ID)")
	}
	secret, err := ClerkSecret(ctx, v, cfg.Self, cfg.ClerkSecretName)
	if err != nil {
		return UI{}, err
	}
	c := &Clerk{Issuer: cfg.ClerkIssuer, ClientID: cfg.ClerkDashboardClientID, Secret: secret, HTTP: hc, Auth: a}
	sessions, err := front.NewSessions(secret, strings.HasPrefix(cfg.PublicURL, "https://"), cfg.Domain, c)
	if err != nil {
		return UI{}, err
	}
	key, note := LoadAgentKey(ctx, v, cfg.Self, cfg.AgentKeyName)
	f := &front.Front{Env: cfg.Env, PublicURL: cfg.PublicURL, Domain: cfg.Domain, SignIn: c, Sessions: sessions, AgentKey: key}
	return UI{Clerk: c, Front: f, AgentKeyNote: note}, nil
}

func (s *Server) installPanel() *front.InstallPanel {
	files, err := s.distFiles()
	if err != nil || len(files) == 0 {
		return nil
	}
	p := &front.InstallPanel{Version: s.Version, Sums: "/download/" + sumsFile}
	for _, f := range files {
		p.Files = append(p.Files, front.DistFile{Name: f.Name, SHA256: f.SHA256, URL: f.URL})
	}
	if _, err := os.Stat(filepath.Join(s.Dist, installFile)); err == nil {
		p.Command = "curl -fsSL " + s.UI.Front.PublicURL + "/download/" + installFile + " | bash -s -- --from " + s.UI.Front.PublicURL
	}
	return p
}

func (s *Server) dashboard(mux *http.ServeMux) {
	f := s.UI.Front
	if s.UI.Clerk == nil || f == nil || f.Sessions == nil || f.Backend == nil {
		return
	}
	if f.Install == nil {
		f.Install = s.installPanel
	}
	if f.Log == nil {
		f.Log = s.Log
	}
	if f.DestroyWait == 0 {
		f.DestroyWait = s.Storage.inUseFor() + 2*destroyWriteSlack
	}
	f.Admit = func(email string) error { return s.allow(email, Reader) }
	f.Register(mux)
}
