package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgproto3"

	"github.com/orbelle/shipelle/internal/arm"
	"github.com/orbelle/shipelle/internal/auth"
	"github.com/orbelle/shipelle/internal/loganalytics"
	"github.com/orbelle/shipelle/internal/sandboxes"
	"github.com/orbelle/shipelle/internal/server"
)

const (
	agentCredential = "shipelleagent_try-bot_0123456789abcdefghijklmnopqrstuvwxyzABCD"
	redisPassword   = "redis-admin-password"
	globalValue     = "global-secret-value"
	entraSecret     = "entra-client-secret-value"
)

var frontAddr atomic.Value

func TestMain(m *testing.M) {
	dialer := &net.Dialer{Timeout: 5 * time.Second}
	http.DefaultTransport = &http.Transport{DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
		if front, ok := frontAddr.Load().(string); ok && addr == "fakeazure:8090" {
			addr = front
		}
		return dialer.DialContext(ctx, network, addr)
	}}
	os.Exit(m.Run())
}

var fakeBinary = sync.OnceValues(func() (string, error) {
	dir, err := os.MkdirTemp("", "limits-fake-")
	if err != nil {
		return "", err
	}
	bin := filepath.Join(dir, "fakeazure")
	out, err := exec.Command("go", "build", "-o", bin, "github.com/orbelle/shipelle/tests/e2e/fakeazure").CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("%w: %s", err, out)
	}
	return bin, nil
})

