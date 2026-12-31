//go:build windows

package process

import (
	"strings"
	"testing"
)

func TestDecodeOutputGBKSchtasts(t *testing.T) {
	// Exact raw GBK bytes captured from `schtasks.exe /Query /TN \ControlCenter\ControlCenter /FO LIST`
	raw := []byte("\r\n\xce\xc4\xbc\xfe\xbc\xd0: \\ControlCenter\r\n\xd6\xf7\xbb\xfa\xc3\xfb:       ZEROHH-PC\r\n\xc8\xce\xce\xf1\xc3\xfb:       \\ControlCenter\\ControlCenter\r\n\xcf\xc2\xb4\xce\xd4\xcb\xd0\xd0\xca\xb1\xbc\xe4: N/A\r\n\xc4\xa3\xca\xbd:         \xd2\xd1\xbd\xfb\xd3\xc3\r\n\xb5\xc7\xc2\xbc\xd7\xb4\xcc\xac:     \xbd\xbb\xbb\xa5\xb7\xbd\xca\xbd/\xba\xf3\xcc\xa8\xb7\xbd\xca\xbd\r\n")
	got := DecodeOutput(raw)
	for _, want := range []string{"文件夹:", "任务名:", "模式:", "已禁用"} {
		if !strings.Contains(got, want) {
			t.Fatalf("DecodeOutput() missing %q; got=%q", want, got)
		}
	}
}
