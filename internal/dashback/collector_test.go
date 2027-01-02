package dashback

import (
	"context"
	"errors"
	"fmt"
	"net"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/test/bufconn"
	"google.golang.org/protobuf/proto"

	"github.com/orbelle/shipelle/internal/dashpb"
)

type fakeSource struct {
	mu    sync.Mutex
	apps  map[string]string
	calls atomic.Int32
	delay time.Duration
	fail  error
	gate  chan struct{}
}

func newSource(names ...string) *fakeSource {
	f := &fakeSource{apps: map[string]string{}}
	for _, n := range names {
		f.apps[n] = "healthy"
	}
	return f
}

func (f *fakeSource) set(name, health string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if health == "" {
		delete(f.apps, name)
		return
	}
	f.apps[name] = health
}

func (f *fakeSource) collect(ctx context.Context) ([]*dashpb.AppDetail, error) {
	f.calls.Add(1)
	if f.gate != nil {
		select {
		case <-f.gate:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	if f.delay > 0 {
		time.Sleep(f.delay)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.fail != nil {
		return nil, f.fail
	}
	var out []*dashpb.AppDetail
	for n, h := range f.apps {
		out = append(out, &dashpb.AppDetail{App: &dashpb.App{Name: n, Health: h, Status: "Running"}})
	}
	return out, nil
}

func newCollector(t *testing.T, src *fakeSource, store Store) *Collector {
	t.Helper()
	if store == nil {
		store = &Memory{}
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	c := &Collector{Source: src.collect, Store: store, Every: time.Hour, Gap: 200 * time.Millisecond}
	if err := c.Load(ctx); err != nil {
		t.Fatal(err)
	}
	c.mu.Lock()
	c.ctx = ctx
	c.mu.Unlock()
	return c
}

func waitIdle(t *testing.T, c *Collector) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		c.mu.Lock()
		idle := c.running == nil && c.pending == "" && c.gapTimer == nil
		c.mu.Unlock()
		if idle {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("the collector did not settle")
}

func TestChangeDetection(t *testing.T) {
	src := newSource("web", "api")
	c := newCollector(t, src, nil)
	ch, cancel := c.Subscribe()
	defer cancel()
	c.Refresh("test")
	waitIdle(t, c)
	first := <-ch
	if fmt.Sprint(first.Changed) != "[api web]" || first.Version != 1 {
		t.Fatalf("first collect: %+v", first)
	}
	time.Sleep(250 * time.Millisecond)
	c.Refresh("test")
	waitIdle(t, c)
	same := <-ch
	if len(same.Changed) != 0 || len(same.Removed) != 0 || same.Version != 1 {
		t.Fatalf("an unchanged collect pushed a change: %+v", same)
	}
	src.set("web", "unhealthy")
	src.set("api", "")
	time.Sleep(250 * time.Millisecond)
	c.Refresh("test")
	waitIdle(t, c)
	flip := <-ch
	if fmt.Sprint(flip.Changed) != "[web]" || fmt.Sprint(flip.Removed) != "[api]" || flip.Version != 2 {
		t.Fatalf("health flip and removal: %+v", flip)
	}
	snap := c.Snapshot()
	if len(snap.Apps) != 1 || snap.Apps[0].GetHealth() != "unhealthy" || snap.CollectedUnixMs == 0 {
		t.Fatalf("snapshot: %+v", snap)
	}
}

func TestRefreshCoalesces(t *testing.T) {
	src := newSource("web")
	src.gate = make(chan struct{})
	c := newCollector(t, src, nil)
	var wg sync.WaitGroup
	ids := make([]uint64, 50)
	started := atomic.Int32{}
	for i := range ids {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			id, s := c.Refresh("burst")
			ids[i] = id
			if s {
				started.Add(1)
			}
		}(i)
	}
	wg.Wait()
	close(src.gate)
	waitIdle(t, c)
	if n := src.calls.Load(); n != 1 {
		t.Fatalf("50 concurrent refreshes ran %d collects, want 1", n)
	}
	if started.Load() != 1 {
		t.Fatalf("%d refreshes said they started a collect, want 1", started.Load())
	}
	for _, id := range ids {
		if id != ids[0] {
			t.Fatalf("replies name different collects: %v", ids)
		}
	}
}

func TestRefreshGap(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		src := newSource("web")
		c := newCollector(t, src, nil)
		id1, s1 := c.Refresh("one")
		waitIdle(t, c)
		id2, s2 := c.Refresh("two")
		if !s1 || s2 || id1 != id2 {
			t.Fatalf("a refresh inside the gap started a collect: %d %v %d %v", id1, s1, id2, s2)
		}
		time.Sleep(250 * time.Millisecond)
		id3, s3 := c.Refresh("three")
		waitIdle(t, c)
		if !s3 || id3 == id1 || src.calls.Load() != 2 {
			t.Fatalf("a refresh after the gap: %d %v calls %d", id3, s3, src.calls.Load())
		}
	})
}

func TestKickInsideGapRunsOnceAfter(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		src := newSource("web")
		c := newCollector(t, src, nil)
		c.Refresh("first")
		waitIdle(t, c)
		for i := 0; i < 5; i++ {
			c.Kick("action:stop")
		}
		if n := src.calls.Load(); n != 1 {
			t.Fatalf("kicks inside the gap collected at once: %d", n)
		}
		waitIdle(t, c)
		if n := src.calls.Load(); n != 2 {
			t.Fatalf("kicks inside the gap ran %d collects in all, want 2", n)
		}
	})
}

