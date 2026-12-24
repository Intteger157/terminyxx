package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"time"

	"github.com/wailsapp/wails/v2/pkg/runtime"
	"terminyxx/internal/mcpbridge"
)

const mcpDigestKey = "mcp.digest"

type MCPStatus struct {
	Configured  bool                  `json:"configured"`
	URL         string                `json:"url"`
	TabID       string                `json:"tabId"`
	Target      string                `json:"target"`
	Permissions mcpbridge.Permissions `json:"permissions"`
}

type mcpState struct {
	mu       sync.Mutex
	external *mcpbridge.Endpoint
	status   MCPStatus
	chats    map[string]agentTurn     // keyed by turn ID
	sessions map[string]*agentSession // keyed by chat ID
	pending  map[string]chan mcpAnswer
}

type agentSession struct {
	tabID, provider, mode string
	generation            uint64
	process               *mcpbridge.Session
	temporary             bool
}

type agentTurn struct {
	tabID, chatID string
	cancel        context.CancelFunc
}

type mcpAnswer struct {
	allowed bool
	text    string
}

func (a *App) stopMCPAccess() {
	a.mcp.mu.Lock()
	defer a.mcp.mu.Unlock()
	if a.mcp.external != nil {
		a.mcp.external.Close()
	}
	for _, s := range a.mcp.sessions {
		s.process.Close()
	}
	clear(a.mcp.sessions)
	for _, chat := range a.mcp.chats {
		chat.cancel()
	}
}

func (a *App) mcpDigest() ([32]byte, error) {
	var digest [32]byte
	if a.data == nil {
		return digest, errors.New("storage unavailable")
	}
	raw, err := a.data.GetSetting(mcpDigestKey)
	if err != nil || raw == "" {
		return digest, err
	}
	if len(raw) != hex.EncodedLen(len(digest)) {
		return digest, errors.New("invalid MCP token digest")
	}
	_, err = hex.Decode(digest[:], []byte(raw))
	return digest, err
}

func (a *App) GetMCPStatus() (MCPStatus, error) {
	if err := a.guard(); err != nil {
		return MCPStatus{}, err
	}
	a.mcp.mu.Lock()
	defer a.mcp.mu.Unlock()
	if e := a.mcp.external; e != nil && e.Context.Err() == nil {
		return a.mcp.status, nil
	}
	digest, err := a.mcpDigest()
	return MCPStatus{Configured: digest != [32]byte{}}, err
}

// GenerateMCPToken copies the only plaintext copy through the guarded
// clipboard. Only its digest is persisted, outside synced settings.
func (a *App) GenerateMCPToken() (int, error) {
	return a.generateMCPToken(a.ClipboardWrite)
}

func (a *App) generateMCPToken(copyToken func(string, bool) (int, error)) (int, error) {
	if err := a.guard(); err != nil {
		return 0, err
	}
	a.mcp.mu.Lock()
	defer a.mcp.mu.Unlock()
	if a.data == nil {
		return 0, errors.New("storage unavailable")
	}
	if a.mcp.external != nil {
		return 0, errors.New("stop sharing before replacing the token")
	}
	token := rand.Text() + rand.Text()
	digest := sha256.Sum256([]byte(token))
	if err := a.guard(); err != nil {
		return 0, err
	}
	// StartMCP uses the same mutex. Never publish an unconfirmed token or
	// reactivate a revoked credential if copying fails after the commit.
	writeErr := a.data.SetSetting(mcpDigestKey, hex.EncodeToString(digest[:]))
	saved, readErr := a.mcpDigest()
	if readErr != nil || saved != digest {
		if writeErr != nil && readErr == nil {
			return 0, errors.New("could not save the MCP token; the clipboard was not changed")
		}
		return 0, errors.New("could not verify the saved MCP token; nothing was copied. Generate a new token before sharing")
	}
	if a.guard() != nil {
		return 0, errors.New("MCP token replaced but not copied while locked. Generate a new token after unlocking")
	}
	seconds, err := copyToken(token, true)
	if err != nil {
		return 0, errors.New("MCP token saved but copying failed. The previous token is invalid. Generate a new token")
	}
	return seconds, nil
}

