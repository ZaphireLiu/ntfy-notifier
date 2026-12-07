package subscribe

import (
	"bufio"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math/rand"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ZaphireLiu/ntfy-notifier/internal/config"
	"github.com/ZaphireLiu/ntfy-notifier/internal/model"
)

// State is the subset of the store needed by the subscriber.
type State interface {
	Since(topics []string) int64
	LastID(topic string) string
	MarkSeen(topic string, ts int64, id string)
}

// Status describes the connection state for the tray and logs.
type Status int

const (
	StatusStopped Status = iota
	StatusConnecting
	StatusConnected
	StatusUnauthorized
	StatusError
)

func (s Status) String() string {
	switch s {
	case StatusConnecting:
		return "connecting"
	case StatusConnected:
		return "connected"
	case StatusUnauthorized:
		return "unauthorized"
	case StatusError:
		return "error"
	default:
		return "stopped"
	}
}

// Options configures a Subscriber.
type Options struct {
	Server          config.Server
	Topics          []string
	State           State
	Logger          *slog.Logger
	OnMessage       func(model.Message)
	OnMessageDelete func(model.Message)
	OnMessageClear  func(model.Message)
	OnStatus        func(Status, error)
	// OnStale is called for replayed messages that are older than MaxAge.
	OnStale func(model.Message, time.Duration)
	// Watchdog disconnects a stream that has been silent for this long.
	// Defaults to 90s.
	Watchdog time.Duration
	// MaxAge drops messages older than this, which happens when a reconnect
	// replays the server cache. Zero disables the check.
	MaxAge time.Duration
	// MaxAgeByTopic overrides MaxAge per topic. A zero value disables the
	// stale check for that topic.
	MaxAgeByTopic map[string]time.Duration
	// NetworkChange aborts the current stream when a value arrives, so the
	// next connection is opened against the new route. A closed channel ends
	// the watch and is not treated as a change.
	NetworkChange <-chan struct{}
}

const (
	defaultWatchdog = 90 * time.Second
	// dialTimeout bounds a single connect attempt. The Windows default is
	// ~21s, which turns a short outage into minutes of retries.
	dialTimeout = 8 * time.Second
	// maxBackoff caps the reconnect delay. A long delay makes the client miss
	// brief windows where a flaky link is actually up.
	maxBackoff = 15 * time.Second
)

// ErrHeartbeatTimeout and ErrNetworkChanged are sentinels for a stream that was
// closed on purpose. They let the reconnect loop tell a self-inflicted
// disconnect apart from a transport failure.
var (
	ErrHeartbeatTimeout = errors.New("stream heartbeat timeout")
	ErrNetworkChanged   = errors.New("network changed")
)

// closeReason records why a stream was cancelled. The first writer wins so a
// heartbeat timeout that is followed by the context being torn down is still
// reported correctly.
type closeReason struct {
	mu  sync.Mutex
	err error
}

func (c *closeReason) set(err error) {
	c.mu.Lock()
	if c.err == nil {
		c.err = err
	}
	c.mu.Unlock()
}

func (c *closeReason) get() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.err
}

type Subscriber struct {
	opts   Options
	client *http.Client
	log    *slog.Logger
}

func New(opts Options) (*Subscriber, error) {
	if len(opts.Topics) == 0 {
		return nil, errors.New("subscriber: no topics")
	}
	if opts.OnMessage == nil {
		return nil, errors.New("subscriber: OnMessage is required")
	}
	if opts.Watchdog <= 0 {
		opts.Watchdog = defaultWatchdog
	}
	if opts.State == nil {
		opts.State = noopState{}
	}
	if opts.Logger == nil {
		opts.Logger = slog.Default()
	}
	client, err := newHTTPClient(opts.Server)
	if err != nil {
		return nil, err
	}
	return &Subscriber{opts: opts, client: client, log: opts.Logger}, nil
}

