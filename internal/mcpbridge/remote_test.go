package mcpbridge

import (
	"context"
	"errors"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

type remoteShell struct {
	dir, shell string
}

func (s remoteShell) RunCLI(ctx context.Context, command, input string, limit int) (string, error) {
	if strings.Contains(command, "fixture-token") || strings.Contains(command, "fixture-prompt") {
		return "", errors.New("private input in SSH command")
	}
	cmd := exec.CommandContext(ctx, s.shell, "-c", `export HOME="$PWD" PATH="$PWD/bin:/usr/bin:/bin"; `+command)
	cmd.Dir = s.dir
	cmd.Stdin = strings.NewReader(input)
	out, err := cmd.Output()
	if len(out) > limit {
		return "", errors.New("test output too large")
	}
	return string(out), err
}

// Exercise the real shell quoting and stdin framing against stand-ins.
func TestRemoteCLI(t *testing.T) {
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("requires a POSIX shell")
	}
	s := remoteShell{t.TempDir(), sh}
	bin := filepath.Join(s.dir, "bin")
	if err := os.Mkdir(bin, 0700); err != nil {
		t.Fatal(err)
	}
	const script = `#!/bin/sh
[ "$TERMINYXX_MCP_TOKEN" = fixture-token ] || exit 1
case "$1" in
  app-server) [ "$2" = "--disable" ] || exit 1 ;;
  -p) [ "$2" = "--no-session-persistence" ] && [ "$4" = "" ] || exit 1 ;;
  *) exit 1 ;;
esac
printf '%s\n' "$TERMINYXX_MCP_TOKEN"
cat`
	for _, name := range []string{"codex", "claude"} {
		if err := os.WriteFile(filepath.Join(bin, name), []byte(script), 0700); err != nil {
			t.Fatal(err)
		}
	}
	providers, err := RemoteProviders(t.Context(), s)
	if err != nil || !slices.Equal(providers, []string{"codex", "claude"}) {
		t.Fatal("remote discovery failed", err)
	}
	prompt := "fixture-prompt ' $(echo test)\nПривет!"
	for _, name := range providers {
		cmd := remoteCommand(launch, append([]string{name}, arguments(name, "http://127.0.0.1:1234/mcp", "", false)...)...)
		got, err := s.RunCLI(t.Context(), cmd, "fixture-token\n"+prompt, 65536)
		if err != nil || got != "fixture-token\n"+prompt {
			t.Fatalf("%s remote invocation failed: %v", name, err)
		}
	}
	if _, err := StartSession(t.Context(), t.Context(), "invalid", nil, nil, nil); err == nil {
		t.Fatal("accepted unknown CLI")
	}
}

type fakeRemote struct{}

func (fakeRemote) ListenAgent(ctx context.Context) (net.Listener, error) {
	return net.Listen("tcp4", "127.0.0.1:0")
}
func (fakeRemote) RunAgentProcess(ctx context.Context, cmd string, in io.Reader, out io.Writer) error {
	var token strings.Builder
	for {
		var b [1]byte
		if _, err := io.ReadFull(in, b[:]); err != nil {
			return err
		}
		if b[0] == '\n' {
			break
		}
		token.WriteByte(b[0])
	}
	if strings.Contains(cmd, "test prompt") || token.Len() > 0 && strings.Contains(cmd, token.String()) {
		return errors.New("private input leaked")
	}
	fakeAgent(in, out, strings.Contains(cmd, "app-server"), token.String())
	return nil
}
func TestRemoteConversation(t *testing.T) {
	for _, provider := range []string{"codex", "claude"} {
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		testConversation(t, ctx, provider, fakeRemote{})
		cancel()
	}
}
