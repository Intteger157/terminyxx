package rdpgw

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

func TestTerminalTicketLifetime(t *testing.T) {
	g := New(nil, "http://wails.localhost")
	defer g.Shutdown()
	handler := func(context.Context, *websocket.Conn) {
		t.Error("inactive ticket reached the terminal handler")
	}
	for _, reason := range []string{"expired", "cancelled"} {
		t.Run(reason, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			start := time.Now()
			url, err := g.IssueTerminalChannel(ctx, handler)
			if err != nil {
				t.Fatal(err)
			}
			g.mu.Lock()
			if len(g.chTickets) != 1 {
				t.Error("expected exactly one pending ticket")
			}
			for _, ticket := range g.chTickets {
				if ticket.expires.Before(start.Add(time.Minute)) || ticket.expires.After(time.Now().Add(time.Minute)) {
					t.Error("terminal ticket must last one minute")
				}
				if reason == "expired" {
					ticket.expires = start.Add(-time.Second)
				}
			}
			g.mu.Unlock()
			if reason == "cancelled" {
				cancel()
				if _, err := g.IssueTerminalChannel(ctx, handler); err == nil {
					t.Fatal("issued a new ticket after cancellation")
				}
			}
			ws, resp, err := websocket.DefaultDialer.Dial(url, nil)
			if ws != nil {
				ws.Close()
			}
			if err == nil || resp == nil || resp.StatusCode != http.StatusUnauthorized {
				t.Fatal("inactive ticket was not rejected")
			}
			g.mu.Lock()
			defer g.mu.Unlock()
			if len(g.chTickets) != 0 {
				t.Error("inactive ticket retained after use")
			}
		})
	}
}
