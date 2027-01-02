package server

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/orbelle/shipelle/internal/dashpb"
	"github.com/orbelle/shipelle/internal/databases"
)

const (
	sourceCheckLimit = 5 * time.Second

	postgresKind = dashpb.DataSourceKind_DATA_SOURCE_KIND_POSTGRES
	redisKind    = dashpb.DataSourceKind_DATA_SOURCE_KIND_REDIS
	bucketKind   = dashpb.DataSourceKind_DATA_SOURCE_KIND_BUCKET
	dataSetKind  = dashpb.DataSourceKind_DATA_SOURCE_KIND_DATA_SET
)

func answerOf(err error) dashpb.Answer {
	if err != nil {
		return dashpb.Answer_ANSWER_NO
	}
	return dashpb.Answer_ANSWER_YES
}

func (s *Server) dashboardDataSources(ctx context.Context) *dashpb.DataSources {
	out := &dashpb.DataSources{}
	var mu sync.Mutex
	var all sync.WaitGroup
	var apps []publishedApp
	listed := s.listApps(ctx, func(a publishedApp) { apps = append(apps, a) })
	slices.SortFunc(apps, func(a, b publishedApp) int { return cmp.Compare(a.Name, b.Name) })
	for kind, read := range map[dashpb.DataSourceKind]func(context.Context, []publishedApp) ([]*dashpb.DataSource, error){
		postgresKind: s.postgresSources, redisKind: s.redisSources, bucketKind: s.bucketSources, dataSetKind: s.dataSetSources,
	} {
		all.Go(func() {
			var list []*dashpb.DataSource
			err := listed
			if err == nil {
				list, err = read(ctx, apps)
			}
			mu.Lock()
			defer mu.Unlock()
			for _, d := range list {
				d.Kind = kind
				out.List = append(out.List, d)
			}
			if err != nil {
				s.sourceWarn(kind, err)
				out.Unread = append(out.Unread, kind)
			}
		})
	}
	all.Wait()
	slices.Sort(out.Unread)
	slices.SortFunc(out.List, func(a, b *dashpb.DataSource) int {
		return cmp.Or(cmp.Compare(a.Kind, b.Kind), cmp.Compare(a.Name, b.Name), cmp.Compare(a.Host, b.Host))
	})
	return out
}

func (s *Server) sourceWarn(kind dashpb.DataSourceKind, err error) {
	s.Log.Warn("dashboard.sources", "env", s.Env, "kind", kind.String(), "error", err.Error())
}

func (s *Server) postgresSources(ctx context.Context, apps []publishedApp) ([]*dashpb.DataSource, error) {
	_, dbs, err := databases.List(ctx, s.ARM)
	if err != nil || len(dbs) == 0 {
		return nil, err
	}
	server, answer := s.postgresAnswer(ctx)
	var out []*dashpb.DataSource
	for _, db := range dbs {
		d := &dashpb.DataSource{Name: db.Name, Host: db.Server}
		if strings.EqualFold(db.Server, server) {
			d.Answer = answer
		}
		for _, a := range apps {
			if attachedTo(a.Tags, db.Server, db.Name) {
				d.Apps = append(d.Apps, a.Name)
			}
		}
		out = append(out, d)
	}
	return out, nil
}

func (s *Server) postgresAnswer(ctx context.Context) (string, dashpb.Answer) {
	ctx, cancel := context.WithTimeout(ctx, sourceCheckLimit)
	defer cancel()
	srv, admin, err := s.postgres(ctx)
	if err != nil {
		s.sourceWarn(postgresKind, err)
		return "", dashpb.Answer_ANSWER_UNSPECIFIED
	}
	if _, err = admin.Owner(ctx, srv.admin); err != nil {
		s.sourceWarn(postgresKind, err)
	}
	return srv.name, answerOf(err)
}

func (s *Server) redisSources(ctx context.Context, apps []publishedApp) ([]*dashpb.DataSource, error) {
	if s.Redis.URL == "" {
		return nil, nil
	}
	d := &dashpb.DataSource{Name: "redis", Answer: s.redisAnswer(ctx)}
	stored, err := s.Vault.List(ctx, "")
	if err != nil {
		return []*dashpb.DataSource{d}, err
	}
	for _, a := range apps {
		if !slices.Contains(stored, bucketSecret(a.Name, redisURLVar)) {
			continue
		}
		own, _, err := s.redisSecrets(ctx, a.Name)
		if err != nil {
			return []*dashpb.DataSource{d}, err
		}
		if slices.Contains(own, redisURLVar) {
			d.Apps = append(d.Apps, a.Name)
		}
	}
	return []*dashpb.DataSource{d}, nil
}

