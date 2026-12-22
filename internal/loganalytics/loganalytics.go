package loganalytics

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"

	"github.com/orbelle/shipelle/internal/auth"
)

const Endpoint = "https://api.loganalytics.io"

var ErrNoLogs = errors.New("no console logs in the workspace yet")

var workspaceID = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

type Client struct {
	BaseURL string
	Tokens  auth.TokenSource
	HTTP    *http.Client
}

type Row map[string]any

func (c Client) Query(ctx context.Context, workspace, kql string) ([]Row, error) {
	if !workspaceID.MatchString(workspace) {
		return nil, fmt.Errorf("workspace id %q is not a GUID", workspace)
	}
	tok, err := c.Tokens.Token(ctx)
	if err != nil {
		return nil, err
	}
	body, err := json.Marshal(map[string]string{"query": kql})
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.BaseURL+"/v1/workspaces/"+workspace+"/query", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+tok)
	req.Header.Set("Content-Type", "application/json")
	hc := c.HTTP
	if hc == nil {
		hc = http.DefaultClient
	}
	resp, err := hc.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusUnauthorized:
		return nil, auth.ErrSignedOut
	case http.StatusForbidden:
		return nil, fmt.Errorf("no access to the env's Log Analytics workspace: ask the operator for Log Analytics Reader")
	case http.StatusBadRequest:
		if strings.Contains(string(raw), "Failed to resolve table") {
			return nil, ErrNoLogs
		}
		fallthrough
	default:
		return nil, fmt.Errorf("log query: %s: %s", resp.Status, strings.TrimSpace(string(raw[:min(len(raw), 512)])))
	}
	var out struct {
		Tables []struct {
			Columns []struct {
				Name string `json:"name"`
			} `json:"columns"`
			Rows [][]any `json:"rows"`
		} `json:"tables"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, err
	}
	if len(out.Tables) == 0 {
		return nil, nil
	}
	t := out.Tables[0]
	rows := make([]Row, 0, len(t.Rows))
	for _, r := range t.Rows {
		row := Row{}
		for i, col := range t.Columns {
			if i < len(r) {
				row[col.Name] = r[i]
			}
		}
		rows = append(rows, row)
	}
	return rows, nil
}
