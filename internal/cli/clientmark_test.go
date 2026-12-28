package cli

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/orbelle/shipelle/internal/client"
)

func TestEveryKindOfCallCarriesTheMark(t *testing.T) {
	stampVersion(t, "v1.2.3")
	for name, sign := range map[string][2]string{
		"deploy token":     {APITokenEnv, "shipelledt_0123456789abcdef_deploy"},
		"secrets token":    {APITokenEnv, "shipelledt_0123456789abcdef_secrets"},
		"agent credential": {"SHIPELLE_TOKEN", "agent-credential"},
	} {
		t.Run(name, func(t *testing.T) {
			var mu sync.Mutex
			marks := map[string]string{}
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/healthz" {
					_, _ = w.Write([]byte(`{"status":"ok","env":"dev"}`))
					return
				}
				mu.Lock()
				marks[r.Method+" "+r.URL.Path+" "+r.Header.Get("Authorization")] = r.Header.Get(client.ClientHeader)
				mu.Unlock()
				w.WriteHeader(http.StatusForbidden)
				_, _ = w.Write([]byte(`{"error":"no"}`))
			}))
			t.Cleanup(srv.Close)
			vars := map[string]string{ServerURLEnv: srv.URL, sign[0]: sign[1]}
			d := deps{stdin: strings.NewReader("x"), http: srv.Client(), getenv: func(k string) string { return vars[k] }, stdinTerminal: func() bool { return false }}
			for _, args := range [][]string{{"apps"}, {"secrets", "set", "web", "key"}, {"exec", "web", "--", "id"}, {"db", "connect", "notes"}, {"login"}} {
				if code, _, errOut := runCmd(d, args...); code == 0 || !strings.Contains(errOut, "no") {
					t.Errorf("%v: %d %q", args, code, errOut)
				}
			}
			c, _, err := secretsClient(d, "")
			if err != nil {
				t.Fatal(err)
			}
			local := httptest.NewServer(proxyHandler(c, "data-api", "web", io.Discard))
			defer local.Close()
			resp, err := http.Get(local.URL + "/whoami")
			if err != nil {
				t.Fatal(err)
			}
			resp.Body.Close()
			signed := " Bearer " + sign[1]
			for _, want := range []string{"GET /v1/apps" + signed, "PUT /v1/apps/web/secrets/key" + signed, "GET /v1/apps/web/exec" + signed, "GET /v1/databases/notes/connect" + signed, "GET /v1/proxy/data-api/web/whoami" + signed, "GET /v1/auth/config "} {
				if got := marks[want]; got != "v1.2.3" {
					t.Errorf("%s: the mark is %q, of %v", want, got, marks)
				}
			}
		})
	}
}

func TestPipelineHelpSaysWhoSendsTheMark(t *testing.T) {
	_, text, _ := strings.Cut(topicText("deploy"), "## Deploy from a pipeline")
	text, _, _ = strings.Cut(text, "\n## ")
	for _, want := range []string{"Every caller of the shipelle server's `/v1` routes must send the header `" + client.ClientHeader + "`, a published service excepted", "v0.6.0 or older", "until it is updated", "The mark is no protection"} {
		if !strings.Contains(text, want) {
			t.Errorf("the help on pipelines lacks %q", want)
		}
	}
}

func TestAccessHelpSaysWhatAnAgentWithoutTheMarkGets(t *testing.T) {
	want := "every `/v1` API route (401, or 403 without the header `" + client.ClientHeader + "`)"
	if !strings.Contains(topicText("access"), want) {
		t.Errorf("the help on access lacks %q", want)
	}
}
