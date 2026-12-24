package mcpbridge

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
)

// Only inspect the exact bookmarked UUID. Never enumerate unrelated CLI chats
// or forward raw session records (tool results, reasoning, system prompts).
const readLog = `case "$1" in
 codex) set -- "${CODEX_HOME:-$HOME/.codex}"/sessions/????/??/??/rollout-*-"$2".jsonl ;;
 claude) set -- "${CLAUDE_CONFIG_DIR:-$HOME/.claude}"/projects/*/"$2".jsonl ;;
 *) exit 1 ;;
esac
[ "$#" = 1 ] && [ -f "$1" ] && [ ! -L "$1" ] || exit 1
tail -c 1048576 < "$1"`

// Codex owns an index as well as rollouts. Let it delete the thread by
// UUID. Claude's project-wide purge is unsafe for a single conversation.
const deleteLog = remotePath + `case "$1" in
 codex)
   codex delete --force "$2" </dev/null >/dev/null || exit 1
   ;;
 claude)
   root="${CLAUDE_CONFIG_DIR:-$HOME/.claude}/projects"
   case "$root" in /*) ;; *) exit 1 ;; esac
   [ ! -L "$root" ] && cd -P "$root" || exit 1
   set -- ./*/"$2".jsonl
   [ "$#" = 1 ] && [ -f "$1" ] && [ ! -L "$1" ] && [ ! -L "${1%/*}" ] || exit 1
   rm "$1" </dev/null && [ ! -e "$1" ] && [ ! -L "$1" ] || exit 1
   ;;
 *) exit 1 ;;
esac
printf 'terminyxx:deleted\n'`

func DeleteRemoteHistory(ctx context.Context, remote RemoteCLI, provider, id string) error {
	if !ValidID(id) || (provider != "codex" && provider != "claude") {
		return errors.New("invalid remote chat")
	}
	out, err := remote.RunCLI(ctx, remoteCommand(deleteLog, provider, id), "", 4096)
	if err != nil || !strings.HasSuffix("\n"+out, "\nterminyxx:deleted\n") {
		if provider == "codex" {
			return errors.New("could not confirm deletion on the SSH host. Check the connection and that Codex supports 'codex delete'")
		}
		return errors.New("could not confirm deletion on the SSH host. Check the connection, Claude session file and permissions")
	}
	return nil
}

type historyItem struct {
	Type    string
	Content json.RawMessage
}

func (h historyItem) text() string {
	var text string
	if json.Unmarshal(h.Content, &text) == nil {
		return text
	}
	var parts []struct{ Type, Text string }
	if json.Unmarshal(h.Content, &parts) != nil {
		return ""
	}
	var lines []string
	for _, p := range parts {
		if strings.EqualFold(p.Type, "text") {
			lines = append(lines, p.Text)
		}
	}
	return strings.Join(lines, "\n")
}

func RemoteMessages(ctx context.Context, remote RemoteCLI, provider, id string, emit func(string, string)) error {
	if !ValidID(id) || (provider != "codex" && provider != "claude") {
		return errors.New("invalid remote chat")
	}
	raw, err := remote.RunCLI(ctx, remoteCommand(readLog, provider, id), "", 1<<20)
	if err != nil {
		return errors.New("cannot read the saved CLI session on this host. It may have expired or moved")
	}
	for line := range strings.SplitSeq(raw, "\n") {
		var e struct {
			Type                                  string
			IsMeta, IsSidechain, IsCompactSummary bool
			Message                               historyItem
			Payload                               struct {
				Type, Message string
				Item          historyItem
			}
		}
		if json.Unmarshal([]byte(line), &e) != nil {
			continue
		}
		var role, text string
		if provider == "claude" {
			if e.IsMeta || e.IsSidechain || e.IsCompactSummary || (e.Type != "user" && e.Type != "assistant") {
				continue
			}
			role, text = e.Type, e.Message.text()
		} else if e.Type == "event_msg" {
			p := e.Payload
			switch p.Type {
			case "item_completed":
				switch p.Item.Type {
				case "UserMessage":
					role = "user"
				case "AgentMessage":
					role = "assistant"
				default:
					continue
				}
				text = p.Item.text()
			case "user_message":
				role, text = "user", p.Message
			case "agent_message":
				role, text = "assistant", p.Message
			}
		}
		if text != "" && len(text) <= 128<<10 {
			emit(role, text)
		}
	}
	return nil
}
