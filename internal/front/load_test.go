package front

import (
	"testing"

	"github.com/orbelle/shipelle/internal/dashpb"
)

func TestLoadFactsWithoutData(t *testing.T) {
	want := []string{"0", "0 (status 5xx)", "no data", "no data", "no data", "no data"}
	none := &dashpb.Metric{}
	for _, l := range []*dashpb.Load{{}, {Requests: none, Errors: none, ResponseMs: none, NanoCores: none, MemoryBytes: none, Replicas: none}} {
		for i, f := range loadFacts(l) {
			if f.Value != want[i] {
				t.Errorf("%s: %q, want %q", f.Name, f.Value, want[i])
			}
		}
	}
}
