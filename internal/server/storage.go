package server

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/policy"
	"github.com/Azure/azure-sdk-for-go/sdk/storage/azblob/container"
	"github.com/Azure/azure-sdk-for-go/sdk/storage/azblob/sas"

	"github.com/orbelle/shipelle/internal/apps"
	"github.com/orbelle/shipelle/internal/arm"
	"github.com/orbelle/shipelle/internal/secretname"
)

const (
	storagePermission = "racwdl"
	storagePolicyTTL  = 365 * 24 * time.Hour
	bucketMetaApp     = "app"
	bucketMetaBy      = "managedby"
	bucketMetaCaller  = "createdby"
)

var bucketVars = []string{"BUCKET_NAME", "AZURE_STORAGE_ACCOUNT", "AZURE_STORAGE_BLOB_ENDPOINT", "AZURE_STORAGE_SAS_TOKEN"}

type storageAccount struct {
	Name     string
	Endpoint string
}

type bucket struct {
	Name     string `json:"name"`
	App      string `json:"app"`
	Created  string `json:"created,omitempty"`
	By       string `json:"createdBy,omitempty"`
	external bool
}

type storageRefusal struct {
	status int
	msg    string
}

func (e *storageRefusal) Error() string {
	return e.msg
}

func storedName(v string) string {
	name, err := secretname.Normalize(v)
	if err != nil {
		return v
	}
	return name
}

func storedNames(vars []string) []string {
	out := make([]string, 0, len(vars))
	for _, v := range vars {
		out = append(out, storedName(v))
	}
	return out
}

func bucketSecret(app, v string) string {
	return secretname.Vault(app, storedName(v))
}

func checkBucket(name string) error {
	if err := secretname.CheckApp(name); err != nil {
		return errors.New("bucket name: " + err.Error())
	}
	return nil
}

func (st Storage) now() time.Time {
	if st.Now != nil {
		return st.Now()
	}
	return time.Now()
}

func accountPath(name string) string {
	return "/providers/Microsoft.Storage/storageAccounts/" + name
}

func containerPath(account, name string) string {
	return accountPath(account) + "/blobServices/default/containers/" + name
}

type accountBody struct {
	Name       string `json:"name"`
	Properties struct {
		PrimaryEndpoints struct {
			Blob string `json:"blob"`
		} `json:"primaryEndpoints"`
	} `json:"properties"`
}

func (a accountBody) account() storageAccount {
	ep := a.Properties.PrimaryEndpoints.Blob
	if ep == "" {
		ep = "https://" + a.Name + ".blob.core.windows.net/"
	}
	if !strings.HasSuffix(ep, "/") {
		ep += "/"
	}
	return storageAccount{Name: a.Name, Endpoint: ep}
}

func (s *Server) storageAccount(ctx context.Context) (storageAccount, error) {
	name := s.Storage.Account
	if name == "" {
		return storageAccount{}, &storageRefusal{http.StatusConflict, s.storageOff("buckets")}
	}
	var a accountBody
	if err := s.ARM.Get(ctx, accountPath(name), storageAPI, &a); err != nil {
		if errors.Is(err, arm.ErrNotFound) {
			return storageAccount{}, &storageRefusal{http.StatusConflict, "storage account " + name + " (SHIPELLE_SERVER_STORAGE_ACCOUNT) is not in env " + s.Env}
		}
		return storageAccount{}, err
	}
	if a.Name == "" {
		a.Name = name
	}
	return a.account(), nil
}

type containerBody struct {
	Name       string `json:"name"`
	Properties struct {
		Metadata         map[string]string `json:"metadata"`
		LastModifiedTime string            `json:"lastModifiedTime"`
	} `json:"properties"`
}

func (c containerBody) bucket() bucket {
	m := map[string]string{}
	for k, v := range c.Properties.Metadata {
		m[strings.ToLower(k)] = v
	}
	return bucket{Name: c.Name, App: m[bucketMetaApp], Created: c.Properties.LastModifiedTime, By: m[bucketMetaCaller], external: m[bucketMetaBy] != DeployedBy}
}

func (s *Server) getBucket(ctx context.Context, account, name string) (bucket, bool, error) {
	var c containerBody
	if err := s.ARM.Get(ctx, containerPath(account, name), storageAPI, &c); err != nil {
		if errors.Is(err, arm.ErrNotFound) {
			return bucket{}, false, nil
		}
		return bucket{}, false, err
	}
	if c.Name == "" {
		c.Name = name
	}
	return c.bucket(), true, nil
}

