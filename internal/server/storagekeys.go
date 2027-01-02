package server

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/storage/azblob/bloberror"
	"github.com/Azure/azure-sdk-for-go/sdk/storage/azblob/container"
	"github.com/Azure/azure-sdk-for-go/sdk/storage/azblob/lease"
	"github.com/Azure/azure-sdk-for-go/sdk/storage/azblob/sas"

	"github.com/orbelle/shipelle/internal/apps"
	"github.com/orbelle/shipelle/internal/arm"
)

const (
	StorageKeepEvery = 5 * time.Minute
	keyIDPrefix      = "shipelle-"
	keyIDTime        = "20060102T150405Z"
	keyVar           = "AZURE_STORAGE_SAS_TOKEN"
	keyStartsBefore  = 5 * time.Minute
	keyTakesEffect   = time.Minute
	keyTryAgain      = 24 * time.Hour
	keyKeptBefore    = 3 * 24 * time.Hour
	keyKeptFor       = 7 * 24 * time.Hour
	keyEndsAfter     = runSeconds*time.Second + 10*time.Minute
	revisionSettles  = 30 * time.Minute
	keyLeaseSeconds  = 60
)

var errKeyLocked = errors.New("the key of the bucket is being changed")

type bucketKeys struct {
	name   string
	client *container.Client
	cred   *container.SharedKeyCredential
	lease  *string
	acl    []*container.SignedIdentifier
}

func (s *Server) bucketKeys(acct storageAccount, accountKey, name string) (*bucketKeys, error) {
	c, cred, err := s.containerClient(acct, name, accountKey)
	if err != nil {
		return nil, err
	}
	return &bucketKeys{name: name, client: c, cred: cred}, nil
}

func (k *bucketKeys) read(ctx context.Context) error {
	got, err := k.client.GetAccessPolicy(ctx, nil)
	if err != nil {
		return fmt.Errorf("read the access policy of bucket %s: %w", k.name, err)
	}
	k.acl = got.SignedIdentifiers
	return nil
}

func (k *bucketKeys) write(ctx context.Context) error {
	opts := &container.SetAccessPolicyOptions{ContainerACL: k.acl}
	if k.lease != nil {
		opts.AccessConditions = &container.AccessConditions{LeaseAccessConditions: &container.LeaseAccessConditions{LeaseID: k.lease}}
	}
	if _, err := k.client.SetAccessPolicy(ctx, opts); err != nil {
		return fmt.Errorf("set the access policy of bucket %s: %w", k.name, err)
	}
	return nil
}

func (k *bucketKeys) lock(ctx context.Context) (context.Context, func(), error) {
	l, err := lease.NewContainerClient(k.client, nil)
	if err != nil {
		return nil, nil, err
	}
	if _, err := l.AcquireLease(ctx, keyLeaseSeconds, nil); bloberror.HasCode(err, bloberror.LeaseAlreadyPresent) {
		return nil, nil, errKeyLocked
	} else if err != nil {
		return nil, nil, fmt.Errorf("lock the key of bucket %s: %w", k.name, err)
	}
	k.lease = l.LeaseID()
	held, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		for pause(held, keyLeaseSeconds*time.Second/3) == nil {
			if _, err := l.RenewLease(held, nil); err != nil {
				cancel()
			}
		}
	}()
	return held, func() {
		cancel()
		<-done
		k.lease = nil
		last, stop := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer stop()
		_, _ = l.ReleaseLease(last, nil)
	}, nil
}

func (s *Server) lockWaiting(ctx context.Context, k *bucketKeys) (context.Context, func(), error) {
	until := time.Now().Add(s.waiting().keyWait)
	for {
		held, unlock, err := k.lock(ctx)
		if !errors.Is(err, errKeyLocked) {
			return held, unlock, err
		}
		if !time.Now().Before(until) || pause(ctx, s.waiting().keyEvery) != nil {
			return nil, nil, &storageRefusal{http.StatusConflict, "the key of bucket " + k.name + " is being renewed at this moment: run the same command again; nothing is changed"}
		}
	}
}

func (k *bucketKeys) ours() []*container.SignedIdentifier {
	var out []*container.SignedIdentifier
	for _, p := range k.acl {
		if p == nil || p.ID == nil || p.AccessPolicy == nil || p.AccessPolicy.Start == nil || p.AccessPolicy.Expiry == nil {
			continue
		}
		if _, err := time.Parse(keyIDPrefix+keyIDTime, *p.ID); err == nil {
			out = append(out, p)
		}
	}
	slices.SortFunc(out, func(a, b *container.SignedIdentifier) int { return cmp.Compare(*a.ID, *b.ID) })
	return out
}

