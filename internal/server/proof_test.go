package server

import (
	"bytes"
	"crypto/ed25519"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"github.com/orbelle/shipelle/internal/azfake"
)

const (
	provenDigest = "sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	otherDigest  = "sha256:bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	forProd      = `{"for":"prod"}`
	provePath    = "/v1/apps/hello/proof"
	keyPath      = "/v1/proof-key"
	replacePath  = "/v1/proof-key/replace"
)

func serves(az *azfake.Server, running, traffic, health, state, image string) {
	az.ARM[appsPath+"hello"] = `{"name":"hello","tags":{"ManagedBy":"shipelle"},"properties":{"latestRevisionName":"hello--r2","latestReadyRevisionName":"hello--r2","runningStatus":"` + running + `","configuration":{"ingress":{"traffic":` + traffic + `}}}}`
	for _, r := range []string{"hello--r1", "hello--r2"} {
		az.ARM[appsPath+"hello/revisions/"+r] = `{"name":"` + r + `","properties":{"active":true,"healthState":"` + health + `","runningState":"` + state + `","template":{"containers":[{"name":"hello","image":"` + image + `"}]}}}`
	}
}

const (
	allOnLatest = `[{"latestRevision":true,"weight":100}]`
	provenImage = "exampleregistry.azurecr.io/apps/hello:v1@" + provenDigest
)

func proofAPI(t *testing.T) *tokenEnv {
	e := newTokenAPI(t)
	e.s.Admins = []string{"admin@example.com"}
	e.s.waits = copyOf(normalWaits)
	e.s.waits.proofSettle = time.Millisecond
	serves(e.az, "Running", allOnLatest, "Healthy", "Running", provenImage)
	return e
}

func (e *tokenEnv) publicKey(t *testing.T, method, path string) string {
	t.Helper()
	code, body := e.call(t, method, path, e.admin(), "")
	key, _ := decode(t, body)["publicKey"].(string)
	if code != 200 || key == "" {
		t.Fatalf("%s %s: %d %s", method, path, code, body)
	}
	return key
}

func verified(t *testing.T, public, proof string, now time.Time) (*jwt.Token, jwt.MapClaims, error) {
	t.Helper()
	der, err := base64.StdEncoding.DecodeString(public)
	if err != nil {
		t.Fatal(err)
	}
	key, err := x509.ParsePKIXPublicKey(der)
	if err != nil {
		t.Fatal(err)
	}
	c := jwt.MapClaims{}
	tok, err := jwt.NewParser(jwt.WithValidMethods([]string{"EdDSA"}), jwt.WithTimeFunc(func() time.Time { return now })).ParseWithClaims(proof, c, func(*jwt.Token) (any, error) { return key.(ed25519.PublicKey), nil })
	return tok, c, err
}

func TestAProofNamesWhatTheTableOfTheSpecNames(t *testing.T) {
	t.Parallel()
	e := proofAPI(t)
	_, token := e.tokenOf(t, e.person(), "hello", ScopeDeploy)
	for who, cred := range map[string]string{"dev@example.com": e.person(), "token:": token} {
		code, body := e.call(t, "POST", provePath, cred, `{"for":"prod","digest":"`+provenDigest+`"}`)
		if code != 200 {
			t.Fatalf("%s: %d %s", who, code, body)
		}
		answer := decode(t, body)
		proof, _ := answer["proof"].(string)
		public := e.publicKey(t, "GET", keyPath)
		tok, c, err := verified(t, public, proof, e.now.Add(24*time.Hour-time.Second))
		if err != nil {
			t.Fatalf("%s: %v", who, err)
		}
		got, _ := json.Marshal(c)
		made := e.now.Truncate(time.Second)
		want, _ := json.Marshal(map[string]any{"iss": "dev", "aud": []string{"prod"}, "app": "hello", "digest": provenDigest, "revision": "hello--r2", "iat": made.Unix(), "exp": made.Add(24 * time.Hour).Unix()})
		if string(got) != string(want) || tok.Header["typ"] != proofType {
			t.Errorf("%s: %s %v, want %s", who, got, tok.Header, want)
		}
		if _, _, err := verified(t, public, proof, made.Add(24*time.Hour+time.Second)); err == nil {
			t.Error("a proof outlives 24 hours")
		}
		if answer["ends"] != made.Add(24*time.Hour).UTC().Format(time.RFC3339) {
			t.Errorf("ends %v", answer["ends"])
		}
		logs := e.logs.String()
		if !strings.Contains(logs, `"msg":"app.prove","caller":"`+who) || !strings.Contains(logs, `"app":"hello","digest":"`+provenDigest+`","revision":"hello--r2","for":"prod"`) || strings.Contains(logs, proof) {
			t.Errorf("log for %s:\n%s", who, logs)
		}
	}
	if len(e.az.Writes()) != 0 {
		t.Errorf("a proof wrote to Azure: %v", e.az.Writes())
	}
}

