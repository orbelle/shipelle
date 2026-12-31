package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/orbelle/shipelle/internal/arm"
	"github.com/orbelle/shipelle/internal/pgadmin"
)

const (
	kindApp      = "app"
	kindBucket   = "bucket"
	kindDatabase = "database"
	kindSignIn   = "registry sign-in"
	kindScopeMap = "scope map"

	registriesPath = "/providers/Microsoft.ContainerRegistry/registries/"
)

type item struct {
	Kind string `json:"kind"`
	Name string `json:"name"`
}

type journal struct {
	path   string
	Server string `json:"server"`
	Items  []item `json:"items"`
}

func readJournal(path, server string) (*journal, bool, error) {
	j := &journal{path: path, Server: server}
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return j, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	if err := json.Unmarshal(b, j); err != nil {
		return nil, false, fmt.Errorf("%s cannot be read: %w", path, err)
	}
	if j.Server != server {
		return nil, false, fmt.Errorf("the record %s is about %s", path, j.Server)
	}
	return j, true, nil
}

func (j *journal) save() error {
	b, err := json.MarshalIndent(j, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(j.path), 0o700); err != nil {
		return err
	}
	next := j.path + ".new"
	if err := os.WriteFile(next, b, 0o600); err != nil {
		return err
	}
	return os.Rename(next, j.path)
}

func (j *journal) add(i item) error {
	if slices.Contains(j.Items, i) {
		return nil
	}
	j.Items = append(j.Items, i)
	if err := j.save(); err != nil {
		return fmt.Errorf("the record of what is made cannot be written: %w", err)
	}
	return nil
}

func (t *try) registryPath() string {
	name, _, _ := strings.Cut(t.registry, ".")
	return registriesPath + name
}

func (t *try) limitScopeMaps(ctx context.Context) ([]string, error) {
	var out []string
	err := t.arm.List(ctx, t.registryPath()+"/scopeMaps", registryAPI, func(raw json.RawMessage) error {
		var m item
		if err := json.Unmarshal(raw, &m); err != nil {
			return err
		}
		if strings.HasPrefix(m.Name, "shipelle-limit-") {
			out = append(out, m.Name)
		}
		return nil
	})
	return out, err
}

func (t *try) keepScopeMapOf(ctx context.Context, signIn string) {
	var token struct {
		Properties struct {
			ScopeMapID string `json:"scopeMapId"`
		} `json:"properties"`
	}
	if t.arm.Get(ctx, t.registryPath()+"/tokens/"+signIn, registryAPI, &token) != nil {
		return
	}
	id := token.Properties.ScopeMapID
	name := id[strings.LastIndex(id, "/")+1:]
	if !t.knowsScopeMaps || !strings.HasPrefix(name, "shipelle-limit-") || slices.Contains(t.scopeMapsBefore, name) {
		return
	}
	if err := t.journal.add(item{kindScopeMap, name}); err != nil {
		t.report.lose(err.Error())
	}
}

func (t *try) removeAll(ctx context.Context) (left int) {
	order := []string{kindBucket, kindApp, kindDatabase, kindSignIn, kindScopeMap}
	var kept []item
	for _, kind := range order {
		for _, i := range t.journal.Items {
			if i.Kind != kind {
				continue
			}
			t.out.line("removing the %s %s", i.Kind, i.Name)
			if err := t.remove(ctx, i); err != nil {
				t.out.line("COULD NOT REMOVE the %s %s: %s", i.Kind, i.Name, oneLine(err.Error()))
				kept = append(kept, i)
				continue
			}
		}
	}
	t.journal.Items = kept
	if len(kept) == 0 {
		if err := os.Remove(t.journal.path); err != nil && !errors.Is(err, fs.ErrNotExist) {
			t.out.line("COULD NOT REMOVE the record %s: %s", t.journal.path, err)
			return 1
		}
		t.out.line("all that is in the record of this script is removed")
		return 0
	}
	if err := t.journal.save(); err != nil {
		t.out.line("%s", err)
	}
	t.out.line("%d things are left. Run the script again with --remove", len(kept))
	return len(kept)
}

