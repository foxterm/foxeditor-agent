// Package transport implements the authenticated QUIC transport used by the
// FoxEditor Agent. It owns QUIC setup, TLS configuration, stream framing, and
// the token challenge-response handshake. Channel dispatch lives above it.
package transport

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"strings"
	"sync"
	"time"

	"github.com/quic-go/quic-go"
	"github.com/tinylib/msgp/msgp"

	"github.com/foxterm/foxeditor-agent/internal/auth"
	"github.com/foxterm/foxeditor-agent/internal/protocol"
)

const (
	// DefaultMaxMessageBytes matches the existing 160 MiB message ceiling.
	DefaultMaxMessageBytes uint32 = 160 << 20
	// DefaultAuthTimeout bounds the token handshake.
	DefaultAuthTimeout = 5 * time.Second
	// DefaultWriteTimeout bounds one stream message write.
	DefaultWriteTimeout = 30 * time.Second
)

// QUIC application error codes. They are stable for clients that want to
// distinguish transport-level failures from business errors.
const (
	AppErrorAuthFailed    quic.ApplicationErrorCode = 0x1001
	AppErrorRateLimited   quic.ApplicationErrorCode = 0x1002
	AppErrorProtocolError quic.ApplicationErrorCode = 0x1003
)

// Sentinel errors returned by the transport.
var (
	ErrAuthFailed     = errors.New("authentication failed")
	ErrRateLimited    = errors.New("too many failed authentication attempts")
	ErrProtocol       = errors.New("invalid protocol message")
	ErrMessageTooBig  = errors.New("message exceeds the configured maximum")
	ErrStreamClosed   = errors.New("stream closed")
	ErrAuthStreamType = errors.New("first stream must be the control stream")
)

// ServerOptions configures a QUIC listener.
type ServerOptions struct {
	// Token is the shared access token used for the challenge-response.
	Token string
	// TLSConfig must contain a server certificate. QUIC requires TLS 1.3 and
	// an ALPN; both are enforced here when omitted.
	TLSConfig *tls.Config
	// QUICConfig optionally overrides the transport defaults.
	QUICConfig *quic.Config
	// ServerID is the stable public server identifier. When zero it is derived
	// from the certificate fingerprint.
	ServerID [16]byte
	// Limiter throttles failed authentications by source IP. Nil creates one.
	Limiter *Limiter
	// MaxMessageBytes bounds one framed msgp message. Zero uses the default.
	MaxMessageBytes uint32
	// AuthTimeout bounds the token handshake. Zero uses the default.
	AuthTimeout time.Duration
	// Logger receives operational errors. Nil discards output.
	Logger *log.Logger
}

// ClientOptions configures a QUIC dial.
type ClientOptions struct {
	// Token is the shared access token used for the challenge-response.
	Token string
	// TLSConfig must be set. Use PinnedTLSConfig or a config with certificate
	// verification that suits the deployment. ALPN and TLS 1.3 are enforced.
	TLSConfig *tls.Config
	// QUICConfig optionally overrides the transport defaults.
	QUICConfig *quic.Config
	// MaxMessageBytes bounds one framed msgp message. Zero uses the default.
	MaxMessageBytes uint32
	// AuthTimeout bounds the token handshake. Zero uses the default.
	AuthTimeout time.Duration
}

// DefaultQUICConfig returns the baseline QUIC settings. It is intentionally
// conservative and uses QUIC's native per-stream and connection flow control.
func DefaultQUICConfig() *quic.Config {
	return &quic.Config{
		HandshakeIdleTimeout:             5 * time.Second,
		MaxIdleTimeout:                   60 * time.Second,
		KeepAlivePeriod:                  15 * time.Second,
		MaxIncomingStreams:               128,
		MaxIncomingUniStreams:            -1,
		InitialStreamReceiveWindow:       256 << 10,
		MaxStreamReceiveWindow:           4 << 20,
		InitialConnectionReceiveWindow:   1 << 20,
		MaxConnectionReceiveWindow:       16 << 20,
		Allow0RTT:                        false,
		EnableDatagrams:                  false,
		DisablePathMTUDiscovery:          false,
		EnableStreamResetPartialDelivery: false,
	}
}

