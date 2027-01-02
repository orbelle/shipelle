package server

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"github.com/orbelle/shipelle/internal/azfake"
)

const guardedPeople = "dev@example.com=admin, ann@example.com=deployer, cat@example.com=reader, bob@example.com=deployer:web"

type guardedEnv struct {
	*apiEnv
	az    *azfake.Server
	key   ed25519.PrivateKey
	clock *time.Time
}

func newSigningKey(t *testing.T) ed25519.PrivateKey {
	t.Helper()
	_, key, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	return key
}

func newGuardedAPI(t *testing.T) *guardedEnv {
	t.Helper()
	clock := time.Date(2026, 12, 10, 10, 0, 0, 0, time.UTC)
	e, az := newReleasesAPI(t, &clock)
	g := &guardedEnv{apiEnv: e, az: az, key: newSigningKey(t), clock: &clock}
	g.guard(t)
	return g
}

func (g *guardedEnv) guard(t *testing.T) {
	g.s.Guard = Guard{Before: "staging", Key: g.key.Public().(ed25519.PublicKey)}
	g.s.People = people(t, guardedPeople)
}

func (g *guardedEnv) proof(t *testing.T, change func(*healthProof, *jwt.Token)) string {
	t.Helper()
	p := healthProof{App: "hello", Digest: newDigest, Revision: "hello--s7", RegisteredClaims: jwt.RegisteredClaims{
		Issuer: "staging", Audience: jwt.ClaimStrings{"dev"}, IssuedAt: jwt.NewNumericDate(*g.clock), ExpiresAt: jwt.NewNumericDate(g.clock.Add(24 * time.Hour)),
	}}
	tok := jwt.NewWithClaims(jwt.SigningMethodEdDSA, &p)
	tok.Header["typ"] = proofType
	if change != nil {
		change(&p, tok)
	}
	out, err := tok.SignedString(g.key)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func askBody(config, tag, proof string) string {
	return asJSON(map[string]string{"config": config, "tag": tag, "proof": proof})
}

func (g *guardedEnv) ask(t *testing.T, config, tag string) string {
	t.Helper()
	code, res, raw := deployHello(t, g.apiEnv, askBody(config, tag, g.proof(t, nil)))
	q, _ := res["request"].(map[string]any)
	id, _ := q["id"].(string)
	if code != 200 || !requestID.MatchString(id) {
		t.Fatalf("%d %s", code, raw)
	}
	return id
}

func (g *guardedEnv) openIDs(t *testing.T, cred string) string {
	t.Helper()
	code, raw := g.call(t, "GET", "/v1/requests", cred, "")
	var out struct{ Requests []shownRequest }
	if err := json.Unmarshal([]byte(raw), &out); code != 200 || err != nil {
		t.Fatalf("%d %s", code, raw)
	}
	var ids []string
	for _, q := range out.Requests {
		ids = append(ids, q.ID)
	}
	return strings.Join(ids, " ")
}

func (g *guardedEnv) nothingMade(t *testing.T, name string) {
	t.Helper()
	if _, ok := g.fv.value(requestKey("hello")); ok || len(g.az.Writes()) != 0 {
		t.Errorf("%s: a request is made, or Azure changed: %v", name, writePaths(g.az))
	}
}

func TestAServerWithOneSettingIsGuardedAndNamesWhatIsMissing(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		lose func(*Server)
		want []string
	}{
		"no name":   {func(s *Server) { s.Guard.Before = "" }, []string{EnvBeforeSetting}},
		"no key":    {func(s *Server) { s.Guard.Key = nil }, []string{EnvBeforeKeySetting}},
		"no people": {func(s *Server) { s.People = nil }, []string{PeopleSetting}},
		"only one":  {func(s *Server) { s.Guard.Key, s.People = nil, nil }, []string{EnvBeforeKeySetting, PeopleSetting}},
	} {
		g := newGuardedAPI(t)
		proof := g.proof(t, nil)
		c.lose(g.s)
		for path, body := range map[string]string{"deploy": askBody(helloTOML, "v1", proof), "canary": canaryBody(helloTOML, "", 10)} {
			code, raw := g.call(t, "POST", "/v1/apps/hello/"+path, g.is.sign("k1", claims(nil)), body)
			said, _ := decode(t, raw)["error"].(string)
			if code != 409 || !strings.Contains(said, "lacks "+strings.Join(c.want, " and ")+":") {
				t.Errorf("%s, %s: %d %s", name, path, code, raw)
			}
		}
		g.nothingMade(t, name)
	}
}

func TestTheSettingsOfAGuardAreReadOrStopTheStart(t *testing.T) {
	t.Parallel()
	public, err := publicProofKey(newSigningKey(t))
	if err != nil {
		t.Fatal(err)
	}
	get := func(before, key string) func(string) string {
		return func(name string) string {
			return map[string]string{EnvBeforeSetting: before, EnvBeforeKeySetting: key}[name]
		}
	}
	for _, c := range []struct {
		before, key string
		on          bool
	}{{"", "", false}, {"staging", "", true}, {"", public, true}, {"staging", public + "\n", true}} {
		if g, err := parseGuard(get(c.before, c.key), "prod"); err != nil || g.On() != c.on {
			t.Errorf("%+v: %v %v", c, g, err)
		}
	}
	private := base64.StdEncoding.EncodeToString(newSigningKey(t))
	for _, c := range []struct{ before, key, names string }{
		{"prod", "", EnvBeforeSetting}, {"two words", "", EnvBeforeSetting}, {" ", "", EnvBeforeSetting},
		{"staging", "no key", EnvBeforeKeySetting}, {"staging", " ", EnvBeforeKeySetting}, {"", private, EnvBeforeKeySetting}, {"staging", public[:40], EnvBeforeKeySetting},
	} {
		_, err := parseGuard(get(c.before, c.key), "prod")
		if err == nil || !strings.HasPrefix(err.Error(), c.names+" ") || strings.Contains(err.Error(), "\n") || strings.Contains(err.Error(), private) {
			t.Errorf("%+v: %v", c, err)
		}
	}
}

