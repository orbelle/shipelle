package front

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"

	"google.golang.org/grpc"

	"github.com/orbelle/shipelle/internal/dashpb"
)

type sourcesBackend struct {
	dashpb.DashboardClient
	all *dashpb.DataSources
}

func (b sourcesBackend) ListDataSources(context.Context, *dashpb.ListDataSourcesRequest, ...grpc.CallOption) (*dashpb.DataSources, error) {
	return b.all, nil
}

func TestTheAppPageShowsDataSourcesThatWereNotReadYetWithoutAnError(t *testing.T) {
	for _, c := range []struct {
		all  *dashpb.DataSources
		want string
	}{
		{&dashpb.DataSources{Pending: true}, `<span class="muted">` + sourcesPending + `</span>`},
		{&dashpb.DataSources{Unread: []dashpb.DataSourceKind{dashpb.DataSourceKind_DATA_SOURCE_KIND_BUCKET}}, `<span class="error">` + unreadNote("buckets") + `</span>`},
	} {
		f := &Front{Backend: sourcesBackend{all: c.all}}
		data := appPage{App: Status{Name: "web"}, DataSources: f.sourcesOf(httptest.NewRequest("GET", "/apps/web", nil), Session{}, "web")}
		var b strings.Builder
		if err := pages["app.html"].ExecuteTemplate(&b, "state", data); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(b.String(), c.want) {
			t.Errorf("the page lacks %s: %s", c.want, b.String())
		}
	}
}
