package server

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"github.com/orbelle/shipelle/internal/appconfig"
	"github.com/orbelle/shipelle/internal/apps"
	"github.com/orbelle/shipelle/internal/secretname"
)

const (
	PublishedTag  = "Published"
	usesTagPrefix = "Uses-"
	wholeService  = "*"
)

type Service struct {
	Name      string   `json:"name"`
	URL       string   `json:"url"`
	Audience  string   `json:"audience"`
	Vars      []string `json:"vars"`
	principal string
	data      bool
}

func varPrefix(name string) string {
	return strings.ToUpper(strings.ReplaceAll(name, "-", "_"))
}

func (d *DataService) published(name string) bool {
	if d == nil {
		return false
	}
	if len(d.Published) == 0 {
		return name == d.App
	}
	return slices.Contains(d.Published, name)
}

func (d *DataService) audienceFor(name string) string {
	if name == d.App {
		return d.Audience
	}
	return d.prefixedAudience(name)
}

func (d *DataService) prefixedAudience(name string) string {
	if d.TenantID == "" || d.AudiencePrefix == "" {
		return ""
	}
	return "api://" + d.TenantID + "/" + d.AudiencePrefix + name
}

func (svc Service) setsTag() string {
	if svc.data {
		return dataSetsTag
	}
	return usesTagPrefix + svc.Name
}

func (svc Service) urlTag() string {
	if svc.data {
		return dataURLTag
	}
	return usesTagPrefix + svc.Name + "-url"
}

func (svc Service) audienceTag() string {
	if svc.data {
		return dataAudienceTag
	}
	return usesTagPrefix + svc.Name + "-audience"
}

func (svc Service) label() string {
	if svc.data {
		return "the data service " + svc.Name
	}
	return "the service " + svc.Name
}

func serviceRef(service, dataset string) string {
	if dataset == "" || dataset == wholeService {
		return service
	}
	return service + "/" + dataset
}

func (svc Service) attachHint(dataset, app string) string {
	if svc.data {
		return "shipelle data attach " + dataset + " -a " + app
	}
	return "shipelle attach " + serviceRef(svc.Name, dataset) + " -a " + app
}

type publishedApp struct {
	Name     string            `json:"name"`
	Tags     map[string]string `json:"tags"`
	Identity struct {
		PrincipalID string `json:"principalId"`
	} `json:"identity"`
	Properties struct {
		Configuration struct {
			Ingress *struct {
				FQDN     string `json:"fqdn"`
				External bool   `json:"external"`
			} `json:"ingress"`
		} `json:"configuration"`
	} `json:"properties"`
}

func (s *Server) isPublished(a publishedApp) bool {
	if apps.Protection(a.Name, a.Tags, s.Self) != "" {
		return false
	}
	if s.Data.published(a.Name) {
		return true
	}
	in := a.Properties.Configuration.Ingress
	return strings.EqualFold(a.Tags[PublishedTag], "true") && a.Tags[accessTag] == appconfig.Internal && (in == nil || !in.External)
}

func (s *Server) serviceOf(a publishedApp) Service {
	d := s.Data
	svc := Service{Name: a.Name, Audience: d.audienceFor(a.Name), principal: strings.ToLower(a.Identity.PrincipalID), data: a.Name == d.App}
	prefix := varPrefix(a.Name)
	if svc.data {
		prefix = "DATA"
	}
	svc.Vars = []string{prefix + "_URL", prefix + "_AUDIENCE"}
	switch in := a.Properties.Configuration.Ingress; {
	case svc.data && d.URL != "":
		svc.URL = strings.TrimRight(d.URL, "/")
	case in != nil && in.FQDN != "":
		svc.URL = "https://" + in.FQDN
	}
	return svc
}

func (s *Server) listApps(ctx context.Context, each func(publishedApp)) error {
	return s.ARM.List(ctx, "/providers/Microsoft.App/containerApps", appsAPI, func(raw json.RawMessage) error {
		var a publishedApp
		if err := json.Unmarshal(raw, &a); err != nil {
			return err
		}
		each(a)
		return nil
	})
}

