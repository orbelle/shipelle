package appconfig

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/BurntSushi/toml"
	"github.com/santhosh-tekuri/jsonschema/v6"
)

//go:embed app.schema.json
var Schema []byte

const File = "deploy/app.toml"

const (
	TypeContainer = "container"
	TypeSandbox   = "sandbox"

	SandboxTagPrefix = "shipelle-"
	maxContainerCPU  = 4
)

const (
	Public   = "public"
	Private  = "private"
	Internal = "internal"
)

type Scale struct {
	Min         int `json:"min"`
	Max         int `json:"max"`
	Concurrency int `json:"concurrency,omitempty"`
}

type Port struct {
	Port int    `json:"port"`
	Name string `json:"name,omitempty"`
}

type Mount struct {
	Source      string `json:"source"`
	Destination string `json:"destination"`
}

const MaxMounts = 5

var volumeName = regexp.MustCompile(`^[a-z][a-z0-9]{0,14}$`)

func CheckVolume(name string) error {
	if !volumeName.MatchString(name) {
		return fmt.Errorf("volume name %q must be lowercase letters and digits, starting with a letter, at most 15 long (no hyphen)", name)
	}
	return nil
}

type Deploy struct {
	ReleaseCommand []string `json:"release_command,omitempty"`
}

type Sandbox struct {
	SuspendAfter string `json:"suspend_after,omitempty"`
}

type Config struct {
	Type       string            `json:"type,omitempty"`
	Sandbox    *Sandbox          `json:"sandbox,omitempty"`
	Version    int               `json:"version"`
	Name       string            `json:"name"`
	Image      string            `json:"image"`
	Port       int               `json:"port,omitempty"`
	Health     string            `json:"health,omitempty"`
	CPU        float64           `json:"cpu,omitempty"`
	Memory     string            `json:"memory,omitempty"`
	Scale      *Scale            `json:"scale,omitempty"`
	Access     string            `json:"access,omitempty"`
	Ingress    string            `json:"ingress,omitempty"`
	Secrets    []string          `json:"secrets,omitempty"`
	Vars       map[string]string `json:"vars,omitempty"`
	Database   string            `json:"database,omitempty"`
	Redis      bool              `json:"redis,omitempty"`
	Publish    bool              `json:"publish,omitempty"`
	Deploy     *Deploy           `json:"deploy,omitempty"`
	Ports      []Port            `json:"ports,omitempty"`
	Mounts     []Mount           `json:"mounts,omitempty"`
	Tags       map[string]string `json:"tags,omitempty"`
	Identities []string          `json:"identities,omitempty"`
	Schedules  []Schedule        `json:"schedules,omitempty"`
}

var ReservedTags = []string{"active", "access", "health", "protected", "order"}

var containerOnly = []string{"port", "health", "scale", "access", "ingress", "database", "redis", "publish", "deploy", "ports", "mounts", "identities", "schedules"}

func (c Config) IsSandbox() bool { return c.Type == TypeSandbox }

func (c Config) SuspendAfter() time.Duration {
	if c.Sandbox == nil {
		return 0
	}
	d, _ := time.ParseDuration(c.Sandbox.SuspendAfter)
	return d
}

func checkType(merged map[string]any) Problems {
	var p Problems
	if merged["type"] == TypeSandbox {
		for _, k := range containerOnly {
			if _, named := merged[k]; named {
				p = append(p, k+": only a container app has this setting: take it out for type sandbox")
			}
		}
		return p
	}
	for _, k := range []string{"port", "health"} {
		if _, named := merged[k]; !named {
			p = append(p, k+": is missing, and a container app needs it")
		}
	}
	if _, named := merged["sandbox"]; named {
		p = append(p, "sandbox: only type sandbox has these settings: set type = \"sandbox\" or take them out")
	}
	return p
}

func (c Config) ReleaseCommand() []string {
	if c.Deploy == nil {
		return nil
	}
	return c.Deploy.ReleaseCommand
}

func (c Config) AccessType() string {
	switch {
	case c.Access != "":
		return c.Access
	case c.Ingress == "external":
		return Public
	case c.Ingress == "internal":
		return Internal
	}
	return Private
}

type Problems []string

func (p Problems) Error() string {
	return strings.Join(p, "; ")
}

var ErrNoFile = errors.New("no " + File + ": run shipelle init")

func Compile() (*jsonschema.Schema, error) {
	doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(Schema))
	if err != nil {
		return nil, err
	}
	c := jsonschema.NewCompiler()
	if err := c.AddResource("app.schema.json", doc); err != nil {
		return nil, err
	}
	return c.Compile("app.schema.json")
}