func newHTTPClient(cfg config.Server) (*http.Client, error) {
	tr := &http.Transport{
		Proxy: nil,
		DialContext: (&net.Dialer{
			Timeout:   dialTimeout,
			KeepAlive: 30 * time.Second,
		}).DialContext,
		MaxIdleConns:          4,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   15 * time.Second,
		ResponseHeaderTimeout: 30 * time.Second,
	}
	switch strings.ToLower(strings.TrimSpace(cfg.Proxy)) {
	case "", "none":
		// Explicitly no proxy.
	case "env":
		tr.Proxy = http.ProxyFromEnvironment
	default:
		u, err := url.Parse(cfg.Proxy)
		if err != nil {
			return nil, fmt.Errorf("server.proxy: %w", err)
		}
		tr.Proxy = http.ProxyURL(u)
	}

	if cfg.TLSCA != "" || cfg.InsecureSkipVerify {
		tlsCfg := &tls.Config{MinVersion: tls.VersionTLS12, InsecureSkipVerify: cfg.InsecureSkipVerify} //nolint:gosec // opt-in for debugging
		if cfg.TLSCA != "" {
			pem, err := os.ReadFile(cfg.TLSCA)
			if err != nil {
				return nil, fmt.Errorf("server.tls_ca: %w", err)
			}
			// Extend the system pool instead of replacing it, otherwise a
			// private CA breaks every public certificate.
			pool, err := x509.SystemCertPool()
			if err != nil || pool == nil {
				pool = x509.NewCertPool()
			}
			if !pool.AppendCertsFromPEM(pem) {
				return nil, fmt.Errorf("server.tls_ca: no certificates found in %s", cfg.TLSCA)
			}
			tlsCfg.RootCAs = pool
		}
		tr.TLSClientConfig = tlsCfg
	}
	return &http.Client{Transport: tr}, nil
}

// Run blocks until ctx is cancelled, reconnecting with exponential backoff.
func (s *Subscriber) Run(ctx context.Context) {
	if s.opts.Server.Mode == "poll" {
		s.runPoll(ctx)
		return
	}
	s.runStream(ctx)
}

func (s *Subscriber) runStream(ctx context.Context) {
	backoff := time.Second
	for {
		if ctx.Err() != nil {
			s.status(StatusStopped, nil)
			return
		}
		s.status(StatusConnecting, nil)
		connected, err := s.streamOnce(ctx)
		if ctx.Err() != nil {
			s.status(StatusStopped, nil)
			return
		}
		if isForbidden(err) && len(s.opts.Topics) > 1 {
			// ntfy returns 403 for the whole multi-topic stream when the token
			// lacks access to just one topic. Split the group so the healthy
			// topics keep working.
			s.log.Warn("multi-topic stream forbidden, falling back to per-topic connections",
				"topics", s.opts.Topics, "err", err)
			s.runPerTopic(ctx, s.sinceString(false))
			return
		}
		if connected {
			backoff = time.Second
		}
		var delay time.Duration
		switch {
		case errors.Is(err, ErrHeartbeatTimeout), errors.Is(err, ErrNetworkChanged):
			// We closed the stream ourselves. Report "connecting" instead of
			// an error and retry right away: the route is probably fine.
			s.status(StatusConnecting, nil)
			delay = backoff
			s.log.Info("reconnecting stream", "topics", s.opts.Topics, "reason", err.Error(), "retry_in", delay)
		case isAuthError(err):
			s.status(StatusUnauthorized, err)
			delay = 5 * time.Minute
			s.log.Warn("subscription disconnected", "topics", s.opts.Topics, "retry_in", delay, "err", err)
		default:
			s.status(StatusError, err)
			backoff = nextBackoff(backoff)
			delay = backoff
			if err != nil {
				s.log.Warn("subscription disconnected", "topics", s.opts.Topics, "retry_in", delay, "err", err)
			}
		}
		if !sleepCtx(ctx, jitter(delay)) {
			s.status(StatusStopped, nil)
			return
		}
	}
}

// nextBackoff doubles d and clamps it to maxBackoff.
func nextBackoff(d time.Duration) time.Duration {
	d *= 2
	if d > maxBackoff {
		d = maxBackoff
	}
	return d
}

