package server

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/orbelle/shipelle/internal/azfake"
)

const (
	stAccountPath  = azfake.GroupPath + "/providers/Microsoft.Storage/storageAccounts/devstorage"
	stSharesPath   = stAccountPath + "/fileServices/default/shares"
	stKeysPath     = stAccountPath + "/listKeys"
	envStoragesDir = envID + "/storages"
	fakeAccountKey = "ZmFrZS1hY2NvdW50LWtleS1uZXZlci1zaG93bg=="
)

func withStorage(s *Server) { s.Storage = Storage{Account: testStorageAccount} }

func newVolumeAPI(t *testing.T) (*apiEnv, *azfake.Server) {
	e, az := newDeployAPI(t, "shipelle", withStorage)
	az.ARM[stKeysPath] = `{"keys":[{"keyName":"key1","value":"` + fakeAccountKey + `","permissions":"FULL"}]}`
	return e, az
}

func ownShare(volume string) string {
	return `{"name":"hello-` + volume + `","properties":{"metadata":{"shipelleapp":"hello","shipellevolume":"` + volume + `"}}}`
}

func ownStorage(share string) string {
	return `{"name":"` + share + `","properties":{"azureFile":{"accountName":"` + testStorageAccount + `","shareName":"` + share + `","accessMode":"ReadWrite"}}}`
}

func appMountingVolume(volume, at string) string {
	return `{"name":"hello","tags":{"ManagedBy":"shipelle"},"properties":{"template":{"containers":[{"name":"hello","image":"x","volumeMounts":[{"volumeName":"vol-` + volume + `","mountPath":"` + at + `"}]}],"volumes":[{"name":"vol-` + volume + `","storageType":"AzureFile","storageName":"hello-` + volume + `"}]}}}`
}

func noKey(t *testing.T, e *apiEnv, texts ...string) {
	t.Helper()
	for _, s := range append(texts, e.logs.String()) {
		if strings.Contains(s, fakeAccountKey) {
			t.Fatalf("the account key leaked: %s", s)
		}
	}
}

func TestVolumeCreate(t *testing.T) {
	t.Parallel()
	e, az := newVolumeAPI(t)
	code, body := e.call(t, "POST", "/v1/apps/hello/volumes", e.is.sign("k1", claims(nil)), `{"name":"data","sizeGB":2}`)
	if code != 200 || !strings.Contains(body, `"volume":"data"`) || !strings.Contains(body, `"share":"hello-data"`) || !strings.Contains(body, `"sizeGB":2`) {
		t.Fatalf("create: %d %s", code, body)
	}
	w := az.Writes()
	if len(w) != 3 || w[0].Method != "PUT" || w[0].Path != stSharesPath+"/hello-data" || w[1].Method != "POST" || w[1].Path != stKeysPath || w[2].Method != "PUT" || w[2].Path != envStoragesDir+"/hello-data" {
		t.Fatalf("writes: %+v", w)
	}
	var share struct {
		Properties struct {
			ShareQuota int               `json:"shareQuota"`
			Metadata   map[string]string `json:"metadata"`
		} `json:"properties"`
	}
	if err := json.Unmarshal([]byte(w[0].Body), &share); err != nil || share.Properties.ShareQuota != 2 || share.Properties.Metadata["shipelleapp"] != "hello" || share.Properties.Metadata["shipellevolume"] != "data" {
		t.Fatalf("share: %s", w[0].Body)
	}
	var st struct {
		Properties struct {
			AzureFile map[string]string `json:"azureFile"`
		} `json:"properties"`
	}
	if err := json.Unmarshal([]byte(w[2].Body), &st); err != nil {
		t.Fatal(err)
	}
	if f := st.Properties.AzureFile; f["accountName"] != "devstorage" || f["accountKey"] != fakeAccountKey || f["shareName"] != "hello-data" || f["accessMode"] != "ReadWrite" {
		t.Fatalf("environment storage: %v", f)
	}
	if !strings.Contains(e.logs.String(), `"msg":"volume.create"`) || !strings.Contains(e.logs.String(), `"volume":"data"`) {
		t.Fatalf("no audit:\n%s", e.logs.String())
	}
	noKey(t, e, body)
}

