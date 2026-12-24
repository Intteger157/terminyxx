package connection

import "sync"

// outputPipe carries terminal output from a session to the UI: secret
// masking, recording and the lock gate, in that order. SSH shells and the raw
// Telnet/serial streams share it so they behave the same.
type outputPipe struct {
	closed func()
	emit   func(string)
	masker *OutputMasker
}

func newOutputPipe(emitter EventEmitter, connID string, opts ptyOptions) *outputPipe {
	p := &outputPipe{}
	send := func(size int, deliver func()) {
		if opts.gate == nil {
			deliver()
			return
		}
		opts.gate.Send(connID, size, deliver)
	}
	p.closed = func() {
		send(0, func() { emitter.Emit("terminal:closed:" + connID) })
	}

	var emitMu sync.Mutex
	raw := func(s string) {
		// Record what the terminal shows (after masking), not what the server sent.
		if opts.recorder != nil {
			if r := opts.recorder(); r != nil {
				r.Output(s)
			}
		}
		if opts.output != nil {
			opts.output.wait()
		}
		send(len(s), func() {
			if opts.output == nil {
				emitter.Emit("terminal:output:"+connID, s)
			} else if !opts.output.write(s) {
				emitter.Emit("terminal:output:"+connID, s, opts.output.generation)
			}
		})
	}
	if opts.mask != nil {
		p.masker = NewOutputMasker(opts.mask, raw)
	}
	p.emit = func(s string) {
		if p.masker != nil {
			p.masker.Write(s) // serialized by the masker's own lock
			return
		}
		emitMu.Lock()
		raw(s)
		emitMu.Unlock()
	}
	return p
}

// flush releases text the masker was holding back.
func (p *outputPipe) flush() {
	if p.masker != nil {
		p.masker.Flush()
	}
}
