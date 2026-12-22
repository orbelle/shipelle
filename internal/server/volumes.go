package server

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/orbelle/shipelle/internal/appconfig"
	"github.com/orbelle/shipelle/internal/arm"
)

const (
	storageAPI         = "2023-05-01"
	defaultVolumeGB    = 1
	maxVolumeGB        = 100
	maxStorageName     = 32
	volumeMountOptions = "dir_mode=0777,file_mode=0777"
	volumePrefix       = "vol-"
)

type Storage struct {
	Account    string
	HTTP       *http.Client
	Now        func() time.Time
	InUseEvery time.Duration
	InUseFor   time.Duration
}

const (
	storageInUse      = "ManagedEnvironmentStorageDeleteInUse"
	defaultInUseEvery = 5 * time.Second
	defaultInUseFor   = 80 * time.Second
)

func (st Storage) inUseEvery() time.Duration {
	if st.InUseEvery > 0 {
		return st.InUseEvery
	}
	return defaultInUseEvery
}

func (st Storage) inUseFor() time.Duration {
	if st.InUseFor > 0 {
		return st.InUseFor
	}
	return defaultInUseFor
}

func storageStillInUse(err error) bool {
	var se *arm.StatusError
	return errors.As(err, &se) && se.Status == http.StatusBadRequest && se.Code == storageInUse
}

type volumeInUseError struct {
	app, volume string
	waited      time.Duration
	err         error
}

func (e *volumeInUseError) Error() string {
	return "Azure still has volume " + e.volume + " of app " + e.app + " in use after " + e.waited.Round(time.Second).String() + " (" + e.err.Error() + ")"
}

func (e *volumeInUseError) Unwrap() error { return e.err }

type Volume struct {
	Name       string `json:"name"`
	SizeGB     int    `json:"sizeGB"`
	Share      string `json:"share"`
	Registered bool   `json:"registered"`
	MountedAt  string `json:"mountedAt,omitempty"`
}

func shareName(app, volume string) string {
	return app + "-" + volume
}

func storageName(app, volume string) string {
	n := shareName(app, volume)
	if len(n) <= maxStorageName {
		return n
	}
	sum := sha256.Sum256([]byte(app + "/" + volume))
	return "v-" + hex.EncodeToString(sum[:])[:24]
}

func (s *Server) sharesPath() string {
	return "/providers/Microsoft.Storage/storageAccounts/" + s.Storage.Account + "/fileServices/default/shares"
}

func (s *Server) keysPath() string {
	return "/providers/Microsoft.Storage/storageAccounts/" + s.Storage.Account + "/listKeys"
}

func envStoragePath(env, name string) string {
	return "/providers/Microsoft.App/managedEnvironments/" + env + "/storages/" + name
}

func lastSegment(id string) string {
	return id[strings.LastIndex(id, "/")+1:]
}

func (s *Server) noStorage(w http.ResponseWriter) bool {
	if s.Storage.Account != "" {
		return false
	}
	fail(w, http.StatusConflict, s.storageOff("volumes"))
	return true
}

func (s *Server) storageOff(what string) string {
	return "env " + s.Env + " has no storage account for " + what + ": SHIPELLE_SERVER_STORAGE_ACCOUNT is unset on the shipelle server"
}

func (s *Server) environmentName(ctx context.Context) (string, error) {
	if s.Self == "" {
		return "", errors.New("this shipelle server does not know its own app (CONTAINER_APP_NAME is unset), so it cannot find the Container Apps environment")
	}
	var self selfApp
	if err := s.ARM.Get(ctx, appPath(s.Self), appsAPI, &self); err != nil {
		return "", err
	}
	id := self.Properties.EnvironmentID
	if id == "" {
		id = self.Properties.ManagedEnvironmentID
	}
	if id == "" {
		return "", errors.New("app " + s.Self + " names no Container Apps environment")
	}
	return lastSegment(id), nil
}

func volumeOf(app, share string) (string, bool) {
	v, ok := strings.CutPrefix(share, app+"-")
	if !ok || appconfig.CheckVolume(v) != nil {
		return "", false
	}
	return v, true
}

