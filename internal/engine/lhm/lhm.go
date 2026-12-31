package lhm

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"
	"unicode/utf16"

	"shenzhou_fan/internal/process"
)

type Temps struct {
	CPU *float64
	GPU *float64
}

// Reader runs a persistent hidden PowerShell bridge loading LibreHardwareMonitorLib.dll.
// Fixes buglyz/ecc's audit findings: rejects {cpu:null,gpu:null} as failure (doesn't reset
// backoff) and picks sensors by stable name/max rather than brittle array index.
type Reader struct {
	DLLPath string
	Logger  *log.Logger

	mu       sync.Mutex
	cmd      *exec.Cmd
	stdin    *bufio.Writer
	stdout   *bufio.Reader
	failures int
	retryAt  time.Time
}

const psBridgeScript = `
$ErrorActionPreference = 'Stop'
$dll = $env:SFAN_LHM_DLL
Add-Type -Path $dll
$comp = New-Object LibreHardwareMonitor.Hardware.Computer
$comp.IsCpuEnabled = $true
$comp.IsGpuEnabled = $true
$comp.Open()
while ($true) {
    $line = [Console]::In.ReadLine()
    if ($null -eq $line -or $line -eq 'quit') { break }
    $cpu = $null; $gpu = $null
    foreach ($hw in $comp.Hardware) {
        $hw.Update()
        foreach ($s in $hw.Sensors) {
            if ($s.SensorType -ne [LibreHardwareMonitor.Hardware.SensorType]::Temperature) { continue }
            $v = $s.Value
            if ($null -eq $v -or $v -le 0 -or $v -gt 130) { continue }
            if ($hw.HardwareType -eq [LibreHardwareMonitor.Hardware.HardwareType]::Cpu) {
                if ($s.Name -match 'Package|Core Max|Core Average') {
                    if ($null -eq $cpu -or $v -gt $cpu) { $cpu = [double]$v }
                } elseif ($null -eq $cpu) {
                    $cpu = [double]$v
                }
            } elseif ($hw.HardwareType.ToString() -match 'Gpu') {
                if ($s.Name -match 'Core|Hot Spot|GPU') {
                    if ($null -eq $gpu -or $v -gt $gpu) { $gpu = [double]$v }
                } elseif ($null -eq $gpu) {
                    $gpu = [double]$v
                }
            }
        }
    }
    $obj = @{ cpu = $cpu; gpu = $gpu }
    [Console]::Out.WriteLine(($obj | ConvertTo-Json -Compress))
    [Console]::Out.Flush()
}
$comp.Close()
`

func New(dllPath string, logger *log.Logger) *Reader {
	if logger == nil {
		logger = log.Default()
	}
	return &Reader{DLLPath: dllPath, Logger: logger}
}

func (r *Reader) Available() bool {
	if r == nil || r.DLLPath == "" {
		return false
	}
	st, err := os.Stat(r.DLLPath)
	return err == nil && !st.IsDir()
}

func (r *Reader) ensureLocked() error {
	if r.cmd != nil {
		return nil
	}
	if !r.Available() {
		return fmt.Errorf("LibreHardwareMonitorLib.dll 不存在: %s", r.DLLPath)
	}
	if time.Now().Before(r.retryAt) {
		return fmt.Errorf("LHM 退避中")
	}
	enc := encodeUTF16Base64(psBridgeScript)
	cmd := exec.Command("powershell.exe", "-NoProfile", "-NonInteractive", "-EncodedCommand", enc)
	cmd.Env = append(os.Environ(), "SFAN_LHM_DLL="+r.DLLPath)
	cmd.SysProcAttr = process.HiddenSysProcAttr()
	inPipe, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	outPipe, err := cmd.StdoutPipe()
	if err != nil {
		_ = inPipe.Close()
		return err
	}
	if err := cmd.Start(); err != nil {
		_ = inPipe.Close()
		_ = outPipe.Close()
		return err
	}
	r.cmd = cmd
	r.stdin = bufio.NewWriter(inPipe)
	r.stdout = bufio.NewReader(outPipe)
	return nil
}

func (r *Reader) Read() Temps {
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := r.ensureLocked(); err != nil {
		return Temps{}
	}
	if _, err := r.stdin.WriteString("read\n"); err != nil {
		r.resetLocked(err)
		return Temps{}
	}
	if err := r.stdin.Flush(); err != nil {
		r.resetLocked(err)
		return Temps{}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	ch := make(chan string, 1)
	errCh := make(chan error, 1)
	go func() {
		line, err := r.stdout.ReadString('\n')
		if err != nil {
			errCh <- err
			return
		}
		ch <- line
	}()
	select {
	case line := <-ch:
		var parsed struct {
			CPU *float64 `json:"cpu"`
			GPU *float64 `json:"gpu"`
		}
		if err := json.Unmarshal([]byte(strings.TrimSpace(line)), &parsed); err != nil {
			r.resetLocked(err)
			return Temps{}
		}
		if parsed.CPU == nil && parsed.GPU == nil {
			r.failures++
			if r.failures >= 5 {
				r.resetLocked(fmt.Errorf("连续返回空温度"))
			}
			return Temps{}
		}
		r.failures = 0
		return Temps{CPU: parsed.CPU, GPU: parsed.GPU}
	case err := <-errCh:
		r.resetLocked(err)
		return Temps{}
	case <-ctx.Done():
		r.resetLocked(ctx.Err())
		return Temps{}
	}
}

func (r *Reader) resetLocked(err error) {
	if r.cmd != nil {
		_ = r.cmd.Process.Kill()
		_, _ = r.cmd.Process.Wait()
		r.cmd = nil
		r.stdin = nil
		r.stdout = nil
	}
	r.failures++
	backoff := time.Second << min(r.failures, 5)
	if backoff > 30*time.Second {
		backoff = 30 * time.Second
	}
	r.retryAt = time.Now().Add(backoff)
	r.Logger.Printf("LHM 读取器重置 (%v)，%s 后重试", err, backoff)
}

func (r *Reader) Close() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.cmd != nil {
		if r.stdin != nil {
			_, _ = r.stdin.WriteString("quit\n")
			_ = r.stdin.Flush()
		}
		_ = r.cmd.Process.Kill()
		_, _ = r.cmd.Process.Wait()
		r.cmd = nil
	}
	return nil
}

func encodeUTF16Base64(s string) string {
	u := utf16.Encode([]rune(s))
	b := make([]byte, len(u)*2)
	for i, v := range u {
		b[i*2] = byte(v)
		b[i*2+1] = byte(v >> 8)
	}
	return base64.StdEncoding.EncodeToString(b)
}