// PinnedTLSConfig returns a client TLS config that accepts exactly the
// self-signed certificate with the supplied SHA-256 fingerprint. The token
// handshake remains required afterwards.
func PinnedTLSConfig(fingerprint [32]byte) *tls.Config {
	return &tls.Config{
		MinVersion:         tls.VersionTLS13,
		NextProtos:         []string{protocol.ALPN},
		InsecureSkipVerify: true, // verified by VerifyPeerCertificate below
		VerifyPeerCertificate: func(rawCerts [][]byte, _ [][]*x509.Certificate) error {
			if len(rawCerts) == 0 {
				return errors.New("server did not present a certificate")
			}
			sum := sha256.Sum256(rawCerts[0])
			if subtle.ConstantTimeCompare(sum[:], fingerprint[:]) != 1 {
				return errors.New("server certificate fingerprint does not match")
			}
			return nil
		},
	}
}

// InsecureTokenOnlyTLSConfig is for deployments that authenticate solely by
// the token handshake. It does not verify the self-signed certificate.
func InsecureTokenOnlyTLSConfig() *tls.Config {
	return &tls.Config{
		MinVersion:         tls.VersionTLS13,
		NextProtos:         []string{protocol.ALPN},
		InsecureSkipVerify: true,
	}
}

// Listener accepts authenticated QUIC connections.
type Listener struct {
	ln           *quic.Listener
	authMu       sync.RWMutex
	authKey      [32]byte
	tokenID      [8]byte
	serverID     [16]byte
	fingerprint  [32]byte
	limiter      *Limiter
	maxMessage   uint32
	authTimeout  time.Duration
	writeTimeout time.Duration
	logger       *log.Logger
	closeOnce    sync.Once
}

// Listen starts a QUIC listener on addr. addr may use port 0 to request a
// random port; use Addr to obtain the actual port for mDNS advertisement.
func Listen(addr string, opts ServerOptions) (*Listener, error) {
	if strings.TrimSpace(opts.Token) == "" {
		return nil, errors.New("transport token must not be empty")
	}
	if opts.TLSConfig == nil {
		return nil, errors.New("TLS config must not be nil")
	}
	if len(opts.TLSConfig.Certificates) == 0 {
		return nil, errors.New("TLS config must contain a server certificate")
	}
	tlsConfig := opts.TLSConfig.Clone()
	if tlsConfig.MinVersion < tls.VersionTLS13 {
		tlsConfig.MinVersion = tls.VersionTLS13
	}
	if len(tlsConfig.NextProtos) == 0 {
		tlsConfig.NextProtos = []string{protocol.ALPN}
	}
	quicConfig := opts.QUICConfig
	if quicConfig == nil {
		quicConfig = DefaultQUICConfig()
	}
	ln, err := quic.ListenAddr(addr, tlsConfig, quicConfig)
	if err != nil {
		return nil, fmt.Errorf("listen QUIC on %s: %w", addr, err)
	}
	certDER := tlsConfig.Certificates[0].Certificate[0]
	fingerprint := sha256.Sum256(certDER)
	serverID := opts.ServerID
	if serverID == ([16]byte{}) {
		serverID = auth.ServerIDFromFingerprint(fingerprint)
	}
	authKey := auth.DeriveKey(opts.Token)
	l := &Listener{
		ln:           ln,
		authKey:      authKey,
		tokenID:      auth.TokenID(authKey),
		serverID:     serverID,
		fingerprint:  fingerprint,
		limiter:      opts.Limiter,
		maxMessage:   opts.MaxMessageBytes,
		authTimeout:  opts.AuthTimeout,
		writeTimeout: DefaultWriteTimeout,
		logger:       opts.Logger,
	}
	if l.limiter == nil {
		l.limiter = NewLimiter(5, 60*time.Second)
	}
	if l.maxMessage == 0 {
		l.maxMessage = DefaultMaxMessageBytes
	}
	if l.authTimeout <= 0 {
		l.authTimeout = DefaultAuthTimeout
	}
	return l, nil
}

// Addr returns the actual listener address.
func (l *Listener) Addr() net.Addr {
	if l == nil || l.ln == nil {
		return nil
	}
	return l.ln.Addr()
}

// ServerID returns the stable server identifier used in auth and discovery.
func (l *Listener) ServerID() [16]byte {
	return l.serverID
}

// Fingerprint returns the SHA-256 certificate fingerprint.
func (l *Listener) Fingerprint() [32]byte {
	return l.fingerprint
}