func (s *Subscriber) streamOnce(ctx context.Context) (connected bool, err error) {
	since := s.sinceString(false)
	u := s.buildURL(since, false)
	connCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	started := time.Now()
	lastData := started
	delivered, stale := 0, 0
	var reason closeReason
	defer func() {
		// A failed dial never became a stream; the WARN from runStream already
		// says everything in that case.
		if !connected {
			return
		}
		s.log.Info("stream closed",
			"topics", s.opts.Topics,
			"since", since,
			"alive", time.Since(started).Truncate(time.Second),
			"idle", time.Since(lastData).Truncate(time.Second),
			"delivered", delivered,
			"stale", stale,
			"reason", errText(err))
	}()

	req, err := http.NewRequestWithContext(connCtx, http.MethodGet, u, nil)
	if err != nil {
		return false, err
	}
	s.authorize(req)

	watchdog := time.AfterFunc(s.opts.Watchdog, func() {
		reason.set(ErrHeartbeatTimeout)
		cancel()
	})
	defer watchdog.Stop()

	if s.opts.NetworkChange != nil {
		stop := make(chan struct{})
		defer close(stop)
		go func() {
			select {
			case _, ok := <-s.opts.NetworkChange:
				if !ok {
					return
				}
				reason.set(ErrNetworkChanged)
				cancel()
			case <-stop:
			}
		}()
	}

	resp, err := s.client.Do(req)
	if err != nil {
		if r := reason.get(); r != nil {
			return false, r
		}
		return false, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return false, &HTTPError{StatusCode: resp.StatusCode, Body: strings.TrimSpace(string(body))}
	}

	scanner := bufio.NewScanner(resp.Body)
	scanner.Buffer(make([]byte, 64*1024), 1<<20)
	for scanner.Scan() {
		watchdog.Reset(s.opts.Watchdog)
		lastData = time.Now()
		line := scanner.Bytes()
		if len(strings.TrimSpace(string(line))) == 0 {
			continue
		}
		var m model.Message
		if err := json.Unmarshal(line, &m); err != nil {
			s.log.Warn("invalid ndjson line", "err", err)
			continue
		}
		m.Raw = string(line)
		switch m.Event {
		case model.EventOpen:
			connected = true
			s.status(StatusConnected, nil)
		case model.EventMessage:
			if m.Priority <= 0 {
				m.Priority = 3
			}
			if !s.observe(&m) {
				stale++
				continue
			}
			delivered++
			s.opts.OnMessage(m)
		case model.EventMessageDel:
			if s.opts.OnMessageDelete != nil {
				s.opts.OnMessageDelete(m)
			}
		case model.EventMessageClr:
			if s.opts.OnMessageClear != nil {
				s.opts.OnMessageClear(m)
			}
		case model.EventKeepalive:
			// watchdog already reset
		default:
			// poll_request
		}
	}
	if err := scanner.Err(); err != nil {
		switch {
		case ctx.Err() != nil:
			// The owner is shutting us down.
			return connected, ctx.Err()
		case reason.get() != nil:
			// Watchdog or network change tore the stream down on purpose.
			return connected, reason.get()
		default:
			return connected, fmt.Errorf("stream read: %w", err)
		}
	}
	return connected, io.EOF
}

// errText renders a return value for the "stream closed" log line.
func errText(err error) string {
	if err == nil {
		return "eof"
	}
	return err.Error()
}

func (s *Subscriber) runPoll(ctx context.Context) {
	backoff := 5 * time.Second
	since := s.sinceString(true)
	for {
		if ctx.Err() != nil {
			s.status(StatusStopped, nil)
			return
		}
		s.status(StatusConnecting, nil)
		start, err := s.pollOnce(ctx, since)
		if err != nil {
			if ctx.Err() != nil {
				s.status(StatusStopped, nil)
				return
			}
			if isForbidden(err) && len(s.opts.Topics) > 1 {
				s.log.Warn("multi-topic poll forbidden, falling back to per-topic connections",
					"topics", s.opts.Topics, "err", err)
				s.runPerTopic(ctx, since)
				return
			}
			if isAuthError(err) {
				s.status(StatusUnauthorized, err)
			} else {
				s.status(StatusError, err)
			}
			s.log.Warn("poll failed", "retry_in", backoff, "err", err)
			if !sleepCtx(ctx, jitter(backoff)) {
				s.status(StatusStopped, nil)
				return
			}
			backoff *= 2
			if backoff > 5*time.Minute {
				backoff = 5 * time.Minute
			}
			continue
		}
		// Advance the cursor to the start of this request minus a generous
		// overlap. The overlap covers messages that landed while the request
		// was in flight and tolerates clock skew between us and the server;
		// deduplication removes the repeats.
		next := start - 60
		if next > 0 {
			since = strconv.FormatInt(next, 10)
		}
		backoff = 5 * time.Second
		s.status(StatusConnected, nil)
		if !sleepCtx(ctx, s.opts.Server.PollInterval.Std()) {
			s.status(StatusStopped, nil)
			return
		}
	}
}