func (s *Server) accountKey(ctx context.Context, account string) (string, error) {
	var keys struct {
		Keys []struct {
			KeyName string `json:"keyName"`
			Value   string `json:"value"`
		} `json:"keys"`
	}
	if _, err := s.ARM.Do(ctx, http.MethodPost, accountPath(account)+"/listKeys", storageAPI, nil, &keys); err != nil {
		return "", err
	}
	for _, k := range keys.Keys {
		if k.Value != "" {
			return k.Value, nil
		}
	}
	return "", errors.New("storage account " + account + " returned no key")
}

func (s *Server) containerClient(acct storageAccount, name, key string) (*container.Client, *container.SharedKeyCredential, error) {
	cred, err := container.NewSharedKeyCredential(acct.Name, key)
	if err != nil {
		return nil, nil, err
	}
	opts := &container.ClientOptions{ClientOptions: azcore.ClientOptions{Retry: policy.RetryOptions{MaxRetries: 2}}}
	if s.Storage.HTTP != nil {
		opts.Transport = s.Storage.HTTP
	}
	c, err := container.NewClientWithSharedKeyCredential(acct.Endpoint+name, cred, opts)
	return c, cred, err
}

func (s *Server) issueBucketSAS(ctx context.Context, acct storageAccount, name string) (string, error) {
	key, err := s.accountKey(ctx, acct.Name)
	if err != nil {
		return "", err
	}
	c, cred, err := s.containerClient(acct, name, key)
	if err != nil {
		return "", err
	}
	now := s.Storage.now().UTC().Truncate(time.Second)
	id := "shipelle-" + now.Format("20060102T150405Z")
	start, expiry, perm := now.Add(-5*time.Minute), now.Add(storagePolicyTTL), storagePermission
	acl := []*container.SignedIdentifier{{ID: &id, AccessPolicy: &container.AccessPolicy{Start: &start, Expiry: &expiry, Permission: &perm}}}
	if _, err := c.SetAccessPolicy(ctx, &container.SetAccessPolicyOptions{ContainerACL: acl}); err != nil {
		return "", fmt.Errorf("set the access policy of bucket %s: %w", name, err)
	}
	q, err := sas.BlobSignatureValues{Protocol: sas.ProtocolHTTPS, ContainerName: name, Identifier: id}.SignWithSharedKey(cred)
	if err != nil {
		return "", err
	}
	return q.Encode(), nil
}

func (s *Server) revokeBucketSAS(ctx context.Context, acct storageAccount, name string) error {
	key, err := s.accountKey(ctx, acct.Name)
	if err != nil {
		return err
	}
	c, _, err := s.containerClient(acct, name, key)
	if err != nil {
		return err
	}
	if _, err := c.SetAccessPolicy(ctx, &container.SetAccessPolicyOptions{ContainerACL: []*container.SignedIdentifier{}}); err != nil {
		return fmt.Errorf("revoke the access policy of bucket %s: %w", name, err)
	}
	return nil
}

func (s *Server) storageFail(w http.ResponseWriter, action, app string, caller Caller, err error) {
	var refused *storageRefusal
	var rr *rollRefusal
	switch {
	case errors.As(err, &refused):
		s.Log.Warn(action+" refused", "caller", caller.Name, "oid", caller.OID, "env", s.Env, "app", app, "reason", refused.msg)
		fail(w, refused.status, refused.msg)
	case errors.As(err, &rr):
		s.Log.Warn(action+" refused", "caller", caller.Name, "oid", caller.OID, "env", s.Env, "app", app, "reason", rr.msg)
		fail(w, rr.status, rr.msg)
	default:
		s.armFail(w, action, app, caller, err)
	}
}

func (s *Server) ownBuckets(ctx context.Context, account string) ([]bucket, error) {
	var names []string
	err := s.ARM.List(ctx, accountPath(account)+"/blobServices/default/containers", storageAPI, func(raw json.RawMessage) error {
		var c containerBody
		if err := json.Unmarshal(raw, &c); err != nil {
			return err
		}
		names = append(names, c.Name)
		return nil
	})
	if err != nil && !errors.Is(err, arm.ErrNotFound) {
		return nil, err
	}
	buckets := []bucket{}
	for _, name := range names {
		b, found, err := s.getBucket(ctx, account, name)
		if err != nil {
			return nil, err
		}
		if found && !b.external {
			buckets = append(buckets, b)
		}
	}
	slices.SortFunc(buckets, func(a, b bucket) int { return cmp.Compare(a.Name, b.Name) })
	return buckets, nil
}

