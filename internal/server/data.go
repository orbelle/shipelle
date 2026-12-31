package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"github.com/orbelle/shipelle/internal/arm"
)

const (
	dataSetsTag       = "DataSets"
	dataURLTag        = "DataURL"
	dataAudienceTag   = "DataAudience"
	dataReader        = "reader"
	maxDataPage       = 1 << 20
	dataLookupTimeout = 30 * time.Second
)

var (
	dataVarNames  = []string{"DATA_URL", "DATA_AUDIENCE"}
	dataSetName   = regexp.MustCompile(`^[a-z][a-z0-9-]{0,30}$`)
	indexDataSet  = regexp.MustCompile(`^- \[([a-z][a-z0-9-]{0,30})\]\(/docs/([a-z][a-z0-9-]{0,30})\)\s*$`)
	routeLine     = regexp.MustCompile("^- `([A-Z]+) ([^`]+)`: ?(.*)$")
	principalGUID = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)
)

type DataService struct {
	App            string
	Published      []string
	Audience       string
	AudiencePrefix string
	TenantID       string
	LoginURL       string
	KeysURL        string
	Issuers        []string
	URL            string
	HTTP           *http.Client

	once sync.Once
	keys *keySet
}

func NewDataService(cfg Config, hc *http.Client) *DataService {
	d := &DataService{App: cfg.DataApp, Published: publishedList(cfg.PublishedApps), Audience: cfg.DataAudience, AudiencePrefix: cfg.ServiceAudiencePrefix, TenantID: cfg.EntraTenantID, LoginURL: cfg.EntraLoginURL, URL: cfg.DataURL, HTTP: hc}
	switch {
	case d.App == "":
		d.Audience, d.URL = "", ""
	case d.Audience == "":
		d.Audience = d.prefixedAudience(d.App)
	}
	if d.TenantID != "" {
		login := d.LoginURL
		if login == "" {
			login = DefaultEntraLogin
		}
		d.KeysURL = login + "/" + d.TenantID + "/discovery/keys"
		d.Issuers = []string{"https://sts.windows.net/" + d.TenantID + "/", login + "/" + d.TenantID + "/v2.0"}
	}
	return d
}