func (a *App) StartMCP(tabID string, port int, p mcpbridge.Permissions) error {
	if err := a.guard(); err != nil {
		return err
	}
	if port < 1024 || port > 65535 {
		return errors.New("choose a port between 1024 and 65535")
	}
	t, err := a.connMgr.AgentTerminal(tabID)
	if err != nil {
		return err
	}
	a.mcp.mu.Lock()
	defer a.mcp.mu.Unlock()
	if err := a.guard(); err != nil {
		return err
	}
	if e := a.mcp.external; e != nil && e.Context.Err() == nil {
		return errors.New("already sharing a terminal")
	}
	digest, err := a.mcpDigest()
	if err != nil {
		return err
	}
	e, err := mcpbridge.Open(a.ctx, port, digest, p, t, a.mcpRequest(tabID, t.Generation(), t.Target(), "External MCP client"))
	if err != nil {
		return err
	}
	a.mcp.external = e
	a.mcp.status = MCPStatus{Configured: true, URL: e.URL, TabID: tabID, Target: t.Target(), Permissions: p}
	go func() {
		<-e.Context.Done()
		a.mcp.mu.Lock()
		if a.mcp.external == e {
			a.mcp.external = nil
			a.mcp.status = MCPStatus{}
		}
		a.mcp.mu.Unlock()
		runtime.EventsEmit(a.ctx, "mcp:changed")
	}()
	runtime.EventsEmit(a.ctx, "mcp:changed")
	return nil
}

func (a *App) StopMCP() error {
	if err := a.guard(); err != nil {
		return err
	}
	a.mcp.mu.Lock()
	defer a.mcp.mu.Unlock()
	if a.mcp.external != nil {
		a.mcp.external.Close()
		a.mcp.external = nil
		a.mcp.status = MCPStatus{}
	}
	return nil
}

func (a *App) AgentProviders() ([]string, error) {
	if err := a.guard(); err != nil {
		return nil, err
	}
	return mcpbridge.Providers(), nil
}

func (a *App) RemoteAgentProviders(tabID, hostID string) ([]string, error) {
	if err := a.guard(); err != nil {
		return nil, err
	}
	t, err := a.connMgr.AgentTerminal(tabID)
	if err != nil {
		return nil, err
	}
	if hostID == "" || t.HostID() != hostID {
		return nil, errors.New("SSH host changed. Reopen the agent panel")
	}
	ctx, cancel := context.WithTimeout(a.ctx, 10*time.Second)
	defer cancel()
	return mcpbridge.RemoteProviders(ctx, t)
}

// Keep models and grants separate for each provider and execution location. Existing
// settings without a mode only grant access to local executables.
type AgentPreferences struct {
	HostID            string                `json:"hostId"`
	Provider          string                `json:"provider"`
	Mode              string                `json:"mode"`
	Codex             mcpbridge.Permissions `json:"codex"`
	Claude            mcpbridge.Permissions `json:"claude"`
	RemoteCodex       mcpbridge.Permissions `json:"remoteCodex"`
	RemoteClaude      mcpbridge.Permissions `json:"remoteClaude"`
	CodexModel        string                `json:"codexModel"`
	ClaudeModel       string                `json:"claudeModel"`
	RemoteCodexModel  string                `json:"remoteCodexModel"`
	RemoteClaudeModel string                `json:"remoteClaudeModel"`
	LocalTemporary    bool                  `json:"localTemporary"`
	RemoteTemporary   bool                  `json:"remoteTemporary"`
}

func (p AgentPreferences) validFor(hostID string) bool {
	for _, id := range []string{p.CodexModel, p.ClaudeModel, p.RemoteCodexModel, p.RemoteClaudeModel} {
		if id != "" && !mcpbridge.ValidModelID(id) {
			return false
		}
	}
	return hostID != "" && p.HostID == hostID && (p.Provider == "codex" || p.Provider == "claude") &&
		(p.Mode == "local" || p.Mode == "remote") &&
		p.Codex.Valid() && p.Claude.Valid() && p.RemoteCodex.Valid() && p.RemoteClaude.Valid()
}

