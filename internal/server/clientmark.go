package server

import (
	"net/http"
	"strings"
)

const ClientHeader = "X-Shipelle-Client"

func installCommand(server string) string {
	return "curl -fsSL " + server + "/download/" + installFile + " | bash -s -- --from " + server
}

func needsMark(r *http.Request) bool {
	if r.URL.Path != "/v1" && !strings.HasPrefix(r.URL.Path, "/v1/") {
		return false
	}
	return r.Method != http.MethodGet || r.URL.Path != "/v1/data/attachments"
}

func (s *Server) onlyShipelle(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if needsMark(r) && r.Header.Get(ClientHeader) == "" {
			s.Log.Warn("denied", "caller", "unknown", "method", r.Method, "path", r.URL.Path, "status", http.StatusForbidden, "reason", "the client does not say that it is shipelle: no "+ClientHeader)
			fail(w, http.StatusForbidden, "this server takes calls only from shipelle: run shipelle update if your shipelle is too old to say what it is, or install shipelle with "+installCommand(s.PublicURL))
			return
		}
		next.ServeHTTP(w, r)
	})
}
