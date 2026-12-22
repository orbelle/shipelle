package cli

import (
	"go/ast"
	"go/parser"
	gotoken "go/token"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func cliPackages(t *testing.T) map[string]string {
	t.Helper()
	out, err := exec.Command("go", "list", "-deps", "-f", "{{.ImportPath}} {{.Dir}}", "github.com/orbelle/shipelle/cmd/shipelle").Output()
	if err != nil {
		t.Fatalf("go list: %v", err)
	}
	pkgs := map[string]string{}
	for _, l := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		if path, dir, ok := strings.Cut(l, " "); ok {
			pkgs[path] = dir
		}
	}
	if _, ok := pkgs["github.com/orbelle/shipelle/internal/cli"]; !ok {
		t.Fatalf("go list did not list the CLI's packages: %s", out)
	}
	return pkgs
}

func TestCLIHasNoAzureCredential(t *testing.T) {
	for p := range cliPackages(t) {
		if strings.HasPrefix(p, "github.com/Azure/azure-sdk-for-go/") || strings.HasPrefix(p, "github.com/AzureAD/") {
			t.Errorf("the dev CLI depends on %s: it signs in through Clerk only", p)
		}
	}
}

func TestCLINeverRunsAz(t *testing.T) {
	for p, dir := range cliPackages(t) {
		if !strings.HasPrefix(p, "github.com/orbelle/shipelle/") {
			continue
		}
		files, _ := filepath.Glob(filepath.Join(dir, "*.go"))
		for _, f := range files {
			if strings.HasSuffix(f, "_test.go") {
				continue
			}
			parsed, err := parser.ParseFile(gotoken.NewFileSet(), f, nil, 0)
			if err != nil {
				t.Fatal(err)
			}
			ast.Inspect(parsed, func(n ast.Node) bool {
				lit, ok := n.(*ast.BasicLit)
				if !ok || lit.Kind != gotoken.STRING {
					return true
				}
				if s, _ := strconv.Unquote(lit.Value); s == "az" || s == "az.exe" || strings.HasPrefix(s, "az ") {
					t.Errorf("%s names the az command: %s", f, lit.Value)
				}
				return true
			})
		}
	}
}