func TestAReleaseOfTheServerKeepsItsGuard(t *testing.T) {
	t.Parallel()
	g := newGuardedAPI(t)
	g.s.Images = newFakeACR(t, "shipelle:v9.9.9").check()
	env := `"env":[{"name":"` + EnvBeforeSetting + `","value":"staging"},{"name":"` + EnvBeforeKeySetting + `","value":"public"}]`
	g.az.ARM[appsPath+"shipelle"] = strings.Replace(pullSelfJSON, `"configuration":`, `"template":{"containers":[{"name":"shipelle","image":"sharedregistry.azurecr.io/shipelle:v1.0.0",`+env+`}]},"configuration":`, 1)
	if code, raw := g.call(t, "POST", "/v1/release", g.is.sign("k1", claims(nil)), `{"tag":"v9.9.9"}`); code != 200 {
		t.Fatalf("%d %s", code, raw)
	}
	if w := g.az.Writes(); len(w) != 1 || !strings.Contains(w[0].Body, env) {
		t.Errorf("the settings are not kept: %+v", w)
	}
}

func TestADeployWithAValidProofMakesARequestAndChangesNothing(t *testing.T) {
	t.Parallel()
	g := newGuardedAPI(t)
	proof := g.proof(t, nil)
	code, res, raw := deployHello(t, g.apiEnv, askBody(helloTOML, "v1", proof))
	q, _ := res["request"].(map[string]any)
	id, _ := q["id"].(string)
	if code != 200 || q["digest"] != newDigest || q["by"] != "dev@example.com" || q["ends"] != "2026-12-11T10:00:00Z" || res["revision"] != nil || id == "" {
		t.Fatalf("%d %s", code, raw)
	}
	if len(g.az.Writes()) != 0 {
		t.Fatalf("a request changed Azure: %v", writePaths(g.az))
	}
	logs := g.logs.String()
	for _, want := range []string{`"msg":"app.request","caller":"dev@example.com"`, `"app":"hello"`, `"by":"dev@example.com","token":"","made":"2026-12-10T10:00:00Z"`, `"digest":"` + newDigest + `","configSHA256":"` + configSum(helloTOML) + `"`,
		`"proofEnv":"staging","proofRevision":"hello--s7","proofMade":"2026-12-10T10:00:00Z","proofEnds":"2026-12-11T10:00:00Z"`, `"request":"` + id + `"`} {
		if !strings.Contains(logs, want) {
			t.Errorf("the log lacks %s:\n%s", want, logs)
		}
	}
	if strings.Contains(logs, proof) || strings.Contains(raw, proof) || strings.Contains(logs+raw, "hi there") {
		t.Error("the proof or a secret is shown")
	}
}

func TestATokenAsksForThePersonWhoMadeIt(t *testing.T) {
	t.Parallel()
	g := newGuardedAPI(t)
	code, raw := g.call(t, "POST", "/v1/apps/hello/tokens", g.is.person("ann@example.com"), "{}")
	made := decode(t, raw)
	if code != 200 {
		t.Fatalf("%d %s", code, raw)
	}
	token, _ := made["token"].(string)
	code, raw = g.call(t, "POST", "/v1/apps/hello/deploy", token, askBody(helloTOML, "v1", g.proof(t, nil)))
	if want := asJSON(made["id"]); code != 200 || !strings.Contains(raw, `"by":"ann@example.com","token":`+want) || !strings.Contains(g.logs.String(), `"by":"ann@example.com","token":`+want) {
		t.Errorf("%d %s", code, raw)
	}
}