func (s *Server) services(ctx context.Context) ([]Service, error) {
	if s.Data == nil {
		return nil, &dataUnavailable{http.StatusServiceUnavailable, "no service is published on this shipelle server"}
	}
	out := []Service{}
	err := s.listApps(ctx, func(a publishedApp) {
		if s.isPublished(a) {
			out = append(out, s.serviceOf(a))
		}
	})
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, err
}

func serviceNames(list []Service) string {
	if len(list) == 0 {
		return "no service is published yet"
	}
	names := make([]string, 0, len(list))
	for _, svc := range list {
		names = append(names, svc.Name)
	}
	return "the published services are " + strings.Join(names, ", ")
}

func (s *Server) service(ctx context.Context, name string) (Service, error) {
	if err := secretname.CheckApp(name); err != nil {
		return Service{}, &dataUnavailable{http.StatusBadRequest, err.Error()}
	}
	list, err := s.services(ctx)
	if err != nil {
		return Service{}, err
	}
	for _, svc := range list {
		if svc.Name == name {
			if svc.URL == "" {
				return svc, &dataUnavailable{http.StatusBadGateway, svc.label() + " has no ingress host name in env " + s.Env}
			}
			return svc, nil
		}
	}
	return Service{}, &dataUnavailable{http.StatusNotFound, "no published service " + name + " in env " + s.Env + ": " + serviceNames(list)}
}

func (s *Server) servicePage(ctx context.Context, caller Caller, svc Service, path string) (string, int, error) {
	return s.fetchPage(ctx, caller, svc.label(), svc.URL, path)
}

type ServiceIndex struct {
	Service
	Routes   []DataRoute `json:"routes"`
	Datasets []string    `json:"datasets"`
	Markdown string      `json:"markdown,omitempty"`
	Error    string      `json:"error,omitempty"`
}

func (s *Server) serviceIndex(ctx context.Context, caller Caller, svc Service) (ServiceIndex, error) {
	out := ServiceIndex{Service: svc, Routes: []DataRoute{}, Datasets: []string{}}
	page, status, err := s.servicePage(ctx, caller, svc, "/")
	if err != nil {
		return out, err
	}
	if status != http.StatusOK {
		return out, &dataUnavailable{http.StatusBadGateway, fmt.Sprintf("%s answered %d for its index", svc.label(), status)}
	}
	out.Markdown, out.Routes = page, parseRoutes(page)
	if ds := parseIndex(page); len(ds) > 0 {
		out.Datasets = ds
	}
	return out, nil
}

func (s *Server) listServices(w http.ResponseWriter, r *http.Request, caller Caller) {
	list, err := s.services(r.Context())
	if err != nil {
		s.dataFail(w, "services.list", "", caller, err)
		return
	}
	out := []ServiceIndex{}
	for _, svc := range list {
		idx := ServiceIndex{Service: svc, Routes: []DataRoute{}, Datasets: []string{}}
		if svc.URL == "" {
			idx.Error = svc.label() + " has no ingress host name"
		} else if got, err := s.serviceIndex(r.Context(), caller, svc); err != nil {
			idx.Error = err.Error()
		} else {
			idx = got
			idx.Markdown = ""
		}
		out = append(out, idx)
	}
	s.Log.Info("services.list", "caller", caller.Name, "oid", caller.OID, "env", s.Env)
	writeJSON(w, http.StatusOK, map[string]any{"env": s.Env, "services": out})
}

func (s *Server) describeService(w http.ResponseWriter, r *http.Request, caller Caller) {
	svc, err := s.service(r.Context(), r.PathValue("service"))
	if err != nil {
		s.dataFail(w, "services.describe", "", caller, err)
		return
	}
	idx, err := s.serviceIndex(r.Context(), caller, svc)
	if err != nil {
		s.dataFail(w, "services.describe", "", caller, err)
		return
	}
	s.Log.Info("services.describe", "caller", caller.Name, "oid", caller.OID, "env", s.Env, "service", svc.Name)
	writeJSON(w, http.StatusOK, map[string]any{"env": s.Env, "service": idx})
}

