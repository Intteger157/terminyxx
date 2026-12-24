package mcpbridge

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io"
	"net"
	"strings"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type RemoteProcess interface {
	RunAgentProcess(context.Context, string, io.Reader, io.Writer) error
	ListenAgent(context.Context) (net.Listener, error)
}

type Reply struct {
	Text           string `json:"text"`
	Model          string `json:"model"`
	Used           int64  `json:"used"`
	Limit          int64  `json:"limit"`
	HistoryWarning string `json:"historyWarning"`
	Stopped        bool   `json:"stopped"`
}

type object = map[string]any

// Session owns one CLI process and exactly one pinned terminal.
// The caller serializes turns. Only Close and cancellation run concurrently.
type Session struct {
	ctx             context.Context
	cancel          context.CancelFunc
	active          atomic.Pointer[turnGrant]
	provider, token string
	input           *io.PipeWriter
	lines           chan []byte
	client          *mcp.ClientSession
	thread, turn    string
	persistent      bool
	seq             int
	info            Reply
}

var errEnded = errors.New("agent session ended. Check the CLI version and login, then start a new chat")
var errFailed = errors.New("agent request failed. Check the model, sign-in and network connection")

func (s *Session) Close()                { s.cancel() }
func (s *Session) Done() <-chan struct{} { return s.ctx.Done() }

// Send EOF to the idle CLI and let it flush the transcript before deleting
// it. Closing the SSH channel immediately can race the CLI's final write.
func (s *Session) FinishRemote(ctx context.Context) error {
	defer s.Close()
	_ = s.input.Close()
	for {
		select {
		case <-s.lines:
		case <-s.Done():
			return nil
		case <-ctx.Done():
			return errors.New("could not finish the remote session. Retry deletion")
		}
	}
}

func StartSession(parent, startup context.Context, provider string, t Terminal, request Request, remote RemoteProcess) (*Session, error) {
	return startSession(parent, startup, provider, t, request, remote, false, "")
}

// StartRemoteSession resumes only a host-scoped reference retrieved from the store.
func StartRemoteSession(parent, startup context.Context, provider string, t Terminal, request Request, remote RemoteProcess, resume string) (*Session, error) {
	if remote == nil || (resume != "" && !ValidID(resume)) {
		return nil, errors.New("invalid remote agent session")
	}
	return startSession(parent, startup, provider, t, request, remote, true, resume)
}

func ValidID(id string) bool {
	u, err := uuid.Parse(id)
	return err == nil && u != uuid.Nil && u.String() == id
}

func (s *Session) RemoteID() string {
	if !s.persistent {
		return ""
	}
	return s.thread
}

func startSession(parent, startup context.Context, provider string, t Terminal, request Request, remote RemoteProcess, persistent bool, resume string) (*Session, error) {
	if provider != "codex" && provider != "claude" {
		return nil, errors.New("invalid agent")
	}
	if err := t.Check(); err != nil {
		return nil, err
	}
	life, cancel := context.WithCancel(parent)
	s := &Session{persistent: persistent, thread: resume, ctx: life, cancel: cancel, provider: provider, lines: make(chan []byte, 8)}
	stop := context.AfterFunc(startup, cancel)
	defer stop()
	ok := false
	defer func() {
		if !ok {
			cancel()
		}
	}()
	go func() {
		select {
		case <-t.Done():
			cancel()
		case <-life.Done():
		}
	}()
	var url string
	tools := Permissions{Read: "ask", Commands: "ask"}
	if provider == "codex" {
		// Forward dynamic tool calls to the MCP server without exposing a port.
		a, b := mcp.NewInMemoryTransports()
		server, err := toolServer(life, tools, t, request, &s.active).Connect(life, a, nil)
		if err != nil {
			return nil, err
		}
		context.AfterFunc(life, func() { server.Close() })
		s.client, err = mcp.NewClient(&mcp.Implementation{Name: "terminyxx", Version: "1"}, nil).Connect(life, b, nil)
		if err != nil {
			return nil, err
		}
		context.AfterFunc(life, func() { s.client.Close() })
	} else {
		if persistent && resume == "" {
			s.thread = uuid.NewString()
		}
		s.token = rand.Text() + rand.Text()
		listen := func(context.Context) (net.Listener, error) { return net.Listen("tcp4", "127.0.0.1:0") }
		if remote != nil {
			listen = remote.ListenAgent
		}
		e, err := openOn(life, listen, sha256.Sum256([]byte(s.token)), tools, t, request, &s.active)
		if err != nil {
			return nil, err
		}
		url = e.URL
		context.AfterFunc(e.Context, cancel)
	}
	s.startProcess(remote, url, resume != "")
	if provider == "codex" {
		if err := s.startCodex(startup); err != nil {
			return nil, err
		}
	} else if _, err := s.control(startup, object{"subtype": "initialize"}); err != nil {
		return nil, err
	}
	ok = true
	return s, nil
}

