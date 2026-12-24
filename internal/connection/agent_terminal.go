package connection

import (
	"bytes"
	"context"
	"errors"
	"io"
	"strings"
	"time"
	"unicode"

	"golang.org/x/crypto/ssh"
)

// AgentTerminal pins access to one live shell. A reconnect reuses the tab ID
// but replaces the connection, invalidating all earlier grants.
type AgentTerminal struct {
	manager *ConnectionManager
	conn    *ManagedConnection
}

func (m *ConnectionManager) AgentTerminal(id string) (*AgentTerminal, error) {
	c, err := m.get(id)
	if err != nil {
		return nil, err
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	if c.pty == nil || c.container {
		return nil, errors.New("open a regular SSH terminal first")
	}
	t := &AgentTerminal{manager: m, conn: c}
	return t, t.Check()
}

func (t *AgentTerminal) Done() <-chan struct{} { return t.conn.stop }
func (t *AgentTerminal) Target() string        { return t.conn.target }
func (t *AgentTerminal) Generation() uint64    { return t.conn.output.generation }

func (t *AgentTerminal) Check() error {
	if t.manager.gate.Locked() {
		return ErrLocked
	}
	if c, _ := t.manager.get(t.conn.ID); c != t.conn || c.shellExited.Load() {
		return ErrNotFound
	}
	return nil
}

// MaskAgentText always filters known credentials, even when presentation
// mode is off. Strip escape sequences before matching across color changes.
func (t *AgentTerminal) MaskAgentText(text string) string {
	var plain strings.Builder
	for len(text) > 0 {
		i := strings.IndexByte(text, '\x1b')
		if i < 0 {
			plain.WriteString(text)
			break
		}
		plain.WriteString(text[:i])
		text = text[i:]
		n, _ := escapeLen(text)
		text = text[n:]
	}
	clean := strings.Map(func(r rune) rune {
		if (unicode.IsControl(r) && r != '\n' && r != '\t') || unicode.Is(unicode.Cf, r) {
			return -1
		}
		return r
	}, plain.String())
	return new(OutputMasker).maskText(clean, MaskOptions{Enabled: true, IPs: t.manager.Policy().MaskIPs})
}

type CommandResult struct {
	Stdout    string `json:"stdout"`
	Stderr    string `json:"stderr"`
	ExitCode  int    `json:"exitCode"`
	Truncated bool   `json:"truncated"`
}

// Run executes in a separate channel on the existing SSH transport. Closing
// the channel on cancellation must never close the user's interactive shell.
func (t *AgentTerminal) Run(ctx context.Context, command string) (CommandResult, error) {
	var zero CommandResult
	if err := t.Check(); err != nil {
		return zero, err
	}
	c := t.conn
	client := c.Client()
	if client == nil {
		return zero, ErrNotFound
	}
	if c.charset != nil {
		var err error
		command, err = c.charset.NewEncoder().String(command)
		if err != nil {
			return zero, errors.New("command cannot be represented in the host charset")
		}
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	type reply struct {
		result CommandResult
		err    error
	}
	done := make(chan reply, 1)
	go func() {
		session, err := client.NewSession()
		if err != nil {
			done <- reply{err: errors.New("cannot open SSH exec channel")}
			return
		}
		defer session.Close()
		stop := context.AfterFunc(ctx, func() { _ = session.Close() })
		defer stop()
		if ctx.Err() != nil || t.Check() != nil {
			done <- reply{err: ErrNotFound}
			return
		}
		const limit = 32 << 10
		var stdout, stderr bytes.Buffer
		session.Stdout = &capWriter{w: &stdout, n: limit + 1}
		session.Stderr = &capWriter{w: &stderr, n: limit + 1}
		var result CommandResult
		if err = session.Run(command); err != nil {
			var exit *ssh.ExitError
			if !errors.As(err, &exit) {
				done <- reply{err: errors.New("SSH command did not complete")}
				return
			}
			result.ExitCode = exit.ExitStatus()
		}
		read := func(b *bytes.Buffer) string {
			if b.Len() > limit {
				result.Truncated = true
				b.Truncate(limit)
			}
			data, _ := io.ReadAll(decodeReader(b, c.charset))
			return t.MaskAgentText(string(data))
		}
		result.Stdout = read(&stdout)
		result.Stderr = read(&stderr)
		done <- reply{result, nil}
	}()
	select {
	case <-ctx.Done():
		return zero, ctx.Err()
	case r := <-done:
		if err := t.Check(); err != nil {
			return zero, err
		}
		return r.result, r.err
	}
}
