package connection

import (
	"context"
	"errors"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestAgentRemoteChannel(t *testing.T) {
	m, id := connected(t)
	must(t, m.StartShell(id, 80, 24))
	term, err := m.AgentTerminal(id)
	must(t, err)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	input := "first line\nПривет! $()\n"
	got, err := term.RunCLI(ctx, "test-cli", input, len(input))
	if err != nil || got != input {
		t.Fatal("CLI stdin/stdout changed or included diagnostics", err)
	}
	if _, err := term.RunCLI(ctx, "test-cli", input, len(input)-1); err == nil {
		t.Fatal("oversized CLI reply accepted")
	}
	// A process must be able to answer before stdin closes, then accept
	// more requests on the very same SSH channel.
	in, writer := io.Pipe()
	out, stdout := io.Pipe()
	defer in.Close()
	defer out.Close()
	result := make(chan error, 1)
	go func() {
		err := term.RunAgentProcess(ctx, "test-cli", in, stdout)
		stdout.CloseWithError(err)
		result <- err
	}()
	for _, line := range []string{"first\n", "second\n"} {
		_, err = io.WriteString(writer, line)
		must(t, err)
		buf := make([]byte, len(line))
		_, err = io.ReadFull(out, buf)
		must(t, err)
		if string(buf) != line {
			t.Fatal("interactive agent stream changed")
		}
	}
	writer.Close()
	must(t, <-result)
	ln, err := term.ListenAgent(ctx)
	must(t, err)
	server := http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, r.Host)
	})}
	go server.Serve(ln)
	defer server.Close()
	addr := ln.Addr().String()
	for range 2 {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+addr+"/mcp", nil)
		must(t, err)
		resp, err := http.DefaultClient.Do(req)
		must(t, err)
		body, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		must(t, err)
		if string(body) != addr || !strings.HasPrefix(addr, "127.0.0.1:") {
			t.Fatal("unexpected forwarded endpoint")
		}
	}
	cancel()
	must(t, term.Check())
	m.SetLocked(true)
	if _, err := term.ListenAgent(t.Context()); !errors.Is(err, ErrLocked) {
		t.Fatal("opened a remote listener while locked")
	}
	if _, err := term.RunCLI(t.Context(), "test-cli", "", 16); !errors.Is(err, ErrLocked) {
		t.Fatal("ran a remote CLI while locked")
	}
}

func TestAgentTerminal(t *testing.T) {
	server := newTestServer(t, serverOpts{password: "secret"})
	m, rec, _ := newManager(t)
	req := passwordReq(server, "shared")
	req.JumpFor = "saved-profile"
	connectTrusted(t, m, req)
	if _, err := m.AgentTerminal(req.ID); err == nil {
		t.Fatal("no shell")
	}
	must(t, m.StartShell(req.ID, 80, 24))
	term, err := m.AgentTerminal(req.ID)
	must(t, err)
	hostID, profileID, err := m.AgentIdentity(req.ID)
	must(t, err)
	if hostID == "" || hostID != term.HostID() || profileID != req.JumpFor {
		t.Fatal("missing host identity")
	}
	known, err := m.LegacyAgentHostIDs(req)
	must(t, err)
	if !slices.Contains(known, hostID) {
		t.Fatal("verified key did not match the legacy preferences")
	}
	must(t, term.SendToTerminal(t.Context(), "htop"))
	rec.waitFor(t, "visible command", func() bool { return strings.Contains(rec.output(req.ID), "out:htop") })
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if !errors.Is(term.SendToTerminal(ctx, "htop"), context.Canceled) {
		t.Fatal("sent canceled command")
	}
	result, err := term.Run(t.Context(), "test-agent-output", false)
	must(t, err)
	if !strings.HasPrefix(result.Stdout, "token=•••••••\n") || !result.Truncated || result.ExitCode != 7 || result.Stderr != "sample error" {
		t.Fatal("wrong output, masking, exit status or limit")
	}
	event := "agent:output:" + req.ID
	if rec.has(event, nil) {
		t.Fatal("displayed a command while mirroring was disabled")
	}
	shown, err := term.Run(t.Context(), "test-agent-output", true)
	must(t, err)
	if shown != result || !rec.hasReason(event, term.Generation(), agentOutput{Command: "test-agent-output"}) {
		t.Fatal("missing command event or changed MCP response")
	}
	if _, err := term.Run(t.Context(), "token=example", true); err == nil {
		t.Fatal("test server should refuse unknown exec commands")
	}
	if !rec.hasReason(event, term.Generation(), agentOutput{Command: "token=•••••••"}) ||
		!rec.hasReason(event, term.Generation(), agentOutput{Error: "SSH command did not complete"}) {
		t.Fatal("unmasked command or missing failure")
	}
	rec.mu.Lock()
	var events []agentOutput
	for _, e := range rec.events {
		if e.name == event {
			events = append(events, e.data[1].(agentOutput))
		}
	}
	rec.mu.Unlock()
	if len(events) != 4 || events[1].Result == nil || *events[1].Result != result {
		t.Fatal("expected one masked result per command")
	}
	rec.reset()
	must(t, m.WriteInput(req.ID, "echo\r"))
	m.SetLocked(true)
	if !errors.Is(term.SendToTerminal(t.Context(), "htop"), ErrLocked) {
		t.Fatal("sent while locked")
	}
	if _, err := term.Run(t.Context(), "test-agent-output", true); !errors.Is(err, ErrLocked) {
		t.Fatal("lock ignored")
	}
	if rec.has(event, nil) {
		t.Fatal("displayed output while locked")
	}
	m.SetLocked(false)
	must(t, m.Connect(req))
	must(t, m.StartShell(req.ID, 80, 24))
	if next, profile, err := m.AgentIdentity(req.ID); err != nil || next != hostID || profile != profileID {
		t.Fatal("preferences lost after reconnect")
	}
	if !errors.Is(term.SendToTerminal(t.Context(), "htop"), ErrNotFound) {
		t.Fatal("sent input to a replacement shell")
	}
	if !errors.Is(term.Check(), ErrNotFound) {
		t.Fatal("old grant authorized replacement shell")
	}
	select {
	case <-term.Done():
	default:
		t.Fatal("old terminal still active")
	}
}

func TestAgentHostIdentity(t *testing.T) {
	req := ConnectRequest{ID: "one", Host: "host", Username: "user", JumpFor: "profile"}
	key := agentHostID(req, "verified")
	req.ID, req.Port, req.Password = "two", 22, "different"
	if key == "" || key != agentHostID(req, "verified") || key == agentHostID(req, "replaced") {
		t.Fatal("preferences must follow the verified host across tabs and password changes")
	}
	for _, field := range []string{"host", "user", "port", "profile"} {
		other := req
		switch field {
		case "host":
			other.Host = "other"
		case "user":
			other.Username = "other"
		case "port":
			other.Port++
		case "profile":
			other.JumpFor = ""
		}
		if key == agentHostID(other, "verified") {
			t.Errorf("shared preferences after changing %s", field)
		}
	}
}
