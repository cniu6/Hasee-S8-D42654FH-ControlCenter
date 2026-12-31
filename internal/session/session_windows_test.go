//go:build windows

package session

import (
	"runtime"
	"testing"
	"unsafe"
)

func TestProcessEntry32WSize(t *testing.T) {
	if runtime.GOARCH == "amd64" {
		if got := unsafe.Sizeof(processEntry32W{}); got != 568 {
			t.Fatalf("processEntry32W sizeof = %d, want 568 on amd64", got)
		}
	}
}

func TestQuoteCommandLine(t *testing.T) {
	got := quoteCommandLine(`D:\zhaohui\神州s8驱动\shenzhou fan\bin\shenzhou-fan.exe`, "--tray-only", "--replace")
	want := `"D:\zhaohui\神州s8驱动\shenzhou fan\bin\shenzhou-fan.exe" --tray-only --replace`
	if got != want {
		t.Fatalf("quoteCommandLine = %q, want %q", got, want)
	}

	got2 := quoteCommandLine(`C:\dir with space\app.exe`, `hello "world"`)
	want2 := `"C:\dir with space\app.exe" "hello \"world\""`
	if got2 != want2 {
		t.Fatalf("quoteCommandLine(quoted arg) = %q, want %q", got2, want2)
	}
}

func TestFindReadyDesktopSessionLive(t *testing.T) {
	sid, ok := FindReadyDesktopSession()
	t.Logf("FindReadyDesktopSession() = (sid=%d, ok=%t)", sid, ok)
	if !ok || sid == 0 {
		t.Log("note: no active interactive explorer.exe session detected in this environment")
	}
}
