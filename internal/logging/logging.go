package logging

import (
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"sync"
)

const (
	maxLogBytes = 2 * 1024 * 1024
	maxBackups  = 3
)

type rotatingWriter struct {
	mu      sync.Mutex
	path    string
	file    *os.File
	size    int64
	ringMu  sync.Mutex
	recent  []string
	maxLine int
}

// RingLogger wraps a rotating file logger and keeps the latest lines in memory
// so the native Diagnostics page can display live logs without re-reading disk.
type RingLogger struct {
	*log.Logger
	w *rotatingWriter
}

func New(path string) (*RingLogger, func()) {
	_ = os.MkdirAll(filepath.Dir(path), 0o755)
	rw := &rotatingWriter{path: path, maxLine: 300}
	_ = rw.open()
	var out io.Writer = rw
	if rw.file == nil {
		out = io.Discard
	}
	l := log.New(out, "", log.Ldate|log.Ltime|log.Lmicroseconds)
	return &RingLogger{Logger: l, w: rw}, func() {
		rw.mu.Lock()
		defer rw.mu.Unlock()
		if rw.file != nil {
			_ = rw.file.Close()
			rw.file = nil
		}
	}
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

func (rw *rotatingWriter) open() error {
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
	_ = rw.open()
}

func (rw *rotatingWriter) Write(p []byte) (int, error) {
	line := string(p)
	rw.ringMu.Lock()
	rw.recent = append(rw.recent, trimNewline(line))
	if len(rw.recent) > rw.maxLine {
		rw.recent = rw.recent[len(rw.recent)-rw.maxLine:]
	}
	rw.ringMu.Unlock()

	rw.mu.Lock()
	defer rw.mu.Unlock()
	if rw.file == nil {
		return len(p), nil
	}
	if rw.size+int64(len(p)) > maxLogBytes {
		rw.rotateLocked()
	}
	if rw.file == nil {
		return len(p), nil
	}
	n, err := rw.file.Write(p)
	rw.size += int64(n)
	return n, err
}

func trimNewline(s string) string {
	for len(s) > 0 && (s[len(s)-1] == '\n' || s[len(s)-1] == '\r') {
		s = s[:len(s)-1]
	}
	return s
}