// SetToken replaces the token used for subsequent authentication handshakes.
// Existing authenticated connections are not closed by this method.
func (l *Listener) SetToken(token string) {
	key := auth.DeriveKey(token)
	l.authMu.Lock()
	l.authKey = key
	l.tokenID = auth.TokenID(key)
	l.authMu.Unlock()
}

func (l *Listener) credentials() ([32]byte, [8]byte) {
	l.authMu.RLock()
	defer l.authMu.RUnlock()
	return l.authKey, l.tokenID
}

// Close stops accepting connections.
func (l *Listener) Close() error {
	if l == nil || l.ln == nil {
		return nil
	}
	var err error
	l.closeOnce.Do(func() { err = l.ln.Close() })
	return err
}

// Accept accepts a QUIC connection, performs the token handshake on its first
// bidirectional stream, and returns the authenticated connection. The control
// stream is left open for the caller to send the initial ready event and
// connection-level messages.
func (l *Listener) Accept(ctx context.Context) (*Conn, error) {
	qconn, err := l.ln.Accept(ctx)
	if err != nil {
		return nil, err
	}
	ip := remoteIP(qconn.RemoteAddr())
	if locked, _ := l.limiter.Locked(ip); locked {
		_ = qconn.CloseWithError(AppErrorRateLimited, "too many failed authentication attempts")
		return nil, ErrRateLimited
	}
	authCtx, cancel := context.WithTimeout(ctx, l.authTimeout)
	control, controlStream, err := l.authenticate(authCtx, qconn)
	cancel()
	if err != nil {
		l.limiter.Failure(ip)
		_ = qconn.CloseWithError(AppErrorAuthFailed, "authentication failed")
		if l.logger != nil {
			l.logger.Printf("QUIC authentication failed from %s: %v", ip, err)
		}
		return nil, ErrAuthFailed
	}
	l.limiter.Success(ip)
	return &Conn{
		qconn:        qconn,
		control:      control,
		controlRaw:   controlStream,
		maxMessage:   l.maxMessage,
		writeTimeout: l.writeTimeout,
	}, nil
}

func (l *Listener) authenticate(ctx context.Context, qconn *quic.Conn) (*Stream, *quic.Stream, error) {
	rawControl, err := qconn.AcceptStream(ctx)
	if err != nil {
		return nil, nil, fmt.Errorf("accept control stream: %w", err)
	}
	control := newStream(rawControl, l.maxMessage, DefaultWriteTimeout)
	deadline := time.Now().Add(l.authTimeout)
	_ = rawControl.SetReadDeadline(deadline)
	_ = rawControl.SetWriteDeadline(deadline)

	helloMessage, err := control.ReadMessage()
	if err != nil {
		return nil, nil, fmt.Errorf("read auth hello: %w", err)
	}
	if helloMessage.Type != protocol.MessageTypeAuthHello {
		return nil, nil, ErrAuthStreamType
	}
	helloBytes := append([]byte(nil), helloMessage.Payload...)
	var hello protocol.AuthHello
	if _, err := hello.UnmarshalMsg(helloBytes); err != nil {
		return nil, nil, fmt.Errorf("decode auth hello: %w", err)
	}
	if hello.Version != protocol.ProtocolVersionNumber {
		return nil, nil, fmt.Errorf("unsupported protocol version %d", hello.Version)
	}
	authKey, tokenID := l.credentials()
	if subtle.ConstantTimeCompare(hello.TokenID[:], tokenID[:]) != 1 {
		return nil, nil, errors.New("unknown token id")
	}
	serverNonce, err := auth.RandomNonce()
	if err != nil {
		return nil, nil, err
	}
	challenge := protocol.AuthChallenge{
		Version:      protocol.ProtocolVersionNumber,
		ServerNonce:  serverNonce,
		ServerID:     l.serverID,
		Capabilities: 0,
	}
	transcript := auth.ServerTranscript(helloBytes, challenge)
	exporter, err := auth.Exporter(qconn.ConnectionState().TLS, transcript)
	if err != nil {
		return nil, nil, err
	}
	challenge.ServerProof = auth.ServerProof(authKey, transcript, exporter)
	challengeBytes, err := challenge.MarshalMsg(nil)
	if err != nil {
		return nil, nil, err
	}
	if err := control.WriteMessage(&protocol.Message{Type: protocol.MessageTypeAuthChallenge, Payload: challengeBytes}); err != nil {
		return nil, nil, fmt.Errorf("write auth challenge: %w", err)
	}

	finishMessage, err := control.ReadMessage()
	if err != nil {
		return nil, nil, fmt.Errorf("read auth finish: %w", err)
	}
	if finishMessage.Type != protocol.MessageTypeAuthFinish {
		return nil, nil, ErrProtocol
	}
	var finish protocol.AuthFinish
	if _, err := finish.UnmarshalMsg(finishMessage.Payload); err != nil {
		return nil, nil, fmt.Errorf("decode auth finish: %w", err)
	}
	clientTranscript := auth.ClientTranscript(helloBytes, challengeBytes)
	expected := auth.ClientProof(authKey, clientTranscript, exporter)
	if !auth.VerifyProof(expected, finish.ClientProof) {
		return nil, nil, errors.New("invalid client proof")
	}
	okBytes, err := (&protocol.AuthOK{Version: protocol.ProtocolVersionNumber}).MarshalMsg(nil)
	if err != nil {
		return nil, nil, err
	}
	if err := control.WriteMessage(&protocol.Message{Type: protocol.MessageTypeAuthOK, Payload: okBytes}); err != nil {
		return nil, nil, fmt.Errorf("write auth ok: %w", err)
	}
	_ = rawControl.SetReadDeadline(time.Time{})
	_ = rawControl.SetWriteDeadline(time.Time{})
	return control, rawControl, nil
}

