package apps

import (
	"context"
	"testing"

	"github.com/orbelle/shipelle/internal/azfake"
)

func TestStatusPorts(t *testing.T) {
	s, c := dev(t)
	s.ARM[azfake.GroupPath+"/providers/Microsoft.App/containerApps/search"] = `{"name":"search","tags":{"Access":"internal"},"properties":{"configuration":{"ingress":{"external":false,"targetPort":8080,"additionalPortMappings":[{"external":false,"targetPort":9090,"exposedPort":9090},{"external":false,"targetPort":9091},{"external":true,"targetPort":7000,"exposedPort":7000}]}}}}`
	s.ARM[azfake.GroupPath+"/providers/Microsoft.App/containerApps/search/revisions"] = `{"value":[]}`
	st, err := GetStatus(context.Background(), c, "search", "")
	if err != nil {
		t.Fatal(err)
	}
	if len(st.Ports) != 2 || st.Ports[0] != (Port{Port: 9090, Address: "search:9090"}) || st.Ports[1] != (Port{Port: 9091, Address: "search:9091"}) {
		t.Fatalf("ports %+v", st.Ports)
	}
	web, err := GetStatus(context.Background(), c, "web", "")
	if err != nil || len(web.Ports) != 0 {
		t.Fatalf("web ports %+v %v", web.Ports, err)
	}
	s.CheckReadOnlyInScope(t)
}
