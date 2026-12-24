package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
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
	chats    map[string]agentTurn // keyed by turn ID
	pending  map[string]chan mcpAnswer
}

type agentTurn struct {
	tabID    string
	endpoint *mcpbridge.Endpoint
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
	for _, chat := range a.mcp.chats {
		chat.endpoint.Close()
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

// AgentPreferences is local to this installation. A provider switch must
// never give the new provider another provider's unattended access.
type AgentPreferences struct {
	HostID   string                `json:"hostId"`
	Provider string                `json:"provider"`
	Codex    mcpbridge.Permissions `json:"codex"`
	Claude   mcpbridge.Permissions `json:"claude"`
}

func (p AgentPreferences) validFor(hostID string) bool {
	return hostID != "" && p.HostID == hostID && (p.Provider == "codex" || p.Provider == "claude") &&
		p.Codex.Valid() && p.Claude.Valid()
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
	fallback := AgentPreferences{HostID: hostID, Codex: defaults, Claude: defaults}
	if a.data == nil {
		return fallback, nil
	}
	raw, err := a.data.GetAgentSetting(profileID, hostID)
	if err != nil || raw == "" {
		return fallback, err
	}
	var p AgentPreferences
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

func (a *App) AgentChat(tabID, turnID, provider, prompt string, p mcpbridge.Permissions, hostID string) (string, error) {
	if err := a.guard(); err != nil {
		return "", err
	}
	if turnID == "" || len(turnID) > 100 || len(prompt) == 0 || len(prompt) > 64<<10 || (provider != "codex" && provider != "claude") {
		return "", errors.New("invalid agent request")
	}
	t, err := a.connMgr.AgentTerminal(tabID)
	if err != nil {
		return "", err
	}
	if hostID == "" || t.HostID() != hostID {
		return "", errors.New("SSH host changed. Reopen the agent panel")
	}
	ctx, cancel := context.WithTimeout(a.ctx, 5*time.Minute)
	defer cancel()
	token := rand.Text() + rand.Text()
	e, err := a.openAgentChat(ctx, tabID, turnID, sha256.Sum256([]byte(token)), p, t, a.mcpRequest(tabID, t.Generation(), t.Target(), provider))
	if err != nil {
		return "", err
	}
	defer func() {
		e.Close()
		a.mcp.mu.Lock()
		delete(a.mcp.chats, turnID)
		a.mcp.mu.Unlock()
	}()
	reply, err := mcpbridge.Chat(e.Context, provider, e.URL, token, prompt)
	if err != nil {
		return "", err
	}
	if err = a.guard(); err != nil {
		return "", err
	}
	if err = t.Check(); err != nil {
		return "", err
	}
	return t.MaskAgentText(reply), nil
}

// Each SSH pane can run one turn. Its private endpoint stays pinned to the
// original terminal even when the user focuses another pane.
func (a *App) openAgentChat(ctx context.Context, tabID, turnID string, digest [32]byte, p mcpbridge.Permissions, t mcpbridge.Terminal, request mcpbridge.Request) (*mcpbridge.Endpoint, error) {
	a.mcp.mu.Lock()
	defer a.mcp.mu.Unlock()
	if err := a.guard(); err != nil {
		return nil, err
	}
	for id, chat := range a.mcp.chats {
		if id == turnID || chat.tabID == tabID {
			return nil, errors.New("another chat is running in this terminal")
		}
	}
	e, err := mcpbridge.Open(ctx, 0, digest, p, t, request)
	if err != nil {
		return nil, err
	}
	if a.mcp.chats == nil {
		a.mcp.chats = make(map[string]agentTurn)
	}
	a.mcp.chats[turnID] = agentTurn{tabID, e}
	return e, nil
}

func (a *App) StopAgentChat(turnID string) error {
	if err := a.guard(); err != nil {
		return err
	}
	a.mcp.mu.Lock()
	defer a.mcp.mu.Unlock()
	if chat, ok := a.mcp.chats[turnID]; ok {
		chat.endpoint.Close()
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
