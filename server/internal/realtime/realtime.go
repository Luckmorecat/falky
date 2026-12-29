// Package realtime is the live-update hub. It holds every open live-update
// WebSocket, sends each published event to the connections allowed to receive
// it, closes connections that stop answering heartbeats and disconnects
// clients that fall behind. Connections carry events from the server only.
package realtime

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/kisshot/falky/server/internal/identity"
)

// Event is one live update, as published.
type Event struct {
	// SessionID targets one authenticated session. RequestID targets one anonymous
	// request instead; private events are never ordinary broadcasts.
	SessionID string
	RequestID string
	// VisitorID targets every ordinary connection of one identity instead,
	// across its sessions; no one else gets it.
	VisitorID string
	// RoomID, when set, is the room the event is about: only connections
	// whose subscriber may receive events about that room get it. When
	// empty, every ordinary connection gets it. Private scopes take precedence.
	RoomID string
	// AboutIdentityID, when set, is the identity the event is about: only that
	// identity's connections and those whose subscriber may see it get it.
	AboutIdentityID string
	// Data is the encoded event, sent as one text message.
	Data []byte
}

// Subscriber selects either an authenticated browser or a private request scope.
type Subscriber struct {
	// RequestID selects a candidate connection, excluded from ordinary events and presence.
	RequestID string
	// CandidateIP groups candidate admission quotas; it is not identity evidence.
	CandidateIP string
	// Initial is queued during registration before the admission gate is released.
	Initial []Event
	// Deadline bounds request authorization independently of heartbeat and maintenance.
	Deadline time.Time
	// Terminal delivers the initial state and closes instead of retaining a subscription.
	Terminal  bool
	VisitorID string
	Session   identity.Session
	// Registered releases the admission gate after the hub can fence this
	// connection, including an upgrade that has not completed yet.
	Registered func()
	// Authorized rechecks current access before delivery and during maintenance.
	Authorized func(context.Context) bool
	// Ticket is what Hub.Ticket returned before the visitor's access was
	// checked.
	Ticket Ticket
	// MayReceive reports whether events about the room roomID may reach the
	// visitor. It is asked again for each such event; nil allows every room.
	MayReceive func(ctx context.Context, roomID string) bool
	// MaySee reports whether events about the identity identityID may reach
	// the subscriber's identity. It is asked again for each such event; nil
	// allows every identity.
	MaySee func(ctx context.Context, identityID string) bool
}

func (s Subscriber) isCandidate() bool { return s.RequestID != "" }

// StatusBehind is the close code of a connection whose client fell behind:
// its queue of events waiting to be sent filled up.
const StatusBehind websocket.StatusCode = 4000

// StatusRevoked is the close code of a connection whose visitor's access
// was revoked: see Hub.Revoke.
const StatusRevoked websocket.StatusCode = 4001

// Ticket marks whether a connection's access was checked before or after
// each Hub.Revoke.
type Ticket struct {
	revocations uint64
}

// Defaults of the options.
const (
	defaultPongTimeout = 10 * time.Second
	defaultQueueSize   = 128
	// writeTimeout bounds sending one event, so that a stalled connection
	// cannot hold its sender forever.
	writeTimeout = 10 * time.Second
)

// Hub fans events out to the open connections.
type Hub struct {
	logger         *slog.Logger
	pongTimeout    time.Duration
	queueSize      int
	candidateIPCap int
	candidateCap   int
	connected      func(visitorID string, connected bool)

	mu    sync.Mutex
	conns map[*conn]struct{}
	// visitors counts the open connections of each connected visitor.
	visitors map[string]int
	// revocations counts the calls of Revoke.
	revocations uint64
	closed      bool
	serving     sync.WaitGroup
}

// Option changes how New sets up the Hub.
type Option func(*Hub)

// WithLogger logs to logger instead of discarding.
func WithLogger(logger *slog.Logger) Option {
	return func(h *Hub) { h.logger = logger }
}

// WithPongTimeout bounds each connection's response to a scheduled heartbeat.
func WithPongTimeout(timeout time.Duration) Option {
	return func(h *Hub) { h.pongTimeout = timeout }
}

// WithQueueSize makes each connection hold at most n events waiting to be
// sent; a connection with n waiting when another is published is closed with
// StatusBehind.
func WithQueueSize(n int) Option {
	return func(h *Hub) { h.queueSize = n }
}