func databaseRoles(db string) []string {
	var out []string
	for _, role := range pgadmin.Roles {
		out = append(out, `"`+pgadmin.Group(db, role)+`"`)
	}
	return out
}

func gone(err error) error {
	if errors.Is(err, arm.ErrNotFound) {
		return nil
	}
	return err
}

func (t *try) remove(ctx context.Context, i item) error {
	switch i.Kind {
	case kindApp:
		if !t.mine(i.Name) {
			return errors.New("the record names an app that is not one of this script")
		}
		return t.removed(ctx, "/v1/apps/"+i.Name, map[string]string{"confirm": i.Name})
	case kindBucket:
		if !t.mine(i.Name) {
			return errors.New("the record names a bucket that is not one of this script")
		}
		err := t.removed(ctx, "/v1/storage/"+i.Name, nil)
		if list := t.call(ctx, t.admin, http.MethodGet, "/v1/storage", nil); err != nil && list.status == http.StatusConflict && err.Error() == list.String() {
			return nil
		}
		return err
	case kindDatabase:
		return t.removeDatabase(ctx, i.Name)
	case kindSignIn:
		if !strings.HasPrefix(i.Name, "shipellepush-") {
			return errors.New("the record names a registry token that is not one of the server")
		}
		_, err := t.arm.Do(ctx, http.MethodDelete, t.registryPath()+"/tokens/"+i.Name, registryAPI, nil, nil)
		return gone(err)
	case kindScopeMap:
		if !strings.HasPrefix(i.Name, "shipelle-limit-") {
			return errors.New("the record names a scope map that is not one of a limit")
		}
		_, err := t.arm.Do(ctx, http.MethodDelete, t.registryPath()+"/scopeMaps/"+i.Name, registryAPI, nil, nil)
		return gone(err)
	}
	return errors.New("the record names a kind that this script does not make")
}

func (t *try) removed(ctx context.Context, path string, body any) error {
	var r reply
	t.until(ctx, 2*time.Minute, 15*time.Second, func() bool {
		r = t.call(ctx, t.admin, http.MethodDelete, path, body)
		return r.ok() || r.status == http.StatusNotFound
	})
	if r.ok() || r.status == http.StatusNotFound {
		return nil
	}
	if r.err != nil {
		return r.err
	}
	return errors.New(r.String())
}

func (t *try) removeDatabase(ctx context.Context, db string) error {
	if db != t.dbIn() && db != t.dbOut() {
		return errors.New("the record names a database that is not one of this script")
	}
	server, err := t.databaseServer(ctx, db)
	if err != nil || server == "" {
		return err
	}
	if _, err = t.arm.Do(ctx, http.MethodDelete, postgresPath+server+"/databases/"+db, postgresAPI, nil, nil); gone(err) != nil {
		return err
	}
	t.out.line("COULD NOT REMOVE the Postgres roles of the database %s: the server has no command for it. An administrator of Postgres runs: DROP ROLE %s;", db, strings.Join(databaseRoles(db), ", "))
	return nil
}

func (t *try) databaseServer(ctx context.Context, db string) (string, error) {
	r := t.call(ctx, t.admin, http.MethodGet, "/v1/databases", nil)
	if !r.ok() {
		return "", errors.New("the databases cannot be listed: " + r.String())
	}
	for _, d := range rows(r, "databases") {
		if d["name"] == db {
			server, _ := d["server"].(string)
			return server, nil
		}
	}
	return "", nil
}

func rows(r reply, key string) []map[string]any {
	list, _ := r.body[key].([]any)
	var out []map[string]any
	for _, v := range list {
		if m, ok := v.(map[string]any); ok {
			out = append(out, m)
		}
	}
	return out
}