func newKey(now, start time.Time) *container.SignedIdentifier {
	id := keyIDPrefix + now.Format(keyIDTime)
	expiry, perm := now.Add(storagePolicyTTL), storagePermission
	return &container.SignedIdentifier{ID: &id, AccessPolicy: &container.AccessPolicy{Start: &start, Expiry: &expiry, Permission: &perm}}
}

func (k *bucketKeys) token(id string) (string, error) {
	q, err := sas.BlobSignatureValues{Protocol: sas.ProtocolHTTPS, ContainerName: k.name, Identifier: id}.SignWithSharedKey(k.cred)
	if err != nil {
		return "", err
	}
	return q.Encode(), nil
}

func keyIDOf(token string) string {
	q, err := url.ParseQuery(token)
	if err != nil {
		return ""
	}
	return q.Get("si")
}

func (k *bucketKeys) prolong(now time.Time) bool {
	changed := false
	for _, p := range k.ours() {
		if end := *p.AccessPolicy.Expiry; end.After(now) && end.Before(now.Add(keyKeptBefore)) {
			later := now.Add(keyKeptFor)
			p.AccessPolicy.Expiry = &later
			changed = true
		}
	}
	return changed
}

func windsDown(p *container.SignedIdentifier) bool {
	return p.AccessPolicy.Expiry.Sub(*p.AccessPolicy.Start) <= keyStartsBefore+keyEndsAfter
}

type keyStep int

const (
	keyRest keyStep = iota
	keyHold
	keyMake
	keyGive
	keyFinish
	keyTidy
)

type keyPlan struct {
	step   keyStep
	note   string
	failed bool
}

func (s *Server) planKey(ctx context.Context, b bucket, k *bucketKeys) (keyPlan, error) {
	keys, now := k.ours(), s.Storage.now().UTC()
	if len(keys) == 0 {
		return keyPlan{note: "the bucket has no key that shipelle made"}, nil
	}
	target, earlier := keys[len(keys)-1], keys[:len(keys)-1]
	due := !target.AccessPolicy.Expiry.After(now.Add(rotateBefore))
	if len(earlier) == 0 && !due {
		return keyPlan{}, nil
	}
	var last time.Time
	for _, p := range earlier {
		if p.AccessPolicy.Expiry.After(last) {
			last = *p.AccessPolicy.Expiry
		}
	}
	if len(earlier) > 0 && !slices.ContainsFunc(earlier, func(p *container.SignedIdentifier) bool { return !windsDown(p) }) {
		if last.After(now) {
			return keyPlan{note: "the app has its new key, and the old one ends at " + last.Format(time.RFC3339)}, nil
		}
		return keyPlan{step: keyTidy, note: "the app has its new key, and the old one has ended"}, nil
	}
	kept := ": its present key is kept working"
	if !target.AccessPolicy.Expiry.After(now) && !last.After(now) {
		kept = ": its key has ended"
	}
	var live deployedApp
	if err := s.ARM.Get(ctx, appPath(b.App), appsAPI, &live); errors.Is(err, arm.ErrNotFound) {
		if boxes, _ := asSandbox(s.sandboxRefused(ctx, "renew the key of", b.App)); len(boxes) > 0 {
			return keyPlan{step: keyHold, note: "the app runs as a sandbox, which takes no new key" + kept}, nil
		}
		return keyPlan{note: "the app is gone, so its key is not renewed"}, nil
	} else if err != nil {
		return keyPlan{}, err
	}
	held, err := s.heldKey(ctx, b)
	if err != nil {
		return keyPlan{}, err
	}
	if !slices.ContainsFunc(keys, func(p *container.SignedIdentifier) bool { return *p.ID == held }) {
		return keyPlan{note: "the secrets of the app do not hold a key that shipelle made for this bucket, so none is renewed"}, nil
	}
	var newest revisionRow
	if name := live.Properties.LatestRevisionName; name != "" {
		if err := s.ARM.Get(ctx, appPath(b.App)+"/revisions/"+name, appsAPI, &newest); err != nil {
			return keyPlan{}, err
		}
	}
	if why := s.keyWaits(b.App, live, newest, now); why != "" {
		return keyPlan{step: keyHold, note: why + kept}, nil
	}
	if due {
		return keyPlan{step: keyMake, note: "a new key is made, and the app gets it next"}, nil
	}
	made, _ := time.Parse(keyIDPrefix+keyIDTime, *target.ID)
	if now.Before(made.Add(keyTakesEffect)) {
		return keyPlan{step: keyHold, note: "a new key is made, and the app gets it next"}, nil
	}
	carried, err := s.carriedKey(ctx, b.App)
	if err != nil {
		return keyPlan{}, err
	}
	again := target.AccessPolicy.Start.Add(keyStartsBefore + keyTryAgain)
	switch {
	case carried == *target.ID && live.Properties.LatestRevisionName == live.Properties.LatestReadyRevisionName && !newest.unhealthy():
		return keyPlan{step: keyFinish}, nil
	case !now.Before(again):
		return keyPlan{step: keyGive}, nil
	case carried == *target.ID:
		return keyPlan{step: keyHold, failed: true, note: "revision " + newest.Name + " with the new key is not healthy: the old key is kept working, and it is tried again after " + again.Format(time.RFC3339)}, nil
	}
	return keyPlan{step: keyHold, failed: true, note: "the app did not get the new key: the old one is kept working, and it is tried again after " + again.Format(time.RFC3339)}, nil
}

