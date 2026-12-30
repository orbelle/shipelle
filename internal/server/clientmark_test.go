package server

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/golang-jwt/jwt/v5"
)

func unmarked(t *testing.T, method, url, tok string) (int, string) {
	t.Helper()
	req, err := http.NewRequest(method, url, strings.NewReader("{}"))
	if err != nil {
		t.Fatal(err)
	}
	if tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	r := do(t, req)
	return r.code, r.body
}

func TestACallWithoutTheMarkIsRefusedOnEveryRoute(t *testing.T) {
	t.Parallel()
	e := newTokenAPI(t)
	e.s.PublicURL = publicURL
	tokens := map[string]string{"nobody": "", "a person": e.person(), "an app's token": e.create(t, "hello", "{}")["token"]}
	e.fv.mu.Lock()
	e.fv.tokens = nil
	e.fv.mu.Unlock()
	e.az.Requests = nil
	e.is.userinfos = 0
	type call struct{ method, path string }
	calls := []call{{"GET", "/v1"}, {"GET", "/v1/"}, {"GET", "/v1/nothing"}, {"GET", "/%76%31/apps"}, {"POST", "/v1/data/attachments"}}
	for _, r := range routeRules {
		if strings.Contains(r.pattern, "/v1/") && r.pattern != "GET /v1/data/attachments" {
			calls = append(calls, call{r.method(), routeWildcard.ReplaceAllString(r.pattern[strings.Index(r.pattern, "/"):], "hello")})
		}
	}
	if !slices.Contains(calls, call{"GET", "/v1/auth/config"}) || len(calls) < 60 {
		t.Fatalf("only %d calls: %v", len(calls), calls)
	}
	for who, tok := range tokens {
		for _, c := range calls {
			e.logs.Reset()
			code, body := unmarked(t, c.method, e.srv.URL+c.path, tok)
			var answer struct{ Error string }
			if err := json.Unmarshal([]byte(body), &answer); err != nil || code != http.StatusForbidden {
				t.Errorf("%s, %s %s: %d %s", who, c.method, c.path, code, body)
			}
			for _, want := range []string{"this server takes calls only from shipelle", "curl -fsSL " + publicURL + "/download/install.sh | bash -s -- --from " + publicURL, "run shipelle update"} {
				if !strings.Contains(answer.Error, want) {
					t.Errorf("%s, %s %s: the message lacks %q: %s", who, c.method, c.path, want, answer.Error)
				}
			}
			var line struct{ Msg, Method, Path, Reason string }
			logs := e.logs.String()
			if err := json.Unmarshal([]byte(logs), &line); err != nil || strings.Count(logs, "\n") != 1 || line.Msg != "denied" || line.Method != c.method || line.Path != strings.Replace(c.path, "%76%31", "v1", 1) || !strings.Contains(line.Reason, ClientHeader) {
				t.Errorf("%s, %s %s: the log is %q", who, c.method, c.path, logs)
			}
			if tok != "" && strings.Contains(logs, tok) {
				t.Errorf("%s, %s %s: the log holds the token", who, c.method, c.path)
			}
		}
	}
	if len(e.az.Requests) != 0 || len(e.fv.tokens) != 0 || e.is.userinfos != 0 {
		t.Errorf("a refused call went on: %d to Azure, %d to the vault, %d to the sign-in", len(e.az.Requests), len(e.fv.tokens), e.is.userinfos)
	}
}

func TestAPublishedServiceNeedsNoMark(t *testing.T) {
	t.Parallel()
	e := newServicesAPI(t)
	e.az.ARM[strings.TrimSuffix(appsPath, "/")] = `{"value":[` + selfJSON + "," + strings.Replace(helloAppJSON, `"Access":"public"`, `"Access":"public","Uses-search-api":"*:reader"`, 1) + "," + searchJSON + `]}`
	const path = "/v1/data/attachments?principal=" + helloOID
	service := e.entraToken(func(c jwt.MapClaims) { c["aud"], c["oid"] = searchAudience, searchOID })
	code, body := unmarked(t, "GET", e.srv.URL+path, service)
	if code != 200 || body != `{"app":"hello","attachments":[{"dataset":"*","role":"reader"}]}`+"\n" {
		t.Errorf("the service: %d %s", code, body)
	}
	if code, body := unmarked(t, "GET", e.srv.URL+path, e.is.sign("k1", claims(nil))); code != 401 {
		t.Errorf("a person: %d %s", code, body)
	}
}

func TestHealthDownloadsAndDashboardNeedNoMark(t *testing.T) {
	t.Parallel()
	dist, _ := newDist(t)
	e := newDashboard(t, func(s *Server) { s.Dist = dist })
	cookie, _ := e.session(t)
	for _, path := range []string{"/healthz", "/download/", "/download/" + installFile, "/download/" + sumsFile, "/", "/apps/web", "/install"} {
		if r := e.do(t, "GET", path, []*http.Cookie{cookie}, nil, ""); r.code != 200 {
			t.Errorf("%s: %d %s", path, r.code, r.body)
		}
	}
}

func TestTheMarkGivesNoRight(t *testing.T) {
	t.Parallel()
	e := newTokenAPI(t)
	other := e.create(t, "other", "{}")["token"]
	for name, c := range map[string]struct {
		tok  string
		code int
		msg  string
	}{
		"missing":       {"", 401, "shipelle login"},
		"wrong":         {"nonsense", 401, "shipelle login"},
		"outsider":      {e.is.sign("k1", claims(outsider)), 403, "shipelle is only for @example.com"},
		"another app's": {other, 403, "other"},
	} {
		if code, body := e.call(t, "GET", "/v1/apps/hello", c.tok, ""); code != c.code || !strings.Contains(body, c.msg) || strings.Contains(body, "takes calls only from shipelle") {
			t.Errorf("%s: %d %s", name, code, body)
		}
	}
}

func TestSettingsDocSaysWhoSendsTheMark(t *testing.T) {
	t.Parallel()
	section := docSection(settingsDoc(t), "Running a server")
	for _, want := range []string{"Every caller of `/v1` must send the header `" + ClientHeader + "`", "exception is a published service", "v0.6.0 or older", "refused until `shipelle update` has run", "The mark is no protection"} {
		if !strings.Contains(section, want) {
			t.Errorf("the section lacks %q", want)
		}
	}
}
