package server

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"

	"golang.org/x/net/publicsuffix"

	"github.com/orbelle/shipelle/internal/appconfig"
	"github.com/orbelle/shipelle/internal/arm"
)

const (
	certBound   = "bound"
	certPending = "pending"
	certRecords = "records"
	certRemoved = "removed"
	bindingOff  = "Disabled"
	certPrefix  = "shipelle-"
)

var domainPattern = regexp.MustCompile(`^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z]([a-z0-9-]{0,61}[a-z0-9])$`)

type certRecord struct {
	Type  string `json:"type"`
	Name  string `json:"name"`
	Value string `json:"value"`
}

type certResult struct {
	Env      string       `json:"env"`
	App      string       `json:"app"`
	Domain   string       `json:"domain"`
	State    string       `json:"state"`
	Reason   string       `json:"reason,omitempty"`
	Records  []certRecord `json:"records,omitempty"`
	Callback string       `json:"callback,omitempty"`
}

type certApp struct {
	Tags       map[string]string `json:"tags"`
	Properties struct {
		EnvironmentID              string `json:"environmentId"`
		ManagedEnvironmentID       string `json:"managedEnvironmentId"`
		ProvisioningState          string `json:"provisioningState"`
		CustomDomainVerificationID string `json:"customDomainVerificationId"`
		Configuration              struct {
			Ingress struct {
				External      bool           `json:"external"`
				FQDN          string         `json:"fqdn"`
				CustomDomains []customDomain `json:"customDomains"`
			} `json:"ingress"`
		} `json:"configuration"`
	} `json:"properties"`
}

func (a certApp) domains() []customDomain {
	return a.Properties.Configuration.Ingress.CustomDomains
}

func (a certApp) environmentPath() string {
	return environmentPath(cmp.Or(a.Properties.EnvironmentID, a.Properties.ManagedEnvironmentID))
}

func (a certApp) binding(domain string) (customDomain, bool) {
	for _, d := range a.domains() {
		if strings.EqualFold(d.Name, domain) {
			return d, true
		}
	}
	return customDomain{}, false
}

func (a certApp) changing() bool {
	return strings.EqualFold(a.Properties.ProvisioningState, "InProgress")
}

type managedCert struct {
	Tags       map[string]string `json:"tags"`
	Properties struct {
		ProvisioningState string `json:"provisioningState"`
		Error             string `json:"error"`
	} `json:"properties"`
}

func (c *managedCert) madeFor(app string) bool {
	return c != nil && c.Tags["ManagedBy"] == DeployedBy && c.Tags["App"] == app
}

type hostAnalysis struct {
	Verified     bool   `json:"isHostnameAlreadyVerified"`
	Verification string `json:"customDomainVerificationTest"`
	Failure      struct {
		Message string `json:"message"`
	} `json:"customDomainVerificationFailureInfo"`
	Conflict            bool     `json:"hasConflictOnManagedEnvironment"`
	EnvironmentConflict bool     `json:"conflictWithEnvironmentCustomDomain"`
	ConflictingApp      string   `json:"conflictingContainerAppResourceId"`
	CNames              []string `json:"cNameRecords"`
	Addresses           []string `json:"aRecords"`
}

type certRefusal struct {
	status int
	msg    string
}

func (e *certRefusal) Error() string { return e.msg }

func environmentPath(id string) string {
	return "/providers/Microsoft.App/managedEnvironments/" + id[strings.LastIndex(id, "/")+1:]
}

func managedCertName(domain string) string {
	sum := sha256.Sum256([]byte(strings.ToLower(domain)))
	return certPrefix + hex.EncodeToString(sum[:10])
}

func managedCertPath(environment, domain string) string {
	return environment + "/managedCertificates/" + managedCertName(domain)
}

func (d customDomain) added() bool {
	return strings.HasSuffix(strings.ToLower(d.CertificateID), "/managedcertificates/"+managedCertName(d.Name))
}

