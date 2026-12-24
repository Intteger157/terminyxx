package connection

import (
	"errors"
	"net"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"terminyxx/internal/rdpgw"
)

func TestTerminalChannelBoundToSessionAcrossReconnect(t *testing.T) {
	server := newTestServer(t, serverOpts{password: "secret"})
	m, _, _ := newManager(t)
	req := passwordReq(server, "tab")
	connectTrusted(t, m, req)
	handler, err := m.TerminalChannel(req.ID)
	must(t, err)
	g := rdpgw.New(nil, "http://wails.localhost")
	defer g.Shutdown()
	url, err := g.IssueTerminalChannel(t.Context(), handler)
	must(t, err)
	first, err := m.get(req.ID)
	must(t, err)
	active := terminalClient(t, handler, first.output.generation)
	must(t, m.Disconnect(req.ID))
	if _, _, err := active.ReadMessage(); !websocket.IsCloseError(err, websocket.CloseNormalClosure) {
		t.Fatal("disconnect did not close the active output channel normally")
	}
	if _, err := m.TerminalChannel(req.ID); !errors.Is(err, ErrNotFound) {
		t.Fatal("disconnected session still available")
	}

	// A tab ID survives reconnects. An unused URL from the first connection
	// must never receive the ready marker or output from the new connection.
	must(t, m.Connect(req))
	stale, resp, err := websocket.DefaultDialer.Dial(url, nil)
	if err == nil {
		defer stale.Close()
		must(t, stale.SetReadDeadline(time.Now().Add(3*time.Second)))
		_, _, err = stale.ReadMessage()
		var netErr net.Error
		if err == nil || (errors.As(err, &netErr) && netErr.Timeout()) {
			t.Fatal("old output channel was not rejected promptly")
		}
	} else if resp == nil || resp.StatusCode != 401 {
		t.Fatal("unexpected response to stale ticket")
	}
	fresh, err := m.TerminalChannel(req.ID)
	must(t, err)
	second, err := m.get(req.ID)
	must(t, err)
	if first.output.generation == 0 || second.output.generation <= first.output.generation {
		t.Fatal("reconnected tab reused an SSH generation")
	}
	client := terminalClient(t, fresh, second.output.generation)
	must(t, m.StartShell(req.ID, 80, 24))
	readTerminal(t, client, testBanner)
}
