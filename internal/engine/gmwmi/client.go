package gmwmi

import (
	"bufio"
	"context"
	"encoding/hex"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"shenzhou_fan/internal/process"
)

const cliTimeout = 5 * time.Second

// Event represents a live GMC_WMIEvent hotkey/hardware notification.
type Event struct {
	Timestamp string `json:"timestamp"`
	RawHex    string `json:"raw_hex"`
	Summary   string `json:"summary"`
}

// Client talks to root\wmi:RW_GMWMI through a persistent `GmwmiCli.exe serve`
// pipe (eliminating per-second .NET process spawns) and streams GMC_WMIEvent.
type Client struct {
	CliPath  string
	DryRun   bool
	Logger   *log.Logger
	mu       sync.Mutex
	srvCmd   *exec.Cmd
	srvIn    io.WriteCloser
	srvOut   *bufio.Scanner
	srvReady bool
}

func NewClient(cliPath string, dryRun bool, logger *log.Logger) *Client {
	if logger == nil {
		logger = log.Default()
	}
	return &Client{CliPath: cliPath, DryRun: dryRun, Logger: logger}
}

func (c *Client) Available() bool {
	if c == nil || c.CliPath == "" {
		return false
	}
	st, err := os.Stat(c.CliPath)
	return err == nil && !st.IsDir()
}

// Close shuts down the persistent GmwmiCli serve child process if running.
func (c *Client) Close() {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.closeServerLocked()
}

func (c *Client) closeServerLocked() {
	if c.srvIn != nil {
		_, _ = io.WriteString(c.srvIn, "quit\n")
		_ = c.srvIn.Close()
		c.srvIn = nil
	}
	if c.srvCmd != nil {
		cmd := c.srvCmd
		c.srvCmd = nil
		done := make(chan struct{})
		go func() {
			_ = cmd.Wait()
			close(done)
		}()
		select {
		case <-done:
		case <-time.After(1 * time.Second):
			if cmd.Process != nil {
				_ = cmd.Process.Kill()
			}
			<-done
		}
	}
	c.srvOut = nil
	c.srvReady = false
}

func (c *Client) ensureServerLocked() error {
	if c.srvReady && c.srvCmd != nil && c.srvIn != nil && c.srvOut != nil {
		return nil
	}
	c.closeServerLocked()
	cmd := exec.Command(c.CliPath, "serve")
	cmd.Dir = filepath.Dir(c.CliPath)
	cmd.SysProcAttr = process.HiddenSysProcAttr()
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		return err
	}
	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		return err
	}
	sc := bufio.NewScanner(stdout)
	readyCh := make(chan bool, 1)
	go func() {
		ok := sc.Scan() && strings.TrimSpace(sc.Text()) == "READY"
		readyCh <- ok
	}()
	select {
	case ok := <-readyCh:
		if !ok {
			if cmd.Process != nil {
				_ = cmd.Process.Kill()
			}
			_ = stdin.Close()
			_ = cmd.Wait()
			return fmt.Errorf("GmwmiCli serve 启动失败（未收到 READY）")
		}
	case <-time.After(cliTimeout):
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
		_ = stdin.Close()
		_ = cmd.Wait()
		return fmt.Errorf("GmwmiCli serve 启动超时")
	}
	c.srvCmd = cmd
	c.srvIn = stdin
	c.srvOut = sc
	c.srvReady = true
	return nil
}

