//go:build windows

package platform

import (
	"runtime"
	"syscall"
)

const (
	esContinuous     = 0x80000000
	esSystemRequired = 0x00000001
)

// KeepAwake prevents idle sleep while a long job runs. The execution state
// is per thread, so a locked goroutine holds it until release.
func KeepAwake(reason string) (release func()) {
	proc := syscall.NewLazyDLL("kernel32.dll").NewProc("SetThreadExecutionState")
	if proc.Find() != nil {
		return func() {}
	}
	stop := make(chan struct{})
	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		proc.Call(uintptr(esContinuous | esSystemRequired))
		<-stop
		proc.Call(uintptr(esContinuous))
	}()
	return func() { close(stop) }
}
