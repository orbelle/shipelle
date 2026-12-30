package apps

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/orbelle/shipelle/internal/arm"
	"github.com/orbelle/shipelle/internal/auth"
	"github.com/orbelle/shipelle/internal/azfake"
)

func TestCollectReadsEveryApp(t *testing.T) {
	s, c := dev(t)
	appsPath := azfake.GroupPath + "/providers/Microsoft.App/containerApps"
	var listed struct {
		Value []json.RawMessage `json:"value"`
	}
	if err := json.Unmarshal([]byte(s.ARM[appsPath]), &listed); err != nil {
		t.Fatal(err)
	}
	for i, raw := range listed.Value {
		var a struct {
			Name string `json:"name"`
		}
		_ = json.Unmarshal(raw, &a)
		if full, ok := s.ARM[appsPath+"/"+a.Name]; ok {
			listed.Value[i] = json.RawMessage(full)
		}
	}
	whole, _ := json.Marshal(listed)
	s.ARM[appsPath] = string(whole)
	got, err := Collect(context.Background(), c, "")
	if err != nil {
		t.Fatal(err)
	}
	list, err := List(context.Background(), c, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != len(list) {
		t.Fatalf("collected %d apps, list has %d", len(got), len(list))
	}
	for i, g := range got {
		l := list[i]
		if g.App.Name != l.Name || g.App.Health != l.Health || g.App.Replicas != l.Replicas || g.App.Image != l.Image || g.App.URL != l.URL || g.App.Access != l.Access {
			t.Errorf("collected row %+v, list row %+v", g.App, l)
		}
	}
	web := got[1]
	st, err := GetStatus(context.Background(), c, "web", "")
	if err != nil {
		t.Fatal(err)
	}
	if web.Status.Identity != st.Identity || len(web.Status.Revisions) != len(st.Revisions) || web.Status.Revisions[0].Traffic != st.Revisions[0].Traffic || !web.Status.LastDeploy.Equal(st.LastDeploy) {
		t.Fatalf("collected status %+v, GetStatus %+v", web.Status, st)
	}
	s.CheckReadOnlyInScope(t)
}

func TestCollectConcurrent(t *testing.T) {
	const n = 16
	limit, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	var reads atomic.Int32
	together := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/providers/Microsoft.App/containerApps"):
			var items []string
			for i := 0; i < n; i++ {
				items = append(items, fmt.Sprintf(`{"name":"app-%02d","properties":{"latestRevisionName":"app-%02d--r1","runningStatus":"Running"}}`, i, i))
			}
			fmt.Fprintf(w, `{"value":[%s]}`, strings.Join(items, ","))
		case strings.HasSuffix(r.URL.Path, "/revisions"):
			if reads.Add(1) == int32(Workers) {
				close(together)
			}
			select {
			case <-together:
			case <-limit.Done():
			}
			name := strings.Split(r.URL.Path, "/")[len(strings.Split(r.URL.Path, "/"))-2]
			fmt.Fprintf(w, `{"value":[{"name":"%s--r1","properties":{"active":true,"replicas":1,"healthState":"Healthy","runningState":"Running","createdTime":"2026-12-01T00:00:00Z"}}]}`, name)
		case strings.HasSuffix(r.URL.Path, "/managedEnvironments"):
			fmt.Fprint(w, `{"value":[]}`)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	scope := azfake.Scope
	c := arm.Client{BaseURL: srv.URL, Scope: scope, Tokens: auth.Static("tok"), HTTP: srv.Client()}
	got, err := Collect(context.Background(), c, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != n || got[5].App.Health != "Healthy" || got[5].App.Replicas != 1 {
		t.Fatalf("collected %+v", got)
	}
	if limit.Err() != nil {
		t.Fatalf("%d revision reads were never open at once", Workers)
	}
}

func TestCollectFailsOnARMError(t *testing.T) {
	s, c := dev(t)
	s.Fail["GET "+azfake.GroupPath+"/providers/Microsoft.App/containerApps/web/revisions"] = http.StatusInternalServerError
	if _, err := Collect(context.Background(), c, ""); err == nil {
		t.Fatal("a failed revisions read did not fail the collect")
	}
}

func TestForEachStopsOnFirstError(t *testing.T) {
	err := forEach(context.Background(), 20, 2, func(ctx context.Context, i int) error {
		if i == 3 {
			return fmt.Errorf("boom %d", i)
		}
		return nil
	})
	if err == nil || err.Error() != "boom 3" {
		t.Fatalf("forEach: %v", err)
	}
}
