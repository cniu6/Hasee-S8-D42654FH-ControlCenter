//go:build windows

package process

import "syscall"

// HiddenSysProcAttr returns SysProcAttr that hides child console windows.
func HiddenSysProcAttr() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000}
}
