package mcpbridge

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

const fixtureID = "41510000-0000-4000-8000-000000000001"

func TestRemoteHistory(t *testing.T) {
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("requires POSIX shell")
	}
	t.Setenv("CODEX_HOME", "")
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	shell := remoteShell{t.TempDir(), sh}
	for _, tc := range []struct{ name, path, log string }{
		{"codex", ".codex/sessions/2026/01/01/rollout-test-" + fixtureID + ".jsonl", `partial
{"type":"response_item","payload":{"role":"user","content":[{"type":"input_text","text":"internal"}]}}
{"type":"event_msg","payload":{"type":"item_completed","item":{"type":"UserMessage","content":[{"type":"text","text":"hello"}]}}}
{"type":"event_msg","payload":{"type":"item_completed","item":{"type":"AgentMessage","content":[{"type":"Text","text":"reply"}]}}}
{"type":"event_msg","payload":{"type":"item_completed","item":{"type":"Reasoning","content":[{"type":"Text","text":"internal"}]}}}`},
		{"claude", ".claude/projects/name with spaces/" + fixtureID + ".jsonl", `{"type":"user","message":{"content":"hello"}}
{"type":"user","message":{"content":[{"type":"tool_result","text":"internal"}]}}
{"type":"user","isMeta":true,"message":{"content":"internal"}}
{"type":"assistant","message":{"content":[{"type":"thinking","text":"internal"},{"type":"text","text":"reply"}]}}`},
	} {
		path := filepath.Join(shell.dir, tc.path)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(tc.log), 0600); err != nil {
			t.Fatal(err)
		}
		var got []string
		err := RemoteMessages(t.Context(), shell, tc.name, fixtureID, func(role, text string) { got = append(got, role+" "+text) })
		if err != nil || !slices.Equal(got, []string{"user hello", "assistant reply"}) {
			t.Fatal(tc.name, "unexpected preview", err)
		}
	}
	if RemoteMessages(t.Context(), nil, "codex", "../anything", nil) == nil {
		t.Fatal("accepted invalid session path")
	}
}

type savedRemote struct {
	fakeRemote
	resuming bool
}

func (r savedRemote) RunAgentProcess(ctx context.Context, command string, in io.Reader, out io.Writer) error {
	dec, enc := json.NewDecoder(in), json.NewEncoder(out)
	if !strings.Contains(command, "app-server") {
		flag := "--session-id"
		if r.resuming {
			flag = "--resume"
		}
		if !strings.Contains(command, "'"+flag+"' '") || strings.Contains(command, "--no-session-persistence") {
			return nil
		}
		if r.resuming && !strings.Contains(command, fixtureID) {
			return nil
		}
		var secret string
		if _, err := fmt.Fscanln(in, &secret); err != nil {
			return err
		}
		var req struct {
			ID string `json:"request_id"`
		}
		if dec.Decode(&req) != nil {
			return nil
		}
		enc.Encode(object{"type": "control_response", "response": object{"subtype": "success", "request_id": req.ID}})
	} else {
		for {
			var req struct {
				ID     int
				Method string
				Params struct {
					ThreadID     string
					Config       object
					DynamicTools []object
					Ephemeral    bool
					Sandbox      string
				}
			}
			if err := dec.Decode(&req); err != nil {
				return err
			}
			result := object{}
			switch req.Method {
			case "initialize":
			case "initialized":
				continue
			case "config/read":
				result["config"] = object{"mcp_servers": object{"other": object{}}}
			case "thread/resume", "thread/start":
				p := req.Params
				if p.Config["mcp_servers.other.enabled"] != false || p.Config["features.view_image"] != false || p.Sandbox != "read-only" || p.Ephemeral {
					return nil
				}
				if r.resuming != (req.Method == "thread/resume") || r.resuming && p.ThreadID != fixtureID || !r.resuming && len(p.DynamicTools) != 2 {
					return nil
				}
				result["thread"] = object{"id": fixtureID, "ephemeral": false}
			default:
				return nil
			}
			enc.Encode(object{"id": req.ID, "result": result})
			if strings.HasPrefix(req.Method, "thread/") {
				break
			}
		}
	}
	<-ctx.Done()
	return nil
}

func TestRemotePersistAndResume(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	term := &testTerminal{closed: make(chan struct{})}
	for _, name := range []string{"codex", "claude"} {
		for _, resume := range []string{"", fixtureID} {
			s, err := StartRemoteSession(ctx, ctx, name, term, nil, savedRemote{resuming: resume != ""}, resume)
			if err != nil {
				t.Fatal(name, err)
			}
			if !ValidID(s.RemoteID()) || resume != "" && s.RemoteID() != resume {
				t.Fatal("wrong native session ID")
			}
			s.Close()
		}
	}
}

func TestDeleteRemoteHistory(t *testing.T) {
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("requires POSIX shell")
	}
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	shell := remoteShell{t.TempDir(), sh}
	put := func(path, contents string) string {
		file := filepath.Join(shell.dir, path)
		if err := os.MkdirAll(filepath.Dir(file), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(contents), 0700); err != nil {
			t.Fatal(err)
		}
		return file
	}
	put("bin/codex", "#!/bin/sh\n[ \"$#\" = 3 ] && [ \"$1\" = delete ] && [ \"$2\" = --force ] && [ \"$3\" = "+fixtureID+" ]\n")
	if err := DeleteRemoteHistory(t.Context(), shell, "codex", fixtureID); err != nil {
		t.Fatal(err)
	}
	if DeleteRemoteHistory(t.Context(), nil, "claude", "../other") == nil {
		t.Fatal("unvalidated deletion ID")
	}
	if DeleteRemoteHistory(t.Context(), nil, "unknown", fixtureID) == nil {
		t.Fatal("unvalidated provider")
	}
	target := put(".claude/projects/project with spaces/"+fixtureID+".jsonl", "target")
	neighbor := put(".claude/projects/project with spaces/other.jsonl", "neighbor")
	if err := DeleteRemoteHistory(t.Context(), shell, "claude", fixtureID); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(target); !os.IsNotExist(err) {
		t.Fatal("target retained")
	}
	if err := DeleteRemoteHistory(t.Context(), shell, "claude", fixtureID); err == nil {
		t.Fatal("unconfirmed deletion")
	}
	put(".claude/projects/project with spaces/"+fixtureID+".jsonl", "target")
	duplicate := put(".claude/projects/second/"+fixtureID+".jsonl", "duplicate")
	if err := DeleteRemoteHistory(t.Context(), shell, "claude", fixtureID); err == nil {
		t.Fatal("ambiguous deletion")
	}
	for _, file := range []string{neighbor, target, duplicate} {
		if _, err := os.Stat(file); err != nil {
			t.Fatal("unexpected file removed", err)
		}
	}
}