func TestOnlyWhoMayDeployGetsAProof(t *testing.T) {
	t.Parallel()
	e := proofAPI(t)
	_, secrets := e.tokenOf(t, e.person(), "hello", ScopeSecrets)
	_, other := e.tokenOf(t, e.person(), "other", ScopeDeploy)
	e.s.People = people(t, "dev@example.com=deployer, cat@example.com=reader, bob@example.com=deployer:hello, eve@example.com=deployer:web")
	for name, c := range map[string]struct {
		cred string
		want int
	}{
		"a deployer":                 {e.person(), 200},
		"a deployer inside a limit":  {e.is.person("bob@example.com"), 200},
		"a deployer outside a limit": {e.is.person("eve@example.com"), 403},
		"a reader":                   {e.is.person("cat@example.com"), 403},
		"a secrets token":            {secrets, 403},
		"the token of another app":   {other, 403},
	} {
		if code, body := e.call(t, "POST", provePath, c.cred, forProd); code != c.want {
			t.Errorf("%s: %d %s", name, code, body)
		}
	}
}

func TestAProofIsRefusedWithTheReason(t *testing.T) {
	t.Parallel()
	const divided = `[{"revisionName":"hello--r1","weight":90},{"latestRevision":true,"weight":10}]`
	const pinned = `[{"revisionName":"hello--r1","weight":100},{"revisionName":"hello--r2","weight":0}]`
	for name, c := range map[string]struct {
		running, traffic, health, state, image, body string
		code                                         int
		want                                         string
	}{
		"healthy":               {"Running", allOnLatest, "Healthy", "Running", provenImage, forProd, 200, `"revision":"hello--r2"`},
		"scaled to zero":        {"Running", allOnLatest, "Healthy", "ScaledToZero", provenImage, forProd, 200, provenDigest},
		"an earlier one serves": {"Running", pinned, "Healthy", "Running", provenImage, forProd, 200, `"revision":"hello--r1"`},
		"unhealthy":             {"Running", allOnLatest, "Unhealthy", "Running", provenImage, forProd, 409, "hello--r2 is not healthy (health Unhealthy"},
		"health not known":      {"Running", allOnLatest, "None", "Running", provenImage, forProd, 409, "is not healthy (health None"},
		"degraded":              {"Running", allOnLatest, "Healthy", "Degraded", provenImage, forProd, 409, "state Degraded"},
		"stopped":               {"Stopped", allOnLatest, "Healthy", "Running", provenImage, forProd, 409, "it is stopped"},
		"divided traffic":       {"Running", divided, "Healthy", "Running", provenImage, forProd, 409, "its traffic is divided between hello--r1 and hello--r2"},
		"another digest":        {"Running", allOnLatest, "Healthy", "Running", provenImage, `{"for":"prod","digest":"` + otherDigest + `"}`, 409, "runs " + provenDigest + ", not " + otherDigest},
		"a tag":                 {"Running", allOnLatest, "Healthy", "Running", "exampleregistry.azurecr.io/apps/hello:v1", forProd, 409, "shipelle releases rollback"},
		"for itself":            {"Running", allOnLatest, "Healthy", "Running", provenImage, `{"for":"dev"}`, 400, "not for dev itself"},
		"for nobody":            {"Running", allOnLatest, "Healthy", "Running", provenImage, `{}`, 400, "guarded environment"},
		"not a digest":          {"Running", allOnLatest, "Healthy", "Running", provenImage, `{"for":"prod","digest":"v1"}`, 400, "hexadecimal"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := proofAPI(t)
			serves(e.az, c.running, c.traffic, c.health, c.state, c.image)
			code, body := e.call(t, "POST", provePath, e.person(), c.body)
			if code != c.code || !strings.Contains(body, c.want) || strings.Contains(body, `"proof"`) != (c.code == 200) {
				t.Errorf("%d %s", code, body)
			}
			if c.code == 409 && !strings.Contains(e.logs.String(), `"msg":"app.prove refused","caller":"dev@example.com"`) {
				t.Errorf("no log of the refusal:\n%s", e.logs.String())
			}
			if _, made := e.fv.value(proofKeyEntry); made != (c.code == 200) {
				t.Errorf("the key was made: %v", made)
			}
		})
	}
	e := proofAPI(t)
	if code, body := e.call(t, "POST", "/v1/apps/ghost/proof", e.person(), forProd); code != 404 {
		t.Errorf("an app that does not exist: %d %s", code, body)
	}
}

