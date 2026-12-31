//go:build windows

package pawnio

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"shenzhou_fan/internal/process"
)

const (
	pawnDeviceType = 41394 << 16
	ioctlLoadBin   = pawnDeviceType | (0x821 << 2)
	ioctlExecute   = pawnDeviceType | (0x841 << 2)
	fnNameLength   = 32

	genericReadWrite    = 0xC0000000
	fileShareRW         = 0x00000003
	openExisting        = 3
	fileAttributeNormal = 0x80

	ecCmdPort  = 0x66
	ecDataPort = 0x62
	ecCmdRead  = 0x80
	ecCmdWrite = 0x81
	ecOBF      = 0x01
	ecIBF      = 0x02
	ecBurst    = 0x10 // Windows ACPI EC driver holds controller in burst mode
	ecSciEvt   = 0x20 // EC SCI event pending; Windows is about to query it

	ecIdleSpan      = 200 * time.Microsecond
	ecStatusTimeout = 120 * time.Millisecond
	ecStaleAfter    = 2 * time.Second
	ecMutexWaitMS   = 2000

	ecVersionStart = 0xFA
	ecVersionLen   = 6

	// LpcACPIEC.bin from PawnIO.Modules 0.2.11 (LGPL-2.1).
	moduleSHA256 = "c38fd116e7aff4d1fdb0a494e296be0a6708e5a22fc72f14587442fb7f8f7906"
)

// ErrECBusy indicates another driver (e.g. Windows ACPI battery poll) owns the EC bus.
var ErrECBusy = errors.New("EC 总线正忙（Windows ACPI 事务进行中），已安全跳过")

var (
	kernel32                = syscall.NewLazyDLL("kernel32.dll")
	procCreateFileW         = kernel32.NewProc("CreateFileW")
	procDeviceIoControl     = kernel32.NewProc("DeviceIoControl")
	procCloseHandle         = kernel32.NewProc("CloseHandle")
	procCreateMutexW        = kernel32.NewProc("CreateMutexW")
	procWaitForSingleObject = kernel32.NewProc("WaitForSingleObject")
	procReleaseMutex        = kernel32.NewProc("ReleaseMutex")
)

// ecLooksIdle checks whether port 0x66 status allows starting an EC transaction.
// The CMD bit (0x08) stays latched after Windows' last command and is ignored.
func ecLooksIdle(status byte) bool {
	return status&(ecOBF|ecIBF|ecBurst|ecSciEvt) == 0
}

type Device struct {
	handle    syscall.Handle
	mutex     syscall.Handle
	busySince time.Time
	mu        sync.Mutex
	logger    *log.Logger
}

func Open(modulePath string, logger *log.Logger) (*Device, error) {
	if logger == nil {
		logger = log.Default()
	}
	module, err := loadVerifiedModule(modulePath, moduleSHA256, "LpcACPIEC.bin")
	if err != nil {
		return nil, err
	}
	h, err := openPawnDevice(logger)
	if err != nil {
		return nil, err
	}
	if _, err := deviceIoControl(h, ioctlLoadBin, module, nil); err != nil {
		procCloseHandle.Call(uintptr(h))
		return nil, fmt.Errorf("加载 LpcACPIEC.bin 失败: %w", err)
	}
	mtx, err := openECMutex()
	if err != nil {
		procCloseHandle.Call(uintptr(h))
		return nil, err
	}
	return &Device{handle: h, mutex: mtx, logger: logger}, nil
}

func loadVerifiedModule(path, expectedSHA256, label string) ([]byte, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("读取 PawnIO 模块 %s 失败: %w", label, err)
	}
	sum := sha256.Sum256(data)
	got := hex.EncodeToString(sum[:])
	if !strings.EqualFold(got, expectedSHA256) {
		return nil, fmt.Errorf("%s 哈希校验不通过: got %s", label, got)
	}
	return data, nil
}

func openPawnDevice(logger *log.Logger) (syscall.Handle, error) {
	h, err := openPawnDeviceRaw()
	if err != nil {
		startService(logger)
		time.Sleep(400 * time.Millisecond)
		h, err = openPawnDeviceRaw()
		if err != nil {
			return 0, fmt.Errorf("打开 PawnIO 设备失败（需要管理员权限）: %w", err)
		}
	}
	return h, nil
}

