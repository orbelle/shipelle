package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func helloWithRelease(t *testing.T, argv string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(exampleDir, "deploy", "app.toml"))
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "deploy", "hello.toml")
	writeFile(t, path, string(raw)+"\n[deploy]\nrelease_command = "+argv+"\n")
	return path
}

func TestConfigShowsReleaseCommand(t *testing.T) {
	path := helloWithRelease(t, `["/hello", "migrate", "--to", "a b"]`)
	code, out, errOut := runShipelle("config", "--config", path)
	if code != 0 || !strings.Contains(out, "release   /hello migrate --to \"a b\"\n") {
		t.Fatalf("shipelle config: %d %q %q", code, out, errOut)
	}
	code, out, _ = runShipelle("config", "--config", path, "--json")
	if code != 0 || !strings.Contains(out, `"release_command": [`) {
		t.Fatalf("shipelle config --json: %d %q", code, out)
	}
	if _, out, _ := runShipelle("config", "--dir", exampleDir); strings.Contains(out, "release") {
		t.Fatalf("shipelle config shows a release command the file lacks: %q", out)
	}
	if _, out, _ := runShipelle("schema"); !strings.Contains(out, `"release_command"`) {
		t.Fatal("shipelle schema lacks release_command")
	}
}

func TestDeployFailureNamesReleaseCommand(t *testing.T) {
	f := newFakeDeploy(t, "Unhealthy")
	f.state = "Failed"
	code, _, errOut := runDeploy(f.deps(), "--config", helloWithRelease(t, `["/bin/false"]`), "--tag", "v0.1.0")
	if code != 1 || !strings.Contains(errOut, "rolled back: revision hello--dk serves all traffic; hello--d1 is deactivated; its release command runs first in each replica, so it may have failed or not finished (shipelle logs hello)") {
		t.Fatalf("%d %q", code, errOut)
	}
	if len(f.bodies) != 1 || !strings.Contains(f.bodies[0]["config"], `release_command = ["/bin/false"]`) {
		t.Fatalf("the server did not get the release command: %v", f.bodies)
	}
}

func TestSkillAndHelpDocumentReleaseCommand(t *testing.T) {
	_, help, _ := runShipelle("help", "deploy")
	skill := skillText()
	for _, want := range []string{"Release command, as fly [deploy] release_command", "release_command = [\"/app\", \"migrate\"]"} {
		if !strings.Contains(help, want) || !strings.Contains(skill, want) {
			t.Errorf("shipelle help deploy or shipelle --skill lacks %q", want)
		}
	}
}
