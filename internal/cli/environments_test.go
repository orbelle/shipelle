package cli

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/orbelle/shipelle/internal/auth"
	"github.com/orbelle/shipelle/internal/clerkfake"
)

type namedServer struct {
	*httptest.Server
	clerk  *clerkfake.Server
	mu     sync.Mutex
	name   string
	calls  []string
	tokens map[string]bool
	bodies []string
	noAuth bool
}

func newNamedServer(t *testing.T, name string) *namedServer {
	s := &namedServer{name: name, clerk: newClerk(t), tokens: map[string]bool{}}
	s.Server = httptest.NewServer(http.HandlerFunc(s.serve))
	t.Cleanup(s.Close)
	return s
}

func (s *namedServer) serve(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	b, _ := io.ReadAll(r.Body)
	s.calls = append(s.calls, r.Method+" "+r.URL.Path)
	s.bodies = append(s.bodies, string(b))
	if tok := r.Header.Get("Authorization"); tok != "" {
		s.tokens[strings.TrimPrefix(tok, "Bearer ")] = true
	}
	answer := map[string]any{"env": s.name}
	switch r.Method + " " + r.URL.Path {
	case "GET /healthz":
		answer["status"] = "ok"
	case "GET /v1/auth/config":
		if s.noAuth {
			w.WriteHeader(http.StatusServiceUnavailable)
		}
		answer = map[string]any{"issuer": s.clerk.Issuer(), "clientId": s.clerk.ClientID}
	case "GET /v1/env":
		answer["account"] = "dev@example.com"
	case "GET /v1/apps":
		answer["apps"] = []any{}
	case "PUT /v1/apps/web/secrets/key":
		w.WriteHeader(http.StatusNoContent)
		return
	case "POST /v1/apps/web/deploy":
		answer["image"], answer["revision"] = "reg/web:v1", "web--d1"
	case "POST /v1/apps/web/secrets/sync":
		var body struct {
			Names []string `json:"names"`
		}
		_ = json.Unmarshal(b, &body)
		answer["names"], answer["mount"] = body.Names, "/mnt/secrets"
	}
	_ = json.NewEncoder(w).Encode(answer)
}

func (s *namedServer) breakSignIn() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.noAuth = true
}

func (s *namedServer) rename(name string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.name = name
}

func (s *namedServer) seen() (calls, tokens, bodies []string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for tok := range s.tokens {
		tokens = append(tokens, tok)
	}
	return slices.Clone(s.calls), tokens, slices.Clone(s.bodies)
}

func (s *namedServer) reset() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls, s.bodies, s.tokens = nil, nil, map[string]bool{}
}

type machine struct {
	t    *testing.T
	base string
	vars map[string]string
}

func newMachine(t *testing.T) *machine {
	return &machine{t: t, base: t.TempDir(), vars: map[string]string{}}
}

func (m *machine) path(name string) string {
	return filepath.Join(auth.ConfigDir(m.base), name)
}

func (m *machine) run(stdin string, args ...string) (int, string, string) {
	d := deps{
		stdin:     strings.NewReader(stdin),
		getenv:    func(k string) string { return m.vars[k] },
		configDir: func() (string, error) { return m.base, nil },
		wait:      func(context.Context, time.Duration) bool { return true },
	}
	return runCLI(d, args...)
}

func (m *machine) ok(args ...string) string {
	m.t.Helper()
	code, out, errOut := m.run("", args...)
	if code != 0 {
		m.t.Fatalf("shipelle %v: %d %q %q", args, code, out, errOut)
	}
	return out
}

func (m *machine) fails(code int, want string, args ...string) {
	m.t.Helper()
	got, out, errOut := m.run("s3cret-value", args...)
	if got != code || !strings.Contains(errOut, want) {
		m.t.Fatalf("shipelle %v: %d %q %q, want %d with %q", args, got, out, errOut, code, want)
	}
	if strings.Contains(out+errOut, "s3cret-value") {
		m.t.Fatalf("shipelle %v printed the secret", args)
	}
}

func (m *machine) write(name, text string) {
	m.t.Helper()
	writeFile(m.t, m.path(name), text)
}

func (m *machine) read(name string) string {
	b, err := os.ReadFile(m.path(name))
	if err != nil {
		return ""
	}
	return string(b)
}