func (s *Session) startProcess(remote RemoteProcess, url string, resume bool) {
	life, cancel, provider := s.ctx, s.cancel, s.provider
	in, writer := io.Pipe()
	out, output := io.Pipe()
	s.input = writer
	context.AfterFunc(life, func() { in.Close(); writer.Close(); out.Close(); output.Close() })
	go func() {
		defer output.Close()
		if remote == nil {
			_ = runLocal(life, provider, url, s.token, in, output)
		} else {
			args := arguments(provider, url, s.thread, resume)
			cmd := remoteCommand(launch, append([]string{provider}, args...)...)
			_ = remote.RunAgentProcess(life, cmd, io.MultiReader(strings.NewReader(s.token+"\n"), in), output)
		}
	}()
	go func() {
		defer cancel()
		scanner := bufio.NewScanner(out)
		scanner.Buffer(nil, 4<<20)
		for scanner.Scan() {
			if len(scanner.Bytes()) == 0 || scanner.Bytes()[0] != '{' {
				continue
			}
			select {
			case s.lines <- append([]byte(nil), scanner.Bytes()...):
			case <-life.Done():
				return
			}
		}
	}()
}

func (s *Session) write(msg object) error {
	data, err := json.Marshal(msg)
	if err != nil {
		return err
	}
	// A broken peer may stop consuming stdin.
	timer := time.AfterFunc(10*time.Second, s.cancel)
	defer timer.Stop()
	if _, err = s.input.Write(append(data, '\n')); err != nil {
		return errEnded
	}
	return nil
}

func (s *Session) next(ctx context.Context, v any) error {
	select {
	case <-s.ctx.Done():
		return errEnded
	case <-ctx.Done():
		return ctx.Err()
	case line := <-s.lines:
		if json.Unmarshal(line, v) != nil {
			return errEnded
		}
		return nil
	}
}

// On Stop, revoke tools immediately, then drain the interruption response
// before accepting another turn. Never reuse an unsynchronized stream.
func (s *Session) Turn(ctx context.Context, text, model string, p Permissions) (Reply, error) {
	if err := ctx.Err(); err != nil {
		return Reply{}, err
	}
	if !p.Valid() || strings.TrimSpace(text) == "" {
		return Reply{}, errors.New("invalid agent request")
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	if text != "/compact" {
		s.active.Store(&turnGrant{ctx, p})
		defer s.active.Store(nil)
	}
	var reply string
	var err error
	if s.provider == "codex" {
		reply, err = s.codexTurn(ctx, text, model)
	} else {
		reply, err = s.claudeTurn(ctx, text, model)
	}
	if err != nil {
		if !errors.Is(err, errFailed) {
			s.Close()
		}
		if ctx.Err() != nil {
			return Reply{}, ctx.Err()
		}
		return Reply{}, err
	}
	if ctx.Err() != nil {
		return Reply{}, ctx.Err()
	}
	if len(reply) > 128<<10 {
		return Reply{}, errors.New("agent reply too large")
	}
	result := s.info
	if s.token != "" {
		reply = strings.ReplaceAll(reply, s.token, "[redacted]")
		result.Model = strings.ReplaceAll(result.Model, s.token, "[redacted]")
	}
	result.Text = strings.TrimSpace(reply)
	if result.Text == "" {
		return Reply{}, errFailed
	}
	return result, nil
}
