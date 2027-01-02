package server

import (
	"context"
	"encoding/json"
	"encoding/xml"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/orbelle/shipelle/internal/azfake"
)

const webPath = azfake.GroupPath + "/providers/Microsoft.App/containerApps/web"

type keyEnv struct {
	*storageEnv
	t    *testing.T
	s    *Server
	mu   sync.Mutex
	at   time.Time
	said map[string]string
	tok  string
}

func (e *keyEnv) now() time.Time {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.at
}

func (e *keyEnv) pass(d time.Duration) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.at = e.at.Add(d)
}

func newKeyEnv(t *testing.T) *keyEnv {
	t.Helper()
	e := &keyEnv{t: t, at: time.Date(2026, 12, 7, 10, 0, 0, 0, time.UTC), said: map[string]string{}}
	e.storageEnv = newStorageAPI(t, func(s *Server) {
		s.Storage.Now = e.now
		e.s = s
	})
	e.az.Merge = true
	e.tok = e.is.sign("k1", claims(nil))
	e.create()
	e.az.ARM[accountRel+"/blobServices/default/containers"] = `{"value":[{"name":"web"}]}`
	e.settle(true)
	return e
}

func (e *keyEnv) create() {
	e.t.Helper()
	if code, body := e.call(e.t, "POST", "/v1/storage/web", e.tok, `{"app":"web"}`); code != 200 {
		e.t.Fatalf("create: %d %s", code, body)
	}
}

func (e *keyEnv) app() map[string]any {
	e.t.Helper()
	var app map[string]any
	if err := json.Unmarshal([]byte(e.az.ARM[webPath]), &app); err != nil {
		e.t.Fatal(err)
	}
	return app
}

func (e *keyEnv) setApp(change func(app, props map[string]any)) {
	e.t.Helper()
	app := e.app()
	change(app, app["properties"].(map[string]any))
	raw, _ := json.Marshal(app)
	e.az.ARM[webPath] = string(raw)
}

func (e *keyEnv) settle(healthy bool) {
	e.t.Helper()
	e.setApp(func(_, props map[string]any) {
		name := "web--" + props["template"].(map[string]any)["revisionSuffix"].(string)
		props["latestRevisionName"], props["provisioningState"] = name, "Succeeded"
		health := "Unhealthy"
		if healthy {
			props["latestReadyRevisionName"], health = name, "Healthy"
		}
		e.az.ARM[webPath+"/revisions/"+name] = `{"name":"` + name + `","properties":{"active":true,"healthState":"` + health + `","createdTime":"` + e.now().Format(time.RFC3339) + `"}}`
		secrets, _ := json.Marshal(map[string]any{"value": props["configuration"].(map[string]any)["secrets"]})
		e.az.ARM[webPath+"/listSecrets"] = string(secrets)
	})
}

func (e *keyEnv) tick() {
	e.t.Helper()
	if err := e.s.renewBucketKeys(context.Background(), e.said); err != nil {
		e.t.Fatal(err)
	}
}

func (e *keyEnv) tickAfter(d time.Duration) {
	e.t.Helper()
	e.pass(d)
	e.tick()
}

func (e *keyEnv) ends() map[string]time.Time {
	e.t.Helper()
	e.blob.mu.Lock()
	defer e.blob.mu.Unlock()
	var acl struct {
		Keys []struct {
			ID     string    `xml:"Id"`
			Expiry time.Time `xml:"AccessPolicy>Expiry"`
		} `xml:"SignedIdentifier"`
	}
	if err := xml.Unmarshal(e.blob.bodies["web"], &acl); err != nil {
		e.t.Fatal(err)
	}
	out := map[string]time.Time{}
	for _, k := range acl.Keys {
		out[k.ID] = k.Expiry
	}
	return out
}

func (e *keyEnv) works(id string) bool {
	e.t.Helper()
	return e.ends()[id].After(e.now())
}

func (e *keyEnv) stored() string {
	token, _ := e.fv.value("web--azure-storage-sas-token")
	return keyIDOf(token)
}

func (e *keyEnv) appWrites() int {
	n := 0
	for _, w := range e.az.Writes() {
		if strings.HasPrefix(w.Path, webPath) && !strings.HasSuffix(w.Path, "/listSecrets") {
			n++
		}
	}
	return n
}

func (e *keyEnv) logged(want string) int { return strings.Count(e.logs.String(), want) }

func (e *keyEnv) noKeyLogged() {
	e.t.Helper()
	token, _ := e.fv.value("web--azure-storage-sas-token")
	q := e.blob.verifySAS(e.t, "web", token)
	for _, secret := range []string{e.key, q.Get("sig"), "sig="} {
		if strings.Contains(e.logs.String(), secret) {
			e.t.Fatalf("a key reached the log:\n%s", e.logs.String())
		}
	}
}

