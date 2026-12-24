package main

import (
	"context"
	"errors"
	"strings"
	"terminyxx/internal/store"
	"testing"
)

func TestRestoreAgentChat(t *testing.T) {
	a, _ := tokenFixture(t)
	r := AgentRequest{HostID: "host", ChatID: "one", Mode: "local", Provider: "codex", Continue: true, Text: "current"}
	if _, _, err := a.restoreAgentChat(r); err == nil {
		t.Fatal("missing history silently started a new chat")
	}
	if err := a.data.SaveChat("", r.HostID, r.ChatID, r.Provider, "", []store.ChatMessage{{Role: "user", Text: "earlier"}}); err != nil {
		t.Fatal(err)
	}
	if remote, prompt, err := a.restoreAgentChat(r); err != nil || remote != "" || !strings.Contains(prompt, "earlier") || !strings.HasSuffix(prompt, "current") {
		t.Fatal("local chat not restored", err)
	}
	r.Mode = "remote"
	if _, _, err := a.restoreAgentChat(r); err == nil {
		t.Fatal("allowed cross-mode access")
	}
	r.ChatID = "two"
	if err := a.data.SaveChat("", r.HostID, r.ChatID, r.Provider, "reference", nil); err != nil {
		t.Fatal(err)
	}
	if remote, prompt, err := a.restoreAgentChat(r); err != nil || remote != "reference" || prompt != r.Text {
		t.Fatal("remote chat reference not restored", err)
	}
	r.HostID = "different"
	if _, _, err := a.restoreAgentChat(r); err == nil {
		t.Fatal("allowed cross-host resume")
	}
	r.HostID = "host"
	r.Provider = "claude"
	if _, _, err := a.restoreAgentChat(r); err == nil {
		t.Fatal("allowed cross-provider resume")
	}
}

type deletionTerminal struct {
	calls int
	fail  bool
}

func (*deletionTerminal) Check() error       { return nil }
func (*deletionTerminal) Generation() uint64 { return 1 }
func (d *deletionTerminal) RunCLI(_ context.Context, command, input string, limit int) (string, error) {
	d.calls++
	if d.fail {
		return "", errors.New("connection lost")
	}
	return "terminyxx:deleted\n", nil
}

func TestDeleteAgentChatRequiresServerConfirmation(t *testing.T) {
	a, _ := tokenFixture(t)
	const native = "41510000-0000-4000-8000-000000000001"
	if err := a.data.SaveChat("", "host", "one", "codex", native, nil); err != nil {
		t.Fatal(err)
	}
	term := &deletionTerminal{fail: true}
	remove := func(host string, confirm bool) error { return a.deleteAgentChat(term, "tab", host, "one", confirm) }
	if remove("other", true) == nil || remove("host", false) == nil {
		t.Fatal("allowed wrong host or missing confirmation")
	}
	_, finish, err := a.beginAgentTurn(t.Context(), "other-tab", "one", "busy")
	if err != nil {
		t.Fatal(err)
	}
	if remove("host", true) == nil {
		t.Fatal("allowed busy chat")
	}
	finish()
	if term.calls != 0 {
		t.Fatal("unexpected remote operation")
	}
	if remove("host", true) == nil {
		t.Fatal("ignored SSH failure")
	}
	if _, id, err := a.data.ChatReference("host", "one"); err != nil || id != native {
		t.Fatal("lost reference after failure")
	}
	term.fail = false
	if err := remove("host", true); err != nil {
		t.Fatal(err)
	}
	if _, id, err := a.data.ChatReference("host", "one"); err != nil || id != "" {
		t.Fatal("reference survived deletion")
	}
	if err := a.data.SaveChat("", "host", "one", "claude", "", []store.ChatMessage{{Role: "user", Text: "test"}}); err != nil {
		t.Fatal(err)
	}
	if err := remove("host", false); err != nil || term.calls != 2 {
		t.Fatal("local deletion invoked SSH", err)
	}
}