func TestVolumeCreateDefaultSize(t *testing.T) {
	t.Parallel()
	e, az := newVolumeAPI(t)
	if code, body := e.call(t, "POST", "/v1/apps/hello/volumes", e.is.sign("k1", claims(nil)), `{"name":"data"}`); code != 200 || !strings.Contains(body, `"sizeGB":1`) {
		t.Fatalf("create: %d %s", code, body)
	}
	if !strings.Contains(az.Writes()[0].Body, `"shareQuota":1`) {
		t.Fatalf("share: %s", az.Writes()[0].Body)
	}
}

func TestVolumeCreateExists(t *testing.T) {
	t.Parallel()
	e, az := newVolumeAPI(t)
	az.ARM[stSharesPath+"/hello-data"] = ownShare("data")
	code, body := e.call(t, "POST", "/v1/apps/hello/volumes", e.is.sign("k1", claims(nil)), `{"name":"data"}`)
	if code != 409 || !strings.Contains(body, "already exists") {
		t.Fatalf("create twice: %d %s", code, body)
	}
	if w := az.Writes(); len(w) != 0 {
		t.Fatalf("writes: %+v", w)
	}
}

func TestVolumeCreateRollsBackShare(t *testing.T) {
	t.Parallel()
	e, az := newVolumeAPI(t)
	az.Fail["PUT "+envStoragesDir+"/hello-data"] = 400
	code, body := e.call(t, "POST", "/v1/apps/hello/volumes", e.is.sign("k1", claims(nil)), `{"name":"data"}`)
	if code != 502 || !strings.Contains(body, "registering the share") {
		t.Fatalf("create: %d %s", code, body)
	}
	w := az.Writes()
	if len(w) != 4 || w[3].Method != "DELETE" || w[3].Path != stSharesPath+"/hello-data" {
		t.Fatalf("writes: %+v", w)
	}
	if _, ok := az.ARM[stSharesPath+"/hello-data"]; ok {
		t.Fatal("the share was left behind")
	}
	noKey(t, e, body)
}

func TestVolumeCreateNoAccount(t *testing.T) {
	t.Parallel()
	e, az := newDeployAPI(t, "shipelle")
	code, body := e.call(t, "POST", "/v1/apps/hello/volumes", e.is.sign("k1", claims(nil)), `{"name":"data"}`)
	if code != 409 || !strings.Contains(body, "SHIPELLE_SERVER_STORAGE_ACCOUNT") {
		t.Fatalf("create: %d %s", code, body)
	}
	if code, _ := e.call(t, "GET", "/v1/apps/hello/volumes", e.is.sign("k1", claims(nil)), ""); code != 409 {
		t.Fatalf("list: %d", code)
	}
	if w := az.Writes(); len(w) != 0 {
		t.Fatalf("writes: %+v", w)
	}
}

func TestVolumeNames(t *testing.T) {
	t.Parallel()
	e, az := newVolumeAPI(t)
	tok := e.is.sign("k1", claims(nil))
	for _, b := range []string{`{"name":"Data"}`, `{"name":"my-data"}`, `{"name":"1data"}`, `{"name":"abcdefghijklmnop"}`, `{"name":""}`, `{"name":"data","sizeGB":101}`, `{"name":"data","sizeGB":-1}`, `not json`} {
		if code, body := e.call(t, "POST", "/v1/apps/hello/volumes", tok, b); code != 400 {
			t.Errorf("%s: %d %s", b, code, body)
		}
	}
	if code, _ := e.call(t, "DELETE", "/v1/apps/hello/volumes/My-Data", tok, `{"confirm":"My-Data"}`); code != 400 {
		t.Errorf("destroy of a bad name: %d", code)
	}
	if w := az.Writes(); len(w) != 0 {
		t.Fatalf("writes: %+v", w)
	}
}

func TestStorageName(t *testing.T) {
	t.Parallel()
	if n := storageName("hello", "data"); n != "hello-data" {
		t.Fatalf("short: %s", n)
	}
	app := "an-app-with-a-long-name-of-thirty"
	long := storageName(app, "abcdefghijklmno")
	if len(long) > maxStorageName || !strings.HasPrefix(long, "v-") || long != storageName(app, "abcdefghijklmno") || long == storageName(app, "abcdefghijklmnp") {
		t.Fatalf("long: %s", long)
	}
	if shareName(app, "abcdefghijklmno") != app+"-abcdefghijklmno" {
		t.Fatal("share name")
	}
}