func publishedList(v string) []string {
	var out []string
	for _, p := range strings.Split(v, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

func (d *DataService) client() *http.Client {
	if d != nil && d.HTTP != nil {
		return d.HTTP
	}
	return &http.Client{Timeout: 15 * time.Second}
}

func (d *DataService) identityConfigured() bool {
	return d != nil && (d.Audience != "" || d.AudiencePrefix != "") && d.KeysURL != "" && len(d.Issuers) > 0
}

func (d *DataService) keySet() *keySet {
	d.once.Do(func() {
		d.keys = &keySet{url: d.KeysURL, http: d.client(), minRefresh: time.Minute}
	})
	return d.keys
}

func (s *Server) noDataApp() error {
	if s.Data != nil && s.Data.App != "" {
		return nil
	}
	return &dataUnavailable{http.StatusServiceUnavailable, "no data service is configured in env " + s.Env + ": SHIPELLE_SERVER_DATA_APP is unset on the shipelle server"}
}

func (s *Server) noAudience(label string) error {
	d := s.Data
	var prefix, tenant string
	if d != nil {
		prefix, tenant = d.AudiencePrefix, d.TenantID
	}
	reason := unset(setting{"SHIPELLE_SERVER_SERVICE_AUDIENCE_PREFIX", prefix}, setting{"SHIPELLE_SERVER_ENTRA_TENANT_ID", tenant})
	if reason == "" {
		reason = "check SHIPELLE_SERVER_DATA_AUDIENCE"
	}
	return &dataUnavailable{http.StatusServiceUnavailable, label + " has no audience in env " + s.Env + ": " + reason + " on the shipelle server"}
}

type entraClaims struct {
	jwt.RegisteredClaims
	OID string `json:"oid"`
}

type DataRoute struct {
	Method  string `json:"method"`
	Path    string `json:"path"`
	Summary string `json:"summary"`
}

type DataSet struct {
	Name   string      `json:"name"`
	Routes []DataRoute `json:"routes"`
}

type DataAttachment struct {
	Dataset string `json:"dataset"`
	Role    string `json:"role"`
}

func parseIndex(md string) []string {
	var out []string
	in := false
	for _, line := range strings.Split(md, "\n") {
		line = strings.TrimRight(line, "\r")
		if strings.HasPrefix(line, "## ") {
			in = strings.TrimSpace(strings.TrimPrefix(line, "## ")) == "Data sets"
			continue
		}
		if !in {
			continue
		}
		if m := indexDataSet.FindStringSubmatch(line); m != nil && m[1] == m[2] && !slices.Contains(out, m[1]) {
			out = append(out, m[1])
		}
	}
	sort.Strings(out)
	return out
}

func parseRoutes(md string) []DataRoute {
	out := []DataRoute{}
	for _, line := range strings.Split(md, "\n") {
		if m := routeLine.FindStringSubmatch(strings.TrimRight(line, "\r")); m != nil {
			out = append(out, DataRoute{Method: m[1], Path: m[2], Summary: strings.TrimSpace(m[3])})
		}
	}
	return out
}

func parseDataSets(tag string) []DataAttachment {
	out := []DataAttachment{}
	for _, part := range strings.Split(tag, ",") {
		name, role, _ := strings.Cut(strings.TrimSpace(part), ":")
		if name != wholeService && !dataSetName.MatchString(name) {
			continue
		}
		if role == "" {
			role = dataReader
		}
		out = append(out, DataAttachment{Dataset: name, Role: role})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Dataset < out[j].Dataset })
	return out
}

func formatDataSets(list []DataAttachment) string {
	sort.Slice(list, func(i, j int) bool { return list[i].Dataset < list[j].Dataset })
	parts := make([]string, 0, len(list))
	for _, a := range list {
		parts = append(parts, a.Dataset+":"+a.Role)
	}
	return strings.Join(parts, ",")
}

func isDataVar(name string) bool {
	return slices.Contains(dataVarNames, name)
}

func dataVars(url, audience string) []any {
	return []any{
		map[string]string{"name": "DATA_URL", "value": url},
		map[string]string{"name": "DATA_AUDIENCE", "value": audience},
	}
}

func attachedDataVars(tags map[string]string) []any {
	if len(parseDataSets(tags[dataSetsTag])) == 0 || tags[dataURLTag] == "" || tags[dataAudienceTag] == "" {
		return nil
	}
	return dataVars(tags[dataURLTag], tags[dataAudienceTag])
}

func withDataEnv(c map[string]any, vars []any) {
	old, _ := c["env"].([]any)
	out := []any{}
	for _, e := range old {
		if name, ref := envEntry(e); ref || !isDataVar(name) {
			out = append(out, e)
		}
	}
	c["env"] = append(out, vars...)
}

func secretDataVars(containers []map[string]any) []string {
	var out []string
	for _, c := range containers {
		env, _ := c["env"].([]any)
		for _, e := range env {
			if name, ref := envEntry(e); ref && isDataVar(name) {
				out = append(out, name)
			}
		}
	}
	return out
}

type dataUnavailable struct {
	status int
	msg    string
}

func (e *dataUnavailable) Error() string { return e.msg }

func (s *Server) dataURL(ctx context.Context) (string, error) {
	d := s.Data
	if err := s.noDataApp(); err != nil {
		return "", err
	}
	if d.URL != "" {
		return strings.TrimRight(d.URL, "/"), nil
	}
	var a struct {
		Properties struct {
			Configuration struct {
				Ingress *struct {
					FQDN string `json:"fqdn"`
				} `json:"ingress"`
			} `json:"configuration"`
		} `json:"properties"`
	}
	if err := s.ARM.Get(ctx, appPath(d.App), appsAPI, &a); err != nil {
		if errors.Is(err, arm.ErrNotFound) {
			return "", &dataUnavailable{http.StatusNotFound, "the data service " + d.App + " is not deployed in env " + s.Env}
		}
		return "", err
	}
	if a.Properties.Configuration.Ingress == nil || a.Properties.Configuration.Ingress.FQDN == "" {
		return "", &dataUnavailable{http.StatusBadGateway, "the data service " + d.App + " has no ingress host name in env " + s.Env}
	}
	return "https://" + a.Properties.Configuration.Ingress.FQDN, nil
}

func (s *Server) dataPage(ctx context.Context, caller Caller, base, path string) (string, int, error) {
	return s.fetchPage(ctx, caller, "the data service "+s.Data.App, base, path)
}

func (s *Server) fetchPage(ctx context.Context, caller Caller, label, base, path string) (string, int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+path, nil)
	if err != nil {
		return "", 0, err
	}
	req.Header.Set("Accept", "text/markdown")
	resp, err := s.Data.clientFor(caller).Do(req)
	if err != nil {
		return "", 0, &dataUnavailable{http.StatusBadGateway, label + " cannot be reached: " + err.Error()}
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxDataPage))
	if err != nil {
		return "", 0, &dataUnavailable{http.StatusBadGateway, label + ": " + err.Error()}
	}
	if resp.StatusCode >= 500 {
		return "", resp.StatusCode, &dataUnavailable{http.StatusBadGateway, label + " answered " + resp.Status}
	}
	return string(body), resp.StatusCode, nil
}

