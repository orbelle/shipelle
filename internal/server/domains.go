package server

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"

	"github.com/orbelle/shipelle/internal/appconfig"
	"github.com/orbelle/shipelle/internal/arm"
	"github.com/orbelle/shipelle/internal/secretname"
)

const sniEnabled = "SniEnabled"

type Domains struct {
	CertificateID string
	Domain        string
}

type customDomain struct {
	Name          string `json:"name"`
	BindingType   string `json:"bindingType,omitempty"`
	CertificateID string `json:"certificateId,omitempty"`
}

type appDomain struct {
	domain, certID string
}

func (a appDomain) on() bool {
	return a.certID != ""
}

func (a appDomain) host(app string) string {
	return app + "." + a.domain
}

func (s *Server) appDomain(ctx context.Context) (appDomain, error) {
	id := strings.TrimSpace(s.Domains.CertificateID)
	if id == "" {
		return appDomain{}, nil
	}
	if d := strings.ToLower(strings.Trim(strings.TrimSpace(s.Domains.Domain), ".")); d != "" {
		return appDomain{d, id}, nil
	}
	scope := s.ARM.Scope.ID()
	if !strings.HasPrefix(strings.ToLower(id), strings.ToLower(scope)+"/") {
		return appDomain{}, fmt.Errorf("the wildcard certificate %s is not in the environment's resource group %s", id, scope)
	}
	var cert struct {
		Properties struct {
			SubjectName             string   `json:"subjectName"`
			SubjectAlternativeNames []string `json:"subjectAlternativeNames"`
		} `json:"properties"`
	}
	if err := s.ARM.Get(ctx, id[len(scope):], appsAPI, &cert); err != nil {
		if errors.Is(err, arm.ErrNotFound) {
			return appDomain{}, fmt.Errorf("the wildcard certificate %s (SHIPELLE_WILDCARD_CERTIFICATE_ID) does not exist", id)
		}
		return appDomain{}, fmt.Errorf("reading the wildcard certificate %s: %w", id, err)
	}
	names := append([]string{cert.Properties.SubjectName}, cert.Properties.SubjectAlternativeNames...)
	for _, n := range names {
		n = strings.ToLower(strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(n), "CN=")))
		if d, ok := strings.CutPrefix(n, "*."); ok && d != "" {
			return appDomain{d, id}, nil
		}
	}
	return appDomain{}, fmt.Errorf("the certificate %s is not a wildcard certificate (subject %q)", id, cert.Properties.SubjectName)
}

func boundDomains(host, certID string, existing []customDomain) []customDomain {
	out := []customDomain{{Name: host, BindingType: sniEnabled, CertificateID: certID}}
	return append(out, withoutHost(host, existing)...)
}

func withoutHost(host string, existing []customDomain) []customDomain {
	out := []customDomain{}
	for _, d := range existing {
		if !strings.EqualFold(d.Name, host) {
			out = append(out, d)
		}
	}
	return out
}

func isBound(host, certID string, existing []customDomain) bool {
	for _, d := range existing {
		if strings.EqualFold(d.Name, host) {
			return d.CertificateID == certID && strings.EqualFold(d.BindingType, sniEnabled)
		}
	}
	return false
}

const (
	callbackRegistered     = "registered"
	callbackPresent        = "present"
	callbackNoRegistration = "no registration"
)

func (s *Server) syncCallback(ctx context.Context, app, envID string, ad appDomain, hosts []string) (string, error) {
	if !s.Entra.configured() {
		return callbackNoRegistration, nil
	}
	changed, err := s.setCallback(ctx, app, envID, ad, hosts)
	if err != nil {
		return "", err
	}
	if changed {
		return callbackRegistered, nil
	}
	return callbackPresent, nil
}

func (s *Server) syncDomains(w http.ResponseWriter, r *http.Request, caller Caller) {
	ad, err := s.appDomain(r.Context())
	if err != nil {
		s.Log.Error("domains.sync", "caller", caller.Name, "error", err.Error())
		fail(w, http.StatusBadGateway, err.Error())
		return
	}
	if !ad.on() {
		fail(w, http.StatusConflict, "this shipelle server has no wildcard certificate (SHIPELLE_WILDCARD_CERTIFICATE_ID), so apps get no <app>.<domain> name")
		return
	}
	type listed struct {
		Name       string            `json:"name"`
		Tags       map[string]string `json:"tags"`
		Properties struct {
			EnvironmentID        string `json:"environmentId"`
			ManagedEnvironmentID string `json:"managedEnvironmentId"`
			Configuration        struct {
				Ingress *struct {
					External      bool           `json:"external"`
					CustomDomains []customDomain `json:"customDomains"`
				} `json:"ingress"`
			} `json:"configuration"`
		} `json:"properties"`
	}
	var found []listed
	err = s.ARM.List(r.Context(), "/providers/Microsoft.App/containerApps", appsAPI, func(raw json.RawMessage) error {
		var a listed
		if err := json.Unmarshal(raw, &a); err != nil {
			return err
		}
		found = append(found, a)
		return nil
	})
	if err != nil {
		s.armFail(w, "domains.sync", "", caller, err)
		return
	}
	sort.Slice(found, func(i, j int) bool { return found[i].Name < found[j].Name })
	results := []map[string]string{}
	failed, bound, callbacks := 0, []string{}, []string{}
	for _, a := range found {
		if a.Tags["ManagedBy"] != DeployedBy || a.Name == s.Self || secretname.CheckApp(a.Name) != nil {
			continue
		}
		host := ad.host(a.Name)
		in := a.Properties.Configuration.Ingress
		if in == nil || !in.External {
			results = append(results, map[string]string{"app": a.Name, "state": "skipped", "reason": "internal"})
			continue
		}
		res := map[string]string{"app": a.Name, "state": "unchanged", "host": host}
		if !isBound(host, ad.certID, in.CustomDomains) {
			patch := map[string]any{"properties": map[string]any{"configuration": map[string]any{"ingress": map[string]any{"customDomains": boundDomains(host, ad.certID, in.CustomDomains)}}}}
			if _, err := s.ARM.Do(r.Context(), http.MethodPatch, appPath(a.Name), appsAPI, patch, nil); err != nil {
				failed++
				s.Log.Error("domains.sync", "caller", caller.Name, "app", a.Name, "error", err.Error())
				results = append(results, map[string]string{"app": a.Name, "state": "failed", "host": host, "error": err.Error()})
				continue
			}
			bound = append(bound, a.Name)
			res["state"] = "bound"
		}
		if a.Tags[accessTag] == appconfig.Private {
			cb, err := s.syncCallback(r.Context(), a.Name, cmp.Or(a.Properties.EnvironmentID, a.Properties.ManagedEnvironmentID), ad, addedHosts(in.CustomDomains))
			if err != nil {
				failed++
				s.Log.Error("domains.sync", "caller", caller.Name, "app", a.Name, "error", err.Error())
				results = append(results, map[string]string{"app": a.Name, "state": "failed", "host": host, "error": "registering the sign-in callback: " + err.Error()})
				continue
			}
			if cb == callbackRegistered {
				callbacks = append(callbacks, a.Name)
			}
			res["callback"] = cb
		}
		results = append(results, res)
	}
	s.audit("domains.sync", caller, "", "domain", ad.domain, "certificateId", ad.certID, "bound", bound, "callbacks", callbacks, "failed", failed)
	writeJSON(w, http.StatusOK, map[string]any{"env": s.Env, "domain": ad.domain, "certificateId": ad.certID, "apps": results, "failed": failed})
}