func (s *Server) listStorage(w http.ResponseWriter, r *http.Request, caller Caller) {
	acct, err := s.storageAccount(r.Context())
	if err != nil {
		s.storageFail(w, "storage.list", "", caller, err)
		return
	}
	buckets, err := s.ownBuckets(r.Context(), acct.Name)
	if err != nil {
		s.storageFail(w, "storage.list", "", caller, err)
		return
	}
	buckets = slices.DeleteFunc(buckets, func(b bucket) bool { return caller.outside(b.App) })
	writeJSON(w, http.StatusOK, map[string]any{"env": s.Env, "account": acct.Name, "buckets": buckets})
}

func (s *Server) createStorage(w http.ResponseWriter, r *http.Request, caller Caller) {
	name := r.PathValue("bucket")
	if err := checkBucket(name); err != nil {
		fail(w, http.StatusBadRequest, err.Error())
		return
	}
	var body struct {
		App string `json:"app"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.App == "" {
		fail(w, http.StatusBadRequest, "body must be JSON {\"app\": \"<app>\"}")
		return
	}
	app := body.App
	if err := s.withinLimit(caller.Name, target{about: aboutPathApp, app: app, open: true}); err != nil {
		s.storageFail(w, "storage.create", app, caller, err)
		return
	}
	if msg := checkNames(app, ""); msg != "" {
		fail(w, http.StatusBadRequest, msg)
		return
	}
	res, err := s.makeBucket(r.Context(), name, app, caller)
	if err != nil {
		s.storageFail(w, "storage.create", app, caller, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) makeBucket(ctx context.Context, name, app string, caller Caller) (map[string]any, error) {
	if by := apps.SelfProtection(app, s.Self); by != "" {
		return nil, &storageRefusal{http.StatusConflict, protectedMessage("give a bucket to", app, by)}
	}
	var def appDefinition
	if err := s.ARM.Get(ctx, appPath(app), appsAPI, &def); err != nil {
		return nil, s.orSandbox(ctx, "give a bucket to", app, err)
	}
	if by := apps.Protection(app, def.Tags, s.Self); by != "" {
		return nil, &storageRefusal{http.StatusConflict, protectedMessage("give a bucket to", app, by)}
	}
	held, err := s.Vault.Get(ctx, bucketSecret(app, "BUCKET_NAME"))
	switch {
	case errors.Is(err, ErrSecretNotFound):
	case err != nil:
		return nil, err
	case held != name:
		return nil, &storageRefusal{http.StatusConflict, "app " + app + " already has bucket " + held + " (BUCKET_NAME): shipelle storage destroy " + held + " first, or unset BUCKET_NAME"}
	}
	acct, err := s.storageAccount(ctx)
	if err != nil {
		return nil, err
	}
	existing, found, err := s.getBucket(ctx, acct.Name, name)
	if err != nil {
		return nil, err
	}
	switch {
	case found && caller.outside(existing.App):
		return nil, s.bucketRefusal(caller, name)
	case found && existing.external:
		return nil, &storageRefusal{http.StatusConflict, "bucket " + name + " exists and was not made by shipelle"}
	case found && existing.App != app:
		return nil, &storageRefusal{http.StatusConflict, "bucket " + name + " belongs to app " + existing.App}
	}
	if !found {
		put := map[string]any{"properties": map[string]any{"publicAccess": "None", "metadata": map[string]string{bucketMetaApp: app, bucketMetaBy: DeployedBy, bucketMetaCaller: caller.Name}}}
		if _, err := s.ARM.Do(ctx, http.MethodPut, containerPath(acct.Name, name), storageAPI, put, nil); err != nil {
			return nil, err
		}
	}
	token, err := s.issueBucketSAS(ctx, acct, name)
	if err != nil {
		return nil, err
	}
	values := map[string]string{"BUCKET_NAME": name, "AZURE_STORAGE_ACCOUNT": acct.Name, "AZURE_STORAGE_BLOB_ENDPOINT": acct.Endpoint, "AZURE_STORAGE_SAS_TOKEN": token}
	for _, v := range bucketVars {
		if err := s.Vault.Set(ctx, bucketSecret(app, v), values[v]); err != nil {
			return nil, err
		}
	}
	rolled, err := s.rollSecrets(ctx, app, storedNames(bucketVars)...)
	if err != nil {
		return nil, err
	}
	s.audit("storage.create", caller, app, "bucket", name, "account", acct.Name, "new", !found, "vars", bucketVars, "revision", rolled.revision)
	return map[string]any{"env": s.Env, "bucket": name, "app": app, "account": acct.Name, "created": !found, "vars": bucketVars, "revision": rolled.revision, "state": state(rolled.status)}, nil
}

func (s *Server) bucketRefusal(caller Caller, name string) error {
	return s.limitRefusal(caller.Name, "this is about the bucket "+name+", which is not one of theirs")
}

func (s *Server) destroyStorage(w http.ResponseWriter, r *http.Request, caller Caller) {
	name := r.PathValue("bucket")
	if err := checkBucket(name); err != nil {
		fail(w, http.StatusBadRequest, err.Error())
		return
	}
	ctx := r.Context()
	acct, err := s.storageAccount(ctx)
	if err != nil {
		s.storageFail(w, "storage.destroy", "", caller, err)
		return
	}
	b, found, err := s.getBucket(ctx, acct.Name, name)
	switch {
	case err != nil:
		s.storageFail(w, "storage.destroy", "", caller, err)
		return
	case caller.outside(b.App):
		s.storageFail(w, "storage.destroy", "", caller, s.bucketRefusal(caller, name))
		return
	case !found:
		fail(w, http.StatusNotFound, "no bucket "+name+" in env "+s.Env)
		return
	case b.external:
		s.storageFail(w, "storage.destroy", b.App, caller, &storageRefusal{http.StatusConflict, "bucket " + name + " was not made by shipelle: shipelle does not destroy it"})
		return
	}
	if b.App != "" {
		if _, err := asSandbox(s.refuseIfProtected(ctx, "destroy the bucket of", b.App)); err != nil {
			s.storageFail(w, "storage.destroy", b.App, caller, err)
			return
		}
	}
	if err := s.revokeBucketSAS(ctx, acct, name); err != nil {
		s.storageFail(w, "storage.destroy", b.App, caller, err)
		return
	}
	if _, err := s.ARM.Do(ctx, http.MethodDelete, containerPath(acct.Name, name), storageAPI, nil, nil); err != nil && !errors.Is(err, arm.ErrNotFound) {
		s.storageFail(w, "storage.destroy", b.App, caller, err)
		return
	}
	res := map[string]any{"env": s.Env, "bucket": name, "app": b.App, "account": acct.Name, "state": "destroyed", "secretsRemoved": []string{}}
	if b.App != "" {
		removed, revision, err := s.detachBucket(ctx, b.App, name)
		if err != nil {
			s.storageFail(w, "storage.destroy", b.App, caller, err)
			return
		}
		res["secretsRemoved"] = removed
		if revision != "" {
			res["revision"] = revision
		}
	}
	s.audit("storage.destroy", caller, b.App, "bucket", name, "account", acct.Name, "secretsRemoved", res["secretsRemoved"])
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) detachBucket(ctx context.Context, app, name string) ([]string, string, error) {
	held, err := s.Vault.Get(ctx, bucketSecret(app, "BUCKET_NAME"))
	if errors.Is(err, ErrSecretNotFound) || (err == nil && held != name) {
		return []string{}, "", nil
	}
	if err != nil {
		return nil, "", err
	}
	removed := []string{}
	for _, v := range bucketVars {
		err := s.Vault.Delete(ctx, bucketSecret(app, v))
		if errors.Is(err, ErrSecretNotFound) {
			continue
		}
		if err != nil {
			return nil, "", err
		}
		removed = append(removed, v)
	}
	rolled, err := s.rollSecrets(ctx, app)
	if boxes, _ := asSandbox(err); len(boxes) > 0 || errors.Is(err, arm.ErrNotFound) {
		return removed, "", nil
	}
	if err != nil {
		return nil, "", err
	}
	return removed, rolled.revision, nil
}