func TestWithoutAValidProofNoRequestIsMade(t *testing.T) {
	t.Parallel()
	g := newGuardedAPI(t)
	good := g.proof(t, nil)
	parts := strings.Split(good, ".")
	other := *g
	other.key = newSigningKey(t)
	hmac := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{"iss": "staging", "aud": "dev", "app": "hello", "digest": newDigest, "exp": g.clock.Add(time.Hour).Unix()})
	hmac.Header["typ"] = proofType
	forged, err := hmac.SignedString([]byte(g.s.Guard.Key))
	if err != nil {
		t.Fatal(err)
	}
	payload, _ := base64.RawURLEncoding.DecodeString(parts[1])
	changed := base64.RawURLEncoding.EncodeToString([]byte(strings.Replace(string(payload), "hello--s7", "hello--s8", 1)))
	for name, c := range map[string]struct{ proof, want string }{
		"none":             {"", "there is none"},
		"not a proof":      {"no-proof-at-all", "cannot be read"},
		"ended":            {g.proof(t, func(p *healthProof, _ *jwt.Token) { p.ExpiresAt = jwt.NewNumericDate(*g.clock) }), "ended at 2026-12-10T10:00:00Z"},
		"without an end":   {g.proof(t, func(p *healthProof, _ *jwt.Token) { p.ExpiresAt = nil }), "no health proof"},
		"changed":          {parts[0] + "." + changed + "." + parts[2], "it was changed"},
		"another key":      {other.proof(t, nil), "signed by another key than that of " + EnvBeforeKeySetting},
		"another method":   {forged, "signed by another key"},
		"another type":     {g.proof(t, func(_ *healthProof, tok *jwt.Token) { tok.Header["typ"] = "JWT" }), "no health proof"},
		"from another env": {g.proof(t, func(p *healthProof, _ *jwt.Token) { p.Issuer = "trial" }), "from env trial, not from env staging"},
		"for another env":  {g.proof(t, func(p *healthProof, _ *jwt.Token) { p.Audience = jwt.ClaimStrings{"prod"} }), "for env prod, not for env dev"},
		"of another app":   {g.proof(t, func(p *healthProof, _ *jwt.Token) { p.App = "web" }), "for app web, not for hello"},
		"another digest":   {g.proof(t, func(p *healthProof, _ *jwt.Token) { p.Digest = otherDigest }), "for " + otherDigest + ", not for " + newDigest},
	} {
		g.logs.Reset()
		code, res, raw := deployHello(t, g.apiEnv, askBody(helloTOML, "v1", c.proof))
		if said, _ := res["error"].(string); code != 409 || !strings.Contains(said, c.want) || !strings.Contains(said, "no request is made") || res["code"] != guardedCode || res["before"] != "staging" || res["digest"] != newDigest {
			t.Errorf("%s: %d %s", name, code, raw)
		}
		logs := g.logs.String()
		if !strings.Contains(logs, `"msg":"app.request refused","caller":"dev@example.com"`) || !strings.Contains(logs, `"digest":"`+newDigest+`","configSHA256":"`+configSum(helloTOML)+`"`) || c.proof != "" && strings.Contains(logs, c.proof) {
			t.Errorf("%s, the log:\n%s", name, logs)
		}
		g.nothingMade(t, name)
	}
	if code, res, raw := deployHello(t, g.apiEnv, askBody(helloTOML, "v9", good)); code != 409 || res["digest"] != "" || !strings.Contains(raw, "shipelle-hello:v9 is not in the registry of env dev") {
		t.Errorf("an image that the registry lacks: %d %s", code, raw)
	}
	g.nothingMade(t, "absent")
}

func TestARequestOutlivesARestartAndEndsWithItsProofOrANewerOne(t *testing.T) {
	t.Parallel()
	g := newGuardedAPI(t)
	reader := g.is.person("cat@example.com")
	first := g.ask(t, helloTOML, "v1")
	next := *g.s
	srv := httptest.NewServer(next.Handler())
	t.Cleanup(srv.Close)
	g.srv = srv
	if got := g.openIDs(t, reader); got != first {
		t.Fatalf("after a restart: %q, want %s", got, first)
	}
	*g.clock = g.clock.Add(time.Hour)
	second := g.ask(t, helloTOML, "v2")
	if got := g.openIDs(t, reader); got != second || !strings.Contains(g.logs.String(), `"replaces":"`+first+`"`) {
		t.Errorf("after a newer one: %q, want %s", got, second)
	}
	if code, raw := g.call(t, "GET", "/v1/requests/"+first, reader, ""); code != 404 {
		t.Errorf("the older one: %d %s", code, raw)
	}
	key := next.Guard.Key
	next.Guard.Key = newSigningKey(t).Public().(ed25519.PublicKey)
	if got := g.openIDs(t, reader); got != "" {
		t.Errorf("after the operator took the key: %q", got)
	}
	next.Guard.Key = key
	*g.clock = g.clock.Add(24*time.Hour - time.Second)
	if got := g.openIDs(t, reader); got != second {
		t.Errorf("just before its end: %q", got)
	}
	*g.clock = g.clock.Add(time.Second)
	if got := g.openIDs(t, reader); got != "" {
		t.Errorf("after its proof ended: %q", got)
	}
	if code, _ := g.call(t, "GET", "/v1/requests/"+second, reader, ""); code != 404 {
		t.Errorf("a request that ended: %d", code)
	}
}

