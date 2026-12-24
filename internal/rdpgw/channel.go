package rdpgw

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"net/http"
	"time"

	"github.com/gorilla/websocket"
)

// Side channels are extra WebSockets between the built-in client and the app
// that bypass the Wails bridge, whose replies go through the window's UI
// thread and are too slow for chatty traffic such as drive redirection. Each
// needs a single-use ticket for one tab, like the RDP relay.

const channelTicketTTL = 5 * time.Minute

type channelTicket struct {
	attempt *Attempt // nil for channels independent of RDP
	ctx     context.Context
	handler ChannelHandler
	expires time.Time
}

// ChannelHandler serves one side channel until ws closes.
type ChannelHandler func(ctx context.Context, ws *websocket.Conn)

// IssueChannel binds a single-use URL to this attempt's drive session.
// On success the attempt owns cleanup.
func (a *Attempt) IssueChannel(handler ChannelHandler, cleanup func()) (string, error) {
	g := a.g
	g.mu.Lock()
	defer g.mu.Unlock()
	if err := a.ctx.Err(); err != nil {
		return "", err
	}
	if a.driveIssued || handler == nil {
		return "", errors.New("cannot issue RDP drive ticket")
	}
	url, err := g.issueChannelLocked(&channelTicket{attempt: a, ctx: a.ctx, handler: handler, expires: time.Now().Add(channelTicketTTL)})
	if err != nil {
		return "", err
	}
	a.driveCleanup = cleanup
	a.driveIssued = true
	return url, nil
}

// IssueTerminalChannel shares the loopback listener and origin checks without
// creating an RDP attempt. The handler is bound to one terminal session.
func (g *Gateway) IssueTerminalChannel(ctx context.Context, handler ChannelHandler) (string, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.stopped || ctx.Err() != nil || handler == nil {
		return "", errors.New("terminal channel unavailable")
	}
	return g.issueChannelLocked(&channelTicket{ctx: ctx, handler: handler, expires: time.Now().Add(ticketTTL)})
}

func (g *Gateway) issueChannelLocked(ticket *channelTicket) (string, error) {
	addr, err := g.ensureListening()
	if err != nil {
		return "", err
	}
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	token := hex.EncodeToString(buf)
	now := time.Now()
	if g.chTickets == nil {
		g.chTickets = map[string]*channelTicket{}
	}
	for k, t := range g.chTickets {
		if now.After(t.expires) || t.ctx.Err() != nil {
			delete(g.chTickets, k)
		}
	}
	g.chTickets[token] = ticket
	return "ws://" + addr + "/channel?t=" + token, nil
}

func (g *Gateway) takeChannel(token string) *channelTicket {
	g.mu.Lock()
	defer g.mu.Unlock()
	for k, t := range g.chTickets {
		if subtle.ConstantTimeCompare([]byte(k), []byte(token)) == 1 {
			delete(g.chTickets, k)
			if time.Now().After(t.expires) || t.ctx.Err() != nil {
				return nil
			}
			return t
		}
	}
	return nil
}

func (g *Gateway) serveChannel(w http.ResponseWriter, r *http.Request) {
	if !g.allowedOrigin(r) {
		http.Error(w, "untrusted origin", http.StatusForbidden)
		return
	}
	if !websocket.IsWebSocketUpgrade(r) {
		http.Error(w, "WebSocket upgrade required", http.StatusBadRequest)
		return
	}
	t := g.takeChannel(r.URL.Query().Get("t"))
	if t == nil {
		http.Error(w, "invalid ticket", http.StatusUnauthorized)
		return
	}
	ws, err := g.upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	ws.SetReadLimit(maxMessage)
	g.mu.Lock()
	if g.stopped || t.ctx.Err() != nil {
		g.mu.Unlock()
		_ = ws.Close()
		return
	}
	if g.channels == nil {
		g.channels = map[*channelTicket]*websocket.Conn{}
	}
	g.channels[t] = ws
	g.mu.Unlock()
	defer func() {
		_ = ws.Close()
		g.mu.Lock()
		delete(g.channels, t)
		g.mu.Unlock()
	}()
	t.handler(t.ctx, ws)
}

// closeChannelsLocked closes the side channels of tabID. The caller holds g.mu.
func (g *Gateway) closeChannelsLocked(tabID string) {
	for t, c := range g.channels {
		if t.attempt != nil && t.attempt.id == tabID {
			_ = c.Close()
			delete(g.channels, t)
		}
	}
	for k, t := range g.chTickets {
		if t.attempt != nil && t.attempt.id == tabID {
			delete(g.chTickets, k)
		}
	}
}
