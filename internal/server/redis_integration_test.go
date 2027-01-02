package server

import (
	"context"
	"fmt"
	"net"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/orbelle/shipelle/internal/pgtest"
)

func startRedis(t *testing.T, image string, args ...string) *redis.Client {
	t.Helper()
	if !pgtest.DockerAvailable() {
		t.Skip("docker is not installed, so the tests on a real Redis are skipped")
	}
	containers.Lock()
	t.Cleanup(containers.Unlock)
	var tried []int
	var out []byte
	for range pgtest.MaxAttempts {
		port, err := pgtest.PickFreePort(tried)
		if err != nil {
			t.Fatal(err)
		}
		tried = append(tried, port)
		name := fmt.Sprintf("shipelle-redistest-%d", port)
		run := append([]string{"run", "-d", "--rm", "--name", name, "-p", fmt.Sprintf("127.0.0.1:%d:6379", port), image}, args...)
		if out, err = exec.Command("docker", run...).CombinedOutput(); err != nil {
			_ = exec.Command("docker", "rm", "-f", name).Run()
			continue
		}
		t.Cleanup(func() { _ = exec.Command("docker", "rm", "-f", name).Run() })
		c := redis.NewClient(&redis.Options{Addr: net.JoinHostPort("127.0.0.1", strconv.Itoa(port)), Password: testRedisPassword})
		t.Cleanup(func() { _ = c.Close() })
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		for err = c.Ping(ctx).Err(); err != nil && ctx.Err() == nil; err = c.Ping(ctx).Err() {
			time.Sleep(100 * time.Millisecond)
		}
		if err != nil {
			t.Fatalf("Redis does not answer: %v", err)
		}
		return c
	}
	t.Fatalf("starting %s: %s", image, out)
	return nil
}

func withACLFile() []string {
	return []string{"sh", "-c", "echo 'user default on >" + testRedisPassword + " ~* &* +@all' > /tmp/users.acl && exec redis-server --aclfile /tmp/users.acl"}
}

func attachedClient(t *testing.T, e *apiEnv, app string) *redis.Client {
	t.Helper()
	if code, body := e.call(t, "POST", "/v1/apps/"+app+"/redis", e.is.sign("k1", claims(nil)), ""); code != 200 {
		t.Fatalf("attach %s: %d %s", app, code, body)
	}
	address, _ := e.fv.value(app + "--redis-url")
	opts, err := redis.ParseURL(address)
	if err != nil {
		t.Fatal(err)
	}
	c := redis.NewClient(opts)
	t.Cleanup(func() { _ = c.Close() })
	return c
}

func newRealRedisAPI(t *testing.T, admin *redis.Client) *apiEnv {
	t.Helper()
	e, az := newDeployAPI(t, "shipelle", func(s *Server) {
		s.Redis = Redis{URL: "redis://" + admin.Options().Addr, PasswordName: DefaultRedisPasswordName, Open: OpenRedis}
	})
	az.ARM[appsPath+"web"] = storageApp
	az.ARM[appsPath+"web-api"] = storageApp
	e.fv.secrets["shipelle--redis-password"] = testRedisPassword
	return e
}

