package server

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"time"

	"github.com/orbelle/shipelle/internal/auth"
)

type LoginCheck struct {
	HTTP *http.Client
}

type loginFailure struct {
	status int
	step   string
	reason string
}

func (s *Server) checkLogin(w http.ResponseWriter, r *http.Request, caller Caller) {
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	res, f := s.runLoginCheck(ctx)
	if f != nil {
		s.Log.Warn("check.login", "caller", caller.Name, "oid", caller.OID, "env", s.Env, "ok", false, "step", f.step, "reason", f.reason)
		writeJSON(w, f.status, map[string]any{"ok": false, "step": f.step, "error": f.step + ": " + f.reason})
		return
	}
	s.Log.Info("check.login", "caller", caller.Name, "oid", caller.OID, "env", s.Env, "ok", true, "issuer", s.SignIn.Issuer, "dashboard", res["dashboard"])
	writeJSON(w, http.StatusOK, res)
}

func (lc LoginCheck) client() *http.Client {
	if lc.HTTP != nil {
		return lc.HTTP
	}
	return http.DefaultClient
}

func (s *Server) runLoginCheck(ctx context.Context) (map[string]any, *loginFailure) {
	hc := s.Login.client()
	if s.SignIn.Issuer == "" || s.SignIn.ClientID == "" {
		return nil, &loginFailure{http.StatusConflict, "config", ErrNoClerk.Error()}
	}
	ends, err := auth.Discover(ctx, hc, s.SignIn.Issuer)
	if err != nil {
		return nil, &loginFailure{http.StatusBadGateway, "discovery", err.Error()}
	}
	if ends.Device == "" || ends.UserInfo == "" || ends.Revocation == "" {
		return nil, &loginFailure{http.StatusBadGateway, "discovery", "the metadata lacks the device, userinfo or revocation endpoint"}
	}
	keys := &keySet{url: ends.JWKS, http: hc, minRefresh: time.Minute}
	if err := keys.fetch(ctx); err != nil {
		return nil, &loginFailure{http.StatusBadGateway, "keys", err.Error()}
	}
	if len(keys.keys) == 0 {
		return nil, &loginFailure{http.StatusBadGateway, "keys", "the JWKS holds no RSA signing key"}
	}
	if reason := probeUserInfo(ctx, hc, ends.UserInfo); reason != "" {
		return nil, &loginFailure{http.StatusBadGateway, "userinfo", reason}
	}
	var dev struct {
		DeviceCode string `json:"device_code"`
		UserCode   string `json:"user_code"`
	}
	if err := auth.PostForm(ctx, hc, ends.Device, url.Values{"client_id": {s.SignIn.ClientID}, "scope": {auth.Scopes}}, &dev); err != nil {
		return nil, &loginFailure{http.StatusBadGateway, "device", fmt.Sprintf("the CLI client %s cannot start a device sign-in: %v", s.SignIn.ClientID, err)}
	}
	if dev.DeviceCode == "" || dev.UserCode == "" {
		return nil, &loginFailure{http.StatusBadGateway, "device", "Clerk returned no device code"}
	}
	dashboard := "off"
	if s.UI.Clerk != nil {
		if err := s.UI.Clerk.CheckClient(ctx); err != nil {
			return nil, &loginFailure{http.StatusBadGateway, "dashboard", fmt.Sprintf("Clerk refused the dashboard client %s: %v", s.UI.Clerk.ClientID, err)}
		}
		dashboard = "client " + s.UI.Clerk.ClientID + " accepted"
	}
	return map[string]any{"ok": true, "issuer": s.SignIn.Issuer, "client": s.SignIn.ClientID, "keys": len(keys.keys), "dashboard": dashboard}, nil
}

func probeUserInfo(ctx context.Context, hc *http.Client, endpoint string) string {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return err.Error()
	}
	resp, err := hc.Do(req)
	if err != nil {
		return err.Error()
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64*1024))
	if resp.StatusCode != http.StatusUnauthorized && resp.StatusCode != http.StatusForbidden {
		return fmt.Sprintf("userinfo without a token answered %s, not 401", resp.Status)
	}
	return ""
}
