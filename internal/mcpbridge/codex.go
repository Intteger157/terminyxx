package mcpbridge

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"strconv"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type rpcEvent struct {
	ID     json.RawMessage
	Method string
	Error  json.RawMessage
	Result struct {
		Model  string
		Config *struct {
			MCPServers map[string]struct{} `json:"mcp_servers"`
		}
		Thread struct {
			ID        string
			Ephemeral *bool
		}
		Turn struct{ ID string }
	}
	Params struct {
		ThreadID, TurnID, Tool string
		Arguments              json.RawMessage
		Item                   struct{ Type, Text, Phase string }
		Turn                   struct{ ID, Status string }
		TokenUsage             struct {
			Last               struct{ TotalTokens int64 }
			ModelContextWindow int64
		}
	}
}

func (s *Session) rpc(method string, params object) error {
	s.seq++
	return s.write(object{"method": method, "id": s.seq, "params": params})
}

var serverName = regexp.MustCompile(`^[a-zA-Z0-9_-]+$`)

func (s *Session) initializeCodex() error {
	return s.rpc("initialize", object{"clientInfo": object{"name": "terminyxx", "version": "1.0.0"}, "capabilities": object{"experimentalApi": true}})
}

func (s *Session) startCodex(ctx context.Context) error {
	list, err := s.client.ListTools(ctx, nil)
	if err != nil {
		return err
	}
	var tools []object
	for _, tool := range list.Tools {
		tools = append(tools, object{"type": "function", "name": tool.Name, "description": tool.Description, "inputSchema": tool.InputSchema})
	}
	if err = s.initializeCodex(); err != nil {
		return err
	}
	for {
		var msg rpcEvent
		if err = s.next(ctx, &msg); err != nil {
			return err
		}
		if msg.Method != "" {
			if len(msg.ID) > 0 {
				return errEnded
			}
			continue
		}
		if string(msg.ID) != strconv.Itoa(s.seq) {
			continue
		}
		if msg.Error != nil {
			return errors.New("Codex could not start or resume this chat. Check the CLI version and session history")
		}
		if s.seq == 1 {
			if err = s.write(object{"method": "initialized"}); err != nil {
				return err
			}
			if s.persistent {
				if err = s.rpc("config/read", object{"includeLayers": false, "excludeOrigins": true}); err != nil {
					return err
				}
				continue
			}
		}
		if s.seq == 1 || s.persistent && s.seq == 2 {
			params := object{"approvalPolicy": "never", "sandbox": "read-only", "baseInstructions": "You are a terminal assistant. Only use the provided tools.", "developerInstructions": instructions}
			if s.persistent {
				// isolatedDynamicTools only supports ephemeral threads. Disable
				// configured MCP servers explicitly for both start and resume.
				if msg.Result.Config == nil {
					return errEnded
				}
				config := object{"web_search": "disabled", "features.multi_agent": false,
					"features.view_image": false, "features.goals": false, "features.image_generation": false,
					"features.shell_tool": false, "features.hooks": false, "features.plugins": false, "features.apps": false}
				for name := range msg.Result.Config.MCPServers {
					if !serverName.MatchString(name) {
						return errors.New("cannot isolate the configured Codex MCP servers")
					}
					config["mcp_servers."+name+".enabled"] = false
				}
				params["config"] = config
			} else {
				params["isolatedDynamicTools"] = true
			}
			method := "thread/start"
			if s.thread != "" {
				method = "thread/resume"
				params["threadId"], params["excludeTurns"] = s.thread, true
			} else {
				params["dynamicTools"], params["ephemeral"] = tools, !s.persistent
				params["environments"], params["selectedCapabilityRoots"] = []string{}, []string{}
			}
			if err = s.rpc(method, params); err != nil {
				return err
			}
			continue
		}
		thread := msg.Result.Thread
		if thread.Ephemeral == nil || *thread.Ephemeral == s.persistent || thread.ID == "" || (s.persistent && !ValidID(thread.ID)) || (s.thread != "" && thread.ID != s.thread) {
			return errors.New("Codex did not confirm the requested session")
		}
		s.thread = msg.Result.Thread.ID
		s.info.Model = msg.Result.Model
		return nil
	}
}

func (s *Session) toolCall(ctx context.Context, msg rpcEvent) error {
	p := msg.Params
	if msg.Method != "item/tool/call" || p.ThreadID != s.thread || p.TurnID != s.turn || s.turn == "" {
		return s.write(object{"id": msg.ID, "error": object{"code": -32601, "message": "Request unavailable"}})
	}
	success, text := false, "Tool unavailable"
	if ctx.Err() == nil && len(p.Arguments) <= 32<<10 {
		reply, err := s.client.CallTool(ctx, &mcp.CallToolParams{Name: p.Tool, Arguments: p.Arguments})
		if err == nil && len(reply.Content) > 0 {
			if result, ok := reply.Content[0].(*mcp.TextContent); ok {
				text = result.Text
				success = !reply.IsError
			}
		}
	}
	return s.write(object{"id": msg.ID, "result": object{"success": success, "contentItems": []object{{"type": "inputText", "text": text}}}})
}

func (s *Session) codexTurn(ctx context.Context, text, model string) (string, error) {
	compact := text == "/compact"
	method := "turn/start"
	params := object{"threadId": s.thread}
	if compact {
		method = "thread/compact/start"
	} else {
		if s.persistent {
			params["environments"] = []string{}
		}
		params["input"] = []object{{"type": "text", "text": text}}
		if model != "" {
			params["model"] = model
		}
	}
	if err := s.rpc(method, params); err != nil {
		return "", err
	}
	requestID := strconv.Itoa(s.seq)
	s.turn = ""
	var answer string
	read := ctx
	for {
		var msg rpcEvent
		if err := s.next(read, &msg); err != nil {
			if ctx.Err() != nil && read == ctx && s.turn != "" {
				if err = s.rpc("turn/interrupt", object{"threadId": s.thread, "turnId": s.turn}); err != nil {
					return "", err
				}
				var stop context.CancelFunc
				read, stop = context.WithTimeout(s.ctx, 4*time.Second)
				defer stop()
				continue
			}
			return "", err
		}
		if msg.Method == "" {
			if string(msg.ID) == requestID {
				if msg.Error != nil {
					return "", errFailed
				}
				if msg.Result.Turn.ID != "" {
					s.turn = msg.Result.Turn.ID
				}
			}
			continue
		}
		if len(msg.ID) > 0 {
			if err := s.toolCall(ctx, msg); err != nil {
				return "", err
			}
			continue
		}
		p := msg.Params
		if p.ThreadID != s.thread {
			continue
		}
		if p.TurnID != "" && p.TurnID != s.turn {
			continue
		}
		switch msg.Method {
		case "turn/started":
			s.turn = p.Turn.ID
		case "thread/tokenUsage/updated":
			s.info.Used, s.info.Limit = p.TokenUsage.Last.TotalTokens, p.TokenUsage.ModelContextWindow
		case "item/completed":
			if p.Item.Type == "agentMessage" {
				answer = p.Item.Text
			}
		case "turn/completed":
			if p.Turn.ID != s.turn || s.turn == "" {
				continue
			}
			if p.Turn.Status != "completed" {
				return "", errFailed
			}
			if compact {
				s.info.Used, s.info.Limit = 0, 0
				return "Context compacted.", nil
			}
			if model != "" {
				s.info.Model = model
			}
			return answer, nil
		}
	}
}
