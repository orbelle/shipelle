package apps

import (
	"context"
	"strings"
	"testing"

	"github.com/orbelle/shipelle/internal/azfake"
)

func TestStatusIdentities(t *testing.T) {
	s, c := dev(t)
	s.ARM[azfake.GroupPath+"/providers/Microsoft.App/containerApps/web"] = `{"name":"web","identity":{"type":"SystemAssigned,UserAssigned","principalId":"p","userAssignedIdentities":{"/subscriptions/p/resourceGroups/rg/providers/Microsoft.ManagedIdentity/userAssignedIdentities/pull-agent":{"clientId":"c1"},"/subscriptions/l/resourceGroups/rg/providers/Microsoft.ManagedIdentity/userAssignedIdentities/box-agent":{"clientId":"c2"}}},"properties":{}}`
	s.ARM[azfake.GroupPath+"/providers/Microsoft.App/containerApps/web/revisions"] = `{"value":[]}`
	st, err := GetStatus(context.Background(), c, "web", "")
	if err != nil || strings.Join(st.Identities, ",") != "box-agent,pull-agent" {
		t.Fatalf("identities %v %v", st.Identities, err)
	}
	s.ARM[azfake.GroupPath+"/providers/Microsoft.App/containerApps/web"] = `{"name":"web","identity":{"type":"SystemAssigned"},"properties":{}}`
	if st, err = GetStatus(context.Background(), c, "web", ""); err != nil || st.Identities != nil {
		t.Fatalf("no identities %v %v", st.Identities, err)
	}
	s.CheckReadOnlyInScope(t)
}