func openPawnDeviceRaw() (syscall.Handle, error) {
	path, err := syscall.UTF16PtrFromString(`\\?\GLOBALROOT\Device\PawnIO`)
	if err != nil {
		return 0, err
	}
	r, _, e := procCreateFileW.Call(uintptr(unsafe.Pointer(path)), genericReadWrite, fileShareRW, 0, openExisting, fileAttributeNormal, 0)
	if syscall.Handle(r) == syscall.InvalidHandle {
		return 0, e
	}
	return syscall.Handle(r), nil
}

func startService(logger *log.Logger) {
	cmd := exec.Command("sc.exe", "start", "PawnIO")
	cmd.SysProcAttr = process.HiddenSysProcAttr()
	if out, err := cmd.CombinedOutput(); err != nil {
		logger.Printf("启动 PawnIO 服务失败: %v (%s)", err, strings.TrimSpace(process.DecodeOutput(out)))
	}
}

func openECMutex() (syscall.Handle, error) {
	name, err := syscall.UTF16PtrFromString(`Global\Access_EC`)
	if err != nil {
		return 0, err
	}
	r, _, e := procCreateMutexW.Call(0, 0, uintptr(unsafe.Pointer(name)))
	if r == 0 {
		return 0, fmt.Errorf("创建 Access_EC 互斥体失败: %w", e)
	}
	return syscall.Handle(r), nil
}

// lockEC acquires Global\Access_EC for a single transaction (never held across idle periods),
// preventing deadlocks between the main service, probe.exe, and watchdog.
func (d *Device) lockEC(lockOptional bool) (func(), bool, error) {
	if d.mutex == 0 {
		return func() {}, true, nil
	}
	runtime.LockOSThread()
	wait, _, _ := procWaitForSingleObject.Call(uintptr(d.mutex), ecMutexWaitMS)
	if wait == 0 || wait == 0x80 {
		return func() {
			r, _, e := procReleaseMutex.Call(uintptr(d.mutex))
			if r == 0 && d.logger != nil {
				d.logger.Printf("ReleaseMutex(Access_EC) 失败: %v", e)
			}
			runtime.UnlockOSThread()
		}, true, nil
	}
	runtime.UnlockOSThread()
	if lockOptional {
		return func() {}, false, nil
	}
	return nil, false, fmt.Errorf("%w (mutex wait=%d)", ErrECBusy, wait)
}

func deviceIoControl(h syscall.Handle, code uint32, in, out []byte) (uint32, error) {
	var returned uint32
	var inPtr, outPtr uintptr
	if len(in) > 0 {
		inPtr = uintptr(unsafe.Pointer(&in[0]))
	}
	if len(out) > 0 {
		outPtr = uintptr(unsafe.Pointer(&out[0]))
	}
	r, _, e := procDeviceIoControl.Call(uintptr(h), uintptr(code), inPtr, uintptr(len(in)), outPtr, uintptr(len(out)), uintptr(unsafe.Pointer(&returned)), 0)
	if r == 0 {
		if e == syscall.Errno(0) {
			return 0, errors.New("DeviceIoControl failed")
		}
		return 0, e
	}
	return returned, nil
}

func pawnExecute(h syscall.Handle, name string, args []int64, outLen int) ([]int64, error) {
	in := make([]byte, fnNameLength+8*len(args))
	copy(in[:fnNameLength-1], name)
	for i, a := range args {
		binary.LittleEndian.PutUint64(in[fnNameLength+i*8:], uint64(a))
	}
	bufLen := outLen * 8
	if bufLen < 8 {
		bufLen = 8
	}
	out := make([]byte, bufLen)
	returned, err := deviceIoControl(h, ioctlExecute, in, out)
	if err != nil {
		return nil, fmt.Errorf("PawnIO %s 失败: %w", name, err)
	}
	count := int(returned / 8)
	if count > outLen {
		count = outLen
	}
	res := make([]int64, outLen)
	for i := 0; i < count; i++ {
		res[i] = int64(binary.LittleEndian.Uint64(out[i*8:]))
	}
	return res, nil
}

func (d *Device) execute(name string, args []int64, outLen int) ([]int64, error) {
	return pawnExecute(d.handle, name, args, outLen)
}

func (d *Device) portRead(ctx context.Context, port byte) (byte, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	r, err := d.execute("ioctl_pio_read", []int64{int64(port)}, 1)
	if err != nil {
		return 0, err
	}
	return byte(r[0] & 0xFF), nil
}

