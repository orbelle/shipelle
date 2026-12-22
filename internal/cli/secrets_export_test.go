package cli

import (
	"encoding/json"
	"io"
	"strings"
	"testing"
)

func TestSecretsExportDotenvRoundTrips(t *testing.T) {
	f := newFakeServer(t)
	values := map[string]string{
		"web--database-url": "postgres://u:p@h/db?x=1&y=2",
		"web--pem":          "-----BEGIN KEY-----\nline \"two\" \\ end\n-----END KEY-----",
		"web--quoted":       "'starts with a quote'",
		"web--hash":         "#not-a-comment value",
		"web--spaced":       " leading space",
	}
	for k, v := range values {
		f.secrets[k] = v
	}
	code, out, errOut := runSecrets(f.deps(""), "export", "web", "--reveal")
	if code != 0 {
		t.Fatalf("export: %d %q", code, errOut)
	}
	if !strings.HasPrefix(out, "DATABASE_URL=postgres://u:p@h/db?x=1&y=2\n") || !strings.Contains(out, "EXISTING=old-value\n") || !strings.Contains(out, "PEM=\"-----BEGIN KEY-----\\nline") {
		t.Fatalf("dotenv:\n%s", out)
	}
	pairs, err := parseImport(strings.NewReader(out))
	if err != nil {
		t.Fatalf("parse the export: %v", err)
	}
	if len(pairs) != len(values)+1 {
		t.Fatalf("pairs: %v", pairs)
	}
	g := newFakeServer(t)
	delete(g.secrets, "web--existing")
	if code, _, errOut := runSecrets(g.deps(out), "import", "web", "--stage"); code != 0 {
		t.Fatalf("import the export: %d %q", code, errOut)
	}
	for k, v := range values {
		if g.secrets[k] != v {
			t.Errorf("%s: round trip gave %q, want %q", k, g.secrets[k], v)
		}
	}
	if g.secrets["web--existing"] != "old-value" {
		t.Errorf("existing: %q", g.secrets["web--existing"])
	}
	if strings.Contains(errOut, "postgres://") {
		t.Fatal("a value reached stderr")
	}
}

func TestSecretsExportJSONAndGlobal(t *testing.T) {
	f := newFakeServer(t)
	f.secrets["global--log-level"] = "debug"
	code, out, errOut := runSecrets(f.deps(""), "export", "web", "--format", "json", "--reveal")
	var m map[string]string
	if code != 0 || json.Unmarshal([]byte(out), &m) != nil || m["EXISTING"] != "old-value" || len(m) != 1 {
		t.Fatalf("json: %d %q %q", code, out, errOut)
	}
	code, out, errOut = runSecrets(f.deps(""), "export", "--global", "--reveal")
	if code != 0 || out != "LOG_LEVEL=debug\n" {
		t.Fatalf("global: %d %q %q", code, out, errOut)
	}
	if f.actions[len(f.actions)-1] != "GET global/secrets-export" {
		t.Fatalf("actions: %v", f.actions)
	}
}

func TestSecretsExportRefusals(t *testing.T) {
	f := newFakeServer(t)
	code, out, errOut := runSecrets(f.deps(""), "export", "web")
	if code != 2 || out != "" || !strings.Contains(errOut, "--reveal") {
		t.Fatalf("off a terminal without --reveal: %d %q %q", code, out, errOut)
	}
	f.env = map[string]string{"SHIPELLE_NO_REVEAL": "1"}
	code, out, errOut = runSecrets(f.deps(""), "export", "web", "--reveal")
	if code != 2 || out != "" || !strings.Contains(errOut, "SHIPELLE_NO_REVEAL") {
		t.Fatalf("SHIPELLE_NO_REVEAL: %d %q %q", code, out, errOut)
	}
	f.env = nil
	for _, args := range [][]string{{"export"}, {"export", "web", "api"}, {"export", "--global", "web"}} {
		if code, _, _ := runSecrets(f.deps(""), args...); code != 2 {
			t.Errorf("%v: %d", args, code)
		}
	}
	if code, _, errOut := runSecrets(f.deps(""), "export", "web", "--format", "yaml", "--reveal"); code != 2 || !strings.Contains(errOut, "dotenv or json") {
		t.Fatalf("format: %d %q", code, errOut)
	}
	if len(f.requests) != 0 {
		t.Fatalf("requests made: %v", f.requests)
	}
	d := f.deps("")
	d.isTerminal = func(io.Writer) bool { return true }
	if code, out, _ := runSecrets(d, "export", "web"); code != 0 || out != "EXISTING=old-value\n" {
		t.Fatalf("at a terminal: %d %q", code, out)
	}
}

func TestSecretsExportServerRefusal(t *testing.T) {
	f := newFakeServer(t)
	f.status = 403
	code, out, errOut := runSecrets(f.deps(""), "export", "web", "--reveal")
	if code != 1 || out != "" || !strings.Contains(errOut, "secrets export web") {
		t.Fatalf("server refusal: %d %q %q", code, out, errOut)
	}
}

func TestImportUnquotes(t *testing.T) {
	pairs, err := parseImport(strings.NewReader("A='single $HOME \\n'\nB=\"line\\nnext \\\"q\\\"\"\nC=plain \"inner\" quotes\nD=\"\n"))
	if err != nil {
		t.Fatal(err)
	}
	want := [][2]string{{"A", "single $HOME \\n"}, {"B", "line\nnext \"q\""}, {"C", "plain \"inner\" quotes"}, {"D", "\""}}
	if len(pairs) != len(want) {
		t.Fatalf("pairs: %q", pairs)
	}
	for i := range want {
		if pairs[i] != want[i] {
			t.Errorf("%d: %q, want %q", i, pairs[i], want[i])
		}
	}
	if _, err := parseImport(strings.NewReader("A=\"bad \\q\"\n")); err == nil || !strings.Contains(err.Error(), "line 1") {
		t.Fatalf("bad escape: %v", err)
	}
}

func TestSecretsImportWithAPIToken(t *testing.T) {
	f := newFakeServer(t)
	f.env = map[string]string{"SHIPELLE_API_TOKEN": "shipelledt_0123456789abcdef_secretsTokenForThePipelineXXXXXXXXXXXXXXX"}
	d := f.deps("API_KEY=from-infisical\n")
	d.serverTokens = nil
	if code, _, errOut := runSecrets(d, "import", "web", "--stage"); code != 0 {
		t.Fatalf("import with a token: %d %q", code, errOut)
	}
	if f.secrets["web--api-key"] != "from-infisical" {
		t.Fatalf("stored %v", f.secrets)
	}
	for _, tok := range f.tokens {
		if tok != "Bearer shipelledt_0123456789abcdef_secretsTokenForThePipelineXXXXXXXXXXXXXXX" {
			t.Fatalf("sent %q, not the token", tok)
		}
	}
}
