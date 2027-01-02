package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/orbelle/shipelle/internal/arm"
	"github.com/orbelle/shipelle/internal/auth"
	"github.com/orbelle/shipelle/internal/buildinfo"
	"github.com/orbelle/shipelle/internal/loganalytics"
	"github.com/orbelle/shipelle/internal/pgadmin"
	"github.com/orbelle/shipelle/internal/sandboxes"
	"github.com/orbelle/shipelle/internal/server"
)

func main() {
	os.Exit(run(os.Getenv, os.Stderr))
}

func run(getenv func(string) string, stderr io.Writer) int {
	log := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	cfg, err := server.ConfigFromEnv(getenv)
	if err != nil {
		fmt.Fprintf(stderr, "shipelle-server: %v\n", err)
		return 2
	}
	log.Info("shipelle-server build", "build", buildinfo.String())
	if cfg.People == nil {
		log.Warn("shipelle people", "note", server.PeopleSetting+" is unset: "+server.EveryoneMay)
	}
	cred, err := server.Credential(cfg)
	if err != nil {
		fmt.Fprintf(stderr, "shipelle-server: managed identity: %v\n", err)
		return 1
	}
	hc := &http.Client{Timeout: 30 * time.Second}
	vault := server.Vault{URL: cfg.VaultURL, Tokens: server.FromCredential(cred, server.VaultScope), HTTP: hc}
	start, cancelStart := context.WithTimeout(context.Background(), 30*time.Second)
	cfg, notes := server.ClerkSettingsFromVault(start, cfg, vault)
	for _, n := range notes {
		log.Warn("clerk setting", "note", n)
	}
	for _, off := range cfg.PartsOff() {
		log.Warn("off", "part", off.Part, "reason", off.Reason)
	}
	log.Info("clerk sign-in", "issuer", cfg.ClerkIssuer, "cliClient", cfg.ClerkCLIClientID, "dashboardClient", cfg.ClerkDashboardClientID, "emailDomain", cfg.Domain)
	admins, adminsNote := server.AdminsFromVault(start, cfg, vault)
	if adminsNote != "" {
		log.Warn("shipelle admins", "note", adminsNote)
	}
	log.Info("shipelle admins", "count", len(admins))
	authn := server.NewAuthenticator(cfg, nil)
	ui, err := server.LoadUI(start, cfg, vault, &http.Client{Timeout: 15 * time.Second}, authn)
	cancelStart()
	if err != nil {
		log.Warn("dashboard off", "reason", err.Error())
	} else if ui.Front.AgentKey.On() {
		log.Info("dashboard agent key", "on", "yes")
	} else {
		log.Info("dashboard agent key", "on", "no", "reason", ui.AgentKeyNote)
	}
	registry := server.Registry{Server: cfg.Registry, DataURL: cfg.RegistryURL, HTTP: hc, Shared: cfg.SharedImages}
	s := &server.Server{
		Env:       cfg.Env,
		PublicURL: cfg.PublicURL,
		Admins:    admins,
		People:    cfg.People,
		Auth:      authn,
		Vault:     vault,
		ARM:       arm.Client{BaseURL: cfg.ARMURL, Scope: server.Scope(cfg), Tokens: server.FromCredential(cred, server.ARMScope), HTTP: hc},
		Logs:      loganalytics.Client{BaseURL: cfg.LogsURL, Tokens: server.FromCredential(cred, server.LogsScope), HTTP: hc},
		UI:        ui,
		Tests:     server.Tests{SmokeJob: cfg.SmokeJob, IsolationJob: cfg.IsolationJob},
		Self:      cfg.Self,
		Version:   buildinfo.Version,
		Dist:      cfg.Dist,
		Registry:  registry,
		Images: server.ImageCheck{HTTP: hc, URL: registry.URLOf, Tokens: func(clientID string) auth.TokenSource {
			return server.ManagedIdentityTokens(clientID, server.RegistryScope)
		}},
		TokenCache:    server.NewTokenCache(),
		AppIdentities: cfg.AppIdentityMap(),
		Sandboxes:     server.NewSandboxes(cfg, server.FromCredential(cred, sandboxes.TokenScope), hc),
		SandboxLimits: cfg.SandboxLimits,
		AppLimits:     cfg.AppLimits,
		Guard:         cfg.Guard,
		Log:           log,
		Login:         server.LoginCheck{HTTP: hc},
		SignIn:        server.SignIn{Issuer: cfg.ClerkIssuer, ClientID: cfg.ClerkCLIClientID},
		Domains:       server.Domains{CertificateID: cfg.WildcardCert, Domain: cfg.AppDomain},
		Postgres: server.Postgres{
			Server:       cfg.PostgresServer,
			Admin:        cfg.PostgresAdmin,
			PeopleDomain: cfg.Domain,
			Caches:       cfg.CacheDatabases(),
			Tokens:       server.FromCredential(cred, server.PostgresScope),
			Open: func(host, user string, tokens auth.TokenSource) server.DBAdmin {
				return pgadmin.Entra(host, user, tokens.Token)
			},
		},
		DBConnect: server.DBConnect{
			SignIn: server.DeviceSignIn{ClientID: cfg.DBConnectClientID, TenantID: cfg.EntraTenantID, LoginURL: cfg.EntraLoginURL, HTTP: hc},
			Dial:   server.DialPostgres,
		},
		Data:    server.NewDataService(cfg, hc),
		Storage: server.Storage{Account: cfg.StorageAccount, HTTP: hc},
		Redis:   server.Redis{URL: cfg.RedisURL, PasswordName: cfg.RedisPasswordName, Open: server.OpenRedis},
		ServiceTokens: func(scope string) auth.TokenSource {
			return server.FromCredential(cred, scope)
		},
		Entra: server.Entra{
			ClientID:   cfg.EntraClientID,
			TenantID:   cfg.EntraTenantID,
			SecretName: cfg.EntraSecret,
			Graph:      server.Graph{URL: cfg.GraphURL, Tokens: server.FromCredential(cred, server.GraphScope), HTTP: hc},
		},
	}
	if s.Guard.On() {
		log.Warn("guarded environment", "before", s.Guard.Before, "lacks", s.GuardLacks(), "note", "nothing can approve a deploy yet")
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if ui.Front != nil {
		backend, err := s.StartBackend(ctx, cfg, nil)
		if err != nil {
			fmt.Fprintf(stderr, "shipelle-server: dashboard backend: %v\n", err)
			return 1
		}
		defer backend.Close()
		ui.Front.Backend = backend.Client
		ui.Front.Log = log
		s.UI = ui
	}
	srv := &http.Server{Addr: cfg.Addr, Handler: s.Handler(), ReadHeaderTimeout: 10 * time.Second, ReadTimeout: 30 * time.Second, WriteTimeout: 60 * time.Second}
	go s.KeepSignInSecret(ctx, server.SecretKeepEvery)
	go s.KeepPullIdentityFromApps(ctx)
	go s.KeepBucketKeys(ctx, server.StorageKeepEvery)
	go func() {
		<-ctx.Done()
		s.LogOpenPosts()
		shut, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = srv.Shutdown(shut)
	}()
	log.Info("shipelle-server starting", "version", buildinfo.Version, "env", cfg.Env, "addr", cfg.Addr)
	if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		fmt.Fprintf(stderr, "shipelle-server: %v\n", err)
		return 1
	}
	return 0
}