func TestTheProofKeyIsShownToNobody(t *testing.T) {
	t.Parallel()
	e := proofAPI(t)
	bodies := []string{}
	ask := func(method, path, body string) int {
		code, answer := e.call(t, method, path, e.admin(), body)
		bodies = append(bodies, answer)
		return code
	}
	if ask("POST", provePath, forProd) != 200 || ask("GET", keyPath, "") != 200 {
		t.Fatal(bodies)
	}
	value, ok := e.fv.value(proofKeyEntry)
	if !ok {
		t.Fatal("the server keeps no key")
	}
	scope, name, _ := strings.Cut(proofKeyEntry, "--")
	for _, c := range [][3]string{
		{"GET", "/secrets/" + name, ""}, {"PUT", "/secrets/" + name, `{"value":"mine"}`}, {"DELETE", "/secrets/" + name, ""},
		{"GET", "/secrets", ""}, {"GET", "/secrets-export", ""}, {"POST", "/secrets/sync", `{"names":["` + name + `"]}`},
	} {
		if code := ask(c[0], "/v1/apps/"+scope+c[1], c[2]); code != 400 {
			t.Errorf("%s %s of the scope that holds the key: %d", c[0], c[1], code)
		}
	}
	if code := ask("GET", "/v1/apps/shipelle/secrets/"+name, ""); code != 404 {
		t.Errorf("as a secret of the server: %d", code)
	}
	for _, path := range []string{"/v1/apps/shipelle/secrets", "/v1/apps/shipelle/secrets-export", "/v1/secrets", "/v1/secrets-export", "/v1/settings"} {
		if code := ask("GET", path, ""); code != 200 {
			t.Errorf("%s: %d", path, code)
		}
	}
	if now, _ := e.fv.value(proofKeyEntry); now != value {
		t.Error("a command for secrets changed the key")
	}
	e.fv.mu.Lock()
	e.fv.secrets[proofKeyEntry] = value[:len(value)-8]
	e.fv.mu.Unlock()
	if code := ask("POST", provePath, forProd); code != 502 {
		t.Errorf("a key that cannot be read: %d", code)
	}
	for _, text := range append(bodies, e.logs.String()) {
		if strings.Contains(text, value[:40]) || strings.Contains(text, value[24:60]) {
			t.Errorf("the key is shown: %s", text)
		}
	}
}

