package server

import "github.com/orbelle/shipelle/internal/appconfig"

func extraPorts(ports []appconfig.Port) []any {
	out := make([]any, 0, len(ports))
	for _, p := range ports {
		out = append(out, map[string]any{"external": false, "targetPort": p.Port, "exposedPort": p.Port})
	}
	return out
}