func (m *machine) config() (c struct {
	Default      string `json:"default"`
	Environments map[string]struct {
		Server string `json:"server"`
	} `json:"environments"`
	Note map[string]any `json:"note"`
}) {
	m.t.Helper()
	if err := json.Unmarshal([]byte(m.read("config.json")), &c); err != nil {
		m.t.Fatal(err)
	}
	return c
}

func signIn(s *namedServer, valid time.Duration, id int) auth.Credentials {
	s.clerk.SetRefreshToken("refresh-" + s.name)
	return auth.Credentials{AccessToken: s.clerk.Token(clerkfake.Email, time.Now().Add(valid), id), RefreshToken: "refresh-" + s.name, Email: clerkfake.Email, Issuer: s.clerk.Issuer(), ClientID: s.clerk.ClientID}
}

func onlyToken(t *testing.T, s *namedServer, want string) {
	t.Helper()
	_, tokens, _ := s.seen()
	if len(tokens) != 1 || tokens[0] != want {
		t.Fatalf("server %s saw %d tokens, want only its own", s.name, len(tokens))
	}
}

func noToken(t *testing.T, s *namedServer) {
	t.Helper()
	if _, tokens, bodies := s.seen(); len(tokens) != 0 || strings.Contains(strings.Join(bodies, ""), "s3cret-value") {
		t.Fatalf("server %s was sent a sign-in or a secret", s.name)
	}
}

func TestEnvAddListUseRemove(t *testing.T) {
	alpha, beta := newNamedServer(t, "alpha"), newNamedServer(t, "beta")
	m := newMachine(t)
	if out := m.ok("env", "list"); !strings.Contains(out, "no environments: shipelle env add") {
		t.Fatalf("empty list %q", out)
	}
	if out := m.ok("env", "list", "--json"); !strings.Contains(out, `"environments": []`) {
		t.Fatalf("empty list %q", out)
	}
	if out := m.ok("env", "add", alpha.URL+"/"); !strings.Contains(out, "added environment alpha ("+alpha.URL+"), the default\nnext: shipelle login\n") {
		t.Fatalf("first add %q", out)
	}
	var added struct {
		Name, Server   string
		Default, Added bool
	}
	if err := json.Unmarshal([]byte(m.ok("env", "add", beta.URL, "--json")), &added); err != nil || added.Name != "beta" || added.Server != beta.URL || added.Default || !added.Added {
		t.Fatalf("second add %+v %v", added, err)
	}
	if err := json.Unmarshal([]byte(m.ok("env", "add", beta.URL, "--json")), &added); err != nil || added.Added {
		t.Fatalf("repeated add %+v %v", added, err)
	}
	var list struct {
		Default      string
		Environments []envEntry
	}
	read := func() {
		t.Helper()
		list.Environments = nil
		if err := json.Unmarshal([]byte(m.ok("env", "list", "--json")), &list); err != nil {
			t.Fatal(err)
		}
	}
	read()
	if list.Default != "alpha" || !slices.Equal(list.Environments, []envEntry{{Name: "alpha", Server: alpha.URL, Default: true}, {Name: "beta", Server: beta.URL}}) {
		t.Fatalf("list %+v", list)
	}
	if out := m.ok("env", "use", "beta", "--json"); !strings.Contains(out, `"changed": true`) {
		t.Fatalf("use %q", out)
	}
	if read(); list.Default != "beta" {
		t.Fatalf("list %+v", list)
	}
	m.fails(2, "the known ones are alpha, beta", "env", "use", "gamma")
	m.fails(2, "the known ones are alpha, beta", "env", "remove", "gamma")

	other := newNamedServer(t, "beta")
	m.fails(1, "environment beta is already recorded at "+beta.URL, "env", "add", other.URL)
	alpha.rename("renamed")
	m.fails(1, "is recorded as alpha but now says it is renamed", "env", "add", alpha.URL)
	alpha.rename("alpha")

	if out := m.ok("env", "remove", "beta"); !strings.Contains(out, "removed environment beta\nthere is no default environment now: shipelle env use <name> (alpha)") {
		t.Fatalf("remove %q", out)
	}
	m.fails(1, "no default environment: give --env (alpha)", "apps")
	if out := m.ok("env", "remove", "alpha", "--json"); !strings.Contains(out, `"removed": true`) {
		t.Fatalf("remove %q", out)
	}
	m.fails(1, "no shipelle server is configured", "apps")
	for _, args := range [][]string{{"env", "add"}, {"env", "add", "a", "b"}, {"env", "list", "x"}, {"env", "use"}, {"env", "remove"}} {
		m.fails(2, "usage: shipelle env "+args[1], args...)
	}
	for _, bad := range []string{"alpha", "ftp://x", "https://user:s3cret-value@x.example", "https://x.example/?token=s3cret-value"} {
		m.fails(1, "a shipelle server is an http(s) URL", "env", "add", bad)
	}
	web := httptest.NewServer(http.NotFoundHandler())
	t.Cleanup(web.Close)
	m.fails(1, "which environment it is", "env", "add", web.URL)
}

