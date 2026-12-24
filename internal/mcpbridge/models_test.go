package mcpbridge

import (
	"context"
	"encoding/json"
	"io"
	"slices"
	"strings"
	"testing"
	"time"
)

// Respond only to discovery requests. A user turn or thread creation
// would terminate this fixture without returning a model list.
type modelProbe struct{ fakeRemote }

func (modelProbe) RunAgentProcess(ctx context.Context, command string, in io.Reader, out io.Writer) error {
	var first [1]byte
	if _, err := io.ReadFull(in, first[:]); err != nil || first[0] != '\n' {
		return errEnded
	}
	dec, enc := json.NewDecoder(in), json.NewEncoder(out)
	if strings.Contains(command, "'claude'") {
		if !strings.Contains(command, "--no-session-persistence") || strings.Contains(command, "--allowedTools") {
			return errEnded
		}
		var m struct {
			Type    string
			ID      string `json:"request_id"`
			Request struct{ Subtype string }
		}
		if dec.Decode(&m) != nil || m.Type != "control_request" || m.Request.Subtype != "initialize" {
			return errEnded
		}
		rows := []object{{"value": "sonnet", "resolvedModel": "claude-sonnet-fixture", "displayName": "Sonnet"}, {"value": "bad id"}, {"value": "opus[1m]", "displayName": "Opus"}}
		enc.Encode(object{"type": "control_response", "response": object{"subtype": "success", "request_id": m.ID, "response": object{"models": rows}}})
	} else {
		for _, method := range []string{"initialize", "initialized", "model/list", "model/list"} {
			var m struct {
				ID     int
				Method string
				Params struct {
					Cursor        string
					IncludeHidden bool
				}
			}
			if dec.Decode(&m) != nil || m.Method != method || m.Params.IncludeHidden {
				return errEnded
			}
			if method == "initialized" {
				continue
			}
			result := object{}
			if method == "model/list" {
				if m.ID == 2 {
					result["data"] = []object{{"model": "astra", "displayName": "Astra", "isDefault": true}, {"model": "secret", "hidden": true}}
					result["nextCursor"] = "second"
				} else {
					if m.Params.Cursor != "second" {
						return errEnded
					}
					result["data"] = []object{{"model": "astra"}, {"model": "invalid id"}, {"id": "sol", "displayName": "bad\nname"}}
				}
			}
			enc.Encode(object{"id": m.ID, "result": result})
		}
	}
	<-ctx.Done()
	return nil
}

func TestModelDiscovery(t *testing.T) {
	for provider, want := range map[string][]ModelChoice{
		"claude": {{"sonnet", "Sonnet · claude-sonnet-fixture", false}, {"opus[1m]", "Opus", false}},
		"codex":  {{"astra", "Astra", true}, {"sol", "sol", false}},
	} {
		ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
		got, err := ListModels(ctx, provider, modelProbe{})
		cancel()
		if err != nil || !slices.Equal(got, want) {
			t.Fatalf("%s discovery failed: %v, %v", provider, got, err)
		}
	}
	if _, err := ListModels(t.Context(), "unknown", nil); err == nil {
		t.Fatal("accepted unknown provider")
	}
}
