package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/orbelle/shipelle/internal/auth"
	"github.com/orbelle/shipelle/internal/userfile"
)

const (
	configName      = "config.json"
	serverField     = "server"
	defaultField    = "default"
	envsField       = "environments"
	configRetries   = 10
	installOrAddEnv = "run shipelle env add <shipelle server URL>, or install shipelle with install.sh --from <shipelle server URL>, or set SHIPELLE_SERVER_URL"
)

var (
	ErrNoServer      = errors.New("no shipelle server is configured: " + installOrAddEnv)
	errConfigChanged = errors.New("shipelle's config file changed while this command ran: try again")
	serverURL        = regexp.MustCompile(`^https?://[^\s"\\]+$`)
)

type configDoc struct {
	path   string
	raw    []byte
	fields map[string]json.RawMessage
	envs   map[string]json.RawMessage
}

func (d deps) userConfigDir() (string, error) {
	dir := d.configDir
	if dir == nil {
		dir = os.UserConfigDir
	}
	base, err := dir()
	if err != nil {
		return "", fmt.Errorf("no user config dir for shipelle: %w", err)
	}
	return auth.ConfigDir(base), nil
}

func cleanServer(s string) string {
	s = strings.TrimRight(strings.TrimSpace(s), "/")
	u, err := url.Parse(s)
	if err != nil || u.Host == "" {
		return s
	}
	u.Scheme, u.Host = strings.ToLower(u.Scheme), strings.ToLower(u.Host)
	return u.String()
}

func checkServer(s string) (string, error) {
	s = strings.TrimSpace(s)
	u, err := url.Parse(s)
	if err != nil || !serverURL.MatchString(s) || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return "", errors.New("a shipelle server is an http(s) URL with no user, query or fragment, such as https://shipelle.example.com")
	}
	return cleanServer(s), nil
}

func (d deps) readConfig() (*configDoc, error) {
	dir, err := d.userConfigDir()
	if err != nil {
		return nil, fmt.Errorf("%w (%v)", ErrNoServer, err)
	}
	c := &configDoc{path: filepath.Join(dir, configName), fields: map[string]json.RawMessage{}, envs: map[string]json.RawMessage{}}
	c.raw, err = os.ReadFile(c.path)
	if errors.Is(err, fs.ErrNotExist) {
		return c, nil
	}
	if err != nil {
		return nil, fmt.Errorf("reading shipelle's config file %s: %w", c.path, err)
	}
	if json.Unmarshal(c.raw, &c.fields) != nil || c.fields == nil {
		return nil, fmt.Errorf("%w; %s holds no http(s) server URL: it is not a JSON object", ErrNoServer, c.path)
	}
	if raw, ok := c.fields[envsField]; ok {
		if json.Unmarshal(raw, &c.envs) != nil || c.envs == nil {
			return nil, fmt.Errorf("%w; %s holds no http(s) server URL: its %q is not a JSON object", ErrNoServer, c.path, envsField)
		}
	}
	for name := range c.envs {
		if c.server(name) == "" {
			return nil, fmt.Errorf("%s holds no http(s) server URL for environment %q: correct it there", c.path, name)
		}
	}
	return c, nil
}

func textField(fields map[string]json.RawMessage, key string) string {
	var s string
	_ = json.Unmarshal(fields[key], &s)
	return strings.TrimSpace(s)
}

func (c *configDoc) server(name string) string {
	var fields map[string]json.RawMessage
	if json.Unmarshal(c.envs[name], &fields) != nil {
		return ""
	}
	s := textField(fields, serverField)
	if !serverURL.MatchString(s) {
		return ""
	}
	return cleanServer(s)
}

func (c *configDoc) defaultEnv() string {
	name := textField(c.fields, defaultField)
	if _, ok := c.envs[name]; !ok {
		return ""
	}
	return name
}

func (c *configDoc) names() []string {
	names := make([]string, 0, len(c.envs))
	for n := range c.envs {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}

func (c *configDoc) noServer() error {
	if c.raw == nil {
		return fmt.Errorf("%w; %s does not exist", ErrNoServer, c.path)
	}
	return fmt.Errorf("%w; %s records no environment", ErrNoServer, c.path)
}

func rawJSON(v any) json.RawMessage {
	b, _ := json.Marshal(v)
	return b
}

func (c *configDoc) put(name, server string) {
	if len(c.envs) == 0 {
		c.setDefault(name)
	}
	c.envs[name] = rawJSON(map[string]string{serverField: server})
}

func (c *configDoc) setDefault(name string) {
	c.fields[defaultField] = rawJSON(name)
}

func (c *configDoc) remove(name string) {
	if textField(c.fields, defaultField) == name {
		delete(c.fields, defaultField)
	}
	delete(c.envs, name)
}

func (c *configDoc) bytes() ([]byte, error) {
	delete(c.fields, envsField)
	if len(c.envs) > 0 {
		c.fields[envsField] = rawJSON(c.envs)
	}
	b, err := json.MarshalIndent(c.fields, "", "  ")
	return append(b, '\n'), err
}

func (d deps) changeConfig(change func(*configDoc) (bool, error)) error {
	for range configRetries {
		c, err := d.readConfig()
		if err != nil {
			return err
		}
		changed, err := change(c)
		if err != nil || !changed {
			return err
		}
		err = userfile.Update(c.path, func(old []byte) ([]byte, error) {
			if !bytes.Equal(old, c.raw) {
				return nil, errConfigChanged
			}
			return c.bytes()
		})
		if !errors.Is(err, errConfigChanged) {
			return err
		}
	}
	return errConfigChanged
}
