package sandboxes

import (
	"context"
	"net/http"
	"testing"
	"time"
)

func TestOnlyTheRequestsThatAzureHoldsOpenHaveNoLimit(t *testing.T) {
	ctx := context.Background()
	for name, c := range map[string]struct {
		call    func(*Reader) error
		untimed bool
	}{
		"build image":     {func(r *Reader) error { _, err := r.BuildImage(ctx, "image", "identity", nil); return err }, true},
		"create":          {func(r *Reader) error { _, err := r.Create(ctx, New{}); return err }, true},
		"stop":            {func(r *Reader) error { return r.Stop(ctx, "a") }, true},
		"resume":          {func(r *Reader) error { return r.Resume(ctx, "a") }, true},
		"run":             {func(r *Reader) error { _, err := r.Run(ctx, "a", []string{"id"}); return err }, true},
		"sandboxes":       {func(r *Reader) error { _, err := r.InHome(ctx); return err }, false},
		"state":           {func(r *Reader) error { _, err := r.State(ctx, "a"); return err }, false},
		"delete":          {func(r *Reader) error { return r.Delete(ctx, "a") }, false},
		"images":          {func(r *Reader) error { _, err := r.ImagesOf(ctx, "app"); return err }, false},
		"image":           {func(r *Reader) error { _, err := r.Image(ctx, "a"); return err }, false},
		"delete image":    {func(r *Reader) error { return r.DeleteImage(ctx, "a") }, false},
		"snapshots":       {func(r *Reader) error { _, err := r.SnapshotsOf(ctx, nil); return err }, false},
		"delete snapshot": {func(r *Reader) error { return r.DeleteSnapshot(ctx, "a") }, false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := reader(t, "australiaeast/workers", func(w http.ResponseWriter, req *http.Request) {
				hold := 10 * time.Second
				if c.untimed {
					hold = 600 * time.Millisecond
				}
				select {
				case <-time.After(hold):
				case <-req.Context().Done():
				}
				_, _ = w.Write([]byte(`{"id":"a"}`))
			})
			r.HTTP.Timeout = 200 * time.Millisecond
			if err := c.call(r); (err == nil) != c.untimed {
				t.Errorf("a slow answer: %v", err)
			}
		})
	}
}
