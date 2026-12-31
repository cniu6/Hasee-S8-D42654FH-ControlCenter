package pawnio

import (
	"context"
	"errors"
	"fmt"
	"log"
	"time"
)

const (
	dutyTolerance = 3
	ecBusyRetries = 3
	ecBusyBackoff = 120 * time.Millisecond
)

var writeSettleDelays = [...]time.Duration{
	35 * time.Millisecond,
	55 * time.Millisecond,
	80 * time.Millisecond,
}

// ECDevice abstracts EC access for tests and Windows runtime.
type ECDevice interface {
	ReadEC(ctx context.Context, reg byte) (byte, error)
	WriteEC(ctx context.Context, reg, val byte) error
	Close() error
}

// Writer writes EC fan targets (0x00-0x64 or 0xFF release) and bit flags
// with readback verification and safe retries on transient ErrECBusy.
type Writer struct {
	dev    ECDevice
	logger *log.Logger
}

func NewWriter(dev ECDevice, logger *log.Logger) *Writer {
	if logger == nil {
		logger = log.Default()
	}
	return &Writer{dev: dev, logger: logger}
}

func (w *Writer) readForRMW(ctx context.Context, reg byte) (byte, error) {
	stable, hasStable := w.dev.(interface {
		ReadECStable(context.Context, byte) (byte, error)
	})
	var lastErr error
	for attempt := 0; attempt < ecBusyRetries; attempt++ {
		var (
			v   byte
			err error
		)
		if hasStable {
			v, err = stable.ReadECStable(ctx, reg)
		} else {
			v, err = w.dev.ReadEC(ctx, reg)
		}
		if err == nil {
			return v, nil
		}
		lastErr = err
		if !errors.Is(err, ErrECBusy) {
			return 0, err
		}
		if attempt+1 < ecBusyRetries {
			time.Sleep(ecBusyBackoff)
		}
	}
	return 0, lastErr
}

func (w *Writer) WriteByte(ctx context.Context, reg, val byte) bool {
	if w == nil || w.dev == nil {
		return false
	}
	busyAttempts := 0
	for attempt := 0; attempt < len(writeSettleDelays); attempt++ {
		err := w.dev.WriteEC(ctx, reg, val)
		if err != nil {
			// ErrECBusy exits before touching port 0x66, so retrying is safe.
			if errors.Is(err, ErrECBusy) && busyAttempts < ecBusyRetries-1 {
				busyAttempts++
				time.Sleep(ecBusyBackoff)
				attempt--
				continue
			}
			w.logger.Printf("PawnIO 写失败 reg=0x%02X val=0x%02X err=%v", reg, val, err)
			return false
		}
		time.Sleep(writeSettleDelays[attempt])
		// Read back stably (2 consecutive matching reads) so transient ACPI EC bytes
		// (e.g. stray 0x90 from EC[0x50]) never trigger false readback failures.
		got, err := w.readForRMW(ctx, reg)
		if err != nil {
			w.logger.Printf("PawnIO 回读失败 reg=0x%02X err=%v", reg, err)
			continue
		}
		if got == val {
			return true
		}
		if (reg == 0x2C || reg == 0x2D) && val <= 100 {
			if dr, ok := w.dev.(interface {
				ReadDuty(context.Context, byte) (byte, error)
			}); ok {
				if duty, err := dr.ReadDuty(ctx, reg); err == nil && absDiff(int(duty), int(val)) <= dutyTolerance {
					w.logger.Printf("PawnIO 回读偏差但占空比确认 reg=0x%02X wrote=0x%02X read=0x%02X duty=0x%02X", reg, val, got, duty)
					return true
				}
			}
		}
		w.logger.Printf("PawnIO 回读不符 reg=0x%02X wrote=0x%02X read=0x%02X (try %d/%d)", reg, val, got, attempt+1, len(writeSettleDelays))
	}
	return false
}

// WriteBit performs a safe read-modify-write on a single bitmask inside an EC register
// (e.g. EC[0xC3].b0 FANM) so unrelated flag bits in the same byte are strictly preserved.
func (w *Writer) WriteBit(ctx context.Context, reg, mask byte, set bool) (byte, bool) {
	if w == nil || w.dev == nil {
		return 0, false
	}
	cur, err := w.readForRMW(ctx, reg)
	if err != nil {
		w.logger.Printf("PawnIO RMW 读取失败 reg=0x%02X err=%v", reg, err)
		return 0, false
	}
	want := cur &^ mask
	if set {
		want = cur | mask
	}
	if want == cur {
		return cur, true
	}
	if w.WriteByte(ctx, reg, want) {
		return want, true
	}
	got, rerr := w.dev.ReadEC(ctx, reg)
	if rerr != nil {
		return 0, false
	}
	return got, (got&mask != 0) == set
}

func (w *Writer) ReadEC(ctx context.Context, reg byte) (byte, error) {
	if w == nil || w.dev == nil {
		return 0, fmt.Errorf("PawnIO 未连接")
	}
	return w.dev.ReadEC(ctx, reg)
}

func absDiff(a, b int) int {
	if a > b {
		return a - b
	}
	return b - a
}
