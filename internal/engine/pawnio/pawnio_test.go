//go:build windows

package pawnio

import (
	"context"
	"fmt"
	"math"
	"os"
	"sync"
	"syscall"
	"testing"
	"time"
	"unsafe"
)

type mockEC struct {
	regs       map[byte]byte
	busyReads  int
	busyWrites int
	writeCount int
	dutyCalls  int
}

func (m *mockEC) ReadEC(_ context.Context, reg byte) (byte, error) {
	if m.busyReads > 0 {
		m.busyReads--
		return 0, ErrECBusy
	}
	return m.regs[reg], nil
}

func (m *mockEC) ReadECStable(ctx context.Context, reg byte) (byte, error) {
	return m.ReadEC(ctx, reg)
}

func (m *mockEC) WriteEC(_ context.Context, reg, val byte) error {
	if m.busyWrites > 0 {
		m.busyWrites--
		return ErrECBusy
	}
	m.writeCount++
	m.regs[reg] = val
	return nil
}

func (m *mockEC) ReadDuty(_ context.Context, _ byte) (byte, error) {
	m.dutyCalls++
	return 0x50, nil
}

func (m *mockEC) Close() error { return nil }

type mismatchEC struct {
	mockEC
}

func (m *mismatchEC) WriteEC(_ context.Context, reg, _ byte) error {
	m.writeCount++
	// Leave reg unchanged to verify ReadDuty fallback gating.
	return nil
}

func TestWriterWriteBitPreservesOtherBitsAndRetriesBusy(t *testing.T) {
	m := &mockEC{
		regs:       map[byte]byte{0xC3: 0xAC},
		busyReads:  1,
		busyWrites: 1,
	}
	w := NewWriter(m, nil)
	got, ok := w.WriteBit(context.Background(), 0xC3, 0x01, true)
	if !ok || got != 0xAD || m.regs[0xC3] != 0xAD {
		t.Fatalf("WriteBit set failed: ok=%t got=0x%02X reg=0x%02X", ok, got, m.regs[0xC3])
	}
	if m.writeCount != 1 {
		t.Fatalf("expected 1 committed write, got %d", m.writeCount)
	}

	// No-op when bit already matches.
	got, ok = w.WriteBit(context.Background(), 0xC3, 0x01, true)
	if !ok || got != 0xAD || m.writeCount != 1 {
		t.Fatalf("WriteBit no-op failed: ok=%t got=0x%02X writes=%d", ok, got, m.writeCount)
	}

	// Clear bit 0 while keeping bits 1..7 intact.
	got, ok = w.WriteBit(context.Background(), 0xC3, 0x01, false)
	if !ok || got != 0xAC || m.regs[0xC3] != 0xAC {
		t.Fatalf("WriteBit clear failed: ok=%t got=0x%02X reg=0x%02X", ok, got, m.regs[0xC3])
	}
}

func TestWriterDutyFallbackOnlyForFanRegs(t *testing.T) {
	m := &mismatchEC{mockEC: mockEC{regs: map[byte]byte{0xC3: 0x00, 0x2C: 0x10}}}
	w := NewWriter(m, nil)
	if ok := w.WriteByte(context.Background(), 0xC3, 0x01); ok {
		t.Fatalf("expected mismatch WriteByte(0xC3) to fail")
	}
	if m.dutyCalls != 0 {
		t.Fatalf("ReadDuty must NOT be called for non-fan register 0xC3, got %d calls", m.dutyCalls)
	}
	if ok := w.WriteByte(context.Background(), 0x2C, 0x50); !ok {
		t.Fatalf("expected fan register 0x2C to accept ReadDuty confirmation")
	}
	if m.dutyCalls == 0 {
		t.Fatalf("expected ReadDuty fallback to be called for 0x2C")
	}
}

func TestEcLooksIdle(t *testing.T) {
	cases := []struct {
		status byte
		want   bool
	}{
		{0x00, true},
		{0x08, true},  // CMD bit stays latched after Windows' last command
		{0x01, false}, // OBF
		{0x02, false}, // IBF
		{0x10, false}, // BURST
		{0x18, false}, // BURST | CMD
		{0x20, false}, // SCI_EVT
		{0x28, false}, // SCI_EVT | CMD
	}
	for _, tc := range cases {
		if got := ecLooksIdle(tc.status); got != tc.want {
			t.Errorf("ecLooksIdle(0x%02X) = %t, want %t", tc.status, got, tc.want)
		}
	}
}