func (s *Server) appShares(ctx context.Context, app string) (map[string]int, error) {
	out := map[string]int{}
	err := s.ARM.List(ctx, s.sharesPath(), storageAPI, func(raw json.RawMessage) error {
		var sh struct {
			Name       string `json:"name"`
			Properties struct {
				ShareQuota int `json:"shareQuota"`
			} `json:"properties"`
		}
		if err := json.Unmarshal(raw, &sh); err != nil {
			return err
		}
		if v, ok := volumeOf(app, sh.Name); ok {
			out[v] = sh.Properties.ShareQuota
		}
		return nil
	})
	if err != nil {
		return out, err
	}
	for v := range out {
		own, err := s.shareOwner(ctx, app, v)
		if err != nil {
			return out, err
		}
		if own != shareOwn {
			delete(out, v)
		}
	}
	return out, nil
}

const (
	shareMissing = iota
	shareOwn
	shareForeign
)

const (
	shareMetaApp    = "shipelleapp"
	shareMetaVolume = "shipellevolume"
)

func (s *Server) shareOwner(ctx context.Context, app, volume string) (int, error) {
	var sh struct {
		Properties struct {
			Metadata map[string]string `json:"metadata"`
		} `json:"properties"`
	}
	err := s.ARM.Get(ctx, s.sharesPath()+"/"+shareName(app, volume), storageAPI, &sh)
	if errors.Is(err, arm.ErrNotFound) {
		return shareMissing, nil
	}
	if err != nil {
		return shareMissing, err
	}
	meta := map[string]string{}
	for k, v := range sh.Properties.Metadata {
		meta[strings.ToLower(k)] = v
	}
	if meta[shareMetaApp] == app && meta[shareMetaVolume] == volume {
		return shareOwn, nil
	}
	return shareForeign, nil
}

func (s *Server) registration(ctx context.Context, env, share, storage string) (exists, ours bool, err error) {
	var reg struct {
		Properties struct {
			AzureFile struct {
				AccountName string `json:"accountName"`
				ShareName   string `json:"shareName"`
			} `json:"azureFile"`
		} `json:"properties"`
	}
	err = s.ARM.Get(ctx, envStoragePath(env, storage), appsAPI, &reg)
	if errors.Is(err, arm.ErrNotFound) {
		return false, false, nil
	}
	if err != nil {
		return false, false, err
	}
	f := reg.Properties.AzureFile
	return true, strings.EqualFold(f.AccountName, s.Storage.Account) && f.ShareName == share, nil
}

func (s *Server) foreignRegistration(ctx context.Context, env, share, storage string) (bool, error) {
	exists, ours, err := s.registration(ctx, env, share, storage)
	return exists && !ours, err
}

func (s *Server) envStorages(ctx context.Context, env string) (map[string]bool, error) {
	out := map[string]bool{}
	err := s.ARM.List(ctx, "/providers/Microsoft.App/managedEnvironments/"+env+"/storages", appsAPI, func(raw json.RawMessage) error {
		var st struct {
			Name string `json:"name"`
		}
		if err := json.Unmarshal(raw, &st); err != nil {
			return err
		}
		out[st.Name] = true
		return nil
	})
	return out, err
}

func appMounts(def appDefinition) map[string]string {
	byVolume := map[string]string{}
	for _, v := range def.Properties.Template.Volumes {
		if v["storageType"] == "AzureFile" {
			name, _ := v["name"].(string)
			storage, _ := v["storageName"].(string)
			byVolume[name] = storage
		}
	}
	out := map[string]string{}
	for _, c := range def.Properties.Template.Containers {
		mounts, _ := c["volumeMounts"].([]any)
		for _, m := range mounts {
			mm, ok := m.(map[string]any)
			if !ok {
				continue
			}
			name, _ := mm["volumeName"].(string)
			at, _ := mm["mountPath"].(string)
			if storage, ok := byVolume[name]; ok {
				out[storage] = at
			}
		}
	}
	return out
}

func (s *Server) deployedMounts(ctx context.Context, app string) (map[string]string, error) {
	var def appDefinition
	err := s.ARM.Get(ctx, appPath(app), appsAPI, &def)
	if errors.Is(err, arm.ErrNotFound) {
		return map[string]string{}, nil
	}
	if err != nil {
		return nil, err
	}
	return appMounts(def), nil
}

