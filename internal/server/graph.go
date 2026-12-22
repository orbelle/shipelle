package server

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/orbelle/shipelle/internal/auth"
)

const (
	GraphScope      = "https://graph.microsoft.com/.default"
	DefaultGraphURL = "https://graph.microsoft.com"
)

var guid = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

type Graph struct {
	URL    string
	Tokens auth.TokenSource
	HTTP   *http.Client
}

type passwordCredential struct {
	KeyID       string    `json:"keyId"`
	DisplayName string    `json:"displayName"`
	EndDateTime time.Time `json:"endDateTime"`
	SecretText  string    `json:"secretText,omitempty"`
}

type graphApplication struct {
	ID                  string               `json:"id"`
	Web                 map[string]any       `json:"web"`
	PasswordCredentials []passwordCredential `json:"passwordCredentials"`
}

func (g Graph) call(ctx context.Context, method, target string, body, out any) error {
	tok, err := g.Tokens.Token(ctx)
	if err != nil {
		return fmt.Errorf("graph token: %w", err)
	}
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, target, rd)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+tok)
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	hc := g.HTTP
	if hc == nil {
		hc = http.DefaultClient
	}
	resp, err := hc.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		st := &graphStatus{Code: resp.StatusCode, msg: fmt.Sprintf("graph %s: %s: %s", method, resp.Status, strings.TrimSpace(string(raw)))}
		var ge struct {
			Error struct {
				Code    string `json:"code"`
				Message string `json:"message"`
			} `json:"error"`
		}
		if json.Unmarshal(raw, &ge) == nil {
			st.ErrCode, st.ErrMessage = ge.Error.Code, ge.Error.Message
		}
		st.Token = claimsOf(tok)
		return st
	}
	if out != nil && resp.StatusCode != http.StatusNoContent {
		return json.NewDecoder(io.LimitReader(resp.Body, 256*1024)).Decode(out)
	}
	return nil
}

type graphStatus struct {
	Code       int
	ErrCode    string
	ErrMessage string
	Token      TokenFacts
	msg        string
}

type TokenFacts struct {
	Audience string   `json:"aud,omitempty"`
	AppID    string   `json:"appid,omitempty"`
	OID      string   `json:"oid,omitempty"`
	Roles    []string `json:"roles,omitempty"`
	Issued   int64    `json:"iat,omitempty"`
	Expires  int64    `json:"exp,omitempty"`
}

func claimsOf(token string) TokenFacts {
	var f TokenFacts
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return f
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return f
	}
	_ = json.Unmarshal(raw, &f)
	return f
}

func graphRefusal(err error) []any {
	var st *graphStatus
	if !errors.As(err, &st) {
		return nil
	}
	out := []any{"graph_status", st.Code, "graph_code", st.ErrCode, "graph_message", st.ErrMessage,
		"token_aud", st.Token.Audience, "token_appid", st.Token.AppID, "token_oid", st.Token.OID, "token_roles", st.Token.Roles}
	if st.Token.Issued > 0 {
		out = append(out, "token_issued", time.Unix(st.Token.Issued, 0).UTC().Format(time.RFC3339))
	}
	if st.Token.Expires > 0 {
		out = append(out, "token_expires", time.Unix(st.Token.Expires, 0).UTC().Format(time.RFC3339))
	}
	return out
}

func (e *graphStatus) Error() string {
	return e.msg
}

func graphDenied(err error) bool {
	var st *graphStatus
	return errors.As(err, &st) && (st.Code == http.StatusUnauthorized || st.Code == http.StatusForbidden)
}

var errNoPerson = errors.New("no such person")

func (g Graph) person(ctx context.Context, signIn string) (string, error) {
	if strings.ContainsAny(signIn, "'\"") || !strings.Contains(signIn, "@") {
		return "", fmt.Errorf("graph: %q is not a sign-in address", signIn)
	}
	filter := "mail eq '" + signIn + "' or userPrincipalName eq '" + signIn + "'"
	q := "$filter=" + strings.ReplaceAll(url.QueryEscape(filter), "+", "%20") + "&$select=id,mail,userPrincipalName"
	var res struct {
		Value []struct {
			ID   string `json:"id"`
			Mail string `json:"mail"`
			UPN  string `json:"userPrincipalName"`
		} `json:"value"`
	}
	if err := g.call(ctx, http.MethodGet, g.URL+"/v1.0/users?"+q, nil, &res); err != nil {
		return "", err
	}
	var ids []string
	for _, u := range res.Value {
		if guid.MatchString(u.ID) && (strings.EqualFold(u.Mail, signIn) || strings.EqualFold(u.UPN, signIn)) {
			ids = append(ids, u.ID)
		}
	}
	switch len(ids) {
	case 0:
		return "", errNoPerson
	case 1:
		return ids[0], nil
	}
	return "", fmt.Errorf("graph: %d people sign in as %s", len(ids), signIn)
}

