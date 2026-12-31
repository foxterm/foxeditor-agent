package agent

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"

	"github.com/foxterm/foxeditor-agent/internal/protocol"
)

// This file intentionally sorts before the other files containing Session
// methods. gobind recreates the per-type documentation map when it encounters
// a type declaration, so keeping the Session declaration in an early-sorting
// file preserves the doc comments of methods declared in later files. Keep the
// Session type declaration here (or in a file that sorts before every Session
// method file) when moving or adding code.

const (
	// maxWSMessageBytes mirrors the agent's maximum WebSocket message size.
	maxWSMessageBytes = 160 << 20
	// writeDeadline bounds a single request write so a stalled peer cannot
	// block a caller forever.
	writeDeadline = 30 * time.Second
)

// wireEnvelope is the shared JSON envelope used in both directions.
type wireEnvelope struct {
	ID            string          `json:"id,omitempty"`
	Channel       string          `json:"channel"`
	Action        string          `json:"action"`
	SessionID     string          `json:"sessionId,omitempty"`
	Language      string          `json:"language,omitempty"`
	WorkspaceRoot string          `json:"workspaceRoot,omitempty"`
	Payload       json.RawMessage `json:"payload"`
}

// requestEnvelope is the JSON shape of outgoing requests. Payload is either a
// typed value for the generated Session methods or a json.RawMessage for raw
// requests, letting json.Marshal write the payload directly into the message.
type requestEnvelope struct {
	ID            string `json:"id,omitempty"`
	Channel       string `json:"channel"`
	Action        string `json:"action"`
	SessionID     string `json:"sessionId,omitempty"`
	Language      string `json:"language,omitempty"`
	WorkspaceRoot string `json:"workspaceRoot,omitempty"`
	Payload       any    `json:"payload"`
}

// wireErrorObject is the structured error object used by responses and error
// events.
type wireErrorObject struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// wireStatus is the status prefix shared by every response payload.
type wireStatus struct {
	OK    bool            `json:"ok"`
	Error wireErrorObject `json:"error"`
}

type connectResult struct {
	err error
}

type dispatchItem struct {
	event  *Event
	closed bool
	reason string
}

const (
	// eventQueueCompactThreshold is the number of consumed entries that triggers
	// compaction of the live tail. Keeping it reasonably large avoids copying for
	// small queues while bounding the wasted prefix.
	eventQueueCompactThreshold = 1024
	// eventQueueIdleCapacity bounds the backing array retained by an empty queue.
	// Larger arrays are released so a burst cannot pin memory for the lifetime of
	// the session.
	eventQueueIdleCapacity = 1024
)

// eventQueue is an unbounded, ordered queue of events and close notifications.
// It lets the WebSocket read loop proceed even when the application handler is
// slow, preventing a callback that calls a synchronous Session method from
// deadlocking the response reader.
type eventQueue struct {
	mu      sync.Mutex
	cond    *sync.Cond
	items   []dispatchItem
	head    int
	stopped bool
}

func newEventQueue() *eventQueue {
	q := &eventQueue{}
	q.cond = sync.NewCond(&q.mu)
	return q
}

func (q *eventQueue) push(item dispatchItem) {
	q.mu.Lock()
	if !q.stopped {
		q.items = append(q.items, item)
		q.cond.Signal()
	}
	q.mu.Unlock()
}

// finish stops accepting new items after draining the items already queued.
func (q *eventQueue) finish() {
	q.mu.Lock()
	q.stopped = true
	q.cond.Broadcast()
	q.mu.Unlock()
}

