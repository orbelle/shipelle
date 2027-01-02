package server

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"net/url"
	"strings"
	"testing"

	"github.com/orbelle/shipelle/internal/azfake"
)

const (
	testRedisURL      = "rediss://redis.example.com:6380"
	testRedisPassword = "admin-test-only"
)

type fakeRedis struct {
	address, password string
	users             map[string]string
	fail              error
}

func (f *fakeRedis) Grant(_ context.Context, user, password, prefix string) error {
	if f.fail == nil {
		f.users[user] = prefix + " " + password
	}
	return f.fail
}

func (f *fakeRedis) Ping(context.Context) error { return f.fail }

func (f *fakeRedis) Revoke(_ context.Context, user string) (bool, error) {
	if f.fail != nil {
		return false, f.fail
	}
	_, had := f.users[user]
	delete(f.users, user)
	return had, nil
}

func withRedis(f *fakeRedis) func(*Server) {
	return func(s *Server) {
		s.Redis = Redis{URL: testRedisURL, PasswordName: DefaultRedisPasswordName, Open: func(address, password string) (RedisAdmin, error) {
			f.address, f.password = address, password
			return f, nil
		}}
	}
}

func newRedisAPI(t *testing.T) (*apiEnv, *azfake.Server, *fakeRedis) {
	t.Helper()
	f := &fakeRedis{users: map[string]string{}}
	e, az := newDeployAPI(t, "shipelle", withRedis(f))
	az.ARM[appsPath+"web"] = storageApp
	e.fv.secrets["shipelle--redis-password"] = testRedisPassword + "\n"
	return e, az, f
}

func lastEnv(t *testing.T, az *azfake.Server) map[string]map[string]any {
	t.Helper()
	w := az.Writes()
	if len(w) == 0 {
		t.Fatal("no new revision")
	}
	var body map[string]any
	if err := json.Unmarshal([]byte(w[len(w)-1].Body), &body); err != nil {
		t.Fatal(err)
	}
	return envOf(body)
}

func TestRedisAttachGivesTheAppAnAddressAndItsOwnCredentialAsSecrets(t *testing.T) {
	t.Parallel()
	e, az, f := newRedisAPI(t)
	code, body := e.call(t, "POST", "/v1/apps/web/redis", e.is.sign("k1", claims(nil)), "")
	if code != 200 || !strings.Contains(body, `"vars":["REDIS_URL","REDIS_KEY_PREFIX"]`) || !strings.Contains(body, `"keyPrefix":"web:"`) || !strings.Contains(body, `"revision":"web--`) {
		t.Fatalf("attach: %d %s", code, body)
	}
	if f.address != testRedisURL || f.password != testRedisPassword {
		t.Fatalf("opened %q with %q", f.address, f.password)
	}
	stored, _ := e.fv.value("web--redis-url")
	u, err := url.Parse(stored)
	if err != nil {
		t.Fatal(err)
	}
	password, _ := u.User.Password()
	if u.Scheme != "rediss" || u.Host != "redis.example.com:6380" || u.User.Username() != "shipelle-app-web" || len(password) < 32 {
		t.Fatalf("REDIS_URL %q", stored)
	}
	if f.users["shipelle-app-web"] != "web: "+password {
		t.Fatalf("users %v", f.users)
	}
	if prefix, _ := e.fv.value("web--redis-key-prefix"); prefix != "web:" {
		t.Fatalf("REDIS_KEY_PREFIX %q", prefix)
	}
	env := lastEnv(t, az)
	if env["REDIS_URL"]["secretRef"] != "redis-url" || env["REDIS_KEY_PREFIX"]["secretRef"] != "redis-key-prefix" || env["MODE"]["value"] != "dev" {
		t.Fatalf("env %v", env)
	}
	logs := e.logs.String()
	for _, secret := range []string{password, testRedisPassword} {
		if strings.Contains(body+logs, secret) {
			t.Fatalf("a password is in the answer or the log:\n%s\n%s", body, logs)
		}
	}
	if !strings.Contains(logs, `"msg":"redis.attach","caller":"dev@example.com"`) {
		t.Fatalf("audit:\n%s", logs)
	}
	if code, body := e.call(t, "POST", "/v1/apps/web/redis", e.is.sign("k1", claims(nil)), ""); code != 200 {
		t.Fatalf("again: %d %s", code, body)
	}
	if again, _ := e.fv.value("web--redis-url"); again == stored {
		t.Fatal("attaching again kept the password")
	}
}

func TestRedisAttachRefusesAndChangesNothing(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		app    string
		set    func(*apiEnv)
		status int
		want   string
	}{
		"its own REDIS_URL":     {"web", func(e *apiEnv) { e.fv.secrets["web--redis-url"] = "redis://elsewhere.example.com" }, 409, "shipelle secrets unset web REDIS_URL first"},
		"no admin password":     {"web", func(e *apiEnv) { delete(e.fv.secrets, "shipelle--redis-password") }, 409, "shipelle secrets set shipelle redis-password --stage"},
		"an app that is absent": {"ghost", func(*apiEnv) {}, 404, "shipelle deploy it first"},
	} {
		t.Run(name, func(t *testing.T) {
			e, az, f := newRedisAPI(t)
			c.set(e)
			before := maps.Clone(e.fv.secrets)
			code, body := e.call(t, "POST", "/v1/apps/"+c.app+"/redis", e.is.sign("k1", claims(nil)), "")
			if code != c.status || !strings.Contains(body, c.want) {
				t.Errorf("%d %s", code, body)
			}
			if len(f.users) != 0 || len(az.Writes()) != 0 || !maps.Equal(before, e.fv.secrets) {
				t.Errorf("changed: users %v, writes %v", f.users, az.Writes())
			}
		})
	}
}

