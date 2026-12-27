package dashback

import (
	"context"
	"testing"

	"github.com/orbelle/shipelle/internal/dashpb"
)

func TestSandboxesArePendingUntilTheFirstCollect(t *testing.T) {
	c := newCollector(t, newSource("web"), nil)
	if c.Snapshot().Sandboxes != nil {
		t.Fatal("a collector without sandboxes shows some")
	}
	c.Sandboxes = func(context.Context) *dashpb.Sandboxes { return &dashpb.Sandboxes{} }
	if !c.Snapshot().GetSandboxes().GetPending() {
		t.Fatal("sandboxes that were never read are not pending")
	}
	c.Refresh("x")
	waitIdle(t, c)
	if s := c.Snapshot().GetSandboxes(); s == nil || s.GetPending() {
		t.Fatalf("after the collect: %v", s)
	}
}
