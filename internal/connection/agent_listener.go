package connection

import (
	"context"
	"errors"
	"net"
)

// ListenAgent requests a fresh reverse forward on the pinned SSH connection.
// ssh.Client.Listen has no context, so release a late grant after cancellation.
func (t *AgentTerminal) ListenAgent(ctx context.Context) (net.Listener, error) {
	if err := t.Check(); err != nil {
		return nil, err
	}
	client := t.conn.Client()
	if client == nil {
		return nil, ErrNotFound
	}
	wait, cancel := context.WithTimeout(ctx, dialTimeout)
	defer cancel()
	ready := make(chan net.Listener)
	go func() {
		ln, _ := client.Listen("tcp", "127.0.0.1:0")
		select {
		case ready <- ln:
		case <-wait.Done():
			if ln != nil {
				_ = ln.Close()
			}
		}
	}()
	select {
	case <-wait.Done():
		return nil, wait.Err()
	case ln := <-ready:
		if ln == nil {
			return nil, errors.New("cannot open the remote MCP port. Check SSH remote port forwarding or use Local")
		}
		return &agentListener{ln, ctx}, nil
	}
}

type agentListener struct {
	net.Listener
	ctx context.Context
}

func (l *agentListener) Accept() (net.Conn, error) {
	for {
		conn, err := l.Listener.Accept()
		if err != nil {
			return nil, err
		}
		// Reject outside clients even if sshd overrides the bind address.
		if addr, ok := conn.RemoteAddr().(*net.TCPAddr); !ok || !addr.IP.IsLoopback() {
			_ = conn.Close()
			continue
		}
		// SSH channels lack deadlines. net/http needs them to interrupt
		// background reads when finishing a request on a persistent socket.
		server, relay := net.Pipe()
		go pipe(l.ctx, relay, conn)
		return server, nil
	}
}

func (l *agentListener) Close() error {
	// A stalled server may never answer cancel-tcpip-forward.
	go l.Listener.Close()
	return nil
}
