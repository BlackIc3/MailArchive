//go:build !linux && !darwin && !windows

package platform

func KeepAwake(string) func() { return func() {} }
