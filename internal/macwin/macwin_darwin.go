//go:build darwin

package macwin

/*
#cgo CFLAGS: -x objective-c
#cgo LDFLAGS: -framework Cocoa
#include <stdint.h>

void installFullscreenFix(uintptr_t callback);
*/
import "C"

import "runtime/cgo"

func installFullscreenFix(onChange func(bool)) {
	// Like the notification observers, this handle lives for the app's lifetime.
	C.installFullscreenFix(C.uintptr_t(cgo.NewHandle(onChange)))
}

//export reportFullscreenChange
func reportFullscreenChange(callback C.uintptr_t, fullscreen C.int) {
	cgo.Handle(callback).Value().(func(bool))(fullscreen != 0)
}
