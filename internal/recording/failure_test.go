package recording

import (
	"bufio"
	"errors"
	"os"
	"strings"
	"testing"
	"time"
)

type failedWriter struct{}

func (failedWriter) Write([]byte) (int, error) {
	return 0, errors.New("private file system details")
}

func TestRecordingHeaderFailure(t *testing.T) {
	f, err := os.CreateTemp(t.TempDir(), "*.cast")
	if err != nil {
		t.Fatal(err)
	}
	r := &Recorder{f: f, w: bufio.NewWriter(failedWriter{}), start: time.Now(), path: f.Name()}
	if err := r.writeHeader("fixture", 80, 24); err != ErrWrite {
		t.Fatal("expected a safe header error")
	}
	if _, ok := active.Load(r.path); ok || !r.closed {
		t.Fatal("failed header left an active recorder")
	}
	if _, err := os.Stat(r.path); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("failed header left a broken recording")
	}
}

func TestRecordingStopsOnce(t *testing.T) {
	for _, mode := range []string{"write", "flush", "resize", "limit", "close"} {
		t.Run(mode, func(t *testing.T) {
			dir := t.TempDir()
			want := ErrWrite
			if mode == "limit" {
				want = ErrLimit
			}
			calls := 0
			r, name, err := StartWithNotify(dir, "fixture", 80, 24, func(rec *Recorder, err error) {
				calls++
				if _, ok := active.Load(rec.path); ok || err != want || rec.Finish() != want {
					t.Fatal("failure was not finalized before notification")
				}
			})
			if err != nil {
				t.Fatal(err)
			}
			defer r.Close()
			r.Output("preserve")
			switch mode {
			case "limit":
				r.bytes = maxBytes
				r.Output("over limit")
			case "close":
				if err := r.f.Close(); err != nil {
					t.Fatal(err)
				}
				r.Close()
			default:
				r.w = bufio.NewWriterSize(failedWriter{}, 256)
				switch mode {
				case "write":
					r.Output(strings.Repeat("x", 1024))
				case "flush":
					r.Output("short")
				case "resize":
					r.Resize(100, 30)
				}
			}
			r.Output("ignored")
			if !r.closed || calls != 1 || r.Finish() != want {
				t.Fatal("incorrect stop state")
			}
			rec, err := Read(dir, name)
			if err != nil || len(rec.Events) != 1 || rec.Events[0].Data != "preserve" {
				t.Fatal("previous recording data lost")
			}
		})
	}
}
