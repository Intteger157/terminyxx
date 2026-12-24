package connection

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
)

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
