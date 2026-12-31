package startup

import (
	"strings"
	"testing"
)

func TestParseTaskEnabled(t *testing.T) {
	cases := []struct {
		name        string
		out         string
		wantExists  bool
		wantEnabled bool
	}{
		{
			name:        "empty output",
			out:         "",
			wantExists:  false,
			wantEnabled: false,
		},
		{
			name: "zh-CN ready",
			out: `文件夹: \ControlCenter
主机名:          DESKTOP
任务名:          \ControlCenter\ControlCenter
下次运行时间:    N/A
状态:            就绪`,
			wantExists:  true,
			wantEnabled: true,
		},
		{
			name: "zh-CN disabled",
			out: `文件夹: \ControlCenter
任务名:          \ControlCenter\ControlCenter
状态:            已禁用`,
			wantExists:  true,
			wantEnabled: false,
		},
		{
			name: "en-US ready",
			out: `Folder: \ControlCenter
TaskName:      \ControlCenter\ControlCenter
Next Run Time: N/A
Status:        Ready`,
			wantExists:  true,
			wantEnabled: true,
		},
		{
			name: "en-US disabled",
			out: `Folder: \ControlCenter
TaskName:      \ControlCenter\ControlCenter
Next Run Time: N/A
Status:        Disabled`,
			wantExists:  true,
			wantEnabled: false,
		},
		{
			name: "en-US running",
			out: `TaskName:      \ShenzhouFanControl
Status:        Running`,
			wantExists:  true,
			wantEnabled: true,
		},
		{
			name: "zh-CN win11 mode disabled",
			out: `文件夹: \ControlCenter
主机名:       ZEROHH-PC
任务名:       \ControlCenter\ControlCenter
下次运行时间: N/A
模式:         已禁用
登录状态:     交互方式/后台方式`,
			wantExists:  true,
			wantEnabled: false,
		},
		{
			name: "zh-CN win11 mode ready",
			out: `文件夹: \ControlCenter
任务名:       \ControlCenter\ControlCenter
模式:         就绪`,
			wantExists:  true,
			wantEnabled: true,
		},
		{
			name:        "garbage error text",
			out:         "ERROR: The system cannot find the file specified.",
			wantExists:  false,
			wantEnabled: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ex, en := ParseTaskEnabled(tc.out)
			if ex != tc.wantExists || en != tc.wantEnabled {
				t.Fatalf("ParseTaskEnabled() = (%v, %v), want (%v, %v)", ex, en, tc.wantExists, tc.wantEnabled)
			}
		})
	}
}

func TestBuildTaskXML(t *testing.T) {
	bootXML := buildBootTaskXML(`D:\test\a&b\shenzhou-fan.exe`, "--service")
	for _, want := range []string{
		"<BootTrigger>",
		"<UserId>S-1-5-18</UserId>",
		"<DisallowStartIfOnBatteries>false</DisallowStartIfOnBatteries>",
		"<StopIfGoingOnBatteries>false</StopIfGoingOnBatteries>",
		"<ExecutionTimeLimit>PT0S</ExecutionTimeLimit>",
		"<RestartOnFailure>",
		"<Interval>PT1M</Interval>",
		"<Count>3</Count>",
		"<LogonType>ServiceAccount</LogonType>",
		"<Arguments>--service</Arguments>",
		`D:\test\a&amp;b\shenzhou-fan.exe`,
	} {
		if !strings.Contains(bootXML, want) {
			t.Fatalf("boot XML missing %q:\n%s", want, bootXML)
		}
	}
}