func TestRedisDetachRevokesTheCredentialAndRemovesTheSecrets(t *testing.T) {
	t.Parallel()
	e, az, f := newRedisAPI(t)
	tok := e.is.sign("k1", claims(nil))
	if code, body := e.call(t, "POST", "/v1/apps/web/redis", tok, ""); code != 200 {
		t.Fatalf("attach: %d %s", code, body)
	}
	f.fail = errors.New("unreachable")
	if code, body := e.call(t, "DELETE", "/v1/apps/web/redis", tok, ""); code != 502 || !strings.Contains(body, "unreachable") {
		t.Fatalf("a credential that stays: %d %s", code, body)
	}
	if _, ok := e.fv.value("web--redis-url"); !ok {
		t.Fatal("the secret went while the credential works")
	}
	f.fail = nil
	code, body := e.call(t, "DELETE", "/v1/apps/web/redis", tok, "")
	if code != 200 || !strings.Contains(body, `"revoked":true`) || !strings.Contains(body, `"secretsRemoved":["REDIS_URL","REDIS_KEY_PREFIX"]`) {
		t.Fatalf("detach: %d %s", code, body)
	}
	if len(f.users) != 0 {
		t.Fatalf("users %v", f.users)
	}
	if env := lastEnv(t, az); env["REDIS_URL"] != nil || env["REDIS_KEY_PREFIX"] != nil {
		t.Fatalf("env %v", env)
	}
	e.fv.secrets["web--redis-url"] = "redis://elsewhere.example.com"
	if code, body := e.call(t, "DELETE", "/v1/apps/web/redis", tok, ""); code != 200 || !strings.Contains(body, `"secretsRemoved":[]`) || e.fv.secrets["web--redis-url"] == "" {
		t.Fatalf("a REDIS_URL shipelle did not set: %d %s", code, body)
	}
}

func TestDestroyRevokesTheRedisCredential(t *testing.T) {
	t.Parallel()
	e, _, f := newRedisAPI(t)
	tok := e.is.sign("k1", claims(nil))
	f.users["shipelle-app-web"] = "x"
	f.fail = errors.New("unreachable")
	if code, body := e.call(t, "DELETE", "/v1/apps/web", tok, `{"confirm":"web"}`); code != 502 || !strings.Contains(body, "its Redis credential may still work") || !strings.Contains(body, "shipelle destroy web --confirm web") {
		t.Fatalf("a credential that stays: %d %s", code, body)
	}
	f.fail = nil
	code, body := e.call(t, "DELETE", "/v1/apps/web", tok, `{"confirm":"web"}`)
	if code != 200 || !strings.Contains(body, `"redisRevoked":true`) || len(f.users) != 0 {
		t.Fatalf("destroy: %d %s, users %v", code, body, f.users)
	}
	if code, body := e.call(t, "DELETE", "/v1/apps/web", tok, `{"confirm":"web"}`); code != 404 {
		t.Fatalf("nothing left: %d %s", code, body)
	}
}

func TestRedisNamesTheSettingWhenNoneIsConfigured(t *testing.T) {
	t.Parallel()
	e, az := newDeployAPI(t, "shipelle")
	az.ARM[appsPath+"web"] = storageApp
	for _, method := range []string{"POST", "DELETE"} {
		code, body := e.call(t, method, "/v1/apps/web/redis", e.is.sign("k1", claims(nil)), "")
		if code != 409 || !strings.Contains(body, "no Redis is configured in env dev: SHIPELLE_SERVER_REDIS_URL is unset") {
			t.Errorf("%s: %d %s", method, code, body)
		}
	}
	if w := az.Writes(); len(w) != 0 {
		t.Fatalf("writes: %v", w)
	}
}

func TestRedisSettings(t *testing.T) {
	t.Parallel()
	set := map[string]string{}
	for _, name := range RequiredSettings() {
		set[name] = "x"
	}
	get := func(k string) string { return set[k] }
	for _, good := range []string{testRedisURL, "redis://admin@redis.internal:6379", "rediss://redis.example.com/"} {
		set[RedisSetting] = good
		if cfg, err := ConfigFromEnv(get); err != nil || cfg.RedisURL != good || cfg.RedisPasswordName != "redis-password" {
			t.Errorf("%s: %q %q %v", good, cfg.RedisURL, cfg.RedisPasswordName, err)
		}
	}
	for _, bad := range []string{"redis.example.com:6380", "https://redis.example.com", "rediss://", "rediss://redis.example.com/1", "rediss://redis.example.com?db=1", "rediss://admin:s3cret@redis.example.com", "rediss://admin:s3cret@redis.example.com:port"} {
		set[RedisSetting] = bad
		if _, err := ConfigFromEnv(get); err == nil || !strings.Contains(err.Error(), RedisSetting) || strings.Contains(err.Error(), "s3cret") {
			t.Errorf("%s: %v", bad, err)
		}
	}
}