func (s *Server) volumeFail(w http.ResponseWriter, action, app string, caller Caller, err error) {
	if s.failProtected(w, action, app, caller, err) {
		return
	}
	s.Log.Error(action, "caller", caller.Name, "app", app, "error", err.Error())
	if busy(err) {
		fail(w, http.StatusConflict, err.Error())
		return
	}
	fail(w, http.StatusBadGateway, err.Error())
}

func (s *Server) listVolumes(w http.ResponseWriter, r *http.Request, caller Caller) {
	app := r.PathValue("app")
	if s.noStorage(w) {
		return
	}
	env, err := s.environmentName(r.Context())
	if err != nil {
		s.volumeFail(w, "volume.list", app, caller, err)
		return
	}
	shares, err := s.appShares(r.Context(), app)
	if err != nil {
		s.volumeFail(w, "volume.list", app, caller, err)
		return
	}
	registered, err := s.envStorages(r.Context(), env)
	if err != nil {
		s.volumeFail(w, "volume.list", app, caller, err)
		return
	}
	mounts, err := s.deployedMounts(r.Context(), app)
	if err != nil {
		s.volumeFail(w, "volume.list", app, caller, err)
		return
	}
	vols := []Volume{}
	for v, size := range shares {
		st := storageName(app, v)
		vols = append(vols, Volume{Name: v, SizeGB: size, Share: shareName(app, v), Registered: registered[st], MountedAt: mounts[st]})
	}
	sort.Slice(vols, func(i, j int) bool { return vols[i].Name < vols[j].Name })
	writeJSON(w, http.StatusOK, map[string]any{"env": s.Env, "app": app, "volumes": vols})
}

