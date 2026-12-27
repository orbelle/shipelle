package dashback

import (
	"context"
	"testing"
	"time"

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

func TestUnchangedSandboxesPushNoChange(t *testing.T) {
	c := newCollector(t, newSource("web"), nil)
	state := "Running"
	c.Sandboxes = func(context.Context) *dashpb.Sandboxes {
		return &dashpb.Sandboxes{List: []*dashpb.Sandbox{{Id: "box", Group: "boxes", Labels: map[string]string{"name": "builder"}, State: state, CreatedUnixMs: 1}}}
	}
	ch, cancel := c.Subscribe()
	defer cancel()
	collect := func() *dashpb.Change {
		c.Refresh("test")
		waitIdle(t, c)
		time.Sleep(250 * time.Millisecond)
		return <-ch
	}
	if first := collect(); !first.GetSandboxes() || first.GetVersion() != 1 {
		t.Fatalf("first collect: %+v", first)
	}
	if same := collect(); same.GetSandboxes() || len(same.GetChanged())+len(same.GetRemoved()) != 0 || same.GetVersion() != 1 {
		t.Fatalf("unchanged sandboxes pushed a change: %+v", same)
	}
	state = "Stopped"
	if stopped := collect(); !stopped.GetSandboxes() || stopped.GetVersion() != 2 {
		t.Fatalf("a stopped sandbox pushed no change: %+v", stopped)
	}
}
