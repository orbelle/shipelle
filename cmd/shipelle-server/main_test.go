package main

import (
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/orbelle/shipelle/internal/server"
)

func TestRunRefusesToStartNamingEveryMissingSetting(t *testing.T) {
	var stderr strings.Builder
	if code := run(func(string) string { return "" }, &stderr); code != 2 {
		t.Fatalf("exit %d, want 2: %s", code, stderr.String())
	}
	out := stderr.String()
	for _, name := range server.RequiredSettings() {
		if !strings.Contains(out, name) {
			t.Errorf("the refusal does not name %s: %s", name, out)
		}
	}
	if !strings.Contains(out, server.SettingsDoc) {
		t.Errorf("the refusal does not point at %s: %s", server.SettingsDoc, out)
	}
}

func TestRunNamesOnlyTheMissingSettings(t *testing.T) {
	set := map[string]string{}
	for _, name := range server.RequiredSettings() {
		set[name] = "x"
	}
	set["SHIPELLE_SERVER_PUBLIC_URL"] = ""
	set["SHIPELLE_SERVER_REGISTRY"] = ""
	var stderr strings.Builder
	if code := run(func(k string) string { return set[k] }, &stderr); code != 2 {
		t.Fatalf("exit %d, want 2: %s", code, stderr.String())
	}
	out := stderr.String()
	if !strings.Contains(out, "SHIPELLE_SERVER_PUBLIC_URL, SHIPELLE_SERVER_REGISTRY") {
		t.Errorf("the refusal does not name both missing settings: %s", out)
	}
	if strings.Contains(out, "SHIPELLE_SERVER_VAULT_URL") {
		t.Errorf("the refusal names a setting that is set: %s", out)
	}
}

func TestRunRefusesToStartWithASandboxLimitThatIsNotValid(t *testing.T) {
	for _, name := range []string{server.SandboxMaxCountSetting, server.SandboxMaxCPUSetting, server.SandboxMaxMemorySetting} {
		set := map[string]string{name: "0"}
		for _, required := range server.RequiredSettings() {
			set[required] = "x"
		}
		var stderr strings.Builder
		if code := run(func(k string) string { return set[k] }, &stderr); code != 2 || !strings.Contains(stderr.String(), name) {
			t.Errorf("%s: exit %d, %s", name, code, stderr.String())
		}
	}
}