func (a *App) GetAgentPreferences(tabID string) (AgentPreferences, error) {
	if err := a.guard(); err != nil {
		return AgentPreferences{}, err
	}
	hostID, profileID, err := a.connMgr.AgentIdentity(tabID)
	if err != nil {
		return AgentPreferences{}, err
	}
	return a.agentPreferences(hostID, profileID)
}

func (a *App) agentPreferences(hostID, profileID string) (AgentPreferences, error) {
	defaults := mcpbridge.Permissions{Read: "ask", Commands: "off"}
	fallback := AgentPreferences{HostID: hostID, Mode: "local", Codex: defaults, Claude: defaults,
		RemoteCodex: defaults, RemoteClaude: defaults}
	if a.data == nil {
		return fallback, nil
	}
	raw, err := a.data.GetAgentSetting(profileID, hostID)
	if err != nil || raw == "" {
		return fallback, err
	}
	p := AgentPreferences{Mode: "local", RemoteCodex: defaults, RemoteClaude: defaults}
	if json.Unmarshal([]byte(raw), &p) != nil || !p.validFor(hostID) {
		return fallback, nil
	}
	return p, nil
}

func (a *App) SaveAgentPreferences(tabID string, p AgentPreferences) error {
	if err := a.guard(); err != nil {
		return err
	}
	hostID, profileID, err := a.connMgr.AgentIdentity(tabID)
	if err != nil {
		return err
	}
	return a.saveAgentPreferences(hostID, profileID, p)
}

func (a *App) saveAgentPreferences(hostID, profileID string, p AgentPreferences) error {
	if !p.validFor(hostID) {
		return errors.New("invalid agent preferences or SSH host changed")
	}
	if a.data == nil {
		return errors.New("cannot save agent preferences: storage unavailable")
	}
	raw, err := json.Marshal(p)
	if err != nil {
		return err
	}
	return a.data.SetAgentSetting(profileID, hostID, string(raw))
}

type AgentRequest struct {
	TabID       string                `json:"tabId"`
	HostID      string                `json:"hostId"`
	ChatID      string                `json:"chatId"`
	TurnID      string                `json:"turnId"`
	Provider    string                `json:"provider"`
	Mode        string                `json:"mode"`
	Text        string                `json:"text"`
	Model       string                `json:"model"`
	Permissions mcpbridge.Permissions `json:"permissions"`
	Temporary   bool                  `json:"temporary"`
	Continue    bool                  `json:"continue"`
}

// ListAgentModels probes the selected CLI without opening a thread or
// granting access to the terminal. Keep results bound to the same SSH host.
func (a *App) ListAgentModels(tabID, hostID, provider, mode string) ([]mcpbridge.ModelChoice, error) {
	if err := a.guard(); err != nil {
		return nil, err
	}
	t, err := a.connMgr.AgentTerminal(tabID)
	if err != nil {
		return nil, err
	}
	if hostID == "" || t.HostID() != hostID || (mode != "local" && mode != "remote") {
		return nil, errors.New("invalid agent location or SSH host changed")
	}
	var remote mcpbridge.RemoteProcess
	if mode == "remote" {
		remote = t
	}
	ctx, cancel := context.WithTimeout(a.ctx, 12*time.Second)
	defer cancel()
	go func() {
		select {
		case <-t.Done():
			cancel()
		case <-ctx.Done():
		}
	}()
	models, err := mcpbridge.ListModels(ctx, provider, remote)
	if err != nil {
		return nil, errors.New("cannot list models. Check the CLI version and sign-in")
	}
	if err = a.guard(); err != nil {
		return nil, err
	}
	if err = t.Check(); err != nil {
		return nil, err
	}
	return models, nil
}

