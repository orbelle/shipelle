package buildinfo

import (
	"strings"
	"time"
)

var (
	Version   = "dev"
	BuildTime = "none"
	Commit    = "none"
)

const stampLayout = "2006-01-02-15-04-05"

func String() string { return Version + " (" + BuildTime + ", " + Commit + ")" }

func Display() string {
	t, err := time.Parse(stampLayout, BuildTime)
	if err != nil {
		return BuildTime
	}
	return t.Format("2006-01-02 15:04")
}

func Footer() string {
	return "shipelle v" + strings.TrimPrefix(Version, "v") + " · " + Display()
}