func TestARequestShowsWhatChangesWithoutASecret(t *testing.T) {
	t.Parallel()
	g := newGuardedAPI(t)
	g.s.Guard = Guard{}
	code, res, raw := deployHello(t, g.apiEnv, deployBody(helloTOML, "v1"))
	if code != 200 {
		t.Fatalf("%d %s", code, raw)
	}
	g.guard(t)
	g.az.ARM[appsPath+"hello"] = liveApp(res["revision"].(string), toLatest)
	g.az.ARM[appsPath+"hello/revisions"] = revisionsJSON([4]string{res["revision"].(string), "2026-12-10T10:00:05Z", "Healthy", "active"})
	g.fv.secrets["hello--cert"] = "line \"one\"\nline two"
	config := strings.NewReplacer("max = 2", "max = 5", `MODE = "dev"`, "MODE = \"say hi there\"\nCERT = \"line \\\"one\\\"\\nline two\"").Replace(helloTOML)
	id := g.ask(t, config, "v2")
	code, raw = g.call(t, "GET", "/v1/requests/"+id, g.is.person("cat@example.com"), "")
	var out struct {
		Request shownRequest
		Changes configChanges
	}
	if err := json.Unmarshal([]byte(raw), &out); code != 200 || err != nil {
		t.Fatalf("%d %s", code, raw)
	}
	want := []string{"- max = 2", "+ max = 5", `- MODE = "dev"`, `+ MODE = "say (the value of the secret greeting)"`, `+ CERT = "(the value of the secret cert)"`}
	if out.Changes.From != "v1" || !slices.Equal(out.Changes.Lines, want) {
		t.Errorf("%q from %q", out.Changes.Lines, out.Changes.From)
	}
	if strings.Contains(raw, "hi there") || strings.Contains(raw, "line two") {
		t.Errorf("the value of a secret is shown: %s", raw)
	}
	q := out.Request
	if q.ID != id || q.Digest != newDigest || q.By != "dev@example.com" || q.Config != configSum(config) || q.Proof.Env != "staging" || q.Proof.Revision != "hello--s7" || !q.Proof.Made.Equal(*g.clock) || !q.Proof.Ends.Equal(q.Ends) {
		t.Errorf("%+v", q)
	}
}

func TestTheChangedLinesOfTwoFiles(t *testing.T) {
	t.Parallel()
	long := func(mark string) string { return strings.Repeat(mark+"\nsame\n", 2000) }
	for _, c := range []struct {
		a, b string
		want string
	}{
		{"", "", ""}, {"a\n", "a", ""}, {"a\r\nb\r\n", "a\nb\n", ""}, {"", "a\nb", "+ a,+ b"}, {"a\nb\nc", "a\nc", "- b"}, {"a\nb\nc", "a\nx\nc\nd", "- b,+ x,+ d"},
		{"[scale]\nmin = 1\n[x]\n", "[scale]\n[x]\nmin = 1\n", "- min = 1,+ min = 1"},
	} {
		if got := strings.Join(changedLines(c.a, c.b), ","); got != c.want {
			t.Errorf("%q to %q: %q", c.a, c.b, got)
		}
	}
	if got := changedLines(long("a"), long("b")); len(got) < 4000 || !slices.Contains(got, "- a") || !slices.Contains(got, "+ b") {
		t.Errorf("%d lines", len(got))
	}
}

func TestWhoSeesARequest(t *testing.T) {
	t.Parallel()
	g := newGuardedAPI(t)
	id := g.ask(t, helloTOML, "v1")
	limited := g.is.person("bob@example.com")
	if got := g.openIDs(t, limited); got != "" {
		t.Errorf("a limited person sees %s", got)
	}
	const why = "and this is about hello"
	for _, asked := range []string{id, "hello-00000000"} {
		if code, raw := g.call(t, "GET", "/v1/requests/"+asked, limited, ""); code != 403 || !strings.Contains(raw, why) {
			t.Errorf("%s by a limited person: %d %s", asked, code, raw)
		}
	}
	if code, _ := g.call(t, "GET", "/v1/requests", g.is.person("eve@example.com"), ""); code != 403 {
		t.Errorf("a stranger: %d", code)
	}
	if code, raw := g.call(t, "POST", "/v1/apps/hello/deploy", g.is.person("cat@example.com"), askBody(helloTOML, "v1", g.proof(t, nil))); code != 403 {
		t.Errorf("a reader asks: %d %s", code, raw)
	}
	for _, odd := range []string{"hello", "-00000000", "shipellesetting-00000000"} {
		if code, raw := g.call(t, "GET", "/v1/requests/"+odd, g.is.person("cat@example.com"), ""); code != 404 {
			t.Errorf("%s: %d %s", odd, code, raw)
		}
	}
	g.s.Guard = Guard{}
	if code, raw := g.call(t, "GET", "/v1/requests", g.is.person("cat@example.com"), ""); code != 200 || !strings.Contains(raw, `"guarded":false,"requests":[]`) {
		t.Errorf("an environment that is not guarded: %d %s", code, raw)
	}
}

func TestDestroyEndsTheRequestOfAnApp(t *testing.T) {
	t.Parallel()
	g := newGuardedAPI(t)
	g.az.ARM[appsPath+"hello"] = liveApp("hello--r1", toLatest)
	g.ask(t, helloTOML, "v1")
	if code, raw := g.call(t, "DELETE", "/v1/apps/hello", g.is.sign("k1", claims(nil)), `{"confirm":"hello"}`); code != 200 {
		t.Fatalf("%d %s", code, raw)
	}
	if got := g.openIDs(t, g.is.sign("k1", claims(nil))); got != "" {
		t.Errorf("left: %s", got)
	}
}

