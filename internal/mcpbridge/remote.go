package mcpbridge

import (
	"context"
	"errors"
	"strings"
)

type RemoteCLI interface {
	RunCLI(ctx context.Context, command, input string, limit int) (string, error)
}

// Use the same non-interactive PATH for discovery and execution. Do not
// source interactive startup scripts or copy local credentials to the host.
const remotePath = `export PATH="$PATH:$HOME/.local/bin:$HOME/.npm-global/bin:/opt/homebrew/bin:/usr/local/bin"
`

const probe = remotePath + `for cli in codex claude; do
  if command -v "$cli" >/dev/null 2>&1; then echo "terminyxx:$cli"; fi
done
echo terminyxx:done`

const launch = remotePath + `umask 077
dir=$(mktemp -d /tmp/terminyxx-chat.XXXXXXXXXX) || exit 1
trap 'rmdir "$dir" 2>/dev/null || true' EXIT
cd "$dir" || exit 1
IFS= read -r TERMINYXX_MCP_TOKEN || exit 1
export TERMINYXX_MCP_TOKEN
export NO_PROXY="127.0.0.1,${NO_PROXY:-}" no_proxy="127.0.0.1,${no_proxy:-}"
"$@"`

// Only fixed scripts and application-generated CLI arguments go through
// the SSH command string. The session token and user text travel on stdin.
func remoteCommand(script string, args ...string) string {
	quote := func(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }
	cmd := "sh -c " + quote(script) + " sh"
	for _, arg := range args {
		cmd += " " + quote(arg)
	}
	return cmd
}

func RemoteProviders(ctx context.Context, remote RemoteCLI) ([]string, error) {
	out, err := remote.RunCLI(ctx, remoteCommand(probe), "", 4096)
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err != nil || !strings.Contains("\n"+out, "\nterminyxx:done\n") {
		return nil, errors.New("cannot check remote agents. Remote requires SSH exec and a POSIX shell")
	}
	found := []string{}
	for _, provider := range []string{"codex", "claude"} {
		if strings.Contains("\n"+out, "\nterminyxx:"+provider+"\n") {
			found = append(found, provider)
		}
	}
	return found, nil
}
