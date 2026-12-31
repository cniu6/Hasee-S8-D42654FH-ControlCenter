package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"runtime/debug"
	"time"

	"shenzhou_fan/internal/admin"
	"shenzhou_fan/internal/app"
	"shenzhou_fan/internal/config"
	"shenzhou_fan/internal/controller"
	"shenzhou_fan/internal/instance"
	"shenzhou_fan/internal/logging"
	"shenzhou_fan/internal/paths"
	"shenzhou_fan/internal/session"
	uiapp "shenzhou_fan/internal/ui"
	"shenzhou_fan/internal/watchdog"
)

const maxCrashLogBytes = 2 * 1024 * 1024

// setupCrashOutput redirects unrecovered Go runtime panics and fatal crashes
// across all goroutines to crash.log with simple 2 MB rotation.
func setupCrashOutput(crashPath string) *os.File {
	if crashPath == "" {
		return nil
	}
	_ = os.MkdirAll(filepath.Dir(crashPath), 0o755)
	if st, err := os.Stat(crashPath); err == nil && st.Size() > maxCrashLogBytes {
		bak := crashPath + ".1"
		_ = os.Remove(bak)
		_ = os.Rename(crashPath, bak)
	}
	f, err := os.OpenFile(crashPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return nil
	}
	if err := debug.SetCrashOutput(f, debug.CrashOptions{}); err != nil {
		_ = f.Close()
		return nil
	}
	return f
}

func main() {
	dryRun := flag.Bool("dry-run", false, "do not write to EC/WMI fan registers")
	simulate := flag.Bool("simulate", false, "use simulated temperatures and RPM for UI preview")
	noElevate := flag.Bool("no-elevate", false, "skip automatic Windows UAC elevation prompt")
	waitMutex := flag.Bool("wait-mutex", false, "internal: wait briefly for prior instance to release lock")
	replaceInst := flag.Bool("replace", false, "gracefully shut down an existing instance before starting")
	serviceMode := flag.Bool("service", false, "run headless background daemon (used by SYSTEM ONSTART boot task)")
	trayOnly := flag.Bool("tray-only", false, "start hidden in system tray")
	shutdown := flag.Bool("shutdown", false, "signal running instance to exit gracefully")
	watchdogMode := flag.Bool("watchdog", false, "internal: run detached fan-release watchdog")
	watchdogPID := flag.Int("watchdog-pid", 0, "internal: parent PID for zero-disk kernel event watchdog")
	watchdogHB := flag.String("watchdog-heartbeat", "", "internal: legacy heartbeat file path")
	watchdogTimeout := flag.Int("watchdog-timeout", 30, "internal: heartbeat timeout seconds")
	watchdogStateDir := flag.String("watchdog-state-dir", "", "internal: state directory for crash-loop guard")
	watchdogCrashLog := flag.String("watchdog-crash-log", "", "internal: crash log path")
	watchdogRelaunch := flag.String("watchdog-relaunch-mode", "none", "internal: tray | service | none")
	pawnModule := flag.String("pawnio-module", "", "internal: LpcACPIEC.bin path")
	flag.Parse()

	if *shutdown {
		if err := instance.SignalShutdown(instance.DefaultShutdownEventName); err != nil {
			fmt.Fprintf(os.Stderr, "发送退出信号失败: %v\n", err)
			os.Exit(1)
		}
		return
	}

	p := paths.Discover(controller.AppName)
	crashPath := p.CrashLogPath
	if *watchdogCrashLog != "" {
		crashPath = *watchdogCrashLog
	}
	if cf := setupCrashOutput(crashPath); cf != nil {
		defer cf.Close()
	}

	if *watchdogMode {
		logger, closeLog := logging.New(p.LogPath)
		defer closeLog()
		mod := *pawnModule
		if mod == "" {
			mod = p.PawnIOModule
		}
		stateDir := *watchdogStateDir
		if stateDir == "" {
			stateDir = p.StateDir
		}
		watchdog.RunLoop(watchdog.Config{
			ParentPID:     *watchdogPID,
			HeartbeatPath: *watchdogHB,
			ModulePath:    mod,
			Timeout:       time.Duration(*watchdogTimeout) * time.Second,
			StateDir:      stateDir,
			CrashLogPath:  crashPath,
			RelaunchMode:  *watchdogRelaunch,
		}, logger.Logger)
		return
	}

	// Request standard Windows UAC elevation BEFORE acquiring the single-instance mutex
	// so the non-elevated launcher never blocks the elevated copy.
	preCfg, _ := config.Load(p.ConfigPath)
	if preCfg.AutoElevate && !*dryRun && !*simulate && !*noElevate && !*serviceMode && !admin.IsElevated() {
		if err := admin.RelaunchElevated(os.Args[1:]); err == nil {
			return
		}
		// If the user cancels UAC, continue gracefully in read-only Dry-Run mode.
		*dryRun = true
	}

	if *replaceInst {
		_ = instance.SignalShutdown(instance.DefaultShutdownEventName)
	}

	guard, acquired, err := instance.Acquire(instance.DefaultMutexName)
	if (*waitMutex || *replaceInst) && err == nil && !acquired {
		retries := 15
		if *replaceInst {
			retries = 25
		}
		for i := 0; i < retries && !acquired; i++ {
			time.Sleep(200 * time.Millisecond)
			guard, acquired, err = instance.Acquire(instance.DefaultMutexName)
		}
	}
	if err != nil {
		log.Fatalf("单实例锁创建失败: %v", err)
	}
	if !acquired {
		log.Println("已有 ShenzhouFan 实例在运行")
		return
	}
	defer guard.Release()

	cleaned := watchdog.CleanStaleHeartbeats(p.StateDir)

	sl, err := instance.NewShutdownListener(instance.DefaultShutdownEventName)
	if err == nil {
		defer sl.Close()
	}

	svc := app.NewService(*simulate, *dryRun)
	if cleaned > 0 {
		svc.Logger.Printf("已清理 %d 个历史残留死进程心跳文件", cleaned)
	}
	if *serviceMode {
		svc.SetServiceMode(true)
	}
	svc.Start()
	defer svc.Stop()

	if *serviceMode {
		svc.SetUIActive(false)
		svcCtx, svcCancel := context.WithCancel(context.Background())
		defer svcCancel()
		go session.WatchAndSpawnDesktopTray(svcCtx, p.StartupTarget, []string{"--tray-only", "--replace"}, svc.Logger.Logger)
		svc.Logger.Print("以开机免登录 SYSTEM 最高级服务模式运行 (--service)，检测到桌面登录后将自动拉起管理员静默托盘并移交")
		if sl != nil {
			<-sl.Done()
		} else {
			select {}
		}
		svcCancel()
		return
	}

	if sl != nil {
		go func() {
			<-sl.Done()
			svc.Stop()
			os.Exit(0)
		}()
	}

	desktop := uiapp.New(svc)
	if err := desktop.Run(*trayOnly); err != nil {
		log.Fatal(err)
	}
}
