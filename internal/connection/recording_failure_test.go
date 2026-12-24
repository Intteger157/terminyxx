package connection

import (
	"sync/atomic"
	"testing"

	"terminyxx/internal/recording"
)

func TestRecordingStopNotification(t *testing.T) {
	for _, tc := range []struct {
		err    error
		reason string
	}{{recording.ErrWrite, "write-error"}, {recording.ErrLimit, "limit"}} {
		t.Run(tc.reason, func(t *testing.T) {
			var slot atomic.Pointer[recording.Recorder]
			rec := newRecorder()
			old, next := new(recording.Recorder), new(recording.Recorder)
			slot.Store(old)
			stop := recordingStopped(&slot, rec, "tab")
			stop(old, tc.err)
			if slot.Load() != nil || !rec.hasReason("recording:stopped", "tab", tc.reason) {
				t.Fatal("recording still active or missing status")
			}
			slot.Store(next)
			stop(old, tc.err)
			if slot.Load() != next || len(rec.events) != 1 || len(rec.events[0].data) != 2 {
				t.Fatal("stale callback changed the new recording or exposed extra data")
			}
		})
	}
}

func TestRecordingStopDoesNotReportMissingFileSaved(t *testing.T) {
	rec := newRecorder()
	m := NewConnectionManager(rec, nil)
	m.SetRecordingsDir(t.TempDir())
	m.streams["stream"] = &streamConn{id: "stream", emitter: rec}
	must(t, m.StopRecording("stream"))
	if len(rec.events) != 0 {
		t.Fatal("reported success without an active recording")
	}
	_, err := m.StartRecording("stream", "fixture")
	must(t, err)
	must(t, m.StopRecording("stream"))
	if m.IsRecording("stream") || !rec.hasReason("recording:stopped", "stream", "saved") {
		t.Fatal("missing successful stop")
	}
}
