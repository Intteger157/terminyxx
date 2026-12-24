package connection

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"strconv"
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

// Use the authenticated destination, never a tab ID or a display name.
// Quick connections have no profile ID and remain separate from saved hosts.
func agentHostID(req ConnectRequest, fingerprint string) string {
	if fingerprint == "" {
		return ""
	}
	key, _ := json.Marshal([]string{cmp.Or(req.JumpFor, req.ProfileID), req.Host,
		strconv.Itoa(cmp.Or(req.Port, 22)), req.Username, fingerprint})
	sum := sha256.Sum256(key)
	return hex.EncodeToString(sum[:])
}

// Read both IDs from the same connection, even if the tab is reconnecting.
// The panel can open before the PTY has finished starting.
func (m *ConnectionManager) AgentIdentity(id string) (hostID, profileID string, err error) {
	c, err := m.get(id)
	if err != nil {
		return "", "", err
	}
	if c.container || c.agentHostID == "" {
		return "", "", ErrNotFound
	}
	return c.agentHostID, c.agentProfileID, nil
}

// Legacy settings stored only the destination digest. Match it against
// known keys without relying on an address being present in clear text.
func (m *ConnectionManager) LegacyAgentHostIDs(req ConnectRequest) ([]string, error) {
	keys, err := m.TrustedHosts()
	if err != nil {
		return nil, err
	}
	ids := make([]string, 0, len(keys))
	for _, k := range keys {
		ids = append(ids, agentHostID(req, k.Fingerprint))
	}
	return ids, nil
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
func (t *AgentTerminal) HostID() string        { return t.conn.agentHostID }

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

// SendToTerminal submits one validated line to the pinned PTY. Never look up
// the writer by tab ID: a reconnect could have replaced the connection.
func (t *AgentTerminal) SendToTerminal(ctx context.Context, command string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := t.Check(); err != nil {
		return err
	}
	if t.conn.charset != nil {
		if _, err := t.conn.charset.NewEncoder().String(command); err != nil {
			return errors.New("command cannot be represented in the host charset")
		}
	}
	return t.conn.WriteInput(command + "\r")
}

// Mirrored output is local display data. Never send it to the SSH input
// stream or include the raw command in the event.
type agentOutput struct {
	Command string         `json:"command,omitempty"`
	Result  *CommandResult `json:"result,omitempty"`
	Error   string         `json:"error,omitempty"`
}

func (t *AgentTerminal) display(output agentOutput) {
	if t.Check() == nil {
		t.conn.emitter.Emit("agent:output:"+t.conn.ID, t.Generation(), output)
	}
}

func (t *AgentTerminal) Run(ctx context.Context, command string, show bool) (CommandResult, error) {
	if show {
		t.display(agentOutput{Command: t.MaskAgentText(command)})
	}
	result, err := t.run(ctx, command)
	if show {
		if err != nil {
			t.display(agentOutput{Error: t.MaskAgentText(err.Error())})
		} else {
			t.display(agentOutput{Result: &result})
		}
	}
	return result, err
}

// run executes in a separate channel on the existing SSH transport. Closing
// the channel on cancellation must never close the user's interactive shell.
func (t *AgentTerminal) run(ctx context.Context, command string) (CommandResult, error) {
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