func (d *Device) portWrite(ctx context.Context, port, val byte) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	_, err := d.execute("ioctl_pio_write", []int64{int64(port), int64(val)}, 0)
	return err
}

// waitBusIdle confirms ecLooksIdle holds across ecIdleSpan with gentle sleeping
// (cutting per-transaction DeviceIoControl calls from ~100+ down to ~2) while
// never colliding with Windows' ACPI EC burst transactions.
func (d *Device) waitBusIdle(ctx context.Context) error {
	deadline := time.Now().Add(ecStatusTimeout)
	for time.Now().Before(deadline) {
		st, err := d.portRead(ctx, ecCmdPort)
		if err != nil {
			return err
		}
		if !ecLooksIdle(st) {
			time.Sleep(500 * time.Microsecond)
			continue
		}
		time.Sleep(ecIdleSpan)
		st2, err := d.portRead(ctx, ecCmdPort)
		if err != nil {
			return err
		}
		if ecLooksIdle(st2) {
			d.busySince = time.Time{}
			return nil
		}
		time.Sleep(500 * time.Microsecond)
	}
	now := time.Now()
	if d.busySince.IsZero() {
		d.busySince = now
	}
	if now.Sub(d.busySince) < ecStaleAfter {
		return ErrECBusy
	}
	d.busySince = time.Time{}
	if st, err := d.portRead(ctx, ecCmdPort); err == nil {
		d.logger.Printf("EC 总线持续繁忙超过 %s (st=0x%02X)，尝试排空陈旧输出字节", ecStaleAfter, st)
	}
	for i := 0; i < 32; i++ {
		st, err := d.portRead(ctx, ecCmdPort)
		if err != nil || st&ecOBF == 0 {
			break
		}
		_, _ = d.portRead(ctx, ecDataPort)
	}
	return nil
}

func (d *Device) waitStatus(ctx context.Context, flag byte, expectSet bool) error {
	deadline := time.Now().Add(ecStatusTimeout)
	for attempt := 0; time.Now().Before(deadline); attempt++ {
		st, err := d.portRead(ctx, ecCmdPort)
		if err != nil {
			return err
		}
		if (st&flag != 0) == expectSet {
			return nil
		}
		if attempt >= 4 {
			time.Sleep(150 * time.Microsecond)
		}
	}
	return fmt.Errorf("EC 状态位 0x%02X 超时 (expectSet=%t)", flag, expectSet)
}

func (d *Device) settleAfterTimeout(ctx context.Context) {
	for i := 0; i < 40; i++ {
		time.Sleep(2 * time.Millisecond)
		st, err := d.portRead(ctx, ecCmdPort)
		if err != nil || st&(ecOBF|ecIBF) == 0 {
			return
		}
	}
}

func (d *Device) ReadEC(ctx context.Context, reg byte) (byte, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	unlock, _, err := d.lockEC(false)
	if err != nil {
		return 0, err
	}
	defer unlock()

	var lastErr error
	for attempt := 0; attempt < 4; attempt++ {
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		if err := d.waitBusIdle(ctx); err != nil {
			if errors.Is(err, ErrECBusy) {
				return 0, err
			}
			lastErr = err
			d.settleAfterTimeout(ctx)
			continue
		}
		if err := d.waitStatus(ctx, ecIBF, false); err != nil {
			lastErr = err
			d.settleAfterTimeout(ctx)
			continue
		}
		if err := d.portWrite(ctx, ecCmdPort, ecCmdRead); err != nil {
			return 0, err
		}
		if err := d.waitStatus(ctx, ecIBF, false); err != nil {
			lastErr = err
			d.settleAfterTimeout(ctx)
			continue
		}
		if err := d.portWrite(ctx, ecDataPort, reg); err != nil {
			return 0, err
		}
		if err := d.waitStatus(ctx, ecOBF, true); err != nil {
			lastErr = err
			d.settleAfterTimeout(ctx)
			continue
		}
		return d.portRead(ctx, ecDataPort)
	}
	if lastErr != nil {
		return 0, fmt.Errorf("EC 读取 0x%02X 失败: %w", reg, lastErr)
	}
	return 0, fmt.Errorf("EC 读取 0x%02X 超时", reg)
}

