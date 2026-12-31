package server

import (
	"bytes"
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/orbelle/shipelle/internal/auth"
)

const (
	maxProxyBody   = 4 << 20
	maxProxyAnswer = 16 << 20
	HeaderAsApp    = "X-Shipelle-As-Principal"
	HeaderPerson   = "X-Shipelle-Person"
)

var proxiedHeaders = []string{"Accept", "Content-Type"}

type ServiceTokens func(scope string) auth.TokenSource

func (s *Server) proxy(w http.ResponseWriter, r *http.Request, caller Caller) {
	name, app := r.PathValue("service"), r.PathValue("app")
	if caller.TokenApp != "" || caller.Name == "" {
		fail(w, http.StatusForbidden, "a proxied call is made by a person: shipelle login")
		return
	}
	if err := s.attachedWithinLimit(r.Context(), caller, name, "", app); err != nil {
		s.dataFail(w, "proxy", app, caller, err)
		return
	}
	svc, err := s.service(r.Context(), name)
	if err != nil {
		s.dataFail(w, "proxy", app, caller, err)
		return
	}
	if app == svc.Name {
		fail(w, http.StatusBadRequest, "app "+app+" is "+svc.label()+" itself")
		return
	}
	a, ok := s.managedApp(w, r, caller, "proxy", "proxy a call as", app)
	if !ok {
		return
	}
	if a.Identity.PrincipalID == "" {
		fail(w, http.StatusConflict, "app "+app+" has no managed identity of its own yet: run shipelle deploy for it once, then proxy")
		return
	}
	if svc.Audience == "" {
		s.dataFail(w, "proxy", app, caller, s.noAudience(svc.label()))
		return
	}
	if s.ServiceTokens == nil {
		fail(w, http.StatusServiceUnavailable, "the service proxy is not configured on this shipelle server")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxProxyBody)
	body, err := io.ReadAll(r.Body)
	if err != nil {
		fail(w, http.StatusRequestEntityTooLarge, "a proxied request body is at most 4 MiB")
		return
	}
	rest := strings.TrimPrefix(r.URL.EscapedPath(), "/v1/proxy/"+name+"/"+app)
	if !strings.HasPrefix(rest, "/") {
		rest = "/" + rest
	}
	target := svc.URL + rest
	if r.URL.RawQuery != "" {
		target += "?" + r.URL.RawQuery
	}
	log := []any{"person", caller.Name, "oid", caller.OID, "env", s.Env, "service", svc.Name, "app", app, "principalId", a.Identity.PrincipalID, "method", r.Method, "path", rest}
	tok, err := s.ServiceTokens(svc.Audience + "/.default").Token(r.Context())
	if err != nil {
		s.Log.Warn("proxy", append(log, "status", http.StatusBadGateway, "reason", "no token for the service: "+err.Error())...)
		fail(w, http.StatusBadGateway, "the shipelle server could not get its token for "+svc.label()+": "+err.Error())
		return
	}
	req, err := http.NewRequestWithContext(r.Context(), r.Method, target, bytes.NewReader(body))
	if err != nil {
		fail(w, http.StatusBadRequest, err.Error())
		return
	}
	for _, h := range proxiedHeaders {
		if v := r.Header.Get(h); v != "" {
			req.Header.Set(h, v)
		}
	}
	req.Header.Set("Authorization", "Bearer "+tok)
	req.Header.Set(HeaderAsApp, a.Identity.PrincipalID)
	req.Header.Set(HeaderPerson, caller.Name)
	resp, err := s.Data.clientFor(caller).Do(req)
	if err != nil {
		s.Log.Warn("proxy", append(log, "status", http.StatusBadGateway, "reason", "unreachable")...)
		fail(w, http.StatusBadGateway, svc.label()+" cannot be reached: "+err.Error())
		return
	}
	defer resp.Body.Close()
	answer, err := io.ReadAll(io.LimitReader(resp.Body, maxProxyAnswer+1))
	if err == nil && len(answer) > maxProxyAnswer {
		err = errors.New("the answer is over 16 MiB")
	}
	if err != nil {
		s.Log.Warn("proxy", append(log, "status", http.StatusBadGateway, "reason", err.Error())...)
		fail(w, http.StatusBadGateway, svc.label()+": "+err.Error())
		return
	}
	s.Log.Info("proxy", append(log, "status", resp.StatusCode)...)
	if ct := resp.Header.Get("Content-Type"); ct != "" {
		w.Header().Set("Content-Type", ct)
	}
	w.WriteHeader(resp.StatusCode)
	_, _ = w.Write(answer)
}
