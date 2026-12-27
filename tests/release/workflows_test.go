package release

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"
)

const workflows = "../../.github/workflows"

func changeTriggers(source []byte) ([]string, error) {
	var file struct {
		On yaml.Node `yaml:"on"`
	}
	if err := yaml.Unmarshal(source, &file); err != nil {
		return nil, err
	}
	events := map[string]map[string]any{}
	switch file.On.Kind {
	case yaml.ScalarNode:
		events[file.On.Value] = nil
	case yaml.SequenceNode:
		for _, event := range file.On.Content {
			events[event.Value] = nil
		}
	default:
		var held map[string]yaml.Node
		if err := file.On.Decode(&held); err != nil {
			return nil, err
		}
		for event, node := range held {
			var filters map[string]any
			if event == "push" {
				if err := node.Decode(&filters); err != nil {
					return nil, err
				}
			}
			events[event] = filters
		}
	}
	var found []string
	for event, filters := range events {
		has := func(name string) bool {
			_, ok := filters[name]
			return ok
		}
		tagsAlone := (has("tags") || has("tags-ignore")) && !has("branches") && !has("branches-ignore")
		if strings.HasPrefix(event, "pull_request") || event == "push" && !tagsAlone {
			found = append(found, event)
		}
	}
	slices.Sort(found)
	return found, nil
}

func TestNoWorkflowRunsForAChange(t *testing.T) {
	entries, err := os.ReadDir(workflows)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if ext := filepath.Ext(entry.Name()); ext != ".yml" && ext != ".yaml" {
			continue
		}
		b, err := os.ReadFile(filepath.Join(workflows, entry.Name()))
		if err != nil {
			t.Fatal(err)
		}
		found, err := changeTriggers(b)
		if err != nil {
			t.Errorf(".github/workflows/%s: %v", entry.Name(), err)
		}
		if len(found) > 0 {
			t.Errorf(".github/workflows/%s runs for a change, on %s", entry.Name(), strings.Join(found, " and "))
		}
	}
}

func TestChangeTriggersAreFoundInEachForm(t *testing.T) {
	for source, want := range map[string]string{
		"on: push":                                           "push",
		"on: [push, workflow_dispatch]":                      "push",
		"on:\n  - pull_request\n  - push":                    "pull_request push",
		"on:\n  push:":                                       "push",
		"\"on\":\n  push:\n    branches: [main]":             "push",
		"on: {push: {branches-ignore: [main]}}":              "push",
		"on:\n  push:\n    paths: ['**.go']":                 "push",
		"on:\n  push:\n    branches: [main]\n    tags: [v*]": "push",
		"on:\n  pull_request:\n    branches: [main]":         "pull_request",
		"on:\n  pull_request_target:":                        "pull_request_target",
		"on:\n  push:\n    tags: ['v*']":                     "",
		"on:\n  push:\n    tags-ignore: ['v0*']":             "",
		"on: workflow_dispatch":                              "",
		"on:\n  schedule:\n    - cron: '0 0 * * *'":          "",
	} {
		found, err := changeTriggers([]byte(source))
		if err != nil {
			t.Errorf("%q: %v", source, err)
		}
		if got := strings.Join(found, " "); got != want {
			t.Errorf("%q runs for a change on %q, want %q", source, got, want)
		}
	}
}

func TestReadmeSaysHowAChangeIsTested(t *testing.T) {
	b, err := os.ReadFile("../../README.md")
	if err != nil {
		t.Fatal(err)
	}
	_, section, found := strings.Cut(string(b), "\n## Test a change\n")
	if !found {
		t.Fatal("README.md has no section Test a change")
	}
	section, _, _ = strings.Cut(section, "\n## ")
	for _, want := range []string{"gofmt -l .", "go vet ./...", "go test ./...", "bash tests/e2e/run.sh"} {
		if !strings.Contains(section, want) {
			t.Errorf("the section Test a change of README.md lacks %q", want)
		}
	}
	docs, err := filepath.Glob("../../docs/*.md")
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range append(docs, "../../README.md") {
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(b), "ci.yml") {
			t.Errorf("%s names ci.yml", path)
		}
	}
}