func startFake(t *testing.T) string {
	t.Helper()
	bin, err := fakeBinary()
	if err != nil {
		t.Fatal(err)
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	l.Close()
	cmd := exec.Command(bin)
	cmd.Env = append(os.Environ(), "FAKE_ADDR="+addr, "FAKE_IDENTITY_HEADER=header")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	for range 100 {
		if resp, err := http.Get("http://" + addr + "/debug/sandboxes"); err == nil {
			resp.Body.Close()
			return "http://" + addr
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("the fake Azure does not start")
	return ""
}

type fixedScope string

func (s fixedScope) Token(context.Context) (string, error) {
	return "mi:mi-client:" + strings.TrimSuffix(string(s), "/.default"), nil
}

type standRedis struct{}

func (standRedis) Ping(context.Context) error                          { return nil }
func (standRedis) Grant(context.Context, string, string, string) error { return nil }
func (standRedis) Revoke(context.Context, string) (bool, error)        { return true, nil }

type install struct {
	t       *testing.T
	azure   *standin
	server  *httptest.Server
	fake    string
	dir     string
	session string
	turn    func(http.Handler) http.Handler
	az      string
	without []string
	proof   string
}

func vaultPut(t *testing.T, fake, name, value string) {
	t.Helper()
	body, _ := json.Marshal(map[string]string{"value": value})
	req, _ := http.NewRequest(http.MethodPut, fake+"/vault/secrets/"+name, bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer mi:mi-client:https://vault.azure.net")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
}

func (i *install) vaultNames() string {
	req, _ := http.NewRequest(http.MethodGet, i.fake+"/vault/secrets", nil)
	req.Header.Set("Authorization", "Bearer mi:mi-client:https://vault.azure.net")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		i.t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return string(b)
}

func people(prefix string) string {
	inside := ":" + prefix + "-in+" + prefix + "-two+" + prefix + "-box"
	return "admin@example.com=admin,dev@example.com=deployer" + inside + ",agent:try-bot=deployer" + inside
}

func newInstall(t *testing.T, breaks breakage, without ...string) *install {
	t.Helper()
	fake := startFake(t)
	i := &install{t: t, without: without, azure: newStandin(fake), fake: fake, dir: t.TempDir(), az: scriptAzure}
	i.azure.breaks = breaks
	i.azure.push("tools/build", "v1", []byte(`{"schemaVersion":2}`))
	i.azure.overrides["DATABASE_URL"] = "postgres://app@" + standDatabase(t) + "/db?sslmode=disable"
	front := httptest.NewServer(i.azure)
	t.Cleanup(front.Close)
	frontAddr.Store(front.Listener.Addr().String())
	vaultPut(t, fake, "shipelle--sign-in-try-bot", agentCredential)
	vaultPut(t, fake, "shipelle--redis-password", redisPassword)
	vaultPut(t, fake, "global--shared-key", globalValue)
	var handler http.Handler
	i.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if i.turn != nil {
			i.turn(handler).ServeHTTP(w, r)
			return
		}
		handler.ServeHTTP(w, r)
	}))
	t.Cleanup(i.server.Close)
	handler = i.newServer()
	i.save("admin", "admin@example.com")
	i.save("person", "dev@example.com")
	i.session = i.signIn()
	return i
}

func (i *install) newServer() http.Handler {
	t := i.t
	dist := filepath.Join(i.dir, "dist")
	if err := os.MkdirAll(dist, 0o755); err != nil {
		t.Fatal(err)
	}
	tool := []byte("tool")
	for name, text := range map[string]string{"shipelle-linux-amd64": string(tool), "SHA256SUMS": strings.TrimPrefix(digestOf(tool), "sha256:") + "  shipelle-linux-amd64\n"} {
		if err := os.WriteFile(filepath.Join(dist, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	vars := map[string]string{
		"SHIPELLE_SERVER_VAULT_URL": "http://fakeazure:8090/vault", "SHIPELLE_SERVER_ENV": "dev", "AZURE_CLIENT_ID": "mi-client",
		"SHIPELLE_SERVER_SUBSCRIPTION": "e2e-sub", "SHIPELLE_SERVER_RESOURCE_GROUP": "dev-e2e-rg", "SHIPELLE_SERVER_ARM_URL": "http://fakeazure:8090/arm",
		"SHIPELLE_SERVER_REGISTRY_URL": "http://fakeazure:8090/acr", "SHIPELLE_SERVER_LOGS_URL": "http://fakeazure:8090/logs",
		"SHIPELLE_SERVER_PUBLIC_URL": i.server.URL, "CONTAINER_APP_NAME": "shipelle", "SHIPELLE_SERVER_STORAGE_ACCOUNT": "e2estorage",
		"SHIPELLE_SERVER_SANDBOX_GROUPS": "westeurope/e2e-boxes", "SHIPELLE_SERVER_SANDBOX_URL": "http://fakeazure:8090/sandbox",
		"SHIPELLE_SERVER_REGISTRY": "exampleregistry.azurecr.io", "SHIPELLE_SERVER_ALLOWED_EMAIL_DOMAIN": "example.com",
		"SHIPELLE_SERVER_SERVICE_AUDIENCE_PREFIX": "dev-", "SHIPELLE_SERVER_ENTRA_TENANT_ID": standTenant, "SHIPELLE_SERVER_ENTRA_CLIENT_ID": standEntra,
		"SHIPELLE_SERVER_GRAPH_URL": "http://fakeazure:8090/graph", "SHIPELLE_SERVER_CLERK_ISSUER": "http://fakeazure:8090/clerk",
		"SHIPELLE_SERVER_CLERK_CLI_CLIENT_ID": "shipelle_cli_e2e", "SHIPELLE_SERVER_CLERK_DASHBOARD_CLIENT_ID": "shipelle_dashboard_e2e",
		"SHIPELLE_WILDCARD_CERTIFICATE_ID": "/subscriptions/e2e-sub/resourceGroups/dev-e2e-rg/providers/Microsoft.App/managedEnvironments/dev-e2e-cae/certificates/e2e-wildcard",
		"SHIPELLE_APP_DOMAIN":              "apps.e2e.example.com", "SHIPELLE_SERVER_DEPLOYERS": people("trylimit"), "SHIPELLE_SERVER_SHARED_IMAGES": "tools/build",
		"SHIPELLE_SERVER_APP_IDENTITIES":  "/subscriptions/e2e-sub/resourceGroups/dev-e2e-rg/providers/Microsoft.ManagedIdentity/userAssignedIdentities/mailer",
		"SHIPELLE_SERVER_POSTGRES_SERVER": "dev-pg", "SHIPELLE_SERVER_POSTGRES_ADMIN": "shipelle", "SHIPELLE_SERVER_REDIS_URL": "redis://" + standKeys(t),
		"SHIPELLE_SERVER_BACKEND_ADDR": "127.0.0.1:0", "SHIPELLE_SERVER_DIST": dist, "SHIPELLE_SERVER_DATA_APP": "trylimit-out",
	}
	for _, name := range i.without {
		delete(vars, name)
	}
	cfg, err := server.ConfigFromEnv(func(k string) string { return vars[k] })
	if err != nil {
		t.Fatal(err)
	}
	cfg.RefreshGap = time.Millisecond
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	hc := &http.Client{Timeout: 30 * time.Second}
	vault := server.Vault{URL: cfg.VaultURL, Tokens: fixedScope(server.VaultScope), HTTP: hc}
	authn := server.NewAuthenticator(cfg, hc)
	ui, err := server.LoadUI(ctx, cfg, vault, hc, authn)
	if err != nil {
		t.Fatal(err)
	}
	registry := server.Registry{Server: cfg.Registry, DataURL: cfg.RegistryURL, HTTP: hc, Shared: cfg.SharedImages, Every: time.Millisecond}
	log := slog.New(slog.DiscardHandler)
	if testing.Verbose() {
		log = slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelError}))
	}
	s := &server.Server{
		Env: cfg.Env, PublicURL: cfg.PublicURL, People: cfg.People, Admins: []string{"admin@example.com"}, Auth: authn, Vault: vault,
		ARM:  arm.Client{BaseURL: cfg.ARMURL, Scope: server.Scope(cfg), Tokens: fixedScope(server.ARMScope), HTTP: hc},
		Logs: loganalytics.Client{BaseURL: cfg.LogsURL, Tokens: fixedScope(server.LogsScope), HTTP: hc}, Self: cfg.Self, Version: "v9.9.9", Dist: cfg.Dist,
		Registry: registry, Images: server.ImageCheck{HTTP: hc, URL: registry.URLOf, Tokens: func(string) auth.TokenSource { return fixedScope(server.RegistryScope) }},
		TokenCache: server.NewTokenCache(), AppIdentities: cfg.AppIdentityMap(), Sandboxes: server.NewSandboxes(cfg, fixedScope(sandboxes.TokenScope), hc), Log: log,
		Login: server.LoginCheck{HTTP: hc}, SignIn: server.SignIn{Issuer: cfg.ClerkIssuer, ClientID: cfg.ClerkCLIClientID},
		Domains: server.Domains{CertificateID: cfg.WildcardCert, Domain: cfg.AppDomain},
		Postgres: server.Postgres{Server: cfg.PostgresServer, Admin: cfg.PostgresAdmin, PeopleDomain: cfg.Domain, Tokens: fixedScope(server.PostgresScope),
			Open: func(string, string, auth.TokenSource) server.DBAdmin { return standAdmin{i.azure} }},
		DBConnect:     server.DBConnect{SignIn: server.DeviceSignIn{ClientID: "db-client", TenantID: cfg.EntraTenantID, LoginURL: cfg.EntraLoginURL, HTTP: hc}, Dial: server.DialPostgres},
		Data:          server.NewDataService(cfg, &http.Client{Transport: standNetwork{s: i.azure}}),
		Storage:       server.Storage{Account: cfg.StorageAccount, HTTP: hc},
		Redis:         server.Redis{URL: cfg.RedisURL, PasswordName: cfg.RedisPasswordName, Open: func(string, string) (server.RedisAdmin, error) { return standRedis{}, nil }},
		ServiceTokens: func(scope string) auth.TokenSource { return fixedScope(scope) },
		Entra:         server.Entra{ClientID: cfg.EntraClientID, TenantID: cfg.EntraTenantID, SecretName: cfg.EntraSecret, Graph: server.Graph{URL: cfg.GraphURL, Tokens: fixedScope(server.GraphScope), HTTP: hc}},
	}
	backend, err := s.StartBackend(ctx, cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(backend.Close)
	ui.Front.Backend, ui.Front.Log = backend.Client, log
	s.UI = ui
	return s.Handler()
}

func (i *install) save(folder, email string) {
	i.t.Helper()
	resp, err := http.Get(i.fake + "/token?email=" + email)
	if err != nil {
		i.t.Fatal(err)
	}
	defer resp.Body.Close()
	var out struct {
		Token   string `json:"access_token"`
		Expires int64  `json:"expires_on"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		i.t.Fatal(err)
	}
	c := auth.Credentials{AccessToken: out.Token, RefreshToken: "rt_unused", Email: email, Expires: out.Expires, Issuer: "http://fakeazure:8090/clerk", ClientID: "shipelle_cli_e2e"}
	if err := auth.SaveCredentials(auth.CredentialsPath(filepath.Join(i.dir, folder)), i.server.URL, c); err != nil {
		i.t.Fatal(err)
	}
}

var signInLink = regexp.MustCompile(`href="([^"]+)">Continue as dev@example.com`)

func (i *install) signIn() string {
	i.t.Helper()
	jar, _ := cookiejar.New(nil)
	c := &http.Client{Jar: jar}
	resp, err := c.Get(i.server.URL + "/login")
	if err != nil {
		i.t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	link := signInLink.FindSubmatch(b)
	if link == nil {
		i.t.Fatalf("no sign-in link: %s", b)
	}
	if resp, err = c.Get(strings.ReplaceAll(string(link[1]), "&amp;", "&")); err != nil {
		i.t.Fatal(err)
	}
	resp.Body.Close()
	for _, k := range jar.Cookies(resp.Request.URL) {
		if k.Name == sessionCookie {
			return k.Value
		}
	}
	i.t.Fatalf("no session: %s", resp.Status)
	return ""
}

func (i *install) journal() string { return filepath.Join(i.dir, "record.json") }

func (i *install) args(more ...string) []string {
	return append([]string{"--server", i.server.URL, "--admin", filepath.Join(i.dir, "admin"), "--person", filepath.Join(i.dir, "person"), "--record", i.journal(), "--design", "../../" + designFile}, more...)
}

func (i *install) run(ctx context.Context, more ...string) (int, string) {
	i.t.Helper()
	var out lockedBuffer
	env := map[string]string{agentVar: agentCredential, sessionVar: i.session}
	code := run(ctx, i.args(more...), func(k string) string { return env[k] }, &out, hooks{
		http:        &http.Client{Timeout: time.Minute, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }},
		az:          func(context.Context, ...string) (string, error) { return i.az, nil },
		probe:       func(context.Context) ([]byte, error) { return []byte("probe"), nil },
		armURL:      "http://fakeazure:8090/arm",
		registryURL: "http://fakeazure:8090/acr",
		pace:        0.0005,
	})
	i.proof += out.String()
	return code, out.String()
}

type lockedBuffer struct {
	mu sync.Mutex
	b  strings.Builder
}

func (l *lockedBuffer) Write(b []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(b)
}

func (l *lockedBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

func serveTCP(t *testing.T, serve func(net.Conn)) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				serve(c)
			}()
		}
	}()
	return l.Addr().String()
}

