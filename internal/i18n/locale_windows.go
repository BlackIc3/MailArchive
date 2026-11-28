//go:build windows

package i18n

import (
	"syscall"
	"unsafe"
)

// SystemLocale returns the user's default locale name, e.g. "de-DE".
func SystemLocale() string {
	proc := syscall.NewLazyDLL("kernel32.dll").NewProc("GetUserDefaultLocaleName")
	if proc.Find() != nil {
		return ""
	}
	const localeNameMaxLength = 85
	buf := make([]uint16, localeNameMaxLength)
	r, _, _ := proc.Call(uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	if r == 0 {
		return ""
	}
	return syscall.UTF16ToString(buf)
}