func TestPowerLimitMath(t *testing.T) {
	unit := DecodePowerUnit(0x000A0E03) // bits 0..3 = 3 -> 1/8 W = 0.125
	if math.Abs(unit-0.125) > 1e-9 {
		t.Fatalf("DecodePowerUnit = %f, want 0.125", unit)
	}

	// Simulate an MSR 0x610 with enable/clamp/tau bits set (45W PL1 = 360 = 0x168, 95W PL2 = 760 = 0x2F8)
	const orig uint64 = 0x004282F8_00DD8168
	pl1, pl2 := DecodePowerLimits(orig, unit)
	if pl1 != 45 || pl2 != 95 {
		t.Fatalf("DecodePowerLimits = (%d, %d), want (45, 95)", pl1, pl2)
	}

	updated := ComposePowerLimits(orig, 35, 70, unit)
	// Ensure non-magnitude bits (enable/clamp/tau) are strictly preserved
	if (updated &^ powerLimitMask) != (orig &^ powerLimitMask) {
		t.Fatalf("non-magnitude bits altered: orig=0x%016X updated=0x%016X", orig, updated)
	}
	np1, np2 := DecodePowerLimits(updated, unit)
	if np1 != 35 || np2 != 70 {
		t.Fatalf("composed limits = (%d, %d), want (35, 70)", np1, np2)
	}
}

func TestRAPLEnergyPowerMath(t *testing.T) {
	eUnit := DecodeEnergyUnit(0x000A0E03) // bits 8..12 = 14 -> 1/16384 J
	wantUnit := 1.0 / 16384.0
	if math.Abs(eUnit-wantUnit) > 1e-12 {
		t.Fatalf("DecodeEnergyUnit = %.12f, want %.12f", eUnit, wantUnit)
	}

	// 16384 * 25 = 409600 counts in 1.0s == 25.0 W
	w, ok := CalcPackagePowerW(1000, 1000+409600, eUnit, time.Second)
	if !ok || math.Abs(w-25.0) > 1e-6 {
		t.Fatalf("normal delta: w=%v ok=%t, want 25.0 true", w, ok)
	}

	// Wraparound across uint32 max: 0xFFFFFF00 -> 0x00000100 (delta = 512 counts)
	wrapW, ok := CalcPackagePowerW(0xFFFFFF00, 0x00000100, 1.0/16.0, 2*time.Second)
	// 512 / 16 / 2 = 16.0 W
	if !ok || math.Abs(wrapW-16.0) > 1e-6 {
		t.Fatalf("wraparound delta: w=%v ok=%t, want 16.0 true", wrapW, ok)
	}

	// Too-short dt rejected
	if _, ok := CalcPackagePowerW(0, 1000, eUnit, 20*time.Millisecond); ok {
		t.Fatalf("expected dt < 100ms to be rejected")
	}
}

type staleReadEC struct {
	mockEC
	reads int
}

func (s *staleReadEC) ReadEC(_ context.Context, reg byte) (byte, error) {
	s.reads++
	if s.reads == 1 {
		// Simulate stray EC[0x50] = 0x90 leaking from concurrent ACPI read.
		return 0x90, nil
	}
	return s.regs[reg], nil
}

func (s *staleReadEC) ReadECStable(ctx context.Context, reg byte) (byte, error) {
	var prev byte
	hasPrev := false
	for i := 0; i < 6; i++ {
		v, err := s.ReadEC(ctx, reg)
		if err != nil {
			hasPrev = false
			continue
		}
		if hasPrev && prev == v {
			return v, nil
		}
		prev = v
		hasPrev = true
	}
	return 0, fmt.Errorf("unstable")
}

func TestWriterWriteByteIgnoresTransientStaleReadback(t *testing.T) {
	m := &staleReadEC{mockEC: mockEC{regs: map[byte]byte{0x2D: 0x10}}}
	w := NewWriter(m, nil)
	if ok := w.WriteByte(context.Background(), 0x2D, 0x27); !ok {
		t.Fatalf("expected WriteByte(0x2D, 0x27) to ignore transient 0x90 stale byte and succeed")
	}
	if m.writeCount != 1 {
		t.Fatalf("expected 1 write (no unnecessary rewrite), got %d", m.writeCount)
	}
	if m.reads < 3 {
		t.Fatalf("expected ReadECStable to perform at least 3 reads past stray 0x90, got %d", m.reads)
	}
}

func TestRAPLTimeWindowMath(t *testing.T) {
	const msr606 uint64 = 0x000A0E03 // bits 16..19 = 0xA (10) -> 1/1024 s
	tu := DecodeTimeUnit(msr606)
	wantTU := 1.0 / 1024.0
	if math.Abs(tu-wantTU) > 1e-12 {
		t.Fatalf("DecodeTimeUnit = %.12f, want %.12f", tu, wantTU)
	}

	// Y=14, Z=3 -> (1 + 3/4) * 2^14 / 1024 = 1.75 * 16 = 28.0 s
	const orig uint64 = 0x004282F8_00DD8168
	gotTau := DecodeTimeWindowSec(orig, tu)
	if math.Abs(gotTau-28.0) > 1e-6 {
		t.Fatalf("DecodeTimeWindowSec(28s) = %.6f, want 28.0", gotTau)
	}

	for _, target := range []float64{8.0, 16.0, 28.0, 56.0} {
		updated := ComposePowerLimitsWithTau(orig, 45, 95, target, 0.125, tu)
		if (updated &^ (powerLimitMask | powerLimitTauMask)) != (orig &^ (powerLimitMask | powerLimitTauMask)) {
			t.Fatalf("unexpected bits altered for tau=%.0f", target)
		}
		decoded := DecodeTimeWindowSec(updated, tu)
		if math.Abs(decoded-target) > 0.05 {
			t.Fatalf("round-trip tau=%.1f got %.4f", target, decoded)
		}
		pl1, pl2 := DecodePowerLimits(updated, 0.125)
		if pl1 != 45 || pl2 != 95 {
			t.Fatalf("power limits altered for tau=%.1f: got %d/%d", target, pl1, pl2)
		}
	}
}