func TestConcurrentEnvAddsKeepEveryEnvironment(t *testing.T) {
	m := newMachine(t)
	names := []string{"a", "b", "c", "d"}
	servers := map[string]*namedServer{}
	for _, n := range names {
		servers[n] = newNamedServer(t, n)
	}
	var wg sync.WaitGroup
	for _, n := range names {
		wg.Go(func() {
			if code, _, errOut := m.run("", "env", "add", servers[n].URL); code != 0 {
				t.Errorf("add %s: %d %q", n, code, errOut)
			}
		})
	}
	wg.Wait()
	if c := m.config(); len(c.Environments) != len(names) || c.Default == "" {
		t.Fatalf("config %+v", c)
	}
}

func TestEnvFlagThenVariableThenDefault(t *testing.T) {
	alpha, beta := newNamedServer(t, "alpha"), newNamedServer(t, "beta")
	m := newMachine(t)
	m.ok("env", "add", alpha.URL)
	m.ok("env", "add", beta.URL)
	m.vars["SHIPELLE_TOKEN"] = "agent-token"
	envOf := func(args ...string) string {
		t.Helper()
		var v envView
		if err := json.Unmarshal([]byte(m.ok(append([]string{"env", "--json"}, args...)...)), &v); err != nil {
			t.Fatal(err)
		}
		return v.Env
	}
	if got := envOf(); got != "alpha" {
		t.Fatalf("default: %s", got)
	}
	if got := envOf("--env", "beta"); got != "beta" {
		t.Fatalf("--env beta: %s", got)
	}
	m.vars["SHIPELLE_ENV"] = "beta"
	if got := envOf(); got != "beta" {
		t.Fatalf("SHIPELLE_ENV: %s", got)
	}
	if got := envOf("--env", "alpha"); got != "alpha" {
		t.Fatalf("the flag does not win: %s", got)
	}
	m.vars["SHIPELLE_ENV"] = "typo"
	m.fails(2, `no environment "typo": the known ones are alpha, beta; shipelle env add`, "apps")
	alpha.reset()
	m.fails(2, "usage", "apps", "--env", "")
	if calls, _, _ := alpha.seen(); len(calls) != 0 {
		t.Fatalf("an empty --env fell back to the default: %v", calls)
	}
}