// WithConnectedFunc calls f with connected true when a visitor's first
// connection opens and with connected false when their last one closes. A
// connection opens once its upgrade has succeeded; a failed upgrade opens
// nothing. The calls for one visitor alternate, starting with true. f runs
// while the Hub is locked, so it must be quick and must not call the Hub.
func WithConnectedFunc(f func(visitorID string, connected bool)) Option {
	return func(h *Hub) { h.connected = f }
}

// WithCandidateCaps bounds registered and in-flight candidate upgrades.
func WithCandidateCaps(perIP, global int) Option {
	return func(h *Hub) { h.candidateIPCap = perIP; h.candidateCap = global }
}

// New returns a Hub with no connections.
func New(opts ...Option) *Hub {
	h := &Hub{
		logger:         slog.New(slog.DiscardHandler),
		pongTimeout:    defaultPongTimeout,
		queueSize:      defaultQueueSize,
		candidateIPCap: 16, candidateCap: 1024,
		connected: func(string, bool) {},
		conns:     make(map[*conn]struct{}),
		visitors:  make(map[string]int),
	}
	for _, opt := range opts {
		opt(h)
	}
	return h
}

// conn is one open connection.
type conn struct {
	sub   Subscriber
	queue chan Event
	// ended is closed when the hub lets go of the connection; status is then
	// the close code to end it with, if it is still open.
	ended  chan struct{}
	status websocket.StatusCode
	reason string
	// notice, when set, is sent before closing.
	notice  []byte
	limited bool
	// open is set once the upgrade has succeeded and the connection counts
	// as one of its visitor's.
	open bool
	ws   *websocket.Conn
}

// Publish queues e on every open connection without waiting for any of them.
// A connection whose queue is full is closed with StatusBehind; its client
// catches up through the HTTP API.
func (h *Hub) Publish(e Event) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for c := range h.conns {
		if !eventMatches(e, c.sub) {
			continue
		}
		select {
		case c.queue <- e:
		default:
			h.logger.Info("live connection fell behind; closing it", "visitor", c.sub.VisitorID)
			h.removeLocked(c, StatusBehind, "fell behind; catch up and reconnect")
		}
	}
}

func eventMatches(e Event, sub Subscriber) bool {
	if sub.isCandidate() {
		return e.RequestID == sub.RequestID && e.SessionID == ""
	}
	if e.RequestID != "" {
		return false
	}
	if e.VisitorID != "" {
		return e.VisitorID == sub.VisitorID
	}
	return e.SessionID == "" || e.SessionID == sub.Session.ID
}

// Revoke ends every connection whose visitor's access was checked before it:
// each one registered is sent notice and then closed with StatusRevoked, and
// Serve refuses, with the same close code, one whose Ticket was taken before
// Revoke. Connections checked afterwards are not affected.
func (h *Hub) Revoke(notice []byte) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.revocations++
	for c := range h.conns {
		c.notice = notice
		h.removeLocked(c, StatusRevoked, "access revoked")
	}
}

// RevokeSessions ends exactly the matching browser sessions. New sessions of
// a recovered account retain their newer security generation.
func (h *Hub) RevokeSessions(matches func(identity.Session) bool, notice []byte) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for c := range h.conns {
		if matches(c.sub.Session) {
			c.notice = notice
			h.removeLocked(c, StatusRevoked, "access revoked")
		}
	}
}

// RefreshIdentity gives legacy clients a retryable reconnect to refresh /me.
func (h *Hub) RefreshIdentity(visitorID string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for c := range h.conns {
		if c.sub.VisitorID == visitorID {
			h.removeLocked(c, websocket.StatusGoingAway, "identity changed; reconnect")
		}
	}
}

// Ticket returns the ticket of a connection whose visitor's access is about
// to be checked. Take it before the check, so that Serve can refuse the
// connection if Revoke ran in between.
func (h *Hub) Ticket() Ticket {
	h.mu.Lock()
	defer h.mu.Unlock()
	return Ticket{revocations: h.revocations}
}

