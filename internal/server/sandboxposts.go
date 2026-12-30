package server

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/orbelle/shipelle/internal/appconfig"
	"github.com/orbelle/shipelle/internal/sandboxes"
)

const (
	imagePost   = "disk image"
	sandboxPost = "sandbox"
	latePost    = 30 * time.Minute
)

type postKey struct{ kind, revision string }

type openPost struct {
	app     string
	secrets []string
	done    chan struct{}
	id      string
	err     error
	dropped bool
}

type openPosts struct {
	mu  sync.Mutex
	all map[postKey]*openPost
}

func (o *openPosts) get(kind, revision string) *openPost {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.all[postKey{kind, revision}]
}

func (o *openPosts) forget(key postKey) {
	o.mu.Lock()
	defer o.mu.Unlock()
	delete(o.all, key)
}

func (o *openPosts) wanted(kind, revision string) bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	p := o.all[postKey{kind, revision}]
	return p != nil && !p.dropped
}

func (o *openPosts) drop(kind, revision string) (id string, open bool) {
	o.mu.Lock()
	defer o.mu.Unlock()
	p := o.all[postKey{kind, revision}]
	if p == nil {
		return "", false
	}
	select {
	case <-p.done:
		return p.id, false
	default:
		p.dropped = true
		return "", true
	}
}

func (o *openPosts) end(p *openPost, id string, err error) (dropped bool) {
	o.mu.Lock()
	defer o.mu.Unlock()
	p.id, p.err = id, err
	close(p.done)
	return p.dropped
}

func (p *openPost) wait(until time.Time) (string, error) {
	select {
	case <-p.done:
		return p.id, p.err
	case <-time.After(time.Until(until)):
		return "", fmt.Errorf("%w in time: Azure has not answered the request for it", errNotYet)
	}
}

func (s *Server) postOnce(ctx context.Context, kind, app, revision string, secrets []string, left time.Duration, post func(context.Context) (string, error)) *openPost {
	key := postKey{kind, revision}
	s.posts.mu.Lock()
	defer s.posts.mu.Unlock()
	if p := s.posts.all[key]; p != nil {
		return p
	}
	p := &openPost{app: app, secrets: secrets, done: make(chan struct{})}
	s.posts.all[key] = p
	go func() {
		limited, cancel := context.WithTimeout(ctx, left+latePost)
		defer cancel()
		id, err := post(limited)
		if err == nil && id == "" {
			err = errors.New("Azure gave the " + kind + " no id")
		}
		if s.posts.end(p, id, err) {
			s.dropLate(ctx, key, p)
			s.posts.forget(key)
			return
		}
		time.AfterFunc(latePost, func() { s.posts.forget(key) })
	}()
	return p
}

func (s *Server) dropLate(ctx context.Context, key postKey, p *openPost) {
	ids, diskIDs := map[string]bool{}, map[string]bool{}
	if p.id != "" && key.kind == imagePost {
		diskIDs[p.id] = true
	} else if p.id != "" {
		ids[p.id] = true
	}
	_, err := s.removeRevision(ctx, p.app, key.revision, ids, diskIDs)
	fields := []any{"app", p.app, "type", appconfig.TypeSandbox, "revision", key.revision, "late", key.kind}
	if err = errors.Join(p.err, err); err != nil {
		s.Log.Error("app.deploy.late", append(fields, "error", "what Azure made of it after the deploy failed may be left, until the next deploy or destroy of the app: "+err.Error())...)
		return
	}
	s.Log.Info("app.deploy.late", append(fields, "removed", true)...)
}

func (s *Server) LogOpenPosts() {
	s.posts.mu.Lock()
	defer s.posts.mu.Unlock()
	for key, p := range s.posts.all {
		select {
		case <-p.done:
			if !p.dropped {
				continue
			}
		default:
		}
		s.Log.Error("app.deploy.late", "app", p.app, "type", appconfig.TypeSandbox, "revision", key.revision, "late", key.kind, "error", "the server stops while Azure makes it: it may be left, until the next deploy or destroy of the app")
	}
}

func (s *Server) removeRevision(ctx context.Context, app, revision string, ids, diskIDs map[string]bool) (kept string, err error) {
	boxes, err := s.sandboxesOf(ctx, app)
	images, ierr := s.Sandboxes.ImagesOf(ctx, app)
	for _, b := range boxes {
		if rev := b.Labels[sandboxes.RevisionLabel]; rev == revision {
			ids[b.ID] = true
		} else if rev > kept {
			kept = rev
		}
	}
	for _, d := range images {
		if d.Labels[sandboxes.RevisionLabel] == revision {
			diskIDs[d.ID] = true
		}
	}
	return kept, errors.Join(err, shown(ctx, ierr), s.removeSandboxes(ctx, ids, diskIDs))
}
