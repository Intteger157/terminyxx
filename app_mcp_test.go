package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"errors"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"terminyxx/internal/mcpbridge"
	"terminyxx/internal/store"
)

func tokenFixture(t *testing.T) (*App, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "settings.db")
	data, err := store.Open(path, store.NewMemorySecrets())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { data.Close() })
	return &App{data: data, ctx: t.Context()}, path
}

func copyFixture(t *testing.T, a *App) string {
	t.Helper()
	var copied string
	delay, err := a.generateMCPToken(func(text string, sensitive bool) (int, error) {
		saved, err := a.mcpDigest()
		if !sensitive || err != nil || text == "" || saved != sha256.Sum256([]byte(text)) {
			t.Fatal("clipboard received an unverified or unguarded token")
		}
		copied = text
		return 30, nil
	})
	if err != nil || delay != 30 || copied == "" {
		t.Fatal("failed to publish token")
	}
	return copied
}

// Only the SDK handshake is used. No terminal tools are called.
type handshakeTerminal struct{ mcpbridge.Terminal }

func (handshakeTerminal) Check() error          { return nil }
func (handshakeTerminal) Done() <-chan struct{} { return nil }

type paneTerminal struct{ handshakeTerminal }

func (paneTerminal) MaskAgentText(text string) string { return text }

type paneToken string

func (token paneToken) RoundTrip(req *http.Request) (*http.Response, error) {
	r := req.Clone(req.Context())
	r.Header.Set("Authorization", "Bearer "+string(token))
	return http.DefaultTransport.RoundTrip(r)
}

func TestConcurrentAgentPanes(t *testing.T) {
	a := &App{ctx: t.Context()}
	t.Cleanup(a.stopMCPAccess)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	requests := make(chan map[string]any, 2)
	emit := func(name string, data ...any) {
		if name == "mcp:request" {
			requests <- data[0].(map[string]any)
		}
	}
	open := func(tab, turn, token string) (*mcpbridge.Endpoint, error) {
		turnCtx, finish, err := a.beginAgentTurn(ctx, tab, tab, turn)
		if err != nil {
			return nil, err
		}
		t.Cleanup(finish)
		return mcpbridge.Open(turnCtx, 0, sha256.Sum256([]byte(token)), mcpbridge.Permissions{Read: "ask"},
			paneTerminal{}, a.terminalRequest(tab, 1, tab, "codex", emit))
	}
	type result struct{ tab, text string }
	results := make(chan result, 2)
	start := func(tab string) *mcpbridge.Endpoint {
		t.Helper()
		token := rand.Text()
		e, err := open(tab, "turn-"+tab, token)
		if err != nil {
			t.Fatal(err)
		}
		client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil)
		session, err := client.Connect(ctx, &mcp.StreamableClientTransport{
			Endpoint: e.URL, HTTPClient: &http.Client{Transport: paneToken(token)}, MaxRetries: -1,
		}, nil)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { session.Close() })
		go func() {
			reply, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "read_terminal", Arguments: map[string]any{}})
			var text string
			if err == nil && !reply.IsError && len(reply.Content) == 1 {
				text = reply.Content[0].(*mcp.TextContent).Text
			}
			results <- result{tab, text}
		}()
		return e
	}
	left, right := start("left"), start("right")
	if _, err := open("left", "other", rand.Text()); err == nil {
		t.Fatal("accepted simultaneous turns for one pane")
	}
	if _, err := open("other", "turn-right", rand.Text()); err == nil {
		t.Fatal("accepted a duplicate turn ID")
	}
	ids := map[string]string{}
	for range 2 {
		select {
		case req := <-requests:
			ids[req["tabId"].(string)] = req["id"].(string)
		case <-ctx.Done():
			t.Fatal("did not receive both concurrent approvals")
		}
	}
	for _, tab := range []string{"right", "left"} {
		if err := a.AnswerMCP(ids[tab], true, "output-"+tab); err != nil {
			t.Fatal(err)
		}
		if err := a.AnswerMCP(ids[tab], true, "again"); err == nil {
			t.Fatal("reused an approval")
		}
		select {
		case got := <-results:
			if got.tab != tab || !strings.Contains(got.text, "output-"+tab) {
				t.Fatal("reply did not reach its own agent")
			}
		case <-ctx.Done():
			t.Fatal("missing tool result")
		}
	}
	if err := a.StopAgentChat("turn-left"); err != nil || left.Context.Err() == nil || right.Context.Err() != nil {
		t.Fatal("stop did not isolate the selected turn")
	}
	a.stopMCPAccess()
	if right.Context.Err() == nil {
		t.Fatal("agent survived revocation")
	}
}

