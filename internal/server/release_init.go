package server

const releaseContainer = "release"

func releaseInit(app map[string]any, cmd []any) map[string]any {
	init := map[string]any{"name": releaseContainer, "image": app["image"], "command": cmd}
	for _, k := range []string{"resources", "env", "volumeMounts"} {
		if v, ok := app[k]; ok && v != nil {
			init[k] = v
		}
	}
	return init
}

func releaseInits(cmd []string, containers []map[string]any) []any {
	if len(cmd) == 0 || len(containers) == 0 {
		return []any{}
	}
	argv := make([]any, len(cmd))
	for i, a := range cmd {
		argv[i] = a
	}
	return []any{releaseInit(containers[0], argv)}
}

func followApp(inits []map[string]any, containers []map[string]any) []any {
	out := make([]any, 0, len(inits))
	for _, c := range inits {
		cmd, _ := c["command"].([]any)
		if c["name"] != releaseContainer || len(containers) == 0 || len(cmd) == 0 {
			out = append(out, c)
			continue
		}
		out = append(out, releaseInit(containers[0], cmd))
	}
	return out
}

func withInits(template map[string]any, inits []map[string]any, containers []map[string]any) {
	if len(inits) > 0 {
		template["initContainers"] = followApp(inits, containers)
	}
}
