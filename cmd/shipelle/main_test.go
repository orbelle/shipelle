package main

import (
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/orbelle/shipelle/internal/clerkfake"
)

func TestBinary(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "dev")
	if runtime.GOOS == "windows" {
		bin += ".exe"
	}
	build := exec.Command("go", "build", "-ldflags", "-X github.com/orbelle/shipelle/internal/cli.Version=v0.0.0-test", "-o", bin, ".")
	build.Env = append(build.Environ(), "CGO_ENABLED=0")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}

	out, err := exec.Command(bin, "--version").Output()
	if err != nil {
		t.Fatalf("shipelle --version: %v", err)
	}
	if string(out) != "shipelle v0.0.0-test\n" {
		t.Fatalf("shipelle --version printed %q", out)
	}

	out, err = exec.Command(bin, "--help").Output()
	if err != nil {
		t.Fatalf("shipelle --help: %v", err)
	}
	for _, want := range []string{"Usage:", "version", "help"} {
		if !strings.Contains(string(out), want) {
			t.Fatalf("shipelle --help lacks %q: %q", want, out)
		}
	}

	cmd := exec.Command(bin, "nope")
	if err := cmd.Run(); err == nil {
		t.Fatal("shipelle nope: expected a non-zero exit")
	} else if ee, ok := err.(*exec.ExitError); !ok || ee.ExitCode() != 2 {
		t.Fatalf("shipelle nope: %v, want exit 2", err)
	}
}

func buildCLI(t *testing.T) string {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "dev")
	build := exec.Command("go", "build", "-o", bin, ".")
	build.Env = append(build.Environ(), "CGO_ENABLED=0")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}
	return bin
}

const fakeAz = `#!/bin/sh
echo "$@" >> "$AZ_LOG"
exit 1
`

func fakeAzEnv(t *testing.T) (env []string, home, azLog string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the fake az is a shell script")
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "az"), []byte(fakeAz), 0o755); err != nil {
		t.Fatal(err)
	}
	home = t.TempDir()
	azLog = filepath.Join(t.TempDir(), "az.log")
	env = []string{"PATH=" + dir, "HOME=" + home, "XDG_CONFIG_HOME=" + filepath.Join(home, ".config"), "AZ_LOG=" + azLog}
	return env, home, azLog
}

func checkNoAz(t *testing.T, azLog string) {
	t.Helper()
	if got, err := os.ReadFile(azLog); err == nil {
		t.Fatalf("az was run: %q", got)
	}
}

func TestLoginBinaryNeverRunsAz(t *testing.T) {
	env, home, azLog := fakeAzEnv(t)
	w := clerkfake.New(t)
	w.Interval = 1
	w.Device = []string{"authorization_pending", "success"}
	cmd := exec.Command(buildCLI(t), "login", "--json")
	cmd.Env = append(env, "SHIPELLE_SERVER_URL=https://shipelle.example.com", "SHIPELLE_CLERK_ISSUER="+w.Issuer(), "SHIPELLE_CLERK_CLIENT_ID="+clerkfake.ClientID)
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("shipelle login: %v\n%s", err, out)
	}
	path := filepath.Join(home, ".config", "shipelle", "credentials.json")
	if !strings.Contains(string(out), `"user_code":"`+clerkfake.UserCode+`"`) || !strings.Contains(string(out), path) {
		t.Fatalf("output %q", out)
	}
	st, err := os.Stat(path)
	if err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("credentials %v %v", st, err)
	}
	checkNoAz(t, azLog)
	cmd = exec.Command(buildCLI(t), "logout")
	cmd.Env = append(env, "SHIPELLE_SERVER_URL=https://shipelle.example.com", "SHIPELLE_CLERK_ISSUER="+w.Issuer(), "SHIPELLE_CLERK_CLIENT_ID="+clerkfake.ClientID)
	if out, err := cmd.CombinedOutput(); err != nil || !strings.Contains(string(out), "Signed out") {
		t.Fatalf("shipelle logout: %v %q", err, out)
	}
	if _, err := os.Stat(path); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("credentials after logout: %v", err)
	}
	checkNoAz(t, azLog)
}

func TestSignedOutBinary(t *testing.T) {
	env, _, azLog := fakeAzEnv(t)
	cmd := exec.Command(buildCLI(t), "secrets", "list", "web")
	cmd.Env = append(env, "SHIPELLE_SERVER_URL=http://127.0.0.1:1")
	out, err := cmd.CombinedOutput()
	ee, ok := err.(*exec.ExitError)
	if !ok || ee.ExitCode() != 1 {
		t.Fatalf("shipelle secrets list signed out: %v\n%s", err, out)
	}
	if !strings.Contains(string(out), "not signed in: run `shipelle login`") {
		t.Fatalf("output %q", out)
	}
	checkNoAz(t, azLog)
}

func TestOtherEnvRefusedBinary(t *testing.T) {
	env, _, azLog := fakeAzEnv(t)
	cmd := exec.Command(buildCLI(t), "login", "--env", "prd")
	cmd.Env = env
	out, err := cmd.CombinedOutput()
	ee, ok := err.(*exec.ExitError)
	if !ok || ee.ExitCode() != 2 || !strings.Contains(string(out), `no environment "prd"`) || !strings.Contains(string(out), "shipelle env add") {
		t.Fatalf("shipelle login --env prd: %v\n%s", err, out)
	}
	checkNoAz(t, azLog)
}
