package mcpbridge

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"strconv"
	"strings"
	"unicode"
)

type ModelChoice struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Default bool   `json:"isDefault"`
}

var modelID = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._:/-]{0,127}(\[1m\])?$`)

func ValidModelID(id string) bool { return modelID.MatchString(id) }

// Probe in a short-lived process. A chat may already be streaming a turn,
// and its RPC responses must only be read by the owner of that turn.
func ListModels(ctx context.Context, provider string, remote RemoteProcess) ([]ModelChoice, error) {
	if provider != "codex" && provider != "claude" {
		return nil, errors.New("invalid agent")
	}
	life, cancel := context.WithCancel(ctx)
	defer cancel()
	s := &Session{ctx: life, cancel: cancel, provider: provider, lines: make(chan []byte, 8)}
	s.startProcess(remote, "", false)
	models := []ModelChoice{}
	seen := map[string]bool{}
	add := func(id, name string, defaultModel bool) {
		if len(models) >= 256 || !ValidModelID(id) || seen[id] {
			return
		}
		seen[id] = true
		name = strings.TrimSpace(name)
		if name == "" || len(name) > 160 || strings.IndexFunc(name, func(r rune) bool { return !unicode.IsPrint(r) }) != -1 {
			name = id
		}
		models = append(models, ModelChoice{id, name, defaultModel})
	}
	if provider == "claude" {
		response, err := s.control(ctx, object{"subtype": "initialize"})
		if err != nil {
			return nil, err
		}
		for _, row := range response.Response.Response.Models {
			name := row.DisplayName
			if ValidModelID(row.ResolvedModel) && row.ResolvedModel != row.Value {
				name += " · " + row.ResolvedModel
			}
			add(row.Value, name, row.Value == "default")
		}
		return models, nil
	}
	if err := s.initializeCodex(); err != nil {
		return nil, err
	}
	params := object{"limit": 100, "includeHidden": false}
	for {
		var msg struct {
			ID, Error json.RawMessage
			Method    string
			Result    struct {
				Data []struct {
					ID, Model, DisplayName string
					Hidden, IsDefault      bool
				}
				NextCursor string
			}
		}
		if err := s.next(ctx, &msg); err != nil {
			return nil, err
		}
		if msg.Method != "" || string(msg.ID) != strconv.Itoa(s.seq) {
			continue
		}
		if msg.Error != nil {
			return nil, errFailed
		}
		if s.seq == 1 {
			if err := s.write(object{"method": "initialized"}); err != nil {
				return nil, err
			}
		} else {
			for _, row := range msg.Result.Data {
				if row.Hidden {
					continue
				}
				id := row.Model
				if id == "" {
					id = row.ID
				}
				add(id, row.DisplayName, row.IsDefault)
			}
			if msg.Result.NextCursor == "" || s.seq >= 5 || len(models) >= 256 {
				return models, nil
			}
			params["cursor"] = msg.Result.NextCursor
		}
		if err := s.rpc("model/list", params); err != nil {
			return nil, err
		}
	}
}
