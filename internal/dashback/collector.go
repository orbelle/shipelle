package dashback

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"log/slog"
	"sort"
	"sync"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/orbelle/shipelle/internal/dashpb"
)

const (
	DefaultEvery = 30 * time.Second
	MinEvery     = 10 * time.Second
	DefaultGap   = 5 * time.Second
	collectLimit = 2 * time.Minute
	subBuffer    = 16
)

type Source func(ctx context.Context) ([]*dashpb.AppDetail, error)

type Entry struct {
	Detail *dashpb.AppDetail
	Hash   string
}

type State struct {
	Apps        map[string]Entry
	CollectedAt time.Time
	Version     uint64
}

type Collection struct {
	ID       uint64
	Reason   string
	Started  time.Time
	Finished time.Time
	Apps     int
	Changed  []Entry
	Removed  []string
	Err      string
	Version  uint64
}

type Store interface {
	Load(ctx context.Context) (State, error)
	Save(ctx context.Context, c Collection) error
	Name() string
}

type run struct {
	id   uint64
	done chan struct{}
}

type Collector struct {
	Source      Source
	Sandboxes   func(ctx context.Context) *dashpb.Sandboxes
	DataSources func(ctx context.Context) *dashpb.DataSources
	Store       Store
	Log         *slog.Logger
	Every       time.Duration
	Gap         time.Duration
	Now         func() time.Time

	mu          sync.Mutex
	state       map[string]Entry
	sandboxes   *dashpb.Sandboxes
	sources     *dashpb.DataSources
	collectedAt time.Time
	version     uint64
	lastErr     string
	nextID      uint64
	lastID      uint64
	running     *run
	lastStart   time.Time
	pending     string
	gapTimer    *time.Timer
	subs        map[chan *dashpb.Change]struct{}
	ctx         context.Context
}

func (c *Collector) now() time.Time {
	if c.Now != nil {
		return c.Now()
	}
	return time.Now()
}

func (c *Collector) every() time.Duration {
	switch {
	case c.Every <= 0:
		return DefaultEvery
	case c.Every < MinEvery:
		return MinEvery
	}
	return c.Every
}

func (c *Collector) gap() time.Duration {
	if c.Gap <= 0 {
		return DefaultGap
	}
	return c.Gap
}

func (c *Collector) log() *slog.Logger {
	if c.Log == nil {
		return slog.New(slog.DiscardHandler)
	}
	return c.Log
}

func (c *Collector) Load(ctx context.Context) error {
	st, err := c.Store.Load(ctx)
	c.mu.Lock()
	defer c.mu.Unlock()
	c.state = map[string]Entry{}
	if err != nil {
		return err
	}
	for k, v := range st.Apps {
		c.state[k] = v
	}
	c.collectedAt, c.version = st.CollectedAt, st.Version
	return nil
}

func (c *Collector) Start(ctx context.Context) {
	c.mu.Lock()
	c.ctx = ctx
	if c.state == nil {
		c.state = map[string]Entry{}
	}
	c.mu.Unlock()
	c.Kick("start")
	go func() {
		t := time.NewTicker(c.every())
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				c.Kick("timer")
			}
		}
	}()
}

func (c *Collector) Kick(reason string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.pending == "" {
		c.pending = reason
	}
	c.maybeStartLocked()
}

func (c *Collector) Refresh(reason string) (uint64, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.running != nil {
		return c.running.id, false
	}
	if !c.lastStart.IsZero() && c.now().Sub(c.lastStart) < c.gap() {
		return c.lastID, false
	}
	r := c.startLocked(reason)
	return r.id, true
}

func (c *Collector) Wait(ctx context.Context, id uint64) {
	c.mu.Lock()
	r := c.running
	c.mu.Unlock()
	if r == nil || r.id != id {
		return
	}
	select {
	case <-r.done:
	case <-ctx.Done():
	}
}

func (c *Collector) maybeStartLocked() {
	if c.running != nil || c.pending == "" || c.ctx == nil {
		return
	}
	if !c.lastStart.IsZero() {
		if wait := c.gap() - c.now().Sub(c.lastStart); wait > 0 {
			if c.gapTimer == nil {
				c.gapTimer = time.AfterFunc(wait, func() {
					c.mu.Lock()
					defer c.mu.Unlock()
					c.gapTimer = nil
					c.maybeStartLocked()
				})
			}
			return
		}
	}
	reason := c.pending
	c.pending = ""
	c.startLocked(reason)
}

func (c *Collector) startLocked(reason string) *run {
	c.pending = ""
	c.nextID++
	r := &run{id: c.nextID, done: make(chan struct{})}
	c.running, c.lastID, c.lastStart = r, r.id, c.now()
	ctx := c.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	go c.collect(ctx, r, reason)
	return r
}

