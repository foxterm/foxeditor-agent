package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/quic-go/quic-go"
	"github.com/tinylib/msgp/msgp"

	"github.com/foxterm/foxeditor-agent/internal/protocol"
	"github.com/foxterm/foxeditor-agent/internal/transport"
)

// This file intentionally sorts before the other files containing Session
// methods. gobind recreates the per-type documentation map when it encounters
// a type declaration, so keeping the Session declaration in an early-sorting
// file preserves the doc comments of methods declared in later files. Keep
// the Session type declaration here (or in a file that sorts before every
// Session method file) when moving or adding code.

// wireEnvelope is the decoded view of a message used by the typed API. The
// outer transport frame is msgp; channel payloads are msgp-encoded typed
// structures, except for raw LSP JSON-RPC message payloads.
type wireEnvelope struct {
	ID            string          `json:"id,omitempty"`
	Channel       string          `json:"channel"`
	Action        string          `json:"action"`
	SessionID     string          `json:"sessionId,omitempty"`
	Language      string          `json:"language,omitempty"`
	WorkspaceRoot string          `json:"workspaceRoot,omitempty"`
	PayloadFormat uint8           `json:"-"`
	Seq           uint64          `json:"-"`
	OK            bool            `json:"-"`
	ErrorCode     string          `json:"-"`
	ErrorMessage  string          `json:"-"`
	Payload       json.RawMessage `json:"payload"`
}

type dispatchItem struct {
	event      *Event
	closed     bool
	reason     string
	bytes      int64
	highVolume bool
}

var errTransportLost = errors.New("connection lost")

const (
	// eventQueueCompactThreshold is the number of consumed entries that triggers
	// compaction of the live tail.
	eventQueueCompactThreshold = 1024
	// eventQueueIdleCapacity bounds the backing array retained by an empty queue.
	eventQueueIdleCapacity = 1024
	// defaultEventQueueMaxItems and defaultEventQueueMaxBytes bound the SDK
	// event queue. High-volume output can be dropped with gap accounting; the
	// default leaves room for a burst of control/LSP events.
	defaultEventQueueMaxItems = 4096
	defaultEventQueueMaxBytes = int64(16 << 20)
	// maxPendingEventGapKeys bounds the bookkeeping for session/channel pairs
	// whose next event has not arrived yet.
	maxPendingEventGapKeys = 256
)

type eventGapKey struct {
	sessionID string
	channel   string
}

type eventGapCounts struct {
	events int
	bytes  int64
}

// eventQueue is a bounded, ordered queue of events and close notifications.
//
// Stream readers never block on this queue. A slow handler can therefore
// never stall a response reader, even when the handler calls a synchronous
// Session method from inside a callback. Memory is bounded by both item count
// and payload bytes.
//
// When the queue is full, terminal output and LSP stderr are
// dropped first and their counts are attached to the next event for the same
// session/channel. Control events evict queued high-volume events before they
// are dropped. In the pathological case where the queue is full of control
// events, the oldest queued event is evicted to make room (and its loss is
// carried the same way). Close notifications bypass the limits and remain
// ordered after already-queued events.
type eventQueue struct {
	mu              sync.Mutex
	cond            *sync.Cond
	items           []dispatchItem
	head            int
	stopped         bool
	bytes           int64
	highVolumeItems int
	highVolumeBytes int64
	maxItems        int
	maxBytes        int64
	gaps            map[eventGapKey]eventGapCounts
}

func newEventQueue() *eventQueue {
	q := &eventQueue{
		maxItems: defaultEventQueueMaxItems,
		maxBytes: defaultEventQueueMaxBytes,
	}
	q.cond = sync.NewCond(&q.mu)
	return q
}

func (q *eventQueue) push(item dispatchItem) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.stopped {
		return
	}
	if item.closed {
		// A close notification is tiny and must be delivered after queued
		// events. It bypasses the normal limits by exactly one item.
		item.bytes = 0
		item.highVolume = false
		q.items = append(q.items, item)
		q.cond.Signal()
		return
	}
	if item.event == nil {
		return
	}
	event := item.event
	size := eventMemoryBytes(event)
	highVolume := isHighVolumeEvent(event)
	if size > q.maxBytes {
		q.recordDropLocked(event, size)
		return
	}
	if q.countLocked() >= q.maxItems || q.bytes+size > q.maxBytes {
		if highVolume {
			q.recordDropLocked(event, size)
			return
		}
		for (q.countLocked() >= q.maxItems || q.bytes+size > q.maxBytes) &&
			q.highVolumeItems > 0 {
			if !q.evictOldestHighVolumeLocked() {
				break
			}
		}
		for (q.countLocked() >= q.maxItems || q.bytes+size > q.maxBytes) &&
			q.countLocked() > 0 {
			if !q.evictOldestAnyLocked() {
				break
			}
		}
		if q.countLocked() >= q.maxItems || q.bytes+size > q.maxBytes {
			q.recordDropLocked(event, size)
			return
		}
	}
	q.attachPendingGapLocked(event)
	item.bytes = size
	item.highVolume = highVolume
	q.items = append(q.items, item)
	q.bytes += size
	if highVolume {
		q.highVolumeItems++
		q.highVolumeBytes += size
	}
	q.cond.Signal()
}

