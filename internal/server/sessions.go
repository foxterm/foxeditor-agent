package server

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/tinylib/msgp/msgp"

	"github.com/foxterm/foxeditor-agent/internal/protocol"
	"github.com/foxterm/foxeditor-agent/internal/transport"
)

const (
	defaultSessionResumeSeconds = 300
	// sessionEventLimit and sessionEventMaxBytes bound the per-session replay
	// buffer. Older events are dropped first; reattachment reports the gap.
	sessionEventLimit    = 1024
	sessionEventMaxBytes = 4 << 20
)

// sessionState is the logical session that survives transport disconnects. PTY
// and LSP resources are owned by the server rather than by a QUIC connection,
// and events are sequenced and buffered here for replay.
type sessionState struct {
	server *Server
	id     string

	mu           sync.Mutex
	inputMu      sync.Mutex
	lastInputSeq uint64
	seq          uint64
	events       []protocol.Message
	bytes        int
	conn         *connection
	stream       *transport.Stream
	eventCond    *sync.Cond
	delivery     *transport.Stream
	detachedAt   time.Time
	deleted      bool
}

func (s *Server) sessionTimeout() time.Duration {
	seconds := s.cfg.SessionResumeSeconds
	if seconds <= 0 {
		seconds = defaultSessionResumeSeconds
	}
	return time.Duration(seconds) * time.Second
}

func (s *Server) ensureSession(id string) *sessionState {
	s.sessionsMu.Lock()
	defer s.sessionsMu.Unlock()
	if existing := s.sessionStates[id]; existing != nil {
		return existing
	}
	state := &sessionState{server: s, id: id}
	state.eventCond = sync.NewCond(&state.mu)
	s.sessionStates[id] = state
	return state
}

func (s *Server) lookupSession(id string) *sessionState {
	s.sessionsMu.Lock()
	defer s.sessionsMu.Unlock()
	return s.sessionStates[id]
}

// attachSession binds a logical session to the stream on a connection. When
// takeover is false an active binding on another connection or stream is
// rejected. A binding whose owning connection or stream has already ended is
// not active, so a new stream may claim it. Resume uses takeover to move a
// session to a new connection without regard to the previous binding.
func (s *Server) attachSession(conn *connection, stream *transport.Stream, id string, takeover bool) (*sessionState, error) {
	if id == "" {
		return nil, fmt.Errorf("session id must not be empty")
	}
	if conn == nil || stream == nil {
		return nil, fmt.Errorf("session stream must not be nil")
	}
	state := s.ensureSession(id)
	state.mu.Lock()
	defer state.mu.Unlock()
	if state.deleted {
		return nil, fmt.Errorf("session %s no longer exists", id)
	}
	if !takeover && state.conn != nil && (state.conn != conn || state.stream != stream) {
		if !sessionOwnerGoneLocked(state) {
			return nil, fmt.Errorf("%w: %s", errSessionBound, id)
		}
		// The previous owner closed while the server still held its binding.
		// Treat the session as detached and let this stream claim it.
	}
	state.conn = conn
	state.stream = stream
	state.detachedAt = time.Time{}
	state.startDeliveryLocked(stream, state.seq)
	return state, nil
}

// detachStream removes every session binding held by this stream while keeping
// the logical sessions and their resources alive for reattachment. A session
// that has since been taken over by another stream keeps its new binding.
func (s *Server) detachStream(stream *transport.Stream) {
	if stream == nil {
		return
	}
	s.sessionsMu.Lock()
	states := make([]*sessionState, 0, len(s.sessionStates))
	for _, state := range s.sessionStates {
		states = append(states, state)
	}
	s.sessionsMu.Unlock()
	now := time.Now()
	for _, state := range states {
		state.mu.Lock()
		if state.stream == stream {
			state.conn = nil
			state.stream = nil
			state.delivery = nil
			state.detachedAt = now
			state.notifyLocked()
		}
		state.mu.Unlock()
	}
}

// detachConnection removes every session binding held by this connection while
// keeping the logical sessions and their resources alive for reattachment.
func (s *Server) detachConnection(conn *connection) {
	s.sessionsMu.Lock()
	states := make([]*sessionState, 0, len(s.sessionStates))
	for _, state := range s.sessionStates {
		states = append(states, state)
	}
	s.sessionsMu.Unlock()
	now := time.Now()
	for _, state := range states {
		state.mu.Lock()
		if state.conn == conn {
			state.conn = nil
			state.stream = nil
			state.delivery = nil
			state.detachedAt = now
			state.notifyLocked()
		}
		state.mu.Unlock()
	}
}

// sessionOwnerGoneLocked reports whether a session binding can no longer be
// used: its connection closed or the stream's write side ended. Callers must
// hold state.mu.
func sessionOwnerGoneLocked(state *sessionState) bool {
	if state.conn == nil || state.stream == nil {
		return true
	}
	if state.conn.ctx != nil && state.conn.ctx.Err() != nil {
		return true
	}
	if state.stream.Context() != nil && state.stream.Context().Err() != nil {
		return true
	}
	return false
}

