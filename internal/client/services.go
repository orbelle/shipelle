package client

import (
	"context"
	"io"
	"net/http"
	"net/url"

	"github.com/orbelle/shipelle/internal/secretname"
)

type Service struct {
	Name     string      `json:"name"`
	URL      string      `json:"url"`
	Audience string      `json:"audience"`
	Vars     []string    `json:"vars"`
	Routes   []DataRoute `json:"routes"`
	Datasets []string    `json:"datasets"`
	Markdown string      `json:"markdown,omitempty"`
	Error    string      `json:"error,omitempty"`
}

type ServiceList struct {
	Env      string    `json:"env"`
	Services []Service `json:"services"`
}

type ServicePage struct {
	Env     string  `json:"env"`
	Service Service `json:"service"`
}

type ServiceDataset struct {
	Env      string      `json:"env"`
	Service  string      `json:"service"`
	Dataset  string      `json:"dataset"`
	Routes   []DataRoute `json:"routes"`
	Markdown string      `json:"markdown"`
}

func servicePath(service string, rest ...string) string {
	p := "/v1/services"
	if service != "" {
		p += "/" + url.PathEscape(service)
	}
	for _, r := range rest {
		p += "/" + url.PathEscape(r)
	}
	return p
}

func (c Client) Services(ctx context.Context) (ServiceList, error) {
	var out ServiceList
	if err := c.dataRead(ctx, servicePath(""), &out); err != nil {
		return out, err
	}
	if out.Services == nil {
		out.Services = []Service{}
	}
	return out, nil
}

func (c Client) Service(ctx context.Context, service string) (ServicePage, error) {
	var out ServicePage
	if err := secretname.CheckApp(service); err != nil {
		return out, err
	}
	err := c.dataRead(ctx, servicePath(service), &out)
	return out, err
}

func (c Client) ServiceDataset(ctx context.Context, service, dataset string) (ServiceDataset, error) {
	var out ServiceDataset
	if err := secretname.CheckApp(service); err != nil {
		return out, err
	}
	err := c.dataRead(ctx, servicePath(service, dataset), &out)
	return out, err
}

func (c Client) AttachService(ctx context.Context, service, dataset, app, role string) (DatabaseResult, error) {
	if err := secretname.CheckApp(app); err != nil {
		return nil, err
	}
	return c.dbCall(ctx, servicePath(service, "attach"), map[string]string{"app": app, "dataset": dataset, "role": role})
}

func (c Client) DetachService(ctx context.Context, service, dataset, app string) (DatabaseResult, error) {
	if err := secretname.CheckApp(app); err != nil {
		return nil, err
	}
	return c.dbCall(ctx, servicePath(service, "detach"), map[string]string{"app": app, "dataset": dataset})
}

var ProxiedHeaders = []string{"Accept", "Content-Type"}

func (c Client) Proxy(ctx context.Context, service, app, method, pathAndQuery string, header http.Header, body io.Reader) (*http.Response, error) {
	if err := secretname.CheckApp(service); err != nil {
		return nil, err
	}
	if err := secretname.CheckApp(app); err != nil {
		return nil, err
	}
	tok, err := c.Tokens.Token(ctx)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, method, c.URL+"/v1/proxy/"+url.PathEscape(service)+"/"+url.PathEscape(app)+pathAndQuery, body)
	if err != nil {
		return nil, err
	}
	for _, h := range ProxiedHeaders {
		if v := header.Get(h); v != "" {
			req.Header.Set(h, v)
		}
	}
	req.Header.Set("Authorization", "Bearer "+tok)
	hc := c.HTTP
	if hc == nil {
		hc = http.DefaultClient
	}
	return hc.Do(req)
}
