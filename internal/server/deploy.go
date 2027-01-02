package server

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/orbelle/shipelle/internal/apps"
	"math/big"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/orbelle/shipelle/internal/appconfig"
	"github.com/orbelle/shipelle/internal/arm"
)

const (
	maxDeployBody = 64 * 1024
	DeployedBy    = apps.ManagedBy
	defaultCPU    = 0.5
)

var imageTag = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]{0,127}$`)

type selfApp struct {
	Location   string `json:"location"`
	Properties struct {
		EnvironmentID        string `json:"environmentId"`
		ManagedEnvironmentID string `json:"managedEnvironmentId"`
		WorkloadProfileName  string `json:"workloadProfileName"`
		Configuration        struct {
			Registries []struct {
				Server   string `json:"server"`
				Identity string `json:"identity"`
			} `json:"registries"`
		} `json:"configuration"`
	} `json:"properties"`
}

type deployedApp struct {
	Tags     map[string]string `json:"tags"`
	Identity struct {
		Type                   string         `json:"type"`
		PrincipalID            string         `json:"principalId"`
		UserAssignedIdentities map[string]any `json:"userAssignedIdentities"`
	} `json:"identity"`
	Properties struct {
		LatestRevisionName      string `json:"latestRevisionName"`
		LatestReadyRevisionName string `json:"latestReadyRevisionName"`
		ProvisioningState       string `json:"provisioningState"`
		RunningStatus           string `json:"runningStatus"`
		EnvironmentID           string `json:"environmentId"`
		ManagedEnvironmentID    string `json:"managedEnvironmentId"`
		Configuration           struct {
			pullConfiguration
			Secrets []struct {
				Name string `json:"name"`
			} `json:"secrets"`
			Ingress *struct {
				TargetPort    int            `json:"targetPort"`
				CustomDomains []customDomain `json:"customDomains"`
				Traffic       []struct {
					RevisionName string `json:"revisionName"`
					Weight       int    `json:"weight"`
				} `json:"traffic"`
			} `json:"ingress"`
		} `json:"configuration"`
		Template struct {
			Containers []struct{ Image string } `json:"containers"`
			Scale      struct {
				Rules []map[string]any `json:"rules"`
			} `json:"scale"`
		} `json:"template"`
	} `json:"properties"`
}

func (a deployedApp) customDomains() []customDomain {
	if a.Properties.Configuration.Ingress == nil {
		return nil
	}
	return a.Properties.Configuration.Ingress.CustomDomains
}

func (a deployedApp) private() bool {
	return a.Tags[accessTag] == appconfig.Private
}

func (a deployedApp) environment() string {
	if a.Properties.EnvironmentID != "" {
		return a.Properties.EnvironmentID
	}
	return a.Properties.ManagedEnvironmentID
}

func (a deployedApp) hasIdentity(id string) bool {
	for k := range a.Identity.UserAssignedIdentities {
		if strings.EqualFold(k, id) {
			return true
		}
	}
	return false
}

func (a deployedApp) systemAssigned() bool {
	for _, t := range strings.Split(a.Identity.Type, ",") {
		if strings.EqualFold(strings.TrimSpace(t), "SystemAssigned") {
			return true
		}
	}
	return false
}

func (a deployedApp) digestOf(taggedImage string) string {
	for _, c := range a.Properties.Template.Containers {
		if digest, ok := strings.CutPrefix(c.Image, taggedImage+"@"); ok {
			return digest
		}
	}
	return ""
}

func (a deployedApp) serving() string {
	if a.Properties.LatestReadyRevisionName != "" {
		return a.Properties.LatestReadyRevisionName
	}
	return a.Properties.LatestRevisionName
}

func revisionSuffix(now time.Time) string {
	n, err := rand.Int(rand.Reader, big.NewInt(36*36*36))
	if err != nil {
		n = big.NewInt(0)
	}
	r := strconv.FormatInt(n.Int64(), 36)
	return "d" + strconv.FormatInt(now.Unix(), 36) + strings.Repeat("0", 3-len(r)) + r
}

func memoryFor(cfg appconfig.Config, cpu float64) string {
	if cfg.Memory != "" {
		return cfg.Memory
	}
	return strconv.FormatFloat(cpu*2, 'f', -1, 64) + "Gi"
}

func replicas(cfg appconfig.Config) (int, int) {
	if cfg.Scale == nil {
		return 0, 1
	}
	min, max := cfg.Scale.Min, cfg.Scale.Max
	if max == 0 {
		max = min
		if max < 1 {
			max = 1
		}
	}
	return min, max
}

func scaleFor(cfg appconfig.Config, existing deployedApp) map[string]any {
	min, max := replicas(cfg)
	scale := map[string]any{"minReplicas": min, "maxReplicas": max}
	current := existing.Properties.Template.Scale.Rules
	rules := []map[string]any{}
	for _, r := range current {
		if r["name"] != apps.RequestsRule {
			rules = append(rules, r)
		}
	}
	changed := len(rules) < len(current)
	if cfg.Scale != nil && cfg.Scale.Concurrency > 0 {
		changed = true
		rules = append(rules, map[string]any{
			"name": apps.RequestsRule,
			"http": map[string]any{"metadata": map[string]string{"concurrentRequests": strconv.Itoa(cfg.Scale.Concurrency)}},
		})
	}
	if changed {
		scale["rules"] = rules
	}
	return scale
}

func containerFor(cfg appconfig.Config, image string) map[string]any {
	cpu := cfg.CPU
	if cpu == 0 {
		cpu = defaultCPU
	}
	keys := make([]string, 0, len(cfg.Vars))
	for k := range cfg.Vars {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	env := []any{}
	for _, k := range keys {
		env = append(env, map[string]string{"name": k, "value": cfg.Vars[k]})
	}
	probe := func(kind string) map[string]any {
		return map[string]any{"type": kind, "httpGet": map[string]any{"path": cfg.Health, "port": cfg.Port}}
	}
	return map[string]any{
		"name":      cfg.Name,
		"image":     image,
		"resources": map[string]any{"cpu": cpu, "memory": memoryFor(cfg, cpu)},
		"env":       env,
		"probes":    []any{probe("Startup"), probe("Readiness")},
	}
}

type deployRequest struct {
	config   string
	tag      string
	source   string
	revision string
	proof    string
	timeout  time.Duration
	back     *storedRelease
	canary   bool
}

type sentDeploy struct {
	Config string `json:"config"`
	Tag    string `json:"tag"`
	Source string `json:"source"`
	Proof  string `json:"proof"`

	Revision       string `json:"revision"`
	TimeoutSeconds int    `json:"timeoutSeconds"`
	Share          int    `json:"share"`
}

func (b sentDeploy) request() deployRequest {
	return deployRequest{config: b.Config, tag: b.Tag, source: b.Source, proof: b.Proof, revision: b.Revision, timeout: time.Duration(b.TimeoutSeconds) * time.Second}
}

func (s *Server) readDeploy(w http.ResponseWriter, r *http.Request) (body sentDeploy, ok bool) {
	r.Body = http.MaxBytesReader(w, r.Body, maxDeployBody)
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || strings.TrimSpace(body.Config) == "" {
		fail(w, http.StatusBadRequest, "body must be {\"config\": \"<deploy/app.toml>\", \"tag\": \"<image tag>\"} of at most 64 KB")
		return body, false
	}
	if !imageTag.MatchString(body.Tag) {
		fail(w, http.StatusBadRequest, "tag must be an image tag (letters, digits, _ . -, up to 128), for example v1.2.3")
		return body, false
	}
	if body.Source != "" && body.Source != "shipelle" {
		fail(w, http.StatusBadRequest, "source must be empty (the image deploy/app.toml names, shipelle deploy --tag) or shipelle (apps/<app>, shipelle deploy --image)")
		return body, false
	}
	return body, body.Source != "shipelle" || !s.noRegistry(w)
}

func (s *Server) deploy(w http.ResponseWriter, r *http.Request, caller Caller) {
	if body, ok := s.readDeploy(w, r); ok {
		s.deployConfig(w, r, caller, body.request())
	}
}

func (s *Server) deployConfig(w http.ResponseWriter, r *http.Request, caller Caller, dr deployRequest) {
	app := r.PathValue("app")
	guarded := s.Guard.On() && dr.back == nil
	if why := s.guardClosed(); guarded && why != "" {
		s.refuseGuarded(w, caller, s.asked(caller, app, dr.config), healthProof{}, why)
		return
	}
	cfg, err := appconfig.Parse(dr.config, s.Env)
	if err != nil {
		fail(w, http.StatusBadRequest, appconfig.File+" is not valid: "+err.Error())
		return
	}
	if cfg.Name != app {
		fail(w, http.StatusBadRequest, appconfig.File+" names app "+cfg.Name+", not "+app)
		return
	}
	if cfg.Database != "" || cfg.Redis {
		fail(w, http.StatusBadRequest, "shipelle deploy does not create databases: run shipelle db create <db> and shipelle db attach <db> -a "+app+", or shipelle redis attach -a "+app+" for Redis, and remove database and redis from "+appconfig.File)
		return
	}
	if msg := checkSecretNames(cfg.Secrets); msg != "" {
		fail(w, http.StatusBadRequest, msg)
		return
	}
	if cfg.IsSandbox() && dr.canary {
		fail(w, http.StatusBadRequest, "app "+app+" has type sandbox, which has no traffic to share, so it takes no canary; nothing is changed")
		return
	}
	if cfg.IsSandbox() && guarded {
		s.refuseGuarded(w, caller, s.asked(caller, app, dr.config), healthProof{}, "app "+app+" has type sandbox, and env "+s.Env+" is guarded: Azure does not say whether the program in a sandbox is healthy, so there is no proof for one; no request is made")
		return
	}
	if cfg.IsSandbox() {
		s.deploySandbox(w, r, caller, sandboxRequest{cfg: cfg, deployRequest: dr})
		return
	}
	if s.runsAsSandbox(app) {
		fail(w, http.StatusConflict, "app "+app+" runs as a sandbox in env "+s.Env+", and a container app would run beside it: deploy it with type = \"sandbox\", or run shipelle destroy "+app+" first, which also removes its secrets")
		return
	}
	named, msg := s.namedIdentities(cfg.Identities)
	if msg != "" {
		fail(w, http.StatusBadRequest, msg)
		return
	}
	access := cfg.AccessType()
	private := access == appconfig.Private
	if private && !s.Entra.configured() {
		fail(w, http.StatusConflict, "app "+app+" is private (the default access), but this shipelle server has no shared Entra sign-in registration (SHIPELLE_SERVER_ENTRA_CLIENT_ID, SHIPELLE_SERVER_ENTRA_TENANT_ID): set access = \"public\" or \"internal\" in "+appconfig.File+", or wait for the platform's registration")
		return
	}
	if s.Self == "" {
		fail(w, http.StatusConflict, "this shipelle server does not know its own app (CONTAINER_APP_NAME is unset), so it cannot find the environment, registry and pull identity to deploy with")
		return
	}
	if s.failProtected(w, "app.deploy", app, caller, protectedRefusal("deploy", app, apps.SelfProtection(app, s.Self))) {
		return
	}
	var self selfApp
	if err := s.ARM.Get(r.Context(), appPath(s.Self), appsAPI, &self); err != nil {
		s.armFail(w, "app.deploy", s.Self, caller, err)
		return
	}
	registry, identity := "", ""
	for _, reg := range self.Properties.Configuration.Registries {
		if reg.Server != "" && reg.Identity != "" {
			registry, identity = reg.Server, reg.Identity
			break
		}
	}
	envID := self.Properties.EnvironmentID
	if envID == "" {
		envID = self.Properties.ManagedEnvironmentID
	}
	if registry == "" || envID == "" {
		fail(w, http.StatusBadGateway, "the shipelle server (app "+s.Self+") names no registry pulled with an identity, or no Container Apps environment, so shipelle deploy has none to give an app: see docs/install.md")
		return
	}
	repo, tag := cfg.Image, dr.tag
	if dr.source == "shipelle" {
		registry, repo = s.Registry.Server, AppsRepoPrefix+app
	}
	if dr.back != nil {
		registry, repo, tag = dr.back.source()
	}
	if err := s.imageWithinLimit(caller, app, registry, repo); err != nil {
		s.armFail(w, "app.deploy", app, caller, err)
		return
	}
	var existing deployedApp
	exists := true
	if err := s.ARM.Get(r.Context(), appPath(app), appsAPI, &existing); errors.Is(err, arm.ErrNotFound) {
		exists = false
	} else if err != nil {
		s.armFail(w, "app.deploy", app, caller, err)
		return
	}
	if exists && s.failProtected(w, "app.deploy", app, caller, protectedRefusal("deploy", app, apps.Protection(app, existing.Tags, s.Self))) {
		return
	}
	if !exists && dr.back != nil {
		s.armFail(w, "app.rollback", app, caller, arm.ErrNotFound)
		return
	}
	if err := s.identitiesWithinLimit(caller, app, named, existing); err != nil {
		s.armFail(w, "app.deploy", app, caller, err)
		return
	}
	beside := dr.back != nil || dr.canary
	staged := beside && dr.revision == "" && existing.routed() != ""
	promoted := beside && dr.revision != ""
	if promoted && existing.Properties.LatestRevisionName != dr.revision {
		fail(w, http.StatusConflict, "revision "+dr.revision+" is not the newest of "+app+", so it does not take the traffic: a newer change took its place")
		return
	}
	if promoted {
		if err := s.newestWithinLimit(caller, app, existing); err != nil {
			s.armFail(w, "app.deploy", app, caller, err)
			return
		}
		err = s.revisionWithinLimits(r.Context(), app, dr.revision, existing.routedBeforeLatest(), appSize.noLargerThan)
	} else {
		err = s.deployWithinLimits(r.Context(), app, cfg, exists, existing.routedBeforeLatest())
	}
	if err != nil {
		s.armFail(w, "app.deploy", app, caller, err)
		return
	}
	if !exists {
		free, err := s.placeForNewApp(r.Context(), app)
		if err != nil {
			s.armFail(w, "app.deploy", app, caller, err)
			return
		}
		defer free()
	}
	if in := existing.Properties.Configuration.Ingress; dr.canary && staged && in != nil && in.TargetPort != 0 && in.TargetPort != cfg.Port {
		fail(w, http.StatusConflict, fmt.Sprintf("app %s serves on port %d and %s names port %d: an app has one port for all its traffic, so this deploy takes no canary; nothing is changed", app, in.TargetPort, appconfig.File, cfg.Port))
		return
	}
	allJobs, err := s.listJobs(r.Context())
	if err != nil {
		s.armFail(w, "app.deploy", app, caller, err)
		return
	}
	if msg := foreignJob(app, cfg.Schedules, allJobs); msg != "" {
		fail(w, http.StatusConflict, msg)
		return
	}
	ad, err := s.appDomain(r.Context())
	if err != nil {
		s.Log.Error("app.deploy", "caller", caller.Name, "app", app, "step", "app domain", "error", err.Error())
		fail(w, http.StatusBadGateway, "shipelle deploy could not find the apps' domain: "+err.Error())
		return
	}
	names := append([]string{}, cfg.Secrets...)
	sort.Strings(names)
	present := []string{}
	for _, sec := range existing.Properties.Configuration.Secrets {
		present = append(present, sec.Name)
	}
	set, ok := s.deployedSecrets(r.Context(), w, "app.deploy", caller, app, names, present)
	if !ok {
		return
	}
	if guarded {
		s.requestDeploy(w, r, caller, dr, app, registry, repo)
		return
	}
	given := set.given(len(names) > 0)
	wasPrivate := exists && existing.private()
	configSecrets, scope, err := s.withSignIn(r.Context(), private || staged && wasPrivate, set)
	if err != nil {
		s.Log.Error("app.deploy", "caller", caller.Name, "app", app, "step", "sign-in secret", "error", err.Error())
		fail(w, signInStatus(err), "shipelle deploy could not get the shared Entra sign-in secret for private app "+app+": "+err.Error())
		return
	}
	opening := private && !wasPrivate
	taggedImage := registry + "/" + repo + ":" + tag
	digest := ""
	if dr.back != nil {
		digest = dr.back.Digest
	}
	limited := len(s.limitedApps()) > 0
	if digest == "" && limited && promoted {
		digest = existing.digestOf(taggedImage)
	}
	if digest == "" && limited {
		if digest, err = s.imageDigest(r.Context(), registry, repo, tag); err != nil {
			s.Log.Error("app.deploy", "caller", caller.Name, "app", app, "image", taggedImage, "step", "digest", "error", err.Error())
			status := http.StatusBadGateway
			if errors.Is(err, errImageAbsent) {
				status = http.StatusConflict
			}
			fail(w, status, "finding the digest of "+taggedImage+": "+err.Error()+"; nothing is changed")
			return
		}
	}
	image := taggedImage
	if digest != "" {
		image += "@" + digest
	}
	suffix := revisionSuffix(time.Now())
	revision := app + "--" + suffix
	if promoted {
		revision = dr.revision
	}
	containers, volumes := withSecretsMount([]map[string]any{containerFor(cfg, image)}, nil, len(names) > 0)
	if vars := attachedVars(existing.Tags, app); vars != nil {
		withDatabaseEnv(containers[0], vars)
	}
	if vars := attachedDataVars(existing.Tags); vars != nil {
		withDataEnv(containers[0], vars)
	}
	if vars := attachedServiceVars(existing.Tags); vars != nil {
		withEnvVars(containers[0], varNames(vars), vars)
	}
	withSecretEnv(containers[0], set.Env)
	volumes = scopeSecretsVolume(volumes, scope)
	mounted, mountStatus, err := s.mountVolumes(r.Context(), app, envID, cfg.Mounts, containers[0])
	if err != nil {
		s.Log.Error("app.deploy", "caller", caller.Name, "app", app, "step", "mounts", "error", err.Error())
		fail(w, mountStatus, err.Error())
		return
	}
	volumes = append(volumes, mounted...)
	release := cfg.ReleaseCommand()
	configuration := map[string]any{
		"activeRevisionsMode": "Single",
		"ingress": map[string]any{
			"external":               access != appconfig.Internal && !opening,
			"targetPort":             cfg.Port,
			"transport":              "auto",
			"traffic":                []any{map[string]any{"latestRevision": true, "weight": 100}},
			"additionalPortMappings": extraPorts(cfg.Ports),
		},
		"registries": []any{map[string]string{"server": registry, "identity": identity}},
		"secrets":    configSecrets,
	}
	identitySettings := existing.Properties.Configuration.IdentitySettings
	if limited {
		identitySettings = existing.Properties.Configuration.keepingFromCode(append(existing.Properties.Configuration.pullIdentities(), identity)...)
	}
	if len(identitySettings) > 0 {
		configuration["identitySettings"] = identitySettings
	}
	external := access != appconfig.Internal && !opening
	ingress := configuration["ingress"].(map[string]any)
	switch {
	case ad.on() && external:
		ingress["customDomains"] = boundDomains(ad.host(app), ad.certID, existing.customDomains())
	case ad.on():
		ingress["customDomains"] = withoutHost(ad.host(app), existing.customDomains())
	case len(existing.customDomains()) > 0:
		ingress["customDomains"] = existing.customDomains()
	}
	template := map[string]any{
		"revisionSuffix": suffix,
		"containers":     containers,
		"initContainers": releaseInits(release, containers),
		"volumes":        volumes,
		"scale":          scaleFor(cfg, existing),
	}
	tags := map[string]string{"Environment": s.Env, appTag: app, "ManagedBy": DeployedBy, accessTag: access}
	for _, k := range []string{databaseTag, databaseRoleTag, databaseHostTag, dataSetsTag, dataURLTag, dataAudienceTag} {
		if v := existing.Tags[k]; v != "" {
			tags[k] = v
		}
	}
	for k, v := range existing.Tags {
		if isUsesTag(k) && v != "" {
			tags[k] = v
		}
	}
	if cfg.Publish {
		tags[PublishedTag] = "true"
	}
	for k, v := range cfg.Tags {
		tags[apps.AppTagPrefix+k] = v
	}
	props := map[string]any{"configuration": configuration, "template": template}
	req := map[string]any{"tags": tags, "properties": props}
	switch {
	case staged:
		props["configuration"] = map[string]any{
			"activeRevisionsMode": "Multiple",
			"ingress":             map[string]any{"traffic": []any{map[string]any{"revisionName": existing.routed(), "weight": 100}}},
			"registries":          configuration["registries"],
			"secrets":             configSecrets,
		}
		if len(identitySettings) > 0 {
			props["configuration"].(map[string]any)["identitySettings"] = identitySettings
		}
		delete(req, "tags")
	case promoted:
		delete(props, "template")
		if err := s.waitProvisioned(r.Context(), app); err != nil {
			s.armFail(w, "app.deploy", app, caller, err)
			return
		}
	}
	method := http.MethodPatch
	if !exists || !existing.hasIdentity(identity) || !existing.hasIdentities(named) || !existing.systemAssigned() {
		req["identity"] = identityBlock(identity, named, existing.Identity.UserAssignedIdentities)
	}
	if !exists {
		method = http.MethodPut
		req["location"] = self.Location
		props["environmentId"] = envID
		if self.Properties.WorkloadProfileName != "" {
			props["workloadProfileName"] = self.Properties.WorkloadProfileName
		}
	}
	signInFail := func(err error) {
		s.Log.Error("app.deploy", "caller", caller.Name, "app", app, "image", image, "access", access, "step", "sign-in", "error", err.Error())
		msg := fmt.Sprintf("shipelle deploy could not set up Entra sign-in for private app %s: %v", app, err)
		if opening {
			msg += " (the app is deployed with internal ingress only, closed to the internet; run shipelle deploy again to finish it)"
		}
		fail(w, http.StatusBadGateway, msg)
	}
	if private && !opening && !staged {
		if err := s.enableSignIn(r.Context(), app, envID, ad, addedHosts(existing.customDomains())); err != nil {
			signInFail(err)
			return
		}
	}
	made := storedRelease{Revision: revision, Image: taggedImage, DeployedAt: s.now().UTC().Truncate(time.Second), DeployedBy: caller.Name, State: releasePending, Digest: digest}
	if digest == "" && dr.back == nil {
		made.Digest = s.releaseDigest(r.Context(), app, registry, repo, tag)
	}
	var written deployedApp
	outcome, err := s.ARM.Update(r.Context(), method, appPath(app), appsAPI, req, &written, s.waiting().opEvery, s.waiting().opTries)
	if err != nil && busy(err) {
		s.armFail(w, "app.deploy", app, caller, err)
		return
	}
	if err != nil {
		s.Log.Error("app.deploy", "caller", caller.Name, "app", app, "image", image, "error", err.Error())
		fail(w, http.StatusBadGateway, fmt.Sprintf("Azure refused the deploy of %s: %v", app, err))
		return
	}
	if outcome.Failed() {
		made.State = releaseFailed
	}
	if !promoted {
		s.addRelease(r.Context(), app, made, dr.config)
	}
	if outcome.Failed() {
		failed := &opFailure{verb: "deploy", app: app, o: outcome}
		s.Log.Error("app.deploy", "caller", caller.Name, "app", app, "image", image, "code", outcome.Code, "error", failed.Error())
		fail(w, http.StatusBadGateway, failed.Error()+" (shipelle status "+app+" shows its provisioning; run shipelle deploy again once fixed)")
		return
	}
	status := http.StatusOK
	if !outcome.Succeeded() {
		status = http.StatusAccepted
	}
	switch {
	case staged:
	case opening:
		if err := s.waitProvisioned(r.Context(), app); err != nil {
			signInFail(err)
			return
		}
		if err := s.enableSignIn(r.Context(), app, envID, ad, addedHosts(existing.customDomains())); err != nil {
			signInFail(err)
			return
		}
		ingress["external"] = true
		if ad.on() {
			ingress["customDomains"] = boundDomains(ad.host(app), ad.certID, existing.customDomains())
		}
		if status, err = s.ARM.Do(r.Context(), http.MethodPatch, appPath(app), appsAPI, map[string]any{"properties": map[string]any{"configuration": configuration}}, nil); err != nil {
			signInFail(err)
			return
		}
	case wasPrivate && !private:
		if err := s.disableSignIn(r.Context(), app, envID, addedHosts(existing.customDomains())); err != nil {
			s.Log.Error("app.deploy", "caller", caller.Name, "app", app, "access", access, "step", "sign-in removal", "error", err.Error())
			fail(w, http.StatusBadGateway, fmt.Sprintf("app %s is deployed %s, but shipelle deploy could not remove its Entra sign-in: %v", app, access, err))
			return
		}
	}
	principal := written.Identity.PrincipalID
	if principal == "" {
		principal = existing.Identity.PrincipalID
	}
	previous := existing.serving()
	if staged {
		previous = existing.routed()
	}
	var scheduleErr error
	schedules := []string{}
	if !staged {
		scheduleErr = s.applySchedules(r.Context(), scheduleSpec{
			app: app, principal: principal, location: self.Location, envID: envID, profile: self.Properties.WorkloadProfileName, tags: tags,
			container: containers[0], volumes: volumes, secrets: set.Config,
			registry: map[string]string{"server": registry, "identity": identity},
			identity: identityBlock(identity, named, existing.Identity.UserAssignedIdentities), identitySettings: identitySettings,
		}, cfg.Schedules, jobsOf(app, allJobs))
		for _, sc := range cfg.Schedules {
			schedules = append(schedules, sc.Name)
		}
	}
	identities := make([]string, 0, len(named))
	for _, id := range named {
		identities = append(identities, identityName(id))
	}
	s.audit("app.deploy", caller, app, "image", image, "revision", revision, "previous", previous, "created", !exists, "secrets", given, "access", access, "principalId", principal, "releaseCommand", release, "mounts", cfg.Mounts, "identities", identities, "schedules", schedules)
	problem := ""
	if scheduleErr != nil {
		s.Log.Error("app.deploy", "caller", caller.Name, "app", app, "step", "schedules", "error", scheduleErr.Error())
		problem = fmt.Sprintf("app %s is deployed as revision %s, but its schedules are not in line with %s: %v; run shipelle deploy again once fixed", app, revision, appconfig.File, scheduleErr)
		if !promoted {
			fail(w, http.StatusBadGateway, problem)
			return
		}
	}
	url := ""
	if ad.on() && access != appconfig.Internal {
		url = "https://" + ad.host(app)
	}
	answered := state(status)
	if staged {
		answered = releaseStaged
	}
	writeJSON(w, http.StatusOK, map[string]any{"env": s.Env, "app": app, "image": image, "revision": revision, "previous": previous, "created": !exists, "secrets": given, "access": access, "principalId": principal, "identities": identities, "schedules": schedules, "state": answered, "url": url, "problem": problem})
}