func addedHosts(domains []customDomain) []string {
	var out []string
	for _, d := range domains {
		if d.added() {
			out = append(out, strings.ToLower(d.Name))
		}
	}
	return out
}

func hostCallbacks(hosts []string) []string {
	out := make([]string, 0, len(hosts))
	for _, h := range hosts {
		out = append(out, hostCallback(h))
	}
	return out
}

func (s *Server) managedCert(ctx context.Context, path string) (*managedCert, error) {
	var c managedCert
	err := s.ARM.Get(ctx, path, appsAPI, &c)
	if errors.Is(err, arm.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &c, nil
}

func (s *Server) dropManagedCert(ctx context.Context, path string) error {
	_, err := s.ARM.Do(ctx, http.MethodDelete, path, appsAPI, nil, nil)
	if errors.Is(err, arm.ErrNotFound) {
		return nil
	}
	return err
}

func (s *Server) patchDomains(ctx context.Context, app string, domains []customDomain) (bool, error) {
	patch := map[string]any{"properties": map[string]any{"configuration": map[string]any{"ingress": map[string]any{"customDomains": domains}}}}
	o, err := s.ARM.Update(ctx, http.MethodPatch, appPath(app), appsAPI, patch, nil, s.waiting().opEvery, s.waiting().opTries)
	if err != nil {
		if busy(err) {
			return false, nil
		}
		return false, err
	}
	if o.Failed() {
		return false, &opFailure{verb: "change the domains of", app: app, o: o}
	}
	return o.Succeeded(), nil
}

func (s *Server) certRoute(action string, run func(ctx context.Context, caller Caller, app, domain string) (certResult, error)) func(http.ResponseWriter, *http.Request, Caller) {
	return func(w http.ResponseWriter, r *http.Request, caller Caller) {
		app, domain := r.PathValue("app"), strings.ToLower(strings.TrimSuffix(r.PathValue("domain"), "."))
		if len(domain) > 253 || !domainPattern.MatchString(domain) {
			fail(w, http.StatusBadRequest, "a domain is a full host name such as www.example.com, without a scheme, a path or a wildcard")
			return
		}
		res, err := run(r.Context(), caller, app, domain)
		var refused *certRefusal
		if errors.As(err, &refused) {
			s.Log.Warn(action+" refused", "caller", caller.Name, "oid", caller.OID, "env", s.Env, "app", app, "domain", domain, "reason", refused.msg)
			fail(w, refused.status, refused.msg)
			return
		}
		if err != nil {
			s.armFail(w, action, app, caller, err)
			return
		}
		res.Env, res.App, res.Domain = s.Env, app, domain
		writeJSON(w, http.StatusOK, res)
	}
}

func (s *Server) addCert(ctx context.Context, caller Caller, app, domain string) (certResult, error) {
	pending := certResult{State: certPending}
	if err := s.refuseIfProtected(ctx, "add a domain to", app); err != nil {
		return certResult{}, err
	}
	var a certApp
	if err := s.ARM.Get(ctx, appPath(app), appsAPI, &a); err != nil {
		return certResult{}, err
	}
	in := a.Properties.Configuration.Ingress
	if !in.External {
		return certResult{}, &certRefusal{http.StatusConflict, "app " + app + " is internal, so no domain can reach it: set access = \"public\" or \"private\" in deploy/app.toml and deploy it first"}
	}
	ad, err := s.appDomain(ctx)
	if err != nil {
		return certResult{}, err
	}
	label, under := strings.CutSuffix(domain, "."+ad.domain)
	if ad.on() && under && !strings.Contains(label, ".") && caller.outside(label) {
		return certResult{}, s.domainRefusal(caller, domain)
	}
	if ad.on() && (domain == ad.domain || under && !strings.Contains(label, ".")) {
		return certResult{}, &certRefusal{http.StatusConflict, domain + " is kept for the environment's own names, <app>." + ad.domain + ": give the app a domain outside them"}
	}
	environment := a.environmentPath()
	certPath := managedCertPath(environment, domain)
	certID := s.ARM.Scope.ID() + certPath
	host, onApp := a.binding(domain)
	if host.CertificateID != "" && !host.added() {
		return certResult{}, &certRefusal{http.StatusConflict, domain + " is already bound to app " + app + " with a certificate that shipelle did not make, so shipelle does not change it"}
	}
	cert, err := s.managedCert(ctx, certPath)
	if err != nil {
		return certResult{}, err
	}
	if cert != nil && cert.Tags["ManagedBy"] != DeployedBy {
		return certResult{}, &certRefusal{http.StatusConflict, "the environment has a certificate " + managedCertName(domain) + " that shipelle did not make, so shipelle does not change it"}
	}
	if cert != nil && !cert.madeFor(app) {
		owner := cert.Tags["App"]
		if caller.outside(owner) {
			return certResult{}, s.domainRefusal(caller, domain)
		}
		return certResult{}, &certRefusal{http.StatusConflict, domain + " has a certificate that shipelle made for app " + owner + ": run shipelle certs remove " + domain + " -a " + owner + " first"}
	}
	if !onApp || cert == nil {
		var env struct {
			Location   string `json:"location"`
			Properties struct {
				StaticIP string `json:"staticIp"`
			} `json:"properties"`
		}
		if err := s.ARM.Get(ctx, environment, appsAPI, &env); err != nil {
			return certResult{}, fmt.Errorf("reading the Container Apps environment of %s: %v", app, err)
		}
		validation, missing, err := s.checkRecords(ctx, caller, app, domain, a, env.Properties.StaticIP, onApp)
		if err != nil || missing.State != "" {
			return missing, err
		}
		if a.changing() {
			return pending, nil
		}
		if !onApp {
			s.audit("certs.add", caller, app, "domain", domain, "step", "domain")
			if done, err := s.patchDomains(ctx, app, append(slices.Clone(a.domains()), customDomain{Name: domain, BindingType: bindingOff})); err != nil || !done {
				return pending, err
			}
		}
		s.audit("certs.add", caller, app, "domain", domain, "step", "certificate", "certificateId", certID)
		body := map[string]any{
			"location":   env.Location,
			"tags":       map[string]string{"Environment": s.Env, "App": app, "ManagedBy": DeployedBy},
			"properties": map[string]any{"subjectName": domain, "domainControlValidation": validation},
		}
		if _, err := s.ARM.Do(ctx, http.MethodPut, certPath, appsAPI, body, nil); err != nil {
			return certResult{}, s.undoCert(ctx, caller, app, domain, certPath, err.Error())
		}
		return pending, nil
	}
	if (arm.Outcome{State: cert.Properties.ProvisioningState}).Failed() {
		cause := cmp.Or(cert.Properties.Error, cert.Properties.ProvisioningState)
		if host.added() {
			return certResult{}, fmt.Errorf("%s is on app %s, but Azure reports a problem with its certificate: %s; check its DNS records, or remove the domain and add it again", domain, app, cause)
		}
		return certResult{}, s.undoCert(ctx, caller, app, domain, certPath, cause)
	}
	if !strings.EqualFold(cert.Properties.ProvisioningState, "Succeeded") || a.changing() {
		return pending, nil
	}
	res := certResult{State: certBound}
	if a.Tags[accessTag] == appconfig.Private {
		if res.Callback, err = s.addHostCallback(ctx, domain); err != nil {
			return certResult{}, fmt.Errorf("registering the sign-in callback of %s: %w", domain, err)
		}
	}
	if !host.added() || !strings.EqualFold(host.BindingType, sniEnabled) {
		domains := slices.Clone(a.domains())
		for i, d := range domains {
			if strings.EqualFold(d.Name, domain) {
				domains[i] = customDomain{Name: domain, BindingType: sniEnabled, CertificateID: certID}
			}
		}
		done, err := s.patchDomains(ctx, app, domains)
		if err != nil || !done {
			return pending, err
		}
		s.audit("certs.add", caller, app, "domain", domain, "step", "bound", "certificateId", certID, "callback", res.Callback)
	}
	return res, nil
}

func (s *Server) domainRefusal(caller Caller, domain string) error {
	return s.limitRefusal(caller.Name, "this is about the domain "+domain+", which is not one of theirs")
}

func (s *Server) addHostCallback(ctx context.Context, domain string) (string, error) {
	if !s.Entra.configured() {
		return callbackNoRegistration, nil
	}
	changed, err := s.Entra.Graph.SetRedirects(ctx, s.Entra.ClientID, []string{hostCallback(domain)}, nil)
	if err != nil {
		return "", err
	}
	if changed {
		return callbackRegistered, nil
	}
	return callbackPresent, nil
}

func (s *Server) checkRecords(ctx context.Context, caller Caller, app, domain string, a certApp, address string, onApp bool) (string, certResult, error) {
	fqdn, verification := strings.ToLower(a.Properties.Configuration.Ingress.FQDN), a.Properties.CustomDomainVerificationID
	if fqdn == "" || verification == "" || address == "" {
		return "", certResult{}, fmt.Errorf("Azure does not give the address, the default host name or the verification id of app %s, so its records are not known", app)
	}
	var seen hostAnalysis
	if err := s.ARM.Query(ctx, http.MethodPost, appPath(app)+"/listCustomHostNameAnalysis", appsAPI, url.Values{"customHostname": {domain}}, &seen); err != nil {
		return "", certResult{}, fmt.Errorf("checking the records of %s: %w", domain, err)
	}
	other := seen.ConflictingApp[strings.LastIndex(seen.ConflictingApp, "/")+1:]
	if seen.EnvironmentConflict || seen.Conflict && !onApp && !strings.EqualFold(other, app) {
		if caller.outside(strings.ToLower(other)) {
			return "", certResult{}, s.domainRefusal(caller, domain)
		}
		return "", certResult{}, &certRefusal{http.StatusConflict, domain + " is already in use in env " + s.Env + ", by " + cmp.Or(other, "another app or the environment itself")}
	}
	validation := ""
	switch {
	case slices.ContainsFunc(seen.CNames, func(c string) bool { return strings.EqualFold(strings.TrimSuffix(c, "."), fqdn) }):
		validation = "CNAME"
	case len(seen.CNames) == 0 && slices.Contains(seen.Addresses, address):
		validation = "HTTP"
	}
	verified := seen.Verified || strings.EqualFold(seen.Verification, "Passed")
	if validation != "" && verified {
		return validation, certResult{}, nil
	}
	point := certRecord{Type: "CNAME", Name: domain, Value: fqdn}
	if root, err := publicsuffix.EffectiveTLDPlusOne(domain); validation == "HTTP" || err == nil && root == domain {
		point = certRecord{Type: "A", Name: domain, Value: address}
	}
	missing := certResult{State: certRecords, Records: []certRecord{point, {Type: "TXT", Name: "asuid." + domain, Value: verification}}}
	if validation == "" {
		missing.Reason = domain + " does not point at app " + app
	} else {
		missing.Reason = cmp.Or(seen.Failure.Message, "Azure does not see the TXT record")
	}
	return "", missing, nil
}

func (s *Server) undoCert(ctx context.Context, caller Caller, app, domain, certPath, cause string) error {
	msg := "Azure made no certificate for " + domain + ": " + cause
	var a certApp
	err := s.ARM.Get(ctx, appPath(app), appsAPI, &a)
	if err == nil {
		var done bool
		if done, err = s.patchDomains(ctx, app, withoutHost(domain, a.domains())); err == nil && !done {
			err = errors.New("Azure has not finished taking the domain off app " + app)
		}
	}
	if err == nil {
		err = s.dropManagedCert(ctx, certPath)
	}
	if err != nil {
		return fmt.Errorf("%s; and what was made for it is not all removed (%v): run the command again", msg, err)
	}
	s.audit("certs.add", caller, app, "domain", domain, "step", "undone", "reason", cause)
	return errors.New(msg + "; the domain is taken off app " + app + " again")
}

func (s *Server) removeCert(ctx context.Context, caller Caller, app, domain string) (certResult, error) {
	pending := certResult{State: certPending}
	if err := s.refuseIfProtected(ctx, "remove a domain from", app); err != nil {
		return certResult{}, err
	}
	var a certApp
	gone := s.ARM.Get(ctx, appPath(app), appsAPI, &a)
	environment := a.environmentPath()
	if errors.Is(gone, arm.ErrNotFound) {
		name, err := s.environmentName(ctx)
		if err != nil {
			return certResult{}, fmt.Errorf("app %s is gone, and its environment is not known: %v", app, err)
		}
		environment = environmentPath(name)
	} else if gone != nil {
		return certResult{}, gone
	}
	certPath := managedCertPath(environment, domain)
	cert, err := s.managedCert(ctx, certPath)
	if err != nil {
		return certResult{}, err
	}
	made := cert.madeFor(app)
	host, onApp := a.binding(domain)
	if caller.Apps != nil && !made && !onApp {
		return certResult{}, s.domainRefusal(caller, domain)
	}
	if gone != nil && !made {
		return certResult{}, gone
	}
	switch {
	case host.CertificateID != "" && !host.added():
		return certResult{}, &certRefusal{http.StatusConflict, domain + " is bound to app " + app + " with a certificate that shipelle did not make, so shipelle does not remove it"}
	case !host.added() && !made && onApp:
		return certResult{}, &certRefusal{http.StatusConflict, domain + " is on app " + app + " without a certificate of shipelle: finish it with shipelle certs add " + domain + " -a " + app + ", and then remove it"}
	case !host.added() && !made:
		return certResult{}, &certRefusal{http.StatusConflict, "app " + app + " has no domain " + domain}
	case a.changing():
		return pending, nil
	}
	if onApp {
		s.audit("certs.remove", caller, app, "domain", domain, "step", "binding")
		if done, err := s.patchDomains(ctx, app, withoutHost(domain, a.domains())); err != nil || !done {
			return pending, err
		}
	}
	if s.Entra.configured() {
		if _, err := s.Entra.Graph.RemoveRedirect(ctx, s.Entra.ClientID, hostCallback(domain)); err != nil {
			return certResult{}, fmt.Errorf("removing the sign-in callback of %s: %w", domain, err)
		}
	}
	if made {
		if err := s.dropManagedCert(ctx, certPath); err != nil {
			return certResult{}, fmt.Errorf("removing the certificate of %s: %w", domain, err)
		}
	}
	s.audit("certs.remove", caller, app, "domain", domain, "step", "removed", "certificateId", s.ARM.Scope.ID()+certPath)
	return certResult{State: certRemoved}, nil
}

func (s *Server) dropAppCerts(ctx context.Context, app string, existing deployedApp) []string {
	var problems []string
	for _, d := range existing.customDomains() {
		if d.CertificateID != "" && !d.added() {
			continue
		}
		path := managedCertPath(environmentPath(existing.environment()), d.Name)
		cert, err := s.managedCert(ctx, path)
		if err == nil && !cert.madeFor(app) {
			continue
		}
		for i := 0; err == nil && i < authConfigTries; i++ {
			if err = s.dropManagedCert(ctx, path); err == nil {
				break
			}
			var refused *arm.StatusError
			if i+1 < authConfigTries && errors.As(err, &refused) {
				err = pause(ctx, s.waiting().provisionPoll)
			}
		}
		if err != nil {
			problems = append(problems, "its certificate for "+d.Name+" is not removed ("+err.Error()+"): run shipelle certs remove "+d.Name+" -a "+app)
		}
	}
	return problems
}
