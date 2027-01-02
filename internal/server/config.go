package server

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/orbelle/shipelle/internal/sandboxes"
)

type Config struct {
	VaultURL               string
	Env                    string
	ClientID               string
	Addr                   string
	Subscription           string
	ResourceGroup          string
	ARMURL                 string
	LogsURL                string
	SmokeJob               string
	IsolationJob           string
	Self                   string
	ClerkIssuer            string
	ClerkCLIClientID       string
	ClerkDashboardClientID string
	ClerkSecretName        string
	AgentKeyName           string
	Domain                 string
	PublicURL              string
	Dist                   string
	EntraClientID          string
	EntraTenantID          string
	EntraSecret            string
	GraphURL               string
	Registry               string
	StorageAccount         string
	RegistryURL            string
	WildcardCert           string
	AppDomain              string
	PostgresServer         string
	PostgresAdmin          string
	DBConnectClientID      string
	EntraLoginURL          string
	DataApp                string
	DataAudience           string
	DataURL                string
	ServiceAudiencePrefix  string
	PublishedApps          string
	BackendAddr            string
	CollectEvery           time.Duration
	RefreshGap             time.Duration
	CacheDatabase          string
	CacheDSN               string
	Admins                 string
	People                 map[string]Person
	AppIdentities          string
	SandboxGroups          []sandboxes.Group
	SandboxURL             string
	SandboxLimits          SandboxLimits
	AppLimits              AppLimits
	RedisURL               string
	RedisPasswordName      string
	SharedImages           []string
	Guard                  Guard
}

const (
	DefaultBackendAddr     = "127.0.0.1:8081"
	DefaultClerkSecretName = "clerk-client-secret"
	SettingsDoc            = "docs/settings.md"
)

var requiredSettings = []struct {
	name  string
	empty func(Config) bool
}{
	{"SHIPELLE_SERVER_VAULT_URL", func(c Config) bool { return c.VaultURL == "" }},
	{"SHIPELLE_SERVER_ENV", func(c Config) bool { return c.Env == "" }},
	{"AZURE_CLIENT_ID", func(c Config) bool { return c.ClientID == "" }},
	{"SHIPELLE_SERVER_SUBSCRIPTION", func(c Config) bool { return c.Subscription == "" }},
	{"SHIPELLE_SERVER_RESOURCE_GROUP", func(c Config) bool { return c.ResourceGroup == "" }},
	{"SHIPELLE_SERVER_PUBLIC_URL", func(c Config) bool { return c.PublicURL == "" }},
	{"SHIPELLE_SERVER_ALLOWED_EMAIL_DOMAIN", func(c Config) bool { return c.Domain == "" }},
	{"SHIPELLE_SERVER_REGISTRY", func(c Config) bool { return c.Registry == "" }},
}

func RequiredSettings() []string {
	out := make([]string, len(requiredSettings))
	for i, r := range requiredSettings {
		out[i] = r.name
	}
	return out
}