func TestOnlyAnAdminSeesAndReplacesThePublicKey(t *testing.T) {
	t.Parallel()
	e := proofAPI(t)
	_, token := e.tokenOf(t, e.person(), "hello", ScopeDeploy)
	for _, c := range [][2]string{{"GET", keyPath}, {"POST", replacePath}} {
		for _, cred := range []string{e.person(), token} {
			if code, body := e.call(t, c[0], c[1], cred, ""); code != 403 {
				t.Errorf("%s %s: %d %s", c[0], c[1], code, body)
			}
		}
	}
	if _, made := e.fv.value(proofKeyEntry); made {
		t.Fatal("a refused call made a key")
	}
	first := e.publicKey(t, "GET", keyPath)
	if again := e.publicKey(t, "GET", keyPath); again != first {
		t.Fatalf("the key changed by itself: %s, %s", first, again)
	}
	second := e.publicKey(t, "POST", replacePath)
	if second == first {
		t.Fatal("the key is not replaced")
	}
	if !strings.Contains(e.logs.String(), `"msg":"proof.key.replace","caller":"admin@example.com","oid":"oid-admin","env":"dev"`) {
		t.Errorf("the log does not say who replaced it:\n%s", e.logs.String())
	}
	_, body := e.call(t, "POST", provePath, e.person(), forProd)
	proof, _ := decode(t, body)["proof"].(string)
	if _, _, err := verified(t, second, proof, e.now); err != nil {
		t.Errorf("by the new key: %v", err)
	}
	if _, _, err := verified(t, first, proof, e.now); err == nil {
		t.Error("the old key still signs")
	}
	e.s.Admins = nil
	if code, body := e.call(t, "POST", replacePath, e.admin(), ""); code != 403 || !strings.Contains(body, "has no admin") {
		t.Errorf("without an admin: %d %s", code, body)
	}
}

func TestAnEnvironmentWhereNobodyAsksForAProofDoesNotChange(t *testing.T) {
	t.Parallel()
	e, az := newDeployAPI(t, "shipelle")
	tok := e.is.sign("k1", claims(nil))
	code, body := e.call(t, "POST", "/v1/apps/hello/deploy", tok, deployBody(helloTOML, "v1"))
	if code != 200 || strings.Contains(body, "sha256:") || strings.Contains(body, "proof") {
		t.Fatalf("a deploy by tag: %d %s", code, body)
	}
	for _, w := range az.Writes() {
		if strings.Contains(w.Body, "proof") || strings.Contains(w.Body, "@sha256:") {
			t.Errorf("the deploy wrote %s", w.Body)
		}
	}
	for _, path := range []string{"/v1/env", "/v1/apps", "/v1/settings", "/healthz"} {
		if _, body := e.call(t, "GET", path, tok, ""); strings.Contains(strings.ToLower(body), "proof") || strings.Contains(strings.ToLower(body), "guard") {
			t.Errorf("%s: %s", path, body)
		}
	}
	if _, made := e.fv.value(proofKeyEntry); made || strings.Contains(e.logs.String(), "proof") {
		t.Errorf("the server made a key that nobody asked for:\n%s", e.logs.String())
	}
}

type keyRace struct {
	next   http.RoundTripper
	looked *sync.WaitGroup
	once   sync.Once
	after  <-chan struct{}
	wrote  chan struct{}
}

func (k *keyRace) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.Method == http.MethodPut && k.after != nil {
		<-k.after
		time.Sleep(50 * time.Millisecond)
	}
	resp, err := k.next.RoundTrip(r)
	if r.Method == http.MethodPut && k.wrote != nil {
		close(k.wrote)
	}
	if r.Method == http.MethodGet {
		k.once.Do(func() { k.looked.Done(); k.looked.Wait() })
	}
	return resp, err
}

func TestTwoServersEndUpWithOneProofKey(t *testing.T) {
	t.Parallel()
	fv := newFakeVault(t)
	both := &sync.WaitGroup{}
	both.Add(2)
	written := make(chan struct{})
	waits := copyOf(normalWaits)
	waits.proofSettle = time.Second
	keys := make([]string, 2)
	var done sync.WaitGroup
	for i, race := range []*keyRace{{next: fv.Client().Transport, looked: both, wrote: written}, {next: fv.Client().Transport, looked: both, after: written}} {
		s := &Server{Env: "dev", Log: slog.New(slog.NewJSONHandler(io.Discard, nil)), waits: waits, Vault: Vault{URL: fv.URL(), Tokens: staticTokens("t"), HTTP: &http.Client{Transport: race}}}
		done.Go(func() {
			key, err := s.proofKey(t.Context())
			if err != nil {
				t.Error(err)
				return
			}
			keys[i], _ = publicProofKey(key)
		})
	}
	done.Wait()
	if fv.clock != 2 {
		t.Fatalf("%d servers wrote a key, so the test tries nothing", fv.clock)
	}
	if keys[0] == "" || keys[0] != keys[1] {
		t.Fatalf("two servers sign with two keys: %q and %q", keys[0], keys[1])
	}
}

