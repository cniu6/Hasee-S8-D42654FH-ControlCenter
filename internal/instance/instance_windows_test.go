//go:build windows

package instance

import (
	"fmt"
	"os"
	"testing"
	"time"
	"unsafe"
)

func TestSecurityAttributesSize(t *testing.T) {
	if got := unsafe.Sizeof(securityAttributes{}); got != 24 {
		t.Fatalf("securityAttributes sizeof = %d, want 24 on amd64", got)
	}
}

func TestAcquireReleaseAndShutdown(t *testing.T) {
	mutexName := fmt.Sprintf(`Local\ShenzhouFan_TestMutex_%d_%d`, os.Getpid(), time.Now().UnixNano())
	g1, acq1, err := Acquire(mutexName)
	if err != nil || !acq1 {
		t.Fatalf("first Acquire failed: acq=%t err=%v", acq1, err)
	}
	g2, acq2, err := Acquire(mutexName)
	if err != nil || acq2 || g2 != nil {
		t.Fatalf("second Acquire expected (nil,false,nil), got g2=%v acq=%t err=%v", g2, acq2, err)
	}
	g1.Release()

	g3, acq3, err := Acquire(mutexName)
	if err != nil || !acq3 {
		t.Fatalf("re-Acquire after Release failed: acq=%t err=%v", acq3, err)
	}
	g3.Release()

	evName := fmt.Sprintf(`Local\ShenzhouFan_TestEv_%d_%d`, os.Getpid(), time.Now().UnixNano())
	sl, err := NewShutdownListener(evName)
	if err != nil {
		t.Fatalf("NewShutdownListener failed: %v", err)
	}
	defer sl.Close()

	if err := SignalShutdown(evName); err != nil {
		t.Fatalf("SignalShutdown failed: %v", err)
	}
	select {
	case <-sl.Done():
	case <-time.After(2 * time.Second):
		t.Fatalf("timeout waiting for ShutdownListener.Done()")
	}
}