func ConfigFromEnv(getenv func(string) string) (Config, error) {
	c := Config{
		VaultURL:               strings.TrimRight(getenv("SHIPELLE_SERVER_VAULT_URL"), "/"),
		Env:                    getenv("SHIPELLE_SERVER_ENV"),
		ClientID:               getenv("AZURE_CLIENT_ID"),
		Addr:                   getenv("SHIPELLE_SERVER_ADDR"),
		Subscription:           getenv("SHIPELLE_SERVER_SUBSCRIPTION"),
		ResourceGroup:          getenv("SHIPELLE_SERVER_RESOURCE_GROUP"),
		ARMURL:                 strings.TrimRight(getenv("SHIPELLE_SERVER_ARM_URL"), "/"),
		LogsURL:                strings.TrimRight(getenv("SHIPELLE_SERVER_LOGS_URL"), "/"),
		SmokeJob:               strings.TrimSpace(getenv("SHIPELLE_SERVER_SMOKE_JOB")),
		IsolationJob:           strings.TrimSpace(getenv("SHIPELLE_SERVER_ISOLATION_JOB")),
		Self:                   strings.TrimSpace(getenv("CONTAINER_APP_NAME")),
		ClerkIssuer:            strings.TrimRight(strings.TrimSpace(getenv("SHIPELLE_SERVER_CLERK_ISSUER")), "/"),
		ClerkCLIClientID:       strings.TrimSpace(getenv("SHIPELLE_SERVER_CLERK_CLI_CLIENT_ID")),
		ClerkDashboardClientID: strings.TrimSpace(getenv("SHIPELLE_SERVER_CLERK_DASHBOARD_CLIENT_ID")),
		ClerkSecretName:        strings.TrimSpace(getenv("SHIPELLE_SERVER_CLERK_SECRET_NAME")),
		AgentKeyName:           strings.TrimSpace(getenv("SHIPELLE_SERVER_AGENT_KEY_NAME")),
		Domain:                 strings.ToLower(strings.TrimSpace(getenv("SHIPELLE_SERVER_ALLOWED_EMAIL_DOMAIN"))),
		Dist:                   strings.TrimSpace(getenv("SHIPELLE_SERVER_DIST")),
		PublicURL:              strings.TrimRight(strings.TrimSpace(getenv("SHIPELLE_SERVER_PUBLIC_URL")), "/"),
		EntraClientID:          strings.TrimSpace(getenv("SHIPELLE_SERVER_ENTRA_CLIENT_ID")),
		EntraTenantID:          strings.TrimSpace(getenv("SHIPELLE_SERVER_ENTRA_TENANT_ID")),
		EntraSecret:            strings.TrimSpace(getenv("SHIPELLE_SERVER_ENTRA_SECRET")),
		Registry:               strings.ToLower(strings.TrimSpace(getenv("SHIPELLE_SERVER_REGISTRY"))),
		StorageAccount:         strings.ToLower(strings.TrimSpace(getenv("SHIPELLE_SERVER_STORAGE_ACCOUNT"))),
		RegistryURL:            strings.TrimRight(strings.TrimSpace(getenv("SHIPELLE_SERVER_REGISTRY_URL")), "/"),
		GraphURL:               strings.TrimRight(strings.TrimSpace(getenv("SHIPELLE_SERVER_GRAPH_URL")), "/"),
		WildcardCert:           strings.TrimSpace(getenv("SHIPELLE_WILDCARD_CERTIFICATE_ID")),
		AppDomain:              strings.ToLower(strings.Trim(strings.TrimSpace(getenv("SHIPELLE_APP_DOMAIN")), ".")),
		PostgresServer:         strings.TrimSpace(getenv("SHIPELLE_SERVER_POSTGRES_SERVER")),
		PostgresAdmin:          strings.TrimSpace(getenv("SHIPELLE_SERVER_POSTGRES_ADMIN")),
		DBConnectClientID:      strings.TrimSpace(getenv("SHIPELLE_SERVER_DB_CONNECT_CLIENT_ID")),
		EntraLoginURL:          strings.TrimRight(strings.TrimSpace(getenv("SHIPELLE_SERVER_ENTRA_LOGIN_URL")), "/"),
		DataApp:                strings.TrimSpace(getenv("SHIPELLE_SERVER_DATA_APP")),
		DataAudience:           strings.TrimSpace(getenv("SHIPELLE_SERVER_DATA_AUDIENCE")),
		DataURL:                strings.TrimRight(strings.TrimSpace(getenv("SHIPELLE_SERVER_DATA_URL")), "/"),
		ServiceAudiencePrefix:  strings.TrimSpace(getenv("SHIPELLE_SERVER_SERVICE_AUDIENCE_PREFIX")),
	}
	c.PublishedApps = strings.TrimSpace(getenv("SHIPELLE_SERVER_PUBLISHED_APPS"))
	c.BackendAddr = strings.TrimSpace(getenv("SHIPELLE_SERVER_BACKEND_ADDR"))
	if c.BackendAddr == "" {
		c.BackendAddr = DefaultBackendAddr
	}
	c.CacheDatabase = strings.TrimSpace(getenv("SHIPELLE_SERVER_CACHE_DATABASE"))
	if c.CacheDatabase == "" {
		c.CacheDatabase = DefaultCacheDatabase
	}
	c.CacheDSN = strings.TrimSpace(getenv("SHIPELLE_SERVER_CACHE_DSN"))
	if err := checkCacheDSN(c.CacheDSN); err != nil {
		return Config{}, err
	}
	c.RedisURL = strings.TrimSpace(getenv(RedisSetting))
	if err := checkRedisURL(c.RedisURL); err != nil {
		return Config{}, err
	}
	c.RedisPasswordName = strings.TrimSpace(getenv(RedisPasswordSetting))
	if c.RedisPasswordName == "" {
		c.RedisPasswordName = DefaultRedisPasswordName
	}
	c.Admins = strings.TrimSpace(getenv("SHIPELLE_SERVER_ADMINS"))
	people, err := ParsePeople(getenv(PeopleSetting), c.Self)
	if err != nil {
		return Config{}, err
	}
	c.People = people
	c.AppIdentities = strings.TrimSpace(getenv(AppIdentitiesSetting))
	if _, err := ParseAppIdentities(c.AppIdentities); err != nil {
		return Config{}, err
	}
	if c.SandboxGroups, err = sandboxes.ParseGroups(getenv(sandboxes.Setting)); err != nil {
		return Config{}, err
	}
	if c.SandboxLimits, err = parseSandboxLimits(getenv); err != nil {
		return Config{}, err
	}
	if c.AppLimits, err = parseAppLimits(getenv); err != nil {
		return Config{}, err
	}
	if c.SharedImages, err = parseSharedImages(getenv(SharedImagesSetting), c.Registry); err != nil {
		return Config{}, err
	}
	if c.Guard, err = parseGuard(getenv, c.Env); err != nil {
		return Config{}, err
	}
	c.SandboxURL = strings.TrimRight(strings.TrimSpace(getenv("SHIPELLE_SERVER_SANDBOX_URL")), "/")
	for _, d := range []struct {
		name string
		into *time.Duration
	}{{"SHIPELLE_SERVER_COLLECT_EVERY", &c.CollectEvery}, {"SHIPELLE_SERVER_REFRESH_GAP", &c.RefreshGap}} {
		raw := strings.TrimSpace(getenv(d.name))
		if raw == "" {
			continue
		}
		v, err := time.ParseDuration(raw)
		if err != nil || v <= 0 {
			return Config{}, fmt.Errorf("%s=%q is not a positive duration such as 30s", d.name, raw)
		}
		*d.into = v
	}
	if c.EntraSecret == "" {
		c.EntraSecret = DefaultEntraSecret
	}
	if c.GraphURL == "" {
		c.GraphURL = DefaultGraphURL
	}
	if c.EntraLoginURL == "" {
		c.EntraLoginURL = DefaultEntraLogin
	}
	if c.ClerkSecretName == "" {
		c.ClerkSecretName = DefaultClerkSecretName
	}
	if c.AgentKeyName == "" {
		c.AgentKeyName = DefaultAgentKeyName
	}
	var missing []string
	for _, r := range requiredSettings {
		if r.empty(c) {
			missing = append(missing, r.name)
		}
	}
	if len(missing) > 0 {
		return Config{}, fmt.Errorf("required settings not set: %s (each is described in %s)", strings.Join(missing, ", "), SettingsDoc)
	}
	if c.ARMURL == "" {
		c.ARMURL = "https://management.azure.com"
	}
	if c.LogsURL == "" {
		c.LogsURL = "https://api.loganalytics.io"
	}
	if c.Dist == "" {
		c.Dist = "/dist"
	}
	if c.Addr == "" {
		c.Addr = ":8080"
	}
	return c, nil
}

var errCacheDSNSecret = errors.New("SHIPELLE_SERVER_CACHE_DSN carries a password (in the string, PGPASSWORD or a password file): the shipelle server takes no secret from its environment or a file, only Key Vault references; give a password-less DSN, or unset it to use the Entra-authenticated cache database")

func (c Config) CacheDatabases() []string {
	out := []string{c.CacheDatabase}
	if pc, err := pgconn.ParseConfig(c.CacheDSN); c.CacheDSN != "" && err == nil {
		out = append(out, pc.Database)
	}
	return out
}

func checkCacheDSN(dsn string) error {
	if dsn == "" {
		return nil
	}
	pc, err := pgconn.ParseConfig(dsn)
	if err != nil {
		return errors.New("SHIPELLE_SERVER_CACHE_DSN is not a Postgres connection string")
	}
	if pc.Password != "" {
		return errCacheDSNSecret
	}
	return nil
}