func (q *eventQueue) finish() {
	q.mu.Lock()
	q.stopped = true
	q.cond.Broadcast()
	q.mu.Unlock()
}

func (q *eventQueue) stop() {
	q.mu.Lock()
	q.items = nil
	q.head = 0
	q.stopped = true
	q.bytes = 0
	q.highVolumeItems = 0
	q.highVolumeBytes = 0
	q.gaps = nil
	q.cond.Broadcast()
	q.mu.Unlock()
}

func (q *eventQueue) pop() (dispatchItem, bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	for q.head == len(q.items) && !q.stopped {
		q.cond.Wait()
	}
	if q.head == len(q.items) {
		return dispatchItem{}, false
	}
	item := q.items[q.head]
	q.bytes -= item.bytes
	if item.highVolume {
		q.highVolumeItems--
		q.highVolumeBytes -= item.bytes
	}
	q.items[q.head] = dispatchItem{}
	q.head++
	switch {
	case q.head == len(q.items):
		q.items = q.items[:0]
		q.head = 0
		if cap(q.items) > eventQueueIdleCapacity {
			q.items = nil
		}
	case q.head >= eventQueueCompactThreshold && q.head*2 >= len(q.items):
		remaining := len(q.items) - q.head
		copy(q.items, q.items[q.head:])
		for index := remaining; index < len(q.items); index++ {
			q.items[index] = dispatchItem{}
		}
		q.items = q.items[:remaining]
		q.head = 0
	}
	return item, true
}

func (q *eventQueue) countLocked() int {
	return len(q.items) - q.head
}

func (q *eventQueue) evictOldestHighVolumeLocked() bool {
	for index := q.head; index < len(q.items); index++ {
		if q.items[index].highVolume {
			q.dropQueuedEventLocked(index)
			return true
		}
	}
	return false
}

func (q *eventQueue) evictOldestAnyLocked() bool {
	if q.countLocked() == 0 {
		return false
	}
	q.dropQueuedEventLocked(q.head)
	return true
}

// dropQueuedEventLocked removes one event and transfers its own gap (plus any
// gaps already attached to it) to the next queued event of the same
// session/channel, or to the pending map when no such event is queued.
func (q *eventQueue) dropQueuedEventLocked(index int) {
	item := q.items[index]
	gap := eventGapCounts{events: 1, bytes: item.bytes}
	key := eventGapKey{}
	if item.event != nil {
		key = eventGapKey{sessionID: item.event.SessionID, channel: item.event.Channel}
		gap.events += item.event.DroppedEvents
		gap.bytes += item.event.DroppedBytes
	}
	q.bytes -= item.bytes
	if item.highVolume {
		q.highVolumeItems--
		q.highVolumeBytes -= item.bytes
	}
	copy(q.items[index:], q.items[index+1:])
	q.items[len(q.items)-1] = dispatchItem{}
	q.items = q.items[:len(q.items)-1]
	if q.head == len(q.items) {
		q.items = q.items[:0]
		q.head = 0
		if cap(q.items) > eventQueueIdleCapacity {
			q.items = nil
		}
	}
	if item.event == nil {
		return
	}
	for next := index; next < len(q.items); next++ {
		if q.items[next].event == nil {
			continue
		}
		candidate := q.items[next].event
		if candidate.SessionID == key.sessionID && candidate.Channel == key.channel {
			candidate.DroppedEvents += gap.events
			candidate.DroppedBytes += gap.bytes
			return
		}
	}
	q.addPendingGapLocked(key, gap)
}

func (q *eventQueue) recordDropLocked(event *Event, size int64) {
	q.addPendingGapLocked(
		eventGapKey{sessionID: event.SessionID, channel: event.Channel},
		eventGapCounts{events: 1, bytes: size},
	)
}

