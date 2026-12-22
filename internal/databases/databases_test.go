package databases

import (
	"context"
	"testing"

	"github.com/orbelle/shipelle/internal/arm"
	"github.com/orbelle/shipelle/internal/auth"
	"github.com/orbelle/shipelle/internal/azfake"
)

const pg = azfake.GroupPath + "/providers/Microsoft.DBforPostgreSQL/flexibleServers"

func client(s *azfake.Server) arm.Client {
	scope := azfake.Scope
	return arm.Client{BaseURL: s.URL, Scope: scope, Tokens: auth.Static("tok"), HTTP: s.Client()}
}

func TestListDatabases(t *testing.T) {
	s := azfake.New(t)
	s.ARM[pg] = `{"value":[{"name":"b-psql"},{"name":"a-psql"},{"name":"../evil"}]}`
	s.ARM[pg+"/a-psql/databases"] = `{"value":[{"name":"postgres"},{"name":"zeta","properties":{"charset":"UTF8"}},{"name":"alpha"}]}`
	s.ARM[pg+"/b-psql/databases"] = `{"value":[{"name":"azure_sys"},{"name":"orders"}]}`
	count, dbs, err := List(context.Background(), client(s))
	if err != nil {
		t.Fatal(err)
	}
	if count != 2 || len(dbs) != 3 {
		t.Fatalf("count %d, dbs %+v", count, dbs)
	}
	want := []string{"a-psql/alpha", "a-psql/zeta", "b-psql/orders"}
	for i, w := range want {
		if dbs[i].Server+"/"+dbs[i].Name != w {
			t.Fatalf("order %+v", dbs)
		}
	}
	if dbs[1].Charset != "UTF8" {
		t.Fatalf("charset %+v", dbs[1])
	}
	s.CheckReadOnlyInScope(t)
}

func TestListNoServer(t *testing.T) {
	s := azfake.New(t)
	s.ARM[pg] = `{"value":[]}`
	count, dbs, err := List(context.Background(), client(s))
	if err != nil || count != 0 || len(dbs) != 0 {
		t.Fatalf("no server: %d %v %v", count, dbs, err)
	}
}