const untilDue = 335 * 24 * time.Hour

func (e *keyEnv) renewTo(healthy bool) (old, fresh string) {
	e.t.Helper()
	old = e.stored()
	e.pass(untilDue)
	e.tick()
	e.tickAfter(StorageKeepEvery)
	e.settle(healthy)
	return old, e.stored()
}

func TestAKeyIsRenewedThirtyDaysBeforeItEnds(t *testing.T) {
	t.Parallel()
	e := newKeyEnv(t)
	old, before := e.stored(), e.appWrites()
	e.tickAfter(untilDue - time.Minute)
	if len(e.ends()) != 1 || e.appWrites() != before || e.logged("storage.renew") != 0 {
		t.Fatalf("renewed too early: %v\n%s", e.ends(), e.logs)
	}
	e.tickAfter(time.Minute)
	if len(e.ends()) != 2 || e.appWrites() != before || e.stored() != old {
		t.Fatalf("a new key is made beside the old one first: %v", e.ends())
	}
	e.tick()
	if e.appWrites() != before {
		t.Fatal("the app got the new key before Azure takes it everywhere")
	}
	e.tickAfter(StorageKeepEvery)
	fresh := e.stored()
	if fresh == old || e.appWrites() != before+1 || !e.works(old) || !e.works(fresh) {
		t.Fatalf("the app did not get a new key: %q, %d writes, %v", fresh, e.appWrites()-before, e.ends())
	}
	e.settle(true)
	if carried, _ := e.s.carriedKey(context.Background(), "web"); carried != fresh {
		t.Fatalf("the new revision carries %q, not %q", carried, fresh)
	}
	if e.logged(`"msg":"storage.renew","env":"dev","app":"web","bucket":"web","state":"the app gets the new key in revision web--`) != 1 {
		t.Fatalf("the renewal is not logged:\n%s", e.logs)
	}
	e.noKeyLogged()
}

func TestTheOldKeyEndsOnlyAfterTheNewRevisionServes(t *testing.T) {
	t.Parallel()
	e := newKeyEnv(t)
	old, fresh := e.renewTo(false)
	e.tickAfter(StorageKeepEvery)
	if !e.works(old) || e.ends()[old].Before(e.now().Add(24*time.Hour)) {
		t.Fatalf("the old key ends while the new revision is not healthy: %v", e.ends())
	}
	e.settle(true)
	e.tickAfter(StorageKeepEvery)
	if left := e.ends()[old].Sub(e.now()); left != keyEndsAfter || left < runSeconds*time.Second {
		t.Fatalf("the old key ends in %s: a run of a schedule may still use it", left)
	}
	writes := e.appWrites()
	e.tickAfter(keyEndsAfter + time.Minute)
	if got := e.ends(); len(got) != 1 || !e.works(fresh) {
		t.Fatalf("keys left: %v", got)
	}
	e.tickAfter(StorageKeepEvery)
	if e.appWrites() != writes {
		t.Fatal("the app was changed after its renewal")
	}
}

func TestARevisionThatDoesNotBecomeHealthyIsTriedAgainADayLater(t *testing.T) {
	t.Parallel()
	e := newKeyEnv(t)
	old, fresh := e.renewTo(false)
	writes := e.appWrites()
	for range 4 {
		e.tickAfter(5 * time.Hour)
	}
	if e.appWrites() != writes || !e.works(old) || !e.works(fresh) {
		t.Fatalf("within the day: %d writes, %v", e.appWrites()-writes, e.ends())
	}
	if e.logged(`"level":"ERROR","msg":"storage.renew","env":"dev","app":"web","bucket":"web","error":"revision web--`) != 1 {
		t.Fatalf("the failure is not logged once:\n%s", e.logs)
	}
	e.tickAfter(4 * time.Hour)
	if e.appWrites() != writes+1 {
		t.Fatalf("not tried again after a day: %d writes", e.appWrites()-writes)
	}
	for range 40 {
		e.settle(false)
		e.tickAfter(24 * time.Hour)
	}
	if !e.works(old) {
		t.Fatalf("the old key ended though no new revision serves: %v", e.ends())
	}
	e.settle(true)
	e.tickAfter(StorageKeepEvery)
	if e.ends()[old].Sub(e.now()) != keyEndsAfter {
		t.Fatalf("the renewal did not end: %v", e.ends())
	}
	e.noKeyLogged()
}