// runPerTopic switches to one connection per topic after a multi-topic request
// is rejected with 403. The since cursor from the group request is carried over
// for topics that have no stored lastSeen yet. It blocks until ctx is
// cancelled.
func (s *Subscriber) runPerTopic(ctx context.Context, since string) {
	agg := newStatusAggregator(s.opts.Topics, s.status)
	changes := splitChanges(ctx, s.opts.NetworkChange, len(s.opts.Topics))
	var wg sync.WaitGroup
	for i, topic := range s.opts.Topics {
		wg.Add(1)
		go func(topic string, change <-chan struct{}) {
			defer wg.Done()
			childOpts := s.opts
			childOpts.Topics = []string{topic}
			childOpts.NetworkChange = change
			if since != "" {
				childOpts.Server.InitialSince = since
			}
			childOpts.OnStatus = func(st Status, err error) {
				agg.set(topic, st, err)
			}
			child := &Subscriber{opts: childOpts, client: s.client, log: s.log}
			child.Run(ctx)
		}(topic, changes[i])
	}
	wg.Wait()
	s.status(StatusStopped, nil)
}

// splitChanges fans a shared change channel out to n consumers, so every
// per-topic connection reacts to the same network event. A closed input closes
// every output.
func splitChanges(ctx context.Context, src <-chan struct{}, n int) []<-chan struct{} {
	outs := make([]<-chan struct{}, n)
	if src == nil {
		return outs
	}
	chans := make([]chan struct{}, n)
	for i := range chans {
		chans[i] = make(chan struct{}, 1)
		outs[i] = chans[i]
	}
	go func() {
		defer func() {
			for _, c := range chans {
				close(c)
			}
		}()
		for {
			select {
			case <-ctx.Done():
				return
			case _, ok := <-src:
				if !ok {
					return
				}
				for _, c := range chans {
					select {
					case c <- struct{}{}:
					default:
					}
				}
			}
		}
	}()
	return outs
}

type topicStatus struct {
	status Status
	err    error
}

type statusAggregator struct {
	mu      sync.Mutex
	order   []string
	topics  map[string]topicStatus
	last    Status
	lastErr string
	has     bool
	emit    func(Status, error)
}

func newStatusAggregator(topics []string, emit func(Status, error)) *statusAggregator {
	a := &statusAggregator{
		order:  append([]string(nil), topics...),
		topics: make(map[string]topicStatus, len(topics)),
		emit:   emit,
	}
	for _, topic := range topics {
		a.topics[topic] = topicStatus{status: StatusConnecting}
	}
	return a
}

func (a *statusAggregator) set(topic string, st Status, err error) {
	a.mu.Lock()
	a.topics[topic] = topicStatus{status: st, err: err}
	agg, aggErr := a.combineLocked()
	aggErrText := ""
	if aggErr != nil {
		aggErrText = aggErr.Error()
	}
	changed := !a.has || agg != a.last || aggErrText != a.lastErr
	a.last, a.lastErr, a.has = agg, aggErrText, true
	a.mu.Unlock()
	if changed {
		a.emit(agg, aggErr)
	}
}

// combineLocked prefers the most useful state for a partially working group:
// any connected topic means the service is usable, while authorization and
// transport failures only surface when nothing else is connected.
func (a *statusAggregator) combineLocked() (Status, error) {
	var connected, connecting, unauthorized, failed bool
	var authErr, firstErr error
	for _, topic := range a.order {
		ts := a.topics[topic]
		switch ts.status {
		case StatusConnected:
			connected = true
		case StatusConnecting:
			connecting = true
		case StatusUnauthorized:
			unauthorized = true
			if authErr == nil {
				authErr = ts.err
			}
		case StatusError:
			failed = true
			if firstErr == nil {
				firstErr = ts.err
			}
		}
	}
	switch {
	case connected:
		if unauthorized {
			return StatusConnected, authErr
		}
		return StatusConnected, nil
	case connecting:
		return StatusConnecting, nil
	case unauthorized:
		return StatusUnauthorized, authErr
	case failed:
		return StatusError, firstErr
	default:
		return StatusStopped, nil
	}
}

func (s *Subscriber) pollOnce(ctx context.Context, since string) (start int64, err error) {
	start = time.Now().Unix()
	u := s.buildURL(since, true)
	timeout := 2 * s.opts.Server.PollInterval.Std()
	if timeout < 30*time.Second {
		timeout = 30 * time.Second
	}
	reqCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, u, nil)
	if err != nil {
		return start, err
	}
	s.authorize(req)
	resp, err := s.client.Do(req)
	if err != nil {
		return start, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return start, &HTTPError{StatusCode: resp.StatusCode, Body: strings.TrimSpace(string(body))}
	}
	scanner := bufio.NewScanner(resp.Body)
	scanner.Buffer(make([]byte, 64*1024), 1<<20)
	for scanner.Scan() {
		line := scanner.Bytes()
		if len(strings.TrimSpace(string(line))) == 0 {
			continue
		}
		var m model.Message
		if err := json.Unmarshal(line, &m); err != nil {
			s.log.Warn("invalid ndjson line", "err", err)
			continue
		}
		m.Raw = string(line)
		switch m.Event {
		case model.EventMessage:
			if m.Priority <= 0 {
				m.Priority = 3
			}
			if !s.observe(&m) {
				continue
			}
			s.opts.OnMessage(m)
		case model.EventMessageDel:
			if s.opts.OnMessageDelete != nil {
				s.opts.OnMessageDelete(m)
			}
		case model.EventMessageClr:
			if s.opts.OnMessageClear != nil {
				s.opts.OnMessageClear(m)
			}
		}
	}
	return start, scanner.Err()
}

