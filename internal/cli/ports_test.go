package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func helloWithPorts(t *testing.T, extra string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(exampleDir, "deploy", "app.toml"))
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "deploy", "hello.toml")
	writeFile(t, path, string(raw)+extra)
	return path
}

func TestConfigShowsPorts(t *testing.T) {
	path := helloWithPorts(t, "\n[[ports]]\nport = 9090\nname = \"grpc\"\n\n[[ports]]\nport = 9091\n")
	code, out, errOut := runShipelle("config", "--config", path)
	if code != 0 || !strings.Contains(out, "ports     9090/tcp grpc (internal: hello:9090)\n") || !strings.Contains(out, "ports     9091/tcp (internal: hello:9091)\n") {
		t.Fatalf("shipelle config: %d %q %q", code, out, errOut)
	}
	code, out, _ = runShipelle("config", "--config", path, "--json")
	if code != 0 || !strings.Contains(out, `"ports": [`) {
		t.Fatalf("shipelle config --json: %d %q", code, out)
	}
	if _, out, _ := runShipelle("schema"); !strings.Contains(out, `"ports"`) || !strings.Contains(out, "<app>:<port>") {
		t.Fatal("shipelle schema lacks ports")
	}
	for extra, want := range map[string]string{
		"\n[[ports]]\nport = 9090\n\n[[ports]]\nport = 9090\n": "ports: 9090 is given twice",
		"\n[[ports]]\nport = 0\n":                              "/ports/0/port",
	} {
		if code, _, errOut := runShipelle("config", "--config", helloWithPorts(t, extra)); code == 0 || !strings.Contains(errOut, want) {
			t.Errorf("%q: %d %q", want, code, errOut)
		}
	}
}

func TestStatusShowsPorts(t *testing.T) {
	f := newFakeReadServer(t)
	f.statuses["search"] = `{"env":"dev","app":{"name":"search","image":"x","access":"internal","ports":[{"port":9090,"address":"search:9090"}],"revisions":[]}}`
	code, out, errOut := runRead(f.deps(), "status", "search")
	if code != 0 || !strings.Contains(out, "port         9090/tcp internal: other shipelle apps dial search:9090\n") {
		t.Fatalf("status: %d %q %q", code, out, errOut)
	}
	code, out, _ = runRead(f.deps(), "status", "search", "--json")
	var st struct {
		Ports []struct {
			Port    int    `json:"port"`
			Address string `json:"address"`
		} `json:"ports"`
	}
	if code != 0 || json.Unmarshal([]byte(out), &st) != nil || len(st.Ports) != 1 || st.Ports[0].Address != "search:9090" {
		t.Fatalf("status --json: %d %q", code, out)
	}
	if _, out, _ := runRead(f.deps(), "status", "web"); strings.Contains(out, "port   ") {
		t.Fatalf("an app without extra ports shows one: %q", out)
	}
}

func TestSkillAndHelpDocumentPorts(t *testing.T) {
	_, help, _ := runShipelle("help", "deploy")
	skill := skillText()
	for _, want := range []string{"Extra internal ports, as fly [[services]]", "[[ports]]", "search:9090", "plaintext h2c", "examples/grpc"} {
		if !strings.Contains(help, want) || !strings.Contains(skill, want) {
			t.Errorf("shipelle help deploy or shipelle --skill lacks %q", want)
		}
	}
	if !strings.Contains(topicText("deploy"), "<app>:<port>") {
		t.Error("shipelle help deploy does not say how to dial a port")
	}
}
