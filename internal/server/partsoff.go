package server

import "strings"

type PartOff struct {
	Part   string
	Reason string
}

type setting struct {
	name, value string
}

func unset(settings ...setting) string {
	var names []string
	for _, s := range settings {
		if s.value == "" {
			names = append(names, s.name)
		}
	}
	switch len(names) {
	case 0:
		return ""
	case 1:
		return names[0] + " is unset"
	}
	return strings.Join(names, ", ") + " are unset"
}

func (c Config) PartsOff() []PartOff {
	tenant := setting{"SHIPELLE_SERVER_ENTRA_TENANT_ID", c.EntraTenantID}
	private := unset(setting{"SHIPELLE_SERVER_ENTRA_CLIENT_ID", c.EntraClientID}, tenant)
	if private == "" && !(Entra{ClientID: c.EntraClientID, TenantID: c.EntraTenantID, SecretName: c.EntraSecret}).configured() {
		private = "SHIPELLE_SERVER_ENTRA_CLIENT_ID and SHIPELLE_SERVER_ENTRA_TENANT_ID must both be GUIDs"
	}
	var off []PartOff
	for _, p := range []PartOff{
		{"private apps", private},
		{"app addresses under the environment's domain", unset(setting{"SHIPELLE_WILDCARD_CERTIFICATE_ID", c.WildcardCert})},
		{"buckets and volumes", unset(setting{"SHIPELLE_SERVER_STORAGE_ACCOUNT", c.StorageAccount})},
		{"Redis", unset(setting{RedisSetting, c.RedisURL})},
		{"services attached to other apps", unset(setting{"SHIPELLE_SERVER_SERVICE_AUDIENCE_PREFIX", c.ServiceAudiencePrefix}, tenant)},
		{"data service", unset(setting{"SHIPELLE_SERVER_DATA_APP", c.DataApp})},
		{"shipelle db connect", unset(setting{"SHIPELLE_SERVER_DB_CONNECT_CLIENT_ID", c.DBConnectClientID}, tenant)},
		{"smoke test", unset(setting{"SHIPELLE_SERVER_SMOKE_JOB", c.SmokeJob})},
		{"isolation and control tests", unset(setting{"SHIPELLE_SERVER_ISOLATION_JOB", c.IsolationJob})},
	} {
		if p.Reason != "" {
			off = append(off, p)
		}
	}
	return off
}