func TestKickWhileRunningCollectsAgain(t *testing.T) {
	src := newSource("web")
	src.gate = make(chan struct{})
	c := newCollector(t, src, nil)
	c.Refresh("first")
	c.Kick("action:start")
	c.Kick("action:start")
	close(src.gate)
	waitIdle(t, c)
	if n := src.calls.Load(); n != 2 {
		t.Fatalf("a change during a collect ran %d collects, want 2", n)
	}
}

func TestTimer(t *testing.T) {
	c := &Collector{Every: time.Millisecond}
	if c.every() != MinEvery {
		t.Fatalf("interval floor: %s", c.every())
	}
	c.Every = 0
	if c.every() != DefaultEvery {
		t.Fatalf("default interval: %s", c.every())
	}
	synctest.Test(t, func(t *testing.T) {
		store := &Memory{}
		c := &Collector{Source: newSource("web").collect, Store: store, Every: MinEvery}
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		if err := c.Load(ctx); err != nil {
			t.Fatal(err)
		}
		c.Start(ctx)
		for limit := time.Now().Add(time.Hour); ; time.Sleep(time.Second) {
			timed := 0
			for _, col := range store.Collections() {
				if col.Reason == "timer" {
					timed++
				}
			}
			if timed >= 3 {
				return
			}
			if time.Now().After(limit) {
				t.Fatalf("the timer collected %d times in an hour at %s", timed, MinEvery)
			}
		}
	})
}

func TestStartCollectsAndKeepsTicking(t *testing.T) {
	src := newSource("web")
	c := &Collector{Source: src.collect, Store: &Memory{}, Every: MinEvery}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := c.Load(ctx); err != nil {
		t.Fatal(err)
	}
	c.Start(ctx)
	waitIdle(t, c)
	if src.calls.Load() != 1 || len(c.Snapshot().Apps) != 1 {
		t.Fatalf("start did not collect: %d", src.calls.Load())
	}
}

func TestFailedCollectKeepsTheCache(t *testing.T) {
	src := newSource("web")
	store := &Memory{}
	c := newCollector(t, src, store)
	c.Refresh("ok")
	waitIdle(t, c)
	src.fail = errors.New("ARM refused")
	time.Sleep(250 * time.Millisecond)
	c.Refresh("fails")
	waitIdle(t, c)
	snap := c.Snapshot()
	if len(snap.Apps) != 1 || snap.Error != "ARM refused" {
		t.Fatalf("after a failed collect: %+v", snap)
	}
	cols := store.Collections()
	if len(cols) != 2 || cols[1].Err != "ARM refused" {
		t.Fatalf("collections: %+v", cols)
	}
}

func TestLoadServesLastCollection(t *testing.T) {
	store := &Memory{}
	src := newSource("web", "api")
	c := newCollector(t, src, store)
	c.Refresh("x")
	waitIdle(t, c)
	again := &Collector{Source: newSource().collect, Store: store}
	if err := again.Load(context.Background()); err != nil {
		t.Fatal(err)
	}
	if snap := again.Snapshot(); len(snap.Apps) != 2 || snap.Version != 1 || snap.CollectedUnixMs == 0 {
		t.Fatalf("a restarted backend does not serve the stored collection: %+v", snap)
	}
}

func TestCheckLoopback(t *testing.T) {
	for _, ok := range []string{"127.0.0.1:8081", "localhost:1", "[::1]:9"} {
		if err := CheckLoopback(ok); err != nil {
			t.Errorf("%s: %v", ok, err)
		}
	}
	for _, bad := range []string{":8081", "0.0.0.0:8081", "10.0.0.4:8081", "shipelle:8081", "nope"} {
		if err := CheckLoopback(bad); err == nil {
			t.Errorf("%s accepted", bad)
		}
	}
	if _, err := Listen("0.0.0.0:0"); err == nil {
		t.Fatal("Listen took a non-loopback address")
	}
}

