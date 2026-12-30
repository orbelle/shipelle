package cli

import (
	"bytes"
	"net/http"
	"strings"
	"testing"
)

func TestHelpSecretsNamesExportRoutes(t *testing.T) {
	text := topicText("secrets")
	for _, want := range []string{"shipelle secrets export", "--reveal", "--format dotenv", "SHIPELLE_NO_REVEAL", "**Backup:**", "**Infisical to shipelle:**", "**Shipelle to Infisical:**", "--scope secrets", "infisical export", "shipelle secrets import"} {
		if !strings.Contains(text, want) {
			t.Errorf("shipelle help secrets lacks %q", want)
		}
	}
}

func TestHelpSaysWhatADeployDoesWithASecretThatIsNotThere(t *testing.T) {
	for topic, wants := range map[string][]string{
		"secrets": {"What a deploy does with a secret that is not there", "up to 60 seconds", "up to 20 seconds", "run the same command again before you deploy", "A secret that was removed is left out"},
		"deploy":  {"names the secrets that the app was given", "cannot be read makes the deploy fail with its name"},
	} {
		for _, want := range wants {
			if !strings.Contains(topicText(topic), want) {
				t.Errorf("shipelle help %s lacks %q", topic, want)
			}
		}
	}
	var usage bytes.Buffer
	secretsUsage(&usage)
	if !strings.Contains(usage.String(), "a deploy gives the app every stored secret, or fails with the name") {
		t.Errorf("the usage says nothing of it: %s", usage.String())
	}
}

func TestSecretsSetIsNoSuccessWhenADeployCouldLeaveItOut(t *testing.T) {
	const said = "secret key of web is stored, but the Key Vault did not list it within 1m0s, so a deploy could still leave it out: run the same command again before you deploy"
	for _, more := range [][]string{{"--stage"}, {"--stage", "--json"}, nil} {
		f := newFakeServer(t)
		next := f.srv.Config.Handler
		f.srv.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodPut {
				w.WriteHeader(http.StatusServiceUnavailable)
				_, _ = w.Write([]byte(`{"error":"` + said + `"}`))
				return
			}
			next.ServeHTTP(w, r)
		})
		code, out, errOut := runSecrets(f.deps("v4lue"), append([]string{"set", "web", "KEY"}, more...)...)
		if code != 1 || out != "" || !strings.Contains(errOut, said) || strings.Contains(errOut, "v4lue") || strings.Contains(strings.Join(f.actions, " "), "secrets/deploy") {
			t.Errorf("%v: %d %q %q %v", more, code, out, errOut, f.actions)
		}
	}
}

func TestSecretsDeployNamesTheSecretsThatTheAppWasGiven(t *testing.T) {
	code, out, errOut := runSecrets(newFakeServer(t).deps(""), "deploy", "web", "--json")
	if code != 0 || !strings.Contains(out, "\"secrets\": [\n    \"existing\"\n  ]") {
		t.Errorf("%d %q %q", code, out, errOut)
	}
}