func (c *Client) callServerLocked(ctx context.Context, line string) (string, error) {
	var lastErr error
	for attempt := 0; attempt < 2; attempt++ {
		if err := c.ensureServerLocked(); err != nil {
			lastErr = err
			continue
		}
		if _, err := io.WriteString(c.srvIn, line+"\n"); err != nil {
			c.closeServerLocked()
			lastErr = err
			continue
		}
		type scanRes struct {
			line string
			ok   bool
		}
		ch := make(chan scanRes, 1)
		sc := c.srvOut
		go func() {
			if sc.Scan() {
				ch <- scanRes{line: strings.TrimSpace(sc.Text()), ok: true}
			} else {
				ch <- scanRes{ok: false}
			}
		}()
		select {
		case <-ctx.Done():
			c.closeServerLocked()
			return "", ctx.Err()
		case <-time.After(cliTimeout):
			c.closeServerLocked()
			lastErr = fmt.Errorf("GmwmiCli serve 响应超时")
		case r := <-ch:
			if !r.ok {
				c.closeServerLocked()
				lastErr = fmt.Errorf("GmwmiCli serve 管道已断开")
				continue
			}
			if strings.HasPrefix(r.line, "OK ") {
				return strings.TrimSpace(r.line[3:]), nil
			}
			if strings.HasPrefix(r.line, "ERR ") {
				return "", fmt.Errorf("GmwmiCli %s", strings.TrimSpace(r.line[4:]))
			}
			return "", fmt.Errorf("GmwmiCli 无效响应: %s", r.line)
		}
	}
	return "", lastErr
}

func (c *Client) Transfer(ctx context.Context, req Buffer) (Buffer, error) {
	var resp Buffer
	if c.DryRun {
		c.Logger.Printf("GMWMI Dry-Run: a0=0x%04X a1=0x%04X a2=%d a3=%d a4=%d", req.A0(), req.A1(), req.A2(), req.A3(), req.A4())
		return resp, nil
	}
	if !c.Available() {
		return resp, fmt.Errorf("缺少 GmwmiCli.exe: %s", c.CliPath)
	}
	c.mu.Lock()
	defer c.mu.Unlock()

	hexOut, err := c.callServerLocked(ctx, "xfer "+hex.EncodeToString(req[:]))
	if err != nil {
		return resp, err
	}
	raw, err := hex.DecodeString(hexOut)
	if err != nil {
		return resp, fmt.Errorf("解析 GMWMI 返回失败: %w", err)
	}
	if len(raw) != BufferSize {
		return resp, fmt.Errorf("GMWMI 返回 %d 字节，期望 %d", len(raw), BufferSize)
	}
	copy(resp[:], raw)
	return resp, nil
}