func TestUnknownEnvironmentFailsOnEveryCommandWithTheFlag(t *testing.T) {
	alpha := newNamedServer(t, "alpha")
	m := newMachine(t)
	m.ok("env", "add", alpha.URL)
	m.vars["SHIPELLE_TOKEN"] = "agent-token"
	alpha.reset()
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "deploy", "app.toml"), webToml)
	inDir(t, dir)
	args := map[string][]string{
		"login": {}, "logout": {}, "env": {}, "apps": {}, "apps create": {"web"}, "images prune": {"web", "--keep", "1"}, "auth docker": {}, "tokens create": {"web"}, "tokens list": {"web"}, "tokens revoke": {"web", "0123"},
		"status": {"web"}, "releases": {"-a", "web"}, "releases rollback": {"v1", "-a", "web"}, "logs": {"web"}, "runs": {"web"}, "db list": {}, "db create": {"orders"}, "db delete": {"orders", "--confirm", "orders"}, "db attach": {"orders", "-a", "web"}, "db detach": {"orders", "-a", "web"}, "db users": {"list", "orders"}, "db backup": {"list", "orders"}, "db connect": {"orders"},
		"storage create": {"-a", "web"}, "storage list": {}, "storage destroy": {"web", "--confirm", "web"}, "data list": {}, "data describe": {"users"}, "data attach": {"users", "-a", "web"}, "data detach": {"users", "-a", "web"},
		"services list": {}, "services describe": {"api"}, "attach": {"api", "-a", "web"}, "detach": {"api", "-a", "web"}, "proxy": {"api", "--as", "web"},
		"volumes create": {"data", "-a", "web"}, "volumes list": {"-a", "web"}, "volumes destroy": {"data", "-a", "web", "--confirm", "data"},
		"deploy": {"--tag", "v1"}, "scale": {"web", "--min", "0", "--max", "1"}, "restart": {"web"}, "stop": {"web"}, "start": {"web"}, "destroy": {"web", "--confirm", "web"}, "exec": {"web", "--", "true"},
		"certs add": {"www.example.com", "-a", "web"}, "certs remove": {"www.example.com", "-a", "web"},
		"redis attach": {"-a", "web"}, "redis detach": {"-a", "web"},
		"prove": {"web", "prod"}, "requests": {}, "proof-key": {}, "proof-key replace": {},
		"domains sync": {}, "release": {"v1.2.3"}, "check login": {}, "test": {},
		"secrets list": {"web"}, "secrets get": {"web", "KEY"}, "secrets set": {"web", "KEY"}, "secrets import": {"web"}, "secrets unset": {"web", "KEY"}, "secrets deploy": {"web"}, "secrets sync": {}, "secrets export": {"web", "--reveal"}, "secrets access": {"web"},
		"settings": {}, "init": {"--force"}, "config": {}, "update": {"--check"},
	}
	psql := t.TempDir()
	writeFile(t, filepath.Join(psql, "psql"), "#!/bin/sh\nexit 1\n")
	if err := os.Chmod(filepath.Join(psql, "psql"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", psql+string(os.PathListSeparator)+os.Getenv("PATH"))
	check := func(c commandInfo) {
		if !slices.ContainsFunc(c.Flags, func(f flagInfo) bool { return f.Name == "env" }) {
			return
		}
		rest, ok := args[c.Name]
		if !ok {
			t.Errorf("shipelle %s has --env and no case here", c.Name)
			return
		}
		line := append(strings.Fields(c.Name), rest...)
		at := len(line)
		if i := slices.Index(line, "--"); i >= 0 {
			at = i
		}
		line = slices.Insert(line, at, "--env", "nope")
		code, _, errOut := m.run("KEY=s3cret-value", line...)
		if code != 2 || !strings.Contains(errOut, `no environment "nope": the known ones are alpha; shipelle env add`) {
			t.Errorf("shipelle %v: %d %q", line, code, errOut)
		}
	}
	for _, c := range describe() {
		if len(c.Subcommands) == 0 || c.Name == "apps" || c.Name == "releases" || c.Name == "env" {
			check(c)
		}
		for _, s := range c.Subcommands {
			check(s)
		}
	}
	if calls, _, _ := alpha.seen(); len(calls) != 0 {
		t.Fatalf("an unknown environment reached a server: %v", calls)
	}
}

func TestServerNamedDifferentlyIsSentNothing(t *testing.T) {
	alpha := newNamedServer(t, "alpha")
	m := newMachine(t)
	m.ok("env", "add", alpha.URL)
	m.ok("login")
	alpha.rename("production")
	alpha.reset()
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "deploy", "app.toml"), webToml)
	for _, args := range [][]string{
		{"apps"}, {"env", "--env", "alpha"}, {"login"}, {"update", "--check"},
		{"secrets", "set", "web", "KEY", "--env", "alpha"}, {"deploy", "--dir", dir, "--tag", "v1"}, {"secrets", "sync", "--dir", dir}, {"exec", "web", "--", "true"},
	} {
		m.fails(1, `says it is environment "production", not "alpha"`, args...)
	}
	noToken(t, alpha)
	m.vars["SHIPELLE_SERVER_URL"], m.vars["SHIPELLE_API_TOKEN"] = alpha.URL, "s3cret-value"
	m.fails(1, "from SHIPELLE_SERVER_URL, says it is environment \"production\", not \"alpha\"", "apps", "--env", "alpha")
	noToken(t, alpha)
	m.ok("apps", "--env", "production")
}

