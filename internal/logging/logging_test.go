package logging

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDiskModesAndRotationCap(t *testing.T) {
	dir := t.TempDir()
	logPath := filepath.Join(dir, "shenzhou_fan.log")
	// Seed stale legacy backups (.2, .3) that must be pruned on New().
	_ = os.WriteFile(logPath+".2", []byte("stale2"), 0o644)
	_ = os.WriteFile(logPath+".3", []byte("stale3"), 0o644)

	rl, closeFn := New(logPath)
	defer closeFn()

	if _, err := os.Stat(logPath + ".2"); !os.IsNotExist(err) {
		t.Fatalf("expected stale .2 backup pruned")
	}

	// Default mode "events": PrintfMem goes to memory only (0 bytes on disk).
	rl.PrintfMem("routine step %d", 1)
	if rl.DiskBytes() != 0 {
		t.Fatalf("DiskModeEvents: PrintfMem wrote %d bytes to disk, want 0", rl.DiskBytes())
	}
	lines := rl.RecentLines(5)
	if len(lines) != 1 || !strings.Contains(lines[0], "routine step 1") {
		t.Fatalf("RecentLines missing PrintfMem entry: %+v", lines)
	}

	// Key event via Printf persists to disk.
	rl.Printf("critical event %d", 42)
	if rl.DiskBytes() == 0 {
		t.Fatalf("DiskModeEvents: Printf should write to disk")
	}

	// Switch to off: neither Printf nor PrintfMem writes to disk.
	rl.SetDiskMode(DiskModeOff)
	before := rl.DiskBytes()
	rl.Printf("should stay in memory")
	rl.PrintfMem("also in memory")
	if rl.DiskBytes() != before {
		t.Fatalf("DiskModeOff wrote to disk: before=%d after=%d", before, rl.DiskBytes())
	}

	// Switch to verbose and verify rotation cap <= 512 KB x (active + 1 backup).
	rl.SetDiskMode(DiskModeVerbose)
	chunk := strings.Repeat("A", 1024)
	for i := 0; i < 650; i++ {
		rl.PrintfMem("%s", chunk)
	}
	if _, err := os.Stat(logPath + ".1"); err != nil {
		t.Fatalf("expected rotated .1 backup to exist: %v", err)
	}
	if _, err := os.Stat(logPath + ".2"); !os.IsNotExist(err) {
		t.Fatalf("expected no .2 backup with maxBackups=1")
	}
	if got := rl.DiskBytes(); got > 2*maxLogBytes+2048 {
		t.Fatalf("total disk log size exceeded cap: %d", got)
	}

	if err := rl.ClearDiskLogs(); err != nil {
		t.Fatalf("ClearDiskLogs failed: %v", err)
	}
	if rl.DiskBytes() != 0 {
		t.Fatalf("expected 0 disk bytes after ClearDiskLogs, got %d", rl.DiskBytes())
	}
}