func TestStopAgentWhileOpening(t *testing.T) {
	a := &App{ctx: t.Context()}
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	started := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		turn, finish, err := a.beginAgentTurn(ctx, "tab", "chat", "turn")
		close(started)
		if err == nil {
			<-turn.Done()
			err = turn.Err()
			finish()
		}
		done <- err
	}()
	<-started
	if err := a.StopAgentChat("turn"); err != nil {
		t.Fatal(err)
	}
	if err := <-done; !errors.Is(err, context.Canceled) || len(a.mcp.chats) != 0 {
		t.Fatal("stop failed to cancel and release pending chat", err)
	}
}

func TestMCPManualRotation(t *testing.T) {
	a, _ := tokenFixture(t)
	open := func() *mcpbridge.Endpoint {
		digest, err := a.mcpDigest()
		if err != nil {
			t.Fatal(err)
		}
		e, err := mcpbridge.Open(t.Context(), 0, digest, mcpbridge.Permissions{Read: "ask"}, handshakeTerminal{}, nil)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(e.Close)
		return e
	}
	check := func(e *mcpbridge.Endpoint, token string, want int) {
		t.Helper()
		body := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26","capabilities":{},"clientInfo":{"name":"fixture","version":"1"}}}`
		r, err := http.NewRequestWithContext(t.Context(), http.MethodPost, e.URL, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		r.Header.Set("Authorization", "Bearer "+token)
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Accept", "application/json, text/event-stream")
		resp, err := (&http.Client{Timeout: 5 * time.Second}).Do(r)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != want {
			t.Fatalf("MCP status %d, want %d", resp.StatusCode, want)
		}
	}
	old := copyFixture(t, a)
	a.mcp.external = open()
	check(a.mcp.external, old, http.StatusOK)
	if _, err := a.generateMCPToken(nil); err == nil {
		t.Fatal("rotation accepted during sharing")
	}
	if err := a.StopMCP(); err != nil {
		t.Fatal(err)
	}
	next := copyFixture(t, a)
	fresh := open()
	check(fresh, old, http.StatusUnauthorized)
	check(fresh, next, http.StatusOK)
}

func TestAgentPreferences(t *testing.T) {
	a, _ := tokenFixture(t)
	p, err := a.agentPreferences("first", "")
	if err != nil || p.Mode != "local" || p.Provider != "" || p.Codex.Read != "ask" || p.Codex.Commands != "off" ||
		p.Claude != p.Codex || p.RemoteCodex != p.Codex || p.RemoteClaude != p.Codex {
		t.Fatal("unsafe defaults")
	}
	p.Provider = "claude"
	p.Mode = "remote"
	p.Claude = mcpbridge.Permissions{Read: "allow", Commands: "allow", ShowCommands: true}
	p.RemoteClaude.Commands = "ask"
	if err := a.saveAgentPreferences("first", "", p); err != nil {
		t.Fatal(err)
	}
	if err := a.saveAgentPreferences("second", "", p); err == nil {
		t.Fatal("accepted preferences from a different host")
	}
	if got, err := a.agentPreferences("first", ""); err != nil || got != p {
		t.Fatal("lost agent preferences")
	}
	if got, err := a.agentPreferences("second", ""); err != nil || got.Mode != "local" || got.Claude != p.Codex || got.Provider != "" {
		t.Fatal("cross-host permission leak")
	}
	p.Mode = "invalid"
	if err := a.saveAgentPreferences("first", "", p); err == nil {
		t.Fatal("invalid agent mode accepted")
	}
	p.Mode = "remote"
	p.Codex.Commands = "invalid"
	if err := a.saveAgentPreferences("first", "", p); err == nil {
		t.Fatal("invalid permission accepted")
	}
	if err := a.data.SetSetting("agent.first", `{"provider":"claude","claude":{"commands":"allow"}}`); err != nil {
		t.Fatal(err)
	}
	if got, err := a.agentPreferences("first", ""); err != nil || got.Claude.Commands != "off" {
		t.Fatal("invalid preferences granted access")
	}
}

func TestLegacyAgentPreferencesStayLocal(t *testing.T) {
	a, _ := tokenFixture(t)
	raw := `{"hostId":"old","provider":"claude","codex":{"read":"ask","commands":"off"},"claude":{"read":"allow","commands":"allow"}}`
	if err := a.data.SetSetting("agent.old", raw); err != nil {
		t.Fatal(err)
	}
	p, err := a.agentPreferences("old", "")
	if err != nil || p.Mode != "local" || p.Provider != "claude" || p.Claude.Commands != "allow" ||
		p.RemoteClaude.Commands != "off" || p.RemoteClaude.Read != "ask" || p.RemoteCodex != p.RemoteClaude ||
		p.CodexModel != "" || p.ClaudeModel != "" || p.RemoteCodexModel != "" || p.RemoteClaudeModel != "" {
		t.Fatal("legacy permissions lost or applied to remote CLI")
	}
}

func TestAgentModelPreferencesAfterRestart(t *testing.T) {
	a, path := tokenFixture(t)
	want, err := a.agentPreferences("first", "")
	if err != nil {
		t.Fatal(err)
	}
	want.Provider, want.Mode = "claude", "remote"
	want.CodexModel, want.RemoteCodexModel = "gpt-6.3-astra", "gpt-6.2-sol"
	want.ClaudeModel, want.RemoteClaudeModel = "sonnet", "opus[1m]"
	if err = a.saveAgentPreferences("first", "", want); err != nil {
		t.Fatal(err)
	}
	bad := want
	bad.CodexModel = "invalid model"
	if err = a.saveAgentPreferences("first", "", bad); err == nil {
		t.Fatal("invalid model accepted for an inactive provider")
	}
	if err = a.data.Close(); err != nil {
		t.Fatal(err)
	}
	data, err := store.Open(path, store.NewMemorySecrets())
	if err != nil {
		t.Fatal(err)
	}
	defer data.Close()
	reopened := &App{data: data}
	if got, err := reopened.agentPreferences("first", ""); err != nil || got != want {
		t.Fatal("lost model choices across restart", err)
	}
	other, err := reopened.agentPreferences("second", "")
	if err != nil || other.CodexModel != "" || other.ClaudeModel != "" || other.RemoteCodexModel != "" || other.RemoteClaudeModel != "" {
		t.Fatal("another host inherited model choices", err)
	}
}

func TestDeleteSSHProfileAgentPreferences(t *testing.T) {
	a, _ := tokenFixture(t)
	for _, id := range []string{"a", "b"} {
		if err := a.SaveSSHProfile(store.SSHProfile{ID: id, Host: "same.example", Username: "user", Port: 22}); err != nil {
			t.Fatal(err)
		}
	}
	p := AgentPreferences{
		Mode:         "remote",
		Provider:     "claude",
		Codex:        mcpbridge.Permissions{Read: "ask", Commands: "off"},
		Claude:       mcpbridge.Permissions{Read: "allow", Commands: "allow", ShowCommands: true},
		RemoteCodex:  mcpbridge.Permissions{Read: "ask", Commands: "off"},
		RemoteClaude: mcpbridge.Permissions{Read: "ask", Commands: "ask"},
	}
	owners := map[string]string{"old-key": "a", "new-key": "a", "second-profile": "b", "quick": ""}
	for host, owner := range owners {
		p.HostID = host
		if err := a.saveAgentPreferences(host, owner, p); err != nil {
			t.Fatal(err)
		}
		if got, err := a.agentPreferences(host, owner); err != nil || got != p {
			t.Fatal("agent preferences did not persist", err)
		}
	}
	if err := a.DeleteSSHProfile("a"); err != nil {
		t.Fatal(err)
	}
	for host, owner := range owners {
		p.HostID = host
		raw, err := a.data.GetSetting("agent." + host)
		if err != nil || (raw == "") != (owner == "a") {
			t.Fatalf("unexpected preferences after deletion for %s: %v", host, err)
		}
		if owner == "a" {
			if err := a.saveAgentPreferences(host, owner, p); err == nil {
				t.Fatal("a late save recreated deleted preferences")
			}
		} else if got, err := a.agentPreferences(host, owner); err != nil || got != p {
			t.Fatal("unrelated permissions changed", err)
		}
	}
}

func TestMCPTokenSaveFailure(t *testing.T) {
	for _, mode := range []string{"ABORT, 'fixture failure'", "IGNORE"} {
		t.Run(strings.Split(mode, ",")[0], func(t *testing.T) {
			a, path := tokenFixture(t)
			old := copyFixture(t, a)
			db, err := sql.Open("sqlite", path)
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			if _, err := db.Exec("CREATE TRIGGER fail_rotation BEFORE UPDATE ON settings BEGIN SELECT RAISE(" + mode + "); END"); err != nil {
				t.Fatal(err)
			}
			if _, err := a.generateMCPToken(func(string, bool) (int, error) {
				t.Fatal("failed rotation touched the clipboard")
				return 0, nil
			}); err == nil {
				t.Fatal("failed rotation reported success")
			}
			if d, err := a.mcpDigest(); err != nil || d != sha256.Sum256([]byte(old)) {
				t.Fatal("lost the original credential")
			}
		})
	}
}

func TestMCPTokenClipboardFailure(t *testing.T) {
	a, _ := tokenFixture(t)
	old := copyFixture(t, a)
	_, err := a.generateMCPToken(func(string, bool) (int, error) {
		return 0, errors.New("private clipboard details")
	})
	if err == nil || !strings.Contains(err.Error(), "previous token is invalid") || strings.Contains(err.Error(), "private") {
		t.Fatal("missing or unsafe clipboard error")
	}
	if d, err := a.mcpDigest(); err != nil || d == sha256.Sum256([]byte(old)) || d == [32]byte{} {
		t.Fatal("committed rotation was rolled back")
	}
	copyFixture(t, a)
}