func (g Graph) application(ctx context.Context, appID string) (graphApplication, error) {
	if !guid.MatchString(appID) {
		return graphApplication{}, fmt.Errorf("graph: %q is not an application id", appID)
	}
	var app graphApplication
	err := g.call(ctx, http.MethodGet, g.URL+"/v1.0/applications(appId='"+appID+"')?$select=id,web,passwordCredentials", nil, &app)
	if err == nil && !guid.MatchString(app.ID) {
		err = fmt.Errorf("graph: application %s has no object id", appID)
	}
	return app, err
}

func redirectURIs(web map[string]any) []string {
	raw, _ := web["redirectUris"].([]any)
	out := make([]string, 0, len(raw))
	for _, u := range raw {
		if s, ok := u.(string); ok {
			out = append(out, s)
		}
	}
	return out
}

func (g Graph) setRedirects(ctx context.Context, appID string, add, remove []string) (bool, error) {
	app, err := g.application(ctx, appID)
	if err != nil {
		return false, err
	}
	web := app.Web
	if web == nil {
		web = map[string]any{}
	}
	adding := map[string]bool{}
	for _, u := range add {
		if u != "" {
			adding[u] = true
		}
	}
	drop := map[string]bool{}
	for _, u := range remove {
		if !adding[u] {
			drop[u] = true
		}
	}
	uris := redirectURIs(web)
	next := make([]string, 0, len(uris)+1)
	have := map[string]bool{}
	changed := false
	for _, u := range uris {
		if drop[u] {
			changed = true
			continue
		}
		have[u] = true
		next = append(next, u)
	}
	for _, u := range add {
		if u != "" && !have[u] {
			have[u] = true
			next = append(next, u)
			changed = true
		}
	}
	if !changed {
		return false, nil
	}
	web["redirectUris"] = next
	delete(web, "redirectUriSettings")
	if err := g.call(ctx, http.MethodPatch, g.URL+"/v1.0/applications/"+app.ID, map[string]any{"web": web}, nil); err != nil {
		return false, err
	}
	return true, nil
}

func (g Graph) addPassword(ctx context.Context, objectID, name string, end time.Time) (passwordCredential, error) {
	var cred passwordCredential
	body := map[string]any{"passwordCredential": map[string]any{"displayName": name, "endDateTime": end.UTC().Format(time.RFC3339)}}
	if err := g.call(ctx, http.MethodPost, g.URL+"/v1.0/applications/"+objectID+"/addPassword", body, &cred); err != nil {
		return passwordCredential{}, err
	}
	if cred.SecretText == "" || !guid.MatchString(cred.KeyID) {
		return passwordCredential{}, fmt.Errorf("graph addPassword returned no secret")
	}
	return cred, nil
}

func (g Graph) removePassword(ctx context.Context, objectID, keyID string) error {
	if !guid.MatchString(keyID) {
		return fmt.Errorf("graph: %q is not a key id", keyID)
	}
	return g.call(ctx, http.MethodPost, g.URL+"/v1.0/applications/"+objectID+"/removePassword", map[string]string{"keyId": keyID}, nil)
}

func (g Graph) RemoveRedirect(ctx context.Context, appID string, uris ...string) (bool, error) {
	return g.setRedirects(ctx, appID, nil, uris)
}

func (g Graph) ReplaceRedirect(ctx context.Context, appID, uri string, stale []string) (bool, error) {
	return g.setRedirects(ctx, appID, []string{uri}, stale)
}

func (g Graph) SetRedirects(ctx context.Context, appID string, uris, stale []string) (bool, error) {
	return g.setRedirects(ctx, appID, uris, stale)
}
