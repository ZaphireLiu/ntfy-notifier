package subscribe

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ZaphireLiu/ntfy-notifier/internal/config"
	"github.com/ZaphireLiu/ntfy-notifier/internal/logx"
	"github.com/ZaphireLiu/ntfy-notifier/internal/model"
)

type fakeState struct {
	mu     sync.Mutex
	seen   map[string]int64
	lastID map[string]string
}

func (f *fakeState) Since(topics []string) int64 {
	f.mu.Lock()
	defer f.mu.Unlock()
	var min int64
	for _, t := range topics {
		if ts := f.seen[t]; ts > 0 && (min == 0 || ts < min) {
			min = ts
		}
	}
	if min > 5 {
		min -= 5
	}
	return min
}

func (f *fakeState) LastID(topic string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.lastID[topic]
}

func (f *fakeState) MarkSeen(topic string, ts int64, id string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if ts > f.seen[topic] {
		f.seen[topic] = ts
	}
	if id != "" {
		if f.lastID == nil {
			f.lastID = map[string]string{}
		}
		f.lastID[topic] = id
	}
}

func TestStreamReceivesMessages(t *testing.T) {
	var gotSince, gotAuth string
	var once sync.Once
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		once.Do(func() {
			gotSince = r.URL.Query().Get("since")
			gotAuth = r.Header.Get("Authorization")
		})
		if r.URL.Path != "/sms,agent/json" {
			t.Errorf("path = %q", r.URL.Path)
		}
		w.Header().Set("Content-Type", "application/x-ndjson")
		fmt.Fprintln(w, `{"id":"a1","time":100,"event":"open","topic":"sms,agent"}`)
		fmt.Fprintln(w, `{"id":"m1","time":101,"event":"message","topic":"sms","message":"hello","priority":4}`)
	}))
	defer srv.Close()

	state := &fakeState{seen: map[string]int64{"sms": 100}}
	msgs := make(chan model.Message, 4)
	sub, err := New(Options{
		Server:    config.Server{BaseURL: srv.URL, Token: "tk_test", Mode: "stream"},
		Topics:    []string{"sms", "agent"},
		State:     state,
		Logger:    logx.Nop(),
		OnMessage: func(m model.Message) { msgs <- m },
		Watchdog:  2 * time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		sub.Run(ctx)
		close(done)
	}()

	select {
	case m := <-msgs:
		if m.Message != "hello" || m.Priority != 4 {
			t.Fatalf("unexpected message: %+v", m)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for message")
	}
	cancel()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("subscriber did not stop")
	}

	if gotAuth != "Bearer tk_test" {
		t.Fatalf("auth header = %q", gotAuth)
	}
	if gotSince != "95" {
		t.Fatalf("since = %q, want 95", gotSince)
	}
	if state.seen["sms"] != 101 {
		t.Fatalf("lastSeen = %d", state.seen["sms"])
	}
}

func TestForbiddenGroupFallsBackToPerTopic(t *testing.T) {
	var mu sync.Mutex
	paths := map[string]int{}
	badHit := make(chan struct{}, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		paths[r.URL.Path]++
		mu.Unlock()
		switch r.URL.Path {
		case "/sms,bad/json":
			http.Error(w, "forbidden", http.StatusForbidden)
		case "/bad/json":
			select {
			case badHit <- struct{}{}:
			default:
			}
			http.Error(w, "forbidden", http.StatusForbidden)
		case "/sms/json":
			w.Header().Set("Content-Type", "application/x-ndjson")
			fmt.Fprintln(w, `{"id":"a1","time":100,"event":"open","topic":"sms"}`)
			fmt.Fprintln(w, `{"id":"m1","time":101,"event":"message","topic":"sms","message":"hello","priority":4}`)
			w.(http.Flusher).Flush()
			<-r.Context().Done()
		default:
			http.NotFound(w, r)
		}
	}))

	state := &fakeState{seen: map[string]int64{}}
	msgs := make(chan model.Message, 4)
	connected := make(chan struct{}, 1)
	sub, err := New(Options{
		Server:    config.Server{BaseURL: srv.URL, Mode: "stream"},
		Topics:    []string{"sms", "bad"},
		State:     state,
		Logger:    logx.Nop(),
		OnMessage: func(m model.Message) { msgs <- m },
		OnStatus: func(st Status, _ error) {
			if st == StatusConnected {
				select {
				case connected <- struct{}{}:
				default:
				}
			}
		},
		Watchdog: 2 * time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		sub.Run(ctx)
		close(done)
	}()

	select {
	case m := <-msgs:
		if m.Message != "hello" || m.Priority != 4 {
			t.Fatalf("unexpected message: %+v", m)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for message after fallback")
	}
	select {
	case <-connected:
	case <-time.After(5 * time.Second):
		t.Fatal("fallback never reported a connected topic")
	}
	select {
	case <-badHit:
	case <-time.After(5 * time.Second):
		t.Fatal("bad topic did not get a dedicated connection")
	}

	cancel()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("subscriber did not stop")
	}
	srv.Close()

	mu.Lock()
	defer mu.Unlock()
	for _, path := range []string{"/sms,bad/json", "/sms/json", "/bad/json"} {
		if paths[path] == 0 {
			t.Errorf("path %s was not requested", path)
		}
	}
	if got := paths["/sms,bad/json"]; got != 1 {
		t.Errorf("group path requested %d times, want 1", got)
	}

	state.mu.Lock()
	defer state.mu.Unlock()
	if got := state.seen["sms"]; got != 101 {
		t.Fatalf("lastSeen = %d, want 101", got)
	}
}

