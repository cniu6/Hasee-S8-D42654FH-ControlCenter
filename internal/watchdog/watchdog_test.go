package watchdog

import (
	"testing"
	"time"
)

func TestAllowRelaunchRateLimit(t *testing.T) {
	dir := t.TempDir()
	base := time.Date(2026, 12, 31, 17, 0, 0, 0, time.UTC)

	for i := 1; i <= 3; i++ {
		ok, cnt := AllowRelaunch(dir, base.Add(time.Duration(i)*time.Minute), 3, 10*time.Minute)
		if !ok || cnt != i {
			t.Fatalf("attempt %d: got (%v, %d), want (true, %d)", i, ok, cnt, i)
		}
	}

	// 4th attempt within 10 minutes must be blocked.
	ok, cnt := AllowRelaunch(dir, base.Add(4*time.Minute), 3, 10*time.Minute)
	if ok || cnt != 3 {
		t.Fatalf("4th attempt should be denied: got (%v, %d), want (false, 3)", ok, cnt)
	}

	// Once window expires (> 10 minutes past first attempt), allow again.
	ok, cnt = AllowRelaunch(dir, base.Add(12*time.Minute), 3, 10*time.Minute)
	if !ok || cnt != 3 {
		t.Fatalf("after window expiry: got (%v, %d), want (true, 3)", ok, cnt)
	}
}