// Serve upgrades the request to a WebSocket for sub and sends it events until
// the connection ends. The caller has checked the request's Origin and
// resolved its visitor; Serve accepts any origin. The connection receives
// every event published once its upgrade has begun. Serve reports whether the
// connection opened: false when the upgrade failed, the Hub was shut down, or
// the visitor's access was revoked since sub's ticket was taken.
func (h *Hub) Serve(w http.ResponseWriter, r *http.Request, sub Subscriber) (opened bool) {
	c := &conn{sub: sub, queue: make(chan Event, max(h.queueSize, len(sub.Initial))), ended: make(chan struct{})}
	registered := h.add(c)
	if sub.Registered != nil {
		sub.Registered()
	}
	if c.limited {
		w.Header().Set("Retry-After", "1")
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte(`{"code":"rate_limited","message":"candidate connection capacity reached"}`))
		return false
	}
	ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
	if err != nil {
		h.logger.Debug("live connection refused", "error", err) // Accept answered the request
		if registered {
			h.remove(c)
			h.serving.Done()
		}
		return false
	}
	if !registered {
		_ = ws.Close(c.status, c.reason)
		return false
	}
	defer h.serving.Done()
	defer h.remove(c)
	opened = h.opened(c, ws)

	ctx, cancel := context.WithCancel(r.Context())
	var wg sync.WaitGroup
	wg.Go(func() { h.send(ctx, c, ws) })
	wg.Go(func() {
		var deadline <-chan time.Time
		if !sub.Deadline.IsZero() {
			timer := time.NewTimer(time.Until(sub.Deadline))
			defer timer.Stop()
			deadline = timer.C
		}
		select {
		case <-deadline:
			h.mu.Lock()
			h.removeLocked(c, StatusRevoked, "request deadline reached")
			h.mu.Unlock()
		case <-ctx.Done():
			return
		case <-c.ended:
		}
		select {
		case <-ctx.Done():
		case <-c.ended:
			if c.notice != nil {
				wctx, cancel := context.WithTimeout(ctx, writeTimeout)
				_ = ws.Write(wctx, websocket.MessageText, c.notice)
				cancel()
			}
			_ = ws.Close(c.status, c.reason)
		}
	})
	discardIncoming(ctx, ws)
	cancel()
	wg.Wait()
	_ = ws.CloseNow()
	return opened
}

// add registers c to receive events, unless the Hub is shut down or c's
// access was revoked; then it sets the status to close c with. It does not
// count c as open yet: its upgrade may still fail.
func (h *Hub) add(c *conn) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	switch {
	case h.closed:
		c.status, c.reason = websocket.StatusGoingAway, "server shutting down"
		return false
	case c.sub.Ticket.revocations != h.revocations:
		c.status, c.reason = StatusRevoked, "access revoked"
		return false
	}
	if c.sub.isCandidate() {
		var previous *conn
		total, perIP := 0, 0
		for existing := range h.conns {
			if !existing.sub.isCandidate() {
				continue
			}
			if existing.sub.RequestID == c.sub.RequestID {
				previous = existing
				continue
			}
			total++
			if existing.sub.CandidateIP == c.sub.CandidateIP {
				perIP++
			}
		}
		if total >= h.candidateCap || perIP >= h.candidateIPCap {
			c.limited = true
			return false
		}
		if previous != nil {
			h.removeLocked(previous, websocket.StatusGoingAway, "candidate replaced; reconnect")
		}
	}
	h.serving.Add(1)
	h.conns[c] = struct{}{}
	for _, e := range c.sub.Initial {
		if !eventMatches(e, c.sub) {
			continue
		}
		select {
		case c.queue <- e:
		default:
			h.removeLocked(c, StatusBehind, "snapshot exceeds queue")
			return true
		}
	}
	if c.sub.Terminal {
		if len(c.sub.Initial) > 0 {
			c.notice = c.sub.Initial[len(c.sub.Initial)-1].Data
		}
		h.removeLocked(c, StatusRevoked, "request terminal")
	}
	return true
}

// opened counts c, whose upgrade has succeeded, as one of its visitor's open
// connections, unless the Hub has already let go of it. It reports whether it
// did.
func (h *Hub) opened(c *conn, ws *websocket.Conn) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if _, ok := h.conns[c]; !ok {
		return false
	}
	c.ws = ws
	c.open = true
	if c.sub.isCandidate() {
		return true
	}
	h.visitors[c.sub.VisitorID]++
	if h.visitors[c.sub.VisitorID] == 1 {
		h.connected(c.sub.VisitorID, true)
	}
	return true
}

// remove unregisters c, which has ended by itself.
func (h *Hub) remove(c *conn) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.removeLocked(c, websocket.StatusNormalClosure, "")
}

// removeLocked unregisters c if it still is registered, and has it closed
// with status and reason if it is still open.
func (h *Hub) removeLocked(c *conn, status websocket.StatusCode, reason string) {
	if _, ok := h.conns[c]; !ok {
		return
	}
	delete(h.conns, c)
	c.status, c.reason = status, reason
	close(c.ended)
	if !c.open || c.sub.isCandidate() {
		return
	}
	id := c.sub.VisitorID
	h.visitors[id]--
	if h.visitors[id] == 0 {
		delete(h.visitors, id)
		h.connected(id, false)
	}
}