func TestTwoEnvironmentsSignedInEachServerSeesOnlyItsOwnToken(t *testing.T) {
	alpha, beta := newNamedServer(t, "alpha"), newNamedServer(t, "beta")
	m := newMachine(t)
	m.ok("env", "add", alpha.URL)
	m.ok("env", "add", beta.URL)
	if out := m.ok("login"); !strings.Contains(out, "Signed in to alpha as dev@example.com") {
		t.Fatalf("login %q", out)
	}
	m.fails(1, "not signed in: run `shipelle login --env beta`", "apps", "--env", "beta")
	noToken(t, beta)
	m.ok("login", "--env", "beta")
	for _, args := range [][]string{{"env"}, {"apps"}, {"secrets", "list", "web"}} {
		m.ok(args...)
		m.ok(append(args, "--env", "beta")...)
	}
	first := map[*namedServer]string{alpha: alpha.clerk.Issued[0], beta: beta.clerk.Issued[0]}
	onlyToken(t, alpha, first[alpha])
	onlyToken(t, beta, first[beta])
	if first[alpha] == first[beta] {
		t.Fatal("the two sign-ins are the same")
	}
	if out := m.ok("env", "list"); strings.Count(out, "dev@example.com") != 2 {
		t.Fatalf("list %q", out)
	}
	for _, secret := range []string{first[alpha], first[beta], alpha.clerk.RefreshToken(), beta.clerk.RefreshToken()} {
		if strings.Contains(m.ok("env", "list", "--json"), secret) {
			t.Fatal("env list printed a token")
		}
	}

	m.ok("logout", "--env", "beta")
	if got := beta.clerk.RevokedTokens(); len(got) != 1 || len(alpha.clerk.RevokedTokens()) != 0 {
		t.Fatalf("revoked %d at beta", len(got))
	}
	m.fails(1, "not signed in", "apps", "--env", "beta")
	m.ok("apps")
	m.ok("env", "remove", "alpha")
	if len(alpha.clerk.RevokedTokens()) != 1 || m.read("credentials.json") != "" {
		t.Fatal("env remove left the sign-in behind")
	}
}

func TestParallelRefreshesKeepBothSignIns(t *testing.T) {
	alpha, beta := newNamedServer(t, "alpha"), newNamedServer(t, "beta")
	m := newMachine(t)
	m.ok("env", "add", alpha.URL)
	m.ok("env", "add", beta.URL)
	for _, s := range []*namedServer{alpha, beta} {
		if err := auth.SaveCredentials(m.path("credentials.json"), s.URL, signIn(s, -time.Minute, 7)); err != nil {
			t.Fatal(err)
		}
	}
	var wg sync.WaitGroup
	for _, name := range []string{"alpha", "beta"} {
		wg.Go(func() {
			if code, _, errOut := m.run("", "apps", "--env", name); code != 0 {
				t.Errorf("%s: %d %q", name, code, errOut)
			}
		})
	}
	wg.Wait()
	for _, s := range []*namedServer{alpha, beta} {
		onlyToken(t, s, s.clerk.Issued[0])
		c, err := auth.LoadCredentials(m.path("credentials.json"), s.URL)
		if err != nil || c.RefreshToken != s.clerk.RefreshToken() {
			t.Fatalf("%s lost its refreshed sign-in: %v", s.name, err)
		}
	}
}

func TestPipelineNeedsNoConfigFile(t *testing.T) {
	alpha := newNamedServer(t, "alpha")
	m := newMachine(t)
	m.vars["SHIPELLE_SERVER_URL"], m.vars["SHIPELLE_API_TOKEN"] = alpha.URL+"/", "pipeline-token"
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "deploy", "app.toml"), webToml)
	if out := m.ok("deploy", "--dir", dir, "--image", "web:v1", "--no-wait", "--json"); !strings.Contains(out, `"env": "alpha"`) {
		t.Fatalf("deploy %q", out)
	}
	onlyToken(t, alpha, "pipeline-token")
	if entries, _ := os.ReadDir(m.base); len(entries) != 0 {
		t.Fatalf("a pipeline wrote %v", entries)
	}
}

const perEnvToml = webToml + `
[scale]
min = 0
max = 1

[env.beta]
secrets = ["beta-only"]

[env.beta.scale]
max = 7

[env.pre-prod.scale]
max = 9
`

