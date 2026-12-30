package cli

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const workerSandbox = `version = 1
type = "sandbox"
name = "worker"
image = "worker"
cpu = 8
`

func sandboxDeploy(t *testing.T, file string, answers ...string) (deps, *[]map[string]any, string) {
	t.Helper()
	bodies := &[]map[string]any{}
	srv := newNamedHealthServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || r.URL.Path != "/v1/apps/worker/deploy" {
			t.Errorf("%s %s", r.Method, r.URL.Path)
		}
		var b map[string]any
		_ = json.NewDecoder(r.Body).Decode(&b)
		*bodies = append(*bodies, b)
		a := answers[min(len(*bodies), len(answers))-1]
		if strings.Contains(a, `"error"`) {
			w.WriteHeader(502)
		}
		_, _ = w.Write([]byte(a))
	}))
	t.Cleanup(srv.Close)
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "deploy", "app.toml"), file)
	return (&fakeRelease{srv: srv}).deps(), bodies, dir
}

const (
	stillBuilding = `{"image":"reg/worker@sha256:1","revision":"worker--d1","state":"building"}`
	sandboxDone   = `{"image":"","revision":"worker--d1","previous":"worker--d0","state":"done","sandbox":"box-1","group":"workers"}`
)

func TestDeployOfASandboxGoesOnUntilItRuns(t *testing.T) {
	d, bodies, dir := sandboxDeploy(t, workerSandbox, stillBuilding, stillBuilding, sandboxDone)
	code, out, errOut := runDeploy(d, "--dir", dir, "--tag", "v1", "--timeout", "5m")
	if code != 0 || out != "deployed reg/worker@sha256:1 to worker in env dev: sandbox box-1 in group workers is Running as worker--d1, which does not prove that the program in it runs\n" {
		t.Fatalf("%d %q %q", code, out, errOut)
	}
	b := *bodies
	if len(b) != 3 || b[0]["revision"] != "" || b[1]["revision"] != "worker--d1" || b[2]["revision"] != "worker--d1" || b[0]["tag"] != "v1" || b[0]["config"] != workerSandbox {
		t.Fatalf("%v", b)
	}
	if left, _ := b[0]["timeoutSeconds"].(float64); left < 290 || left > 300 {
		t.Errorf("timeoutSeconds %v", b[0]["timeoutSeconds"])
	}
	d, _, dir = sandboxDeploy(t, workerSandbox, sandboxDone)
	code, out, _ = runDeploy(d, "--dir", dir, "--tag", "v1", "--json")
	var res map[string]any
	if err := json.Unmarshal([]byte(out), &res); err != nil || code != 0 || res["type"] != "sandbox" || res["sandbox"] != "box-1" || res["group"] != "workers" || res["previous"] != "worker--d0" || res["deployed"] != true {
		t.Fatalf("%d %q", code, out)
	}
}

func TestDeployOfASandboxThatDoesNotComeUpFails(t *testing.T) {
	d, _, dir := sandboxDeploy(t, workerSandbox, stillBuilding, `{"error":"the sandbox worker--d1 did not come up: its state is Stopped"}`)
	code, out, errOut := runDeploy(d, "--dir", dir, "--tag", "v1")
	if code != 1 || out != "" || !strings.Contains(errOut, "its state is Stopped") {
		t.Fatalf("%d %q %q", code, out, errOut)
	}
}

func TestConfigAndDeployRefuseWhatASandboxDoesNotHave(t *testing.T) {
	d, bodies, dir := sandboxDeploy(t, `access = "public"`+"\n"+workerSandbox+"[scale]\nmin = 1\n", sandboxDone)
	for _, args := range [][]string{{"deploy", "--dir", dir, "--tag", "v1"}, {"config", "--dir", dir}} {
		code, out, errOut := runRead(d, args...)
		if code != 1 || out != "" || !strings.Contains(errOut, "scale: only a container app") || !strings.Contains(errOut, "access: only a container app") {
			t.Errorf("%v: %d %q %q", args, code, out, errOut)
		}
	}
	d, more, dir := sandboxDeploy(t, workerSandbox, sandboxDone)
	if code, _, errOut := runDeploy(d, "--dir", dir, "--tag", "v1", "--no-wait"); code != 2 || !strings.Contains(errOut, "--no-wait is not for worker") {
		t.Errorf("--no-wait: %d %q", code, errOut)
	}
	if len(*bodies)+len(*more) != 0 {
		t.Errorf("the server was asked: %v %v", *bodies, *more)
	}
}

func TestConfigShowsASandbox(t *testing.T) {
	d, _, dir := sandboxDeploy(t, workerSandbox+"[sandbox]\nsuspend_after = \"30m\"\n", sandboxDone)
	code, out, errOut := runRead(d, "config", "--dir", dir)
	if code != 0 || !strings.Contains(out, "type      sandbox\n") || !strings.Contains(out, "suspend   after 30m\n") || strings.Contains(out, "port") || strings.Contains(out, "access") {
		t.Fatalf("%d %q %q", code, out, errOut)
	}
}

func TestHelpSaysWhatASuspendKeeps(t *testing.T) {
	_, help, _ := runShipelle("help", "deploy")
	_, suspending, _ := strings.Cut(help, "**Suspending.**")
	suspending, _, _ = strings.Cut(suspending, "**The deploy.**")
	if !strings.Contains(suspending, "The memory of the sandbox is kept, and its program goes on from there when it is started again.") {
		t.Errorf("shipelle help deploy does not say what a suspend keeps: %s", suspending)
	}
}

func TestHelpSaysThatALargeImageNeedsALongerTimeout(t *testing.T) {
	_, help, _ := runShipelle("help", "deploy")
	_, section, _ := strings.Cut(help, "Sandboxes: the same image as an Azure sandbox")
	if !strings.Contains(section, "A large image takes longer to build, and `--timeout` (default 10m) has to allow for it") {
		t.Error("shipelle help deploy does not say that --timeout has to allow for a large image")
	}
}

func TestGuideAndSpecSayThatLandlockWasNotThere(t *testing.T) {
	_, help, _ := runShipelle("help", "deploy")
	_, section, _ := strings.Cut(help, "Sandboxes: the same image as an Azure sandbox")
	section, _, _ = strings.Cut(section, "\n## ")
	spec, err := os.ReadFile("../../docs/SPEC.md")
	if err != nil {
		t.Fatal(err)
	}
	for name, text := range map[string]string{"shipelle help deploy": section, "docs/SPEC.md": string(spec)} {
		said := ""
		for _, line := range strings.Split(text, "\n") {
			if strings.Contains(strings.ToLower(line), "landlock") {
				said += line
			}
		}
		for _, want := range []string{"when it was tried", "2026-12-30", "australiaeast", "Azure gives the kernel", "same user in one sandbox", "able to read each other's environment"} {
			if !strings.Contains(said, want) {
				t.Errorf("%s does not say %q of landlock: %q", name, want, said)
			}
		}
		for _, claim := range []string{"every region", "all regions", "never", "always", "no sandbox"} {
			if strings.Contains(strings.ToLower(said), claim) {
				t.Errorf("%s claims %q of landlock, which nobody saw: %q", name, claim, said)
			}
		}
	}
}
