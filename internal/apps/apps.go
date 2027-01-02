package apps

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/orbelle/shipelle/internal/arm"
	"github.com/orbelle/shipelle/internal/loganalytics"
)

const APIVersion = "2024-03-01"

var namePattern = regexp.MustCompile(`^[a-z][a-z0-9-]{0,30}[a-z0-9]$`)

func CheckName(name string) error {
	if !namePattern.MatchString(name) {
		return fmt.Errorf("%q is not a container app name (lowercase letters, digits and hyphens, 2-32 long)", name)
	}
	return nil
}

type App struct {
	Name        string            `json:"name"`
	Image       string            `json:"image"`
	Tag         string            `json:"tag,omitempty"`
	Digest      string            `json:"digest,omitempty"`
	Revision    string            `json:"revision"`
	Health      string            `json:"health"`
	Replicas    int               `json:"replicas"`
	URL         string            `json:"url"`
	URLs        []string          `json:"urls"`
	Access      string            `json:"access"`
	Status      string            `json:"status"`
	Protected   bool              `json:"protected"`
	ProtectedBy string            `json:"protectedBy,omitempty"`
	Tags        map[string]string `json:"tags,omitempty"`

	Provisioning  string `json:"provisioning,omitempty"`
	RevisionState string `json:"revisionState,omitempty"`
}

type Revision struct {
	Name     string    `json:"name"`
	Active   bool      `json:"active"`
	Traffic  int       `json:"traffic"`
	Health   string    `json:"health"`
	State    string    `json:"state"`
	Replicas int       `json:"replicas"`
	Created  time.Time `json:"created"`
}

type Port struct {
	Port    int    `json:"port"`
	Address string `json:"address"`
}

type Status struct {
	Name        string            `json:"name"`
	Image       string            `json:"image"`
	Tag         string            `json:"tag,omitempty"`
	Digest      string            `json:"digest,omitempty"`
	URL         string            `json:"url"`
	URLs        []string          `json:"urls"`
	Access      string            `json:"access"`
	Identity    string            `json:"identity,omitempty"`
	Identities  []string          `json:"identities,omitempty"`
	Protected   bool              `json:"protected"`
	ProtectedBy string            `json:"protectedBy,omitempty"`
	Tags        map[string]string `json:"tags,omitempty"`
	LastDeploy  time.Time         `json:"lastDeploy"`
	Revisions   []Revision        `json:"revisions"`
	Ports       []Port            `json:"ports,omitempty"`
	Concurrency int               `json:"concurrency,omitempty"`

	Provisioning Provisioning `json:"provisioning"`
}

const StuckAfter = 10 * time.Minute

type Provisioning struct {
	State string    `json:"state"`
	Since time.Time `json:"since"`
	Stuck bool      `json:"stuck"`
	Note  string    `json:"note,omitempty"`
}

func ProvisioningOf(app, state string, since, now time.Time) Provisioning {
	p := Provisioning{State: state, Since: since}
	switch {
	case strings.EqualFold(state, "Failed"), strings.EqualFold(state, "Canceled"):
		p.Stuck = true
		p.Note = "Azure's last change to " + app + " " + strings.ToLower(state) + ": shipelle restart " + app + " re-applies its scale; shipelle deploy re-applies the whole app"
	case strings.EqualFold(state, "InProgress") && !since.IsZero() && now.Sub(since) > StuckAfter:
		p.Stuck = true
		p.Note = fmt.Sprintf("Azure has been applying a change to %s for %s (over %s): check shipelle status %s again; once it ends Failed, shipelle restart %s re-applies its scale", app, now.Sub(since).Round(time.Minute), StuckAfter, app, app)
	}
	return p
}

type Line struct {
	Time     time.Time `json:"time"`
	Revision string    `json:"revision"`
	Stream   string    `json:"stream"`
	Line     string    `json:"line"`
}

type customDomain struct {
	Name          string `json:"name"`
	BindingType   string `json:"bindingType"`
	CertificateID string `json:"certificateId"`
}

type trafficWeight struct {
	RevisionName   string `json:"revisionName"`
	Weight         int    `json:"weight"`
	LatestRevision bool   `json:"latestRevision"`
}

type ingress struct {
	External      bool            `json:"external"`
	FQDN          string          `json:"fqdn"`
	CustomDomains []customDomain  `json:"customDomains"`
	Traffic       []trafficWeight `json:"traffic"`
	Additional    []struct {
		External    bool `json:"external"`
		TargetPort  int  `json:"targetPort"`
		ExposedPort int  `json:"exposedPort"`
	} `json:"additionalPortMappings"`
}