func TestAppTomlIsReadForTheChosenEnvironment(t *testing.T) {
	alpha, beta := newNamedServer(t, "alpha"), newNamedServer(t, "beta")
	m := newMachine(t)
	m.ok("env", "add", alpha.URL)
	m.ok("env", "add", beta.URL)
	m.vars["SHIPELLE_TOKEN"] = "agent-token"
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "deploy", "app.toml"), perEnvToml)
	if out := m.ok("config", "--dir", dir); !strings.Contains(out, "env       alpha\n") || !strings.Contains(out, "scale     0-1\n") {
		t.Fatalf("config %q", out)
	}
	if out := m.ok("config", "--dir", dir, "--env", "beta"); !strings.Contains(out, "env       beta\n") || !strings.Contains(out, "scale     0-7\n") || !strings.Contains(out, "secrets   beta-only\n") {
		t.Fatalf("config --env beta %q", out)
	}
	if out := newMachine(t).ok("config", "--dir", dir, "--env", "pre-prod"); !strings.Contains(out, "scale     0-9\n") {
		t.Fatalf("config --env pre-prod with no config file %q", out)
	}
	if out := m.ok("secrets", "sync", "--dir", dir); !strings.Contains(out, "synced existing") {
		t.Fatalf("sync %q", out)
	}
	if out := m.ok("secrets", "sync", "--dir", dir, "--env", "beta"); !strings.Contains(out, "synced beta-only") || strings.Contains(out, "existing") {
		t.Fatalf("sync --env beta %q", out)
	}
	if out := m.ok("deploy", "--dir", dir, "--tag", "v1", "--no-wait", "--env", "beta"); !strings.Contains(out, "in env beta") {
		t.Fatalf("deploy %q", out)
	}
	m.ok("deploy", "--dir", dir, "--tag", "v1", "--no-wait")
	writeFile(t, filepath.Join(dir, "deploy", "app.toml"), perEnvToml+"\n[env.beta.tags]\nhealth = \"x\"\n")
	m.fails(1, "tags: health", "deploy", "--dir", dir, "--tag", "v1", "--no-wait", "--env", "beta")
	m.ok("deploy", "--dir", dir, "--tag", "v1", "--no-wait")

	repo := t.TempDir()
	writeFile(t, filepath.Join(repo, "Dockerfile"), goodDockerfile)
	for env, args := range map[string][]string{"alpha": nil, "beta": {"--env", "beta"}} {
		m.ok(append([]string{"init", "--dir", repo, "--name", "web", "--force"}, args...)...)
		if b, _ := os.ReadFile(filepath.Join(repo, "deploy", "app.toml")); !strings.Contains(string(b), "[env."+env+"]\n") {
			t.Fatalf("init for %s wrote %q", env, b)
		}
	}
}

func TestDestroyPromptNamesTheChosenEnvironment(t *testing.T) {
	alpha := newNamedServer(t, "alpha")
	m := newMachine(t)
	m.ok("env", "add", alpha.URL)
	d := deps{
		stdin:         strings.NewReader("no\n"),
		getenv:        func(k string) string { return map[string]string{"SHIPELLE_TOKEN": "agent-token"}[k] },
		configDir:     func() (string, error) { return m.base, nil },
		stdinTerminal: func() bool { return true },
	}
	if code, _, errOut := runCLI(d, "destroy", "web"); code != 2 || !strings.Contains(errOut, "Destroy web in env alpha?") || !strings.Contains(errOut, "nothing destroyed") {
		t.Fatalf("destroy: %d %q", code, errOut)
	}
	noToken(t, alpha)
}

func (m *machine) keep(s *namedServer, c auth.Credentials) {
	m.t.Helper()
	if err := auth.SaveCredentials(m.path("credentials.json"), s.URL, c); err != nil {
		m.t.Fatal(err)
	}
}

func TestAServerWithNoSignInOfItsOwnIsNeverSentOne(t *testing.T) {
	for _, named := range []bool{true, false} {
		alpha, beta := newNamedServer(t, "alpha"), newNamedServer(t, "beta")
		m := newMachine(t)
		m.ok("env", "add", alpha.URL)
		m.ok("env", "add", beta.URL)
		c := signIn(alpha, time.Hour, 5)
		if named {
			m.keep(alpha, c)
		} else {
			c.Issuer, c.ClientID = "", ""
			b, err := json.Marshal(c)
			if err != nil {
				t.Fatal(err)
			}
			m.write("credentials.json", string(b))
			m.write("config.json", `{"server":"`+beta.URL+`","default":"alpha","environments":{"alpha":{"server":"`+alpha.URL+`"},"beta":{"server":"`+beta.URL+`"}}}`)
			m.vars["SHIPELLE_CLERK_ISSUER"], m.vars["SHIPELLE_CLERK_CLIENT_ID"] = alpha.clerk.Issuer(), alpha.clerk.ClientID
		}
		before := m.read("credentials.json")
		alpha.breakSignIn()
		beta.breakSignIn()
		for _, args := range [][]string{{"env"}, {"apps"}, {"secrets", "list", "web"}, {"secrets", "set", "web", "KEY"}} {
			m.fails(1, "not signed in", append(args, "--env", "beta")...)
		}
		if out := m.ok("logout", "--env", "beta"); !strings.Contains(out, "Already signed out") {
			t.Fatalf("logout %q", out)
		}
		m.vars["SHIPELLE_SERVER_URL"] = beta.URL
		m.fails(1, "not signed in", "apps")
		if out := m.ok("logout"); !strings.Contains(out, "Already signed out") {
			t.Fatalf("logout %q", out)
		}
		delete(m.vars, "SHIPELLE_SERVER_URL")
		noToken(t, beta)
		m.ok("env", "remove", "beta")
		if m.read("credentials.json") != before || len(alpha.clerk.RevokedTokens()) != 0 {
			t.Fatal("alpha's sign-in was changed or revoked")
		}
		if named {
			m.ok("apps")
			onlyToken(t, alpha, c.AccessToken)
		}
	}
}