// ReadECStable reads a register until two consecutive reads match, guarding against
// stray replies from Windows' own ACPI EC driver.
func (d *Device) ReadECStable(ctx context.Context, reg byte) (byte, error) {
	var prev byte
	hasPrev := false
	for i := 0; i < 6; i++ {
		v, err := d.ReadEC(ctx, reg)
		if err != nil {
			if errors.Is(err, ErrECBusy) {
				return 0, err
			}
			hasPrev = false
			continue
		}
		if hasPrev && prev == v {
			return v, nil
		}
		prev = v
		hasPrev = true
	}
	return 0, fmt.Errorf("EC 寄存器 0x%02X 连续读取未稳定", reg)
}

// ReadECVersion reads the 6-byte ASCII EC firmware version at 0xFA..0xFF (e.g. "P008B0").
func (d *Device) ReadECVersion(ctx context.Context) (string, error) {
	var buf [ecVersionLen]byte
	for i := 0; i < ecVersionLen; i++ {
		v, err := d.ReadECStable(ctx, byte(ecVersionStart+i))
		if err != nil {
			return "", err
		}
		buf[i] = v
	}
	var out strings.Builder
	for _, b := range buf {
		if b >= 0x20 && b <= 0x7E {
			out.WriteByte(b)
		}
	}
	return strings.TrimSpace(out.String()), nil
}

func (d *Device) writeECInternal(ctx context.Context, reg, val byte, lockOptional bool) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	unlock, held, err := d.lockEC(lockOptional)
	if err != nil {
		return err
	}
	defer unlock()

	if err := d.waitBusIdle(ctx); err != nil {
		if errors.Is(err, ErrECBusy) && !lockOptional {
			return err
		}
		if !errors.Is(err, ErrECBusy) {
			return err
		}
	}
	if !held {
		d.logger.Printf("EC 强制释放 0x%02X=0x%02X（互斥体未释放）", reg, val)
	}
	if err := d.waitStatus(ctx, ecIBF, false); err != nil {
		d.settleAfterTimeout(ctx)
		return err
	}
	if err := d.portWrite(ctx, ecCmdPort, ecCmdWrite); err != nil {
		return err
	}
	if err := d.waitStatus(ctx, ecIBF, false); err != nil {
		d.settleAfterTimeout(ctx)
		return err
	}
	if err := d.portWrite(ctx, ecDataPort, reg); err != nil {
		return err
	}
	if err := d.waitStatus(ctx, ecIBF, false); err != nil {
		d.settleAfterTimeout(ctx)
		return err
	}
	if err := d.portWrite(ctx, ecDataPort, val); err != nil {
		return err
	}
	if err := d.waitStatus(ctx, ecIBF, false); err != nil {
		d.settleAfterTimeout(ctx)
		return err
	}
	return nil
}

// WriteEC writes one EC register under Global\Access_EC with bus-idle arbitration.
// Single attempt (no blind retry) so a timed-out handshake never corrupts a following byte.
func (d *Device) WriteEC(ctx context.Context, reg, val byte) error {
	return d.writeECInternal(ctx, reg, val, false)
}

// WriteECForced is used for emergency 0xFF fan release when handing control back to BIOS.
func (d *Device) WriteECForced(ctx context.Context, reg, val byte) error {
	return d.writeECInternal(ctx, reg, val, true)
}

func (d *Device) ReadDuty(ctx context.Context, reg byte) (byte, error) {
	switch reg {
	case 0x2C:
		reg = 0x2E
	case 0x2D:
		reg = 0x2F
	}
	return d.ReadECStable(ctx, reg)
}

// DumpAll reads all 256 EC registers (read-only) for the Diagnostics hex grid.
func (d *Device) DumpAll(ctx context.Context) ([256]byte, error) {
	var dump [256]byte
	for i := 0; i < 256; i++ {
		if err := ctx.Err(); err != nil {
			return dump, err
		}
		v, err := d.ReadECStable(ctx, byte(i))
		if err != nil {
			return dump, fmt.Errorf("reg 0x%02X: %w", i, err)
		}
		dump[i] = v
	}
	return dump, nil
}

func (d *Device) Close() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.mutex != 0 {
		procCloseHandle.Call(uintptr(d.mutex))
		d.mutex = 0
	}
	if d.handle != 0 {
		procCloseHandle.Call(uintptr(d.handle))
		d.handle = 0
	}
	return nil
}
