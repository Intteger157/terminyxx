package connection

import (
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"terminyxx/internal/rdpgw"
)

func terminalClient(t *testing.T, handler rdpgw.ChannelHandler, generation uint64) *websocket.Conn {
	t.Helper()
	const origin = "http://wails.localhost"
	g := rdpgw.New(nil, origin)
	t.Cleanup(g.Shutdown)
	url, err := g.IssueTerminalChannel(t.Context(), handler)
	must(t, err)
	dial := func(origin string) (*websocket.Conn, *http.Response, error) {
		return websocket.DefaultDialer.Dial(url, http.Header{"Origin": {origin}})
	}
	if _, resp, err := dial("https://example.invalid"); err == nil || resp == nil || resp.StatusCode != 403 {
		t.Fatal("untrusted origin was not refused")
	}
	c, _, err := dial(origin)
	must(t, err)
	t.Cleanup(func() { c.Close() })
	must(t, c.SetReadDeadline(time.Now().Add(5*time.Second)))
	kind, data, err := c.ReadMessage()
	must(t, err)
	want := "ready"
	if generation != 0 {
		want += ":" + strconv.FormatUint(generation, 10)
	}
	if kind != websocket.TextMessage || string(data) != want {
		t.Fatal("missing ready marker")
	}
	if _, resp, err := dial(origin); err == nil || resp == nil || resp.StatusCode != 401 {
		t.Fatal("reused ticket was not refused")
	}
	return c
}

func readTerminal(t *testing.T, c *websocket.Conn, want string) {
	t.Helper()
	var data strings.Builder
	for data.Len() < len(want) {
		kind, b, err := c.ReadMessage()
		must(t, err)
		if kind != websocket.BinaryMessage {
			t.Fatal("non-binary terminal output")
		}
		data.Write(b)
	}
	if data.String() != want {
		t.Fatalf("unexpected terminal output (%d bytes, want %d)", data.Len(), len(want))
	}
}

func TestTerminalChannelSSH(t *testing.T) {
	s := newTestServer(t, serverOpts{password: "secret"})
	m, rec, _ := newManager(t)
	connectTrusted(t, m, passwordReq(s, "t"))
	handler, err := m.TerminalChannel("t")
	must(t, err)
	conn, err := m.get("t")
	must(t, err)
	c := terminalClient(t, handler, conn.output.generation)
	must(t, m.StartShell("t", 80, 24))
	readTerminal(t, c, testBanner)
	m.SetPolicy(Policy{MaskOutput: true, StrictAlgorithms: true})
	must(t, m.WriteInput("t", "API_KEY=abc123\r"))
	readTerminal(t, c, "\r\nout:API_KEY=••••••\r\n$ ")
	if rec.output("t") != "" {
		t.Fatal("output duplicated over Wails")
	}

	// Non-ACK data cannot reach the shell. Its rejection detaches the
	// channel and subsequent output returns to the Wails listener.
	must(t, c.WriteMessage(websocket.BinaryMessage, []byte("exit\r")))
	if _, _, err := c.ReadMessage(); err == nil {
		t.Fatal("unexpected message after invalid input")
	}
	must(t, m.WriteInput("t", "ok\r"))
	rec.waitFor(t, "fallback", func() bool { return strings.Contains(rec.output("t"), "out:ok") })
	term, err := m.AgentTerminal("t")
	must(t, err)
	rec.mu.Lock()
	defer rec.mu.Unlock()
	for _, e := range rec.events {
		if e.name == "terminal:output:t" && (term.Generation() == 0 || len(e.data) != 2 || e.data[1] != term.Generation()) {
			t.Fatal("fallback output is not bound to the granted SSH session")
		}
	}
}

func TestTerminalChannelWindowAndLock(t *testing.T) {
	var output terminalOutput
	c := terminalClient(t, output.serve, 0)
	gate := NewOutputGate()
	rec := newRecorder()
	pipe := newOutputPipe(rec, "t", ptyOptions{gate: gate, output: &output})
	block := strings.Repeat("x", 16<<10)
	for n := 0; n < outputWindow; n += len(block) {
		pipe.emit(block)
		readTerminal(t, c, block)
	}
	done := make(chan struct{})
	go func() { pipe.emit("queued"); close(done) }()
	select {
	case <-done:
		t.Fatal("producer did not pause at the window limit")
	case <-time.After(30 * time.Millisecond):
	}
	gate.SetLocked(true)
	must(t, c.WriteMessage(websocket.BinaryMessage, []byte{1}))
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("ACK did not release producer")
	}
	gate.mu.Lock()
	queued := gate.pending["t"]
	gate.mu.Unlock()
	if queued == nil || queued.size != len("queued") || rec.output("t") != "" {
		t.Fatal("output bypassed lock gate")
	}
	gate.SetLocked(false)
	pipe.emit("live")
	readTerminal(t, c, "queuedlive")
}

func TestTerminalChannelDisconnectReleasesProducer(t *testing.T) {
	var output terminalOutput
	c := terminalClient(t, output.serve, 0)
	rec := newRecorder()
	pipe := newOutputPipe(rec, "t", ptyOptions{output: &output})
	block := strings.Repeat("z", outputWindow)
	// Read concurrently: the window is larger than a loopback socket buffer.
	go func() {
		pipe.emit(block)
		pipe.emit("fallback")
	}()
	readTerminal(t, c, block)
	must(t, c.Close())
	rec.waitFor(t, "socket close", func() bool { return rec.output("t") == "fallback" })
}

func TestTerminalChannelDrainsBeforeClose(t *testing.T) {
	var output terminalOutput
	c := terminalClient(t, output.serve, 0)
	pipe := newOutputPipe(newRecorder(), "t", ptyOptions{output: &output})
	block := strings.Repeat("x", ackBlock)
	go func() {
		pipe.emit(block)
		pipe.emit("last line")
		output.close()
	}()
	readTerminal(t, c, block)
	// This ACK can still be in flight when the remote shell exits.
	must(t, c.WriteMessage(websocket.BinaryMessage, []byte{1}))
	readTerminal(t, c, "last line")
	if _, _, err := c.ReadMessage(); !websocket.IsCloseError(err, websocket.CloseNormalClosure) {
		t.Fatalf("missing close handshake: %v", err)
	}
}