type containerApp struct {
	Name       string            `json:"name"`
	Tags       map[string]string `json:"tags"`
	SystemData struct {
		LastModifiedAt arm.Time `json:"lastModifiedAt"`
	} `json:"systemData"`
	Identity struct {
		PrincipalID            string                     `json:"principalId"`
		UserAssignedIdentities map[string]json.RawMessage `json:"userAssignedIdentities"`
	} `json:"identity"`
	Properties struct {
		LatestRevisionName   string `json:"latestRevisionName"`
		ProvisioningState    string `json:"provisioningState"`
		RunningStatus        string `json:"runningStatus"`
		ManagedEnvironmentID string `json:"managedEnvironmentId"`
		EnvironmentID        string `json:"environmentId"`
		Configuration        struct {
			Ingress *ingress `json:"ingress"`
		} `json:"configuration"`
		Template struct {
			Containers []struct {
				Image string `json:"image"`
			} `json:"containers"`
			Scale struct {
				Rules []struct {
					Name string `json:"name"`
					HTTP struct {
						Metadata struct {
							ConcurrentRequests string `json:"concurrentRequests"`
						} `json:"metadata"`
					} `json:"http"`
				} `json:"rules"`
			} `json:"scale"`
		} `json:"template"`
	} `json:"properties"`
}

const (
	ProtectedTag   = "Protected"
	BySelf         = "the shipelle server itself"
	ByProtectedTag = "tag Protected=true"
	ByTerraformTag = "managed by Terraform, tag ManagedBy=terraform"
	ByAnotherOwner = "not made by shipelle, no tag ManagedBy=shipelle"
	ManagedBy      = "shipelle"
	RequestsRule   = "shipelle-requests"
)

func SelfProtection(name, self string) string {
	if self != "" && name == self {
		return BySelf
	}
	return ""
}

func Protection(name string, tags map[string]string, self string) string {
	switch {
	case self != "" && name == self:
		return BySelf
	case strings.EqualFold(strings.TrimSpace(tags[ProtectedTag]), "true"):
		return ByProtectedTag
	}
	return Ownership(name, tags, self)
}

func Ownership(name string, tags map[string]string, self string) string {
	switch {
	case self != "" && name == self:
		return BySelf
	case strings.EqualFold(tags["ManagedBy"], "terraform"):
		return ByTerraformTag
	case tags["ManagedBy"] != ManagedBy:
		return ByAnotherOwner
	}
	return ""
}

const AppTagPrefix = "ShipelleTag."

func AppTags(tags map[string]string) map[string]string {
	var out map[string]string
	for k, v := range tags {
		key, ok := strings.CutPrefix(k, AppTagPrefix)
		if !ok || key == "" || v == "" {
			continue
		}
		if out == nil {
			out = map[string]string{}
		}
		out[strings.ToLower(key)] = strings.ToLower(v)
	}
	return out
}

func (a containerApp) identities() []string {
	var out []string
	for id := range a.Identity.UserAssignedIdentities {
		if name := id[strings.LastIndex(id, "/")+1:]; name != "" {
			out = append(out, name)
		}
	}
	sort.Strings(out)
	return out
}

func (a containerApp) image() string {
	if len(a.Properties.Template.Containers) == 0 {
		return ""
	}
	return a.Properties.Template.Containers[0].Image
}

func TagAndDigest(image string) (tag, digest string) {
	name, digest, _ := strings.Cut(image, "@")
	_, tag, _ = strings.Cut(name[strings.LastIndex(name, "/")+1:], ":")
	return tag, digest
}

func (a containerApp) concurrency() int {
	for _, r := range a.Properties.Template.Scale.Rules {
		if r.Name == RequestsRule {
			n, _ := strconv.Atoi(r.HTTP.Metadata.ConcurrentRequests)
			return n
		}
	}
	return 0
}

func (a containerApp) ports() []Port {
	in := a.Properties.Configuration.Ingress
	if in == nil {
		return nil
	}
	var out []Port
	for _, m := range in.Additional {
		p := m.ExposedPort
		if p == 0 {
			p = m.TargetPort
		}
		if p == 0 || m.External {
			continue
		}
		out = append(out, Port{Port: p, Address: fmt.Sprintf("%s:%d", a.Name, p)})
	}
	return out
}

func (a containerApp) access() string {
	switch t := a.Tags["Access"]; t {
	case "public", "private", "internal":
		return t
	}
	if in := a.Properties.Configuration.Ingress; in != nil && in.External {
		return "public"
	}
	return "internal"
}

func (a containerApp) environment() string {
	id := a.Properties.ManagedEnvironmentID
	if id == "" {
		id = a.Properties.EnvironmentID
	}
	if i := strings.LastIndex(id, "/"); i >= 0 {
		id = id[i+1:]
	}
	return strings.ToLower(id)
}