func TestForbiddenGroupPollFallsBackToPerTopic(t *testing.T) {
	var mu sync.Mutex
	paths := map[string]int{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		paths[r.URL.Path]++
		mu.Unlock()
		switch r.URL.Path {
		case "/sms,bad/json", "/bad/json":
			http.Error(w, "forbidden", http.StatusForbidden)
		case "/sms/json":
			fmt.Fprintln(w, `{"id":"m1","time":200,"event":"message","topic":"sms","message":"hello"}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	msgs := make(chan model.Message, 2)
	sub, err := New(Options{
		Server:    config.Server{BaseURL: srv.URL, Mode: "poll", PollInterval: config.Duration(time.Hour)},
		Topics:    []string{"sms", "bad"},
		Logger:    logx.Nop(),
		OnMessage: func(m model.Message) { msgs <- m },
	})
	if err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		sub.Run(ctx)
		close(done)
	}()

	select {
	case m := <-msgs:
		if m.Message != "hello" {
			t.Fatalf("unexpected message: %+v", m)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for poll fallback message")
	}

	cancel()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("subscriber did not stop")
	}
	srv.Close()

	mu.Lock()
	defer mu.Unlock()
	if paths["/sms,bad/json"] == 0 || paths["/sms/json"] == 0 {
		t.Fatalf("expected group and per-topic polls, got %+v", paths)
	}
}

func TestStatusAggregatorClearsStaleError(t *testing.T) {
	var status Status
	var statusErr error
	agg := newStatusAggregator([]string{"good", "bad"}, func(st Status, err error) {
		status, statusErr = st, err
	})
	forbidden := &HTTPError{StatusCode: http.StatusForbidden}

	agg.set("bad", StatusUnauthorized, forbidden)
	agg.set("good", StatusConnected, nil)
	if status != StatusConnected || statusErr == nil {
		t.Fatalf("partial state = %v / %v, want connected with error", status, statusErr)
	}

	agg.set("bad", StatusConnected, nil)
	if status != StatusConnected || statusErr != nil {
		t.Fatalf("recovered state = %v / %v, want connected without error", status, statusErr)
	}
}

func TestDeleteAndClearCallbacks(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/x-ndjson")
		fmt.Fprintln(w, `{"id":"a1","time":100,"event":"open","topic":"sms"}`)
		fmt.Fprintln(w, `{"id":"m1","time":101,"event":"message","topic":"sms","message":"hello"}`)
		fmt.Fprintln(w, `{"id":"m1","time":102,"event":"message_delete","topic":"sms"}`)
		fmt.Fprintln(w, `{"id":"","time":103,"event":"message_clear","topic":"sms"}`)
		w.(http.Flusher).Flush()
	}))
	defer srv.Close()

	deleted := make(chan model.Message, 4)
	cleared := make(chan model.Message, 4)
	sub, err := New(Options{
		Server:          config.Server{BaseURL: srv.URL, Mode: "stream"},
		Topics:          []string{"sms"},
		Logger:          logx.Nop(),
		OnMessage:       func(model.Message) {},
		OnMessageDelete: func(m model.Message) { deleted <- m },
		OnMessageClear:  func(m model.Message) { cleared <- m },
		Watchdog:        2 * time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		sub.Run(ctx)
		close(done)
	}()

	select {
	case m := <-deleted:
		if m.ID != "m1" || m.Topic != "sms" {
			t.Fatalf("delete callback = %+v", m)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for delete callback")
	}
	select {
	case m := <-cleared:
		if m.Topic != "sms" {
			t.Fatalf("clear callback = %+v", m)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for clear callback")
	}

	cancel()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("subscriber did not stop")
	}
}

func TestStaleMessageDroppedButCursorAdvanced(t *testing.T) {
	oldTime := time.Now().Add(-10 * time.Minute).Unix()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, `{"id":"old1","time":%d,"event":"message","topic":"sms","message":"stale"}`+"\n", oldTime)
	}))
	defer srv.Close()

	state := &fakeState{seen: map[string]int64{}}
	msgs := make(chan model.Message, 1)
	stale := make(chan time.Duration, 1)
	sub, err := New(Options{
		Server:    config.Server{BaseURL: srv.URL, Mode: "stream"},
		Topics:    []string{"sms"},
		State:     state,
		Logger:    logx.Nop(),
		OnMessage: func(m model.Message) { msgs <- m },
		OnStale:   func(_ model.Message, age time.Duration) { stale <- age },
		MaxAge:    5 * time.Minute,
		Watchdog:  2 * time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		sub.Run(ctx)
		close(done)
	}()

	select {
	case m := <-msgs:
		t.Fatalf("stale message delivered: %+v", m)
	case age := <-stale:
		if age < 9*time.Minute {
			t.Fatalf("age = %v", age)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for stale callback")
	}

	state.mu.Lock()
	seen, id := state.seen["sms"], state.lastID["sms"]
	state.mu.Unlock()
	if seen != oldTime {
		t.Fatalf("lastSeen = %d, want %d (cursor must advance)", seen, oldTime)
	}
	if id != "old1" {
		t.Fatalf("lastID = %q", id)
	}

	cancel()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("subscriber did not stop")
	}
}

func TestFutureTimestampClampedAndDelivered(t *testing.T) {
	future := time.Now().Add(time.Hour).Unix()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, `{"id":"f1","time":%d,"event":"message","topic":"sms","message":"hi"}`+"\n", future)
	}))
	defer srv.Close()

	state := &fakeState{seen: map[string]int64{}}
	msgs := make(chan model.Message, 1)
	sub, err := New(Options{
		Server:    config.Server{BaseURL: srv.URL, Mode: "stream"},
		Topics:    []string{"sms"},
		State:     state,
		Logger:    logx.Nop(),
		OnMessage: func(m model.Message) { msgs <- m },
		MaxAge:    5 * time.Minute,
		Watchdog:  2 * time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	go sub.Run(ctx)
	defer cancel()

	select {
	case m := <-msgs:
		if m.Time > time.Now().Unix() {
			t.Fatalf("timestamp not clamped: %d", m.Time)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for message")
	}
}

func TestSinceStringClampsFutureCursor(t *testing.T) {
	state := &fakeState{seen: map[string]int64{"sms": time.Now().Add(time.Hour).Unix()}}
	sub := &Subscriber{opts: Options{Topics: []string{"sms"}, State: state}}
	got, err := strconv.ParseInt(sub.sinceString(false), 10, 64)
	if err != nil {
		t.Fatal(err)
	}
	if now := time.Now().Unix(); got > now {
		t.Fatalf("since = %d, want <= %d", got, now)
	}
}

func TestPollModeUsesTimestampOnFirstRun(t *testing.T) {
	var poll, since string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		poll = r.URL.Query().Get("poll")
		since = r.URL.Query().Get("since")
		fmt.Fprintln(w, `{"id":"m2","time":200,"event":"message","topic":"agent","message":"ping"}`)
	}))
	defer srv.Close()

	msgs := make(chan model.Message, 2)
	sub, err := New(Options{
		Server:    config.Server{BaseURL: srv.URL, Mode: "poll", PollInterval: config.Duration(time.Hour)},
		Topics:    []string{"agent"},
		Logger:    logx.Nop(),
		OnMessage: func(m model.Message) { msgs <- m },
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		sub.Run(ctx)
		close(done)
	}()
	select {
	case <-msgs:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out")
	}
	cancel()
	<-done

	if poll != "1" {
		t.Fatalf("poll = %q", poll)
	}
	if since == "" {
		t.Fatal("since is empty")
	}
}

func TestHeartbeatTimeoutReconnectsQuietly(t *testing.T) {
	var hits atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Header().Set("Content-Type", "application/x-ndjson")
		fmt.Fprintln(w, `{"id":"o1","time":100,"event":"open","topic":"sms"}`)
		w.(http.Flusher).Flush()
		<-r.Context().Done() // never send data, so the watchdog has to fire
	}))
	defer srv.Close()

	var mu sync.Mutex
	var seen []Status
	sub, err := New(Options{
		Server:    config.Server{BaseURL: srv.URL, Mode: "stream"},
		Topics:    []string{"sms"},
		Logger:    logx.Nop(),
		OnMessage: func(model.Message) {},
		OnStatus: func(st Status, _ error) {
			mu.Lock()
			seen = append(seen, st)
			mu.Unlock()
		},
		Watchdog: 80 * time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		sub.Run(ctx)
		close(done)
	}()

	waitFor(t, &hits, 2, 5*time.Second)
	cancel()
	<-done

	mu.Lock()
	defer mu.Unlock()
	for _, st := range seen {
		if st == StatusError {
			t.Fatalf("watchdog reconnect reported an error status: %v", seen)
		}
	}
}

func TestNetworkChangeReconnects(t *testing.T) {
	var hits atomic.Int64
	first := make(chan struct{}, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if hits.Add(1) == 1 {
			first <- struct{}{}
		}
		w.Header().Set("Content-Type", "application/x-ndjson")
		fmt.Fprintln(w, `{"id":"o1","time":100,"event":"open","topic":"sms"}`)
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	}))
	defer srv.Close()

	change := make(chan struct{}, 1)
	sub, err := New(Options{
		Server:        config.Server{BaseURL: srv.URL, Mode: "stream"},
		Topics:        []string{"sms"},
		Logger:        logx.Nop(),
		OnMessage:     func(model.Message) {},
		Watchdog:      10 * time.Second,
		NetworkChange: change,
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		sub.Run(ctx)
		close(done)
	}()

	select {
	case <-first:
	case <-time.After(5 * time.Second):
		t.Fatal("first connection never happened")
	}
	change <- struct{}{}
	waitFor(t, &hits, 2, 3*time.Second)
	cancel()
	<-done
}

func TestMaxAgeByTopic(t *testing.T) {
	old := time.Now().Add(-10 * time.Minute).Unix()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/x-ndjson")
		fmt.Fprintln(w, `{"id":"a1","time":100,"event":"open","topic":"sms,agent"}`)
		fmt.Fprintf(w, `{"id":"s1","time":%d,"event":"message","topic":"sms","message":"code 1234"}`+"\n", old)
		fmt.Fprintf(w, `{"id":"g1","time":%d,"event":"message","topic":"agent","message":"ping"}`+"\n", old)
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	}))
	defer srv.Close()

	msgs := make(chan model.Message, 2)
	stale := make(chan model.Message, 2)
	sub, err := New(Options{
		Server:        config.Server{BaseURL: srv.URL, Mode: "stream"},
		Topics:        []string{"sms", "agent"},
		Logger:        logx.Nop(),
		OnMessage:     func(m model.Message) { msgs <- m },
		OnStale:       func(m model.Message, _ time.Duration) { stale <- m },
		MaxAge:        5 * time.Minute,
		MaxAgeByTopic: map[string]time.Duration{"sms": 0},
		Watchdog:      time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		sub.Run(ctx)
		close(done)
	}()

	select {
	case m := <-msgs:
		if m.Topic != "sms" {
			t.Fatalf("delivered topic = %q, want sms (max_message_age=0)", m.Topic)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for the sms message")
	}
	select {
	case m := <-stale:
		if m.Topic != "agent" {
			t.Fatalf("stale topic = %q, want agent", m.Topic)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for the stale agent message")
	}
	cancel()
	<-done
}

func TestNextBackoff(t *testing.T) {
	if got := nextBackoff(time.Second); got != 2*time.Second {
		t.Fatalf("nextBackoff(1s) = %v", got)
	}
	if got := nextBackoff(maxBackoff); got != maxBackoff {
		t.Fatalf("nextBackoff(max) = %v", got)
	}
}

func TestSplitChangesFanOut(t *testing.T) {
	src := make(chan struct{}, 1)
	outs := splitChanges(context.Background(), src, 2)
	src <- struct{}{}
	for i, out := range outs {
		select {
		case <-out:
		case <-time.After(2 * time.Second):
			t.Fatalf("consumer %d got no signal", i)
		}
	}
}

func TestSplitChangesClosesOutputs(t *testing.T) {
	src := make(chan struct{})
	outs := splitChanges(context.Background(), src, 2)
	close(src)
	for i, out := range outs {
		select {
		case _, ok := <-out:
			if ok {
				t.Fatalf("consumer %d got a signal, want close", i)
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("consumer %d channel was not closed", i)
		}
	}
}

func waitFor(t *testing.T, counter *atomic.Int64, want int64, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for counter.Load() < want {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %d connections, got %d", want, counter.Load())
		}
		time.Sleep(10 * time.Millisecond)
	}
}