func TestVolumeList(t *testing.T) {
	t.Parallel()
	e, az := newVolumeAPI(t)
	az.ARM[stSharesPath] = `{"value":[
		{"name":"hello-data","properties":{"shareQuota":1}},
		{"name":"hello-logs","properties":{"shareQuota":5}},
		{"name":"hello-x-data","properties":{"shareQuota":1}},
		{"name":"hellothere-data","properties":{"shareQuota":1}},
		{"name":"other-data","properties":{"shareQuota":1}}
	]}`
	az.ARM[stSharesPath+"/hello-data"] = ownShare("data")
	az.ARM[stSharesPath+"/hello-logs"] = ownShare("logs")
	az.ARM[envStoragesDir] = `{"value":[{"name":"hello-data"},{"name":"other-data"}]}`
	az.ARM[appsPath+"hello"] = appMountingVolume("data", "/data")
	code, body := e.call(t, "GET", "/v1/apps/hello/volumes", e.is.sign("k1", claims(nil)), "")
	var out struct {
		Volumes []Volume `json:"volumes"`
	}
	if err := json.Unmarshal([]byte(body), &out); code != 200 || err != nil {
		t.Fatalf("list: %d %s", code, body)
	}
	want := []Volume{{Name: "data", SizeGB: 1, Share: "hello-data", Registered: true, MountedAt: "/data"}, {Name: "logs", SizeGB: 5, Share: "hello-logs"}}
	if len(out.Volumes) != 2 || out.Volumes[0] != want[0] || out.Volumes[1] != want[1] {
		t.Fatalf("volumes: %+v", out.Volumes)
	}
	delete(az.ARM, appsPath+"hello")
	if code, body := e.call(t, "GET", "/v1/apps/hello/volumes", e.is.sign("k1", claims(nil)), ""); code != 200 || strings.Contains(body, "mountedAt") {
		t.Fatalf("list before a deploy: %d %s", code, body)
	}
	if w := az.Writes(); len(w) != 0 {
		t.Fatalf("list wrote: %+v", w)
	}
}

func TestVolumeDestroy(t *testing.T) {
	t.Parallel()
	e, az := newVolumeAPI(t)
	az.ARM[stSharesPath+"/hello-data"] = ownShare("data")
	az.ARM[envStoragesDir+"/hello-data"] = ownStorage("hello-data")
	az.ARM[appsPath+"hello"] = `{"name":"hello","tags":{"ManagedBy":"shipelle"},"properties":{"template":{"containers":[{"name":"hello"}]}}}`
	code, body := e.call(t, "DELETE", "/v1/apps/hello/volumes/data", e.is.sign("k1", claims(nil)), `{"confirm":"data"}`)
	if code != 200 || !strings.Contains(body, `"destroyed":true`) {
		t.Fatalf("destroy: %d %s", code, body)
	}
	w := az.Writes()
	if len(w) != 2 || w[0].Method != "DELETE" || w[0].Path != envStoragesDir+"/hello-data" || w[1].Method != "DELETE" || w[1].Path != stSharesPath+"/hello-data" {
		t.Fatalf("writes: %+v", w)
	}
	if !strings.Contains(e.logs.String(), `"msg":"volume.destroy"`) {
		t.Fatalf("no audit:\n%s", e.logs.String())
	}
	if code, body := e.call(t, "DELETE", "/v1/apps/hello/volumes/data", e.is.sign("k1", claims(nil)), `{"confirm":"data"}`); code != 404 || !strings.Contains(body, "not found") {
		t.Fatalf("destroy again: %d %s", code, body)
	}
}

func TestVolumeDestroyConfirm(t *testing.T) {
	t.Parallel()
	e, az := newVolumeAPI(t)
	az.ARM[stSharesPath+"/hello-data"] = ownShare("data")
	for _, b := range []string{"", `{}`, `{"confirm":"hello"}`, `{"confirm":"Data"}`} {
		if code, body := e.call(t, "DELETE", "/v1/apps/hello/volumes/data", e.is.sign("k1", claims(nil)), b); code != 400 || !strings.Contains(body, "confirm") {
			t.Errorf("%q: %d %s", b, code, body)
		}
	}
	if w := az.Writes(); len(w) != 0 {
		t.Fatalf("writes: %+v", w)
	}
}

func TestVolumeDestroyMounted(t *testing.T) {
	t.Parallel()
	e, az := newVolumeAPI(t)
	az.ARM[stSharesPath+"/hello-data"] = ownShare("data")
	az.ARM[envStoragesDir+"/hello-data"] = ownStorage("hello-data")
	az.ARM[appsPath+"hello"] = appMountingVolume("data", "/data")
	code, body := e.call(t, "DELETE", "/v1/apps/hello/volumes/data", e.is.sign("k1", claims(nil)), `{"confirm":"data"}`)
	if code != 409 || !strings.Contains(body, "mounted at /data") || !strings.Contains(body, "[[mounts]]") {
		t.Fatalf("destroy mounted: %d %s", code, body)
	}
	if w := az.Writes(); len(w) != 0 {
		t.Fatalf("writes: %+v", w)
	}
}

