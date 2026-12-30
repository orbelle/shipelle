package leftovers

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestThePackagesWithAFixtureLeaveNothing(t *testing.T) {
	docker, err := exec.LookPath("docker")
	if err != nil {
		t.Skip("docker is not installed")
	}
	bin, tmp := t.TempDir(), t.TempDir()
	started := filepath.Join(bin, "started")
	standin := `#!/bin/sh
[ "$1" = run ] || exec "$REAL_DOCKER" "$@"
out=$("$REAL_DOCKER" "$@") || exit
echo "$out" | tee -a "$STARTED"
`
	if err := os.WriteFile(filepath.Join(bin, "docker"), []byte(standin), 0o755); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("go", "test", "-count=1", "-p=1",
		"-run=^(TestCLIDoesNotReachAzure|TestPGStoreRoundTrip|TestCreateIdempotent|TestDBConnectIntegrationReader)$",
		"./internal/cli", "./internal/dashback", "./internal/pgadmin", "./internal/server")
	cmd.Dir = filepath.Join("..", "..")
	cmd.Env = append(os.Environ(), "PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"), "TMPDIR="+tmp, "REAL_DOCKER="+docker, "STARTED="+started)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Errorf("%v: %s", err, out)
	}
	left, err := os.ReadDir(tmp)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range left {
		t.Errorf("the temporary folder holds %s", e.Name())
	}
	_ = exec.Command("chmod", "-R", "u+w", tmp).Run()
	b, err := os.ReadFile(started)
	if err != nil {
		t.Fatal(err)
	}
	ids := strings.Fields(string(b))
	if len(ids) != 3 {
		t.Errorf("%d containers were started, want one for each of dashback, pgadmin and server", len(ids))
	}
	for _, id := range ids {
		out, err := exec.Command(docker, "ps", "-a", "-q", "--filter", "id="+id).CombinedOutput()
		if err != nil || strings.TrimSpace(string(out)) != "" {
			t.Errorf("container %s is left: %v %s", id, err, out)
		}
	}
}
