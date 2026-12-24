package mcpbridge

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// Re-run the test binary as a CLI stand-in. Never use a developer login.
func TestMain(m *testing.M) {
	if len(os.Args) > 1 && (os.Args[1] == "exec" || os.Args[1] == "-p") {
		data, err := io.ReadAll(os.Stdin)
		flags := strings.Join(os.Args[1:], " ")
		secret := os.Getenv(tokenEnv)
		if os.Getenv("TERMINYXX_UNRELATED") != "" || os.Getenv("SSH_AUTH_SOCK") != "" ||
			os.Getenv("NODE_OPTIONS") != "" || os.Getenv("SSL_CERT_FILE") != "fixture-ca" ||
			os.Getenv("HOME") != "fixture-home" || os.Getenv("NO_PROXY") != "localhost" {
			os.Exit(2)
		}
		codex := os.Args[1] == "exec"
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
		if err != nil || secret != "test-only-value" || strings.Contains(flags, secret) || strings.Contains(flags, "test prompt") ||
			!strings.Contains(flags, tokenEnv) || !strings.Contains(flags, "http://127.0.0.1:47727/mcp") ||
			!strings.Contains(string(data), "interactive=true") || !strings.Contains(string(data), "test prompt") {
			os.Exit(1)
		}
		fmt.Print("response ", secret)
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
		got, err := Chat(t.Context(), provider, "http://127.0.0.1:47727/mcp", "test-only-value", "test prompt")
		if err != nil || got != "response [redacted]" {
			t.Fatalf("%s subprocess failed: %v", provider, err)
		}
	}
	if executable("anything") != "" {
		t.Fatal("unrecognized CLI accepted")
	}
}

func TestCodexApprovalDelegation(t *testing.T) {
	flags := strings.Join(arguments("codex", "http://127.0.0.1:47727/mcp"), " ")
	// Without this narrow rule Codex cancels the command before the
	// application can show the user its own confirmation dialog.
	if !strings.Contains(flags, `mcp_servers.terminyxx.tools.run_command.approval_mode="approve"`) ||
		!strings.Contains(flags, "--sandbox read-only --disable shell_tool") {
		t.Fatal("expected approval delegation for the remote tool only")
	}
}
