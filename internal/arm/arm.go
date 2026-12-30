package arm

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/orbelle/shipelle/internal/auth"
	"github.com/orbelle/shipelle/internal/env"
)

const Endpoint = "https://management.azure.com"

const (
	maxRefusal     = 64 * 1024
	maxRefusalText = 512
)

var ErrNotFound = errors.New("not found")

var ErrNoAccess = errors.New("no access")

type Client struct {
	BaseURL string
	Scope   env.Scope
	Tokens  auth.TokenSource
	HTTP    *http.Client
}

func (c Client) Get(ctx context.Context, rel, apiVersion string, out any) error {
	_, err := c.Do(ctx, http.MethodGet, rel, apiVersion, nil, out)
	return err
}

func (c Client) Do(ctx context.Context, method, rel, apiVersion string, body, out any) (int, error) {
	p, err := c.Scope.Path(rel)
	if err != nil {
		return 0, err
	}
	return c.request(ctx, method, c.BaseURL+p+"?api-version="+url.QueryEscape(apiVersion), p, body, out)
}

func (c Client) Query(ctx context.Context, method, rel, apiVersion string, query url.Values, out any) error {
	p, err := c.Scope.Path(rel)
	if err != nil {
		return err
	}
	_, err = c.request(ctx, method, c.BaseURL+p+"?api-version="+url.QueryEscape(apiVersion)+"&"+strings.ReplaceAll(query.Encode(), "+", "%20"), p, nil, out)
	return err
}

type listPage struct {
	Value    []json.RawMessage
	NextLink string
}

func (p *listPage) UnmarshalJSON(b []byte) error {
	if bytes.HasPrefix(bytes.TrimSpace(b), []byte("[")) {
		return json.Unmarshal(b, &p.Value)
	}
	var page struct {
		Value    []json.RawMessage `json:"value"`
		NextLink string            `json:"nextLink"`
	}
	err := json.Unmarshal(b, &page)
	p.Value, p.NextLink = page.Value, page.NextLink
	return err
}

func (c Client) List(ctx context.Context, rel, apiVersion string, each func(json.RawMessage) error) error {
	p, err := c.Scope.Path(rel)
	if err != nil {
		return err
	}
	next := c.BaseURL + p + "?api-version=" + url.QueryEscape(apiVersion)
	for next != "" {
		var page listPage
		if _, err := c.request(ctx, http.MethodGet, next, p, nil, &page); err != nil {
			return err
		}
		for _, v := range page.Value {
			if err := each(v); err != nil {
				return err
			}
		}
		next = ""
		if page.NextLink != "" {
			if err := c.inScope(page.NextLink); err != nil {
				return err
			}
			next = page.NextLink
		}
	}
	return nil
}

func (c Client) inScope(link string) error {
	u, err := url.Parse(link)
	if err != nil {
		return fmt.Errorf("nextLink %q: %v", link, err)
	}
	base, err := url.Parse(c.BaseURL)
	if err != nil {
		return err
	}
	id := strings.ToLower(base.Path+c.Scope.ID()) + "/"
	if !SameOrigin(u, base) || !strings.HasPrefix(strings.ToLower(u.Path)+"/", id) {
		return fmt.Errorf("nextLink %q leaves env %s", unsigned(u), c.Scope.Name)
	}
	return nil
}

var (
	azureLocation  = regexp.MustCompile(`^[a-z0-9]+$`)
	operationKinds = []string{"containerappoperationstatuses", "containerappoperationresults", "containerappsjoboperationstatuses", "containerappsjoboperationresults"}
	operationID    = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
)

func (c Client) operationInScope(link string) error {
	if c.inScope(link) == nil {
		return nil
	}
	u, err := url.Parse(link)
	if err != nil {
		return fmt.Errorf("async operation: %v", err)
	}
	base, err := url.Parse(c.BaseURL)
	if err != nil {
		return err
	}
	prefix := strings.ToLower(base.Path + "/subscriptions/" + c.Scope.Subscription + "/providers/Microsoft.App/locations/")
	rest, ok := strings.CutPrefix(strings.ToLower(u.Path), prefix)
	parts := strings.Split(rest, "/")
	if ok && u.Scheme == base.Scheme && u.Host == base.Host && u.User == nil && u.Fragment == "" && len(parts) == 3 &&
		azureLocation.MatchString(parts[0]) &&
		slices.Contains(operationKinds, parts[1]) &&
		operationID.MatchString(parts[2]) {
		return nil
	}
	return fmt.Errorf("async operation %q leaves env %s", unsigned(u), c.Scope.Name)
}

func unsigned(u *url.URL) string {
	v := *u
	v.RawQuery, v.Fragment = "", ""
	return v.String()
}

func (c Client) request(ctx context.Context, method, target, p string, body, out any) (int, error) {
	status, _, err := c.send(ctx, method, target, p, body, out)
	return status, err
}

