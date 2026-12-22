package cli

import (
	"regexp"
	"strings"
	"testing"
)

func TestPipelineExamples(t *testing.T) {
	block := regexp.MustCompile("(?s)```yaml\n(.*?)```")
	for name, text := range map[string]string{"shipelle help deploy": topicText("deploy")} {
		var ado, gha string
		for _, m := range block.FindAllStringSubmatch(text, -1) {
			switch {
			case strings.Contains(m[1], "azure-pipelines.yml"):
				ado = m[1]
			case strings.Contains(m[1], ".github/workflows/"):
				gha = m[1]
			}
		}
		for host, y := range map[string]string{"Azure DevOps": ado, "GitHub Actions": gha} {
			if y == "" {
				t.Errorf("%s has no %s example", name, host)
				continue
			}
			for _, want := range []string{"SHIPELLE_API_TOKEN", "shipelle auth docker", "docker push exampleregistry.azurecr.io/apps/hello:", "shipelle deploy --image hello:", "shipelle status hello", "download/install.sh"} {
				if !strings.Contains(y, want) {
					t.Errorf("%s %s example lacks %q", name, host, want)
				}
			}
			for _, banned := range []string{"az ", "terraform", "gh ", "git push", "AzureCLI", "shipelle login"} {
				if strings.Contains(strings.ToLower(y), strings.ToLower(banned)) {
					t.Errorf("%s %s example uses %q", name, host, banned)
				}
			}
		}
	}
}