func Load(dir, env string) (Config, error) {
	cfg, err := LoadFile(filepath.Join(dir, File), env)
	if errors.Is(err, fs.ErrNotExist) {
		return Config{}, ErrNoFile
	}
	return cfg, err
}

func LoadFile(path, env string) (Config, error) {
	raw, err := ReadFile(path)
	if err != nil {
		return Config{}, err
	}
	return Parse(string(raw), env)
}

func ReadFile(path string) ([]byte, error) {
	raw, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, &NoFileError{Path: path}
	}
	return raw, err
}

type NoFileError struct{ Path string }

func (e *NoFileError) Error() string {
	return "no " + e.Path + ": run shipelle init --config " + e.Path
}

func (e *NoFileError) Unwrap() error { return fs.ErrNotExist }

func Parse(text, env string) (Config, error) {
	var doc map[string]any
	if _, err := toml.Decode(text, &doc); err != nil {
		return Config{}, Problems{fmt.Sprintf("%s: %v", File, err)}
	}
	sch, err := Compile()
	if err != nil {
		return Config{}, err
	}
	if p := validate(sch, doc); p != nil {
		return Config{}, p
	}
	merged := merge(doc, env)
	if p := validate(sch, merged); p != nil {
		return Config{}, p
	}
	if p := checkType(merged); p != nil {
		return Config{}, p
	}
	var cfg Config
	b, err := json.Marshal(merged)
	if err != nil {
		return Config{}, err
	}
	if err := json.Unmarshal(b, &cfg); err != nil {
		return Config{}, err
	}
	if !cfg.IsSandbox() && cfg.CPU > maxContainerCPU {
		return Config{}, Problems{fmt.Sprintf("cpu: %v is above %d, the most a container app has", cfg.CPU, maxContainerCPU)}
	}
	if cfg.Scale != nil && cfg.Scale.Max > 0 && cfg.Scale.Min > cfg.Scale.Max {
		return Config{}, Problems{fmt.Sprintf("scale: min %d is above max %d", cfg.Scale.Min, cfg.Scale.Max)}
	}
	seen := map[int]bool{cfg.Port: true}
	for _, p := range cfg.Ports {
		if seen[p.Port] {
			if p.Port == cfg.Port {
				return Config{}, Problems{fmt.Sprintf("ports: %d is the app's port; an extra port must differ from port", p.Port)}
			}
			return Config{}, Problems{fmt.Sprintf("ports: %d is given twice", p.Port)}
		}
		seen[p.Port] = true
	}
	for _, k := range ReservedTags {
		if _, ok := cfg.Tags[k]; ok {
			return Config{}, Problems{fmt.Sprintf("tags: %s is a tag shipelle sets itself (or the filter's sort key): name the tag otherwise", k)}
		}
	}
	for k := range cfg.Tags {
		if cfg.IsSandbox() && strings.HasPrefix(k, SandboxTagPrefix) {
			return Config{}, Problems{fmt.Sprintf("tags: %s starts with %s, which shipelle keeps for the labels it sets on a sandbox: name the tag otherwise", k, SandboxTagPrefix)}
		}
	}
	if p := checkMounts(cfg.Mounts); p != nil {
		return Config{}, p
	}
	if p := checkIdentities(cfg.Identities); p != nil {
		return Config{}, p
	}
	if p := checkSchedules(cfg.Schedules); p != nil {
		return Config{}, p
	}
	if cfg.Publish && cfg.AccessType() != Internal {
		return Config{}, Problems{"publish: a published API is internal only: set access = \"internal\""}
	}
	return cfg, nil
}

const secretsMount = "/mnt/secrets"

func checkMounts(mounts []Mount) Problems {
	sources, dests := map[string]bool{}, map[string]bool{}
	for _, m := range mounts {
		if err := CheckVolume(m.Source); err != nil {
			return Problems{"mounts: " + err.Error()}
		}
		dest := path.Clean(m.Destination)
		switch {
		case !strings.HasPrefix(m.Destination, "/") || dest != m.Destination || strings.Contains(m.Destination, ".."):
			return Problems{fmt.Sprintf("mounts: destination %q must be a clean absolute path", m.Destination)}
		case dest == "/":
			return Problems{"mounts: destination / would hide the image: mount at a directory such as /data"}
		case dest == secretsMount || strings.HasPrefix(dest, secretsMount+"/"):
			return Problems{fmt.Sprintf("mounts: destination %s is where shipelle mounts the app's secrets: choose another path", m.Destination)}
		case sources[m.Source]:
			return Problems{fmt.Sprintf("mounts: volume %s is mounted twice", m.Source)}
		case dests[dest]:
			return Problems{fmt.Sprintf("mounts: destination %s is given twice", dest)}
		}
		sources[m.Source], dests[dest] = true, true
	}
	return nil
}