func (s *Server) createVolume(w http.ResponseWriter, r *http.Request, caller Caller) {
	app := r.PathValue("app")
	var body struct {
		Name   string `json:"name"`
		SizeGB int    `json:"sizeGB"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		fail(w, http.StatusBadRequest, "body must be {\"name\": \"<volume>\", \"sizeGB\": <GB>}")
		return
	}
	if err := appconfig.CheckVolume(body.Name); err != nil {
		fail(w, http.StatusBadRequest, err.Error())
		return
	}
	if body.SizeGB == 0 {
		body.SizeGB = defaultVolumeGB
	}
	if body.SizeGB < 1 || body.SizeGB > maxVolumeGB {
		fail(w, http.StatusBadRequest, fmt.Sprintf("size must be 1 to %d GB", maxVolumeGB))
		return
	}
	if s.noStorage(w) {
		return
	}
	if err := s.refuseIfProtected(r.Context(), "create a volume for", app); err != nil {
		s.volumeFail(w, "volume.create", app, caller, err)
		return
	}
	env, err := s.environmentName(r.Context())
	if err != nil {
		s.volumeFail(w, "volume.create", app, caller, err)
		return
	}
	share, storage := shareName(app, body.Name), storageName(app, body.Name)
	sharePath := s.sharesPath() + "/" + share
	switch owner, err := s.shareOwner(r.Context(), app, body.Name); {
	case err != nil:
		s.volumeFail(w, "volume.create", app, caller, err)
		return
	case owner == shareOwn:
		fail(w, http.StatusConflict, "volume "+body.Name+" of app "+app+" already exists in env "+s.Env+" (shipelle volumes list -a "+app+")")
		return
	case owner == shareForeign:
		fail(w, http.StatusConflict, notOurShare(share))
		return
	}
	switch foreign, err := s.foreignRegistration(r.Context(), env, share, storage); {
	case err != nil:
		s.volumeFail(w, "volume.create", app, caller, err)
		return
	case foreign:
		fail(w, http.StatusConflict, "storage "+storage+" of environment "+env+" exists and was not made by shipelle: give the volume another name")
		return
	}
	shareBody := map[string]any{"properties": map[string]any{"shareQuota": body.SizeGB, "metadata": map[string]string{shareMetaApp: app, shareMetaVolume: body.Name}}}
	if _, err := s.ARM.Do(r.Context(), http.MethodPut, sharePath, storageAPI, shareBody, nil); err != nil {
		s.volumeFail(w, "volume.create", app, caller, err)
		return
	}
	if err := s.registerStorage(r.Context(), env, share, storage); err != nil {
		if _, derr := s.ARM.Do(r.Context(), http.MethodDelete, sharePath, storageAPI, nil, nil); derr != nil && !errors.Is(derr, arm.ErrNotFound) {
			s.Log.Error("volume.create", "caller", caller.Name, "app", app, "volume", body.Name, "step", "share rollback", "error", derr.Error())
		}
		s.volumeFail(w, "volume.create", app, caller, err)
		return
	}
	s.audit("volume.create", caller, app, "volume", body.Name, "sizeGB", body.SizeGB, "share", share, "storage", storage)
	writeJSON(w, http.StatusOK, map[string]any{"env": s.Env, "app": app, "volume": body.Name, "sizeGB": body.SizeGB, "share": share, "storage": storage})
}

func notOurShare(share string) string {
	return "file share " + share + " exists and was not made by shipelle, so shipelle does not change it"
}

func (s *Server) registerStorage(ctx context.Context, env, share, storage string) error {
	var keys struct {
		Keys []struct {
			Value string `json:"value"`
		} `json:"keys"`
	}
	if _, err := s.ARM.Do(ctx, http.MethodPost, s.keysPath(), storageAPI, nil, &keys); err != nil {
		return fmt.Errorf("listing the storage account's keys: %w", err)
	}
	if len(keys.Keys) == 0 || keys.Keys[0].Value == "" {
		return errors.New("the storage account " + s.Storage.Account + " gave no key")
	}
	body := map[string]any{"properties": map[string]any{"azureFile": map[string]string{
		"accountName": s.Storage.Account,
		"accountKey":  keys.Keys[0].Value,
		"shareName":   share,
		"accessMode":  "ReadWrite",
	}}}
	if _, err := s.ARM.Do(ctx, http.MethodPut, envStoragePath(env, storage), appsAPI, body, nil); err != nil {
		return fmt.Errorf("registering the share with environment %s: %w", env, err)
	}
	return nil
}

func (s *Server) deleteEnvStorage(ctx context.Context, env, app, volume string, until time.Time) error {
	start, every := time.Now(), s.Storage.inUseEvery()
	for try := 1; ; try++ {
		_, err := s.ARM.Do(ctx, http.MethodDelete, envStoragePath(env, storageName(app, volume)), appsAPI, nil, nil)
		if !storageStillInUse(err) {
			return err
		}
		if time.Now().Add(every).After(until) {
			return &volumeInUseError{app: app, volume: volume, waited: time.Since(start), err: err}
		}
		s.Log.Warn("volume.remove", "app", app, "volume", volume, "try", try, "error", err.Error())
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(every):
		}
	}
}

func (s *Server) removeVolume(ctx context.Context, env, app, volume string, until time.Time) (bool, error) {
	found := false
	foreign, err := s.foreignRegistration(ctx, env, shareName(app, volume), storageName(app, volume))
	if err != nil {
		return false, err
	}
	if !foreign {
		err := s.deleteEnvStorage(ctx, env, app, volume, until)
		switch {
		case err == nil:
			found = true
		case !errors.Is(err, arm.ErrNotFound):
			return false, err
		}
	}
	_, err = s.ARM.Do(ctx, http.MethodDelete, s.sharesPath()+"/"+shareName(app, volume), storageAPI, nil, nil)
	switch {
	case err == nil:
		found = true
	case !errors.Is(err, arm.ErrNotFound):
		return found, err
	}
	return found, nil
}

func (s *Server) destroyVolume(w http.ResponseWriter, r *http.Request, caller Caller) {
	app, volume := r.PathValue("app"), r.PathValue("volume")
	if err := appconfig.CheckVolume(volume); err != nil {
		fail(w, http.StatusBadRequest, err.Error())
		return
	}
	var body struct {
		Confirm string `json:"confirm"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	_ = json.NewDecoder(r.Body).Decode(&body)
	if body.Confirm != volume {
		fail(w, http.StatusBadRequest, "destroy needs {\"confirm\": \""+volume+"\"}")
		return
	}
	if s.noStorage(w) {
		return
	}
	if err := s.refuseIfProtected(r.Context(), "destroy a volume of", app); err != nil {
		s.volumeFail(w, "volume.destroy", app, caller, err)
		return
	}
	mounts, err := s.deployedMounts(r.Context(), app)
	if err != nil {
		s.volumeFail(w, "volume.destroy", app, caller, err)
		return
	}
	if at, ok := mounts[storageName(app, volume)]; ok {
		fail(w, http.StatusConflict, "volume "+volume+" is mounted at "+at+" by app "+app+": remove its [[mounts]] entry from "+appconfig.File+" and shipelle deploy first")
		return
	}
	env, err := s.environmentName(r.Context())
	if err != nil {
		s.volumeFail(w, "volume.destroy", app, caller, err)
		return
	}
	switch owner, err := s.shareOwner(r.Context(), app, volume); {
	case err != nil:
		s.volumeFail(w, "volume.destroy", app, caller, err)
		return
	case owner == shareForeign:
		fail(w, http.StatusConflict, notOurShare(shareName(app, volume)))
		return
	}
	found, err := s.removeVolume(r.Context(), env, app, volume, time.Now().Add(s.Storage.inUseFor()))
	if err != nil {
		s.volumeFail(w, "volume.destroy", app, caller, err)
		return
	}
	if !found {
		fail(w, http.StatusNotFound, "volume "+volume+" of app "+app+" not found in env "+s.Env)
		return
	}
	s.audit("volume.destroy", caller, app, "volume", volume)
	writeJSON(w, http.StatusOK, map[string]any{"env": s.Env, "app": app, "volume": volume, "destroyed": true})
}

func (s *Server) dropAppVolumes(ctx context.Context, app string) (removed, left []string, err error) {
	removed = []string{}
	if s.Storage.Account == "" {
		return removed, nil, nil
	}
	shares, err := s.appShares(ctx, app)
	if err != nil || len(shares) == 0 {
		return removed, nil, err
	}
	env, err := s.environmentName(ctx)
	if err != nil {
		return removed, nil, err
	}
	names := make([]string, 0, len(shares))
	for v := range shares {
		names = append(names, v)
	}
	sort.Strings(names)
	until := time.Now().Add(s.Storage.inUseFor())
	var firstErr error
	for _, v := range names {
		if _, err := s.removeVolume(ctx, env, app, v, until); err != nil {
			left = append(left, v)
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		removed = append(removed, v)
	}
	return removed, left, firstErr
}

func (s *Server) mountVolumes(ctx context.Context, app, envID string, mounts []appconfig.Mount, container map[string]any) ([]map[string]any, int, error) {
	if len(mounts) == 0 {
		return nil, 0, nil
	}
	if s.Storage.Account == "" {
		return nil, http.StatusConflict, errors.New(s.storageOff("volumes") + ", so it cannot mount " + appconfig.File + "'s [[mounts]]")
	}
	env := lastSegment(envID)
	volumes := []map[string]any{}
	vm, _ := container["volumeMounts"].([]any)
	for _, m := range mounts {
		storage := storageName(app, m.Source)
		share := shareName(app, m.Source)
		exists, ours, err := s.registration(ctx, env, share, storage)
		if err != nil {
			return nil, http.StatusBadGateway, err
		}
		owner := shareMissing
		if exists && ours {
			if owner, err = s.shareOwner(ctx, app, m.Source); err != nil {
				return nil, http.StatusBadGateway, err
			}
		}
		if exists && !ours || owner == shareForeign {
			return nil, http.StatusConflict, errors.New("volume " + m.Source + " of app " + app + ": storage " + storage + " or file share " + share + " was not made by shipelle, so shipelle does not mount it")
		}
		if owner == shareMissing {
			return nil, http.StatusBadRequest, errors.New("volume " + m.Source + " of app " + app + " does not exist in env " + s.Env + ": shipelle volumes create " + m.Source + " -a " + app)
		}
		name := volumePrefix + m.Source
		volumes = append(volumes, map[string]any{"name": name, "storageType": "AzureFile", "storageName": storage, "mountOptions": volumeMountOptions})
		vm = append(vm, map[string]any{"volumeName": name, "mountPath": m.Destination})
	}
	container["volumeMounts"] = vm
	return volumes, 0, nil
}