func (a *App) AgentChat(r AgentRequest) (mcpbridge.Reply, error) {
	var zero mcpbridge.Reply
	if err := a.guard(); err != nil {
		return zero, err
	}
	if r.TurnID == "" || len(r.TurnID) > 100 || !mcpbridge.ValidID(r.ChatID) || strings.TrimSpace(r.Text) == "" || len(r.Text) > 64<<10 ||
		(r.Provider != "codex" && r.Provider != "claude") || (r.Mode != "local" && r.Mode != "remote") || !r.Permissions.Valid() ||
		(r.Model != "" && !mcpbridge.ValidModelID(r.Model)) || (strings.HasPrefix(strings.TrimSpace(r.Text), "/") && r.Text != "/compact") {
		return zero, errors.New("invalid agent request")
	}
	t, err := a.connMgr.AgentTerminal(r.TabID)
	if err != nil {
		return zero, err
	}
	if r.HostID == "" || t.HostID() != r.HostID {
		return zero, errors.New("SSH host changed. Reopen the agent panel")
	}
	ctx, finish, err := a.beginAgentTurn(a.ctx, r.TabID, r.ChatID, r.TurnID)
	if err != nil {
		return zero, err
	}
	defer finish()
	a.mcp.mu.Lock()
	prompt := r.Text
	session := a.mcp.sessions[r.ChatID]
	a.mcp.mu.Unlock()
	if session != nil {
		if session.tabID != r.TabID || session.generation != t.Generation() || session.provider != r.Provider || session.mode != r.Mode || session.temporary != r.Temporary {
			return zero, errors.New("chat belongs to another SSH session or agent")
		}
	} else {
		if !r.Continue && r.Text == "/compact" {
			return zero, errors.New("start a chat before compacting")
		}
		var resume string
		resume, prompt, err = a.restoreAgentChat(r)
		if err != nil {
			return zero, err
		}
		request := a.mcpRequest(r.TabID, t.Generation(), t.Target(), r.Provider+" ("+r.Mode+")")
		var process *mcpbridge.Session
		if r.Mode == "remote" && !r.Temporary {
			process, err = mcpbridge.StartRemoteSession(a.ctx, ctx, r.Provider, t, request, t, resume)
		} else {
			var remote mcpbridge.RemoteProcess
			if r.Mode == "remote" {
				remote = t
			}
			process, err = mcpbridge.StartSession(a.ctx, ctx, r.Provider, t, request, remote)
		}
		if err != nil {
			return zero, err
		}
		session = &agentSession{r.TabID, r.Provider, r.Mode, t.Generation(), process, r.Temporary}
		a.mcp.mu.Lock()
		if ctx.Err() != nil || a.guard() != nil || t.Check() != nil {
			a.mcp.mu.Unlock()
			process.Close()
			return zero, errors.New("agent request canceled")
		}
		if a.mcp.sessions == nil {
			a.mcp.sessions = make(map[string]*agentSession)
		}
		a.mcp.sessions[r.ChatID] = session
		a.mcp.mu.Unlock()
		go func() {
			<-process.Done()
			a.mcp.mu.Lock()
			defer a.mcp.mu.Unlock()
			if a.mcp.sessions[r.ChatID] == session {
				delete(a.mcp.sessions, r.ChatID)
			}
		}()
	}
	reply, err := session.process.Turn(ctx, prompt, r.Model, r.Permissions)
	// Both CLIs can retain a submitted question after an interrupt. Keep it
	// visible in the transcript when the process has drained the interrupted turn.
	if errors.Is(err, context.Canceled) && a.guard() == nil && t.Check() == nil {
		select {
		case <-session.process.Done():
			return zero, err
		default:
			reply = mcpbridge.Reply{Stopped: true}
			a.saveAgentTurn(t, r, session.process.RemoteID(), &reply)
			return reply, nil
		}
	}
	if err != nil {
		return zero, err
	}
	if err = a.guard(); err != nil {
		return zero, err
	}
	if err = t.Check(); err != nil {
		return zero, err
	}
	if err = ctx.Err(); err != nil {
		return zero, err
	}
	reply.Text = t.MaskAgentText(reply.Text)
	reply.Model = t.MaskAgentText(reply.Model)
	a.saveAgentTurn(t, r, session.process.RemoteID(), &reply)
	if err = a.guard(); err != nil {
		return zero, err
	}
	if err = t.Check(); err != nil {
		return zero, err
	}
	return reply, nil
}

