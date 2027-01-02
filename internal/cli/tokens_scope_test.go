package cli

import (
	"strings"
	"testing"
)

func TestTokensCreateSecretsScope(t *testing.T) {
	f := newFakeTokenServer(t)
	d := f.deps(map[string]string{"SHIPELLE_TOKEN": "person-token"})
	code, out, errOut := runCmd(d, "tokens", "create", "hello", "--scope", "secrets", "--name", "infisical")
	if code != 0 || out != "shipelledt_0123456789abcdef_SECRET\n" || !strings.Contains(errOut, "secrets token") || !strings.Contains(errOut, "shipelle secrets set, import, unset, list and deploy, never get or export") {
		t.Fatalf("create: %d %q %q", code, out, errOut)
	}
	code, out, errOut = runCmd(d, "tokens", "create", "hello", "--json")
	if code != 0 || !strings.Contains(out, `"scope": "deploy"`) {
		t.Fatalf("default scope: %d %q %q", code, out, errOut)
	}
	code, out, _ = runCmd(d, "tokens", "list", "hello")
	if code != 0 || !strings.Contains(out, "SCOPE") || !strings.Contains(out, "infisical  secrets") || !strings.Contains(out, "ci         deploy") {
		t.Fatalf("list: %d %q", code, out)
	}
	n := len(f.seen)
	if code, _, errOut := runCmd(d, "tokens", "create", "hello", "--scope", "admin"); code != 2 || !strings.Contains(errOut, "deploy, secrets or start-stop") {
		t.Fatalf("bad scope: %d %q", code, errOut)
	}
	if len(f.seen) != n {
		t.Fatalf("a bad scope reached the server: %v", f.seen[n:])
	}
}
