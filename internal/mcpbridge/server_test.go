package mcpbridge

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"terminyxx/internal/connection"
)

type testTerminal struct {
	closed chan struct{}
	calls  atomic.Int32
	typed  atomic.Int32
	shown  atomic.Int32
}

func (s *testTerminal) Done() <-chan struct{} { return s.closed }
func (s *testTerminal) Check() error {
	select {
	case <-s.closed:
		return connection.ErrNotFound
	default:
		return nil
	}
}
func (s *testTerminal) MaskAgentText(text string) string { return "filtered:" + text }
func (s *testTerminal) SendToTerminal(_ context.Context, cmd string) error {
	if cmd != "htop" {
		return errors.New("unexpected terminal input")
	}
	s.typed.Add(1)
	return nil
}
func (s *testTerminal) Run(_ context.Context, cmd string, show bool) (connection.CommandResult, error) {
	s.calls.Add(1)
	if show {
		s.shown.Add(1)
	}
	return connection.CommandResult{Stdout: cmd}, nil
}

type withToken string

func (token withToken) RoundTrip(req *http.Request) (*http.Response, error) {
	r := req.Clone(req.Context())
	r.Header.Set("Authorization", "Bearer "+string(token))
	return http.DefaultTransport.RoundTrip(r)
}
func client(t *testing.T, term *testTerminal, p Permissions, callback Request) (*Endpoint, *mcp.ClientSession) {
	t.Helper()
	token := rand.Text()
	e, err := Open(t.Context(), 0, sha256.Sum256([]byte(token)), p, term, callback)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(e.Close)
	c := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil)
	s, err := c.Connect(t.Context(), &mcp.StreamableClientTransport{Endpoint: e.URL, HTTPClient: &http.Client{Transport: withToken(token), Timeout: 5 * time.Second}, MaxRetries: -1}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return e, s
}

func TestReadOnly(t *testing.T) {
	term := &testTerminal{closed: make(chan struct{})}
	e, s := client(t, term, Permissions{Read: "allow"}, func(_ context.Context, n int, cmd string, auto, interactive bool) (string, error) {
		if n != 50 || cmd != "" || !auto || interactive {
			t.Error("wrong snapshot request")
		}
		return "sample", nil
	})
	for _, tt := range []struct {
		host, origin string
		status       int
	}{{"", "", 401}, {"", "https://example.org", 403}, {"example.org", "", 403}} {
		r, _ := http.NewRequest("POST", e.URL, nil)
		if tt.host != "" {
			r.Host = tt.host
		}
		if tt.origin != "" {
			r.Header.Set("Origin", tt.origin)
		}
		r.Header.Set("Authorization", "Bearer "+rand.Text())
		resp, err := http.DefaultClient.Do(r)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != tt.status {
			t.Errorf("status %d, want %d", resp.StatusCode, tt.status)
		}
	}
	list, err := s.ListTools(t.Context(), nil)
	if err != nil || len(list.Tools) != 1 || list.Tools[0].Name != "read_terminal" {
		t.Fatalf("tools %v %v", list, err)
	}
	result, err := s.CallTool(t.Context(), &mcp.CallToolParams{Name: "read_terminal", Arguments: map[string]any{}})
	if err != nil || result.IsError || !strings.Contains(result.Content[0].(*mcp.TextContent).Text, "filtered:sample") {
		t.Fatalf("snapshot: %v %v", result, err)
	}
	for _, in := range []*mcp.CallToolParams{{Name: "read_terminal", Arguments: map[string]int{"lines": 201}}, {Name: "run_command", Arguments: map[string]string{"command": "pwd"}}} {
		if r, err := s.CallTool(t.Context(), in); err == nil && !r.IsError {
			t.Error("unexpected access")
		}
	}
	close(term.closed)
	select {
	case <-e.Context.Done():
	case <-time.After(time.Second):
		t.Fatal("server survived disconnect")
	}
}

func TestApproval(t *testing.T) {
	term := &testTerminal{closed: make(chan struct{})}
	var approvals atomic.Int32
	_, s := client(t, term, Permissions{Read: "off", Commands: "ask"}, func(_ context.Context, n int, cmd string, auto, interactive bool) (string, error) {
		approvals.Add(1)
		if n != 0 || auto || interactive || cmd != "pwd" {
			return "", errors.New("denied")
		}
		return "", nil
	})
	for _, cmd := range []string{"pwd\nwhoami", "whoami", "pwd"} {
		result, err := s.CallTool(t.Context(), &mcp.CallToolParams{Name: "run_command", Arguments: map[string]string{"command": cmd}})
		if err != nil || result.IsError != (cmd != "pwd") {
			t.Fatalf("%v %v", result, err)
		}
	}
	if term.calls.Load() != 1 || approvals.Load() != 2 || term.shown.Load() != 0 {
		t.Fatal("invalid command prompted or denial ignored")
	}
}

