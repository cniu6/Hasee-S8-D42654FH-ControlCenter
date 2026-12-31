//go:build windows

package instance

import (
	"fmt"
	"syscall"
	"unsafe"
)

const (
	DefaultMutexName         = `Global\ShenzhouFan_SingleInstance`
	DefaultShutdownEventName = `Global\ShenzhouFan_Shutdown`

	errorAlreadyExists = 183
	eventModifyState   = 0x0002
	synchronize        = 0x00100000
	infinite           = 0xFFFFFFFF
)

var (
	kernel32                 = syscall.NewLazyDLL("kernel32.dll")
	advapi32                 = syscall.NewLazyDLL("advapi32.dll")
	procCreateMutexW         = kernel32.NewProc("CreateMutexW")
	procCreateEventW         = kernel32.NewProc("CreateEventW")
	procOpenEventW           = kernel32.NewProc("OpenEventW")
	procSetEvent             = kernel32.NewProc("SetEvent")
	procWaitForSingleObject  = kernel32.NewProc("WaitForSingleObject")
	procCloseHandle          = kernel32.NewProc("CloseHandle")
	procLocalFree            = kernel32.NewProc("LocalFree")
	procConvertStringSDToSDW = advapi32.NewProc("ConvertStringSecurityDescriptorToSecurityDescriptorW")
)

// crossSessionSDDL grants SYSTEM, Administrators, and Owner full control, and
// Authenticated Users SYNCHRONIZE | EVENT_MODIFY_STATE (0x00100002), so
// Session 0 SYSTEM and Session 1 elevated Administrator share Global\ IPC objects.
const crossSessionSDDL = "D:(A;;GA;;;SY)(A;;GA;;;BA)(A;;GA;;;OW)(A;;0x00100002;;;AU)"

type securityAttributes struct {
	Length             uint32
	SecurityDescriptor uintptr
	InheritHandle      uint32
}

func newCrossSessionSA() (*securityAttributes, func()) {
	p, err := syscall.UTF16PtrFromString(crossSessionSDDL)
	if err != nil {
		return nil, func() {}
	}
	var sd uintptr
	ok, _, _ := procConvertStringSDToSDW.Call(uintptr(unsafe.Pointer(p)), 1 /* SDDL_REVISION_1 */, uintptr(unsafe.Pointer(&sd)), 0)
	if ok == 0 || sd == 0 {
		return nil, func() {}
	}
	sa := &securityAttributes{
		Length:             uint32(unsafe.Sizeof(securityAttributes{})),
		SecurityDescriptor: sd,
		InheritHandle:      0,
	}
	return sa, func() {
		procLocalFree.Call(sd)
	}
}

type Guard struct{ handle syscall.Handle }

func Acquire(name string) (*Guard, bool, error) {
	p, err := syscall.UTF16PtrFromString(name)
	if err != nil {
		return nil, false, err
	}
	sa, cleanup := newCrossSessionSA()
	defer cleanup()
	r, _, e := procCreateMutexW.Call(uintptr(unsafe.Pointer(sa)), 0, uintptr(unsafe.Pointer(p)))
	if r == 0 {
		return nil, false, fmt.Errorf("CreateMutexW(%s): %w", name, e)
	}
	if errno, ok := e.(syscall.Errno); ok && errno == errorAlreadyExists {
		procCloseHandle.Call(r)
		return nil, false, nil
	}
	return &Guard{handle: syscall.Handle(r)}, true, nil
}

func (g *Guard) Release() {
	if g != nil && g.handle != 0 {
		procCloseHandle.Call(uintptr(g.handle))
		g.handle = 0
	}
}

type ShutdownListener struct {
	handle syscall.Handle
	done   chan struct{}
}

func NewShutdownListener(name string) (*ShutdownListener, error) {
	p, err := syscall.UTF16PtrFromString(name)
	if err != nil {
		return nil, err
	}
	sa, cleanup := newCrossSessionSA()
	defer cleanup()
	r, _, e := procCreateEventW.Call(uintptr(unsafe.Pointer(sa)), 1, 0, uintptr(unsafe.Pointer(p)))
	if r == 0 {
		return nil, fmt.Errorf("CreateEventW(%s): %w", name, e)
	}
	sl := &ShutdownListener{handle: syscall.Handle(r), done: make(chan struct{})}
	go func() {
		procWaitForSingleObject.Call(r, infinite)
		close(sl.done)
	}()
	return sl, nil
}

func (s *ShutdownListener) Done() <-chan struct{} { return s.done }

func (s *ShutdownListener) Close() {
	if s != nil && s.handle != 0 {
		procSetEvent.Call(uintptr(s.handle))
		procCloseHandle.Call(uintptr(s.handle))
		s.handle = 0
	}
}

func SignalShutdown(name string) error {
	p, err := syscall.UTF16PtrFromString(name)
	if err != nil {
		return err
	}
	r, _, e := procOpenEventW.Call(eventModifyState|synchronize, 0, uintptr(unsafe.Pointer(p)))
	if r == 0 {
		return fmt.Errorf("OpenEventW(%s): %w", name, e)
	}
	defer procCloseHandle.Call(r)
	ok, _, e := procSetEvent.Call(r)
	if ok == 0 {
		return fmt.Errorf("SetEvent(%s): %w", name, e)
	}
	return nil
}