func (q *eventQueue) addPendingGapLocked(key eventGapKey, delta eventGapCounts) {
	if q.gaps == nil {
		q.gaps = make(map[eventGapKey]eventGapCounts)
	}
	if existing, ok := q.gaps[key]; ok {
		existing.events += delta.events
		existing.bytes += delta.bytes
		q.gaps[key] = existing
		return
	}
	if len(q.gaps) >= maxPendingEventGapKeys {
		for old := range q.gaps {
			delete(q.gaps, old)
			break
		}
	}
	q.gaps[key] = delta
}

func (q *eventQueue) attachPendingGapLocked(event *Event) {
	if len(q.gaps) == 0 {
		return
	}
	key := eventGapKey{sessionID: event.SessionID, channel: event.Channel}
	gap, ok := q.gaps[key]
	if !ok {
		return
	}
	event.DroppedEvents += gap.events
	event.DroppedBytes += gap.bytes
	delete(q.gaps, key)
}

func isHighVolumeEvent(event *Event) bool {
	if event == nil {
		return false
	}
	switch event.Channel {
	case protocol.ChannelTerminal:
		return event.Action == protocol.ActionOutput
	case protocol.ChannelLSP:
		return event.Action == protocol.ActionStderr
	default:
		return false
	}
}

func eventMemoryBytes(event *Event) int64 {
	if event == nil {
		return 0
	}
	size := int64(256 +
		len(event.Data) + len(event.Text) + len(event.PayloadJSON) +
		len(event.ErrorMessage) + len(event.Status) + len(event.WorkspaceRoot) +
		len(event.SessionID) + len(event.Language) +
		len(event.Action) + len(event.Channel) + len(event.ErrorCode) +
		len(event.Signal))
	return size
}

// sessionConnection is one transport incarnation of a logical Session. A
// reconnect swaps in a new sessionConnection while the Session object, events
// and public handles stay alive.
type sessionConnection struct {
	qconn   *transport.Conn
	control *transport.Stream
	lost    chan struct{}
	lostOne sync.Once
}

func newSessionConnection(qconn *transport.Conn) *sessionConnection {
	return &sessionConnection{
		qconn:   qconn,
		control: qconn.Control(),
		lost:    make(chan struct{}),
	}
}

func (c *sessionConnection) markLost() {
	if c == nil {
		return
	}
	c.lostOne.Do(func() { close(c.lost) })
}

// Session is an authenticated QUIC connection to one agent.
//
// A Session is created by Client.ConnectLocal and remains the same logical
// handle across automatic transport reconnects; terminal, LSP and LSP install
// sessions are reattached and buffered events are replayed. Call Close when the
// session is no longer needed. Server-initiated events are delivered to the
// EventHandler supplied to ConnectLocal; the initial system/ready event is
// consumed by ConnectLocal and exposed through Host.
//
// Methods are safe for concurrent calls. Callbacks run on a separate goroutine
// and are serialized in arrival order.
type Session struct {
	current        atomic.Pointer[sessionConnection]
	dialMu         sync.RWMutex
	dial           func() (*transport.Conn, error)
	connectTimeout time.Duration
	reconnectMu    sync.Mutex
	reconnecting   bool

	seqMu    sync.Mutex
	lastSeq  map[string]uint64
	inputSeq map[string]uint64

	handlerMu sync.RWMutex
	handler   EventHandler

	requestTimeoutMS atomic.Int64

	pendingMu sync.Mutex
	pending   map[string]chan wireEnvelope

	streamsMu      sync.Mutex
	sessionStreams map[string]*transport.Stream

	done      chan struct{}
	doneOnce  sync.Once
	reasonMu  sync.RWMutex
	closeNote string

	hostMu   sync.RWMutex
	hostInfo *HostInfo

	connected  atomic.Bool
	userClosed atomic.Bool

	closeNotifyOnce sync.Once

	queue          *eventQueue
	dispatcherOnce sync.Once
}

func newSession(qconn *transport.Conn, handler EventHandler) *Session {
	session := &Session{
		handler:        handler,
		pending:        make(map[string]chan wireEnvelope),
		sessionStreams: make(map[string]*transport.Stream),
		done:           make(chan struct{}),
		queue:          newEventQueue(),
		lastSeq:        make(map[string]uint64),
		inputSeq:       make(map[string]uint64),
	}
	session.current.Store(newSessionConnection(qconn))
	return session
}

func (s *Session) startDispatcher() {
	if s == nil || s.queue == nil {
		return
	}
	handler := s.currentHandler()
	if handler == nil {
		return
	}
	s.dispatcherOnce.Do(func() {
		go s.dispatchLoop(handler)
	})
}

func (s *Session) dispatchLoop(handler EventHandler) {
	for {
		item, ok := s.queue.pop()
		if !ok {
			return
		}
		if item.closed {
			handler.OnClosed(item.reason)
			s.clearHandler()
			return
		}
		if item.event != nil {
			handler.OnEvent(item.event)
		}
	}
}

