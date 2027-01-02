package cli

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestStatusAndAppsPrintTheTagAndDigest(t *testing.T) {
	f := newFakeReadServer(t)
	for fields, want := range map[string][2]any{
		`"image":"reg/web:v1","tag":"v1"`:                                  {"v1", nil},
		`"image":"reg/web:v1@sha256:abc","tag":"v1","digest":"sha256:abc"`: {"v1", "sha256:abc"},
		`"image":"reg/web@sha256:abc","digest":"sha256:abc"`:               {nil, "sha256:abc"},
		`"image":""`: {nil, nil},
	} {
		check := func(from, out string, got map[string]any) {
			t.Helper()
			if !strings.Contains(fields, `"image":"`+got["image"].(string)+`"`) || got["tag"] != want[0] || got["digest"] != want[1] {
				t.Errorf("%s with %s: %s", from, fields, out)
			}
		}
		f.apps = `{"env":"dev","apps":[{"name":"web",` + fields + `}],"sandboxes":[{"name":"box","id":"box-1",` + fields + `}]}`
		f.statuses["web"] = `{"env":"dev","app":{"name":"web",` + fields + `}}`
		f.statuses["box"] = `{"env":"dev","app":{"name":"box","type":"sandbox",` + fields + `,"sandbox":{"id":"box-1"}}}`
		_, out, _ := runRead(f.deps(), "apps", "--json")
		var list []map[string]any
		if err := json.Unmarshal([]byte(out), &list); err != nil || len(list) != 2 {
			t.Fatalf("%v %s", err, out)
		}
		for _, row := range list {
			if _, has := row["image"]; !has {
				row["image"] = ""
			}
			check("apps", out, row)
		}
		for _, app := range []string{"web", "box"} {
			_, out, _ := runRead(f.deps(), "status", app, "--json")
			var got map[string]any
			if err := json.Unmarshal([]byte(out), &got); err != nil {
				t.Fatalf("%v %s", err, out)
			}
			check("status "+app, out, got)
		}
	}
}

func TestHelpNamesTheTagAndDigestFields(t *testing.T) {
	for _, name := range []string{"status", "apps"} {
		for _, c := range commands() {
			if c.name == name && !strings.Contains(c.summary, "with --json also the tag and digest of") {
				t.Errorf("the help of shipelle %s: %s", name, c.summary)
			}
		}
	}
	if text := topicText("apps"); !strings.Contains(text, "as fields of their own, `tag` and `digest`") {
		t.Error("shipelle help apps does not name the fields")
	}
}