func TestAnAppThatIsHeldIsNotDisturbed(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name, note string
		hold, free func(app, props map[string]any)
	}{
		{"stopped", "the app is stopped",
			func(_, p map[string]any) { p["runningStatus"] = "Stopped" },
			func(_, p map[string]any) { p["runningStatus"] = "Running" }},
		{"protected", "the app is protected",
			func(a, _ map[string]any) { a["tags"].(map[string]any)["Protected"] = "true" },
			func(a, _ map[string]any) { delete(a["tags"].(map[string]any), "Protected") }},
		{"being deployed", "the app is being deployed",
			func(_, p map[string]any) { p["provisioningState"] = "InProgress" },
			func(_, p map[string]any) { p["provisioningState"] = "Succeeded" }},
		{"canary", "an earlier revision has the traffic",
			func(_, p map[string]any) {
				p["configuration"].(map[string]any)["ingress"] = map[string]any{"traffic": []any{map[string]any{"revisionName": "web--old", "weight": 100}}}
			},
			func(_, p map[string]any) { delete(p["configuration"].(map[string]any), "ingress") }},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			e := newKeyEnv(t)
			old, writes := e.stored(), e.appWrites()
			e.setApp(c.hold)
			e.pass(untilDue)
			for range 50 {
				e.tickAfter(20 * time.Hour)
			}
			if e.appWrites() != writes || e.stored() != old || !e.works(old) || len(e.ends()) != 1 {
				t.Fatalf("%d writes, %v\n%s", e.appWrites()-writes, e.ends(), e.logs)
			}
			if e.logged(c.note) != 1 {
				t.Fatalf("not reported once:\n%s", e.logs)
			}
			if code, body := e.call(t, "GET", "/v1/storage", e.tok, ""); code != 200 || !strings.Contains(body, c.note) {
				t.Fatalf("list: %d %s", code, body)
			}
			e.setApp(c.free)
			e.tickAfter(StorageKeepEvery)
			e.tickAfter(StorageKeepEvery)
			if e.appWrites() != writes+1 || e.stored() == old {
				t.Fatalf("not renewed after that: %d writes", e.appWrites()-writes)
			}
		})
	}
}

func TestADeployThatIsNotHealthyYetIsNotDisturbed(t *testing.T) {
	t.Parallel()
	e := newKeyEnv(t)
	e.pass(untilDue)
	e.setApp(func(_, p map[string]any) { p["template"].(map[string]any)["revisionSuffix"] = "mine" })
	e.settle(false)
	writes := e.appWrites()
	e.tick()
	if len(e.ends()) != 1 || e.appWrites() != writes || e.logged("the app is being deployed") != 1 {
		t.Fatalf("disturbed: %v\n%s", e.ends(), e.logs)
	}
}

func TestABucketWhoseAppIsGoneIsLeft(t *testing.T) {
	t.Parallel()
	e := newKeyEnv(t)
	delete(e.az.ARM, webPath)
	e.tickAfter(untilDue)
	if len(e.ends()) != 1 || e.logged("the app is gone") != 1 {
		t.Fatalf("%v\n%s", e.ends(), e.logs)
	}
}

func TestTwoServersRenewAKeyOnce(t *testing.T) {
	t.Parallel()
	e := newKeyEnv(t)
	writes := e.appWrites()
	together := func() {
		var wg sync.WaitGroup
		for range 6 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				if err := e.s.renewBucketKeys(context.Background(), map[string]string{}); err != nil {
					t.Error(err)
				}
			}()
		}
		wg.Wait()
	}
	e.pass(untilDue)
	together()
	if len(e.ends()) != 2 {
		t.Fatalf("keys: %v", e.ends())
	}
	e.pass(StorageKeepEvery)
	together()
	if len(e.ends()) != 2 || e.appWrites() != writes+1 {
		t.Fatalf("%d revisions, keys %v", e.appWrites()-writes, e.ends())
	}
	if len(e.blob.leases) != 0 {
		t.Fatalf("a lock is left: %v", e.blob.leases)
	}
}

func TestAnOldKeyNearItsEndIsNotTakenForAReplacedOne(t *testing.T) {
	t.Parallel()
	e := newKeyEnv(t)
	old, _ := e.renewTo(false)
	e.pass(e.ends()[old].Sub(e.now()) - 30*time.Minute)
	e.tick()
	if left := e.ends()[old].Sub(e.now()); left != keyKeptFor {
		t.Fatalf("the old key ends in %s though the new revision does not serve", left)
	}
}

func TestABusyAppIsTriedAgainSoon(t *testing.T) {
	t.Parallel()
	e := newKeyEnv(t)
	e.tickAfter(untilDue)
	writes := e.appWrites()
	e.az.Busy["PATCH "+webPath] = true
	e.tickAfter(StorageKeepEvery)
	delete(e.az.Busy, "PATCH "+webPath)
	e.tickAfter(StorageKeepEvery)
	if e.appWrites() != writes+2 {
		t.Fatalf("writes: %d", e.appWrites()-writes)
	}
}