// observe advances the replay cursor and reports whether the message is worth
// notifying. The cursor is advanced before the age check so that a stale
// message is not replayed again on the next reconnect.
func (s *Subscriber) observe(m *model.Message) bool {
	now := time.Now()
	if m.Time > now.Unix() {
		// Clamp timestamps from a server whose clock is ahead; otherwise the
		// cursor would jump into the future and skip real messages.
		m.Time = now.Unix()
	}
	if m.Topic != "" && m.Time > 0 {
		s.opts.State.MarkSeen(m.Topic, m.Time, m.ID)
	}
	maxAge := s.opts.MaxAge
	if d, ok := s.opts.MaxAgeByTopic[m.Topic]; ok {
		maxAge = d
	}
	if maxAge <= 0 || m.Time <= 0 {
		return true
	}
	age := now.Sub(time.Unix(m.Time, 0))
	if age <= maxAge {
		return true
	}
	if s.opts.OnStale != nil {
		s.opts.OnStale(*m, age)
	}
	return false
}

func (s *Subscriber) buildURL(since string, poll bool) string {
	base := strings.TrimRight(s.opts.Server.BaseURL, "/")
	u := base + "/" + strings.Join(s.opts.Topics, ",") + "/json"
	q := url.Values{}
	if since != "" {
		q.Set("since", since)
	}
	if poll {
		q.Set("poll", "1")
	}
	if len(q) > 0 {
		u += "?" + q.Encode()
	}
	return u
}

// sinceString computes the replay cursor. On a first run without any stored
// state it returns config.initial_since, or "now" in poll mode so the whole
// cache is not replayed as a burst of toasts.
func (s *Subscriber) sinceString(poll bool) string {
	var ts int64
	if s.opts.State != nil {
		ts = s.opts.State.Since(s.opts.Topics)
	}
	if ts > 0 {
		if now := time.Now().Unix(); ts > now {
			ts = now
		}
		return strconv.FormatInt(ts, 10)
	}
	if v := strings.TrimSpace(s.opts.Server.InitialSince); v != "" {
		return v
	}
	if poll {
		return strconv.FormatInt(time.Now().Unix()-2, 10)
	}
	return ""
}

func (s *Subscriber) authorize(req *http.Request) {
	if s.opts.Server.Token != "" {
		req.Header.Set("Authorization", "Bearer "+s.opts.Server.Token)
	} else if s.opts.Server.Username != "" {
		req.SetBasicAuth(s.opts.Server.Username, s.opts.Server.Password)
	}
}

func (s *Subscriber) status(st Status, err error) {
	if s.opts.OnStatus != nil {
		s.opts.OnStatus(st, err)
	}
}

type noopState struct{}

func (noopState) Since([]string) int64           { return 0 }
func (noopState) LastID(string) string           { return "" }
func (noopState) MarkSeen(string, int64, string) {}

// HTTPError is returned for non-200 responses.
type HTTPError struct {
	StatusCode int
	Body       string
}

func (e *HTTPError) Error() string {
	if e.Body == "" {
		return fmt.Sprintf("http %d", e.StatusCode)
	}
	return fmt.Sprintf("http %d: %s", e.StatusCode, e.Body)
}

func isAuthError(err error) bool {
	var he *HTTPError
	if errors.As(err, &he) {
		return he.StatusCode == http.StatusUnauthorized || he.StatusCode == http.StatusForbidden
	}
	return false
}

func isForbidden(err error) bool {
	var he *HTTPError
	return errors.As(err, &he) && he.StatusCode == http.StatusForbidden
}

func sleepCtx(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

func jitter(d time.Duration) time.Duration {
	if d <= 0 {
		return d
	}
	factor := 0.8 + rand.Float64()*0.4 //nolint:gosec // timing jitter only
	return time.Duration(float64(d) * factor)
}