func (s *Server) keyWaits(app string, live deployedApp, newest revisionRow, now time.Time) string {
	p := live.Properties
	done := arm.Outcome{State: p.ProvisioningState}
	switch {
	case apps.Protection(app, live.Tags, s.Self) != "":
		return "the app is protected (" + apps.Protection(app, live.Tags, s.Self) + ") and gets a new key when shipelle may deploy it"
	case strings.EqualFold(p.RunningStatus, "Stopped") || strings.EqualFold(p.RunningStatus, "Stopping"):
		return "the app is stopped and gets a new key after its next start"
	case p.ProvisioningState != "" && !done.Succeeded() && !done.Failed(),
		p.LatestRevisionName != p.LatestReadyRevisionName && now.Before(newest.Properties.CreatedTime.Time.Add(revisionSettles)):
		return "the app is being deployed, and the renewal goes on after that"
	case live.pinned() != "":
		return "an earlier revision has the traffic of the app, and the renewal goes on after the next deploy"
	}
	return ""
}

func (s *Server) heldKey(ctx context.Context, b bucket) (string, error) {
	name, err := s.Vault.Get(ctx, bucketSecret(b.App, "BUCKET_NAME"))
	if err == nil && name == b.Name {
		var token string
		if token, err = s.Vault.Get(ctx, bucketSecret(b.App, keyVar)); err == nil {
			return keyIDOf(token), nil
		}
	}
	if errors.Is(err, ErrSecretNotFound) {
		err = nil
	}
	return "", err
}

func (s *Server) carriedKey(ctx context.Context, app string) (string, error) {
	var listed struct {
		Value []struct {
			Name  string `json:"name"`
			Value string `json:"value"`
		} `json:"value"`
	}
	if _, err := s.ARM.Do(ctx, http.MethodPost, appPath(app)+"/listSecrets", appsAPI, nil, &listed); err != nil {
		return "", err
	}
	for _, sec := range listed.Value {
		if sec.Name == storedName(keyVar) {
			return keyIDOf(sec.Value), nil
		}
	}
	return "", nil
}

func (s *Server) renewBucketKey(ctx context.Context, b bucket, k *bucketKeys) (keyPlan, error) {
	if err := k.read(ctx); err != nil {
		return keyPlan{}, err
	}
	plan, err := s.planKey(ctx, b, k)
	if err != nil || plan.step == keyRest || plan.step == keyHold && !k.prolong(s.Storage.now().UTC()) {
		return plan, err
	}
	ctx, unlock, err := k.lock(ctx)
	if errors.Is(err, errKeyLocked) {
		return keyPlan{note: "another server is renewing the key"}, nil
	}
	if err != nil {
		return plan, err
	}
	defer unlock()
	if err := k.read(ctx); err != nil {
		return plan, err
	}
	if plan, err = s.planKey(ctx, b, k); err != nil {
		return plan, err
	}
	return s.stepKey(ctx, b, k, plan)
}

func (s *Server) stepKey(ctx context.Context, b bucket, k *bucketKeys, plan keyPlan) (keyPlan, error) {
	now := s.Storage.now().UTC().Truncate(time.Second)
	switch plan.step {
	case keyHold:
		if k.prolong(now) {
			return plan, k.write(ctx)
		}
	case keyMake:
		k.prolong(now)
		k.acl = append(k.acl, newKey(now, now.Add(-keyStartsBefore-keyTryAgain)))
		return plan, k.write(ctx)
	case keyGive:
		k.prolong(now)
		revision, err := s.giveKey(ctx, b, k, now)
		plan.note = "the app gets the new key in revision " + revision + ", and the old one works until that serves"
		return plan, err
	case keyFinish:
		if err := s.followSecrets(ctx, b.App); err != nil {
			return plan, err
		}
		start, end := now.Add(-keyStartsBefore), now.Add(keyEndsAfter)
		keys := k.ours()
		for _, p := range keys[:len(keys)-1] {
			p.AccessPolicy.Start = &start
			if !p.AccessPolicy.Expiry.After(now) {
				p.AccessPolicy.Expiry = &now
			} else if p.AccessPolicy.Expiry.After(end) {
				p.AccessPolicy.Expiry = &end
			}
		}
		plan.note = "the app has its new key, and the old one ends at " + end.Format(time.RFC3339)
		return plan, k.write(ctx)
	case keyTidy:
		keys := k.ours()
		k.acl = slices.DeleteFunc(k.acl, func(p *container.SignedIdentifier) bool { return slices.Contains(keys[:len(keys)-1], p) })
		return plan, k.write(ctx)
	}
	return plan, nil
}