func (a containerApp) urls(dnsSuffix string) []string {
	out := []string{}
	in := a.Properties.Configuration.Ingress
	if in == nil || !in.External {
		return out
	}
	seen := map[string]bool{}
	add := func(host string) {
		host = strings.ToLower(strings.TrimSuffix(strings.TrimSpace(host), "."))
		if host == "" || seen[host] {
			return
		}
		seen[host] = true
		out = append(out, "https://"+host)
	}
	for _, d := range in.CustomDomains {
		if d.CertificateID != "" && !strings.EqualFold(d.BindingType, "Disabled") {
			add(d.Name)
		}
	}
	if dnsSuffix != "" {
		add(a.Name + "." + dnsSuffix)
	}
	add(in.FQDN)
	return out
}

type managedEnvironment struct {
	Name       string `json:"name"`
	Properties struct {
		CustomDomainConfiguration *struct {
			DNSSuffix string `json:"dnsSuffix"`
		} `json:"customDomainConfiguration"`
	} `json:"properties"`
}

func (e managedEnvironment) dnsSuffix() string {
	if e.Properties.CustomDomainConfiguration == nil {
		return ""
	}
	return strings.ToLower(strings.Trim(strings.TrimSpace(e.Properties.CustomDomainConfiguration.DNSSuffix), "."))
}

func dnsSuffixes(ctx context.Context, c arm.Client) map[string]string {
	out := map[string]string{}
	_ = c.List(ctx, "/providers/Microsoft.App/managedEnvironments", APIVersion, func(raw json.RawMessage) error {
		var e managedEnvironment
		if err := json.Unmarshal(raw, &e); err != nil {
			return nil
		}
		out[strings.ToLower(e.Name)] = e.dnsSuffix()
		return nil
	})
	return out
}

func dnsSuffix(ctx context.Context, c arm.Client, name string) string {
	if name == "" {
		return ""
	}
	var e managedEnvironment
	if err := c.Get(ctx, "/providers/Microsoft.App/managedEnvironments/"+name, APIVersion, &e); err != nil {
		return ""
	}
	return e.dnsSuffix()
}

func (a containerApp) url() string {
	if a.Properties.Configuration.Ingress == nil || a.Properties.Configuration.Ingress.FQDN == "" {
		return ""
	}
	return "https://" + a.Properties.Configuration.Ingress.FQDN
}

type revision struct {
	Name       string `json:"name"`
	Properties struct {
		CreatedTime   arm.Time `json:"createdTime"`
		Active        bool     `json:"active"`
		Replicas      int      `json:"replicas"`
		TrafficWeight int      `json:"trafficWeight"`
		HealthState   string   `json:"healthState"`
		RunningState  string   `json:"runningState"`
	} `json:"properties"`
}

func appPath(name string) string {
	return "/providers/Microsoft.App/containerApps/" + name
}