func hashOf(d *dashpb.AppDetail) string {
	cp := proto.Clone(d).(*dashpb.AppDetail)
	cp.CollectedUnixMs = 0
	b, _ := proto.MarshalOptions{Deterministic: true}.Marshal(cp)
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func (c *Collector) collect(parent context.Context, r *run, reason string) {
	started := c.now()
	ctx, cancel := context.WithTimeout(parent, collectLimit)
	var sources *dashpb.DataSources
	var reading sync.WaitGroup
	if c.DataSources != nil {
		reading.Go(func() { sources = c.DataSources(ctx) })
	}
	details, err := c.Source(ctx)
	reading.Wait()
	cancel()
	var boxes *dashpb.Sandboxes
	if err == nil && c.Sandboxes != nil {
		boxes = c.Sandboxes(parent)
	}
	boxesChanged, sourcesChanged := false, false
	finished := c.now()
	col := Collection{ID: r.id, Reason: reason, Started: started, Finished: finished}
	c.mu.Lock()
	if err != nil {
		col.Err = err.Error()
		c.lastErr = col.Err
		col.Version = c.version
	} else {
		seen := map[string]bool{}
		for _, d := range details {
			if d.GetApp().GetName() == "" {
				continue
			}
			d.CollectedUnixMs = finished.UnixMilli()
			name := d.GetApp().GetName()
			seen[name] = true
			e := Entry{Detail: d, Hash: hashOf(d)}
			if old, ok := c.state[name]; !ok || old.Hash != e.Hash {
				col.Changed = append(col.Changed, e)
			}
			c.state[name] = e
		}
		for name := range c.state {
			if !seen[name] {
				col.Removed = append(col.Removed, name)
				delete(c.state, name)
			}
		}
		sort.Strings(col.Removed)
		col.Apps = len(seen)
		boxesChanged = !proto.Equal(c.sandboxes, boxes)
		c.sandboxes = boxes
		sourcesChanged = !proto.Equal(c.sources, sources)
		c.sources = sources
		if len(col.Changed) > 0 || len(col.Removed) > 0 || boxesChanged || sourcesChanged {
			c.version++
		}
		col.Version = c.version
		c.collectedAt = finished
		c.lastErr = ""
	}
	c.mu.Unlock()
	if c.Store != nil {
		sctx, scancel := context.WithTimeout(context.Background(), 30*time.Second)
		if serr := c.Store.Save(sctx, col); serr != nil {
			c.log().Error("dashboard.store", "collect", r.id, "store", c.Store.Name(), "error", serr.Error())
		}
		scancel()
	}
	attrs := []any{"id", r.id, "reason", reason, "apps", col.Apps, "changed", len(col.Changed), "removed", len(col.Removed), "version", col.Version, "ms", finished.Sub(started).Milliseconds()}
	if col.Err != "" {
		c.log().Error("dashboard.collect", append(attrs, "error", col.Err)...)
	} else {
		c.log().Info("dashboard.collect", attrs...)
	}
	c.mu.Lock()
	if col.Err == "" {
		ch := &dashpb.Change{Version: col.Version, CollectedUnixMs: finished.UnixMilli(), Removed: col.Removed, Sandboxes: boxesChanged, DataSources: sourcesChanged}
		for _, e := range col.Changed {
			ch.Changed = append(ch.Changed, e.Detail.GetApp().GetName())
		}
		sort.Strings(ch.Changed)
		c.publishLocked(ch)
	}
	c.running = nil
	close(r.done)
	c.maybeStartLocked()
	c.mu.Unlock()
}

func (c *Collector) publishLocked(ch *dashpb.Change) {
	for sub := range c.subs {
		select {
		case sub <- ch:
		default:
			delete(c.subs, sub)
			close(sub)
		}
	}
}

func (c *Collector) Subscribe() (<-chan *dashpb.Change, func()) {
	ch := make(chan *dashpb.Change, subBuffer)
	c.mu.Lock()
	if c.subs == nil {
		c.subs = map[chan *dashpb.Change]struct{}{}
	}
	c.subs[ch] = struct{}{}
	c.mu.Unlock()
	return ch, func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		if _, ok := c.subs[ch]; ok {
			delete(c.subs, ch)
			close(ch)
		}
	}
}

func (c *Collector) Snapshot() *dashpb.Snapshot {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := &dashpb.Snapshot{Version: c.version, Error: c.lastErr}
	if !c.collectedAt.IsZero() {
		out.CollectedUnixMs = c.collectedAt.UnixMilli()
	}
	if c.Sandboxes != nil {
		out.Sandboxes = c.sandboxes
		if out.Sandboxes == nil {
			out.Sandboxes = &dashpb.Sandboxes{Pending: true}
		}
	}
	for _, e := range c.state {
		out.Apps = append(out.Apps, e.Detail.GetApp())
	}
	sort.Slice(out.Apps, func(i, j int) bool { return out.Apps[i].GetName() < out.Apps[j].GetName() })
	return out
}

func (c *Collector) Sources() *dashpb.DataSources {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := &dashpb.DataSources{Pending: c.sources == nil, List: c.sources.GetList(), Unread: c.sources.GetUnread(), Version: c.version, Error: c.lastErr}
	if !c.collectedAt.IsZero() {
		out.CollectedUnixMs = c.collectedAt.UnixMilli()
	}
	return out
}

func (c *Collector) Detail(name string) (*dashpb.AppDetail, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.state[name]
	if !ok {
		return nil, false
	}
	d := proto.Clone(e.Detail).(*dashpb.AppDetail)
	d.Version = c.version
	if !c.collectedAt.IsZero() {
		d.CollectedUnixMs = c.collectedAt.UnixMilli()
	}
	return d, true
}

func (c *Collector) Version() uint64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.version
}