func TestAKeyThatWasJustWrittenIsReadAgain(t *testing.T) {
	t.Parallel()
	e := proofAPI(t)
	first := e.publicKey(t, "GET", keyPath)
	early, _ := e.fv.value(proofKeyEntry)
	second := e.publicKey(t, "POST", replacePath)
	final, _ := e.fv.value(proofKeyEntry)
	e.s.waits.proofSettle = 500 * time.Millisecond
	e.fv.mu.Lock()
	e.fv.secrets[proofKeyEntry], e.fv.updated[proofKeyEntry] = early, time.Now().Add(time.Hour).Unix()
	e.fv.mu.Unlock()
	time.AfterFunc(100*time.Millisecond, func() {
		e.fv.mu.Lock()
		defer e.fv.mu.Unlock()
		e.fv.secrets[proofKeyEntry] = final
	})
	if got := e.publicKey(t, "GET", keyPath); got != second || got == first {
		t.Fatalf("a key that another server wrote a moment ago is used before it is the last one")
	}
}

func TestTheWaitForOneProofKeyOutlastsAWrite(t *testing.T) {
	t.Parallel()
	if normalWaits.proofSettle < normalWaits.proofWrite+5*time.Second {
		t.Errorf("a server waits %s for a write that may take %s", normalWaits.proofSettle, normalWaits.proofWrite)
	}
}

func TestTheDocumentsSayWhatWorksOfGuardedEnvironments(t *testing.T) {
	t.Parallel()
	const warning = "Guarded environments are not finished. Make no environment a guarded one yet."
	for _, name := range []string{"docs/SPEC.md", "docs/settings.md", "docs/install.md", "internal/cli/docs/deploy.md", "internal/cli/docs/server.md"} {
		b, err := os.ReadFile("../../" + name)
		if err != nil {
			t.Fatal(err)
		}
		for _, want := range []string{warning, "shipelle prove", "shipelle proof-key", "replace"} {
			if !bytes.Contains(b, []byte(want)) {
				t.Errorf("%s lacks %q", name, want)
			}
		}
	}
	for name, wants := range map[string][]string{
		"docs/SPEC.md":                {EnvBeforeSetting, EnvBeforeKeySetting, "[What needs a request](#what-needs-a-request)", "Nothing can approve a request yet", "shipelle requests lists"},
		"docs/settings.md":            {"| `" + EnvBeforeSetting + "` |", "| `" + EnvBeforeKeySetting + "` |", "set neither yet", "Nothing can approve a request yet", "`shipelle requests`"},
		"docs/install.md":             {"Set neither `" + EnvBeforeSetting + "` nor `" + EnvBeforeKeySetting + "`", "Nothing can approve a request yet", "`shipelle requests`"},
		"internal/cli/docs/deploy.md": {"--proof", "Nothing can approve a request yet", "`shipelle requests"},
	} {
		b, err := os.ReadFile("../../" + name)
		if err != nil {
			t.Fatal(err)
		}
		for _, want := range wants {
			if !bytes.Contains(b, []byte(want)) {
				t.Errorf("%s lacks %q", name, want)
			}
		}
	}
	b, err := os.ReadFile("../../internal/cli/docs/auth.md")
	if err != nil {
		t.Fatal(err)
	}
	if want := "the pipeline may run `shipelle auth docker`, `shipelle deploy`, `shipelle prove` and `shipelle status` for that app only"; !bytes.Contains(b, []byte(want)) {
		t.Errorf("auth.md lacks %q", want)
	}
}
