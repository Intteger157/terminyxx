package connection

import (
	"errors"
	"strings"
	"testing"
)

func TestAgentTerminal(t *testing.T) {
	server := newTestServer(t, serverOpts{password: "secret"})
	m, _, _ := newManager(t)
	req := passwordReq(server, "shared")
	connectTrusted(t, m, req)
	if _, err := m.AgentTerminal(req.ID); err == nil {
		t.Fatal("no shell")
	}
	must(t, m.StartShell(req.ID, 80, 24))
	term, err := m.AgentTerminal(req.ID)
	must(t, err)
	result, err := term.Run(t.Context(), "test-agent-output")
	must(t, err)
	if !strings.HasPrefix(result.Stdout, "token=•••••••\n") || !result.Truncated || result.ExitCode != 7 || result.Stderr != "sample error" {
		t.Fatal("wrong output, masking, exit status or limit")
	}
	must(t, m.WriteInput(req.ID, "echo\r"))
	m.SetLocked(true)
	if _, err := term.Run(t.Context(), "test-agent-output"); !errors.Is(err, ErrLocked) {
		t.Fatal("lock ignored")
	}
	m.SetLocked(false)
	must(t, m.Connect(req))
	must(t, m.StartShell(req.ID, 80, 24))
	if !errors.Is(term.Check(), ErrNotFound) {
		t.Fatal("old grant authorized replacement shell")
	}
	select {
	case <-term.Done():
	default:
		t.Fatal("old terminal still active")
	}
}
