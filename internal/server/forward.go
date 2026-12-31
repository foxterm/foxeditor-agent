package server

import (
	"errors"
	"net"
	"strconv"
	"time"

	"github.com/foxterm/foxeditor-agent/internal/protocol"
	"github.com/foxterm/foxeditor-agent/internal/tunnel"
)

const maxForwardTunnels = 64

type forwardTarget struct {
	Host string
	Port int
}

func (c *connection) addTunnel(target forwardTarget) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.tunnels) >= maxForwardTunnels {
		return "", errors.New("too many forward tunnels on this connection")
	}
	id := protocol.NewID()
	c.tunnels[id] = target
	return id, nil
}

func (c *connection) tunnelFor(id string) (forwardTarget, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	target, ok := c.tunnels[id]
	return target, ok
}

func (c *connection) removeTunnel(id string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, ok := c.tunnels[id]; !ok {
		return false
	}
	delete(c.tunnels, id)
	return true
}

func (c *connection) listTunnels() []protocol.ForwardInfo {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]protocol.ForwardInfo, 0, len(c.tunnels))
	for id, target := range c.tunnels {
		out = append(out, protocol.ForwardInfo{TunnelID: id, Host: target.Host, Port: target.Port})
	}
	return out
}

func (c *client) handleForward(env protocol.Envelope) {
	var req protocol.ForwardRequest
	if err := decodePayload(env, &req); err != nil {
		c.fail(env, protocol.CodeInvalidRequest, err.Error())
		return
	}
	switch env.Action {
	case "open":
		host := firstNonEmpty(req.Host, "127.0.0.1")
		if req.Port < 1 || req.Port > 65535 {
			c.fail(env, protocol.CodeInvalidRequest, "forward target port must be between 1 and 65535")
			return
		}
		if !c.server.cfg.ForwardHostAllowed(host) {
			c.fail(env, protocol.CodePermissionDenied, "forward target is not allowed: "+host)
			return
		}
		id, err := c.addTunnel(forwardTarget{Host: host, Port: req.Port})
		if err != nil {
			c.fail(env, protocol.CodeResourceExhausted, err.Error())
			return
		}
		c.respond(env, &protocol.ForwardOpenResult{OK: true, TunnelID: id})
	case "close":
		id := firstNonEmpty(req.TunnelID, env.SessionID)
		if id == "" {
			c.fail(env, protocol.CodeInvalidRequest, "forward close requires a tunnelId")
			return
		}
		closed := c.removeTunnel(id)
		c.respond(env, &protocol.ForwardCloseResult{OK: true, TunnelID: id, Closed: closed})
	case "list":
		c.respond(env, &protocol.ForwardListResult{OK: true, Tunnels: c.listTunnels()})
	default:
		c.fail(env, protocol.CodeUnsupportedAction, "unsupported action for forward channel: "+env.Action)
	}
}

// serveTunnel handles the first message of a dedicated tunnel stream. The
// stream then carries Data and TunnelEnd frames instead of request/response
// messages.
func (c *client) serveTunnel(message *protocol.Message) {
	env := message.Envelope()
	target, ok := c.tunnelFor(message.SessionID)
	if !ok {
		c.fail(env, protocol.CodeNotFound, "unknown forward tunnel")
		return
	}
	conn, err := net.DialTimeout("tcp", net.JoinHostPort(target.Host, strconv.Itoa(target.Port)), 10*time.Second)
	if err != nil {
		c.fail(env, protocol.CodeIOError, "failed to connect forward target: "+err.Error())
		return
	}
	c.respond(env, &protocol.ForwardConnectResult{OK: true})
	if err := tunnel.Bridge(c.stream, conn, message.ID); err != nil {
		c.logger.Printf("forward tunnel closed: %v", err)
	}
}
