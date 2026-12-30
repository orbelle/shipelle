package apps

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/orbelle/shipelle/internal/azfake"
)

func TestLoadIsOfTheLastHour(t *testing.T) {
	s, c := dev(t)
	var asked []url.Values
	s.Metrics = func(q url.Values) (int, string) {
		asked = append(asked, q)
		return azfake.Load(q)
	}
	now := time.Date(2026, 11, 22, 17, 30, 0, 0, time.FixedZone("", 10*3600))
	l, err := GetLoad(context.Background(), c, "web", now)
	if err != nil {
		t.Fatal(err)
	}
	if *l.Requests.Total != 3456 || *l.Errors.Total != 12 || *l.ResponseTime.Average != 84.4 || *l.NanoCores.Maximum != 480000000 || *l.MemoryBytes.Average != 188743680 || *l.Replicas.Maximum != 3 {
		t.Fatalf("load %+v", l)
	}
	if len(asked) != 2 || asked[0].Has("$filter") || asked[1].Get("$filter") != "statusCodeCategory eq '5xx'" {
		t.Fatalf("asked %v", asked)
	}
	for _, q := range asked {
		if q.Get("timespan") != "2026-11-22T06:30:00Z/2026-11-22T07:30:00Z" || q.Get("interval") != "FULL" {
			t.Errorf("asked %v", q)
		}
	}
	for _, r := range s.Requests {
		if r.Path != azfake.GroupPath+"/providers/Microsoft.App/containerApps/web/providers/Microsoft.Insights/metrics" || strings.Contains(r.Query, "+") {
			t.Errorf("request %s?%s", r.Path, r.Query)
		}
	}
	s.CheckReadOnlyInScope(t)
}

func TestLoadWithoutData(t *testing.T) {
	s, c := dev(t)
	s.Metrics = func(url.Values) (int, string) {
		return http.StatusOK, `{"value":[{"name":{"value":"Requests"},"errorCode":"Success","timeseries":[]},{"name":{"value":"ResponseTime"},"timeseries":[{"data":[{"timeStamp":"2026-11-22T06:30:00Z"}]}]}]}`
	}
	l, err := GetLoad(context.Background(), c, "web", time.Now())
	if err != nil || l != (Load{}) {
		t.Fatalf("load %+v, %v", l, err)
	}
}

func TestLoadRefusedByAzure(t *testing.T) {
	s, c := dev(t)
	for name, metrics := range map[string]func(url.Values) (int, string){
		"no answer": func(url.Values) (int, string) { return http.StatusServiceUnavailable, "" },
		"one metric": func(url.Values) (int, string) {
			return http.StatusOK, `{"value":[{"name":{"value":"Requests"},"errorCode":"InternalError"}]}`
		},
		"errors alone": func(q url.Values) (int, string) {
			if q.Has("$filter") {
				return http.StatusTooManyRequests, ""
			}
			return azfake.Load(q)
		},
	} {
		s.Metrics = metrics
		if l, err := GetLoad(context.Background(), c, "web", time.Now()); err == nil {
			t.Errorf("%s: %+v", name, l)
		}
	}
}