func (s *Server) dataIndex(ctx context.Context, caller Caller) (string, []string, error) {
	base, err := s.dataURL(ctx)
	if err != nil {
		return "", nil, err
	}
	page, status, err := s.dataPage(ctx, caller, base, "/")
	if err != nil {
		return "", nil, err
	}
	if status != http.StatusOK {
		return "", nil, &dataUnavailable{http.StatusBadGateway, fmt.Sprintf("the data service %s answered %d for its index", s.Data.App, status)}
	}
	return base, parseIndex(page), nil
}

func (s *Server) dataFail(w http.ResponseWriter, action, app string, caller Caller, err error) {
	var u *dataUnavailable
	if errors.As(err, &u) {
		s.Log.Warn(action+" refused", "caller", caller.Name, "oid", caller.OID, "env", s.Env, "app", app, "reason", u.msg)
		fail(w, u.status, u.msg)
		return
	}
	s.armFail(w, action, app, caller, err)
}

func knownDataSets(names []string) string {
	if len(names) == 0 {
		return "the data service serves no data set yet"
	}
	return "the data sets are " + strings.Join(names, ", ")
}

func (s *Server) dataSets(w http.ResponseWriter, r *http.Request, caller Caller) {
	base, names, err := s.dataIndex(r.Context(), caller)
	if err != nil {
		s.dataFail(w, "data.list", "", caller, err)
		return
	}
	sets := []DataSet{}
	for _, n := range names {
		page, status, err := s.dataPage(r.Context(), caller, base, "/docs/"+n)
		if err != nil {
			s.dataFail(w, "data.list", "", caller, err)
			return
		}
		routes := []DataRoute{}
		if status == http.StatusOK {
			routes = parseRoutes(page)
		}
		sets = append(sets, DataSet{Name: n, Routes: routes})
	}
	s.Log.Info("data.list", "caller", caller.Name, "oid", caller.OID, "env", s.Env)
	writeJSON(w, http.StatusOK, map[string]any{"env": s.Env, "service": s.Data.App, "url": base, "datasets": sets})
}

func (s *Server) dataSet(w http.ResponseWriter, r *http.Request, caller Caller) {
	name := r.PathValue("dataset")
	if !dataSetName.MatchString(name) {
		fail(w, http.StatusBadRequest, "a data set name is lowercase letters, digits and -, starting with a letter, up to 31 long")
		return
	}
	base, names, err := s.dataIndex(r.Context(), caller)
	if err != nil {
		s.dataFail(w, "data.describe", "", caller, err)
		return
	}
	if !slices.Contains(names, name) {
		fail(w, http.StatusNotFound, "the data service "+s.Data.App+" serves no data set "+name+": "+knownDataSets(names))
		return
	}
	page, status, err := s.dataPage(r.Context(), caller, base, "/docs/"+name)
	if err != nil {
		s.dataFail(w, "data.describe", "", caller, err)
		return
	}
	if status != http.StatusOK {
		fail(w, http.StatusBadGateway, fmt.Sprintf("the data service %s answered %d for data set %s", s.Data.App, status, name))
		return
	}
	s.Log.Info("data.describe", "caller", caller.Name, "oid", caller.OID, "env", s.Env, "dataset", name)
	writeJSON(w, http.StatusOK, map[string]any{"env": s.Env, "service": s.Data.App, "dataset": name, "routes": parseRoutes(page), "markdown": page})
}

type dataBody struct {
	App  string `json:"app"`
	Role string `json:"role"`
}

func (s *Server) dataTarget(w http.ResponseWriter, r *http.Request, caller Caller, action, verb string) (string, dataBody, dbApp, bool) {
	name := r.PathValue("dataset")
	var body dataBody
	if err := s.noDataApp(); err != nil {
		s.dataFail(w, action, "", caller, err)
		return "", body, dbApp{}, false
	}
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		fail(w, http.StatusBadRequest, `body must be {"app": "<app>", "role": "reader"}`)
		return "", body, dbApp{}, false
	}
	if !s.requestAppWithinLimit(w, action, body.App, caller) {
		return "", body, dbApp{}, false
	}
	if !dataSetName.MatchString(name) {
		fail(w, http.StatusBadRequest, "a data set name is lowercase letters, digits and -, starting with a letter, up to 31 long")
		return "", body, dbApp{}, false
	}
	err := s.attachWithinLimit(caller, s.Data.App)
	if action == "data.detach" {
		err = s.attachedWithinLimit(r.Context(), caller, s.Data.App, name, body.App)
	}
	if err != nil {
		s.dataFail(w, action, body.App, caller, err)
		return "", body, dbApp{}, false
	}
	if s.Data.Audience == "" {
		s.dataFail(w, action, body.App, caller, s.noAudience("the data service "+s.Data.App))
		return "", body, dbApp{}, false
	}
	if body.App == s.Data.App {
		fail(w, http.StatusBadRequest, "app "+body.App+" is the data service itself")
		return "", body, dbApp{}, false
	}
	a, ok := s.managedApp(w, r, caller, action, verb, body.App)
	return name, body, a, ok
}

