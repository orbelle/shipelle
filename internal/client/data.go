package client

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"

	"github.com/orbelle/shipelle/internal/secretname"
)

type DataRoute struct {
	Method  string `json:"method"`
	Path    string `json:"path"`
	Summary string `json:"summary"`
}

type DataSet struct {
	Name   string      `json:"name"`
	Routes []DataRoute `json:"routes"`
}

type DataList struct {
	Env      string    `json:"env"`
	Service  string    `json:"service"`
	URL      string    `json:"url"`
	Datasets []DataSet `json:"datasets"`
}

type DataPage struct {
	Env      string      `json:"env"`
	Service  string      `json:"service"`
	Dataset  string      `json:"dataset"`
	Routes   []DataRoute `json:"routes"`
	Markdown string      `json:"markdown"`
}

func dataPath(dataset, action string) string {
	p := "/v1/data"
	if dataset != "" {
		p += "/" + url.PathEscape(dataset)
	}
	if action != "" {
		p += "/" + action
	}
	return p
}

func (c Client) dataRead(ctx context.Context, p string, out any) error {
	resp, err := c.do(ctx, http.MethodGet, p, nil)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		var e struct {
			Error string `json:"error"`
		}
		if json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&e) == nil && e.Error != "" {
			return fmt.Errorf("shipelle server: %s", e.Error)
		}
		return ErrNotFound
	}
	if resp.StatusCode != http.StatusOK {
		return c.serverError(resp)
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 16<<20)).Decode(out); err != nil {
		return fmt.Errorf("shipelle server: unreadable response")
	}
	return nil
}

func (c Client) DataSets(ctx context.Context) (DataList, error) {
	var out DataList
	if err := c.dataRead(ctx, dataPath("", ""), &out); err != nil {
		return out, err
	}
	if out.Datasets == nil {
		out.Datasets = []DataSet{}
	}
	return out, nil
}

func (c Client) DataSet(ctx context.Context, dataset string) (DataPage, error) {
	var out DataPage
	if err := c.dataRead(ctx, dataPath(dataset, ""), &out); err != nil {
		return out, err
	}
	if out.Routes == nil {
		out.Routes = []DataRoute{}
	}
	return out, nil
}

func (c Client) AttachData(ctx context.Context, dataset, app, role string) (DatabaseResult, error) {
	if err := secretname.CheckApp(app); err != nil {
		return nil, err
	}
	return c.dbCall(ctx, dataPath(dataset, "attach"), map[string]string{"app": app, "role": role})
}

func (c Client) DetachData(ctx context.Context, dataset, app string) (DatabaseResult, error) {
	if err := secretname.CheckApp(app); err != nil {
		return nil, err
	}
	return c.dbCall(ctx, dataPath(dataset, "detach"), map[string]string{"app": app})
}