func TestLockECConcurrentNoDeadlock(t *testing.T) {
	name := fmt.Sprintf(`Local\ShenzhouFan_TestLockEC_%d`, os.Getpid())
	p, err := syscall.UTF16PtrFromString(name)
	if err != nil {
		t.Fatalf("UTF16PtrFromString: %v", err)
	}
	r, _, e := procCreateMutexW.Call(0, 0, uintptr(unsafe.Pointer(p)))
	if r == 0 {
		t.Fatalf("CreateMutexW failed: %v", e)
	}
	mtx := syscall.Handle(r)
	defer procCloseHandle.Call(uintptr(mtx))

	dev := &Device{mutex: mtx}
	const workers = 8
	const iters = 15
	errCh := make(chan error, workers*iters)
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < iters; j++ {
				unlock, held, err := dev.lockEC(false)
				if err != nil {
					errCh <- err
					return
				}
				if !held {
					errCh <- fmt.Errorf("expected mutex to be held")
					return
				}
				// Yield/sleep to encourage Go to hop goroutines across OS threads.
				time.Sleep(time.Millisecond)
				unlock()
			}
		}()
	}
	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatalf("lockEC deadlock/error across goroutines: %v", err)
	}
}

func TestDecodeThrottleStatus(t *testing.T) {
	// TjMax=100, TCCOffset=3 -> EffectiveTCCMax=97; Vcore raw=0x2333 (~1.10V), Ratio=36 (3600MHz)
	r1A2 := uint64(3<<24) | uint64(100<<16)
	vRaw := uint64(math.Round(1.10 * 8192.0))
	r198 := (vRaw << 32) | (36 << 8)
	// Valid reading bit 31 set, digital readout = 45 -> CoreTemp = 55C; pkg readout = 42 -> PkgTemp = 58C
	r19CNormal := uint64(1<<31) | uint64(45<<16)
	r1B1Normal := uint64(42 << 16)
	normalPL := CPUPowerStatus{Available: true, HasMCHBAR: true, BIOSPL1W: 45, BIOSPL2W: 80}

	got := DecodeThrottleStatus(r19CNormal, r1B1Normal, r1A2, r198, normalPL, true)
	if !got.Available || got.AnyActive || got.ActiveSummary != "无限频" || got.LoggedSummary != "无" {
		t.Fatalf("normal state mismatch: %+v", got)
	}
	if got.TjMaxC != 100 || got.TCCOffsetC != 3 || got.EffectiveTCCMaxC != 97 {
		t.Fatalf("TjMax/TCC mismatch: tj=%d off=%d eff=%d", got.TjMaxC, got.TCCOffsetC, got.EffectiveTCCMaxC)
	}
	if got.CoreTempC != 55 || got.PkgTempC != 58 || got.RatioMHz != 3600 || math.Abs(got.VcoreV-1.10) > 0.005 {
		t.Fatalf("telemetry decode mismatch: core=%d pkg=%d ratio=%d vcore=%.4f", got.CoreTempC, got.PkgTempC, got.RatioMHz, got.VcoreV)
	}

	// Active PROCHOT# (bit 2), Thermal (bit 0 + log bit 1), PowerLimit (bit 10), Current (bit 12), CrossDomain (bit 14), MCHBAR<30W on AC
	r19CThrot := r19CNormal | (1 << 0) | (1 << 1) | (1 << 2) | (1 << 3) | (1 << 10) | (1 << 12) | (1 << 14) | (1 << 15)
	lowPL := CPUPowerStatus{Available: true, HasMCHBAR: true, BIOSPL1W: 20, BIOSPL2W: 45}
	th := DecodeThrottleStatus(r19CThrot, r1B1Normal, r1A2, r198, lowPL, true)
	if !th.AnyActive || !th.ProchotActive || !th.ThermalActive || !th.PowerLimitActive || !th.CurrentLimitActive || !th.CrossDomainActive || !th.MCHBARClamped {
		t.Fatalf("expected all throttle flags active, got %+v", th)
	}
	if !th.ProchotLog || !th.ThermalLog || !th.CrossDomainLog {
		t.Fatalf("expected sticky log flags set, got %+v", th)
	}

	// Battery mode with low MCHBAR PL1 should NOT raise MCHBARClamped false alarm
	onBat := DecodeThrottleStatus(r19CNormal, r1B1Normal, r1A2, r198, lowPL, false)
	if onBat.MCHBARClamped || onBat.AnyActive {
		t.Fatalf("battery low PL1 must not flag MCHBARClamped: %+v", onBat)
	}
}
