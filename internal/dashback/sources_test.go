package dashback

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/orbelle/shipelle/internal/dashpb"
)

func TestDataSourcesArePushedWhenTheyChangeAndKeptWhenACollectFails(t *testing.T) {
	src := newSource("web")
	c := newCollector(t, src, nil)
	answer := dashpb.Answer_ANSWER_YES
	c.DataSources = func(context.Context) *dashpb.DataSources {
		return &dashpb.DataSources{List: []*dashpb.DataSource{{Name: "orders", Answer: answer}}}
	}
	if !c.Sources().GetPending() {
		t.Fatal("data sources that were never read are not pending")
	}
	ch, cancel := c.Subscribe()
	defer cancel()
	collect := func() {
		c.Refresh("test")
		waitIdle(t, c)
		time.Sleep(250 * time.Millisecond)
	}
	collect()
	if first := <-ch; !first.GetDataSources() || c.Sources().GetPending() {
		t.Fatalf("first collect: %v", first)
	}
	collect()
	if same := <-ch; same.GetDataSources() || same.GetVersion() != 1 {
		t.Fatalf("unchanged data sources pushed a change: %v", same)
	}
	answer = dashpb.Answer_ANSWER_NO
	collect()
	if down := <-ch; !down.GetDataSources() || down.GetVersion() != 2 {
		t.Fatalf("a data source that stopped answering pushed no change: %v", down)
	}
	answer, src.fail = dashpb.Answer_ANSWER_YES, errors.New("ARM refused")
	collect()
	if got := c.Sources(); got.GetError() != "ARM refused" || len(got.GetList()) != 1 || got.GetList()[0].GetAnswer() != dashpb.Answer_ANSWER_NO {
		t.Fatalf("after a failed collect: %v", got)
	}
}