func TestVolumesProtectedApp(t *testing.T) {
	t.Parallel()
	e, az := newVolumeAPI(t)
	tok := e.is.sign("k1", claims(nil))
	if code, body := e.call(t, "POST", "/v1/apps/shipelle/volumes", tok, `{"name":"data"}`); code != 409 || !strings.Contains(body, "protected") {
		t.Fatalf("create on the shipelle server: %d %s", code, body)
	}
	az.ARM[appsPath+"tf"] = `{"name":"tf","tags":{"ManagedBy":"terraform"}}`
	if code, body := e.call(t, "DELETE", "/v1/apps/tf/volumes/data", tok, `{"confirm":"data"}`); code != 409 || !strings.Contains(body, "protected") {
		t.Fatalf("destroy on a terraform app: %d %s", code, body)
	}
	if w := az.Writes(); len(w) != 0 {
		t.Fatalf("writes: %+v", w)
	}
}

func TestVolumeRoutesRefuseTokens(t *testing.T) {
	t.Parallel()
	e := newTokenAPI(t)
	e.s.Storage = Storage{Account: testStorageAccount}
	for _, scope := range []string{"", `{"scope":"secrets"}`} {
		tok := e.create(t, "hello", scope)["token"]
		if tok == "" {
			t.Fatal("no token")
		}
		for _, c := range [][3]string{{"GET", "/v1/apps/hello/volumes", ""}, {"POST", "/v1/apps/hello/volumes", `{"name":"data"}`}, {"DELETE", "/v1/apps/hello/volumes/data", `{"confirm":"data"}`}} {
			if code, body := e.call(t, c[0], c[1], tok, c[2]); code != 403 {
				t.Errorf("%s token %s %s: %d %s", scope, c[0], c[1], code, body)
			}
		}
	}
	for _, w := range e.az.Writes() {
		if strings.Contains(w.Path, "Microsoft.Storage") || strings.Contains(w.Path, "/storages/") {
			t.Fatalf("a token reached storage: %+v", w)
		}
	}
}

func TestDestroyRemovesVolumes(t *testing.T) {
	t.Parallel()
	e, az := newVolumeAPI(t)
	az.ARM[appsPath+"hello"] = `{"name":"hello","tags":{"ManagedBy":"shipelle"},"properties":{}}`
	az.ARM[stSharesPath] = `{"value":[{"name":"hello-data"},{"name":"hello-logs"},{"name":"other-data"}]}`
	for _, n := range []string{"hello-data", "hello-logs", "other-data"} {
		az.ARM[stSharesPath+"/"+n] = ownShare(strings.TrimPrefix(n, "hello-"))
		az.ARM[envStoragesDir+"/"+n] = ownStorage(n)
	}
	code, body := e.call(t, "DELETE", "/v1/apps/hello", e.is.sign("k1", claims(nil)), `{"confirm":"hello"}`)
	if code != 200 || !strings.Contains(body, `"volumesRemoved":["data","logs"]`) {
		t.Fatalf("destroy: %d %s", code, body)
	}
	for _, n := range []string{"hello-data", "hello-logs"} {
		if _, ok := az.ARM[stSharesPath+"/"+n]; ok {
			t.Errorf("share %s survived", n)
		}
		if _, ok := az.ARM[envStoragesDir+"/"+n]; ok {
			t.Errorf("storage %s survived", n)
		}
	}
	if _, ok := az.ARM[stSharesPath+"/other-data"]; !ok {
		t.Fatal("another app's share was removed")
	}
	if !strings.Contains(e.logs.String(), `"volumesRemoved":["data","logs"]`) {
		t.Fatalf("no audit:\n%s", e.logs.String())
	}
}

