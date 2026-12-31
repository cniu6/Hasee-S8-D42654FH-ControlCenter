package logging

import (
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"sync"
	"time"
)

const (
	// Hard disk cap: 512 KB active + 1 backup = <= 1 MB total.
	maxLogBytes = 512 * 1024
	maxBackups  = 1

	DiskModeOff     = "off"     // 0 disk writes; in-memory ring buffer only
	DiskModeEvents  = "events"  // default: key lifecycle/mode/error events only
	DiskModeVerbose = "verbose" // include routine fan-step writes on disk
)

func normalizeDiskMode(mode string) string {
	switch mode {
	case DiskModeOff, DiskModeEvents, DiskModeVerbose:
		return mode
	default:
		return DiskModeEvents
	}
}

type rotatingWriter struct {
	mu       sync.Mutex
	path     string
	file     *os.File
	size     int64
	diskMode string
	ringMu   sync.Mutex
	recent   []string
	maxLine  int
}

// RingLogger keeps the latest 300 lines in memory for the native Diagnostics page
// while strictly capping optional disk writes (<= 512 KB x 1 backup).
type RingLogger struct {
	*log.Logger
	w *rotatingWriter
}

func New(path string) (*RingLogger, func()) {
	_ = os.MkdirAll(filepath.Dir(path), 0o755)
	rw := &rotatingWriter{
		path:     path,
		maxLine:  300,
		diskMode: DiskModeEvents,
	}
	rw.pruneOldBackupsLocked()
	_ = rw.openLocked()
	l := log.New(rw, "", log.Ldate|log.Ltime|log.Lmicroseconds)
	return &RingLogger{Logger: l, w: rw}, func() {
		rw.mu.Lock()
		defer rw.mu.Unlock()
		if rw.file != nil {
			_ = rw.file.Close()
			rw.file = nil
		}
	}
}

// SetDiskMode switches disk persistence live without restarting.
func (r *RingLogger) SetDiskMode(mode string) {
	if r == nil || r.w == nil {
		return
	}
	m := normalizeDiskMode(mode)
	r.w.mu.Lock()
	defer r.w.mu.Unlock()
	r.w.diskMode = m
	if m == DiskModeOff {
		if r.w.file != nil {
			_ = r.w.file.Close()
			r.w.file = nil
		}
		return
	}
	if r.w.file == nil {
		_ = r.w.openLocked()
	}
}

// PrintfMem logs routine telemetry/fan steps into the in-memory ring buffer.
// Writes to disk ONLY when disk mode is "verbose" (zero disk I/O by default).
func (r *RingLogger) PrintfMem(format string, v ...any) {
	if r == nil || r.w == nil {
		return
	}
	line := fmt.Sprintf("%s %s", time.Now().Format("2006/01/02 15:04:05.000000"), fmt.Sprintf(format, v...))
	r.w.appendRing(line)

	r.w.mu.Lock()
	defer r.w.mu.Unlock()
	if r.w.diskMode != DiskModeVerbose {
		return
	}
	r.w.writeDiskLocked([]byte(line + "\n"))
}

// ClearDiskLogs removes the active log file and all rotated backups.
func (r *RingLogger) ClearDiskLogs() error {
	if r == nil || r.w == nil {
		return nil
	}
	r.w.mu.Lock()
	defer r.w.mu.Unlock()
	if r.w.file != nil {
		_ = r.w.file.Close()
		r.w.file = nil
	}
	_ = os.Remove(r.w.path)
	for i := 1; i <= 5; i++ {
		_ = os.Remove(fmt.Sprintf("%s.%d", r.w.path, i))
	}
	r.w.size = 0
	if r.w.diskMode != DiskModeOff {
		return r.w.openLocked()
	}
	return nil
}

// DiskBytes returns total bytes currently used by active + rotated log files.
func (r *RingLogger) DiskBytes() int64 {
	if r == nil || r.w == nil {
		return 0
	}
	var total int64
	if st, err := os.Stat(r.w.path); err == nil {
		total += st.Size()
	}
	for i := 1; i <= maxBackups; i++ {
		if st, err := os.Stat(fmt.Sprintf("%s.%d", r.w.path, i)); err == nil {
			total += st.Size()
		}
	}
	return total
}

func (r *RingLogger) RecentLines(n int) []string {
	if r == nil || r.w == nil {
		return nil
	}
	r.w.ringMu.Lock()
	defer r.w.ringMu.Unlock()
	if n <= 0 || n >= len(r.w.recent) {
		out := make([]string, len(r.w.recent))
		copy(out, r.w.recent)
		return out
	}
	out := make([]string, n)
	copy(out, r.w.recent[len(r.w.recent)-n:])
	return out
}

func (r *RingLogger) Path() string {
	if r == nil || r.w == nil {
		return ""
	}
	return r.w.path
}

func (rw *rotatingWriter) appendRing(line string) {
	rw.ringMu.Lock()
	rw.recent = append(rw.recent, trimNewline(line))
	if len(rw.recent) > rw.maxLine {
		rw.recent = rw.recent[len(rw.recent)-rw.maxLine:]
	}
	rw.ringMu.Unlock()
}

func (rw *rotatingWriter) pruneOldBackupsLocked() {
	for i := maxBackups + 1; i <= 5; i++ {
		_ = os.Remove(fmt.Sprintf("%s.%d", rw.path, i))
	}
}

func (rw *rotatingWriter) openLocked() error {
	f, err := os.OpenFile(rw.path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return err
	}
	st, err := f.Stat()
	if err == nil {
		rw.size = st.Size()
	}
	rw.file = f
	return nil
}

func (rw *rotatingWriter) rotateLocked() {
	if rw.file != nil {
		_ = rw.file.Close()
		rw.file = nil
	}
	rw.pruneOldBackupsLocked()
	for i := maxBackups; i >= 1; i-- {
		src := fmt.Sprintf("%s.%d", rw.path, i-1)
		if i == 1 {
			src = rw.path
		}
		dst := fmt.Sprintf("%s.%d", rw.path, i)
		_ = os.Remove(dst)
		_ = os.Rename(src, dst)
	}
	rw.size = 0
	_ = rw.openLocked()
}

func (rw *rotatingWriter) writeDiskLocked(p []byte) int {
	if rw.file == nil {
		if err := rw.openLocked(); err != nil {
			return len(p)
		}
	}
	if rw.size+int64(len(p)) > maxLogBytes {
		rw.rotateLocked()
	}
	if rw.file == nil {
		return len(p)
	}
	n, _ := rw.file.Write(p)
	rw.size += int64(n)
	return n
}

func (rw *rotatingWriter) Write(p []byte) (int, error) {
	rw.appendRing(string(p))
	rw.mu.Lock()
	defer rw.mu.Unlock()
	if rw.diskMode == DiskModeOff {
		return len(p), nil
	}
	_ = rw.writeDiskLocked(p)
	return len(p), nil
}

// Keep unused import guard clean if io is removed later.
var _ io.Writer = (*rotatingWriter)(nil)

func trimNewline(s string) string {
	for len(s) > 0 && (s[len(s)-1] == '\n' || s[len(s)-1] == '\r') {
		s = s[:len(s)-1]
	}
	return s
}