func TestCreateAgainEndsEveryKeyAtOnce(t *testing.T) {
	t.Parallel()
	e := newKeyEnv(t)
	old, fresh := e.renewTo(false)
	e.pass(time.Minute)
	e.create()
	got := e.ends()
	if len(got) != 1 || !got[old].IsZero() || !got[fresh].IsZero() || !e.works(e.stored()) {
		t.Fatalf("keys after create: %v", got)
	}
	e.settle(true)
	writes := e.appWrites()
	e.tickAfter(StorageKeepEvery)
	if len(e.ends()) != 1 || e.appWrites() != writes {
		t.Fatalf("an old key came back: %v", e.ends())
	}
}

func TestCreateWaitsForARenewal(t *testing.T) {
	t.Parallel()
	e := newKeyEnv(t)
	quick := normalWaits
	quick.keyEvery, quick.keyWait = time.Millisecond, 20*time.Millisecond
	e.s.waits = &quick
	old := e.stored()
	e.pass(time.Minute)
	e.blob.mu.Lock()
	e.blob.leases["web"] = "another-server"
	e.blob.mu.Unlock()
	if code, body := e.call(t, "POST", "/v1/storage/web", e.tok, `{"app":"web"}`); code != http.StatusConflict || !strings.Contains(body, "run the same command again") || e.stored() != old {
		t.Fatalf("create: %d %s", code, body)
	}
}

func TestAKeyOfSomeoneElseStays(t *testing.T) {
	t.Parallel()
	e := newKeyEnv(t)
	e.blob.mu.Lock()
	e.blob.bodies["web"] = []byte(strings.Replace(string(e.blob.bodies["web"]), "</SignedIdentifiers>", "<SignedIdentifier><Id>operator</Id><AccessPolicy><Start>2026-12-07T10:00:00Z</Start><Expiry>2026-12-08T10:00:00Z</Expiry><Permission>racwdl</Permission></AccessPolicy></SignedIdentifier></SignedIdentifiers>", 1))
	e.blob.mu.Unlock()
	e.renewTo(true)
	e.tickAfter(StorageKeepEvery)
	e.tickAfter(keyEndsAfter + time.Minute)
	ids, _ := e.blob.acl("web")
	if len(ids) != 2 || !slices.Contains(ids, "operator") || e.ends()["operator"] != time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC) {
		t.Fatalf("policies: %v", e.ends())
	}
}

func TestStorageListShowsUntilWhenAKeyIsValid(t *testing.T) {
	t.Parallel()
	e := newKeyEnv(t)
	if code, body := e.call(t, "GET", "/v1/storage", e.tok, ""); code != 200 || !strings.Contains(body, `"keysValidUntil":["2027-12-07T10:00:00Z"]}`) {
		t.Fatalf("list: %d %s", code, body)
	}
	e.renewTo(true)
	e.tickAfter(StorageKeepEvery)
	code, body := e.call(t, "GET", "/v1/storage", e.tok, "")
	if code != 200 || strings.Count(body, "the old one ends at 2027-11-07T11:20:00Z") != 1 || strings.Contains(body, "sig=") {
		t.Fatalf("list: %d %s", code, body)
	}
}

func TestKeepBucketKeysRunsWithAStorageAccount(t *testing.T) {
	t.Parallel()
	e := newKeyEnv(t)
	e.pass(untilDue)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		e.s.KeepBucketKeys(ctx, time.Millisecond)
		close(done)
	}()
	for until := time.Now().Add(10 * time.Second); len(e.ends()) != 2; {
		if time.Now().After(until) {
			t.Fatal("no key was made")
		}
		time.Sleep(time.Millisecond)
	}
	cancel()
	<-done
}

func TestTheOldKeyStaysUntilTheSchedulesHaveTheNewOne(t *testing.T) {
	t.Parallel()
	e := newKeyEnv(t)
	jobs := azfake.GroupPath + jobsPath
	job := `{"name":"web-nightly","tags":{"ManagedBy":"shipelle","App":"web","Schedule":"nightly"},"properties":{"configuration":{"secrets":[]},"template":{"containers":[{"name":"schedule","command":["/job"]}]}}}`
	e.az.ARM[jobs], e.az.ARM[jobs+"/web-nightly"] = `{"value":[`+job+`]}`, job
	e.az.Fail["PATCH "+jobs+"/web-nightly"] = 500
	old, fresh := e.renewTo(true)
	e.tickAfter(StorageKeepEvery)
	if e.ends()[old].Sub(e.now()) <= keyEndsAfter {
		t.Fatalf("the old key ends though a schedule still has it: %v", e.ends())
	}
	delete(e.az.Fail, "PATCH "+jobs+"/web-nightly")
	e.tickAfter(StorageKeepEvery)
	if e.ends()[old].Sub(e.now()) != keyEndsAfter || !strings.Contains(e.az.ARM[jobs+"/web-nightly"], "si="+fresh) {
		t.Fatalf("the schedule did not get the new key: %v %s", e.ends(), e.az.ARM[jobs+"/web-nightly"])
	}
}