// Reserve before launching the CLI. Idle conversations retain their own
// context, but only one turn per pane can interact with the live terminal.
func (a *App) beginAgentTurn(parent context.Context, tabID, chatID, turnID string) (context.Context, func(), error) {
	a.mcp.mu.Lock()
	defer a.mcp.mu.Unlock()
	if err := a.guard(); err != nil {
		return nil, nil, err
	}
	for id, chat := range a.mcp.chats {
		if id == turnID || chat.tabID == tabID || chat.chatID == chatID {
			return nil, nil, errors.New("another chat is running in this terminal")
		}
	}
	ctx, cancel := context.WithTimeout(parent, 5*time.Minute)
	if a.mcp.chats == nil {
		a.mcp.chats = make(map[string]agentTurn)
	}
	a.mcp.chats[turnID] = agentTurn{tabID, chatID, cancel}
	return ctx, func() {
		cancel()
		a.mcp.mu.Lock()
		delete(a.mcp.chats, turnID)
		a.mcp.mu.Unlock()
	}, nil
}

func (a *App) CloseAgentChat(tabID, chatID string) error {
	if err := a.guard(); err != nil {
		return err
	}
	a.mcp.mu.Lock()
	defer a.mcp.mu.Unlock()
	for _, turn := range a.mcp.chats {
		if turn.tabID == tabID && turn.chatID == chatID {
			turn.cancel()
		}
	}
	if session := a.mcp.sessions[chatID]; session != nil && session.tabID == tabID {
		delete(a.mcp.sessions, chatID)
		session.process.Close()
	}
	return nil
}

func (a *App) StopAgentChat(turnID string) error {
	if err := a.guard(); err != nil {
		return err
	}
	a.mcp.mu.Lock()
	defer a.mcp.mu.Unlock()
	if chat, ok := a.mcp.chats[turnID]; ok {
		chat.cancel()
	}
	return nil
}

func (a *App) mcpRequest(tabID string, generation uint64, target, source string) mcpbridge.Request {
	return a.terminalRequest(tabID, generation, target, source, (&WailsEmitter{ctx: a.ctx}).Emit)
}

func (a *App) terminalRequest(tabID string, generation uint64, target, source string, emit func(string, ...any)) mcpbridge.Request {
	return func(ctx context.Context, lines int, command string, auto, interactive bool) (string, error) {
		id := rand.Text()
		reply := make(chan mcpAnswer, 1)
		a.mcp.mu.Lock()
		if a.mcp.pending == nil {
			a.mcp.pending = make(map[string]chan mcpAnswer)
		}
		a.mcp.pending[id] = reply
		a.mcp.mu.Unlock()
		defer func() {
			a.mcp.mu.Lock()
			delete(a.mcp.pending, id)
			a.mcp.mu.Unlock()
			emit("mcp:dismiss", id)
		}()
		if err := a.guard(); err != nil {
			return "", err
		}
		emit("mcp:request", map[string]any{
			"id": id, "tabId": tabID, "generation": generation, "target": target,
			"source": source, "lines": lines, "command": command, "auto": auto, "interactive": interactive,
		})
		select {
		case answer := <-reply:
			if !answer.allowed {
				if interactive {
					return "", errors.New("terminal input declined or terminal unavailable. Do not retry in another shell")
				}
				return "", errors.New("access denied by user")
			}
			return answer.text, a.guard()
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(50 * time.Second):
			return "", errors.New("approval timed out")
		}
	}
}

func (a *App) AnswerMCP(id string, allow bool, text string) error {
	if err := a.guard(); err != nil {
		return err
	}
	a.mcp.mu.Lock()
	defer a.mcp.mu.Unlock()
	reply := a.mcp.pending[id]
	if reply == nil {
		return errors.New("request expired")
	}
	reply <- mcpAnswer{allow, text}
	delete(a.mcp.pending, id)
	return nil
}