// authorizeSessionUse reports whether a request from conn/stream may use a
// session identifier. The owning stream may always use it, and a detached
// session, or one whose owning connection or stream already ended, may be
// claimed by a new stream. A live owner on another stream is protected. A
// stale binding is released here so the caller observes the session as
// detached and its resume timeout starts now.
func (s *Server) authorizeSessionUse(id string, conn *connection, stream *transport.Stream) bool {
	if id == "" {
		return true
	}
	state := s.lookupSession(id)
	if state == nil {
		return true
	}
	state.mu.Lock()
	defer state.mu.Unlock()
	if state.deleted {
		return true
	}
	if state.conn == nil || (state.conn == conn && state.stream == stream) {
		return true
	}
	if !sessionOwnerGoneLocked(state) {
		return false
	}
	state.conn = nil
	state.stream = nil
	state.delivery = nil
	state.detachedAt = time.Now()
	state.notifyLocked()
	return true
}

// publishSessionMessage assigns a monotonically increasing sequence number,
// stores the event in the replay buffer, and wakes the session's delivery
// worker. It never performs network I/O while holding the session lock, so a
// slow client can never stall an LSP stdout reader or another request.
func (s *Server) publishSessionMessage(id string, message *protocol.Message) {
	if id == "" || message == nil {
		return
	}
	state := s.lookupSession(id)
	if state == nil {
		s.logger.Printf("dropping %s/%s event for unknown session %s", message.Channel, message.Action, id)
		return
	}
	state.mu.Lock()
	defer state.mu.Unlock()
	if state.deleted {
		return
	}
	state.seq++
	message.Seq = state.seq
	stored := *message
	stored.Payload = append([]byte(nil), message.Payload...)
	state.events = append(state.events, stored)
	state.bytes += len(stored.Payload)
	state.trimLocked()
	state.notifyLocked()
}

func (state *sessionState) trimLocked() {
	for len(state.events) > sessionEventLimit || (state.bytes > sessionEventMaxBytes && len(state.events) > 1) {
		state.bytes -= len(state.events[0].Payload)
		state.events[0] = protocol.Message{}
		state.events = state.events[1:]
	}
	if len(state.events) == 0 {
		state.events = nil
		state.bytes = 0
	}
}

func (state *sessionState) firstRetainedSeqLocked() uint64 {
	if len(state.events) > 0 {
		return state.events[0].Seq
	}
	return state.seq + 1
}

// attachAndReplay atomically installs a new binding and starts a delivery
// worker at the client's last received sequence. The worker replays retained
// events and then continues with live events in order, without holding the
// session lock during network writes.
func (s *Server) attachAndReplay(conn *connection, stream *transport.Stream, id string, lastSeq uint64) (protocol.SessionResumeResult, error) {
	state := s.lookupSession(id)
	if state == nil {
		return protocol.SessionResumeResult{SessionID: id, ErrorReason: "session expired"}, fmt.Errorf("session %s no longer exists", id)
	}
	state.mu.Lock()
	defer state.mu.Unlock()
	result := protocol.SessionResumeResult{SessionID: id}
	if state.deleted {
		result.ErrorReason = "session expired"
		return result, fmt.Errorf("session %s no longer exists", id)
	}
	state.conn = conn
	state.stream = stream
	state.detachedAt = time.Time{}
	result.FirstSeq = state.firstRetainedSeqLocked()
	result.LastSeq = state.seq
	if lastSeq > 0 && lastSeq < state.seq && result.FirstSeq > lastSeq+1 {
		result.Missed = result.FirstSeq - lastSeq - 1
	}
	// Older events may already have been trimmed; the client has just been
	// told about that gap. Resume from the oldest retained event rather than
	// treating the gap as a fatal replay error.
	startCursor := lastSeq
	if len(state.events) > 0 && startCursor+1 < state.events[0].Seq {
		startCursor = state.events[0].Seq - 1
	}
	for i := range state.events {
		if state.events[i].Seq > startCursor {
			result.Replayed++
		}
	}
	state.startDeliveryLocked(stream, startCursor)
	result.Accepted = true
	result.OK = true
	return result, nil
}

func (state *sessionState) notifyLocked() {
	if state.eventCond != nil {
		state.eventCond.Broadcast()
	}
}

// startDeliveryLocked starts the single ordered delivery worker for stream.
// The caller holds state.mu. Events are written by the worker without holding
// the lock, so a slow client never stalls the LSP stdout reader.
func (state *sessionState) startDeliveryLocked(stream *transport.Stream, after uint64) {
	if state.deleted || state.conn == nil || state.stream != stream {
		return
	}
	if state.delivery == stream {
		return
	}
	if state.eventCond == nil {
		state.eventCond = sync.NewCond(&state.mu)
	}
	state.delivery = stream
	state.notifyLocked()
	go state.deliverEvents(stream, after)
}

