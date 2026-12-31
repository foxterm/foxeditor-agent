// Package tunnel bridges a local TCP connection to a QUIC stream using framed
// data messages. It is shared by the agent's forward handler and the SDK's
// local forward listener.
package tunnel

import (
	"errors"
	"io"
	"net"
	"sync"

	"github.com/foxterm/foxeditor-agent/internal/protocol"
	"github.com/foxterm/foxeditor-agent/internal/transport"
)

type closeWriter interface {
	CloseWrite() error
}

// Bridge copies bytes in both directions between conn and stream. It supports
// half-close: EOF in either direction is forwarded before the other direction
// is allowed to finish.
func Bridge(stream *transport.Stream, conn net.Conn, id string) error {
	var cancelOnce sync.Once
	cancel := func() {
		cancelOnce.Do(func() {
			stream.CancelRead(0)
			stream.CancelWrite(0)
			_ = conn.Close()
		})
	}
	results := make(chan error, 2)
	var wait sync.WaitGroup
	wait.Add(2)
	go func() {
		defer wait.Done()
		results <- connToStream(stream, conn, id, cancel)
	}()
	go func() {
		defer wait.Done()
		results <- streamToConn(stream, conn, cancel)
	}()
	wait.Wait()
	close(results)
	var first error
	for err := range results {
		if err != nil && first == nil {
			first = err
		}
	}
	_ = conn.Close()
	_ = stream.Close()
	return first
}

func connToStream(stream *transport.Stream, conn net.Conn, id string, cancel func()) error {
	buffer := make([]byte, 32<<10)
	for {
		n, err := conn.Read(buffer)
		if n > 0 {
			chunk := make([]byte, n)
			copy(chunk, buffer[:n])
			if writeErr := stream.WriteMessage(&protocol.Message{Type: protocol.MessageTypeData, ID: id, Payload: chunk}); writeErr != nil {
				cancel()
				return writeErr
			}
		}
		if err != nil {
			if errors.Is(err, io.EOF) {
				if writeErr := stream.WriteMessage(&protocol.Message{Type: protocol.MessageTypeTunnelEnd, ID: id}); writeErr != nil {
					cancel()
					return writeErr
				}
				_ = stream.Close()
				return nil
			}
			cancel()
			return err
		}
	}
}

func streamToConn(stream *transport.Stream, conn net.Conn, cancel func()) error {
	for {
		message, err := stream.ReadMessage()
		if err != nil {
			if errors.Is(err, io.EOF) {
				closeWrite(conn)
				return nil
			}
			cancel()
			return err
		}
		switch message.Type {
		case protocol.MessageTypeData:
			if len(message.Payload) == 0 {
				continue
			}
			if _, writeErr := conn.Write(message.Payload); writeErr != nil {
				cancel()
				return writeErr
			}
		case protocol.MessageTypeTunnelEnd:
			closeWrite(conn)
			return nil
		}
	}
}

func closeWrite(conn net.Conn) {
	if writer, ok := conn.(closeWriter); ok {
		_ = writer.CloseWrite()
	}
}