func (s *Server) rollData(ctx context.Context, app string, a dbApp, tags map[string]string, vars []any) (string, int, error) {
	for _, c := range a.Properties.Template.Containers {
		withDataEnv(c, vars)
	}
	return s.rollApp(ctx, app, a, tags)
}

func (s *Server) attachData(w http.ResponseWriter, r *http.Request, caller Caller) {
	name, body, a, ok := s.dataTarget(w, r, caller, "data.attach", "attach a data set to")
	if !ok {
		return
	}
	app, role := body.App, body.Role
	if role == "" {
		role = dataReader
	}
	if role != dataReader {
		fail(w, http.StatusBadRequest, "reader is the only data role")
		return
	}
	if a.Identity.PrincipalID == "" {
		fail(w, http.StatusConflict, "app "+app+" has no managed identity of its own yet: run shipelle deploy for it once, then attach")
		return
	}
	if names := secretDataVars(a.Properties.Template.Containers); len(names) > 0 {
		fail(w, http.StatusConflict, "app "+app+" has secrets named "+strings.Join(names, ", ")+", which shipelle data attach sets: shipelle secrets unset them first")
		return
	}
	base, names, err := s.dataIndex(r.Context(), caller)
	if err != nil {
		s.dataFail(w, "data.attach", app, caller, err)
		return
	}
	if !slices.Contains(names, name) {
		fail(w, http.StatusNotFound, "the data service "+s.Data.App+" serves no data set "+name+": "+knownDataSets(names))
		return
	}
	current := parseDataSets(a.Tags[dataSetsTag])
	for _, c := range current {
		if c.Dataset == name && c.Role == role && a.Tags[dataURLTag] == base && a.Tags[dataAudienceTag] == s.Data.Audience {
			if err := s.followApp(r.Context(), app, a.Tags, a.Properties.Template.Containers, a.Properties.Template.Volumes, nil); err != nil {
				s.armFail(w, "data.attach", app, caller, err)
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{"env": s.Env, "dataset": name, "app": app, "role": role, "url": base, "vars": dataVarNames, "attached": false, "datasets": current})
			return
		}
	}
	next := []DataAttachment{}
	for _, c := range current {
		if c.Dataset != name {
			next = append(next, c)
		}
	}
	next = append(next, DataAttachment{Dataset: name, Role: role})
	tags := map[string]string{}
	for k, v := range a.Tags {
		tags[k] = v
	}
	tags[dataSetsTag], tags[dataURLTag], tags[dataAudienceTag] = formatDataSets(next), base, s.Data.Audience
	revision, status, err := s.rollData(r.Context(), app, a, tags, dataVars(base, s.Data.Audience))
	if err != nil {
		s.armFail(w, "data.attach", app, caller, err)
		return
	}
	s.audit("data.attach", caller, app, "dataset", name, "role", role, "principalId", a.Identity.PrincipalID, "revision", revision)
	writeJSON(w, http.StatusOK, map[string]any{"env": s.Env, "dataset": name, "app": app, "role": role, "url": base, "vars": dataVarNames, "attached": true, "datasets": parseDataSets(tags[dataSetsTag]), "revision": revision, "state": state(status)})
}

func (s *Server) detachData(w http.ResponseWriter, r *http.Request, caller Caller) {
	name, body, a, ok := s.dataTarget(w, r, caller, "data.detach", "detach a data set from")
	if !ok {
		return
	}
	app := body.App
	current := parseDataSets(a.Tags[dataSetsTag])
	next := []DataAttachment{}
	found := false
	for _, c := range current {
		if c.Dataset == name {
			found = true
			continue
		}
		next = append(next, c)
	}
	if !found {
		fail(w, http.StatusNotFound, "app "+app+" is not attached to data set "+name+": shipelle data attach "+name+" -a "+app+" attaches it")
		return
	}
	tags := map[string]string{}
	for k, v := range a.Tags {
		tags[k] = v
	}
	var vars []any
	if len(next) == 0 {
		delete(tags, dataSetsTag)
		delete(tags, dataURLTag)
		delete(tags, dataAudienceTag)
	} else {
		tags[dataSetsTag] = formatDataSets(next)
		vars = attachedDataVars(tags)
	}
	revision, status, err := s.rollData(r.Context(), app, a, tags, vars)
	if err != nil {
		s.armFail(w, "data.detach", app, caller, err)
		return
	}
	s.audit("data.detach", caller, app, "dataset", name, "revision", revision, "left", formatDataSets(next))
	writeJSON(w, http.StatusOK, map[string]any{"env": s.Env, "dataset": name, "app": app, "datasets": next, "vars": varNames(vars), "revision": revision, "state": state(status)})
}