// Conn is an authenticated QUIC connection.
type Conn struct {
	qconn        *quic.Conn
	control      *Stream
	controlRaw   *quic.Stream
	maxMessage   uint32
	writeTimeout time.Duration
	closeOnce    sync.Once
}

// Dial connects to addr, verifies the server proof, and proves the client token.
func Dial(ctx context.Context, addr string, opts ClientOptions) (*Conn, error) {
	if strings.TrimSpace(opts.Token) == "" {
		return nil, errors.New("transport token must not be empty")
	}
	if opts.TLSConfig == nil {
		return nil, errors.New("TLS config must not be nil")
	}
	tlsConfig := opts.TLSConfig.Clone()
	if tlsConfig.MinVersion < tls.VersionTLS13 {
		tlsConfig.MinVersion = tls.VersionTLS13
	}
	if len(tlsConfig.NextProtos) == 0 {
		tlsConfig.NextProtos = []string{protocol.ALPN}
	}
	quicConfig := opts.QUICConfig
	if quicConfig == nil {
		quicConfig = DefaultQUICConfig()
	}
	authTimeout := opts.AuthTimeout
	if authTimeout <= 0 {
		authTimeout = DefaultAuthTimeout
	}
	maxMessage := opts.MaxMessageBytes
	if maxMessage == 0 {
		maxMessage = DefaultMaxMessageBytes
	}
	qconn, err := quic.DialAddr(ctx, addr, tlsConfig, quicConfig)
	if err != nil {
		return nil, err
	}
	authCtx, cancel := context.WithTimeout(ctx, authTimeout)
	defer cancel()
	rawControl, err := qconn.OpenStreamSync(authCtx)
	if err != nil {
		_ = qconn.CloseWithError(AppErrorProtocolError, "failed to open control stream")
		return nil, fmt.Errorf("open control stream: %w", err)
	}
	control := newStream(rawControl, maxMessage, DefaultWriteTimeout)
	deadline := time.Now().Add(authTimeout)
	_ = rawControl.SetReadDeadline(deadline)
	_ = rawControl.SetWriteDeadline(deadline)
	authKey := auth.DeriveKey(opts.Token)
	hello := protocol.AuthHello{
		Version: protocol.ProtocolVersionNumber,
		TokenID: auth.TokenID(authKey),
	}
	nonce, err := auth.RandomNonce()
	if err != nil {
		_ = qconn.CloseWithError(AppErrorProtocolError, "failed to generate nonce")
		return nil, err
	}
	hello.ClientNonce = nonce
	helloBytes, err := hello.MarshalMsg(nil)
	if err != nil {
		_ = qconn.CloseWithError(AppErrorProtocolError, "failed to encode hello")
		return nil, err
	}
	if err := control.WriteMessage(&protocol.Message{Type: protocol.MessageTypeAuthHello, Payload: helloBytes}); err != nil {
		_ = qconn.CloseWithError(AppErrorProtocolError, "failed to write hello")
		return nil, fmt.Errorf("write auth hello: %w", err)
	}
	challengeMessage, err := control.ReadMessage()
	if err != nil {
		_ = qconn.CloseWithError(AppErrorAuthFailed, "failed to read challenge")
		return nil, fmt.Errorf("read auth challenge: %w", err)
	}
	if challengeMessage.Type != protocol.MessageTypeAuthChallenge {
		_ = qconn.CloseWithError(AppErrorProtocolError, "unexpected auth message")
		return nil, ErrProtocol
	}
	challengeBytes := append([]byte(nil), challengeMessage.Payload...)
	var challenge protocol.AuthChallenge
	if _, err := challenge.UnmarshalMsg(challengeBytes); err != nil {
		_ = qconn.CloseWithError(AppErrorProtocolError, "invalid challenge")
		return nil, fmt.Errorf("decode auth challenge: %w", err)
	}
	if challenge.Version != protocol.ProtocolVersionNumber {
		_ = qconn.CloseWithError(AppErrorProtocolError, "unsupported version")
		return nil, fmt.Errorf("unsupported protocol version %d", challenge.Version)
	}
	transcript := auth.ServerTranscript(helloBytes, challenge)
	exporter, err := auth.Exporter(qconn.ConnectionState().TLS, transcript)
	if err != nil {
		_ = qconn.CloseWithError(AppErrorAuthFailed, "exporter failed")
		return nil, err
	}
	expected := auth.ServerProof(authKey, transcript, exporter)
	if !auth.VerifyProof(expected, challenge.ServerProof) {
		_ = qconn.CloseWithError(AppErrorAuthFailed, "server proof failed")
		return nil, errors.New("server proof verification failed")
	}
	clientTranscript := auth.ClientTranscript(helloBytes, challengeBytes)
	finish := protocol.AuthFinish{ClientProof: auth.ClientProof(authKey, clientTranscript, exporter)}
	finishBytes, err := finish.MarshalMsg(nil)
	if err != nil {
		_ = qconn.CloseWithError(AppErrorProtocolError, "failed to encode finish")
		return nil, err
	}
	if err := control.WriteMessage(&protocol.Message{Type: protocol.MessageTypeAuthFinish, Payload: finishBytes}); err != nil {
		_ = qconn.CloseWithError(AppErrorProtocolError, "failed to write finish")
		return nil, fmt.Errorf("write auth finish: %w", err)
	}
	okMessage, err := control.ReadMessage()
	if err != nil {
		_ = qconn.CloseWithError(AppErrorAuthFailed, "failed to read auth result")
		return nil, fmt.Errorf("read auth ok: %w", err)
	}
	if okMessage.Type != protocol.MessageTypeAuthOK {
		_ = qconn.CloseWithError(AppErrorProtocolError, "unexpected auth result")
		return nil, ErrProtocol
	}
	_ = rawControl.SetReadDeadline(time.Time{})
	_ = rawControl.SetWriteDeadline(time.Time{})
	return &Conn{
		qconn:        qconn,
		control:      control,
		controlRaw:   rawControl,
		maxMessage:   maxMessage,
		writeTimeout: DefaultWriteTimeout,
	}, nil
}

