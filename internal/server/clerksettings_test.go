package server

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestClerkSettingsFromVault(t *testing.T) {
	t.Parallel()
	fv := newFakeVault(t)
	v := Vault{URL: fv.URL(), Tokens: staticTokens("vault-tok"), HTTP: fv.Client(), RecoverWait: time.Millisecond}
	base := map[string]string{
		"SHIPELLE_SERVER_VAULT_URL": "https://kv", "SHIPELLE_SERVER_ENV": "dev", "AZURE_CLIENT_ID": "mi",
		"SHIPELLE_SERVER_SUBSCRIPTION": "sub", "SHIPELLE_SERVER_RESOURCE_GROUP": "rg", "SHIPELLE_SERVER_PUBLIC_URL": "https://shipelle.example.com", "SHIPELLE_SERVER_ALLOWED_EMAIL_DOMAIN": testDomain, "SHIPELLE_SERVER_REGISTRY": testRegistry, "SHIPELLE_SERVER_STORAGE_ACCOUNT": testStorageAccount, "SHIPELLE_SERVER_SERVICE_AUDIENCE_PREFIX": testAudiencePrefix, "CONTAINER_APP_NAME": "shipelle",
	}
	load := func(env map[string]string) Config {
		t.Helper()
		c, err := ConfigFromEnv(func(k string) string { return env[k] })
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	c, notes := ClerkSettingsFromVault(context.Background(), load(base), v)
	if c.ClerkIssuer != "" || c.ClerkCLIClientID != "" || c.Domain != testDomain || len(notes) != 3 || !strings.Contains(notes[0], "shipelle secrets set shipelle clerk-issuer --stage") {
		t.Fatalf("empty vault: %+v %v", c, notes)
	}
	fv.secrets["shipelle--clerk-issuer"] = " https://clerk.shipelle.example.com/\n"
	fv.secrets["shipelle--clerk-cli-client-id"] = "cli-from-vault"
	fv.secrets["shipelle--clerk-dashboard-client-id"] = "web-from-vault"
	fv.secrets["shipelle--allowed-email-domain"] = "example.com"
	c, notes = ClerkSettingsFromVault(context.Background(), load(base), v)
	if c.ClerkIssuer != "https://clerk.shipelle.example.com" || c.ClerkCLIClientID != "cli-from-vault" || c.ClerkDashboardClientID != "web-from-vault" || c.Domain != testDomain || len(notes) != 0 {
		t.Fatalf("from the vault: %+v %v", c, notes)
	}
	env := map[string]string{"SHIPELLE_SERVER_CLERK_ISSUER": "https://env.example", "SHIPELLE_SERVER_CLERK_CLI_CLIENT_ID": "cli-env"}
	for k, val := range base {
		env[k] = val
	}
	c, _ = ClerkSettingsFromVault(context.Background(), load(env), v)
	if c.ClerkIssuer != "https://env.example" || c.ClerkCLIClientID != "cli-env" || c.ClerkDashboardClientID != "web-from-vault" || c.Domain != testDomain {
		t.Fatalf("env first: %+v", c)
	}
	noSelf := load(base)
	noSelf.Self = ""
	if c, notes := ClerkSettingsFromVault(context.Background(), noSelf, v); c.ClerkIssuer != "" || len(notes) != 3 || !strings.Contains(notes[0], "CONTAINER_APP_NAME") {
		t.Fatalf("no Self: %+v %v", c, notes)
	}
}