func List(ctx context.Context, c arm.Client, self string) ([]App, error) {
	var found []containerApp
	err := c.List(ctx, "/providers/Microsoft.App/containerApps", APIVersion, func(raw json.RawMessage) error {
		var a containerApp
		if err := json.Unmarshal(raw, &a); err != nil {
			return err
		}
		found = append(found, a)
		return nil
	})
	if err != nil {
		return nil, err
	}
	out := make([]App, len(found))
	suffixes := dnsSuffixes(ctx, c)
	err = forEach(ctx, len(found), Workers, func(ctx context.Context, i int) error {
		a := found[i]
		app := rowOf(a, suffixes[a.environment()], self)
		if app.Revision != "" && CheckName(a.Name) == nil {
			var r revision
			if err := c.Get(ctx, appPath(a.Name)+"/revisions/"+app.Revision, APIVersion, &r); err == nil {
				app.Health = orUnknown(r.Properties.HealthState)
				app.Replicas = r.Properties.Replicas
				app.RevisionState = r.Properties.RunningState
			} else if !errors.Is(err, arm.ErrNotFound) {
				return err
			}
		}
		out[i] = app
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

func rowOf(a containerApp, suffix, self string) App {
	app := App{Name: a.Name, Image: a.image(), Revision: a.Properties.LatestRevisionName, URL: a.url(), URLs: a.urls(suffix), Access: a.access(), Status: a.Properties.RunningStatus, Health: "unknown", Provisioning: a.Properties.ProvisioningState}
	app.Tag, app.Digest = TagAndDigest(app.Image)
	app.ProtectedBy = Protection(a.Name, a.Tags, self)
	app.Protected = app.ProtectedBy != ""
	app.Tags = AppTags(a.Tags)
	return app
}

func GetStatus(ctx context.Context, c arm.Client, name, self string) (Status, error) {
	if err := CheckName(name); err != nil {
		return Status{}, err
	}
	var a containerApp
	if err := c.Get(ctx, appPath(name), APIVersion, &a); err != nil {
		if errors.Is(err, arm.ErrNotFound) {
			return Status{}, fmt.Errorf("app %s not found in env %s", name, c.Scope.Name)
		}
		return Status{}, err
	}
	return statusOf(ctx, c, a, dnsSuffix(ctx, c, a.environment()), self, time.Now())
}

func trafficWeights(a containerApp) (map[string]int, bool) {
	weights := map[string]int{}
	in := a.Properties.Configuration.Ingress
	if in == nil || len(in.Traffic) == 0 {
		return weights, false
	}
	for _, t := range in.Traffic {
		rev := t.RevisionName
		if t.LatestRevision && rev == "" {
			rev = a.Properties.LatestRevisionName
		}
		weights[rev] += t.Weight
	}
	return weights, true
}

func statusOf(ctx context.Context, c arm.Client, a containerApp, suffix, self string, now time.Time) (Status, error) {
	weights, fromIngress := trafficWeights(a)
	st := Status{Name: a.Name, Image: a.image(), URL: a.url(), URLs: a.urls(suffix), Access: a.access(), Identity: a.Identity.PrincipalID, Identities: a.identities(), Ports: a.ports(), Concurrency: a.concurrency()}
	st.Tag, st.Digest = TagAndDigest(st.Image)
	st.ProtectedBy = Protection(a.Name, a.Tags, self)
	st.Protected = st.ProtectedBy != ""
	st.Tags = AppTags(a.Tags)
	st.Provisioning = ProvisioningOf(a.Name, a.Properties.ProvisioningState, a.SystemData.LastModifiedAt.Time, now)
	err := c.List(ctx, appPath(a.Name)+"/revisions", APIVersion, func(raw json.RawMessage) error {
		var r revision
		if err := json.Unmarshal(raw, &r); err != nil {
			return err
		}
		traffic := r.Properties.TrafficWeight
		if fromIngress {
			traffic = weights[r.Name]
		}
		st.Revisions = append(st.Revisions, Revision{
			Name: r.Name, Active: r.Properties.Active, Traffic: traffic,
			Health: orUnknown(r.Properties.HealthState), State: r.Properties.RunningState,
			Replicas: r.Properties.Replicas, Created: r.Properties.CreatedTime.Time,
		})
		return nil
	})
	if err != nil {
		return Status{}, err
	}
	sort.Slice(st.Revisions, func(i, j int) bool { return st.Revisions[i].Created.After(st.Revisions[j].Created) })
	if len(st.Revisions) > 0 {
		st.LastDeploy = st.Revisions[0].Created
	}
	return st, nil
}

func Workspace(ctx context.Context, c arm.Client) (string, error) {
	id := ""
	err := c.List(ctx, "/providers/Microsoft.App/managedEnvironments", APIVersion, func(raw json.RawMessage) error {
		var e struct {
			Properties struct {
				AppLogsConfiguration struct {
					LogAnalyticsConfiguration struct {
						CustomerID string `json:"customerId"`
					} `json:"logAnalyticsConfiguration"`
				} `json:"appLogsConfiguration"`
			} `json:"properties"`
		}
		if err := json.Unmarshal(raw, &e); err != nil {
			return err
		}
		if id == "" {
			id = e.Properties.AppLogsConfiguration.LogAnalyticsConfiguration.CustomerID
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	if id == "" {
		return "", fmt.Errorf("env %s has no Container Apps environment sending logs to Log Analytics", c.Scope.Name)
	}
	return id, nil
}

func LogsQuery(name string, after time.Time, limit int) string {
	return fmt.Sprintf("ContainerAppConsoleLogs_CL | where ContainerAppName_s == '%s' | where TimeGenerated > datetime(%s) | project TimeGenerated, RevisionName_s, Stream_s, Log_s | top %d by TimeGenerated desc",
		name, after.UTC().Format(time.RFC3339Nano), limit)
}

func Logs(ctx context.Context, q loganalytics.Client, workspace, name string, after time.Time, limit int) ([]Line, error) {
	if err := CheckName(name); err != nil {
		return nil, err
	}
	rows, err := q.Query(ctx, workspace, LogsQuery(name, after, limit))
	if err != nil {
		return nil, err
	}
	lines := make([]Line, 0, len(rows))
	for _, r := range rows {
		t, _ := time.Parse(time.RFC3339Nano, str(r["TimeGenerated"]))
		lines = append(lines, Line{Time: t, Revision: str(r["RevisionName_s"]), Stream: str(r["Stream_s"]), Line: strings.TrimRight(str(r["Log_s"]), "\n")})
	}
	sort.SliceStable(lines, func(i, j int) bool { return lines[i].Time.Before(lines[j].Time) })
	return lines, nil
}

func str(v any) string {
	s, _ := v.(string)
	return s
}

func orUnknown(s string) string {
	if s == "" || s == "None" {
		return "unknown"
	}
	return s
}
