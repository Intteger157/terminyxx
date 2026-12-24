package main

import (
	"crypto/sha256"
	"database/sql"
	"errors"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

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