// Control returns the authenticated connection's control stream.
func (c *Conn) Control() *Stream { return c.control }

// OpenStreamSync opens a client-initiated bidirectional stream.
func (c *Conn) OpenStreamSync(ctx context.Context) (*Stream, error) {
	raw, err := c.qconn.OpenStreamSync(ctx)
	if err != nil {
		return nil, err
	}
	return newStream(raw, c.maxMessage, c.writeTimeout), nil
}

// AcceptStream accepts a client-initiated bidirectional stream.
func (c *Conn) AcceptStream(ctx context.Context) (*Stream, error) {
	raw, err := c.qconn.AcceptStream(ctx)
	if err != nil {
		return nil, err
	}
	return newStream(raw, c.maxMessage, c.writeTimeout), nil
}

// CloseWithError closes the QUIC connection.
func (c *Conn) CloseWithError(code quic.ApplicationErrorCode, message string) error {
	if c == nil || c.qconn == nil {
		return nil
	}
	var err error
	c.closeOnce.Do(func() { err = c.qconn.CloseWithError(code, message) })
	return err
}

// Close closes the connection with a normal application error.
func (c *Conn) Close() error {
	return c.CloseWithError(0, "closed")
}

// RemoteAddr returns the peer address.
func (c *Conn) RemoteAddr() net.Addr { return c.qconn.RemoteAddr() }

