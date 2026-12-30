package install

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func installGuide(t *testing.T) (string, string) {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "..", "docs", "install.md"))
	if err != nil {
		t.Fatal(err)
	}
	rest, firewall, found := strings.Cut(string(b), "\n## 13. Behind a firewall\n")
	if !found {
		t.Fatal("docs/install.md has no section on a firewall")
	}
	return rest, firewall
}

func part(t *testing.T, section, heading string) string {
	t.Helper()
	_, after, found := strings.Cut(section, "\n### "+heading+"\n")
	if !found {
		t.Fatalf("the section on a firewall has no part %q", heading)
	}
	body, _, _ := strings.Cut(after, "\n### ")
	return body
}

func lacks(t *testing.T, what, text string, wants ...string) {
	t.Helper()
	for _, want := range wants {
		if !strings.Contains(text, want) {
			t.Errorf("%s lacks %q", what, want)
		}
	}
}

func TestTheGuideGivesOneLayoutWithAFirewall(t *testing.T) {
	_, firewall := installGuide(t)
	intro, _, _ := strings.Cut(firewall, "\n### ")
	lacks(t, "the layout", intro, "**internal** Container Apps environment", "Azure Application Gateway", "`WAF_v2`", "before you make the Container Apps environment", "cannot change", "`azurecontainerapps.io`")
	lacks(t, "what differs", part(t, firewall, "What differs"), "A records `@` and `*` with the gateway's public IP address", "the environment keeps its certificate", "both `<domain>` and `*.<domain>`")
	lacks(t, "resources and rights", part(t, firewall, "Resources and rights"), "Subnet for the gateway", "Key Vault Secrets User on the certificate's vault")
	lacks(t, "the gateway", part(t, firewall, "The gateway"), "secret id in Key Vault, without a version", "HTTPS on 443", "Not overridden", "180 seconds", "enableResponseBuffering=false", "| `<domain>` | `/v1/*` | 3600 seconds | Off |", "| `*.<domain>` | `/.auth/*` | 180 seconds | Off |")
	lacks(t, "the policies", part(t, firewall, "Firewall policies"), "**Prevention**", "CRS 3.2 or later")
	lacks(t, "the checks", part(t, firewall, "Check the firewall"), "vnetConfiguration.internal", "az role assignment list", "keyVaultSecretId", "waf-policy show", "show-backend-health", "dig +short <domain>", "https://<domain>/healthz", "`403`", "no way around the gateway")
}

func TestTheGuideSaysWhatDoesNotWorkThroughTheGateway(t *testing.T) {
	_, firewall := installGuide(t)
	lacks(t, "what does not work", part(t, firewall, "What does not work through it"), "| gRPC to an app from outside |", "HTTP/1.1", "| Server-sent events while response buffering is on |", "WebSocket", "Front Door Premium is not an alternative")
}

func TestTheGuideStaysTheSameWithoutAFirewall(t *testing.T) {
	rest, firewall := installGuide(t)
	lacks(t, "the guide without a firewall", rest,
		"If you need none, follow the sections as they are.",
		"on the apps subnet, external load balancer, logs sent to the workspace above",
		"| A | `@` and `*` | The Container Apps environment's static IP address |",
	)
	lacks(t, "the section on a firewall", firewall, "Without a web application firewall, skip this section")
	for _, word := range []string{"Application Gateway", "WAF"} {
		if strings.Contains(rest, word) {
			t.Errorf("the guide names %q outside the section on a firewall", word)
		}
	}
}