func TestEveryOtherWayToANewImageIsRefused(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct{ path, body, want string }{
		"an older CLI":              {"deploy", deployBody(helloTOML, "v1"), "needs a valid proof from env staging"},
		"a canary":                  {"canary", canaryBody(helloTOML, "", 10), "takes no canary"},
		"a share for a revision":    {"canary", canaryBody(helloTOML, "hello--r2", 10), "takes no canary"},
		"all traffic of a revision": {"canary", canaryBody(helloTOML, "hello--r2", 0), "takes no canary"},
		"a sandbox":                 {"deploy", "sandbox", "there is no proof for one"},
		"a sandbox under way":       {"deploy", stepBody(sandboxTOML, "hello--r2", 60), "there is no proof for one"},
	} {
		for _, exists := range []bool{false, true} {
			g := newGuardedAPI(t)
			if exists {
				g.az.ARM[appsPath+"hello"] = strings.Replace(liveApp("hello--r2", `{"revisionName":"hello--r1","weight":100}`), `"ManagedBy"`, `"Access":"public","ManagedBy"`, 1)
			}
			body := c.body
			if body == "sandbox" {
				body = askBody(sandboxTOML, "v1", g.proof(t, nil))
			}
			code, raw := g.call(t, "POST", "/v1/apps/hello/"+c.path, g.is.sign("k1", claims(nil)), body)
			if said, _ := decode(t, raw)["error"].(string); code != 409 || !strings.Contains(said, c.want) {
				t.Errorf("%s, the app exists %v: %d %s", name, exists, code, raw)
			}
			if !strings.Contains(g.logs.String(), `"msg":"app.request refused"`) {
				t.Errorf("%s: no record", name)
			}
			g.nothingMade(t, name)
		}
	}
}

func TestOnlyAReleaseThatWasHealthyHereIsPutBack(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		health string
		change func(list []storedRelease)
		want   string
	}{
		"healthy":             {"Healthy", nil, ""},
		"unhealthy":           {"Unhealthy", nil, "is not healthy (health Unhealthy)"},
		"health not known":    {"None", nil, "is not healthy (health None)"},
		"no revision":         {"", nil, "Azure no longer has the revision"},
		"no digest on record": {"Healthy", func(list []storedRelease) { list[0].Digest = "" }, "no record of the digest of v1 of hello"},
	} {
		g := newGuardedAPI(t)
		g.s.Guard = Guard{}
		revs := deployTwo(t, g.apiEnv, g.az, g.clock)
		g.guard(t)
		rows := [][4]string{{revs[1], "2026-12-02T10:00:05Z", "Healthy", "active"}}
		if c.health != "" {
			rows = append(rows, [4]string{revs[0], "2026-12-01T10:00:05Z", c.health, "inactive"})
		}
		g.az.ARM[appsPath+"hello/revisions"] = revisionsJSON(rows...)
		if c.change != nil {
			g.s.changeReleases(t.Context(), "hello", func(list []storedRelease) []storedRelease { c.change(list); return list })
		}
		before := len(g.az.Writes())
		code, res, raw := putBack(t, g.apiEnv, 1, "")
		if c.want == "" {
			made, _ := res["revision"].(string)
			if code != 200 || !strings.HasSuffix(fmt.Sprint(res["image"]), ":v1@"+newDigest) || made == "" {
				t.Errorf("%s: %d %s", name, code, raw)
			}
			g.az.ARM[appsPath+"hello"] = strings.Replace(liveApp(revs[1], `{"revisionName":"`+revs[1]+`","weight":100}`), `"latestRevisionName":"`+revs[1], `"latestRevisionName":"`+made, 1)
			if code, _, raw := putBack(t, g.apiEnv, 1, made); code != 200 {
				t.Errorf("%s, all traffic: %d %s", name, code, raw)
			}
			if code, _, raw := putBack(t, g.apiEnv, 1, "hello--other"); code != 409 || !strings.Contains(raw, "no record that hello--other runs the image of v1") {
				t.Errorf("all traffic for another revision: %d %s", code, raw)
			}
			continue
		}
		if code != 409 || !strings.Contains(raw, c.want) || len(g.az.Writes()) != before || !strings.Contains(g.logs.String(), `"msg":"app.rollback refused"`) {
			t.Errorf("%s: %d %s", name, code, raw)
		}
	}
}

func TestAGuardedEnvironmentPutsBackOnlyASandboxThatCameUp(t *testing.T) {
	t.Parallel()
	e, _, _ := newSandboxDeployAPI(t)
	if code, _, raw := deployHello(t, e, deployBody(sandboxTOML, "v1")); code != 200 {
		t.Fatalf("%d %s", code, raw)
	}
	e.s.Guard, e.s.People = Guard{Before: "staging", Key: newSigningKey(t).Public().(ed25519.PublicKey)}, people(t, guardedPeople)
	time.Sleep(1100 * time.Millisecond)
	if code, res, raw := putBack(t, e, 1, ""); code != 200 || res["state"] != "done" {
		t.Errorf("%d %s", code, raw)
	}
	e.s.endRelease(t.Context(), "hello", mustRevision(t, e, 1), releaseFailed)
	if code, _, raw := putBack(t, e, 1, ""); code != 409 || !strings.Contains(raw, "did not come up") {
		t.Errorf("one that failed: %d %s", code, raw)
	}
}

func formOf(t *testing.T, body string) url.Values {
	t.Helper()
	form, err := url.ParseQuery(body)
	if err != nil {
		t.Fatal(err)
	}
	return form
}

func mustRevision(t *testing.T, e *apiEnv, version int) string {
	t.Helper()
	release, _, err := e.s.keptRelease(t.Context(), "hello", version)
	if err != nil {
		t.Fatal(err)
	}
	return release.Revision
}

var (
	specRoute  = regexp.MustCompile("`((?:[A-Z]+ )?/[^`]+)`")
	imageField = regexp.MustCompile(`"image":"([^"]+)"`)
)

