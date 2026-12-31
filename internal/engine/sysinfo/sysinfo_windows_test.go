//go:build windows

package sysinfo

import (
	"runtime"
	"testing"
	"time"
	"unsafe"
)

func TestPerformanceInformationSize(t *testing.T) {
	if runtime.GOARCH == "amd64" {
		if got := unsafe.Sizeof(performanceInformation{}); got != 104 {
			t.Fatalf("performanceInformation sizeof = %d, want 104 on amd64", got)
		}
	}
}

func TestSystemBatteryStateSize(t *testing.T) {
	if got := unsafe.Sizeof(systemBatteryState{}); got != 32 {
		t.Fatalf("systemBatteryState sizeof = %d, want 32", got)
	}
}

func TestReaderPerCoreAndMemory(t *testing.T) {
	r := New()
	defer r.Close()

	// Allow a short interval for PDH rate/utility deltas.
	time.Sleep(350 * time.Millisecond)
	st := r.Read()

	if len(st.Cores) != runtime.NumCPU() && len(st.Cores) < min(runtime.NumCPU(), maxPDHCores) {
		t.Fatalf("len(st.Cores) = %d, want %d", len(st.Cores), runtime.NumCPU())
	}
	positiveFreq := 0
	for _, c := range st.Cores {
		if c.FreqMHz > 0 {
			positiveFreq++
		}
	}
	if positiveFreq == 0 {
		t.Fatalf("expected at least one core with FreqMHz > 0, got %+v", st.Cores)
	}
	if st.MemTotalGB <= 0 {
		t.Fatalf("MemTotalGB = %v, want > 0", st.MemTotalGB)
	}
	if st.MemAvailGB <= 0 || st.MemAvailGB > st.MemTotalGB+0.1 {
		t.Fatalf("MemAvailGB = %v out of bounds (total=%v)", st.MemAvailGB, st.MemTotalGB)
	}
	if st.CommitLimitGB <= 0 {
		t.Fatalf("CommitLimitGB = %v, want > 0", st.CommitLimitGB)
	}
	if st.SystemCacheGB < 0 {
		t.Fatalf("SystemCacheGB = %v, want >= 0", st.SystemCacheGB)
	}
	if st.ProcessCount == 0 || st.ThreadCount == 0 || st.HandleCount == 0 {
		t.Fatalf("expected non-zero process/thread/handle counts, got proc=%d thr=%d hnd=%d", st.ProcessCount, st.ThreadCount, st.HandleCount)
	}
	if st.UptimeSec == 0 {
		t.Fatalf("expected UptimeSec > 0")
	}
	t.Logf("CPU=%q hybrid=%t P=%d(%.0f MHz) E=%d(%.0f MHz) avg=%.0f MHz (%.0f–%.0f) limit=%d MHz cores=%d | AC=%t Bat=%d%% present=%t chg=%t dis=%t %.2f/%.2f Wh rate=%.2f W | proc=%d thr=%d hnd=%d up=%ds | RAM %.1f/%.1f GB avail=%.1f GB | Commit %.1f/%.1f GB (%d%%) | Cache %.2f GB | Kernel %.0f/%.0f MB",
		st.CPUModelName, st.HasHybridCores, st.PCoreCount, st.PCoreAvgMHz, st.ECoreCount, st.ECoreAvgMHz,
		st.CPUFreqMHz, st.CPUMinCoreMHz, st.CPUMaxCoreMHz, st.CPUMhzLimit, len(st.Cores),
		st.ACOnline, st.BatteryPct, st.BatteryPresent, st.BatteryCharging, st.BatteryDischarging, st.BatteryRemainWh, st.BatteryMaxWh, st.BatteryRateW,
		st.ProcessCount, st.ThreadCount, st.HandleCount, st.UptimeSec,
		st.MemUsedGB, st.MemTotalGB, st.MemAvailGB,
		st.CommitUsedGB, st.CommitLimitGB, st.CommitPct,
		st.SystemCacheGB, st.KernelPagedMB, st.KernelNonpagedMB)
}