func (s *Session) currentHandler() EventHandler {
	if s == nil {
		return nil
	}
	s.handlerMu.RLock()
	defer s.handlerMu.RUnlock()
	return s.handler
}

func (s *Session) clearHandler() {
	if s == nil {
		return
	}
	s.handlerMu.Lock()
	s.handler = nil
	s.handlerMu.Unlock()
}

func (s *Session) handleEventEnvelope(env wireEnvelope) {
	if s == nil || s.userClosed.Load() {
		return
	}
	if env.SessionID != "" && env.Seq > 0 {
		s.seqMu.Lock()
		if env.Seq <= s.lastSeq[env.SessionID] {
			s.seqMu.Unlock()
			return
		}
		s.lastSeq[env.SessionID] = env.Seq
		s.seqMu.Unlock()
	}
	if s.currentHandler() == nil {
		return
	}
	s.queue.push(dispatchItem{event: buildEvent(env)})
}

func (s *Session) lastEventSeq(sessionID string) uint64 {
	if s == nil {
		return 0
	}
	s.seqMu.Lock()
	defer s.seqMu.Unlock()
	return s.lastSeq[sessionID]
}

func (s *Session) nextInputSeq(sessionID string) uint64 {
	s.seqMu.Lock()
	defer s.seqMu.Unlock()
	if s.inputSeq == nil {
		s.inputSeq = make(map[string]uint64)
	}
	s.inputSeq[sessionID]++
	return s.inputSeq[sessionID]
}

func (s *Session) isReconnecting() bool {
	s.reconnectMu.Lock()
	defer s.reconnectMu.Unlock()
	return s.reconnecting
}