func (c Client) Action(ctx context.Context, method, rel, apiVersion string, body, out any, every time.Duration, tries int) (int, error) {
	p, err := c.Scope.Path(rel)
	if err != nil {
		return 0, err
	}
	status, header, err := c.send(ctx, method, c.BaseURL+p+"?api-version="+url.QueryEscape(apiVersion), p, body, out)
	for i := 0; err == nil && status == http.StatusAccepted && i < tries; i++ {
		loc := header.Get("Azure-AsyncOperation")
		if loc == "" {
			loc = header.Get("Location")
		}
		if loc == "" {
			return status, nil
		}
		if err := c.operationInScope(loc); err != nil {
			return status, fmt.Errorf("async result: %w", err)
		}
		select {
		case <-ctx.Done():
			return status, ctx.Err()
		case <-time.After(every):
		}
		status, header, err = c.send(ctx, http.MethodGet, loc, p, nil, out)
	}
	if err == nil && status == http.StatusAccepted {
		return status, fmt.Errorf("%s %s: Azure has not finished after %d checks", method, p, tries)
	}
	return status, err
}

type Outcome struct {
	State   string `json:"state"`
	Code    string `json:"code,omitempty"`
	Message string `json:"message,omitempty"`
}

func (o Outcome) Failed() bool {
	return strings.EqualFold(o.State, "Failed") || strings.EqualFold(o.State, "Canceled")
}

func (o Outcome) Succeeded() bool {
	return strings.EqualFold(o.State, "Succeeded")
}

func (c Client) Update(ctx context.Context, method, rel, apiVersion string, body, out any, every time.Duration, tries int) (Outcome, error) {
	p, err := c.Scope.Path(rel)
	if err != nil {
		return Outcome{}, err
	}
	status, header, err := c.send(ctx, method, c.BaseURL+p+"?api-version="+url.QueryEscape(apiVersion), p, body, out)
	if err != nil {
		return Outcome{}, err
	}
	loc, async := header.Get("Azure-AsyncOperation"), true
	if loc == "" {
		loc, async = header.Get("Location"), false
	}
	if loc == "" {
		if status == http.StatusAccepted {
			return Outcome{State: "InProgress"}, nil
		}
		return Outcome{State: "Succeeded"}, nil
	}
	if err := c.operationInScope(loc); err != nil {
		return Outcome{}, fmt.Errorf("async result: %w", err)
	}
	for i := 0; i < tries; i++ {
		select {
		case <-ctx.Done():
			return Outcome{}, ctx.Err()
		case <-time.After(every):
		}
		var op struct {
			Status string `json:"status"`
			Error  struct {
				Code    string `json:"code"`
				Message string `json:"message"`
			} `json:"error"`
		}
		st, _, err := c.send(ctx, http.MethodGet, loc, p, nil, &op)
		var se *StatusError
		switch {
		case err != nil && !async && errors.As(err, &se):
			return Outcome{State: "Failed", Code: se.Code, Message: se.Body}, nil
		case err != nil:
			return Outcome{}, err
		case async && op.Status != "" && !strings.EqualFold(op.Status, "InProgress") && !strings.EqualFold(op.Status, "Running"):
			return Outcome{State: op.Status, Code: op.Error.Code, Message: op.Error.Message}, nil
		case !async && st != http.StatusAccepted:
			return Outcome{State: "Succeeded"}, nil
		}
	}
	return Outcome{State: "InProgress"}, nil
}

func (c Client) send(ctx context.Context, method, target, p string, body, out any) (int, http.Header, error) {
	tok, err := c.Tokens.Token(ctx)
	if err != nil {
		return 0, nil, err
	}
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return 0, nil, err
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, target, rd)
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("Authorization", "Bearer "+tok)
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	hc := c.HTTP
	if hc == nil {
		hc = http.DefaultClient
	}
	resp, err := hc.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusOK, http.StatusCreated, http.StatusAccepted, http.StatusNoContent:
		if out != nil && resp.StatusCode != http.StatusNoContent {
			raw, err := io.ReadAll(resp.Body)
			if err != nil {
				return resp.StatusCode, resp.Header, err
			}
			if len(bytes.TrimSpace(raw)) > 0 {
				if err := json.Unmarshal(raw, out); err != nil {
					return resp.StatusCode, resp.Header, err
				}
			}
		}
		return resp.StatusCode, resp.Header, nil
	case http.StatusUnauthorized:
		return resp.StatusCode, resp.Header, auth.ErrSignedOut
	case http.StatusForbidden:
		return resp.StatusCode, resp.Header, fmt.Errorf("%w to %s in env %s: ask the operator for %s access", ErrNoAccess, p, c.Scope.Name, c.Scope.Name)
	case http.StatusNotFound:
		return resp.StatusCode, resp.Header, fmt.Errorf("%s %w", p, ErrNotFound)
	}
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, maxRefusal))
	se := &StatusError{Method: method, Path: p, Status: resp.StatusCode, StatusText: resp.Status, Body: strings.TrimSpace(string(raw[:min(len(raw), maxRefusalText)]))}
	var armErr struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if json.Unmarshal(raw, &armErr) == nil {
		se.Code = armErr.Error.Code
	}
	var invalid struct {
		Errors map[string]json.RawMessage `json:"errors"`
	}
	if json.Unmarshal(raw, &invalid) == nil {
		se.Fields = slices.Sorted(maps.Keys(invalid.Errors))
	}
	return resp.StatusCode, resp.Header, se
}

type StatusError struct {
	Method     string
	Path       string
	Status     int
	StatusText string
	Code       string
	Fields     []string
	Body       string
}

func (e *StatusError) Error() string {
	return fmt.Sprintf("%s %s: %s: %s", e.Method, e.Path, e.StatusText, e.Body)
}