func knownSets(svc Service, names []string) string {
	if len(names) == 0 {
		return svc.label() + " serves no data set"
	}
	return "the data sets are " + strings.Join(names, ", ")
}

func (s *Server) describeServiceDataset(w http.ResponseWriter, r *http.Request, caller Caller) {
	name := r.PathValue("dataset")
	if !dataSetName.MatchString(name) {
		fail(w, http.StatusBadRequest, "a data set name is lowercase letters, digits and -, starting with a letter, up to 31 long")
		return
	}
	svc, err := s.service(r.Context(), r.PathValue("service"))
	if err != nil {
		s.dataFail(w, "services.describe", "", caller, err)
		return
	}
	idx, err := s.serviceIndex(r.Context(), caller, svc)
	if err != nil {
		s.dataFail(w, "services.describe", "", caller, err)
		return
	}
	if !slices.Contains(idx.Datasets, name) {
		fail(w, http.StatusNotFound, svc.label()+" serves no data set "+name+": "+knownSets(svc, idx.Datasets))
		return
	}
	page, status, err := s.servicePage(r.Context(), caller, svc, "/docs/"+name)
	if err != nil {
		s.dataFail(w, "services.describe", "", caller, err)
		return
	}
	if status != http.StatusOK {
		fail(w, http.StatusBadGateway, fmt.Sprintf("%s answered %d for data set %s", svc.label(), status, name))
		return
	}
	s.Log.Info("services.describe", "caller", caller.Name, "oid", caller.OID, "env", s.Env, "service", svc.Name, "dataset", name)
	writeJSON(w, http.StatusOK, map[string]any{"env": s.Env, "service": svc.Name, "dataset": name, "routes": parseRoutes(page), "markdown": page})
}

type serviceBody struct {
	App     string `json:"app"`
	Dataset string `json:"dataset"`
	Role    string `json:"role"`
}

func (s *Server) serviceTarget(w http.ResponseWriter, r *http.Request, caller Caller, action, verb string) (Service, serviceBody, dbApp, bool) {
	var body serviceBody
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		fail(w, http.StatusBadRequest, `body must be {"app": "<app>", "dataset": "<dataset>", "role": "reader"}`)
		return Service{}, body, dbApp{}, false
	}
	if body.Dataset != "" && !dataSetName.MatchString(body.Dataset) {
		fail(w, http.StatusBadRequest, "a data set name is lowercase letters, digits and -, starting with a letter, up to 31 long")
		return Service{}, body, dbApp{}, false
	}
	if !s.requestAppWithinLimit(w, action, body.App, caller) {
		return Service{}, body, dbApp{}, false
	}
	name := r.PathValue("service")
	err := s.attachWithinLimit(caller, name)
	if action == "services.detach" {
		err = s.attachedWithinLimit(r.Context(), caller, name, cmp.Or(body.Dataset, wholeService), body.App)
	}
	if err != nil {
		s.dataFail(w, action, body.App, caller, err)
		return Service{}, body, dbApp{}, false
	}
	svc, err := s.service(r.Context(), name)
	if err != nil {
		s.dataFail(w, action, body.App, caller, err)
		return svc, body, dbApp{}, false
	}
	if svc.Audience == "" {
		s.dataFail(w, action, body.App, caller, s.noAudience(svc.label()))
		return svc, body, dbApp{}, false
	}
	if body.App == svc.Name {
		fail(w, http.StatusBadRequest, "app "+body.App+" is "+svc.label()+" itself")
		return svc, body, dbApp{}, false
	}
	a, ok := s.managedApp(w, r, caller, action, verb, body.App)
	return svc, body, a, ok
}

func serviceVars(svc Service, url, audience string) []any {
	return []any{
		map[string]string{"name": svc.Vars[0], "value": url},
		map[string]string{"name": svc.Vars[1], "value": audience},
	}
}

