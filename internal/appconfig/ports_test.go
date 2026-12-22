package appconfig

import (
	"errors"
	"strings"
	"testing"
)

const portsBase = "version = 1\nname = \"search\"\nimage = \"search\"\nport = 8080\nhealth = \"/healthz\"\n"

func TestPorts(t *testing.T) {
	cfg, err := Parse(portsBase+"\n[[ports]]\nport = 9090\nname = \"grpc\"\n\n[[ports]]\nport = 9091\n", "dev")
	if err != nil || len(cfg.Ports) != 2 || cfg.Ports[0] != (Port{Port: 9090, Name: "grpc"}) || cfg.Ports[1].Port != 9091 {
		t.Fatalf("ports: %+v %v", cfg.Ports, err)
	}
	cfg, err = Parse(portsBase+"\n[env.dev]\nports = [{ port = 7000 }]\n", "dev")
	if err != nil || len(cfg.Ports) != 1 || cfg.Ports[0].Port != 7000 {
		t.Fatalf("override: %+v %v", cfg.Ports, err)
	}
	six := ""
	for i := 0; i < 6; i++ {
		six += "\n[[ports]]\nport = " + string(rune('1'+i)) + "000\n"
	}
	for name, text := range map[string]string{
		"port 0":      "\n[[ports]]\nport = 0\n",
		"port 70000":  "\n[[ports]]\nport = 70000\n",
		"a string":    "\n[[ports]]\nport = \"9090\"\n",
		"no port":     "\n[[ports]]\nname = \"grpc\"\n",
		"unknown key": "\n[[ports]]\nport = 9090\nexternal = true\n",
		"bad name":    "\n[[ports]]\nport = 9090\nname = \"GRPC\"\n",
		"six ports":   six,
	} {
		_, err := Parse(portsBase+text, "dev")
		var p Problems
		if !errors.As(err, &p) || !strings.Contains(err.Error(), "/ports") {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := Parse(portsBase+"\n[[ports]]\nport = 9090\n\n[[ports]]\nport = 9090\n", "dev"); err == nil || !strings.Contains(err.Error(), "ports: 9090 is given twice") {
		t.Errorf("duplicate: %v", err)
	}
	if _, err := Parse(portsBase+"\n[[ports]]\nport = 8080\n", "dev"); err == nil || !strings.Contains(err.Error(), "ports: 8080 is the app's port") {
		t.Errorf("same as port: %v", err)
	}
}