// waitForReconnect blocks until the reconnect loop finished reattaching
// sessions, the session closes, or the wait times out.
func (s *Session) waitForReconnect() error {
	deadline := time.Now().Add(30 * time.Second)
	for {
		select {
		case <-s.done:
			return s.connectionError()
		default:
		}
		s.reconnectMu.Lock()
		reconnecting := s.reconnecting
		s.reconnectMu.Unlock()
		if !reconnecting && s.connected.Load() {
			return nil
		}
		if time.Now().After(deadline) {
			return errors.New("timed out waiting for reconnect")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func (s *Session) handleResponse(env wireEnvelope) {
	s.pendingMu.Lock()
	channel, ok := s.pending[env.ID]
	if ok {
		delete(s.pending, env.ID)
	}
	s.pendingMu.Unlock()
	if !ok {
		return
	}
	select {
	case channel <- env:
	default:
	}
}

func (s *Session) handleTransportLoss(state *sessionConnection, err error) {
	if s == nil || state == nil || s.userClosed.Load() {
		return
	}
	if s.current.Load() != state {
		return
	}
	select {
	case <-state.lost:
		return
	default:
	}
	var appErr *quic.ApplicationError
	if errors.As(err, &appErr) {
		// The server closed this connection deliberately (shutdown, token
		// rotation or a protocol failure), so do not reconnect.
		s.finishUnexpectedLoss(state, err)
		return
	}
	state.markLost()
	_ = state.qconn.Close()
	s.connected.Store(false)
	s.startReconnect()
}

// finishUnexpectedLoss ends the Session and delivers OnClosed exactly once.
func (s *Session) finishUnexpectedLoss(state *sessionConnection, err error) {
	s.closeNotifyOnce.Do(func() {
		reason := "connection closed"
		if err != nil {
			reason = "connection closed: " + err.Error()
		}
		if state != nil {
			state.markLost()
			_ = state.qconn.Close()
		}
		s.connected.Store(false)
		s.finishConnection(reason)
		if s.userClosed.Load() {
			s.queue.finish()
			return
		}
		if s.currentHandler() != nil {
			s.queue.push(dispatchItem{closed: true, reason: reason})
		}
		s.queue.finish()
	})
}

// startReconnect launches one background reconnect loop. Multiple readers may
// observe the same transport failure; only the first starts the loop.
func (s *Session) setDial(dial func() (*transport.Conn, error)) {
	s.dialMu.Lock()
	s.dial = dial
	s.dialMu.Unlock()
}

func (s *Session) currentDial() func() (*transport.Conn, error) {
	s.dialMu.RLock()
	defer s.dialMu.RUnlock()
	return s.dial
}

func (s *Session) startReconnect() {
	if s == nil || s.currentDial() == nil {
		return
	}
	s.reconnectMu.Lock()
	if s.reconnecting || s.userClosed.Load() {
		s.reconnectMu.Unlock()
		return
	}
	s.reconnecting = true
	s.reconnectMu.Unlock()
	go s.reconnectLoop()
}

func (s *Session) reconnectLoop() {
	delay := 100 * time.Millisecond
	for {
		if s.userClosed.Load() {
			s.finishReconnect()
			return
		}
		dial := s.currentDial()
		if dial == nil {
			s.finishReconnect()
			return
		}
		qconn, err := dial()
		if err == nil {
			state := newSessionConnection(qconn)
			readyErr := s.prepareControlReady(state.control, s.connectTimeout)
			if readyErr == nil {
				if s.userClosed.Load() {
					_ = qconn.Close()
					s.finishReconnect()
					return
				}
				old := s.current.Swap(state)
				if old != nil {
					old.markLost()
					_ = old.qconn.Close()
				}
				s.startConnectionWatcher(state)
				s.startControlReader(state)
				s.connected.Store(true)
				s.resumeSessions(state)
				s.finishReconnect()
				return
			}
			_ = qconn.Close()
		}
		timer := time.NewTimer(delay)
		select {
		case <-s.done:
			timer.Stop()
			s.finishReconnect()
			return
		case <-timer.C:
		}
		if delay < 5*time.Second {
			delay *= 2
			if delay > 5*time.Second {
				delay = 5 * time.Second
			}
		}
	}
}

func (s *Session) finishReconnect() {
	s.reconnectMu.Lock()
	s.reconnecting = false
	s.reconnectMu.Unlock()
}

// resumeSessions reattaches every logical session this Session knows about on
// the newly established transport and replays events after the last sequence
// number received for each one.
func (s *Session) resumeSessions(state *sessionConnection) {
	s.streamsMu.Lock()
	ids := make([]string, 0, len(s.sessionStreams))
	for id := range s.sessionStreams {
		ids = append(ids, id)
	}
	// Old streams belong to the lost transport.
	s.sessionStreams = make(map[string]*transport.Stream)
	s.streamsMu.Unlock()
	for _, id := range ids {
		stream, err := s.openStream(state)
		if err != nil {
			continue
		}
		if err := s.registerSessionStream(id, stream); err != nil {
			stream.CancelRead(0)
			stream.CancelWrite(0)
			continue
		}
		var result protocol.SessionResumeResult
		if err := s.doRequestTyped(&requestOptions{
			Channel:             protocol.ChannelSystem,
			Action:              "resume",
			SessionID:           id,
			payload:             &protocol.SessionResumeRequest{SessionID: id, LastSeq: s.lastEventSeq(id)},
			bypassReconnectWait: true,
		}, &result); err != nil || !result.Accepted {
			s.removeSessionStream(id, stream)
			stream.CancelRead(0)
			stream.CancelWrite(0)
		}
	}
}

func (s *Session) finishConnection(reason string) {
	if s == nil || s.done == nil {
		return
	}
	s.doneOnce.Do(func() {
		s.reasonMu.Lock()
		s.closeNote = reason
		s.reasonMu.Unlock()
		close(s.done)
	})
}

func (s *Session) connectionError() error {
	if s == nil || s.done == nil {
		return errors.New("session is not connected")
	}
	s.reasonMu.RLock()
	reason := s.closeNote
	s.reasonMu.RUnlock()
	if reason == "" {
		reason = "connection closed"
	}
	return errors.New(reason)
}

// Close closes the connection and releases the event handler.
//
// Close is idempotent and safe to call from inside an EventHandler callback.
// It does not wait for the callback dispatcher, so an in-progress callback may
// return after Close finishes. OnClosed is not invoked for an explicit Close.
func (s *Session) Close() error {
	if s == nil {
		return nil
	}
	s.userClosed.Store(true)
	s.finishConnection("closed by client")
	if state := s.current.Load(); state != nil {
		state.markLost()
		_ = state.qconn.Close()
	}
	if s.queue != nil {
		s.queue.stop()
	}
	s.clearHandler()
	return nil
}

// IsClosed reports whether the session has ended because Close was called, the
// server closed the connection deliberately, or the connection could not be
// recovered. It stays false during an automatic reconnect.
func (s *Session) IsClosed() bool {
	if s == nil || s.done == nil {
		return true
	}
	select {
	case <-s.done:
		return true
	default:
		return false
	}
}

// SetRequestTimeoutMilliseconds configures the maximum time a request waits for
// its response. A value of zero (the default) means no timeout.
func (s *Session) SetRequestTimeoutMilliseconds(milliseconds int) {
	if s == nil {
		return
	}
	if milliseconds < 0 {
		milliseconds = 0
	}
	s.requestTimeoutMS.Store(int64(milliseconds))
}

func (s *Session) requestTimeout() time.Duration {
	if s == nil {
		return 0
	}
	ms := s.requestTimeoutMS.Load()
	if ms <= 0 {
		return 0
	}
	return time.Duration(ms) * time.Millisecond
}

// Host returns the host information received in the initial system/ready
// event. It returns nil before the connection is ready or after a failed
// connect.
func (s *Session) Host() *HostInfo {
	if s == nil {
		return nil
	}
	s.hostMu.RLock()
	defer s.hostMu.RUnlock()
	return cloneHostInfo(s.hostInfo)
}

func (s *Session) setHostInfo(info *HostInfo) {
	if s == nil {
		return
	}
	s.hostMu.Lock()
	s.hostInfo = info
	s.hostMu.Unlock()
}

func (s *Session) doRequestTyped(options *requestOptions, dest any) error {
	envelope, err := s.sendRequest(options)
	if err != nil {
		return err
	}
	return decodeTypedResponse(envelope, dest)
}

func (s *Session) sendRequest(options *requestOptions) (wireEnvelope, error) {
	if s == nil || s.done == nil || s.pending == nil {
		return wireEnvelope{}, errors.New("session is not connected")
	}
	if options == nil {
		return wireEnvelope{}, errors.New("request options must not be nil")
	}
	if !options.bypassReconnectWait && s.isReconnecting() {
		if err := s.waitForReconnect(); err != nil {
			return wireEnvelope{}, err
		}
	}
	state := s.current.Load()
	if state == nil {
		return wireEnvelope{}, errors.New("session is not connected")
	}
	channel := strings.TrimSpace(options.Channel)
	action := strings.TrimSpace(options.Action)
	if channel == "" {
		return wireEnvelope{}, errors.New("request channel must not be empty")
	}
	if action == "" {
		return wireEnvelope{}, errors.New("request action must not be empty")
	}
	payloadBytes, payloadFormat, err := requestPayloadBytes(options)
	if err != nil {
		return wireEnvelope{}, err
	}
	select {
	case <-s.done:
		return wireEnvelope{}, s.connectionError()
	case <-state.lost:
		return wireEnvelope{}, errTransportLost
	default:
	}

	sessionID := options.SessionID
	creating := isSessionCreation(channel, action)
	if creating && sessionID == "" {
		sessionID = protocol.NewID()
	}
	var stream *transport.Stream
	isSessionStream := false
	openedSessionStream := false
	if creating {
		if sessionID != "" {
			stream = s.sessionStream(sessionID)
		}
		if stream == nil {
			stream, err = s.openStream(state)
			if err != nil {
				return wireEnvelope{}, err
			}
			if err := s.registerSessionStream(sessionID, stream); err != nil {
				stream.CancelRead(0)
				stream.CancelWrite(0)
				return wireEnvelope{}, err
			}
			openedSessionStream = true
		}
		isSessionStream = true
	} else if sessionID != "" {
		if existing := s.sessionStream(sessionID); existing != nil {
			stream = existing
			isSessionStream = true
		} else {
			stream, err = s.openStream(state)
			if err != nil {
				return wireEnvelope{}, err
			}
		}
	} else {
		stream, err = s.openStream(state)
		if err != nil {
			return wireEnvelope{}, err
		}
	}

	id := protocol.NewID()
	responseChannel := make(chan wireEnvelope, 1)
	s.pendingMu.Lock()
	select {
	case <-s.done:
		s.pendingMu.Unlock()
		s.cleanupFailedRequest(stream, sessionID, openedSessionStream, isSessionStream)
		return wireEnvelope{}, s.connectionError()
	default:
	}
	s.pending[id] = responseChannel
	s.pendingMu.Unlock()
	defer func() {
		s.pendingMu.Lock()
		delete(s.pending, id)
		s.pendingMu.Unlock()
	}()

	request := protocol.Message{
		Type:          protocol.MessageTypeRequest,
		ID:            id,
		Channel:       channel,
		Action:        action,
		SessionID:     sessionID,
		Language:      options.Language,
		WorkspaceRoot: options.WorkspaceRoot,
		PayloadFormat: payloadFormat,
		Seq:           options.seq,
		Payload:       payloadBytes,
	}
	if err := stream.WriteMessage(&request); err != nil {
		s.cleanupFailedRequest(stream, sessionID, openedSessionStream, isSessionStream)
		return wireEnvelope{}, fmt.Errorf("failed to send request: %w", err)
	}
	if !isSessionStream {
		if err := stream.Close(); err != nil {
			s.cleanupFailedRequest(stream, sessionID, false, false)
			return wireEnvelope{}, fmt.Errorf("failed to finish request stream: %w", err)
		}
	}

	timeout := s.requestTimeout()
	var timer *time.Timer
	var timeoutChannel <-chan time.Time
	if timeout > 0 {
		timer = time.NewTimer(timeout)
		timeoutChannel = timer.C
		defer timer.Stop()
	}
	select {
	case response := <-responseChannel:
		if creating {
			if !responseOK(response) {
				s.cleanupFailedRequest(stream, sessionID, openedSessionStream, true)
			}
		}
		return response, nil
	case <-s.done:
		s.cleanupFailedRequest(stream, sessionID, openedSessionStream, isSessionStream)
		return wireEnvelope{}, s.connectionError()
	case <-state.lost:
		s.cleanupFailedRequest(stream, sessionID, openedSessionStream, isSessionStream)
		return wireEnvelope{}, errTransportLost
	case <-timeoutChannel:
		s.cleanupFailedRequest(stream, sessionID, openedSessionStream, isSessionStream)
		return wireEnvelope{}, fmt.Errorf("request timed out after %dms", timeout.Milliseconds())
	}
}

func requestPayloadBytes(options *requestOptions) ([]byte, uint8, error) {
	if options.payload == nil {
		return nil, protocol.PayloadFormatMsgp, errors.New("request payload is required")
	}
	if marshaler, ok := options.payload.(msgp.Marshaler); ok {
		raw, err := marshaler.MarshalMsg(nil)
		if err != nil {
			return nil, protocol.PayloadFormatMsgp, fmt.Errorf("failed to encode request payload: %w", err)
		}
		return raw, protocol.PayloadFormatMsgp, nil
	}
	if raw, ok := options.payload.(json.RawMessage); ok {
		if !json.Valid(raw) {
			return nil, protocol.PayloadFormatJSON, errors.New("LSP message payload is not valid JSON")
		}
		return []byte(raw), protocol.PayloadFormatJSON, nil
	}
	return nil, protocol.PayloadFormatMsgp, fmt.Errorf("request payload type %T does not support msgp", options.payload)
}

func isSessionCreation(channel, action string) bool {
	switch channel {
	case protocol.ChannelTerminal:
		switch action {
		case "create", "open", "start":
			return true
		}
	case protocol.ChannelLSP:
		switch action {
		case "start", "open", "spawn", "install":
			return true
		}
	}
	return false
}

func (s *Session) openStream(state *sessionConnection) (*transport.Stream, error) {
	if state == nil || state.qconn == nil {
		return nil, errors.New("session is not connected")
	}
	stream, err := state.qconn.OpenStreamSync(state.qconn.Context())
	if err != nil {
		if state.qconn.Context().Err() != nil {
			s.handleTransportLoss(state, err)
		}
		return nil, fmt.Errorf("open QUIC stream: %w", err)
	}
	go s.readStream(state, stream)
	return stream, nil
}

func (s *Session) readStream(state *sessionConnection, stream *transport.Stream) {
	for {
		message, err := stream.ReadMessage()
		if err != nil {
			if state != nil && state.qconn != nil && state.qconn.Context().Err() != nil {
				s.handleTransportLoss(state, err)
			}
			return
		}
		env := wireEnvelopeFromMessage(message)
		switch message.Type {
		case protocol.MessageTypeResponse:
			s.handleResponse(env)
		case protocol.MessageTypeEvent:
			s.handleEventEnvelope(env)
		}
	}
}

func wireEnvelopeFromMessage(message *protocol.Message) wireEnvelope {
	payload := message.Payload
	if len(payload) == 0 {
		payload = []byte("{}")
	}
	return wireEnvelope{
		ID:            message.ID,
		Channel:       message.Channel,
		Action:        message.Action,
		SessionID:     message.SessionID,
		Language:      message.Language,
		WorkspaceRoot: message.WorkspaceRoot,
		PayloadFormat: message.PayloadFormat,
		Seq:           message.Seq,
		OK:            message.OK,
		ErrorCode:     message.ErrorCode,
		ErrorMessage:  message.ErrorMessage,
		Payload:       json.RawMessage(payload),
	}
}

func (s *Session) registerSessionStream(sessionID string, stream *transport.Stream) error {
	if sessionID == "" {
		return errors.New("session id must not be empty")
	}
	s.streamsMu.Lock()
	defer s.streamsMu.Unlock()
	if existing, ok := s.sessionStreams[sessionID]; ok {
		if existing == stream {
			return nil
		}
		return fmt.Errorf("session %s already has a stream", sessionID)
	}
	s.sessionStreams[sessionID] = stream
	return nil
}

func (s *Session) sessionStream(sessionID string) *transport.Stream {
	s.streamsMu.Lock()
	defer s.streamsMu.Unlock()
	return s.sessionStreams[sessionID]
}

func (s *Session) removeSessionStream(sessionID string, stream *transport.Stream) {
	s.streamsMu.Lock()
	defer s.streamsMu.Unlock()
	if existing, ok := s.sessionStreams[sessionID]; ok && existing == stream {
		delete(s.sessionStreams, sessionID)
	}
	for id, existing := range s.sessionStreams {
		if existing == stream {
			delete(s.sessionStreams, id)
		}
	}
}

func responseOK(response wireEnvelope) bool {
	return response.OK
}

func (s *Session) cleanupFailedRequest(stream *transport.Stream, sessionID string, removeSessionStream, isSessionStream bool) {
	if stream == nil {
		return
	}
	if removeSessionStream {
		s.removeSessionStream(sessionID, stream)
	}
	if removeSessionStream || !isSessionStream {
		stream.CancelWrite(0)
		stream.CancelRead(0)
	}
}

// prepareControlReady reads the initial system/ready event from the control
// stream and records the host information. It is called by Client.ConnectLocal.
func (s *Session) prepareControlReady(control *transport.Stream, timeout time.Duration) error {
	if s == nil || control == nil {
		return errors.New("session has no control stream")
	}
	if timeout <= 0 {
		timeout = defaultConnectTimeoutMilliseconds * time.Millisecond
	}
	_ = control.SetReadDeadline(time.Now().Add(timeout))
	message, err := control.ReadMessage()
	_ = control.SetReadDeadline(time.Time{})
	if err != nil {
		return fmt.Errorf("read system ready: %w", err)
	}
	if message.Type != protocol.MessageTypeEvent ||
		message.Channel != protocol.ChannelSystem ||
		message.Action != protocol.ActionReady {
		return fmt.Errorf("expected system/ready, got %s/%s", message.Channel, message.Action)
	}
	if message.PayloadFormat != protocol.PayloadFormatMsgp {
		return errors.New("system ready payload is not msgp-encoded")
	}
	var typed protocol.HostInfo
	if _, err := typed.UnmarshalMsg(message.Payload); err != nil {
		return fmt.Errorf("invalid system ready payload: %w", err)
	}
	s.setHostInfo(hostInfoFromProtocol(typed))
	s.connected.Store(true)
	return nil
}

// startConnectionWatcher reports a QUIC connection loss so the session can
// reconnect while preserving logical sessions.
func (s *Session) startConnectionWatcher(state *sessionConnection) {
	if s == nil || state == nil || state.qconn == nil {
		return
	}
	go func() {
		<-state.qconn.Context().Done()
		if s.userClosed.Load() {
			return
		}
		cause := context.Cause(state.qconn.Context())
		if cause == nil {
			cause = errors.New("connection closed")
		}
		s.handleTransportLoss(state, cause)
	}()
}

// startControlReader consumes connection-level messages and any events that
// are delivered on the control stream.
func (s *Session) startControlReader(state *sessionConnection) {
	if s == nil || state == nil || state.control == nil {
		return
	}
	go func() {
		for {
			message, err := state.control.ReadMessage()
			if err != nil {
				if state.qconn != nil && state.qconn.Context().Err() != nil {
					s.handleTransportLoss(state, err)
				}
				return
			}
			env := wireEnvelopeFromMessage(message)
			switch message.Type {
			case protocol.MessageTypeResponse:
				s.handleResponse(env)
			case protocol.MessageTypeEvent:
				s.handleEventEnvelope(env)
			}
		}
	}()
}

// decodeTypedResponse converts an error envelope into a ProtocolError and
// decodes a successful msgp payload into dest.
func decodeTypedResponse(env wireEnvelope, dest any) error {
	if !env.OK {
		message := env.ErrorMessage
		if message == "" {
			message = "The agent returned an error."
		}
		if env.ErrorCode == "" {
			return errors.New(message)
		}
		return &ProtocolError{Code: env.ErrorCode, Message: message}
	}
	if dest == nil {
		return nil
	}
	if env.PayloadFormat != protocol.PayloadFormatMsgp {
		return errors.New("the agent returned a non-msgp response")
	}
	unmarshaler, ok := dest.(msgp.Unmarshaler)
	if !ok {
		return fmt.Errorf("response type %T does not support msgp", dest)
	}
	if len(env.Payload) == 0 {
		return errors.New("the agent returned an empty response")
	}
	if _, err := unmarshaler.UnmarshalMsg(env.Payload); err != nil {
		return fmt.Errorf("failed to decode agent response: %w", err)
	}
	return nil
}
