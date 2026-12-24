package connection

import (
	"context"
	"io"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"
)

// Each acknowledgement represents 64 KiB consumed by xterm. Keep several
// blocks in flight so interactive output never waits for a round trip.
const (
	ackBlock     = 64 << 10
	outputWindow = 4 * ackBlock
)

// A tab ID survives reconnects. Tag both output transports with the same
// process-local generation so a snapshot can be matched to the SSH grant.
var sshGeneration atomic.Uint64

type terminalOutput struct {
	generation uint64
	mu         sync.Mutex
	current    *outputSocket
	closed     bool
}

type outputSocket struct {
	ws       *websocket.Conn
	pending  atomic.Int64
	progress chan struct{}
	done     chan struct{}
}

// TerminalChannel binds the ticket to the current session, even if a later
// reconnect reuses its tab ID. No input is accepted on this channel.
func (m *ConnectionManager) TerminalChannel(id string) (func(context.Context, *websocket.Conn), error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if c := m.connections[id]; c != nil {
		return c.output.serve, nil
	}
	if s := m.streams[id]; s != nil {
		return s.output.serve, nil
	}
	return nil, ErrNotFound
}

func (o *terminalOutput) serve(ctx context.Context, ws *websocket.Conn) {
	ws.SetReadLimit(1)
	s := &outputSocket{ws: ws, progress: make(chan struct{}, 1), done: make(chan struct{})}
	defer close(s.done)
	stop := context.AfterFunc(ctx, func() { _ = ws.Close() })
	defer stop()
	o.mu.Lock()
	// Serialize the ready marker with writes. The UI starts the shell only
	// once this marker arrives, not at the HTTP upgrade.
	_ = ws.SetWriteDeadline(time.Now().Add(time.Second))
	ready := "ready"
	if o.generation != 0 {
		ready += ":" + strconv.FormatUint(o.generation, 10)
	}
	if o.closed || ws.WriteMessage(websocket.TextMessage, []byte(ready)) != nil {
		o.mu.Unlock()
		return
	}
	if o.current != nil {
		_ = o.current.ws.Close()
	}
	o.current = s
	o.mu.Unlock()
	defer func() {
		o.mu.Lock()
		if o.current == s {
			o.current = nil
		}
		o.mu.Unlock()
	}()
	for {
		kind, data, err := ws.ReadMessage()
		if err != nil || kind != websocket.BinaryMessage || len(data) != 1 || data[0] != 1 || s.pending.Load() < ackBlock {
			return
		}
		s.pending.Add(-ackBlock)
		select {
		case s.progress <- struct{}{}:
		default:
		}
	}
}

// Wait outside OutputGate: a slow renderer must never prevent a lock or
// unlock. An unlock can also replay up to the gate's per-session limit.
func (o *terminalOutput) wait() {
	o.mu.Lock()
	s := o.current
	o.mu.Unlock()
	for s != nil && s.pending.Load() >= outputWindow {
		select {
		case <-s.progress:
		case <-s.done:
			return
		}
	}
}

// write runs inside the lock gate. Bound any socket stall and let the caller
// fall back to the original event for this chunk on failure.
func (o *terminalOutput) write(data string) bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	s := o.current
	if s == nil {
		return false
	}
	s.pending.Add(int64(len(data)))
	_ = s.ws.SetWriteDeadline(time.Now().Add(250 * time.Millisecond))
	w, err := s.ws.NextWriter(websocket.BinaryMessage)
	if err == nil {
		if _, err = io.WriteString(w, data); err == nil {
			err = w.Close()
		}
	}
	if err != nil {
		o.current = nil
		_ = s.ws.Close()
		return false
	}
	return true
}

func (o *terminalOutput) close() {
	o.mu.Lock()
	o.closed = true
	s := o.current
	o.current = nil
	o.mu.Unlock()
	if s != nil {
		// A TCP close with unread ACKs can reset the connection and discard
		// the final frames. Let the reader finish the WebSocket close handshake.
		deadline := time.Now().Add(time.Second)
		_ = s.ws.NetConn().SetReadDeadline(deadline)
		if err := s.ws.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.CloseNormalClosure, ""), deadline); err != nil {
			_ = s.ws.Close()
		}
	}
}
