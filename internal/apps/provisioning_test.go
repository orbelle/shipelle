package apps

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/orbelle/shipelle/internal/azfake"
)

func TestProvisioningStuck(t *testing.T) {
	now := time.Date(2026, 12, 1, 5, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		state string
		ago   time.Duration
		stuck bool
		note  string
	}{
		{"Succeeded", time.Hour, false, ""},
		{"InProgress", 2 * time.Minute, false, ""},
		{"InProgress", 11 * time.Minute, true, "Azure has been applying a change to web for 11m0s (over 10m0s)"},
		{"Failed", time.Minute, true, "Azure's last change to web failed: shipelle restart web re-applies its scale; shipelle deploy re-applies the whole app"},
		{"Canceled", time.Minute, true, "Azure's last change to web canceled"},
		{"", time.Hour, false, ""},
	} {
		p := ProvisioningOf("web", c.state, now.Add(-c.ago), now)
		if p.Stuck != c.stuck || !strings.Contains(p.Note, c.note) || (c.note == "" && p.Note != "") || p.State != c.state {
			t.Errorf("%s %s: %+v", c.state, c.ago, p)
		}
	}
	if p := ProvisioningOf("web", "InProgress", time.Time{}, now); p.Stuck {
		t.Errorf("an unknown last change is not stuck: %+v", p)
	}
}

func TestStatusAndListReadProvisioning(t *testing.T) {
	s, c := dev(t)
	s.ARM[azfake.GroupPath+"/providers/Microsoft.App/containerApps/web"] = `{"name":"web","systemData":{"createdAt":"2026-11-30T06:02:38.3043874","lastModifiedAt":"2026-12-01T04:31:20.2519298"},"properties":{"provisioningState":"Failed","configuration":{"ingress":{"external":true,"fqdn":"web.dev.example.com"}}}}`
	s.ARM[azfake.GroupPath+"/providers/Microsoft.App/containerApps/web/revisions"] = `{"value":[]}`
	st, err := GetStatus(context.Background(), c, "web", "")
	p := st.Provisioning
	if err != nil || p.State != "Failed" || !p.Stuck || !p.Since.Equal(time.Date(2026, 12, 1, 4, 31, 20, 251929800, time.UTC)) || !strings.Contains(p.Note, "shipelle restart web") {
		t.Fatalf("status provisioning %+v %v", p, err)
	}
	s.ARM[azfake.GroupPath+"/providers/Microsoft.App/containerApps"] = `{"value":[{"name":"web","properties":{"provisioningState":"InProgress","template":{"containers":[{"image":"i"}]}}}]}`
	list, err := List(context.Background(), c, "")
	if err != nil || len(list) != 1 || list[0].Provisioning != "InProgress" {
		t.Fatalf("list provisioning %+v %v", list, err)
	}
	s.CheckReadOnlyInScope(t)
}

func TestStatusReadsConcurrency(t *testing.T) {
	for scale, want := range map[string]int{
		`{"rules":[{"name":"queue","custom":{"type":"cpu"}},{"name":"shipelle-requests","http":{"metadata":{"concurrentRequests":"50"}}}]}`:                          50,
		`{"rules":[{"name":"by-hand","http":{"metadata":{"concurrentRequests":"7"}}},{"name":"shipelle-requests","http":{"metadata":{"concurrentRequests":"50"}}}]}`: 50,
		`{"rules":[{"name":"by-hand","http":{"metadata":{"concurrentRequests":"7"}}}]}`:                                                                              0,
		`{"minReplicas":0,"rules":null}`: 0,
	} {
		s, c := dev(t)
		s.ARM[azfake.GroupPath+"/providers/Microsoft.App/containerApps/web"] = `{"name":"web","properties":{"template":{"scale":` + scale + `}}}`
		s.ARM[azfake.GroupPath+"/providers/Microsoft.App/containerApps/web/revisions"] = `{"value":[]}`
		if st, err := GetStatus(context.Background(), c, "web", ""); err != nil || st.Concurrency != want {
			t.Errorf("%s: %d %v, want %d", scale, st.Concurrency, err, want)
		}
	}
}