func requestTable(t *testing.T) map[string]string {
	t.Helper()
	b, err := os.ReadFile("../../docs/SPEC.md")
	if err != nil {
		t.Fatal(err)
	}
	_, section, _ := strings.Cut(string(b), "\n### What needs a request\n")
	section, _, _ = strings.Cut(section, "\n### ")
	out := map[string]string{}
	for _, line := range strings.Split(section, "\n") {
		cells := strings.Split(line, " | ")
		if !strings.HasPrefix(line, "| ") || len(cells) != 3 {
			continue
		}
		answer, _, _ := strings.Cut(strings.NewReplacer(".", " ", ",", " ").Replace(cells[1]), " ")
		for _, m := range specRoute.FindAllStringSubmatch(cells[2], -1) {
			if out[m[1]] != "" {
				t.Errorf("%s is in the table twice", m[1])
			}
			out[m[1]] = answer
		}
	}
	return out
}

var guardCalls = map[string][]routeCall{
	"POST /v1/apps/{app}/deploy": {
		{"/v1/apps/hello/deploy", deployBody(helloTOML, "v1")},
		{"/v1/apps/fresh/deploy", deployBody(strings.Replace(helloTOML, `name = "hello"`, `name = "fresh"`, 1), "v1")},
	},
	"POST /v1/apps/{app}/canary":                      {{"/v1/apps/hello/canary", canaryBody(helloTOML, "", 10)}, {"/v1/apps/hello/canary", canaryBody(helloTOML, "hello--r2", 10)}, {"/v1/apps/hello/canary", canaryBody(helloTOML, "hello--r2", 0)}},
	"POST /v1/apps/{app}/releases/{version}/rollback": {{"/v1/apps/hello/releases/1/rollback", "{}"}},
	"POST /v1/apps/{app}/rollback":                    {{"/v1/apps/hello/rollback", `{"failed":"hello--r2"}`}},
	"PUT /v1/apps/{app}/secrets/{name}":               {{"/v1/apps/hello/secrets/fresh", `{"value":"v"}`}},
	"DELETE /v1/apps/{app}/secrets/{name}":            {{"/v1/apps/hello/secrets/fresh", ""}},
	"POST /v1/apps/{app}/secrets/sync":                {{"/v1/apps/hello/secrets/sync", `{"names":["greeting"]}`}},
	"POST /v1/apps/{app}/secrets/deploy":              {{"/v1/apps/hello/secrets/deploy", ""}},
	"PUT /v1/apps/{app}/secrets-access":               {{"/v1/apps/hello/secrets-access", `{"default":"operator"}`}},
	"PUT /v1/secrets/{name}":                          {{"/v1/secrets/fresh", `{"value":"v"}`}},
	"DELETE /v1/secrets/{name}":                       {{"/v1/secrets/fresh", ""}},
	"POST /v1/secrets/deploy":                         {{"/v1/secrets/deploy", ""}},
	"PUT /v1/secrets-access":                          {{"/v1/secrets-access", `{"default":"operator"}`}},
	"POST /v1/apps/{app}/scale":                       {{"/v1/apps/hello/scale", `{"min":1,"max":2}`}},
	"POST /v1/apps/{app}/restart":                     {{"/v1/apps/hello/restart", ""}},
	"POST /v1/apps/{app}/stop":                        {{"/v1/apps/hello/stop", ""}},
	"POST /v1/apps/{app}/start":                       {{"/v1/apps/hello/start", ""}},
	"DELETE /v1/apps/{app}":                           {{"/v1/apps/hello", `{"confirm":"hello"}`}},
	"GET /v1/apps/{app}/exec":                         {{"/v1/apps/hello/exec", ""}},
	"POST /v1/apps/{app}/exec":                        {{"/v1/apps/hello/exec", `{"command":["id"]}`}},
	"POST /v1/databases/{db}":                         {{"/v1/databases/fresh", ""}},
	"DELETE /v1/databases/{db}":                       {{"/v1/databases/orders", `{"confirm":"orders"}`}},
	"POST /v1/databases/{db}/attach":                  {{"/v1/databases/orders/attach", `{"app":"hello"}`}},
	"POST /v1/databases/{db}/detach":                  {{"/v1/databases/orders/detach", `{"app":"hello"}`}},
	"POST /v1/databases/{db}/users":                   {{"/v1/databases/orders/users", `{"who":"ann@example.com","role":"reader"}`}},
	"PUT /v1/databases/{db}/users/{who}":              {{"/v1/databases/orders/users/ann@example.com", `{"role":"writer"}`}},
	"DELETE /v1/databases/{db}/users/{who}":           {{"/v1/databases/orders/users/ann@example.com", ""}},
	"POST /v1/services/{service}/attach":              {{"/v1/services/data-api/attach", `{"app":"hello","dataset":"users"}`}},
	"POST /v1/services/{service}/detach":              {{"/v1/services/data-api/detach", `{"app":"hello","dataset":"users"}`}},
	"POST /v1/data/{dataset}/attach":                  {{"/v1/data/users/attach", `{"app":"hello"}`}},
	"POST /v1/data/{dataset}/detach":                  {{"/v1/data/users/detach", `{"app":"hello"}`}},
	"/v1/proxy/{service}/{app}/{path...}":             {{"/v1/proxy/data-api/hello/users", "{}"}},
	"POST /v1/storage/{bucket}":                       {{"/v1/storage/fresh-files", `{"app":"hello"}`}},
	"DELETE /v1/storage/{bucket}":                     {{"/v1/storage/fresh-files", ""}},
	"POST /v1/apps/{app}/volumes":                     {{"/v1/apps/hello/volumes", `{"name":"data"}`}},
	"DELETE /v1/apps/{app}/volumes/{volume}":          {{"/v1/apps/hello/volumes/data", `{"confirm":"data"}`}},
	"POST /v1/apps/{app}/redis":                       {{"/v1/apps/hello/redis", ""}},
	"DELETE /v1/apps/{app}/redis":                     {{"/v1/apps/hello/redis", ""}},
	"POST /v1/apps/{app}/certs/{domain}":              {{"/v1/apps/hello/certs/www.example.net", ""}},
	"DELETE /v1/apps/{app}/certs/{domain}":            {{"/v1/apps/hello/certs/www.example.net", ""}},
	"POST /v1/domains/sync":                           {{"/v1/domains/sync", ""}},
	"POST /v1/apps/{app}/create":                      {{"/v1/apps/hello/create", ""}},
	"POST /v1/registry/token":                         {{"/v1/registry/token?app=hello", ""}},
	"POST /v1/apps/{app}/images/prune":                {{"/v1/apps/hello/images/prune", `{"keep":1}`}},
	"POST /v1/apps/{app}/tokens":                      {{"/v1/apps/hello/tokens", "{}"}},
	"DELETE /v1/apps/{app}/tokens/{id}":               {{"/v1/apps/hello/tokens/0123456789abcdef", ""}},
	"POST /v1/apps/{app}/proof":                       {{"/v1/apps/hello/proof", `{"for":"prod"}`}},
	"POST /v1/proof-key/replace":                      {{"/v1/proof-key/replace", ""}},
	"POST /v1/release":                                {{"/v1/release", `{"tag":"v9.9.9"}`}},
	"POST /v1/tests/{test}/start":                     {{"/v1/tests/smoke/start", ""}},
	"POST /v1/checks/login":                           {{"/v1/checks/login", ""}},
	"POST /apps/{app}/secrets-access":                 {{"/apps/web/secrets-access", "default=operator"}},
	"POST /settings/global-access":                    {{"/settings/global-access", "default=operator"}},
	"POST /apps/{app}/{action}":                       {{"/apps/web/scale", "min=1&max=2"}, {"/apps/web/restart", "confirm=web"}, {"/apps/web/stop", "confirm=web"}, {"/apps/web/start", ""}, {"/apps/web/deploy", "tag=v2"}, {"/apps/web/destroy", "confirm=web"}},
	"POST /refresh":                                   {{"/refresh", ""}},
	"POST /settings/user":                             {{"/settings/user", "agents=deny"}},
	"POST /settings/company":                          {{"/settings/company", "default=deny"}},
	"POST /logout":                                    {{"/logout", ""}},
}

