package cli

import (
	"strings"
	"testing"
)

func TestHelpNamesNoBuiltInEnvironment(t *testing.T) {
	texts := map[string]string{}
	for _, args := range [][]string{{"help"}, {"help", "--json"}, {"--skill"}} {
		code, out, errOut := runCmd(deps{}, args...)
		if code != 0 {
			t.Fatalf("%v: %d %s", args, code, errOut)
		}
		texts[strings.Join(args, " ")] = out
	}
	for _, tp := range topics {
		code, out, _ := runCmd(deps{}, "help", tp.name)
		if code != 0 || strings.TrimSpace(topicText(tp.name)) == "" {
			t.Fatalf("help %s: %d", tp.name, code)
		}
		texts["help "+tp.name] = out
	}
	for _, want := range []string{"shipelle env add <url>", "shipelle env list", "shipelle env use <name>", "shipelle env remove <name>", "SHIPELLE_ENV"} {
		if !strings.Contains(texts["help auth"], want) {
			t.Errorf("shipelle help auth lacks %q", want)
		}
	}
	if !strings.Contains(texts["help deploy"], "[env.dev") {
		t.Error("shipelle help deploy does not explain [env.<name>]")
	}
}