type fakeActions struct {
	acts atomic.Int32
}

func (f *fakeActions) MayRead(c *dashpb.Caller, app string) error {
	if c.GetName() == "" {
		return errNoApps
	}
	return nil
}

func (f *fakeActions) Shown(c *dashpb.Caller, snap *dashpb.Snapshot) (*dashpb.Snapshot, error) {
	return snap, f.MayRead(c, "")
}

func (f *fakeActions) ShownSources(c *dashpb.Caller, all *dashpb.DataSources) (*dashpb.DataSources, error) {
	return all, f.MayRead(c, "")
}

func (f *fakeActions) Act(_ context.Context, _ *dashpb.Caller, app, action string, _, _ int, _ string) (string, error) {
	f.acts.Add(1)
	return action, nil
}

func (f *fakeActions) Logs(context.Context, *dashpb.Caller, string, string) ([]*dashpb.LogLine, error) {
	return []*dashpb.LogLine{{Line: "hello"}}, nil
}

func (f *fakeActions) Load(context.Context, *dashpb.Caller, string) (*dashpb.Load, error) {
	return &dashpb.Load{}, nil
}

func dial(t *testing.T, s *Server) dashpb.DashboardClient {
	t.Helper()
	lis := bufconn.Listen(1 << 20)
	g := NewGRPC(s)
	go func() { _ = g.Serve(lis) }()
	t.Cleanup(g.Stop)
	conn, err := grpc.NewClient("passthrough:///bufnet", grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) {
		return lis.DialContext(ctx)
	}), grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	return dashpb.NewDashboardClient(conn)
}

func TestGRPCService(t *testing.T) {
	src := newSource("web", "api")
	c := newCollector(t, src, nil)
	acts := &fakeActions{}
	cl := dial(t, &Server{C: c, A: acts})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	stream, err := cl.Watch(ctx, &dashpb.WatchRequest{})
	if err != nil {
		t.Fatal(err)
	}
	waitSubscribed(t, c, 1)
	r, err := cl.Refresh(ctx, &dashpb.RefreshRequest{Reason: "test"})
	if err != nil || !r.Started {
		t.Fatalf("refresh: %v %+v", err, r)
	}
	got, err := stream.Recv()
	if err != nil || fmt.Sprint(got.Changed) != "[api web]" {
		t.Fatalf("watch: %v %+v", err, got)
	}
	who := &dashpb.Caller{Name: "dev@example.com"}
	if _, err := cl.ListApps(ctx, &dashpb.ListAppsRequest{}); err == nil {
		t.Fatal("the actions were not asked about the list")
	}
	if _, err := cl.GetApp(ctx, &dashpb.GetAppRequest{Name: "web"}); err == nil {
		t.Fatal("the actions were not asked about an app")
	}
	snap, err := cl.ListApps(ctx, &dashpb.ListAppsRequest{Caller: who})
	if err != nil || len(snap.Apps) != 2 {
		t.Fatalf("list: %v %+v", err, snap)
	}
	d, err := cl.GetApp(ctx, &dashpb.GetAppRequest{Name: "web", Caller: who})
	if err != nil || d.GetApp().GetName() != "web" || d.CollectedUnixMs == 0 {
		t.Fatalf("get: %v %+v", err, d)
	}
	if _, err := cl.GetApp(ctx, &dashpb.GetAppRequest{Name: "nope", Caller: who}); err == nil {
		t.Fatal("an unknown app was found")
	}
	logs, err := cl.AppLogs(ctx, &dashpb.AppLogsRequest{Name: "web", Since: "1h"})
	if err != nil || len(logs.Lines) != 1 {
		t.Fatalf("logs: %v %+v", err, logs)
	}
	time.Sleep(250 * time.Millisecond)
	before := src.calls.Load()
	if _, err := cl.Act(ctx, &dashpb.ActRequest{App: "web", Action: "stop"}); err != nil {
		t.Fatal(err)
	}
	waitIdle(t, c)
	if acts.acts.Load() != 1 || src.calls.Load() != before+1 {
		t.Fatalf("an action did not start a collect: acts %d calls %d->%d", acts.acts.Load(), before, src.calls.Load())
	}
}

