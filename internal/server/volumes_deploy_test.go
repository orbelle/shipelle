package server

import (
	"strings"
	"testing"
)

const mountsTOML = helloTOML + `
[[mounts]]
source = "data"
destination = "/data"

[deploy]
release_command = ["/hello", "migrate"]
`

func volumeTemplate(t *testing.T, body map[string]any) (volumes []any, mounts []any, inits []any) {
	t.Helper()
	tpl := body["properties"].(map[string]any)["template"].(map[string]any)
	volumes, _ = tpl["volumes"].([]any)
	c := tpl["containers"].([]any)[0].(map[string]any)
	mounts, _ = c["volumeMounts"].([]any)
	inits, _ = tpl["initContainers"].([]any)
	return
}

func hasEntry(list []any, want map[string]any) bool {
	for _, x := range list {
		m, ok := x.(map[string]any)
		if !ok {
			continue
		}
		all := true
		for k, v := range want {
			if m[k] != v {
				all = false
			}
		}
		if all {
			return true
		}
	}
	return false
}

func TestDeployMounts(t *testing.T) {
	t.Parallel()
	e, az := newDeployAPI(t, "shipelle", withStorage)
	az.ARM[envStoragesDir+"/hello-data"] = ownStorage("hello-data")
	az.ARM[stSharesPath+"/hello-data"] = ownShare("data")
	code, body := e.call(t, "POST", "/v1/apps/hello/deploy", e.is.sign("k1", claims(nil)), deployBody(mountsTOML, "v0.1.0"))
	if code != 200 {
		t.Fatalf("deploy: %d %s", code, body)
	}
	_, put := onlyWrite(t, az)
	vols, mounts, inits := volumeTemplate(t, put)
	if !hasEntry(vols, map[string]any{"name": "vol-data", "storageType": "AzureFile", "storageName": "hello-data", "mountOptions": volumeMountOptions}) || !hasEntry(vols, map[string]any{"name": secretsVolume}) {
		t.Fatalf("volumes: %v", vols)
	}
	if !hasEntry(mounts, map[string]any{"volumeName": "vol-data", "mountPath": "/data"}) || !hasEntry(mounts, map[string]any{"volumeName": secretsVolume}) {
		t.Fatalf("mounts: %v", mounts)
	}
	if len(inits) != 1 {
		t.Fatalf("inits: %v", inits)
	}
	initMounts, _ := inits[0].(map[string]any)["volumeMounts"].([]any)
	if !hasEntry(initMounts, map[string]any{"volumeName": "vol-data", "mountPath": "/data"}) {
		t.Fatalf("the release command does not mount the volume: %v", inits[0])
	}
}

func TestDeployMountMissingVolume(t *testing.T) {
	t.Parallel()
	e, az := newDeployAPI(t, "shipelle", withStorage)
	code, body := e.call(t, "POST", "/v1/apps/hello/deploy", e.is.sign("k1", claims(nil)), deployBody(mountsTOML, "v0.1.0"))
	if code != 400 || !strings.Contains(body, "shipelle volumes create data -a hello") {
		t.Fatalf("deploy: %d %s", code, body)
	}
	if w := az.Writes(); len(w) != 0 {
		t.Fatalf("a refused deploy wrote: %+v", w)
	}
}

func TestDeployDoesNotMountAnotherToolsStorage(t *testing.T) {
	t.Parallel()
	type setup struct{ storage, share string }
	cases := []setup{{ownStorage("hello-data"), `{"name":"hello-data","properties":{"metadata":{"app":"hello"}}}`}}
	for _, f := range foreignStorages {
		cases = append(cases, setup{f, ownShare("data")})
	}
	for _, c := range cases {
		e, az := newDeployAPI(t, "shipelle", withStorage)
		az.ARM[envStoragesDir+"/hello-data"], az.ARM[stSharesPath+"/hello-data"] = c.storage, c.share
		code, body := e.call(t, "POST", "/v1/apps/hello/deploy", e.is.sign("k1", claims(nil)), deployBody(mountsTOML, "v0.1.0"))
		if code != 409 || !strings.Contains(body, "was not made by shipelle") {
			t.Errorf("%s: %d %s", c.storage, code, body)
		}
		if w := az.Writes(); len(w) != 0 {
			t.Errorf("a refused deploy wrote: %+v", w)
		}
	}
}

func TestDeployMountNoAccount(t *testing.T) {
	t.Parallel()
	e, az := newDeployAPI(t, "shipelle")
	code, body := e.call(t, "POST", "/v1/apps/hello/deploy", e.is.sign("k1", claims(nil)), deployBody(mountsTOML, "v0.1.0"))
	if code != 409 || !strings.Contains(body, "SHIPELLE_SERVER_STORAGE_ACCOUNT") {
		t.Fatalf("deploy: %d %s", code, body)
	}
	if w := az.Writes(); len(w) != 0 {
		t.Fatalf("writes: %+v", w)
	}
}

func TestDeployWithoutMountsDropsThem(t *testing.T) {
	t.Parallel()
	e, az := newDeployAPI(t, "shipelle", withStorage)
	az.ARM[appsPath+"hello"] = appMountingVolume("data", "/data")
	az.ARM[envStoragesDir+"/hello-data"] = ownStorage("hello-data")
	az.ARM[stSharesPath+"/hello-data"] = ownShare("data")
	code, body := e.call(t, "POST", "/v1/apps/hello/deploy", e.is.sign("k1", claims(nil)), deployBody(helloTOML, "v0.1.1"))
	if code != 200 {
		t.Fatalf("deploy: %d %s", code, body)
	}
	_, patch := onlyWrite(t, az)
	vols, mounts, _ := volumeTemplate(t, patch)
	if hasEntry(vols, map[string]any{"storageType": "AzureFile"}) || hasEntry(mounts, map[string]any{"volumeName": "vol-data"}) {
		t.Fatalf("the unmounted volume stayed: %v %v", vols, mounts)
	}
	if _, ok := az.ARM[envStoragesDir+"/hello-data"]; !ok {
		t.Fatal("the deploy removed the volume")
	}
}

func TestSyncKeepsVolumeMounts(t *testing.T) {
	t.Parallel()
	e, az := newDeployAPI(t, "shipelle", withStorage)
	az.ARM[appsPath+"hello"] = appMountingVolume("data", "/data")
	code, body := e.call(t, "POST", "/v1/apps/hello/secrets/sync", e.is.sign("k1", claims(nil)), `{"names":["greeting"]}`)
	if code != 200 {
		t.Fatalf("sync: %d %s", code, body)
	}
	_, patch := onlyWrite(t, az)
	vols, mounts, _ := volumeTemplate(t, patch)
	if !hasEntry(vols, map[string]any{"name": "vol-data", "storageType": "AzureFile", "storageName": "hello-data"}) || !hasEntry(vols, map[string]any{"name": secretsVolume}) {
		t.Fatalf("volumes: %v", vols)
	}
	if !hasEntry(mounts, map[string]any{"volumeName": "vol-data", "mountPath": "/data"}) || !hasEntry(mounts, map[string]any{"volumeName": secretsVolume}) {
		t.Fatalf("mounts: %v", mounts)
	}
}