// send writes c's queued events to ws until ctx is done or a write fails.
func (h *Hub) send(ctx context.Context, c *conn, ws *websocket.Conn) {
	for {
		var e Event
		select {
		case <-ctx.Done():
			return
		case <-c.ended: // being closed: what is left, the client catches up on
			return
		case e = <-c.queue:
		}
		if c.sub.Authorized != nil && !c.sub.Authorized(ctx) {
			h.mu.Lock()
			h.removeLocked(c, StatusRevoked, "session expired or revoked")
			h.mu.Unlock()
			return
		}
		if e.RoomID != "" && c.sub.MayReceive != nil && !c.sub.MayReceive(ctx, e.RoomID) {
			continue
		}
		if e.AboutIdentityID != "" && e.AboutIdentityID != c.sub.VisitorID && c.sub.MaySee != nil && !c.sub.MaySee(ctx, e.AboutIdentityID) {
			continue
		}
		wctx, cancel := context.WithTimeout(ctx, writeTimeout)
		err := ws.Write(wctx, websocket.MessageText, e.Data)
		cancel()
		if err != nil {
			h.logger.Debug("live connection write failed", "visitor", c.sub.VisitorID, "error", err)
			_ = ws.CloseNow()
			return
		}
	}
}

// Heartbeat pings a snapshot concurrently, without authorization or database
// work. Each socket has its own deadline, so a missed pong cannot delay peers.
func (h *Hub) Heartbeat(ctx context.Context) {
	h.mu.Lock()
	var conns []*conn
	for c := range h.conns {
		if c.open {
			conns = append(conns, c)
		}
	}
	h.mu.Unlock()
	var running sync.WaitGroup
	for _, c := range conns {
		running.Go(func() {
			pctx, cancel := context.WithTimeout(ctx, h.pongTimeout)
			defer cancel()
			if err := c.ws.Ping(pctx); err != nil {
				if ctx.Err() != nil {
					return
				}
				h.logger.Debug("live connection missed a heartbeat; closing it", "visitor", c.sub.VisitorID, "error", err)
				_ = c.ws.CloseNow()
			}
		})
	}
	running.Wait()
}

// ValidateSessions closes invalid established access. The caller holds the
// lifecycle gate, while validation itself never holds the hub's socket lock.
func (h *Hub) ValidateSessions(ctx context.Context) {
	h.validateSessions(ctx, false)
}

// ValidateBrowserSessions fences ordinary access before maintenance needs the
// writer. Candidate terminal hints come from committed approval cleanup.
func (h *Hub) ValidateBrowserSessions(ctx context.Context) {
	h.validateSessions(ctx, true)
}

func (h *Hub) validateSessions(ctx context.Context, browserOnly bool) {
	h.mu.Lock()
	var conns []*conn
	for c := range h.conns {
		if browserOnly && c.sub.isCandidate() {
			continue
		}
		conns = append(conns, c)
	}
	h.mu.Unlock()
	for _, c := range conns {
		if ctx.Err() != nil {
			return
		}
		if c.sub.Authorized != nil && !c.sub.Authorized(ctx) && ctx.Err() == nil {
			h.mu.Lock()
			h.removeLocked(c, StatusRevoked, "session expired or revoked")
			h.mu.Unlock()
		}
	}
}

// discardIncoming reads ws until it closes, which keeps control frames
// (pongs, the peer's close) flowing, and throws away every data message.
func discardIncoming(ctx context.Context, ws *websocket.Conn) {
	for {
		_, r, err := ws.Reader(ctx)
		if err == nil {
			_, err = io.Copy(io.Discard, r)
		}
		if err != nil {
			return
		}
	}
}

// Shutdown closes every connection with close code 1001 (going away), refuses
// new ones, and waits until each has ended or ctx is done.
func (h *Hub) Shutdown(ctx context.Context) error {
	h.mu.Lock()
	h.closed = true
	for c := range h.conns {
		h.removeLocked(c, websocket.StatusGoingAway, "server shutting down")
	}
	h.mu.Unlock()

	done := make(chan struct{})
	go func() {
		h.serving.Wait()
		close(done)
	}()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return fmt.Errorf("live connections still open: %w", ctx.Err())
	}
}