func TestWatchResyncsFromAnOldVersion(t *testing.T) {
	src := newSource("web")
	c := newCollector(t, src, nil)
	c.Refresh("x")
	waitIdle(t, c)
	src.set("web", "unhealthy")
	time.Sleep(250 * time.Millisecond)
	c.Refresh("y")
	waitIdle(t, c)
	cl := dial(t, &Server{C: c})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	stream, err := cl.Watch(ctx, &dashpb.WatchRequest{SinceVersion: proto.Uint64(1)})
	if err != nil {
		t.Fatal(err)
	}
	got, err := stream.Recv()
	if err != nil || got.Version != 2 || fmt.Sprint(got.Changed) != "[web]" {
		t.Fatalf("resync: %v %+v", err, got)
	}
}

func TestWatchComparesTheVersionOfThePage(t *testing.T) {
	src := newSource("web")
	c := newCollector(t, src, nil)
	cl := dial(t, &Server{C: c})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	first := func(since uint64, then func()) *dashpb.Change {
		t.Helper()
		sctx, stop := context.WithCancel(ctx)
		defer stop()
		stream, err := cl.Watch(sctx, &dashpb.WatchRequest{SinceVersion: proto.Uint64(since)})
		if err != nil {
			t.Fatal(err)
		}
		if then != nil {
			waitSubscribed(t, c, 1)
			then()
		}
		got, err := stream.Recv()
		if err != nil {
			t.Fatal(err)
		}
		stop()
		waitSubscribed(t, c, 0)
		return got
	}
	collect := func() {
		time.Sleep(250 * time.Millisecond)
		c.Refresh("x")
		waitIdle(t, c)
	}
	if got := first(7, nil); !got.Resync || got.Version != 0 {
		t.Fatalf("a page newer than an empty server: %+v", got)
	}
	collect()
	if got := first(0, nil); !got.Resync || got.Version != 1 {
		t.Fatalf("a page drawn before the first collection: %+v", got)
	}
	if got := first(7, nil); !got.Resync || got.Version != 1 {
		t.Fatalf("a page newer than the server: %+v", got)
	}
	if got := first(1, collect); got.Resync || got.Version != 1 || len(got.Changed) != 0 {
		t.Fatalf("a page with the newest version: %+v", got)
	}
	src.set("web", "")
	collect()
	if got := first(1, nil); !got.Resync || got.Version != 2 {
		t.Fatalf("the only app is gone: %+v", got)
	}
}

func waitSubscribed(t *testing.T, c *Collector, want int) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		c.mu.Lock()
		n := len(c.subs)
		c.mu.Unlock()
		if n == want {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatalf("the collector never had %d streams", want)
}

type slowStore struct {
	Memory
	saving, saved chan struct{}
}

func (s *slowStore) Save(ctx context.Context, c Collection) error {
	s.saving <- struct{}{}
	<-s.saved
	return s.Memory.Save(ctx, c)
}

func TestWatchDoesNotRepeatAChangeThePageHas(t *testing.T) {
	for since, resync := range map[uint64]bool{0: true, 1: false} {
		store := &slowStore{saving: make(chan struct{}), saved: make(chan struct{})}
		c := newCollector(t, newSource("web"), store)
		cl := dial(t, &Server{C: c})
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		c.Refresh("x")
		<-store.saving
		if d, ok := c.Detail("web"); !ok || d.Version != 1 {
			t.Fatalf("the app before its change is published: %+v", d)
		}
		stream, err := cl.Watch(ctx, &dashpb.WatchRequest{SinceVersion: proto.Uint64(since)})
		if err != nil {
			t.Fatal(err)
		}
		if resync {
			if got, err := stream.Recv(); err != nil || !got.Resync {
				t.Fatalf("since %d: %v %+v", since, err, got)
			}
		}
		waitSubscribed(t, c, 1)
		close(store.saved)
		if got, err := stream.Recv(); err != nil || got.Resync || got.Version != 1 || len(got.Changed) != 0 || got.CollectedUnixMs == 0 {
			t.Fatalf("since %d, the change was sent again: %v %+v", since, err, got)
		}
	}
}

func TestSlowSubscriberIsDropped(t *testing.T) {
	c := &Collector{}
	ch, cancel := c.Subscribe()
	defer cancel()
	c.mu.Lock()
	for i := 0; i < subBuffer+1; i++ {
		c.publishLocked(&dashpb.Change{Version: uint64(i)})
	}
	c.mu.Unlock()
	n := 0
	for range ch {
		n++
	}
	if n != subBuffer {
		t.Fatalf("a slow subscriber got %d then was not closed", n)
	}
}