func TestDestroyReportsVolumeLeft(t *testing.T) {
	t.Parallel()
	e, az := newVolumeAPI(t)
	az.ARM[appsPath+"hello"] = `{"name":"hello","tags":{"ManagedBy":"shipelle"},"properties":{}}`
	az.ARM[stSharesPath] = `{"value":[{"name":"hello-data"}]}`
	az.ARM[stSharesPath+"/hello-data"] = ownShare("data")
	az.Fail["DELETE "+stSharesPath+"/hello-data"] = 500
	code, body := e.call(t, "DELETE", "/v1/apps/hello", e.is.sign("k1", claims(nil)), `{"confirm":"hello"}`)
	if code != 502 || !strings.Contains(body, "its volumes data are not removed") || !strings.Contains(body, "run shipelle destroy hello --confirm hello again") {
		t.Fatalf("destroy: %d %s", code, body)
	}
}

func TestConfigStorageAccount(t *testing.T) {
	t.Parallel()
	env := map[string]string{"SHIPELLE_SERVER_VAULT_URL": "https://v", "SHIPELLE_SERVER_ENV": "dev", "AZURE_CLIENT_ID": "c", "SHIPELLE_SERVER_SUBSCRIPTION": "s", "SHIPELLE_SERVER_RESOURCE_GROUP": "rg", "SHIPELLE_SERVER_PUBLIC_URL": "https://shipelle.example.com", "SHIPELLE_SERVER_ALLOWED_EMAIL_DOMAIN": testDomain, "SHIPELLE_SERVER_REGISTRY": testRegistry, "SHIPELLE_SERVER_STORAGE_ACCOUNT": testStorageAccount, "SHIPELLE_SERVER_SERVICE_AUDIENCE_PREFIX": testAudiencePrefix}
	get := func(k string) string { return env[k] }
	if c, err := ConfigFromEnv(get); err != nil || c.StorageAccount != testStorageAccount {
		t.Fatalf("set: %q %v", c.StorageAccount, err)
	}
	env["SHIPELLE_SERVER_STORAGE_ACCOUNT"] = " Other "
	if c, _ := ConfigFromEnv(get); c.StorageAccount != "other" {
		t.Fatalf("lowercased: %q", c.StorageAccount)
	}
	delete(env, "SHIPELLE_SERVER_STORAGE_ACCOUNT")
	if c, err := ConfigFromEnv(get); err != nil || c.StorageAccount != "" {
		t.Fatalf("without a storage account: %q %v", c.StorageAccount, err)
	}
}

func newInUseAPI(t *testing.T, inUse int, bound time.Duration) (*apiEnv, *azfake.Server) {
	e, az := newDeployAPI(t, "shipelle", func(s *Server) {
		s.Storage = Storage{Account: testStorageAccount, InUseEvery: time.Millisecond, InUseFor: bound}
	})
	az.ARM[stKeysPath] = `{"keys":[{"keyName":"key1","value":"` + fakeAccountKey + `","permissions":"FULL"}]}`
	az.ARM[appsPath+"hello"] = `{"name":"hello","tags":{"ManagedBy":"shipelle"},"properties":{}}`
	az.ARM[stSharesPath] = `{"value":[{"name":"hello-data"}]}`
	az.ARM[stSharesPath+"/hello-data"] = ownShare("data")
	az.ARM[envStoragesDir+"/hello-data"] = ownStorage("hello-data")
	az.InUse["DELETE "+envStoragesDir+"/hello-data"] = inUse
	return e, az
}

func TestDestroyWaitsForVolumeInUse(t *testing.T) {
	t.Parallel()
	e, az := newInUseAPI(t, 2, 30*time.Second)
	code, body := e.call(t, "DELETE", "/v1/apps/hello", e.is.sign("k1", claims(nil)), `{"confirm":"hello"}`)
	if code != 200 || !strings.Contains(body, `"volumesRemoved":["data"]`) {
		t.Fatalf("destroy: %d %s", code, body)
	}
	if _, ok := az.ARM[envStoragesDir+"/hello-data"]; ok {
		t.Error("storage survived")
	}
	if _, ok := az.ARM[stSharesPath+"/hello-data"]; ok {
		t.Error("share survived")
	}
	tries := 0
	for _, r := range az.Requests {
		if r.Method == "DELETE" && strings.HasSuffix(r.Path, "/storages/hello-data") {
			tries++
		}
	}
	if tries != 3 {
		t.Fatalf("storage deletes: %d", tries)
	}
}