func TestAllowAllCommands(t *testing.T) {
	term := &testTerminal{closed: make(chan struct{})}
	_, s := client(t, term, Permissions{Read: "ask", Commands: "allow", ShowCommands: true}, func(_ context.Context, n int, cmd string, auto, interactive bool) (string, error) {
		if cmd != "" || n == 0 || auto {
			t.Error("unexpected command prompt or automatic read")
		}
		return "", errors.New("denied")
	})
	for _, cmd := range []string{"pwd", "whoami", "pwd\nwhoami"} {
		r, err := s.CallTool(t.Context(), &mcp.CallToolParams{Name: "run_command", Arguments: map[string]string{"command": cmd}})
		if err != nil || r.IsError != strings.Contains(cmd, "\n") {
			t.Fatalf("command result: %v %v", r, err)
		}
	}
	if term.calls.Load() != 2 || term.shown.Load() != 2 {
		t.Fatal("expected only the two valid commands to run")
	}
	r, err := s.CallTool(t.Context(), &mcp.CallToolParams{Name: "read_terminal", Arguments: map[string]any{}})
	if err != nil || !r.IsError {
		t.Fatal("command permission must not grant terminal reads")
	}
}

func TestInvalidCommandPermission(t *testing.T) {
	for _, p := range []Permissions{{Read: "ask", Commands: "unknown"}, {Read: "off", Commands: "off"}, {Read: "off"}} {
		e, err := Open(t.Context(), 0, sha256.Sum256([]byte(rand.Text())), p, &testTerminal{}, nil)
		if err == nil {
			e.Close()
			t.Fatalf("unexpected grant: %+v", p)
		}
	}
}

func TestInteractiveCommand(t *testing.T) {
	for _, mode := range []string{"off", "ask", "allow"} {
		t.Run(mode, func(t *testing.T) {
			term := &testTerminal{closed: make(chan struct{})}
			var requests atomic.Int32
			_, s := client(t, term, Permissions{Read: "ask", Commands: mode}, func(_ context.Context, n int, cmd string, auto, interactive bool) (string, error) {
				if n != 0 || !interactive || cmd != "htop" || auto != (mode == "allow") {
					t.Error("wrong interactive review")
				}
				if requests.Add(1) == 1 {
					return "", errors.New("denied")
				}
				return "", nil
			})
			for i, cmd := range []string{"htop\r", "htop", "htop"} {
				r, err := s.CallTool(t.Context(), &mcp.CallToolParams{Name: "run_command", Arguments: map[string]any{"command": cmd, "interactive": true}})
				if i < 2 || mode == "off" {
					if err == nil && !r.IsError {
						t.Fatal("invalid or denied command ran")
					}
					continue
				}
				if err != nil || r.IsError {
					t.Fatalf("interactive command failed: %v %v", r, err)
				}
				result := r.Content[0].(*mcp.TextContent).Text
				if !strings.Contains(result, `"sentToTerminal":true`) || strings.Contains(result, "exitCode") {
					t.Fatalf("expected dispatch without exit status, got %s", result)
				}
			}
			if term.calls.Load() != 0 || mode == "off" && (term.typed.Load() != 0 || requests.Load() != 0) ||
				mode != "off" && (term.typed.Load() != 1 || requests.Load() != 2) {
				t.Fatal("incorrect command routing")
			}
		})
	}
}

func TestRevocation(t *testing.T) {
	term := &testTerminal{closed: make(chan struct{})}
	pending := make(chan struct{})
	canceled := make(chan struct{})
	e, s := client(t, term, Permissions{Read: "off", Commands: "ask"}, func(ctx context.Context, _ int, _ string, _, _ bool) (string, error) {
		close(pending)
		<-ctx.Done()
		close(canceled)
		return "", nil
	})
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = s.CallTool(t.Context(), &mcp.CallToolParams{Name: "run_command", Arguments: map[string]string{"command": "pwd"}})
	}()
	for _, wait := range []chan struct{}{pending, canceled, done} {
		select {
		case <-wait:
		case <-time.After(3 * time.Second):
			t.Fatal("revocation blocked")
		}
		e.Close()
	}
	if term.calls.Load() != 0 {
		t.Fatal("ran after revocation")
	}
}