func TestTheTableOfTheSpecHasEveryRouteThatChangesSomething(t *testing.T) {
	t.Parallel()
	table := requestTable(t)
	registered := registeredRoutes(t)
	for _, route := range registered {
		changes := !strings.HasPrefix(route, "GET ") && !strings.HasPrefix(route, `"GET /"`) || route == "GET /v1/apps/{app}/exec"
		if changes != (table[route] != "") {
			t.Errorf("%s changes something: %v, and the table of docs/SPEC.md says %q", route, changes, table[route])
		}
	}
	asks := map[string]bool{}
	for route, answer := range table {
		if !slices.Contains(registered, route) {
			t.Errorf("%s is in the table and no route", route)
		}
		if len(guardCalls[route]) == 0 {
			t.Errorf("%s is not tried", route)
		}
		asks[answer] = true
	}
	if len(asks) != 3 || table["POST /v1/apps/{app}/deploy"] != "Yes" || table["POST /v1/apps/{app}/canary"] != "Refused" || table["POST /v1/apps/{app}/scale"] != "No" {
		t.Errorf("the table answers %v", asks)
	}
}

type routeAnswer struct {
	code   int
	body   string
	writes []string
	images []string
}

func routeWrites(w []azfake.Request) (writes, images []string) {
	for _, r := range w {
		writes = append(writes, r.Method+" "+regexp.MustCompile(`shipelle(push|del)-[^/]+`).ReplaceAllString(r.Path, "shipelle-token"))
		for _, m := range imageField.FindAllStringSubmatch(r.Body, -1) {
			images = append(images, m[1])
		}
	}
	return writes, images
}