func TestDestroyVolumeInUseAfterBound(t *testing.T) {
	t.Parallel()
	e, az := newInUseAPI(t, -1, 50*time.Millisecond)
	code, body := e.call(t, "DELETE", "/v1/apps/hello", e.is.sign("k1", claims(nil)), `{"confirm":"hello"}`)
	if code != 502 || !strings.Contains(body, "its volumes data are not removed") || !strings.Contains(body, "Azure still has volume data of app hello in use") || !strings.Contains(body, "run shipelle destroy hello --confirm hello again") {
		t.Fatalf("destroy: %d %s", code, body)
	}
	if _, ok := az.ARM[stSharesPath+"/hello-data"]; !ok {
		t.Fatal("the share was deleted while its storage was in use")
	}
}

func TestRemoveVolumeOtherErrorNoRetry(t *testing.T) {
	t.Parallel()
	e, az := newInUseAPI(t, 0, 30*time.Second)
	az.Fail["DELETE "+envStoragesDir+"/hello-data"] = 500
	code, _ := e.call(t, "DELETE", "/v1/apps/hello", e.is.sign("k1", claims(nil)), `{"confirm":"hello"}`)
	if code != 502 {
		t.Fatalf("destroy: %d", code)
	}
	tries := 0
	for _, r := range az.Requests {
		if r.Method == "DELETE" && strings.HasSuffix(r.Path, "/storages/hello-data") {
			tries++
		}
	}
	if tries != 1 {
		t.Fatalf("a 500 was retried: %d", tries)
	}
}

func TestVolumesOfAnotherToolAreLeftAlone(t *testing.T) {
	t.Parallel()
	e, az := newVolumeAPI(t)
	tok := e.is.sign("k1", claims(nil))
	const foreign = `{"name":"hello-data","properties":{"metadata":{"app":"hello","volume":"data"}}}`
	az.ARM[stSharesPath] = `{"value":[{"name":"hello-data","properties":{"shareQuota":1}}]}`
	az.ARM[stSharesPath+"/hello-data"] = foreign
	az.ARM[envStoragesDir] = `{"value":[{"name":"hello-data"}]}`
	az.ARM[envStoragesDir+"/hello-data"] = `{"name":"hello-data"}`
	az.ARM[appsPath+"hello"] = `{"name":"hello","tags":{"ManagedBy":"shipelle"},"properties":{}}`
	if code, body := e.call(t, "GET", "/v1/apps/hello/volumes", tok, ""); code != 200 || !strings.Contains(body, `"volumes":[]`) {
		t.Errorf("list: %d %s", code, body)
	}
	if code, body := e.call(t, "POST", "/v1/apps/hello/volumes", tok, `{"name":"data"}`); code != 409 || !strings.Contains(body, "was not made by shipelle") {
		t.Errorf("create: %d %s", code, body)
	}
	if code, body := e.call(t, "DELETE", "/v1/apps/hello/volumes/data", tok, `{"confirm":"data"}`); code != 409 || !strings.Contains(body, "was not made by shipelle") {
		t.Errorf("destroy: %d %s", code, body)
	}
	if code, body := e.call(t, "DELETE", "/v1/apps/hello", tok, `{"confirm":"hello"}`); code != 200 || !strings.Contains(body, `"volumesRemoved":[]`) {
		t.Errorf("destroy the app: %d %s", code, body)
	}
	if az.ARM[stSharesPath+"/hello-data"] != foreign || az.ARM[envStoragesDir+"/hello-data"] == "" {
		t.Fatal("another tool's volume was removed")
	}
}

var foreignStorages = []string{
	`{"name":"hello-data","properties":{"azureFile":{"accountName":"otherstorage","shareName":"hello-data"}}}`,
	`{"name":"hello-data","properties":{"nfsAzureFile":{"server":"otherstorage.file.core.windows.net","shareName":"/otherstorage/hello-data"}}}`,
}

func TestARegistrationOfAnotherToolIsLeftAlone(t *testing.T) {
	t.Parallel()
	for _, foreign := range foreignStorages {
		e, az := newVolumeAPI(t)
		tok := e.is.sign("k1", claims(nil))
		az.ARM[envStoragesDir+"/hello-data"] = foreign
		if code, body := e.call(t, "POST", "/v1/apps/hello/volumes", tok, `{"name":"data"}`); code != 409 || !strings.Contains(body, "was not made by shipelle") {
			t.Errorf("create: %d %s", code, body)
		}
		if code, body := e.call(t, "DELETE", "/v1/apps/hello/volumes/data", tok, `{"confirm":"data"}`); code != 404 {
			t.Errorf("destroy: %d %s", code, body)
		}
		if az.ARM[envStoragesDir+"/hello-data"] != foreign {
			t.Fatalf("another tool's registration was touched: %+v", az.Writes())
		}
	}
}