func startLog(t *testing.T, people string) string {
	t.Helper()
	set := map[string]string{"SHIPELLE_SERVER_DEPLOYERS": people}
	for _, name := range server.RequiredSettings() {
		set[name] = "x"
	}
	set["SHIPELLE_SERVER_ADDR"] = "no-port"
	path := filepath.Join(t.TempDir(), "log")
	out, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer out.Close()
	stdout := os.Stdout
	os.Stdout = out
	defer func() { os.Stdout = stdout }()
	var stderr strings.Builder
	if code := run(func(k string) string { return set[k] }, &stderr); code != 1 || !strings.Contains(stderr.String(), "no-port") {
		t.Fatalf("exit %d: %s", code, stderr.String())
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestRunLogsWhatEveryoneMayDoWithoutAList(t *testing.T) {
	want := "SHIPELLE_SERVER_DEPLOYERS is unset: " + server.EveryoneMay
	if log := startLog(t, ""); !strings.Contains(log, want) {
		t.Errorf("the log does not say %q:\n%s", want, log)
	}
	if log := startLog(t, "ann@example.com=admin"); strings.Contains(log, "SHIPELLE_SERVER_DEPLOYERS") {
		t.Errorf("the log speaks of an unset list:\n%s", log)
	}
}

func TestALimitThatCannotBeReadStopsTheStart(t *testing.T) {
	for _, entry := range []string{"bob@example.com=deployer:", "bob@example.com=deployer:web*", "agent:deploy-bot=deployer:global", "bob@example.com=deployer:own-app", "bob@example.com=reader:web+web", "bob@example.com=admin:web", "bob@example.com=deployer:" + strings.Repeat("web+", 100) + "web"} {
		set := map[string]string{"SHIPELLE_SERVER_DEPLOYERS": "ann@example.com=admin," + entry, "CONTAINER_APP_NAME": "own-app"}
		for _, name := range server.RequiredSettings() {
			set[name] = "x"
		}
		var stderr strings.Builder
		code := run(func(k string) string { return set[k] }, &stderr)
		if out := stderr.String(); code != 2 || strings.Count(out, "\n") != 1 || !strings.Contains(out, "SHIPELLE_SERVER_DEPLOYERS") || !strings.Contains(out, entry) {
			t.Errorf("%s: exit %d: %s", entry, code, out)
		}
	}
}

func TestSharedImagesThatCannotBeReadStopTheStart(t *testing.T) {
	for _, raw := range []string{",", "apps/base,", "apps/*", "apps/base:v1", "Apps/base", "apps/base,apps/base", "x/apps/base", strings.Repeat("a/b,", 100) + "a/b"} {
		set := map[string]string{"SHIPELLE_SERVER_SHARED_IMAGES": raw}
		for _, name := range server.RequiredSettings() {
			set[name] = "x"
		}
		var stderr strings.Builder
		code := run(func(k string) string { return set[k] }, &stderr)
		if out := stderr.String(); code != 2 || strings.Count(out, "\n") != 1 || !strings.Contains(out, "SHIPELLE_SERVER_SHARED_IMAGES") {
			t.Errorf("%s: exit %d: %s", raw, code, out)
		}
	}
}

func TestAnEnvironmentBeforeThatCannotBeReadStopsTheStart(t *testing.T) {
	for _, c := range []struct{ setting, raw string }{{server.EnvBeforeSetting, "Not An Env"}, {server.EnvBeforeKeySetting, "no-key"}} {
		set := map[string]string{c.setting: c.raw}
		for _, name := range server.RequiredSettings() {
			set[name] = "x"
		}
		var stderr strings.Builder
		code := run(func(k string) string { return set[k] }, &stderr)
		if out := stderr.String(); code != 2 || strings.Count(out, "\n") != 1 || !strings.Contains(out, c.setting+" ") {
			t.Errorf("%s: exit %d: %s", c.setting, code, out)
		}
	}
}

func TestARefusedClientIsToldTheServersOwnAddress(t *testing.T) {
	free, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := free.Addr().String()
	free.Close()
	set := map[string]string{}
	for _, name := range server.RequiredSettings() {
		set[name] = "x"
	}
	set["SHIPELLE_SERVER_ADDR"], set["SHIPELLE_SERVER_PUBLIC_URL"] = addr, "https://shipelle.example.com"
	var stderr strings.Builder
	done := make(chan int, 1)
	go func() { done <- run(func(k string) string { return set[k] }, &stderr) }()
	var resp *http.Response
	for deadline := time.Now().Add(30 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if resp, err = http.Get("http://" + addr + "/v1/auth/config"); err == nil {
			break
		}
		select {
		case code := <-done:
			t.Fatalf("exit %d: %s", code, stderr.String())
		default:
		}
		if time.Now().After(deadline) {
			t.Fatal(err)
		}
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden || !strings.Contains(string(body), "curl -fsSL https://shipelle.example.com/download/install.sh | bash -s -- --from https://shipelle.example.com") {
		t.Errorf("a call without the mark: %d %s", resp.StatusCode, body)
	}
	if err := syscall.Kill(os.Getpid(), syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	if code := <-done; code != 0 {
		t.Errorf("exit %d: %s", code, stderr.String())
	}
}

func TestTheStartKeepsThePullIdentityFromAnAppInsideALimit(t *testing.T) {
	const pull = "/subscriptions/x/resourceGroups/x/providers/Microsoft.ManagedIdentity/userAssignedIdentities/pull"
	patched := make(chan string, 1)
	var once sync.Once
	azure := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/msi":
			_ = json.NewEncoder(w).Encode(map[string]string{"access_token": "t", "expires_on": "4102444800", "resource": r.URL.Query().Get("resource"), "token_type": "Bearer"})
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/containerApps"):
			_, _ = io.WriteString(w, `{"value":[{"name":"web","tags":{"ManagedBy":"shipelle"},"properties":{"configuration":{"registries":[{"identity":"`+pull+`"}]}}}]}`)
		case r.Method == http.MethodPatch && strings.HasSuffix(r.URL.Path, "/containerApps/web"):
			b, _ := io.ReadAll(r.Body)
			once.Do(func() { patched <- string(b) })
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer azure.Close()
	t.Setenv("IDENTITY_ENDPOINT", azure.URL+"/msi")
	t.Setenv("IDENTITY_HEADER", "h")
	set := map[string]string{}
	for _, name := range server.RequiredSettings() {
		set[name] = "x"
	}
	set["SHIPELLE_SERVER_ADDR"], set["SHIPELLE_SERVER_ARM_URL"] = "127.0.0.1:0", azure.URL
	set["SHIPELLE_SERVER_VAULT_URL"] = azure.URL + "/vault"
	set["SHIPELLE_SERVER_DEPLOYERS"] = "ann@example.com=admin,bob@example.com=deployer:web"
	var stderr strings.Builder
	done := make(chan int, 1)
	go func() { done <- run(func(k string) string { return set[k] }, &stderr) }()
	select {
	case body := <-patched:
		if body != `{"properties":{"configuration":{"identitySettings":[{"identity":"`+pull+`","lifecycle":"None"}]}}}` {
			t.Errorf("%s", body)
		}
	case code := <-done:
		t.Fatalf("exit %d: %s", code, stderr.String())
	case <-time.After(30 * time.Second):
		t.Fatal("the start changes nothing")
	}
	if err := syscall.Kill(os.Getpid(), syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	if code := <-done; code != 0 {
		t.Errorf("exit %d: %s", code, stderr.String())
	}
}