func answersOfRoutes(t *testing.T, guard Guard) map[string][]routeAnswer {
	t.Helper()
	const image = "sharedregistry.azurecr.io/shipelle-hello:v0@" + newDigest
	out := map[string][]routeAnswer{}
	hello := strings.NewReplacer(`"ManagedBy":"shipelle"`, `"ManagedBy":"shipelle","Access":"public"`, `"properties":{`, `"identity":{"type":"SystemAssigned","principalId":"`+helloOID+`"},"properties":{"provisioningState":"Succeeded","environmentId":"`+envID+`","template":{"containers":[{"name":"hello","image":"`+image+`"}],"scale":{"minReplicas":0,"maxReplicas":1}},`).Replace(liveApp("hello--r2", toLatest))
	acr := newFakeACR(t, "shipelle-hello:v1", "shipelle-hello:v2", "shipelle:v9.9.9")
	for _, r := range routeRules {
		calls := guardCalls[r.pattern]
		if len(calls) == 0 {
			continue
		}
		if !strings.Contains(r.pattern, "/v1/") {
			dash := newDashboard(t, func(s *Server) {
				s.Guard = guard
				s.People = people(t, "dev@example.com=admin")
				s.Admins = []string{"dev@example.com"}
			})
			cookie, csrf := dash.session(t)
			for _, c := range calls {
				r.checkPath(t, c.path)
				before := len(dash.az.Writes())
				form := formOf(t, c.body)
				form.Set("csrf", csrf)
				got := dash.do(t, r.method(), c.path, []*http.Cookie{cookie}, form, publicURL)
				writes, images := routeWrites(dash.az.Writes()[before:])
				out[r.pattern] = append(out[r.pattern], routeAnswer{got.code, got.body, writes, images})
			}
			continue
		}
		e, az, db := newDBAPI(t, withStorage, withDomains(certID, ""), func(s *Server) {
			s.Guard = guard
			s.People = people(t, guardedPeople)
			s.Images = acr.check()
			s.Registry = Registry{Server: testRegistry}
			s.Data = NewDataService(Config{DataApp: "data-api", ServiceAudiencePrefix: testAudiencePrefix, EntraTenantID: dataTenant, EntraLoginURL: "https://login.example"}, http.DefaultClient)
			s.Data.URL = newFakeDataService(t).srv.URL
			s.ServiceTokens = (&fakeTokens{}).source
			s.waits.proofSettle = time.Millisecond
		})
		e.fastOps()
		self := strings.Replace(pullSelfJSON, `"configuration":`, `"template":{"containers":[{"name":"shipelle","image":"sharedregistry.azurecr.io/shipelle:v1.0.0"}]},"configuration":`, 1)
		az.ARM[appsPath+"shipelle"] = self
		az.ARM[certID] = certJSON
		az.ARM[appsPath+"hello"] = hello
		az.ARM[appsPath+"data-api"] = serviceJSON
		az.ARM[strings.TrimSuffix(appsPath, "/")] = `{"value":[` + self + "," + serviceJSON + "," + hello + `]}`
		revision := func(name, created string) string {
			return `{"name":"` + name + `","properties":{"active":true,"healthState":"Healthy","runningState":"Running","createdTime":"` + created + `","template":{"containers":[{"name":"hello","image":"` + image + `"}]}}}`
		}
		r1, r2 := revision("hello--r1", "2026-12-01T10:00:00Z"), revision("hello--r2", "2026-12-02T10:00:00Z")
		az.ARM[appsPath+"hello/revisions"] = `{"value":[` + r1 + "," + r2 + `]}`
		az.ARM[appsPath+"hello/revisions/hello--r1"], az.ARM[appsPath+"hello/revisions/hello--r2"] = r1, r2
		for _, p := range []string{"stop", "start", "revisions/hello--r1/restart", "revisions/hello--r2/restart", "revisions/hello--r2/deactivate", "revisions/hello--r1/activate"} {
			az.ARM[appsPath+"hello/"+p] = "{}"
		}
		db.created["orders"] = true
		db.roles["orders"] = map[string]string{"ann@example.com": "reader"}
		e.fv.secrets["hello--fresh"], e.fv.secrets["global--fresh"] = "v", "v"
		e.fv.secrets["fresh--greeting"] = "v"
		e.s.addRelease(t.Context(), "hello", storedRelease{Revision: "hello--r1", Image: "sharedregistry.azurecr.io/shipelle-hello:v0", Digest: newDigest, State: releasePending}, helloTOML)
		tok := e.is.sign("k1", claims(nil))
		for _, c := range calls {
			r.checkPath(t, strings.Split(c.path, "?")[0])
			before := len(az.Writes())
			code, body := e.call(t, r.method(), c.path, tok, c.body)
			writes, images := routeWrites(az.Writes()[before:])
			out[r.pattern] = append(out[r.pattern], routeAnswer{code, body, writes, images})
		}
	}
	return out
}

func TestEveryRouteFollowsTheTableOfTheSpec(t *testing.T) {
	t.Parallel()
	guarded := answersOfRoutes(t, Guard{Before: "staging", Key: newSigningKey(t).Public().(ed25519.PublicKey)})
	open := answersOfRoutes(t, Guard{})
	worked := 0
	for route, answer := range requestTable(t) {
		for i, got := range guarded[route] {
			free := open[route][i]
			if answer != "No" {
				if got.code != 409 || len(got.writes) != 0 || !strings.Contains(got.body, `"code":"guarded"`) || strings.Contains(free.body, "guarded") {
					t.Errorf("%s needs a request: %d %s %v", route, got.code, got.body, got.writes)
				}
				continue
			}
			if got.code != free.code || !slices.Equal(got.writes, free.writes) || strings.Contains(got.body, "guarded") {
				t.Errorf("%s needs no request: %d %s %v, without a guard %d %s %v", route, got.code, got.body, got.writes, free.code, free.body, free.writes)
			}
			if got.code < 400 {
				worked++
			} else {
				t.Logf("%s answers %d in both: %s", route, got.code, got.body)
			}
			for _, image := range got.images {
				if !strings.HasSuffix(image, "@"+newDigest) && !strings.Contains(image, "/web:") && image != "x" {
					t.Errorf("%s writes the image %s", route, image)
				}
			}
		}
	}
	if worked < 35 {
		t.Errorf("only %d calls worked", worked)
	}
}
