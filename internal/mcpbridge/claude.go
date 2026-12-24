package mcpbridge

import (
	"context"
	"strconv"
	"time"
)

type claudeEvent struct {
	Type, Subtype, Result, Model string
	SessionID                    string `json:"session_id"`
	IsError                      bool   `json:"is_error"`
	RequestID                    string `json:"request_id"`
	Response                     struct {
		Subtype  string
		ID       string `json:"request_id"`
		Response struct {
			Models                               []struct{ Value, DisplayName, ResolvedModel string }
			TotalTokens, MaxTokens, RawMaxTokens int64
			Model                                string
		}
	}
	Message struct {
		Model string
		Usage struct {
			Input      int64 `json:"input_tokens"`
			CacheRead  int64 `json:"cache_read_input_tokens"`
			CacheWrite int64 `json:"cache_creation_input_tokens"`
			Output     int64 `json:"output_tokens"`
		}
	}
	ModelUsage map[string]struct{ ContextWindow int64 }
}

func (s *Session) sendControl(request object) error {
	s.seq++
	return s.write(object{"type": "control_request", "request_id": strconv.Itoa(s.seq), "request": request})
}

func (s *Session) nextClaude(ctx context.Context) (claudeEvent, error) {
	for {
		var msg claudeEvent
		if err := s.next(ctx, &msg); err != nil {
			return msg, err
		}
		if msg.Type != "control_request" {
			return msg, nil
		}
		// Permission prompts for our two tools go through the MCP server.
		// Do not approve any other request on the CLI control channel.
		if err := s.write(object{"type": "control_response", "response": object{"subtype": "error", "request_id": msg.RequestID, "error": "Request unavailable"}}); err != nil {
			return msg, err
		}
	}
}

func (s *Session) control(ctx context.Context, request object) (claudeEvent, error) {
	if err := s.sendControl(request); err != nil {
		return claudeEvent{}, err
	}
	for {
		msg, err := s.nextClaude(ctx)
		if err != nil {
			return msg, err
		}
		if msg.Type == "control_response" && msg.Response.ID == strconv.Itoa(s.seq) {
			if msg.Response.Subtype != "success" {
				return msg, errFailed
			}
			return msg, nil
		}
	}
}

func (s *Session) claudeTurn(ctx context.Context, text, model string) (string, error) {
	if model != "" && model != s.info.Model {
		if _, err := s.control(ctx, object{"subtype": "set_model", "model": model}); err != nil {
			return "", err
		}
		s.info.Model = model
	}
	if err := s.write(object{"type": "user", "message": object{"role": "user", "content": text}, "parent_tool_use_id": nil}); err != nil {
		return "", err
	}
	read := ctx
	compacted := false
	var last int64
	for {
		msg, err := s.nextClaude(read)
		if err != nil {
			if ctx.Err() != nil && read == ctx {
				if err = s.sendControl(object{"subtype": "interrupt"}); err != nil {
					return "", err
				}
				var stop context.CancelFunc
				read, stop = context.WithTimeout(s.ctx, 4*time.Second)
				defer stop()
				continue
			}
			return "", err
		}
		if s.persistent && (msg.Type == "result" || msg.Type == "system" && msg.Subtype == "init") && msg.SessionID != s.thread {
			return "", errEnded
		}
		switch msg.Type {
		case "system":
			if msg.Subtype == "init" {
				s.info.Model = msg.Model
			}
			if msg.Subtype == "compact_boundary" {
				compacted = true
			}
		case "assistant":
			u := msg.Message.Usage
			last = u.Input + u.CacheRead + u.CacheWrite + u.Output
			if msg.Message.Model != "" {
				s.info.Model = msg.Message.Model
			}
		case "result":
			if msg.IsError || msg.Subtype != "success" || ctx.Err() != nil {
				return "", errFailed
			}
			s.info.Used, s.info.Limit = last, msg.ModelUsage[s.info.Model].ContextWindow
			if compacted || last == 0 {
				s.info.Used, s.info.Limit = 0, 0
			}
			// modelUsage is cumulative. Prefer the CLI's current context summary.
			query, stop := context.WithTimeout(ctx, 3*time.Second)
			usage, err := s.control(query, object{"subtype": "get_context_usage", "detail": "summary"})
			stop()
			if err == nil {
				v := usage.Response.Response
				if v.MaxTokens > 0 {
					s.info.Used, s.info.Limit = v.TotalTokens, v.MaxTokens
					if v.RawMaxTokens > 0 {
						s.info.Limit = v.RawMaxTokens
					}
				}
			}
			if compacted && text == "/compact" {
				return "Context compacted.", nil
			}
			return msg.Result, nil
		}
	}
}