func (s *Server) giveKey(ctx context.Context, b bucket, k *bucketKeys, now time.Time) (string, error) {
	keys := k.ours()
	target := keys[len(keys)-1]
	before, tried := target.AccessPolicy.Start, now.Add(-keyStartsBefore)
	target.AccessPolicy.Start = &tried
	if err := k.write(ctx); err != nil {
		return "", err
	}
	token, err := k.token(*target.ID)
	if err != nil {
		return "", err
	}
	if err := s.Vault.Set(ctx, bucketSecret(b.App, keyVar), token); err != nil {
		return "", err
	}
	rolled, err := s.rollSecrets(ctx, b.App, storedNames(bucketVars)...)
	if busy(err) {
		target.AccessPolicy.Start = before
		return "", errors.Join(err, k.write(ctx))
	}
	return rolled.revision, err
}

func (s *Server) followSecrets(ctx context.Context, app string) error {
	jobs, err := s.appJobs(ctx, app)
	if err != nil || len(jobs) == 0 {
		return err
	}
	var def appDefinition
	if err := s.ARM.Get(ctx, appPath(app), appsAPI, &def); err != nil {
		return err
	}
	declared, err := s.lastDeclared(ctx, app)
	if err != nil {
		return err
	}
	set, err := s.appSecrets(ctx, app, slices.Concat(storedNames(bucketVars), declared, secretsIn(def.Properties.Configuration))...)
	if err != nil {
		return err
	}
	return s.followApp(ctx, app, def.Tags, def.Properties.Template.Containers, def.Properties.Template.Volumes, set.Config)
}

func (s *Server) renewBucketKeys(ctx context.Context, said map[string]string) error {
	acct, err := s.storageAccount(ctx)
	if err != nil {
		return err
	}
	buckets, err := s.ownBuckets(ctx, acct.Name)
	if err != nil || len(buckets) == 0 {
		return err
	}
	accountKey, err := s.accountKey(ctx, acct.Name)
	if err != nil {
		return err
	}
	for _, b := range buckets {
		if checkNames(b.App, "") != "" || b.App == "" {
			continue
		}
		attrs := []any{"env", s.Env, "app", b.App, "bucket", b.Name}
		var plan keyPlan
		k, err := s.bucketKeys(acct, accountKey, b.Name)
		if err == nil {
			plan, err = s.renewBucketKey(ctx, b, k)
		}
		switch {
		case err != nil:
			s.Log.Error("storage.renew", append(attrs, "error", err.Error())...)
		case plan.note == "" || plan.note == said[b.Name]:
		case plan.failed:
			s.Log.Error("storage.renew", append(attrs, "error", plan.note)...)
		default:
			s.Log.Info("storage.renew", append(attrs, "state", plan.note)...)
		}
		said[b.Name] = plan.note
	}
	return nil
}

func (s *Server) KeepBucketKeys(ctx context.Context, every time.Duration) {
	if s.Storage.Account == "" {
		return
	}
	said := map[string]string{}
	for {
		if err := s.renewBucketKeys(ctx, said); err != nil {
			s.Log.Error("storage.renew", "env", s.Env, "error", err.Error())
		}
		if pause(ctx, every) != nil {
			return
		}
	}
}

func (s *Server) showKeys(ctx context.Context, acct storageAccount, buckets []bucket) error {
	if len(buckets) == 0 {
		return nil
	}
	accountKey, err := s.accountKey(ctx, acct.Name)
	if err != nil {
		return err
	}
	for i := range buckets {
		b := &buckets[i]
		k, err := s.bucketKeys(acct, accountKey, b.Name)
		if err == nil {
			err = k.read(ctx)
		}
		var plan keyPlan
		if err == nil {
			for _, p := range k.ours() {
				b.Keys = append(b.Keys, p.AccessPolicy.Expiry.UTC().Format(time.RFC3339))
			}
			plan, err = s.planKey(ctx, *b, k)
		}
		b.Renewal = plan.note
		if err != nil {
			s.Log.Error("storage.list", "env", s.Env, "app", b.App, "bucket", b.Name, "error", err.Error())
			b.Renewal = "the server could not read the state of the key"
		}
	}
	return nil
}