func withEnvVars(c map[string]any, names []string, vars []any) {
	old, _ := c["env"].([]any)
	out := []any{}
	for _, e := range old {
		if name, ref := envEntry(e); ref || !slices.Contains(names, name) {
			out = append(out, e)
		}
	}
	c["env"] = append(out, vars...)
}

func secretVarsNamed(containers []map[string]any, names []string) []string {
	var out []string
	for _, c := range containers {
		env, _ := c["env"].([]any)
		for _, e := range env {
			if name, ref := envEntry(e); ref && slices.Contains(names, name) {
				out = append(out, name)
			}
		}
	}
	return out
}

func usesServices(tags map[string]string) []string {
	var out []string
	for k := range tags {
		name, ok := strings.CutPrefix(k, usesTagPrefix)
		if ok && secretname.CheckApp(name) == nil {
			out = append(out, name)
		}
	}
	sort.Strings(out)
	return out
}

func attachedServiceVars(tags map[string]string) []any {
	var out []any
	for _, name := range usesServices(tags) {
		svc := Service{Name: name, Vars: []string{varPrefix(name) + "_URL", varPrefix(name) + "_AUDIENCE"}}
		if len(parseDataSets(tags[svc.setsTag()])) == 0 || tags[svc.urlTag()] == "" || tags[svc.audienceTag()] == "" {
			continue
		}
		out = append(out, serviceVars(svc, tags[svc.urlTag()], tags[svc.audienceTag()])...)
	}
	return out
}

func isUsesTag(k string) bool {
	return strings.HasPrefix(k, usesTagPrefix)
}

func (s *Server) attachService(w http.ResponseWriter, r *http.Request, caller Caller) {
	svc, body, a, ok := s.serviceTarget(w, r, caller, "services.attach", "attach a service to")
	if !ok {
		return
	}
	app, role := body.App, body.Role
	if role == "" {
		role = dataReader
	}
	if role != dataReader {
		fail(w, http.StatusBadRequest, "reader is the only role")
		return
	}
	if a.Identity.PrincipalID == "" {
		fail(w, http.StatusConflict, "app "+app+" has no managed identity of its own yet: run shipelle deploy for it once, then attach")
		return
	}
	if names := secretVarsNamed(a.Properties.Template.Containers, svc.Vars); len(names) > 0 {
		fail(w, http.StatusConflict, "app "+app+" has secrets named "+strings.Join(names, ", ")+", which shipelle attach sets: shipelle secrets unset them first")
		return
	}
	idx, err := s.serviceIndex(r.Context(), caller, svc)
	if err != nil {
		s.dataFail(w, "services.attach", app, caller, err)
		return
	}
	dataset := body.Dataset
	switch {
	case dataset == "" && len(idx.Datasets) > 0:
		fail(w, http.StatusBadRequest, svc.label()+" serves data sets: name one, shipelle attach "+svc.Name+"/<dataset> -a "+app+" ("+knownSets(svc, idx.Datasets)+")")
		return
	case dataset == "":
		dataset = wholeService
	case !slices.Contains(idx.Datasets, dataset):
		fail(w, http.StatusNotFound, svc.label()+" serves no data set "+dataset+": "+knownSets(svc, idx.Datasets))
		return
	}
	current := parseDataSets(a.Tags[svc.setsTag()])
	for _, c := range current {
		if c.Dataset == dataset && c.Role == role && a.Tags[svc.urlTag()] == svc.URL && a.Tags[svc.audienceTag()] == svc.Audience {
			if err := s.followApp(r.Context(), app, a.Tags, a.Properties.Template.Containers, a.Properties.Template.Volumes, nil); err != nil {
				s.armFail(w, "services.attach", app, caller, err)
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{"env": s.Env, "service": svc.Name, "dataset": dataset, "app": app, "role": role, "url": svc.URL, "vars": svc.Vars, "attached": false, "attachments": current})
			return
		}
	}
	next := []DataAttachment{}
	for _, c := range current {
		if c.Dataset != dataset {
			next = append(next, c)
		}
	}
	next = append(next, DataAttachment{Dataset: dataset, Role: role})
	tags := map[string]string{}
	for k, v := range a.Tags {
		tags[k] = v
	}
	tags[svc.setsTag()], tags[svc.urlTag()], tags[svc.audienceTag()] = formatDataSets(next), svc.URL, svc.Audience
	for _, c := range a.Properties.Template.Containers {
		withEnvVars(c, svc.Vars, serviceVars(svc, svc.URL, svc.Audience))
	}
	revision, status, err := s.rollApp(r.Context(), app, a, tags)
	if err != nil {
		s.armFail(w, "services.attach", app, caller, err)
		return
	}
	s.audit("services.attach", caller, app, "service", svc.Name, "dataset", dataset, "role", role, "principalId", a.Identity.PrincipalID, "revision", revision)
	writeJSON(w, http.StatusOK, map[string]any{"env": s.Env, "service": svc.Name, "dataset": dataset, "app": app, "role": role, "url": svc.URL, "vars": svc.Vars, "attached": true, "attachments": parseDataSets(tags[svc.setsTag()]), "revision": revision, "state": state(status)})
}