func TestAttachedAppsAreApartOnARealRedis(t *testing.T) {
	t.Parallel()
	for _, image := range []string{"redis:7", "redis:8", "valkey/valkey:8"} {
		t.Run(image, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			admin := startRedis(t, image, withACLFile()...)
			e := newRealRedisAPI(t, admin)
			web, api := attachedClient(t, e, "web"), attachedClient(t, e, "web-api")
			for password, answers := range map[string]bool{testRedisPassword: true, "wrong": false} {
				server, err := OpenRedis("redis://"+admin.Options().Addr, password)
				if err != nil {
					t.Fatal(err)
				}
				if err := server.Ping(ctx); (err == nil) != answers {
					t.Errorf("a ping that should answer %v: %v", answers, err)
				}
			}

			if err := api.Set(ctx, "web-api:token", "theirs", 0).Err(); err != nil {
				t.Fatalf("an app writes its own key: %v", err)
			}
			for _, own := range [][]any{
				{"SET", "web:page", "mine", "EX", "60"}, {"GET", "web:page"}, {"HSET", "web:h", "a", "1"}, {"INCR", "web:n"}, {"EXPIRE", "web:n", "60"}, {"DEL", "web:n"},
				{"EVAL", "return redis.call('GET', KEYS[1])", "1", "web:page"}, {"PUBLISH", "web:news", "x"}, {"INFO"}, {"TIME"}, {"PING"},
			} {
				if err := web.Do(ctx, own...).Err(); err != nil {
					t.Errorf("%v on its own keys: %v", own, err)
				}
			}
			for _, theirs := range [][]any{
				{"GET", "web-api:token"}, {"SET", "web-api:token", "x"}, {"DEL", "web-api:token"}, {"DUMP", "web-api:token"}, {"COPY", "web-api:token", "web:copy"}, {"RENAME", "web-api:token", "web:copy"},
				{"MGET", "web:page", "web-api:token"}, {"EVAL", "return redis.call('GET', KEYS[1])", "1", "web-api:token"}, {"EVAL", "return redis.call('GET', 'web-api:token')", "0"},
				{"SORT", "web:page", "BY", "nosort", "GET", "web-api:token"}, {"SUBSCRIBE", "web-api:news"},
				{"KEYS", "*"}, {"SCAN", "0"}, {"RANDOMKEY"}, {"MONITOR"}, {"CLIENT", "TRACKING", "ON", "BCAST"}, {"FUNCTION", "LIST"},
				{"FLUSHALL"}, {"FLUSHDB"}, {"SWAPDB", "0", "1"}, {"ACL", "LIST"}, {"CONFIG", "GET", "*"}, {"SAVE"},
			} {
				err := web.Do(ctx, theirs...).Err()
				if err == nil || !strings.Contains(err.Error(), "NOPERM") && !strings.Contains(err.Error(), "No permissions") && !strings.Contains(err.Error(), "can't access") {
					t.Errorf("%v is not refused: %v", theirs, err)
				}
			}
			if got := admin.Get(ctx, "web-api:token").Val(); got != "theirs" {
				t.Errorf("the other app's key is now %q", got)
			}
		})
	}
}

func TestDetachedAndDestroyedAppsLoseTheirCredentialOnARealRedis(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	admin := startRedis(t, "redis:7", withACLFile()...)
	e := newRealRedisAPI(t, admin)
	reload := func() {
		t.Helper()
		if err := admin.Do(ctx, "ACL", "LOAD").Err(); err != nil {
			t.Fatal(err)
		}
	}
	for app, end := range map[string][2]string{"web": {"/v1/apps/web/redis", ""}, "web-api": {"/v1/apps/web-api", `{"confirm":"web-api"}`}} {
		c := attachedClient(t, e, app)
		reload()
		if err := c.Set(ctx, app+":k", "v", 0).Err(); err != nil {
			t.Fatalf("%s: the credential is lost when Redis reads its ACL file again: %v", app, err)
		}
		if code, body := e.call(t, "DELETE", end[0], e.is.sign("k1", claims(nil)), end[1]); code != 200 {
			t.Fatalf("%s: %d %s", end[0], code, body)
		}
		for range 2 {
			if err := c.Get(ctx, app+":k").Err(); err == nil || !strings.Contains(err.Error(), "WRONGPASS") {
				t.Fatalf("%s: the credential still works: %v", app, err)
			}
			reload()
		}
	}
}

func TestAttachNeedsAnACLFileOnARealRedis(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	admin := startRedis(t, "redis:7", "redis-server", "--requirepass", testRedisPassword)
	e := newRealRedisAPI(t, admin)
	tok := e.is.sign("k1", claims(nil))
	if code, body := e.call(t, "POST", "/v1/apps/web/redis", tok, ""); code != 502 || !strings.Contains(body, "aclfile") {
		t.Fatalf("attach: %d %s", code, body)
	}
	if users := admin.Do(ctx, "ACL", "USERS").String(); strings.Contains(users, "shipelle-app-web") {
		t.Fatalf("users: %s", users)
	}
	if code, body := e.call(t, "DELETE", "/v1/apps/web", tok, `{"confirm":"web"}`); code != 200 {
		t.Fatalf("destroy of an app that was never attached: %d %s", code, body)
	}
}