func checkIdentities(names []string) Problems {
	seen := map[string]bool{}
	for _, n := range names {
		key := strings.ToLower(n)
		if seen[key] {
			return Problems{fmt.Sprintf("identities: %s is named twice", n)}
		}
		seen[key] = true
	}
	return nil
}

func validate(sch *jsonschema.Schema, doc map[string]any) Problems {
	b, err := json.Marshal(doc)
	if err != nil {
		return Problems{err.Error()}
	}
	v, err := jsonschema.UnmarshalJSON(bytes.NewReader(b))
	if err != nil {
		return Problems{err.Error()}
	}
	err = sch.Validate(v)
	if err == nil {
		return nil
	}
	var p Problems
	for _, line := range strings.Split(err.Error(), "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "- at ") {
			p = append(p, strings.TrimPrefix(line, "- "))
		}
	}
	if len(p) == 0 {
		p = Problems{err.Error()}
	}
	return p
}

func merge(doc map[string]any, env string) map[string]any {
	out := map[string]any{}
	for k, v := range doc {
		if k != "env" {
			out[k] = v
		}
	}
	envs, _ := doc["env"].(map[string]any)
	over, _ := envs[env].(map[string]any)
	for k, v := range over {
		base, baseOK := out[k].(map[string]any)
		next, nextOK := v.(map[string]any)
		if baseOK && nextOK {
			joined := map[string]any{}
			for bk, bv := range base {
				joined[bk] = bv
			}
			for nk, nv := range next {
				joined[nk] = nv
			}
			out[k] = joined
			continue
		}
		out[k] = v
	}
	return out
}

func Starter(name string, port int, env string) string {
	text := fmt.Sprintf(`version = 1
name = %q
image = %q
port = %d
health = "/healthz"
cpu = 0.5
memory = "1Gi"
access = "private"

[scale]
min = 0
max = 1

[vars]
`, name, name, port)
	if strings.Contains(env, ".") {
		env = strconv.Quote(env)
	}
	if env != "" {
		text += "\n[env." + env + "]\n"
	}
	return text
}

func Environments(text string) []string {
	var doc struct {
		Env map[string]any `toml:"env"`
	}
	if _, err := toml.Decode(text, &doc); err != nil {
		return nil
	}
	return slices.Sorted(maps.Keys(doc.Env))
}

func NameFrom(dir string) string {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return ""
	}
	var b strings.Builder
	for _, r := range strings.ToLower(filepath.Base(abs)) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			b.WriteRune(r)
		default:
			b.WriteRune('-')
		}
	}
	name := strings.Trim(b.String(), "-")
	if len(name) > 32 {
		name = strings.Trim(name[:32], "-")
	}
	return name
}

func CheckDockerfile(dir string, port int) []string {
	raw, err := os.ReadFile(filepath.Join(dir, "Dockerfile"))
	if err != nil {
		return []string{fmt.Sprintf("no Dockerfile in %s: shipelle deploy builds the image from it", dir)}
	}
	var problems []string
	from, user := "", ""
	exposed := false
	for _, line := range strings.Split(string(raw), "\n") {
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		switch strings.ToUpper(fields[0]) {
		case "FROM":
			if len(fields) > 1 {
				from = fields[1]
			}
			user = ""
		case "USER":
			if len(fields) > 1 {
				user = fields[1]
			}
		case "EXPOSE":
			for _, f := range fields[1:] {
				if strings.SplitN(f, "/", 2)[0] == fmt.Sprint(port) {
					exposed = true
				}
			}
		}
	}
	if from == "" {
		problems = append(problems, "Dockerfile has no FROM")
	}
	if !exposed {
		problems = append(problems, fmt.Sprintf("Dockerfile does not EXPOSE %d, the port %s serves on", port, File))
	}
	nonrootBase := strings.Contains(from, "nonroot")
	u := strings.SplitN(user, ":", 2)[0]
	if (u == "" && !nonrootBase) || u == "root" || u == "0" {
		problems = append(problems, "Dockerfile's final stage runs as root: add a USER that is not root")
	}
	return problems
}
