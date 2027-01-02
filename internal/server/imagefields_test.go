package server

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
)

func TestTheTagAndDigestOfAnImageAreFields(t *testing.T) {
	t.Parallel()
	const repo = "exampleregistry.azurecr.io/apps/web"
	for name, c := range map[string]struct {
		people, image string
		tag, digest   any
	}{
		"by tag":            {"bob@example.com=deployer", repo + ":v1.2", "v1.2", nil},
		"by tag and digest": {"bob@example.com=deployer:web", repo + ":v1.2@sha256:abc", "v1.2", "sha256:abc"},
		"by digest alone":   {"bob@example.com=deployer", repo + "@sha256:abc", nil, "sha256:abc"},
		"neither":           {"bob@example.com=deployer", "localhost:5000/apps/web", nil, nil},
	} {
		e, az := newReadAPIWith(t, func(s *Server) { s.People = people(t, c.people) })
		app := `{"name":"web","tags":{"ManagedBy":"shipelle"},"properties":{"template":{"containers":[{"image":"` + c.image + `"}]}}}`
		az.ARM[appsPath+"web"] = app
		az.ARM[strings.TrimSuffix(appsPath, "/")] = `{"value":[` + app + `]}`
		bob := e.is.person("bob@example.com")
		code, body := e.call(t, "GET", "/v1/apps/web", bob, "")
		var status struct {
			App map[string]any `json:"app"`
		}
		if err := json.Unmarshal([]byte(body), &status); err != nil || code != 200 {
			t.Fatalf("%s: %d %v %s", name, code, err, body)
		}
		code, body = e.call(t, "GET", "/v1/apps", bob, "")
		if code != 200 {
			t.Fatalf("%s: %d %s", name, code, body)
		}
		for from, got := range map[string]map[string]any{"status": status.App, "apps": rowsByName(t, body, "apps")["web"]} {
			if got["image"] != c.image || got["tag"] != c.tag || got["digest"] != c.digest {
				t.Errorf("%s, %s: image %v, tag %v, digest %v", name, from, got["image"], got["tag"], got["digest"])
			}
		}
	}
}

func TestDocsSayWhereTheTagAndDigestAre(t *testing.T) {
	t.Parallel()
	_, limits, _ := strings.Cut(settingsDoc(t), "\n### Limiting an entry to named apps\n")
	limits, _, _ = strings.Cut(limits, "\n### ")
	for _, want := range []string{"**`image` then includes the digest.**", "Scripts should read the tag from its own field, `tag`"} {
		if !strings.Contains(limits, want) {
			t.Errorf("%s does not say %q", SettingsDoc, want)
		}
	}
	spec, err := os.ReadFile("../../docs/SPEC.md")
	if err != nil {
		t.Fatal(err)
	}
	row := ""
	for _, line := range strings.Split(docSection(string(spec), "Fly.io is the reference"), "\n") {
		if strings.HasPrefix(line, "| fly image show --json ") {
			row = line
		}
	}
	for _, want := range []string{"shipelle status --json and shipelle apps --json", "tag and digest", "Callers already read the running image"} {
		if !strings.Contains(row, want) {
			t.Errorf("the list of differences does not say %q: %q", want, row)
		}
	}
}