// stop drops queued items and stops the dispatcher. It is used for explicit
// client-side Close, where no further callbacks should be delivered.
func (q *eventQueue) stop() {
	q.mu.Lock()
	q.items = nil
	q.head = 0
	q.stopped = true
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
	// Clear the consumed slot so the garbage collector can reclaim the event
	// while the queue still owns its backing array.
	q.items[q.head] = dispatchItem{}
	q.head++
	switch {
	case q.head == len(q.items):
		// Reuse the existing capacity instead of losing it with a reslice. This
		// avoids a backing-array allocation for every event when the queue
		// regularly becomes empty.
		q.items = q.items[:0]
		q.head = 0
		if cap(q.items) > eventQueueIdleCapacity {
			q.items = nil
		}
	case q.head >= eventQueueCompactThreshold && q.head*2 >= len(q.items):
		// Compact when most of the backing array is consumed. Clear the tail
		// after the overlapping copy so no stale event references remain.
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

// Session is an authenticated WebSocket connection to one agent.
//
// A Session is single-use and is created by Client.Connect. Call Close when the
// connection is no longer needed. Server-initiated events are delivered to the
// EventHandler supplied to Connect; the initial system/ready event is consumed
// by Connect and exposed through Host.
//
// Methods are safe for concurrent calls. Callbacks run on a separate goroutine
// and are serialized in arrival order.
type Session struct {
	conn     *websocket.Conn
	endpoint Server

	handlerMu sync.RWMutex
	handler   EventHandler

	requestTimeoutMS atomic.Int64

	writeMu sync.Mutex

	pendingMu sync.Mutex
	pending   map[string]chan wireEnvelope

	done      chan struct{}
	doneOnce  sync.Once
	reasonMu  sync.RWMutex
	closeNote string

	readDone        chan struct{}
	connectResultCh chan connectResult
	connectOnce     sync.Once
	readyOnce       sync.Once

	hostMu   sync.RWMutex
	hostInfo *HostInfo

	connected    atomic.Bool
	userClosed   atomic.Bool
	transportEnd sync.Once

	queue          *eventQueue
	dispatcherOnce sync.Once
}

func newSession(conn *websocket.Conn, endpoint Server, handler EventHandler) *Session {
	if conn != nil {
		conn.SetReadLimit(maxWSMessageBytes)
	}
	return &Session{
		conn:            conn,
		endpoint:        endpoint,
		handler:         handler,
		pending:         make(map[string]chan wireEnvelope),
		done:            make(chan struct{}),
		readDone:        make(chan struct{}),
		connectResultCh: make(chan connectResult, 1),
		queue:           newEventQueue(),
	}
}

func (s *Session) startReadLoop() {
	if s == nil || s.conn == nil {
		return
	}
	go s.readLoop()
}

func (s *Session) readLoop() {
	defer close(s.readDone)
	for {
		_, data, err := s.conn.ReadMessage()
		if err != nil {
			s.handleReadFailure(err)
			return
		}
		var env wireEnvelope
		if err := json.Unmarshal(data, &env); err != nil {
			s.handleReadFailure(fmt.Errorf("invalid message from agent: %w", err))
			return
		}
		if env.ID != "" {
			s.handleResponse(env)
			continue
		}
		if s.handleReady(env) {
			continue
		}
		s.handleEventEnvelope(env)
	}
}

func (s *Session) handleReady(env wireEnvelope) bool {
	if env.Channel != protocol.ChannelSystem || env.Action != protocol.ActionReady {
		return false
	}
	consumed := false
	s.readyOnce.Do(func() {
		consumed = true
		info, err := parseHostInfo(env.Payload)
		if err != nil {
			s.signalConnect(connectResult{err: fmt.Errorf("invalid system/ready event: %w", err)})
			return
		}
		s.setHostInfo(info)
		s.connected.Store(true)
		s.signalConnect(connectResult{})
	})
	return consumed
}

func (s *Session) signalConnect(result connectResult) {
	if s == nil || s.connectResultCh == nil {
		return
	}
	s.connectOnce.Do(func() {
		s.connectResultCh <- result
	})
}

func (s *Session) waitReady(timeout time.Duration) error {
	if s == nil || s.connectResultCh == nil {
		return errors.New("session is not connected")
	}
	if timeout <= 0 {
		timeout = defaultConnectTimeoutMilliseconds * time.Millisecond
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case result := <-s.connectResultCh:
		if result.err != nil {
			return result.err
		}
		return nil
	case <-timer.C:
		return errors.New("timed out waiting for the agent ready event")
	}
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
	if s.currentHandler() == nil {
		return
	}
	s.queue.push(dispatchItem{event: buildEvent(env)})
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

func (s *Session) handleReadFailure(err error) {
	if s == nil {
		return
	}
	reason := connectionFailureReason(err)
	s.finishConnection(reason)
	if s.conn != nil {
		_ = s.conn.Close()
	}
	if !s.connected.Load() {
		s.signalConnect(connectResult{err: fmt.Errorf("connection closed before ready: %w", err)})
		s.queue.finish()
		return
	}
	if s.userClosed.Load() {
		s.queue.finish()
		return
	}
	if s.currentHandler() != nil {
		s.queue.push(dispatchItem{closed: true, reason: reason})
	}
	s.queue.finish()
}

func connectionFailureReason(err error) string {
	var closeErr *websocket.CloseError
	if errors.As(err, &closeErr) {
		if closeErr.Text != "" {
			return fmt.Sprintf("connection closed by agent (code %d: %s)", closeErr.Code, closeErr.Text)
		}
		return fmt.Sprintf("connection closed by agent (code %d)", closeErr.Code)
	}
	if errors.Is(err, io.EOF) {
		return "connection closed by agent"
	}
	if err == nil {
		return "connection closed"
	}
	return "connection lost: " + err.Error()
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

func (s *Session) closeTransport() {
	if s == nil || s.conn == nil {
		return
	}
	s.transportEnd.Do(func() {
		_ = s.conn.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.CloseNormalClosure, ""), time.Now().Add(time.Second))
		_ = s.conn.Close()
	})
}

// Close closes the connection and releases the event handler.
//
// Close is idempotent and safe to call from inside an EventHandler callback.
// It does not wait for the callback dispatcher, so an in-progress callback may
// return after Close finishes. OnClosed is not invoked for an explicit Close.
// Queued events that have not yet been delivered are discarded.
func (s *Session) Close() error {
	if s == nil {
		return nil
	}
	s.userClosed.Store(true)
	s.finishConnection("closed by client")
	s.closeTransport()
	if s.readDone != nil {
		<-s.readDone
	}
	if s.queue != nil {
		s.queue.stop()
	}
	s.clearHandler()
	return nil
}

// IsClosed reports whether the session connection has ended, either because
// Close was called or because the server closed the connection.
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
// its response. A value of zero (the default) means no timeout: the request
// waits until the response arrives or the connection closes.
//
// A timed-out request is removed locally, but the agent may still finish the
// operation and send a late response, which is ignored. Installer operations
// can take several minutes, so keeping the default or using a generous timeout
// is recommended.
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

// Server returns a copy of the endpoint used by this session.
func (s *Session) Server() *Server {
	if s == nil || s.conn == nil {
		return nil
	}
	copied := s.endpoint
	return &copied
}

// Host returns the host information received in the initial system/ready event.
// It returns nil before the connection is ready or after a failed connect.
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

// Request sends an arbitrary envelope and returns the raw protocol response.
//
// The returned error reports only transport and connection problems. A
// protocol-level failure is reported through Response.OK, Response.ErrorCode
// and Response.ErrorMessage; this method returns nil error alongside that
// response so mobile callers can inspect stable error codes.
//
// Use the typed Session methods for the standard operations.
func (s *Session) Request(options *RequestOptions) (*Response, error) {
	return s.doRequest(options)
}

// doRequest sends a request and materializes the public Response. It is used
// by Request and the modeless methods that expose raw protocol errors.
func (s *Session) doRequest(options *RequestOptions) (*Response, error) {
	envelope, err := s.sendRequest(options)
	if err != nil {
		return nil, err
	}
	return responseFromEnvelope(envelope), nil
}

// doRequestTyped sends a request and decodes the raw payload into dest. When
// dest is nil the status is validated without decoding a result body.
func (s *Session) doRequestTyped(options *RequestOptions, dest any) error {
	envelope, err := s.sendRequest(options)
	if err != nil {
		return err
	}
	return decodeTypedResponse(envelope, dest)
}

// sendRequest validates options, encodes the request envelope and waits for
// the correlated response envelope.
func (s *Session) sendRequest(options *RequestOptions) (wireEnvelope, error) {
	if s == nil || s.conn == nil || s.done == nil || s.pending == nil {
		return wireEnvelope{}, errors.New("session is not connected")
	}
	if options == nil {
		return wireEnvelope{}, errors.New("request options must not be nil")
	}
	channel := strings.TrimSpace(options.Channel)
	action := strings.TrimSpace(options.Action)
	if channel == "" {
		return wireEnvelope{}, errors.New("request channel must not be empty")
	}
	if action == "" {
		return wireEnvelope{}, errors.New("request action must not be empty")
	}

	var payload any
	if options.payload != nil {
		payload = options.payload
	} else {
		payloadJSON := strings.TrimSpace(options.PayloadJSON)
		if payloadJSON == "" {
			payloadJSON = "{}"
		}
		if !json.Valid([]byte(payloadJSON)) {
			return wireEnvelope{}, errors.New("request payload is not valid JSON")
		}
		payload = json.RawMessage(payloadJSON)
	}

	select {
	case <-s.done:
		return wireEnvelope{}, s.connectionError()
	default:
	}

	envelope := requestEnvelope{
		ID:            protocol.NewID(),
		Channel:       channel,
		Action:        action,
		SessionID:     options.SessionID,
		Language:      options.Language,
		WorkspaceRoot: options.WorkspaceRoot,
		Payload:       payload,
	}
	data, err := json.Marshal(envelope)
	if err != nil {
		return wireEnvelope{}, fmt.Errorf("failed to encode request: %w", err)
	}
	return s.writeRequest(envelope.ID, data)
}

// writeRequest registers the request id, writes the encoded message and waits
// for the correlated response envelope or a timeout.
func (s *Session) writeRequest(id string, data []byte) (wireEnvelope, error) {
	responseChannel := make(chan wireEnvelope, 1)
	s.pendingMu.Lock()
	select {
	case <-s.done:
		s.pendingMu.Unlock()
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

	s.writeMu.Lock()
	writeErr := s.conn.SetWriteDeadline(time.Now().Add(writeDeadline))
	if writeErr == nil {
		writeErr = s.conn.WriteMessage(websocket.TextMessage, data)
	}
	s.writeMu.Unlock()
	if writeErr != nil {
		_ = s.conn.Close()
		return wireEnvelope{}, fmt.Errorf("failed to send request: %w", writeErr)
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
		return response, nil
	case <-s.done:
		return wireEnvelope{}, s.connectionError()
	case <-timeoutChannel:
		return wireEnvelope{}, fmt.Errorf("request timed out after %dms", timeout.Milliseconds())
	}
}

// responseFromEnvelope converts a raw response envelope into the public
// Response type used by Request. Typed methods bypass this conversion so they
// do not copy the payload into Response.PayloadJSON.
func responseFromEnvelope(env wireEnvelope) *Response {
	response := &Response{
		RequestID:   env.ID,
		Channel:     env.Channel,
		Action:      env.Action,
		SessionID:   env.SessionID,
		PayloadJSON: string(env.Payload),
	}
	if len(env.Payload) == 0 {
		response.ErrorMessage = "the agent returned an empty response"
		return response
	}
	var status wireStatus
	if err := json.Unmarshal(env.Payload, &status); err != nil {
		response.ErrorMessage = "invalid response payload: " + err.Error()
		return response
	}
	response.OK = status.OK
	response.ErrorCode = status.Error.Code
	response.ErrorMessage = status.Error.Message
	if !response.OK && response.ErrorMessage == "" {
		response.ErrorMessage = "The agent returned an error."
	}
	return response
}

// decodeTypedResponse validates the status in a raw response payload and
// decodes the payload into dest directly from the received bytes.
func decodeTypedResponse(env wireEnvelope, dest any) error {
	if len(env.Payload) == 0 {
		return errors.New("the agent returned an empty response")
	}
	// The agent emits successful responses as a compact JSON object with the
	// status first. When that known shape is present, decode straight into dest
	// and let the typed decoder validate the whole payload; this avoids a second
	// scan of large payloads for status. Any other shape (including error
	// responses and responses with a different key order) uses the full fallback
	// below.
	if dest != nil && hasLeadingOKTrue(env.Payload) {
		if err := json.Unmarshal(env.Payload, dest); err != nil {
			return fmt.Errorf("failed to decode agent response: %w", err)
		}
		return nil
	}
	var status wireStatus
	if err := json.Unmarshal(env.Payload, &status); err != nil {
		return errors.New("invalid response payload: " + err.Error())
	}
	if !status.OK {
		message := status.Error.Message
		if message == "" {
			message = "The agent returned an error."
		}
		if status.Error.Code == "" {
			return errors.New(message)
		}
		return &ProtocolError{Code: status.Error.Code, Message: message}
	}
	if dest == nil {
		return nil
	}
	if err := json.Unmarshal(env.Payload, dest); err != nil {
		return fmt.Errorf("failed to decode agent response: %w", err)
	}
	return nil
}

// hasLeadingOKTrue reports whether a compact response begins with a true ok
// field followed by a valid JSON value boundary.
func hasLeadingOKTrue(payload []byte) bool {
	const prefix = `{"ok":true`
	if !bytes.HasPrefix(payload, []byte(prefix)) || len(payload) == len(prefix) {
		return false
	}
	switch payload[len(prefix)] {
	case ',', '}', ' ', '\t', '\r', '\n':
		return true
	default:
		return false
	}
}

// responseError converts a protocol-level failure into an error.
func responseError(response *Response) error {
	if response == nil {
		return errors.New("the agent returned no response")
	}
	if response.OK {
		return nil
	}
	message := response.ErrorMessage
	if message == "" {
		message = "The agent returned an error."
	}
	if response.ErrorCode == "" {
		return errors.New(message)
	}
	return &ProtocolError{Code: response.ErrorCode, Message: message}
}
