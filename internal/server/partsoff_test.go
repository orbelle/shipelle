package server

import (
	"strings"
	"testing"
)

func TestTheServerStartsWithTheRequiredSettingsAloneAndSaysWhatIsOff(t *testing.T) {
	t.Parallel()
	set := map[string]string{}
	for _, name := range RequiredSettings() {
		set[name] = "x"
	}
	if len(set) != 8 {
		t.Fatalf("required: %v", RequiredSettings())
	}
	get := func(k string) string { return set[k] }
	cfg, err := ConfigFromEnv(get)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.SmokeJob != "" || cfg.IsolationJob != "" || cfg.DataApp != "" || cfg.StorageAccount != "" || cfg.ServiceAudiencePrefix != "" {
		t.Fatalf("a part nobody configured has a name: %+v", cfg)
	}
	optional := map[string]string{
		"SHIPELLE_SERVER_ENTRA_CLIENT_ID":         "11111111-2222-3333-4444-555555555555",
		"SHIPELLE_SERVER_ENTRA_TENANT_ID":         "11111111-2222-3333-4444-555555555555",
		"SHIPELLE_WILDCARD_CERTIFICATE_ID":        "id",
		"SHIPELLE_SERVER_STORAGE_ACCOUNT":         "devstorage",
		"SHIPELLE_SERVER_SERVICE_AUDIENCE_PREFIX": "dev-",
		"SHIPELLE_SERVER_DATA_APP":                "data",
		"SHIPELLE_SERVER_REDIS_URL":               "rediss://redis.example.com:6380",
		"SHIPELLE_SERVER_DB_CONNECT_CLIENT_ID":    "id",
		"SHIPELLE_SERVER_SMOKE_JOB":               "smoke",
		"SHIPELLE_SERVER_ISOLATION_JOB":           "isolation",
	}
	var said strings.Builder
	for _, p := range cfg.PartsOff() {
		said.WriteString(p.Part + ": " + p.Reason + "\n")
	}
	for name, value := range optional {
		if !strings.Contains(said.String(), name) {
			t.Errorf("nothing says %s is unset:\n%s", name, said.String())
		}
		set[name] = value
	}
	if cfg, err = ConfigFromEnv(get); err != nil || len(cfg.PartsOff()) != 0 {
		t.Fatalf("all set: %v %v", cfg.PartsOff(), err)
	}
	set["SHIPELLE_SERVER_ENTRA_TENANT_ID"] = "contoso"
	cfg, _ = ConfigFromEnv(get)
	if off := cfg.PartsOff(); len(off) != 1 || off[0].Part != "private apps" {
		t.Fatalf("a tenant that is no GUID: %v", off)
	}
}