func (s *Server) redisAnswer(ctx context.Context) dashpb.Answer {
	ctx, cancel := context.WithTimeout(ctx, sourceCheckLimit)
	defer cancel()
	admin, err := s.redis(ctx)
	if err != nil {
		s.sourceWarn(redisKind, err)
		return dashpb.Answer_ANSWER_UNSPECIFIED
	}
	if err = admin.Ping(ctx); err != nil {
		s.sourceWarn(redisKind, err)
	}
	return answerOf(err)
}

func (s *Server) bucketSources(ctx context.Context, _ []publishedApp) ([]*dashpb.DataSource, error) {
	if s.Storage.Account == "" {
		return nil, nil
	}
	acct, err := s.storageAccount(ctx)
	if err != nil {
		return nil, err
	}
	buckets, err := s.ownBuckets(ctx, acct.Name)
	if err != nil || len(buckets) == 0 {
		return nil, err
	}
	err = s.storageAnswers(ctx, acct)
	if err != nil {
		s.sourceWarn(bucketKind, err)
	}
	var out []*dashpb.DataSource
	for _, b := range buckets {
		d := &dashpb.DataSource{Name: b.Name, Host: acct.Name, Answer: answerOf(err)}
		if b.App != "" {
			d.Apps = []string{b.App}
		}
		out = append(out, d)
	}
	return out, nil
}

func (s *Server) storageAnswers(ctx context.Context, acct storageAccount) error {
	ctx, cancel := context.WithTimeout(ctx, sourceCheckLimit)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, acct.Endpoint+"?comp=list", nil)
	if err != nil {
		return err
	}
	client := s.Storage.HTTP
	if client == nil {
		client = http.DefaultClient
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= http.StatusInternalServerError {
		return fmt.Errorf("storage account %s answered %s", acct.Name, resp.Status)
	}
	return nil
}

func (s *Server) dataSetSources(ctx context.Context, apps []publishedApp) ([]*dashpb.DataSource, error) {
	if s.noDataApp() != nil {
		return nil, nil
	}
	ctx, cancel := context.WithTimeout(ctx, sourceCheckLimit)
	defer cancel()
	base, names, err := s.dataIndex(ctx, Caller{})
	sets := map[string]*dashpb.DataSource{}
	for _, name := range names {
		_, status, perr := s.dataPage(ctx, Caller{}, base, "/docs/"+name)
		if perr == nil && status != http.StatusOK {
			perr = fmt.Errorf("the data service %s answered %d for data set %s", s.Data.App, status, name)
		}
		if perr != nil {
			s.sourceWarn(dataSetKind, perr)
		}
		sets[name] = &dashpb.DataSource{Name: name, Host: s.Data.App, Answer: answerOf(perr)}
	}
	for _, a := range apps {
		for _, c := range parseDataSets(a.Tags[dataSetsTag]) {
			attached, answer := []string{c.Dataset}, dashpb.Answer_ANSWER_NO
			if c.Dataset == wholeService {
				attached = names
				if len(names) == 0 {
					attached, answer = []string{s.Data.App}, answerOf(err)
				}
			}
			for _, name := range attached {
				if sets[name] == nil {
					sets[name] = &dashpb.DataSource{Name: name, Host: s.Data.App, Answer: answer, Unlisted: true}
				}
				if d := sets[name]; !slices.Contains(d.Apps, a.Name) {
					d.Apps = append(d.Apps, a.Name)
				}
			}
		}
	}
	var out []*dashpb.DataSource
	for _, d := range sets {
		out = append(out, d)
	}
	var u *dataUnavailable
	if errors.As(err, &u) && u.status == http.StatusNotFound {
		err = nil
	}
	return out, err
}

func (d DashActions) ShownSources(c *dashpb.Caller, all *dashpb.DataSources) (*dashpb.DataSources, error) {
	if err := d.within(c, "datasources.list", target{about: aboutEnv, open: true}); err != nil {
		return nil, err
	}
	caller := Caller{Apps: d.S.limitOf(c.GetName())}
	if caller.Apps == nil {
		return all, nil
	}
	out := &dashpb.DataSources{Unread: all.GetUnread(), Pending: all.GetPending(), CollectedUnixMs: all.GetCollectedUnixMs(), Version: all.GetVersion(), Error: all.GetError()}
	for _, src := range all.GetList() {
		inside := slices.DeleteFunc(slices.Clone(src.GetApps()), caller.outside)
		forAll := src.GetKind() == redisKind || src.GetKind() == dataSetKind && !src.GetUnlisted()
		if len(inside) > 0 || forAll {
			out.List = append(out.List, &dashpb.DataSource{Kind: src.GetKind(), Name: src.GetName(), Host: src.GetHost(), Answer: src.GetAnswer(), Apps: inside, Unlisted: src.GetUnlisted()})
		}
	}
	return out, nil
}