func standKeys(t *testing.T) string {
	return serveTCP(t, func(c net.Conn) {
		in, user := bufio.NewReader(c), ""
		for {
			var n int
			line, err := in.ReadString('\n')
			if err != nil {
				return
			}
			_, _ = fmt.Sscanf(line, "*%d", &n)
			args := make([]string, n)
			for i := range args {
				_, _ = in.ReadString('\n')
				text, _ := in.ReadString('\n')
				args[i] = strings.TrimSpace(text)
			}
			answer := "+OK\r\n"
			switch strings.ToLower(args[0]) {
			case "hello":
				answer = "-ERR unknown command\r\n"
			case "auth":
				user = args[1]
			case "get":
				answer = "$-1\r\n"
				if !strings.HasPrefix(user, strings.Split(args[1], ":")[0]) {
					answer = "-NOPERM no permissions to access a key\r\n"
				}
			case "del":
				answer = ":1\r\n"
			}
			_, _ = io.WriteString(c, answer)
		}
	})
}

func standDatabase(t *testing.T) string {
	return serveTCP(t, func(c net.Conn) {
		b := pgproto3.NewBackend(c, c)
		if _, err := b.ReceiveStartupMessage(); err != nil {
			return
		}
		b.Send(&pgproto3.AuthenticationCleartextPassword{})
		_ = b.Flush()
		if _, err := b.Receive(); err != nil {
			return
		}
		b.Send(&pgproto3.AuthenticationOk{})
		b.Send(&pgproto3.ReadyForQuery{TxStatus: 'I'})
		_ = b.Flush()
		count := &pgproto3.RowDescription{Fields: []pgproto3.FieldDescription{{Name: []byte("count"), DataTypeOID: 20, DataTypeSize: 8, TypeModifier: -1}}}
		for {
			m, err := b.Receive()
			if err != nil {
				return
			}
			switch m := m.(type) {
			case *pgproto3.Parse:
				b.Send(&pgproto3.ParseComplete{})
			case *pgproto3.Describe:
				if m.ObjectType == 'S' {
					b.Send(&pgproto3.ParameterDescription{})
				}
				b.Send(count)
			case *pgproto3.Bind:
				b.Send(&pgproto3.BindComplete{})
			case *pgproto3.Execute:
				b.Send(&pgproto3.DataRow{Values: [][]byte{{0, 0, 0, 0, 0, 0, 0, 7}}})
				b.Send(&pgproto3.CommandComplete{CommandTag: []byte("SELECT 1")})
			case *pgproto3.Sync:
				b.Send(&pgproto3.ReadyForQuery{TxStatus: 'I'})
			case *pgproto3.Terminate:
				return
			}
			_ = b.Flush()
		}
	})
}