// deliverEvents is the single writer for one attached stream. It snapshots
// each event under state.mu and performs the network write outside the lock.
// Cursor is the highest sequence already sent or deliberately skipped.
func (state *sessionState) deliverEvents(stream *transport.Stream, after uint64) {
	cursor := after
	for {
		state.mu.Lock()
		if state.deleted || state.stream != stream || state.delivery != stream {
			state.mu.Unlock()
			return
		}
		if cursor >= state.seq {
			state.eventCond.Wait()
			state.mu.Unlock()
			continue
		}
		var message protocol.Message
		found := false
		for i := range state.events {
			if state.events[i].Seq > cursor {
				message = state.events[i]
				found = true
				break
			}
		}
		if !found {
			// Events were trimmed before this worker could send them. Detach
			// the stream so the client resumes with explicit gap information
			// instead of silently missing a response.
			state.conn = nil
			state.stream = nil
			state.delivery = nil
			state.detachedAt = time.Now()
			state.notifyLocked()
			state.mu.Unlock()
			stream.CancelWrite(0)
			_ = stream.Close()
			return
		}
		cursor = message.Seq
		state.mu.Unlock()

		if err := stream.WriteMessage(&message); err != nil {
			state.mu.Lock()
			if state.stream == stream {
				state.conn = nil
				state.stream = nil
				state.delivery = nil
				state.detachedAt = time.Now()
				state.notifyLocked()
			}
			state.mu.Unlock()
			_ = stream.Close()
			return
		}
	}
}

// expireSessions removes detached sessions whose resume timeout elapsed and
// terminates the resources they own.
func (s *Server) expireSessions(now time.Time) {
	timeout := s.sessionTimeout()
	s.sessionsMu.Lock()
	var expired []*sessionState
	for id, state := range s.sessionStates {
		state.mu.Lock()
		expire := state.conn == nil && !state.detachedAt.IsZero() && now.Sub(state.detachedAt) >= timeout
		if expire {
			state.deleted = true
			delete(s.sessionStates, id)
			expired = append(expired, state)
			state.notifyLocked()
		}
		state.mu.Unlock()
	}
	s.sessionsMu.Unlock()
	for _, state := range expired {
		s.cleanupSessionResources(state.id)
	}
}

// applyTerminalInput writes terminal input and deduplicates retried input using
// the per-session request sequence. A duplicate sequence returns success without
// writing to the PTY again.
func (s *Server) applyTerminalInput(sessionID string, seq uint64, data []byte) (int, error) {
	state := s.lookupSession(sessionID)
	if state == nil || seq == 0 {
		if err := s.terminal.Input(sessionID, data); err != nil {
			return 0, err
		}
		return len(data), nil
	}
	state.inputMu.Lock()
	defer state.inputMu.Unlock()
	if seq <= state.lastInputSeq {
		return len(data), nil
	}
	if err := s.terminal.Input(sessionID, data); err != nil {
		return 0, err
	}
	state.lastInputSeq = seq
	return len(data), nil
}

// removeSessionsForConnection deletes and terminates every logical session
// currently attached to this connection. It is used when the server closes the
// connection permanently (for example, token rotation), so those sessions will
// never be reattached.
func (s *Server) removeSessionsForConnection(conn *connection) {
	if conn == nil {
		return
	}
	s.sessionsMu.Lock()
	var ids []string
	for id, state := range s.sessionStates {
		state.mu.Lock()
		if state.conn == conn {
			state.deleted = true
			delete(s.sessionStates, id)
			ids = append(ids, id)
			state.notifyLocked()
		}
		state.mu.Unlock()
	}
	s.sessionsMu.Unlock()
	for _, id := range ids {
		s.cleanupSessionResources(id)
	}
}

// cleanupSessionResources terminates whatever terminal or LSP session happens
// to own this id. Unknown ids are ignored.
func (s *Server) cleanupSessionResources(id string) {
	if id == "" {
		return
	}
	_ = s.terminal.CloseSession(id)
	_ = s.pool.Stop(s.processCtx, id, 2*time.Second)
}

// closeAllSessions terminates every logical session when the server stops.
func (s *Server) closeAllSessions() {
	s.sessionsMu.Lock()
	ids := make([]string, 0, len(s.sessionStates))
	for id := range s.sessionStates {
		ids = append(ids, id)
	}
	for _, id := range ids {
		delete(s.sessionStates, id)
	}
	s.sessionsMu.Unlock()
	for _, id := range ids {
		s.cleanupSessionResources(id)
	}
}

func (s *Server) startSessionReaper(ctx context.Context) {
	interval := s.sessionTimeout() / 4
	if interval < 250*time.Millisecond {
		interval = 250 * time.Millisecond
	}
	if interval > 5*time.Second {
		interval = 5 * time.Second
	}
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case now := <-ticker.C:
				s.expireSessions(now)
			}
		}
	}()
}

// encodeEventPayload encodes a typed msgp event payload.
func encodeEventPayload(payload any) ([]byte, error) {
	marshaler, ok := payload.(msgp.Marshaler)
	if !ok {
		return nil, fmt.Errorf("event payload type %T does not support msgp", payload)
	}
	return marshaler.MarshalMsg(nil)
}