// LocalAddr returns the local address.
func (c *Conn) LocalAddr() net.Addr { return c.qconn.LocalAddr() }

// ConnectionState returns the QUIC connection state.
func (c *Conn) ConnectionState() quic.ConnectionState { return c.qconn.ConnectionState() }

// Context is canceled when the QUIC connection closes.
func (c *Conn) Context() context.Context { return c.qconn.Context() }

func remoteIP(addr net.Addr) string {
	if addr == nil {
		return ""
	}
	host, _, err := net.SplitHostPort(addr.String())
	if err != nil {
		return addr.String()
	}
	return host
}

// Stream is a length-prefixed msgp message stream. Reads and writes may be
// concurrent, but writes from multiple goroutines are serialized.
type Stream struct {
	stream       *quic.Stream
	maxMessage   uint32
	writeTimeout time.Duration
	writeMu      sync.Mutex
}

func newStream(stream *quic.Stream, maxMessage uint32, writeTimeout time.Duration) *Stream {
	if maxMessage == 0 {
		maxMessage = DefaultMaxMessageBytes
	}
	if writeTimeout <= 0 {
		writeTimeout = DefaultWriteTimeout
	}
	return &Stream{stream: stream, maxMessage: maxMessage, writeTimeout: writeTimeout}
}

// ReadMessage reads one framed msgp message.
func (s *Stream) ReadMessage() (*protocol.Message, error) {
	var header [4]byte
	if _, err := io.ReadFull(s.stream, header[:]); err != nil {
		return nil, err
	}
	length := uint32(header[0])<<24 | uint32(header[1])<<16 | uint32(header[2])<<8 | uint32(header[3])
	if length == 0 {
		return nil, ErrProtocol
	}
	if length > s.maxMessage {
		return nil, ErrMessageTooBig
	}
	buf := make([]byte, length)
	if _, err := io.ReadFull(s.stream, buf); err != nil {
		return nil, err
	}
	var message protocol.Message
	if _, err := message.UnmarshalMsg(buf); err != nil {
		if errors.Is(err, msgp.ErrShortBytes) {
			return nil, ErrProtocol
		}
		return nil, fmt.Errorf("decode message: %w", err)
	}
	return &message, nil
}

// WriteMessage writes one framed msgp message.
func (s *Stream) WriteMessage(message *protocol.Message) error {
	if message == nil {
		return errors.New("message must not be nil")
	}
	payload, err := message.MarshalMsg(nil)
	if err != nil {
		return fmt.Errorf("encode message: %w", err)
	}
	if uint32(len(payload)) > s.maxMessage {
		return ErrMessageTooBig
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	if s.writeTimeout > 0 {
		_ = s.stream.SetWriteDeadline(time.Now().Add(s.writeTimeout))
		defer func() { _ = s.stream.SetWriteDeadline(time.Time{}) }()
	}
	var header [4]byte
	header[0] = byte(len(payload) >> 24)
	header[1] = byte(len(payload) >> 16)
	header[2] = byte(len(payload) >> 8)
	header[3] = byte(len(payload))
	if _, err := s.stream.Write(header[:]); err != nil {
		return err
	}
	if _, err := s.stream.Write(payload); err != nil {
		return err
	}
	return nil
}

// Close closes the write side of the stream.
func (s *Stream) Close() error { return s.stream.Close() }

// CancelRead aborts reading from the stream with the supplied application code.
func (s *Stream) CancelRead(code quic.StreamErrorCode) { s.stream.CancelRead(code) }

// CancelWrite aborts writing to the stream with the supplied application code.
func (s *Stream) CancelWrite(code quic.StreamErrorCode) { s.stream.CancelWrite(code) }

// SetReadDeadline sets the read deadline.
func (s *Stream) SetReadDeadline(t time.Time) error { return s.stream.SetReadDeadline(t) }

// SetWriteDeadline sets the write deadline.
func (s *Stream) SetWriteDeadline(t time.Time) error { return s.stream.SetWriteDeadline(t) }

// StreamID returns the QUIC stream identifier.
func (s *Stream) StreamID() quic.StreamID { return s.stream.StreamID() }

// Context returns the stream context, cancelled when the stream or connection
// closes.
func (s *Stream) Context() context.Context { return s.stream.Context() }

// HexString is a small helper used by diagnostics.
func HexString(value [32]byte) string { return hex.EncodeToString(value[:]) }
