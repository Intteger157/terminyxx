package mcpbridge

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// Re-run the test binary as a CLI stand-in. Never use a developer login.
func TestMain(m *testing.M) {
	if len(os.Args) > 1 && (os.Args[1] == "app-server" || os.Args[1] == "-p") {
		flags := strings.Join(os.Args[1:], " ")
		secret := os.Getenv(tokenEnv)
		if os.Getenv("TERMINYXX_UNRELATED") != "" || os.Getenv("SSH_AUTH_SOCK") != "" ||
			os.Getenv("NODE_OPTIONS") != "" || os.Getenv("SSL_CERT_FILE") != "fixture-ca" ||
			os.Getenv("HOME") != "fixture-home" || os.Getenv("NO_PROXY") != "localhost" {
			os.Exit(2)
		}
		codex := os.Args[1] == "app-server"
		for _, k := range []string{"CODEX_HOME", "CODEX_API_KEY", "OPENAI_API_KEY"} {
			if (os.Getenv(k) == "fixture") != codex {
				os.Exit(3)
			}
		}
		for _, k := range []string{"CLAUDE_CONFIG_DIR", "CLAUDE_CODE_OAUTH_TOKEN", "ANTHROPIC_API_KEY"} {
			if (os.Getenv(k) == "fixture") == codex {
				os.Exit(4)
			}
		}
		if strings.Contains(flags, "test prompt") || strings.Contains(flags, "test-only-value") {
			os.Exit(1)
		}
		if codex {
			if !strings.Contains(flags, "--disable shell_tool") || !strings.Contains(flags, "history.persistence=") {
				os.Exit(1)
			}
		} else if secret == "" || strings.Contains(flags, secret) || !strings.Contains(flags, tokenEnv) || !strings.Contains(flags, "http://127.0.0.1:") ||
			!strings.Contains(flags, "--no-session-persistence") || !strings.Contains(flags, "interactive=true") {
			os.Exit(1)
		}
		fakeAgent(os.Stdin, os.Stdout, codex, secret)
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func TestCLI(t *testing.T) {
	dir := t.TempDir()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	t.Setenv("HOME", "fixture-home")
	t.Setenv("NO_PROXY", "localhost")
	t.Setenv("SSL_CERT_FILE", "fixture-ca")
	for _, k := range []string{tokenEnv, "TERMINYXX_UNRELATED", "SSH_AUTH_SOCK", "NODE_OPTIONS",
		"CODEX_HOME", "CODEX_API_KEY", "OPENAI_API_KEY", "CLAUDE_CONFIG_DIR", "CLAUDE_CODE_OAUTH_TOKEN", "ANTHROPIC_API_KEY"} {
		t.Setenv(k, "fixture")
	}
	data, err := os.ReadFile(self)
	if err != nil {
		t.Fatal(err)
	}
	for _, provider := range []string{"codex", "claude"} {
		name := provider
		if runtime.GOOS == "windows" {
			name += ".exe"
		}
		path := filepath.Join(dir, name)
		if err = os.WriteFile(path, data, 0700); err != nil {
			t.Fatal(err)
		}
		if executable(provider) != path {
			t.Fatal("unexpected CLI path")
		}
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		defer cancel()
		testConversation(t, ctx, provider, nil)
	}
	if executable("anything") != "" {
		t.Fatal("unrecognized CLI accepted")
	}
}

func testConversation(t *testing.T, ctx context.Context, provider string, remote RemoteProcess) {
	t.Helper()
	term := &testTerminal{closed: make(chan struct{})}
	s, err := StartSession(ctx, ctx, provider, term, nil, remote)
	if err != nil {
		t.Fatal(provider, err)
	}
	defer s.Close()
	p := Permissions{Read: "ask", Commands: "allow"}
	for i, prompt := range []string{"test prompt", "second", "/compact", "after"} {
		if i == 1 {
			p.Commands = "off"
		}
		reply, err := s.Turn(ctx, prompt, "", p)
		if err != nil {
			t.Fatal(provider, err)
		}
		if prompt == "/compact" {
			if reply.Text != "Context compacted." {
				t.Fatal("missing compaction")
			}
			continue
		}
		expected := fmt.Sprintf("reply %d", i+1)
		if provider == "claude" {
			expected += " [redacted]"
		}
		if reply.Text != expected || reply.Limit != 1000 || reply.Used != 42 || reply.Model != "example" {
			t.Fatalf("invalid %s reply %d", provider, i)
		}
	}
	if provider == "codex" {
		result, err := s.client.CallTool(ctx, &mcp.CallToolParams{Name: "run_command", Arguments: object{"command": "pwd"}})
		if err != nil || !result.IsError || term.calls.Load() != 1 {
			t.Fatal("MCP grant survived revocation or the end of a turn")
		}
	}
	close(term.closed)
	select {
	case <-s.Done():
	case <-ctx.Done():
		t.Fatal("idle process survived SSH disconnect")
	}
}

func fakeAgent(in io.Reader, out io.Writer, codex bool, secret string) {
	dec, enc := json.NewDecoder(in), json.NewEncoder(out)
	n := 0
	for {
		var m struct {
			Method, Type string
			ID           int
			Req          string `json:"request_id"`
			Request      struct{ Subtype string }
			Message      struct{ Content string }
			Params       struct {
				Ephemeral, IsolatedDynamicTools bool
				Sandbox, DeveloperInstructions  string
				Input                           []struct{ Text string }
				DynamicTools                    []object
			}
			Result struct{ Success bool }
		}
		if dec.Decode(&m) != nil {
			return
		}
		if codex {
			result := object{}
			switch m.Method {
			case "initialize":
			case "initialized":
				continue
			case "thread/start":
				if !m.Params.Ephemeral || !m.Params.IsolatedDynamicTools || m.Params.Sandbox != "read-only" || len(m.Params.DynamicTools) != 2 || !strings.Contains(m.Params.DeveloperInstructions, "interactive=true") {
					return
				}
				result = object{"thread": object{"id": "thread", "ephemeral": true}, "model": "example"}
			case "turn/start", "thread/compact/start":
				n++
				if m.Method == "turn/start" && m.Params.Input[0].Text != []string{"", "test prompt", "second", "", "after"}[n] {
					return
				}
				enc.Encode(object{"id": m.ID, "result": object{}})
				enc.Encode(object{"method": "turn/started", "params": object{"threadId": "thread", "turn": object{"id": "turn"}}})
				if n <= 2 {
					enc.Encode(object{"method": "item/tool/call", "id": 97, "params": object{"threadId": "thread", "turnId": "turn", "tool": "run_command", "arguments": object{"command": "pwd"}}})
					if dec.Decode(&m) != nil || m.ID != 97 || m.Result.Success != (n == 1) {
						return
					}
				}
				enc.Encode(object{"method": "thread/tokenUsage/updated", "params": object{"threadId": "thread", "turnId": "turn", "tokenUsage": object{"last": object{"totalTokens": 42}, "modelContextWindow": 1000}}})
				enc.Encode(object{"method": "item/completed", "params": object{"threadId": "thread", "turnId": "turn", "item": object{"type": "agentMessage", "text": fmt.Sprintf("reply %d", n)}}})
				enc.Encode(object{"method": "turn/completed", "params": object{"threadId": "thread", "turn": object{"id": "turn", "status": "completed"}}})
				continue
			default:
				return
			}
			enc.Encode(object{"id": m.ID, "result": result})
		} else if m.Type == "control_request" {
			enc.Encode(object{"type": "control_response", "response": object{"request_id": m.Req, "subtype": "success", "response": object{"totalTokens": 42, "maxTokens": 1000}}})
		} else {
			n++
			if m.Message.Content != []string{"", "test prompt", "second", "/compact", "after"}[n] {
				return
			}
			enc.Encode(object{"type": "system", "subtype": "init", "model": "example"})
			if m.Message.Content == "/compact" {
				enc.Encode(object{"type": "system", "subtype": "compact_boundary"})
			}
			enc.Encode(object{"type": "result", "subtype": "success", "result": fmt.Sprintf("reply %d %s", n, secret)})
		}
	}
}