func (c *Client) ReadRaw(ctx context.Context) (Buffer, error) {
	var resp Buffer
	if !c.Available() {
		return resp, fmt.Errorf("缺少 GmwmiCli.exe: %s", c.CliPath)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	hexOut, err := c.callServerLocked(ctx, "read")
	if err != nil {
		return resp, err
	}
	raw, err := hex.DecodeString(hexOut)
	if err != nil || len(raw) != BufferSize {
		return resp, fmt.Errorf("无效 RW_GMWMI 缓冲")
	}
	copy(resp[:], raw)
	return resp, nil
}

func (c *Client) Detect(ctx context.Context) (Capabilities, error) {
	resp, err := c.Transfer(ctx, NewRequest(CmdRead, SubCapabilities, 0, 0, 0))
	if err != nil {
		return Capabilities{}, err
	}
	return ParseCapabilities(resp), nil
}

func (c *Client) ReadSensors(ctx context.Context, support3Fan bool) (Sensors, error) {
	resp, err := c.Transfer(ctx, NewRequest(CmdRead, SubSensors, 0, 0, 0))
	if err != nil {
		return Sensors{}, err
	}
	s := ParseSensors(resp)
	if support3Fan {
		if sysResp, err := c.Transfer(ctx, NewRequest(CmdRead, SubSysSensors, 0, 0, 0)); err == nil {
			s.SysTemp, s.SysRPM = ParseSysSensors(sysResp)
		}
	}
	return s, nil
}

func (c *Client) ReadHardwareStatus(ctx context.Context) (Buffer, error) {
	return c.Transfer(ctx, NewRequest(CmdRead, SubHardwareStatus, 0, 0, 0))
}

func (c *Client) ReadHardwareStatusParsed(ctx context.Context) (HardwareStatus, Buffer, error) {
	b, err := c.Transfer(ctx, NewRequest(CmdRead, SubHardwareStatus, 0, 0, 0))
	return ParseHardwareStatus(b), b, err
}

// SetTouchpad enables (TPON) or disables (TPOF) the touchpad via 0xFB00 / 0x0202.
func (c *Client) SetTouchpad(ctx context.Context, enable bool) (Buffer, error) {
	var v uint32
	if enable {
		v = 1
	}
	return c.Transfer(ctx, NewRequest(CmdWrite, SubHardwareStatus, v, 0, 0))
}

func (c *Client) ReadDisplayMode(ctx context.Context) (uint32, Buffer, error) {
	b, err := c.Transfer(ctx, NewRequest(CmdRead, SubDisplayMode, 0, 0, 0))
	return b.A2(), b, err
}

func (c *Client) ReadDisplayStatus(ctx context.Context) (DisplayStatus, Buffer, error) {
	b, err := c.Transfer(ctx, NewRequest(CmdRead, SubDisplayMode, 0, 0, 0))
	return ParseDisplayStatus(b), b, err
}

func (c *Client) SetDisplayMode(ctx context.Context, mode uint32) (Buffer, error) {
	return c.Transfer(ctx, NewRequest(CmdWrite, SubDisplayMode, mode, 0, 0))
}

func (c *Client) ReadHSR(ctx context.Context) (uint32, Buffer, error) {
	b, err := c.Transfer(ctx, NewRequest(CmdRead, SubHSR, 0, 0, 0))
	return b.A2(), b, err
}

func (c *Client) SetHSR(ctx context.Context, mode uint32) (Buffer, error) {
	return c.Transfer(ctx, NewRequest(CmdWrite, SubHSR, mode, 0, 0))
}

func (c *Client) ReadLED(ctx context.Context) (Buffer, error) {
	return c.Transfer(ctx, NewRequest(CmdRead, SubLED, 0, 0, 0))
}

func (c *Client) SetLED(ctx context.Context, zone, data32 uint32) (Buffer, error) {
	return c.Transfer(ctx, NewRequest(CmdWrite, SubLED, zone, data32, 0))
}

// WinKeyRequest builds the exact SQ111 DSDT WSAA frame for EC[0x50].b0 (DWNK).
// a2=0 selects WinKey; a6=1 locks (disables) WinKey, a6=0 unlocks.
func WinKeyRequest(locked bool) Buffer {
	var v uint32
	if locked {
		v = 1
	}
	return NewRequestA6(CmdWrite, SubSensors, 0, 0, 0, 0, v)
}

func (c *Client) SetWinKey(ctx context.Context, locked bool) (Buffer, error) {
	return c.Transfer(ctx, WinKeyRequest(locked))
}

// FanBoostRequest is retained only for frame inspection tests.
// DO NOT send this frame on SQ111/P006B0: EC[0xD6] is actually the TRTM overheat threshold.
func FanBoostRequest(enable bool) Buffer {
	var a6 uint32
	if !enable {
		a6 = 1
	}
	return NewRequestA6(CmdWrite, SubSensors, 1, 0, 0, 0, a6)
}

// SetFanBoost intentionally refuses the unsafe WMI 0xFB00/0x0200 (a2=1) frame.
func (c *Client) SetFanBoost(_ context.Context, _ bool) (Buffer, error) {
	return Buffer{}, fmt.Errorf("已禁用 WMI 0xFB00/0x0200 (a2=1)：SQ111 P006B0 实测其写入 EC[0xD6] 主板过热阈值会误触发 0xF1，请通过 PawnIO 原子写入 EC[0xC3].b0 (FANM)")
}

// ReadPowerMode reads the real hardware power mode EC[0x95] (APMD: 0=狂暴, 1=游戏, 2=办公).
func (c *Client) ReadPowerMode(ctx context.Context) (uint32, Buffer, error) {
	b, err := c.Transfer(ctx, NewRequest(CmdRead, SubPowerMode, 0, 0, 0))
	return b.A2(), b, err
}

func (c *Client) SetPowerMode(ctx context.Context, mode uint32) (Buffer, error) {
	return c.Transfer(ctx, NewRequest(CmdWrite, SubPowerMode, mode, 0, 0))
}

func (c *Client) ReadFanMode(ctx context.Context) (uint32, Buffer, error) {
	b, err := c.Transfer(ctx, NewRequest(CmdRead, SubFanMode, 0, 0, 0))
	return b.A2(), b, err
}

func (c *Client) SetFanMode(ctx context.Context, userMode bool) (Buffer, error) {
	var v uint32
	if userMode {
		v = 1
	}
	return c.Transfer(ctx, NewRequest(CmdWrite, SubFanMode, v, 0, 0))
}

func (c *Client) SetFanSpeed(ctx context.Context, cpu, gpu, sys uint8) (Buffer, error) {
	return c.Transfer(ctx, NewRequest(CmdWrite, SubFanData, uint32(cpu), uint32(gpu), uint32(sys)))
}

func (c *Client) ReadDefaultFanData(ctx context.Context) (Buffer, error) {
	return c.Transfer(ctx, NewRequest(CmdRead, SubFanData, 0, 0, 0))
}

func (c *Client) ClearEvent(ctx context.Context, flag uint32) error {
	_, err := c.Transfer(ctx, NewRequest(CmdWrite, SubClearEvent, flag, 0, 0))
	return err
}

// WatchEvents launches `GmwmiCli.exe events` and streams GMC_WMIEvent notifications.
func (c *Client) WatchEvents(ctx context.Context, onEvent func(Event)) error {
	if !c.Available() {
		return fmt.Errorf("缺少 GmwmiCli.exe")
	}
	cmd := exec.CommandContext(ctx, c.CliPath, "events")
	cmd.Dir = filepath.Dir(c.CliPath)
	cmd.SysProcAttr = process.HiddenSysProcAttr()
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	stdin, _ := cmd.StdinPipe()
	defer func() {
		if stdin != nil {
			_ = stdin.Close()
		}
	}()
	if err := cmd.Start(); err != nil {
		return err
	}
	sc := bufio.NewScanner(stdout)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || line == "READY" {
			continue
		}
		parts := strings.SplitN(line, " ", 2)
		ev := Event{Timestamp: parts[0]}
		if len(parts) == 2 {
			ev.RawHex = parts[1]
			ev.Summary = summarizeEvent(parts[1])
		}
		if onEvent != nil {
			onEvent(ev)
		}
	}
	return cmd.Wait()
}

// ParseBoostEvent decodes GMC_WMIEvent payloads for Fn+1 Cooling Boost:
// byte[1] == 3 indicates Cooling Boost, byte[3] != 0 means ON.
func ParseBoostEvent(hexStr string) (on bool, ok bool) {
	b, err := hex.DecodeString(strings.TrimSpace(hexStr))
	if err != nil || len(b) < 4 || b[1] != 3 {
		return false, false
	}
	return b[3] != 0, true
}

func summarizeEvent(hexStr string) string {
	b, err := hex.DecodeString(strings.TrimSpace(hexStr))
	if err != nil || len(b) < 4 {
		return "原始事件"
	}
	switch b[1] {
	case 3:
		if b[3] != 0 {
			return "Fn+1 / Fn+* 强冷满速: 开启"
		}
		return "Fn+1 / Fn+* 强冷满速: 关闭"
	case 5:
		return "电源适配器插拔事件"
	}
	switch b[0] {
	case 0x01:
		return "Fn 性能模式热键"
	case 0x02:
		return "摄像头开关热键"
	case 0x03:
		return "背光/亮度热键"
	default:
		return fmt.Sprintf("事件 0x%02X 0x%02X 0x%02X 0x%02X", b[0], b[1], b[2], b[3])
	}
}
