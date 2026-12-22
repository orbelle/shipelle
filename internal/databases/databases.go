package databases

import (
	"context"
	"encoding/json"
	"regexp"
	"sort"

	"github.com/orbelle/shipelle/internal/arm"
)

const APIVersion = "2024-08-01"

const servers = "/providers/Microsoft.DBforPostgreSQL/flexibleServers"

var serverName = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{1,61}[a-z0-9]$`)

var platform = map[string]bool{"azure_maintenance": true, "azure_sys": true, "postgres": true}

type Database struct {
	Server    string `json:"server"`
	Name      string `json:"name"`
	Charset   string `json:"charset"`
	Collation string `json:"collation"`
}

type named struct {
	Name       string `json:"name"`
	Properties struct {
		Charset   string `json:"charset"`
		Collation string `json:"collation"`
	} `json:"properties"`
}

func List(ctx context.Context, c arm.Client) (serverCount int, dbs []Database, err error) {
	var names []string
	err = c.List(ctx, servers, APIVersion, func(raw json.RawMessage) error {
		var s named
		if err := json.Unmarshal(raw, &s); err != nil {
			return err
		}
		if serverName.MatchString(s.Name) {
			names = append(names, s.Name)
		}
		return nil
	})
	if err != nil {
		return 0, nil, err
	}
	for _, server := range names {
		err := c.List(ctx, servers+"/"+server+"/databases", APIVersion, func(raw json.RawMessage) error {
			var d named
			if err := json.Unmarshal(raw, &d); err != nil {
				return err
			}
			if !platform[d.Name] {
				dbs = append(dbs, Database{Server: server, Name: d.Name, Charset: d.Properties.Charset, Collation: d.Properties.Collation})
			}
			return nil
		})
		if err != nil {
			return 0, nil, err
		}
	}
	sort.Slice(dbs, func(i, j int) bool {
		if dbs[i].Server != dbs[j].Server {
			return dbs[i].Server < dbs[j].Server
		}
		return dbs[i].Name < dbs[j].Name
	})
	return len(names), dbs, nil
}
