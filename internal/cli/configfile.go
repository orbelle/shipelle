package cli

import (
	"errors"
	"flag"
	"io/fs"
	"path/filepath"
	"strings"

	"github.com/orbelle/shipelle/internal/appconfig"
)

type configFile struct {
	fs     *flag.FlagSet
	dir    *string
	config *string
}

func configFlags(fs *flag.FlagSet, dirUsage string) *configFile {
	return &configFile{
		fs:     fs,
		dir:    fs.String("dir", ".", dirUsage),
		config: fs.String("config", "", "the app's configuration file, read in place of <dir>/"+appconfig.File+", as fly deploy --config (one file per app in a repo of several apps)"),
	}
}

var errDirAndConfig = errors.New("give --dir or --config, not both: --config names the app's configuration file, --dir the repo whose " + appconfig.File + " is read")

func (c *configFile) both() bool {
	set := map[string]bool{}
	c.fs.Visit(func(f *flag.Flag) { set[f.Name] = true })
	return set["dir"] && set["config"]
}

func (c *configFile) path() (string, error) {
	if c.both() {
		return "", errDirAndConfig
	}
	if *c.config != "" {
		return *c.config, nil
	}
	return filepath.Join(*c.dir, appconfig.File), nil
}

func (c *configFile) read() ([]byte, error) {
	path, err := c.path()
	if err != nil {
		return nil, err
	}
	raw, err := appconfig.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) && *c.config == "" {
		return nil, appconfig.ErrNoFile
	}
	return raw, err
}

func (c *configFile) label() string {
	if *c.config != "" {
		return *c.config
	}
	return appconfig.File
}

func nameFromConfig(path string) string {
	base := strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
	return appconfig.NameFrom(base)
}