func TestSeveralRequestsWithAnExpiredAccessToken(t *testing.T) {
	alpha := newNamedServer(t, "alpha")
	m := newMachine(t)
	m.ok("env", "add", alpha.URL)
	m.keep(alpha, signIn(alpha, -time.Minute, 3))
	alpha.reset()
	if code, _, errOut := m.run("s3cret-value", "secrets", "set", "web", "KEY", "--operator-only"); code != 0 {
		t.Fatalf("secrets set: %d %q", code, errOut)
	}
	calls, _, _ := alpha.seen()
	if n := len(slices.DeleteFunc(calls, func(c string) bool { return c == "GET /healthz" })); n < 3 {
		t.Fatalf("the command made %d requests: %v", n, calls)
	}
	if len(alpha.clerk.Issued) != 1 {
		t.Fatalf("the sign-in was refreshed %d times", len(alpha.clerk.Issued))
	}
	onlyToken(t, alpha, alpha.clerk.Issued[0])
}

func TestLogoutChecksTheServersNameFirst(t *testing.T) {
	alpha, beta := newNamedServer(t, "alpha"), newNamedServer(t, "beta")
	m := newMachine(t)
	m.ok("env", "add", alpha.URL)
	m.ok("env", "add", beta.URL)
	m.keep(alpha, signIn(alpha, time.Hour, 1))
	m.keep(beta, signIn(beta, time.Hour, 2))
	before := m.read("credentials.json")
	untouched := func() {
		t.Helper()
		if m.read("credentials.json") != before || len(alpha.clerk.RevokedTokens())+len(beta.clerk.RevokedTokens()) != 0 {
			t.Fatal("a refused logout changed or revoked a sign-in")
		}
	}
	m.vars["SHIPELLE_SERVER_URL"] = alpha.URL
	m.fails(1, `says it is environment "alpha", not "beta"`, "logout", "--env", "beta")
	m.vars["SHIPELLE_ENV"] = "beta"
	m.fails(1, `says it is environment "alpha", not "beta"`, "logout")
	untouched()
	delete(m.vars, "SHIPELLE_ENV")
	delete(m.vars, "SHIPELLE_SERVER_URL")
	beta.rename("other")
	m.fails(1, `says it is environment "other", not "beta"`, "logout", "--env", "beta")
	untouched()
	beta.rename("beta")

	alpha.Close()
	m.vars["SHIPELLE_SERVER_URL"] = alpha.URL
	m.fails(1, "which environment it is", "logout", "--env", "beta")
	untouched()
	delete(m.vars, "SHIPELLE_SERVER_URL")
	if out := m.ok("logout", "--env", "alpha"); !strings.Contains(out, "Signed out of alpha") {
		t.Fatalf("logout %q", out)
	}
	if len(alpha.clerk.RevokedTokens()) != 1 || len(beta.clerk.RevokedTokens()) != 0 {
		t.Fatal("logout of an unreachable recorded environment did not revoke its sign-in alone")
	}
	if _, err := auth.LoadCredentials(m.path("credentials.json"), beta.URL); err != nil {
		t.Fatalf("beta's sign-in is gone: %v", err)
	}
	m.vars["SHIPELLE_SERVER_URL"] = beta.URL
	if out := m.ok("logout", "--env", "beta"); !strings.Contains(out, "Signed out of beta") {
		t.Fatalf("logout %q", out)
	}
}
