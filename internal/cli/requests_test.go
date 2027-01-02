package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/orbelle/shipelle/internal/clerkfake"
)

const (
	guardDigest = "sha256:2222222222222222222222222222222222222222222222222222222222222222"
	guardEnds   = "2027-01-03T00:00:00Z"
	openRequest = `{"id":"web-0123abcd","app":"web","digest":"` + guardDigest + `","image":"reg/web:v1","by":"dev@example.com","made":"2027-01-02T00:00:00Z","ends":"` + guardEnds + `","configSHA256":"c0ff","proof":{"env":"staging","revision":"web--d7","made":"2027-01-01T00:00:00Z","ends":"` + guardEnds + `"}}`
)

type guardPair struct {
	*machine
	before, guarded *namedServer
	mu              sync.Mutex
	proofAnswer     string
	proofCode       int
	deploys         []map[string]any
	calls           []string
	tokens          map[string][]string
	dir             string
}

func (p *guardPair) watch(s *namedServer) {
	s.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p.mu.Lock()
		defer p.mu.Unlock()
		call := r.Method + " " + r.URL.Path
		if tok := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "); tok != "" {
			p.calls = append(p.calls, s.name+" "+call)
			p.tokens[s.name] = append(p.tokens[s.name], tok)
		}
		switch s.name + " " + call {
		case "staging POST /v1/apps/web/proof":
			w.WriteHeader(p.proofCode)
			_, _ = io.WriteString(w, p.proofAnswer)
		case "prod POST /v1/apps/web/deploy":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			p.deploys = append(p.deploys, body)
			if body["proof"] != theProof {
				w.WriteHeader(http.StatusConflict)
				_, _ = fmt.Fprintf(w, `{"error":"env prod is guarded: the proof is not valid; no request is made","code":"guarded","before":"staging","digest":"%s"}`, guardDigest)
				return
			}
			_, _ = io.WriteString(w, `{"env":"prod","app":"web","image":"reg/web:v1","request":`+openRequest+`}`)
		default:
			s.serve(w, r)
		}
	})
}

func newGuardPair(t *testing.T) *guardPair {
	p := &guardPair{machine: newMachine(t), before: newNamedServer(t, "staging"), guarded: newNamedServer(t, "prod"), tokens: map[string][]string{}, proofCode: http.StatusOK, dir: t.TempDir()}
	p.proofAnswer = `{"env":"staging","for":"prod","app":"web","digest":"` + guardDigest + `","proof":"` + theProof + `"}`
	writeFile(t, filepath.Join(p.dir, "deploy", "app.toml"), webToml)
	for _, s := range []*namedServer{p.before, p.guarded} {
		p.ok("env", "add", s.URL)
		p.ok("login", "--env", s.name)
		p.watch(s)
	}
	return p
}

func (p *guardPair) forget() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.deploys, p.calls, p.tokens = nil, nil, map[string][]string{}
}

func (p *guardPair) deploy(more ...string) (int, string, string) {
	p.forget()
	return p.run("", append([]string{"deploy", "--dir", p.dir, "--tag", "v1", "--env", "prod"}, more...)...)
}

