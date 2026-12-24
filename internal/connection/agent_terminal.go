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
func (t *AgentTerminal) ProfileID() string     { return t.conn.agentProfileID }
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

func (t *AgentTerminal) run(ctx context.Context, command string) (CommandResult, error) {
	c := t.conn
	if c.charset != nil {
		var err error
		command, err = c.charset.NewEncoder().String(command)
		if err != nil {
			return CommandResult{}, errors.New("command cannot be represented in the host charset")
		}
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	const limit = 32 << 10
	var stdout, stderr bytes.Buffer
	err := t.execSession(ctx, command, nil, &capWriter{w: &stdout, n: limit + 1}, &capWriter{w: &stderr, n: limit + 1})
	var result CommandResult
	if err != nil {
		var exit *ssh.ExitError
		if !errors.As(err, &exit) {
			return CommandResult{}, err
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
	return result, nil
}

// CLI traffic is UTF-8 regardless of the interactive terminal's charset.
// Never mirror stdin (which can carry a token) or CLI diagnostics.
func (t *AgentTerminal) RunCLI(ctx context.Context, command, input string, limit int) (string, error) {
	var out strings.Builder
	if err := t.execSession(ctx, command, strings.NewReader(input), &capWriter{w: &out, n: limit + 1}, io.Discard); err != nil {
		return "", err
	}
	if out.Len() > limit {
		return "", errors.New("agent reply too large")
	}
	return out.String(), nil
}

// RunAgentProcess keeps stdin open across requests and never writes through the PTY.
func (t *AgentTerminal) RunAgentProcess(ctx context.Context, command string, input io.Reader, output io.Writer) error {
	return t.execSession(ctx, command, input, output, io.Discard)
}

// Use a separate SSH channel. Cancellation must never close the interactive
// shell. Only consume the buffers after a completed Run or an exit status.
func (t *AgentTerminal) execSession(ctx context.Context, command string, stdin io.Reader, stdout, stderr io.Writer) error {
	if err := t.Check(); err != nil {
		return err
	}
	client := t.conn.Client()
	if client == nil {
		return ErrNotFound
	}
	done := make(chan error, 1)
	go func() {
		session, err := client.NewSession()
		if err != nil {
			done <- errors.New("cannot open SSH exec channel")
			return
		}
		defer session.Close()
		stop := context.AfterFunc(ctx, func() { _ = session.Close() })
		defer stop()
		if ctx.Err() != nil || t.Check() != nil {
			done <- ErrNotFound
			return
		}
		session.Stdout, session.Stderr = stdout, stderr
		var writer io.WriteCloser
		if stdin != nil {
			writer, err = session.StdinPipe()
			if err != nil {
				done <- err
				return
			}
		}
		if err = session.Start(command); err == nil {
			if writer != nil {
				go func() { defer writer.Close(); _, _ = io.Copy(writer, stdin) }()
			}
			err = session.Wait()
		}
		var exit *ssh.ExitError
		if err != nil && !errors.As(err, &exit) {
			err = errors.New("SSH command did not complete")
		}
		done <- err
	}()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case err := <-done:
		if err := t.Check(); err != nil {
			return err
		}
		return err
	}
}
