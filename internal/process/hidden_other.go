//go:build !windows

package process

import "syscall"

func HiddenSysProcAttr() *syscall.SysProcAttr { return nil }