func (s *Server) detachService(w http.ResponseWriter, r *http.Request, caller Caller) {
	svc, body, a, ok := s.serviceTarget(w, r, caller, "services.detach", "detach a service from")
	if !ok {
		return
	}
	app, dataset := body.App, body.Dataset
	if dataset == "" {
		dataset = wholeService
	}
	current := parseDataSets(a.Tags[svc.setsTag()])
	next := []DataAttachment{}
	found := false
	for _, c := range current {
		if c.Dataset == dataset {
			found = true
			continue
		}
		next = append(next, c)
	}
	if !found {
		fail(w, http.StatusNotFound, "app "+app+" is not attached to "+serviceRef(svc.Name, dataset)+": "+svc.attachHint(dataset, app)+" attaches it")
		return
	}
	tags := map[string]string{}
	for k, v := range a.Tags {
		tags[k] = v
	}
	var vars []any
	if len(next) == 0 {
		delete(tags, svc.setsTag())
		delete(tags, svc.urlTag())
		delete(tags, svc.audienceTag())
	} else {
		tags[svc.setsTag()] = formatDataSets(next)
		vars = serviceVars(svc, tags[svc.urlTag()], tags[svc.audienceTag()])
	}
	for _, c := range a.Properties.Template.Containers {
		withEnvVars(c, svc.Vars, vars)
	}
	revision, status, err := s.rollApp(r.Context(), app, a, tags)
	if err != nil {
		s.armFail(w, "services.detach", app, caller, err)
		return
	}
	s.audit("services.detach", caller, app, "service", svc.Name, "dataset", dataset, "revision", revision, "left", formatDataSets(next))
	writeJSON(w, http.StatusOK, map[string]any{"env": s.Env, "service": svc.Name, "dataset": dataset, "app": app, "attachments": next, "vars": varNames(vars), "revision": revision, "state": state(status)})
}

