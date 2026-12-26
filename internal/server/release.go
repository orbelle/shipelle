package server

import (
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"strings"
)

var releaseTag = regexp.MustCompile(`^v[0-9]+\.[0-9]+\.[0-9]+$`)

type serverApp struct {
	Identity struct {
		UserAssignedIdentities map[string]struct {
			ClientID string `json:"clientId"`
		} `json:"userAssignedIdentities"`
	} `json:"identity"`
	Properties struct {
		Configuration struct {
			Registries []struct {
				Server   string `json:"server"`
				Identity string `json:"identity"`
			} `json:"registries"`
		} `json:"configuration"`
		Template struct {
			Containers []map[string]any `json:"containers"`
		} `json:"template"`
	} `json:"properties"`
}

func (a serverApp) pullClient(host string) (server, clientID string, ok bool) {
	for _, r := range a.Properties.Configuration.Registries {
		if !sameRegistry(r.Server, host) || r.Identity == "" {
			continue
		}
		for id, ui := range a.Identity.UserAssignedIdentities {
			if strings.EqualFold(id, r.Identity) && ui.ClientID != "" {
				return r.Server, ui.ClientID, true
			}
		}
	}
	return "", "", false
}

func (s *Server) release(w http.ResponseWriter, r *http.Request, caller Caller) {
	var body struct {
		Tag string `json:"tag"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	_ = json.NewDecoder(r.Body).Decode(&body)
	if !releaseTag.MatchString(body.Tag) {
		fail(w, http.StatusBadRequest, "release needs {\"tag\": \"vX.Y.Z\"}")
		return
	}
	if s.Self == "" {
		fail(w, http.StatusConflict, "this shipelle server does not know its own app (CONTAINER_APP_NAME is unset), so it cannot release itself")
		return
	}
	var app serverApp
	if err := s.ARM.Get(r.Context(), appPath(s.Self), appsAPI, &app); err != nil {
		s.armFail(w, "app.release", s.Self, caller, err)
		return
	}
	containers := app.Properties.Template.Containers
	if len(containers) == 0 {
		fail(w, http.StatusBadGateway, "app "+s.Self+" has no containers")
		return
	}
	from, _ := containers[0]["image"].(string)
	host, repo, to, ok := serverImage(from, body.Tag)
	if !ok {
		fail(w, http.StatusBadGateway, "app "+s.Self+" runs an image with no registry shipelle can release from: '"+from+"'")
		return
	}
	server, clientID, ok := app.pullClient(host)
	if !ok {
		s.Log.Error("app.release refused", "caller", caller.Name, "app", s.Self, "to", to, "error", "no pull identity for "+host)
		fail(w, http.StatusBadGateway, "app "+s.Self+" names no pull identity for registry "+host+", so the shipelle server cannot tell whether "+to+" is there; nothing released")
		return
	}
	digest, err := s.Images.Digest(r.Context(), server, clientID, repo, body.Tag)
	if err != nil {
		s.Log.Error("app.release refused", "caller", caller.Name, "app", s.Self, "to", to, "error", err.Error())
		if errors.Is(err, errImageAbsent) {
			fail(w, http.StatusConflict, "image "+to+" is not in the registry: its tag build has not pushed it; nothing released")
			return
		}
		if errors.Is(err, errNoDigest) {
			fail(w, http.StatusBadGateway, "image "+to+" cannot be pinned: "+err.Error()+"; nothing released")
			return
		}
		fail(w, http.StatusBadGateway, "could not tell whether image "+to+" is in the registry ("+err.Error()+"); nothing released")
		return
	}
	to += "@" + digest
	containers[0]["image"] = to
	patch := map[string]any{"properties": map[string]any{"template": map[string]any{"containers": containers}}}
	status, err := s.ARM.Do(r.Context(), http.MethodPatch, appPath(s.Self), appsAPI, patch, nil)
	if err != nil {
		s.armFail(w, "app.release", s.Self, caller, err)
		return
	}
	s.audit("app.release", caller, s.Self, "from", from, "to", to)
	writeJSON(w, http.StatusOK, map[string]any{"app": s.Self, "tag": body.Tag, "from": from, "to": to, "state": state(status)})
}