func TestADeployToAGuardedEnvironmentGetsTheProofAndAsks(t *testing.T) {
	p := newGuardPair(t)
	p.vars["SHIPELLE_API_TOKEN"] = "shipelledt_0123456789abcdef_SECRET"
	code, out, errOut := p.deploy()
	if code != 0 {
		t.Fatalf("%d %q %q", code, out, errOut)
	}
	for _, want := range []string{"request  web-0123abcd\n", "digest   " + guardDigest + "\n", "ends     " + guardEnds + "\n", nothingYet, notApprovable} {
		if !strings.Contains(out, want) {
			t.Errorf("the output lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "deployed web") {
		t.Errorf("the output speaks of a deploy:\n%s", out)
	}
	if want := []string{"prod POST /v1/apps/web/deploy", "staging POST /v1/apps/web/proof", "prod POST /v1/apps/web/deploy"}; !slices.Equal(p.calls, want) {
		t.Errorf("calls %v, want %v", p.calls, want)
	}
	if _, sent := p.deploys[0]["proof"]; sent {
		t.Error("the first call names a proof")
	}
	if got := p.tokens["staging"]; len(got) != 1 || got[0] == p.vars["SHIPELLE_API_TOKEN"] || slices.Contains(p.tokens["prod"], got[0]) {
		t.Error("the environment before did not get its own kept sign-in and nothing else")
	}
	if got := p.tokens["prod"]; len(got) != 2 || got[0] != p.vars["SHIPELLE_API_TOKEN"] {
		t.Error("the guarded environment did not get the token of the pipeline")
	}
	code, out, errOut = p.deploy("--json")
	var got struct {
		Request, Digest, Note, App, Env string
		Ends                            time.Time
		Deployed                        *bool
	}
	if err := json.Unmarshal([]byte(out), &got); code != 0 || err != nil || got.Request != "web-0123abcd" || got.Digest != guardDigest || got.Ends.Format(time.RFC3339) != guardEnds || got.Deployed == nil || *got.Deployed || !strings.Contains(got.Note, nothingYet) || got.App != "web" || got.Env != "prod" {
		t.Errorf("--json: %d %v %s %s", code, err, out, errOut)
	}
}

func TestTheProofOfAFileIsSentAsItIs(t *testing.T) {
	p := newGuardPair(t)
	file := filepath.Join(t.TempDir(), "proof")
	writeFile(t, file, theProof+"\n")
	if code, out, errOut := p.deploy("--proof", file); code != 0 || !strings.Contains(out, "web-0123abcd") || !slices.Equal(p.calls, []string{"prod POST /v1/apps/web/deploy"}) {
		t.Errorf("%d %q %q, calls %v", code, out, errOut, p.calls)
	}
	writeFile(t, file, "ey.other.proof")
	if code, out, errOut := p.deploy("--proof", file); code != 1 || out != "" || !strings.Contains(errOut, "the proof is not valid") || len(p.calls) != 1 {
		t.Errorf("a refused proof: %d %q %q, calls %v", code, out, errOut, p.calls)
	}
	writeFile(t, file, " \n")
	for name, want := range map[string]string{file: "holds no health proof", file + "-none": "no such file"} {
		if code, out, errOut := p.deploy("--proof", name); code != 1 || out != "" || !strings.Contains(errOut, want) || len(p.calls) != 0 {
			t.Errorf("%s: %d %q %q, calls %v", name, code, out, errOut, p.calls)
		}
	}
}

func TestWithoutAProofFromTheEnvironmentBeforeNothingIsAsked(t *testing.T) {
	refused := func(t *testing.T, p *guardPair, want string) {
		t.Helper()
		code, out, errOut := p.deploy()
		if code != 1 || out != "" || !strings.Contains(errOut, want) || !strings.Contains(errOut, "No request is made") || !strings.Contains(errOut, "env staging") {
			t.Errorf("%d %q %q, want %q", code, out, errOut, want)
		}
		if len(p.deploys) != 1 {
			t.Errorf("%d deploys were asked for", len(p.deploys))
		}
	}
	t.Run("not healthy there", func(t *testing.T) {
		p := newGuardPair(t)
		p.proofCode, p.proofAnswer = http.StatusConflict, `{"error":"no health proof for web: it is stopped"}`
		refused(t, p, "it is stopped")
	})
	t.Run("no such app there", func(t *testing.T) {
		p := newGuardPair(t)
		p.proofCode, p.proofAnswer = http.StatusNotFound, `{"error":"none"}`
		refused(t, p, "it has no app web")
	})
	t.Run("not signed in there", func(t *testing.T) {
		p := newGuardPair(t)
		p.ok("logout", "--env", "staging")
		p.vars["SHIPELLE_TOKEN"] = "a-token-of-prod"
		refused(t, p, "shipelle login")
		if len(p.tokens["staging"]) != 0 {
			t.Error("the environment before was sent the token of another one")
		}
	})
	t.Run("not known here", func(t *testing.T) {
		p := newGuardPair(t)
		p.ok("env", "remove", "staging")
		refused(t, p, `no environment "staging"`)
	})
}

func TestADeployThatIsNotGuardedMakesTheSameCalls(t *testing.T) {
	p := newGuardPair(t)
	p.guarded.Config.Handler = http.HandlerFunc(p.guarded.serve)
	p.guarded.reset()
	p.forget()
	out := p.ok("deploy", "--dir", p.dir, "--tag", "v1", "--env", "prod", "--no-wait")
	calls, _, bodies := p.guarded.seen()
	deploys := 0
	for i, c := range calls {
		if c == "POST /v1/apps/web/deploy" {
			deploys++
			if strings.Contains(bodies[i], "proof") {
				t.Errorf("the call names a proof: %s", bodies[i])
			}
		}
	}
	if deploys != 1 || len(p.calls) != 0 || strings.Contains(out, "request") {
		t.Errorf("%d deploys, calls of staging %v, output %q", deploys, p.calls, out)
	}
}

func requestsServer(t *testing.T, list string) deps {
	t.Helper()
	srv := newNamedHealthServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "GET /v1/requests":
			if list == "" {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			_, _ = io.WriteString(w, list)
		case "GET /v1/requests/web-0123abcd":
			_, _ = io.WriteString(w, `{"env":"dev","request":`+openRequest+`,"changes":{"from":"web--d1","lines":["- access = \"private\"","+ access = \"public\""]}}`)
		case "GET /v1/requests/web-same":
			_, _ = io.WriteString(w, `{"env":"dev","request":`+openRequest+`,"changes":{"from":"web--d1","lines":[]}}`)
		case "GET /v1/requests/web-first":
			_, _ = io.WriteString(w, `{"env":"dev","request":`+openRequest+`,"changes":{"from":"","lines":["+ port = 8080"]}}`)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	return httptestDeps(srv, map[string]string{"SHIPELLE_TOKEN": clerkfake.Email, "SHIPELLE_SERVER_URL": srv.URL})
}

func TestRequestsListsTheOpenOnesAndShowsOne(t *testing.T) {
	d := requestsServer(t, `{"env":"dev","guarded":true,"requests":[`+openRequest+`]}`)
	code, out, errOut := runCmd(d, "requests")
	if code != 0 || !strings.Contains(out, "web-0123abcd") || !strings.Contains(out, guardDigest) || !strings.Contains(out, "dev@example.com") || !strings.Contains(out, guardEnds) {
		t.Errorf("%d %q %q", code, out, errOut)
	}
	code, out, errOut = runCmd(d, "requests", "web-0123abcd")
	for _, want := range []string{guardDigest, "asked by  dev@example.com", "env staging says that its revision web--d7", "until " + guardEnds, "from that of web--d1", "- access = \"private\"\n+ access = \"public\"\n"} {
		if code != 0 || !strings.Contains(out, want) {
			t.Errorf("%d: no %q in %q %q", code, want, out, errOut)
		}
	}
	for id, want := range map[string]string{"web-same": "is the same as that of web--d1", "web-first": "all of it is new:\n+ port = 8080"} {
		if code, out, errOut := runCmd(d, "requests", id); code != 0 || !strings.Contains(out, want) {
			t.Errorf("%s: %d %q %q", id, code, out, errOut)
		}
	}
	var list struct {
		Guarded  bool
		Requests []struct{ ID, Digest string }
	}
	if code, out, _ := runCmd(d, "requests", "--json"); code != 0 || json.Unmarshal([]byte(out), &list) != nil || !list.Guarded || len(list.Requests) != 1 || list.Requests[0].ID != "web-0123abcd" {
		t.Errorf("--json: %d %q", code, out)
	}
	var one struct {
		Request struct{ ID string }
		Changes struct{ Lines []string }
	}
	if code, out, _ := runCmd(d, "requests", "web-0123abcd", "--json"); code != 0 || json.Unmarshal([]byte(out), &one) != nil || one.Request.ID != "web-0123abcd" || len(one.Changes.Lines) != 2 {
		t.Errorf("one with --json: %d %q", code, out)
	}
	if code, out, errOut := runCmd(d, "requests", "web-gone"); code != 1 || out != "" || !strings.Contains(errOut, "no request web-gone is open") {
		t.Errorf("a request that ended: %d %q %q", code, out, errOut)
	}
	if code, _, _ := runCmd(d, "requests", "a", "b"); code != 2 {
		t.Errorf("two IDs: %d", code)
	}
}

func TestRequestsSaysWhyThereIsNone(t *testing.T) {
	for list, want := range map[string]string{
		`{"env":"dev","guarded":true,"requests":[]}`:  "no request is open",
		`{"env":"dev","guarded":false,"requests":[]}`: "is not guarded",
	} {
		if code, out, errOut := runCmd(requestsServer(t, list), "requests"); code != 0 || !strings.Contains(out, want) {
			t.Errorf("%s: %d %q %q", list, code, out, errOut)
		}
	}
	if code, out, errOut := runCmd(requestsServer(t, ""), "requests"); code != 1 || out != "" || !strings.Contains(errOut, "needs a newer shipelle server release") {
		t.Errorf("an older server: %d %q %q", code, out, errOut)
	}
}