func (s *Server) serviceAttachments(w http.ResponseWriter, r *http.Request) {
	if header := r.Header.Get("Authorization"); IsDeployToken(header) {
		if caller, err := s.identifyDeployToken(r.Context(), header, ""); err == nil && caller.TokenScope == ScopeStartStop {
			s.armFail(w, "data.lookup", "", caller, startStopRefusal(caller))
			return
		}
	}
	d := s.Data
	if !d.identityConfigured() {
		s.dataFail(w, "data.lookup", "", Caller{Name: "unknown"}, s.noAudience("a published service"))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), dataLookupTimeout)
	defer cancel()
	oid, audiences, err := d.verifyAny(ctx, r.Header.Get("Authorization"))
	if err != nil {
		var ae *AuthError
		status := http.StatusUnauthorized
		if errors.As(err, &ae) {
			status = ae.Status
		}
		s.Log.Warn("denied", "caller", "unknown", "method", r.Method, "path", r.URL.Path, "status", status, "reason", err.Error())
		fail(w, status, err.Error())
		return
	}
	var all []publishedApp
	if err := s.listApps(ctx, func(a publishedApp) { all = append(all, a) }); err != nil {
		s.armFail(w, "data.lookup", "", Caller{Name: "unknown", OID: oid}, err)
		return
	}
	var svc *Service
	audienceKnown := false
	for _, a := range all {
		if !s.isPublished(a) {
			continue
		}
		got := s.serviceOf(a)
		if got.Audience == "" || !slices.Contains(audiences, got.Audience) {
			continue
		}
		audienceKnown = true
		if got.principal != "" && got.principal == oid {
			svc = &got
			break
		}
	}
	if !audienceKnown {
		s.Log.Warn("denied", "caller", "unknown", "oid", oid, "method", r.Method, "path", r.URL.Path, "status", http.StatusUnauthorized, "reason", "no published service's audience")
		fail(w, http.StatusUnauthorized, "the token is for no published service's audience")
		return
	}
	if svc == nil {
		s.Log.Warn("denied", "caller", "unknown", "oid", oid, "method", r.Method, "path", r.URL.Path, "status", http.StatusForbidden, "reason", "not a published service's own identity")
		fail(w, http.StatusForbidden, "only a published service's own identity reads its attachments")
		return
	}
	caller := Caller{Name: svc.Name, OID: oid}
	principal := r.URL.Query().Get("principal")
	if !principalGUID.MatchString(principal) {
		fail(w, http.StatusBadRequest, "principal must be a managed identity's principal id (a GUID)")
		return
	}
	jobs, err := s.listJobs(ctx)
	if err != nil {
		s.armFail(w, "data.lookup", "", Caller{Name: "unknown", OID: oid}, err)
		return
	}
	var found *publishedApp
	for i, a := range all {
		scheduled := slices.ContainsFunc(jobs, func(j scheduledJob) bool {
			return j.isOf(a.Name) && strings.EqualFold(j.Identity.PrincipalID, principal)
		})
		if (scheduled || a.Identity.PrincipalID != "" && strings.EqualFold(a.Identity.PrincipalID, principal)) && apps.Protection(a.Name, a.Tags, s.Self) == "" {
			found = &all[i]
			break
		}
	}
	if found == nil {
		s.Log.Info("data.lookup", "caller", caller.Name, "oid", caller.OID, "env", s.Env, "principal", principal, "app", "")
		fail(w, http.StatusNotFound, "no app has the managed identity "+principal)
		return
	}
	attachments := parseDataSets(found.Tags[svc.setsTag()])
	s.Log.Info("data.lookup", "caller", caller.Name, "oid", caller.OID, "env", s.Env, "principal", principal, "app", found.Name, "datasets", formatDataSets(attachments))
	writeJSON(w, http.StatusOK, map[string]any{"app": found.Name, "attachments": attachments})
}

func (d *DataService) verifyAny(ctx context.Context, header string) (string, []string, error) {
	raw, ok := strings.CutPrefix(header, "Bearer ")
	if !ok || raw == "" {
		return "", nil, unauthorized("no bearer token: send the published service's managed identity token")
	}
	if IsDeployToken(header) {
		return "", nil, unauthorized("a deploy token cannot read attachments")
	}
	parser := jwt.NewParser(jwt.WithValidMethods([]string{"RS256"}), jwt.WithExpirationRequired(), jwt.WithLeeway(30*time.Second))
	var c entraClaims
	_, err := parser.ParseWithClaims(raw, &c, func(t *jwt.Token) (any, error) {
		kid, _ := t.Header["kid"].(string)
		return d.keySet().key(ctx, kid)
	})
	if err != nil {
		return "", nil, unauthorized("invalid Entra token: " + err.Error())
	}
	if !slices.Contains(d.Issuers, c.Issuer) {
		return "", nil, unauthorized("the token's issuer is not this environment's Entra tenant")
	}
	if len(c.Audience) == 0 {
		return "", nil, unauthorized("the token names no audience")
	}
	if !principalGUID.MatchString(c.OID) {
		return "", nil, unauthorized("the token names no managed identity (oid)")
	}
	return strings.ToLower(c.OID), c.Audience, nil
}
