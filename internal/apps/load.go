package apps

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/orbelle/shipelle/internal/arm"
)

const metricsVersion = "2023-10-01"

type Metric struct {
	Average *float64 `json:"average"`
	Maximum *float64 `json:"maximum"`
	Total   *float64 `json:"total"`
}

type Load struct {
	Requests     Metric
	Errors       Metric
	ResponseTime Metric
	NanoCores    Metric
	MemoryBytes  Metric
	Replicas     Metric
}

func GetLoad(ctx context.Context, c arm.Client, name string, now time.Time) (Load, error) {
	all, err := metrics(ctx, c, name, now, "", "Requests", "ResponseTime", "UsageNanoCores", "WorkingSetBytes", "Replicas")
	if err != nil {
		return Load{}, err
	}
	failed, err := metrics(ctx, c, name, now, "statusCodeCategory eq '5xx'", "Requests")
	if err != nil {
		return Load{}, err
	}
	return Load{
		Requests: all["Requests"], Errors: failed["Requests"], ResponseTime: all["ResponseTime"],
		NanoCores: all["UsageNanoCores"], MemoryBytes: all["WorkingSetBytes"], Replicas: all["Replicas"],
	}, nil
}

func metrics(ctx context.Context, c arm.Client, app string, now time.Time, filter string, names ...string) (map[string]Metric, error) {
	if err := CheckName(app); err != nil {
		return nil, err
	}
	now = now.UTC()
	q := url.Values{
		"metricnames": {strings.Join(names, ",")},
		"aggregation": {"Average,Maximum,Total"},
		"interval":    {"FULL"},
		"timespan":    {now.Add(-time.Hour).Format(time.RFC3339) + "/" + now.Format(time.RFC3339)},
	}
	if filter != "" {
		q.Set("$filter", filter)
	}
	var out struct {
		Value []struct {
			Name struct {
				Value string `json:"value"`
			} `json:"name"`
			ErrorCode  string `json:"errorCode"`
			Timeseries []struct {
				Data []Metric `json:"data"`
			} `json:"timeseries"`
		} `json:"value"`
	}
	if err := c.Query(ctx, http.MethodGet, "/providers/Microsoft.App/containerApps/"+app+"/providers/Microsoft.Insights/metrics", metricsVersion, q, &out); err != nil {
		return nil, err
	}
	got := map[string]Metric{}
	for _, m := range out.Value {
		if m.ErrorCode != "" && m.ErrorCode != "Success" {
			return nil, fmt.Errorf("metric %s of %s: %s", m.Name.Value, app, m.ErrorCode)
		}
		if len(m.Timeseries) > 0 && len(m.Timeseries[0].Data) > 0 {
			got[m.Name.Value] = m.Timeseries[0].Data[0]
		}
	}
	return got, nil
}
