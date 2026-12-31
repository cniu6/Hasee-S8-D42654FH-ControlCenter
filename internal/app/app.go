package app

import (
	"context"
	"encoding/hex"
	"fmt"
	"math"
	"runtime"
	"sync"
	"sync/atomic"
	"time"

	"shenzhou_fan/internal/config"
	"shenzhou_fan/internal/controller"
	"shenzhou_fan/internal/engine/gmwmi"
	"shenzhou_fan/internal/engine/gpuclk"
	"shenzhou_fan/internal/engine/hwswitch"
	"shenzhou_fan/internal/engine/lhm"
	"shenzhou_fan/internal/engine/nvml"
	"shenzhou_fan/internal/engine/pawnio"
	"shenzhou_fan/internal/engine/powerctl"
	"shenzhou_fan/internal/engine/powerplan"
	"shenzhou_fan/internal/engine/sysinfo"
	"shenzhou_fan/internal/logging"
	"shenzhou_fan/internal/memclean"
	"shenzhou_fan/internal/nl5"
	"shenzhou_fan/internal/paths"
	"shenzhou_fan/internal/platform"
	"shenzhou_fan/internal/startup"
	"shenzhou_fan/internal/watchdog"
)

// Backends implement controller.FanBackend (and optional controller.BoostBackend).
type dryRunBackend struct{ logger *logging.RingLogger }

func (d dryRunBackend) Name() string { return controller.EngineDryRun }
func (d dryRunBackend) WriteCaps(_ context.Context, f1, f2 byte) (bool, bool) {
	d.logger.Printf("[只读预演·未写入硬件] 预演闭环目标转速 Fan1=0x%02X (%d%% ≈%d RPM) Fan2=0x%02X (%d%% ≈%d RPM)",
		f1, f1, int(f1)*54, f2, f2, int(f2)*52)
	return true, true
}
func (d dryRunBackend) Release(_ context.Context) (bool, bool) {
	d.logger.Print("[只读预演·未写入硬件] 预演释放风扇至 BIOS 自动曲线 (0xFF)")
	return true, true
}
func (d dryRunBackend) SetBoost(_ context.Context, on bool) bool {
	d.logger.Printf("[只读预演·未写入硬件] 预演硬件强冷=%t (EC[0xC3].b0 FANM)", on)
	return true
}

type pawnIOBackend struct {
	dev    *pawnio.Device
	writer *pawnio.Writer
}

func (p *pawnIOBackend) Name() string { return controller.EnginePawnIO }
func (p *pawnIOBackend) WriteCaps(ctx context.Context, f1, f2 byte) (bool, bool) {
	c1, cancel1 := context.WithTimeout(ctx, 4*time.Second)
	ok1 := p.writer.WriteByte(c1, controller.ECRegFan1, f1)
	cancel1()
	c2, cancel2 := context.WithTimeout(ctx, 4*time.Second)
	ok2 := p.writer.WriteByte(c2, controller.ECRegFan2, f2)
	cancel2()
	return ok1, ok2
}
func (p *pawnIOBackend) Release(ctx context.Context) (bool, bool) {
	c1, cancel1 := context.WithTimeout(ctx, 4*time.Second)
	ok1 := p.writer.WriteByte(c1, controller.ECRegFan1, controller.ECReleaseValue)
	if !ok1 && p.dev != nil {
		ok1 = p.dev.WriteECForced(c1, controller.ECRegFan1, controller.ECReleaseValue) == nil
	}
	cancel1()
	c2, cancel2 := context.WithTimeout(ctx, 4*time.Second)
	ok2 := p.writer.WriteByte(c2, controller.ECRegFan2, controller.ECReleaseValue)
	if !ok2 && p.dev != nil {
		ok2 = p.dev.WriteECForced(c2, controller.ECRegFan2, controller.ECReleaseValue) == nil
	}
	cancel2()
	return ok1, ok2
}
func (p *pawnIOBackend) SetBoost(ctx context.Context, on bool) bool {
	if p.writer == nil {
		return false
	}
	c, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	_, ok := p.writer.WriteBit(c, controller.ECRegFanMax, 0x01, on)
	return ok
}

// Service owns all hardware engines, telemetry, config, controller, and diagnostics state.
type Service struct {
	Paths    paths.Paths
	Logger   *logging.RingLogger
	Platform platform.Info

	GMWMI   *gmwmi.Client
	NVML    *nvml.Client
	SysInfo *sysinfo.Reader
	LHM     *lhm.Reader

	Ctrl *controller.Controller

	mu            sync.RWMutex
	Cfg           config.Config
	Caps          gmwmi.Capabilities
	HWStatus      gmwmi.HardwareStatus
	DisplayStatus gmwmi.DisplayStatus
	PowerModeHW    *uint32
	ManualBoost    bool
	BoostStartedAt time.Time
	FanMaxHW       *bool
	WinKeyLocked   *bool
	Sys            sysinfo.Stats
	GPU           nvml.Stats
	NL5           nl5.State
	PowerPlans    []powerplan.Scheme
	PowerState     powerctl.State
	GPUCaps        gpuclk.Caps
	ECVersion       string
	CPUPower        *pawnio.CPUPower
	CPUPowerStatus  pawnio.CPUPowerStatus
	CPUThrottle     pawnio.CPUThrottleStatus
	CPUPowerErr     string
	CPUPowerW       float64
	HasCPUPowerW    bool
	ECPowerBudgetL1 byte
	ECPowerBudgetL2 byte
	SelfMemMB       float64
	AppGoroutines   int
	StartedAt       time.Time
	LastHealthCheck string
	HealthChecks    []HealthCheckItem
	LastTrimMsg     string
	Camera         hwswitch.DeviceState
	DisplayMode   *uint32
	HSRMode       *uint32
	LEDHex        string
	PawnIODev     *pawnio.Device
	PawnIOErr     string
	Events        []gmwmi.Event
	LastAlert     string
	ECDump        [256]byte
	PrevECDump    [256]byte
	HasECDump     bool
	HasPrevDump   bool
	LastWMIHex    string
	LastWMISum    string
	Simulate       bool
	ServiceMode    bool
	BootOn         bool
	OEMTaskExists  bool
	OEMTaskEnabled bool
	uiActive       atomic.Bool
	uiWake         chan struct{}
	hbStop         chan struct{}
	wdHandle       *watchdog.Handle
	evCancel       context.CancelFunc
	bgCancel       context.CancelFunc
	stopOnce       sync.Once
	closeLogger    func()
}

func NewService(simulate bool, forceDryRun bool) *Service {
	p := paths.Discover(controller.AppName)
	logger, closeLog := logging.New(p.LogPath)
	cfg, corrupted := config.Load(p.ConfigPath)
	logger.SetDiskMode(cfg.DiskLogMode)
	info := platform.Detect()
	if forceDryRun || simulate || !info.ECWriteSafe {
		if !forceDryRun && !simulate && !info.ECWriteSafe {
			logger.Printf("机型 %s 尚未验证 EC 地图，安全强制回退 dryrun", info.ShortBadge())
		}
		cfg.WriteEngine = controller.EngineDryRun
	}
	for _, bak := range corrupted {
		logger.Printf("配置损坏已备份至: %s", bak)
	}

	logger.Printf("启动 ShenzhouFan | 平台=%s (%s) | profile=%s | write_engine=%s",
		info.ShortBadge(), info.Manufacturer, info.Profile, cfg.WriteEngine)

	oemExists, oemEnabled := startup.QueryOEMControlCenter()
	s := &Service{
		Paths:          p,
		Logger:         logger,
		Platform:       info,
		Cfg:            cfg,
		GMWMI:          gmwmi.NewClient(p.GMWMICli, simulate, logger.Logger),
		NVML:           nvml.New(),
		SysInfo:        sysinfo.New(),
		LHM:            lhm.New(p.HardwareDLL, logger.Logger),
		Simulate:       simulate,
		BootOn:         startup.IsBootEnabled(),
		OEMTaskExists:  oemExists,
		OEMTaskEnabled: oemEnabled,
		uiWake:         make(chan struct{}, 1),
		StartedAt:      time.Now(),
		closeLogger:    closeLog,
	}
	s.uiActive.Store(true)
	memclean.SetGoMemoryLimitMB(cfg.MemLimitMB)
	sysinfo.SetProcessPriority(cfg.ProcessPriority)

	s.RefreshPlatformInfo()
	backend := s.buildBackend(cfg.WriteEngine)
	s.Ctrl = controller.New(s.readControllerSensors, backend, s.ctrlSettings(cfg), logger.Logger)
	s.Ctrl.SetAlertHandler(func(msg string) {
		s.mu.Lock()
		s.LastAlert = msg
		s.mu.Unlock()
	})
	return s
}

func (s *Service) Start() {
	s.Ctrl.Start()

	bgCtx, bgCancel := context.WithCancel(context.Background())
	s.bgCancel = bgCancel
	go s.telemetryLoop(bgCtx)
	go s.monitorOEM(bgCtx)
	go s.autoTrimLoop(bgCtx)

	if s.GMWMI.Available() && !s.Simulate {
		evCtx, evCancel := context.WithCancel(context.Background())
		s.evCancel = evCancel
		go s.watchEvents(evCtx)
	}

	if !s.Simulate && s.Cfg.WriteEngine == controller.EnginePawnIO {
		s.startWatchdog()
	}
}

func (s *Service) Stop() {
	s.stopOnce.Do(func() {
		if s.evCancel != nil {
			s.evCancel()
		}
		if s.bgCancel != nil {
			s.bgCancel()
		}
		s.stopWatchdog()
		if s.Ctrl != nil {
			s.Ctrl.Stop()
		}
		s.mu.Lock()
		if s.CPUPower != nil {
			_ = s.CPUPower.Close()
			s.CPUPower = nil
		}
		if s.PawnIODev != nil {
			_ = s.PawnIODev.Close()
			s.PawnIODev = nil
		}
		s.mu.Unlock()
		if s.GMWMI != nil {
			s.GMWMI.Close()
		}
		if s.LHM != nil {
			_ = s.LHM.Close()
		}
		if s.NVML != nil {
			s.NVML.Close()
		}
		if s.SysInfo != nil {
			s.SysInfo.Close()
		}
		if s.closeLogger != nil {
			s.closeLogger()
		}
	})
}

// SetServiceMode marks headless SYSTEM service execution so the watchdog
// relaunches with --service rather than --tray-only after an unexpected crash.
func (s *Service) SetServiceMode(on bool) {
	s.mu.Lock()
	s.ServiceMode = on
	s.mu.Unlock()
}

func (s *Service) startWatchdog() {
	if s.hbStop != nil {
		return
	}
	relaunchMode := "tray"
	s.mu.RLock()
	if s.ServiceMode {
		relaunchMode = "service"
	}
	s.mu.RUnlock()
	h, err := watchdog.Start(watchdog.Config{
		Timeout:      watchdog.DefaultTimeout,
		ModulePath:   s.Paths.PawnIOModule,
		StateDir:     s.Paths.StateDir,
		CrashLogPath: s.Paths.CrashLogPath,
		RelaunchMode: relaunchMode,
	}, s.Logger.Logger)
	if err != nil {
		s.Logger.Printf("看门狗启动失败: %v", err)
		return
	}
	s.wdHandle = h
	s.hbStop = make(chan struct{})
	stopCh := s.hbStop
	go func() {
		tk := time.NewTicker(watchdog.HeartbeatInterval)
		defer tk.Stop()
		for {
			select {
			case <-tk.C:
				h.Pulse()
			case <-stopCh:
				return
			}
		}
	}()
}

func (s *Service) stopWatchdog() {
	if s.hbStop != nil {
		close(s.hbStop)
		s.hbStop = nil
	}
	if s.wdHandle != nil {
		s.wdHandle.Stop()
		s.wdHandle = nil
	}
}

func (s *Service) tryOpenCPUPower() (*pawnio.CPUPower, pawnio.CPUPowerStatus, string) {
	if s.Simulate {
		return nil, pawnio.CPUPowerStatus{}, ""
	}
	c, err := pawnio.OpenCPUPower(s.Paths.PawnIOMSRModule, s.Paths.PawnIOMCHBARModule, s.Logger.Logger)
	if err != nil {
		s.Logger.Printf("PawnIO CPU 功耗/RAPL 不可用（已跳过）: %v", err)
		return nil, pawnio.CPUPowerStatus{}, err.Error()
	}
	var st pawnio.CPUPowerStatus
	if serr_st, serr := c.ReadStatus(); serr == nil {
		st = serr_st
		s.Logger.Printf("PawnIO CPU 功耗墙: MSR=%d/%dW MCHBAR=%d/%dW locked=%t",
			st.MSRPL1W, st.MSRPL2W, st.BIOSPL1W, st.BIOSPL2W, st.Locked)
	}
	return c, st, ""
}

func (s *Service) buildBackend(engine string) controller.FanBackend {
	s.mu.Lock()
	oldDev := s.PawnIODev
	oldCP := s.CPUPower
	s.PawnIODev = nil
	s.CPUPower = nil
	s.PawnIOErr = ""
	s.CPUPowerErr = ""
	s.HasCPUPowerW = false
	s.mu.Unlock()
	if oldCP != nil {
		_ = oldCP.Close()
	}
	if oldDev != nil {
		_ = oldDev.Close()
	}

	if s.Simulate {
		return dryRunBackend{logger: s.Logger}
	}
	if engine == controller.EngineDryRun {
		// Allow read-only CPU RAPL wattage & MCHBAR monitoring even in Dry-Run when elevated.
		cp, cpSt, cpErr := s.tryOpenCPUPower()
		s.mu.Lock()
		s.CPUPower = cp
		s.CPUPowerStatus = cpSt
		s.CPUPowerErr = cpErr
		s.mu.Unlock()
		return dryRunBackend{logger: s.Logger}
	}
	switch engine {
	case controller.EnginePawnIO:
		dev, err := pawnio.Open(s.Paths.PawnIOModule, s.Logger.Logger)
		if err != nil {
			cp, cpSt, cpErr := s.tryOpenCPUPower()
			s.mu.Lock()
			s.PawnIOErr = err.Error()
			s.CPUPower = cp
			s.CPUPowerStatus = cpSt
			s.CPUPowerErr = cpErr
			s.mu.Unlock()
			s.Logger.Printf("PawnIO 后端不可用，自动回退 Dry-Run: %v", err)
			return dryRunBackend{logger: s.Logger}
		}
		// Read EC firmware version and initial status bits once (avoid polling EC every second).
		cInit, cancelInit := context.WithTimeout(context.Background(), 4*time.Second)
		ecVer, verErr := dev.ReadECVersion(cInit)
		var fanMaxInit, winKeyInit *bool
		var tpInit *bool
		if v, err := dev.ReadECStable(cInit, controller.ECRegFanMax); err == nil {
			b := v&1 != 0
			fanMaxInit = &b
		}
		if v, err := dev.ReadECStable(cInit, controller.ECRegWinKey); err == nil {
			b := v&1 != 0
			winKeyInit = &b
		}
		if v, err := dev.ReadECStable(cInit, 0x5F); err == nil {
			b := (v>>3)&1 != 0
			tpInit = &b
		}
		cancelInit()
		if verErr == nil && ecVer != "" {
			s.Logger.Printf("PawnIO EC 版本: %s", ecVer)
		}

		// Open PawnIO IntelMSR / IntelMCHBAR for CPU RAPL wattage + PL1/PL2 control (non-fatal).
		cp, cpSt, cpErr := s.tryOpenCPUPower()

		s.mu.Lock()
		s.PawnIODev = dev
		s.ECVersion = ecVer
		if fanMaxInit != nil {
			s.FanMaxHW = fanMaxInit
		}
		if winKeyInit != nil {
			s.WinKeyLocked = winKeyInit
		}
		if tpInit != nil {
			s.HWStatus.TouchpadEnabled = *tpInit
			s.HWStatus.Valid = true
		}
		s.CPUPower = cp
		s.CPUPowerStatus = cpSt
		s.CPUPowerErr = cpErr
		s.mu.Unlock()
		return &pawnIOBackend{dev: dev, writer: pawnio.NewWriter(dev, s.Logger.Logger)}
	default:
		return dryRunBackend{logger: s.Logger}
	}
}

func (s *Service) SwitchWriteEngine(engine string) string {
	s.mu.Lock()
	s.Cfg.WriteEngine = engine
	cfg := s.Cfg.Clone()
	s.mu.Unlock()

	_ = config.Save(s.Paths.ConfigPath, cfg)
	b := s.buildBackend(engine)
	s.Ctrl.SetBackend(b)

	if b.Name() == controller.EnginePawnIO && !s.Simulate {
		s.startWatchdog()
	} else {
		s.stopWatchdog()
	}
	if b.Name() != engine && engine == controller.EnginePawnIO {
		s.mu.RLock()
		msg := s.PawnIOErr
		s.mu.RUnlock()
		return "未能打开 PawnIO（需管理员权限），已回退只读预演: " + msg
	}
	return "风扇写入引擎已切换为: " + b.Name()
}

func (s *Service) ApplyConfig(fn func(*config.Config)) error {
	s.mu.Lock()
	fn(&s.Cfg)
	s.Cfg = config.Normalize(s.Cfg)
	cfg := s.Cfg.Clone()
	s.mu.Unlock()

	err := config.Save(s.Paths.ConfigPath, cfg)
	s.Logger.SetDiskMode(cfg.DiskLogMode)
	s.Ctrl.UpdateSettings(s.ctrlSettings(cfg))
	return err
}

func (s *Service) ConfigSnapshot() config.Config {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.Cfg.Clone()
}

func (s *Service) ctrlSettings(cfg config.Config) controller.Settings {
	s.mu.RLock()
	mb := s.ManualBoost
	s.mu.RUnlock()
	return controller.Settings{
		Curve:           cfg.Curve,
		Strategy:        cfg.Strategy,
		ControlMode:     cfg.ControlMode,
		Target:          cfg.Target,
		ManualSpeed:     cfg.ManualSpeed,
		BoostAtMax:      cfg.BoostAtMax,
		BoostMaxSpeed:   cfg.BoostMaxSpeed,
		ManualBoost:     mb,
		RoutineLog:      s.Logger.PrintfMem,
		PanicCPU:        cfg.PanicCPUTemp,
		PanicGPU:        cfg.PanicGPUTemp,
		PollInterval:    time.Duration(cfg.PollIntervalMS) * time.Millisecond,
		SamplesPerCycle: cfg.SamplesPerCycle,
		Heartbeat:       time.Duration(cfg.HeartbeatSec) * time.Second,
		Hysteresis:      cfg.HysteresisTemp,
	}
}

func (s *Service) readControllerSensors() controller.SensorSnapshot {
	if s.Simulate {
		t := float64(time.Now().Unix()%60) / 60.0 * 2 * math.Pi
		cpu := 52 + 18*math.Sin(t)
		gpu := 46 + 14*math.Cos(t*0.8)
		cr := uint16(2400 + 1600*(0.5+0.5*math.Sin(t)))
		gr := uint16(2200 + 1500*(0.5+0.5*math.Cos(t*0.8)))
		return controller.SensorSnapshot{CPU: &cpu, GPU: &gpu, CPURPM: &cr, GPURPM: &gr}
	}

	s.mu.RLock()
	mode := s.Cfg.SensorEngine
	caps := s.Caps
	dev := s.PawnIODev
	s.mu.RUnlock()

	var snap controller.SensorSnapshot
	tryGMWMI := func() {
		if !s.GMWMI.Available() {
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		if gs, err := s.GMWMI.ReadSensors(ctx, caps.Support3Fan); err == nil {
			if snap.CPU == nil {
				snap.CPU = gs.CPUTemp
			}
			if snap.GPU == nil {
				snap.GPU = gs.GPUTemp
			}
			snap.CPURPM = gs.CPURPM
			snap.GPURPM = gs.GPURPM
			snap.SysRPM = gs.SysRPM
		}
	}
	tryNVML := func() {
		g := s.NVML.Read()
		if g.Available && g.TempC > 0 && snap.GPU == nil {
			v := float64(g.TempC)
			snap.GPU = &v
		}
	}
	tryPawnIO := func() {
		if dev == nil {
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 1*time.Second)
		defer cancel()
		if v, err := dev.ReadEC(ctx, controller.ECRegCPUTemp); err == nil && v > 0 && v < 130 && snap.CPU == nil {
			f := float64(v)
			snap.CPU = &f
		}
		if d1, err := dev.ReadEC(ctx, controller.ECRegDuty1); err == nil {
			snap.Duty1 = &d1
		}
		if d2, err := dev.ReadEC(ctx, controller.ECRegDuty2); err == nil {
			snap.Duty2 = &d2
		}
	}
	tryLHM := func() {
		lt := s.LHM.Read()
		if lt.CPU != nil && snap.CPU == nil {
			snap.CPU = lt.CPU
		}
		if lt.GPU != nil && snap.GPU == nil {
			snap.GPU = lt.GPU
		}
	}

	switch mode {
	case controller.SensorGMWMI:
		tryGMWMI()
		tryNVML()
	case controller.SensorLHM:
		tryLHM()
		tryGMWMI()
		tryNVML()
	case controller.SensorPawnIO:
		tryPawnIO()
		tryNVML()
		tryGMWMI()
	default: // auto: prefer WMI/NVML; only touch raw EC if WMI did not return CPU temp
		tryGMWMI()
		tryNVML()
		if snap.CPU == nil {
			tryPawnIO()
		}
	}
	return snap
}

// SetUIActive toggles whether any GUI surface (main window, tray quick panel, or HUD)
// is currently visible. When false, telemetryLoop skips heavy 12-core PDH/NVML polling
// while keeping lightweight EC/boost checks active and wakes immediately on true.
func (s *Service) SetUIActive(active bool) {
	prev := s.uiActive.Swap(active)
	if active && !prev && s.uiWake != nil {
		select {
		case s.uiWake <- struct{}{}:
		default:
		}
	}
}

func (s *Service) telemetryLoop(ctx context.Context) {
	var lastECSync, lastCPSync, lastPMSync time.Time
	for {
		active := s.uiActive.Load()
		var sys sysinfo.Stats
		var gpu nvml.Stats
		if active {
			sys = s.SysInfo.Read()
			gpu = s.NVML.Read()
		}
		st := nl5.ReadState()

		s.mu.RLock()
		dev := s.PawnIODev
		cp := s.CPUPower
		refreshMS := s.Cfg.RefreshIntervalMS
		s.mu.RUnlock()
		if refreshMS < 500 || refreshMS > 10000 {
			refreshMS = 2000
		}

		now := time.Now()
		var fanMaxPtr, winKeyPtr, touchpadPtr *bool
		var ecL1Ptr, ecL2Ptr *byte
		// Avoid hammering the EC bus (collides with Windows ACPI battery reads).
		// Fn+1 boost updates immediately via GMC_WMIEvent; fall back to a gentle 30s EC sync.
		if dev != nil && !s.Simulate && (lastECSync.IsZero() || now.Sub(lastECSync) >= 30*time.Second) {
			lastECSync = now
			c1, cancel1 := context.WithTimeout(ctx, 700*time.Millisecond)
			if v, err := dev.ReadEC(c1, controller.ECRegFanMax); err == nil {
				b := v&1 != 0
				fanMaxPtr = &b
			}
			cancel1()
			c2, cancel2 := context.WithTimeout(ctx, 700*time.Millisecond)
			if v, err := dev.ReadEC(c2, controller.ECRegWinKey); err == nil {
				b := v&1 != 0
				winKeyPtr = &b
			}
			cancel2()
			c3, cancel3 := context.WithTimeout(ctx, 700*time.Millisecond)
			if v, err := dev.ReadEC(c3, 0x5F); err == nil {
				tp := (v>>3)&1 != 0
				touchpadPtr = &tp
			}
			cancel3()
			c4, cancel4 := context.WithTimeout(ctx, 700*time.Millisecond)
			if v, err := dev.ReadEC(c4, 0x34); err == nil {
				b := v
				ecL1Ptr = &b
			}
			if v, err := dev.ReadEC(c4, 0x35); err == nil {
				b := v
				ecL2Ptr = &b
			}
			cancel4()
		}

		// Heavy RAPL / power limit / throttle MSR / GMWMI power mode polling only runs while UI is visible.
		var cpuW float64
		var hasCPUW bool
		var cpSt *pawnio.CPUPowerStatus
		var thSt *pawnio.CPUThrottleStatus
		var pmPtr *uint32
		if active {
			if s.Simulate {
				cpuW = 18.0 + 0.35*sys.CPULoadPct
				hasCPUW = true
				simTh := pawnio.CPUThrottleStatus{
					Available:        true,
					VcoreV:           1.04,
					RatioMHz:         3500,
					TjMaxC:           100,
					TCCOffsetC:       3,
					EffectiveTCCMaxC: 97,
					ActiveSummary:    "无限频",
					LoggedSummary:    "无",
				}
				thSt = &simTh
			} else if cp != nil {
				cpuW, hasCPUW = cp.ReadPackagePowerW()
			}
			if cp != nil && !s.Simulate && (lastCPSync.IsZero() || now.Sub(lastCPSync) >= 6*time.Second) {
				lastCPSync = now
				if stCP, err := cp.ReadStatus(); err == nil {
					cpSt = &stCP
				}
			}
			if cp != nil && !s.Simulate {
				s.mu.RLock()
				plBase := s.CPUPowerStatus
				s.mu.RUnlock()
				if cpSt != nil {
					plBase = *cpSt
				}
				if ts, err := cp.ReadThrottleStatus(plBase, sys.ACOnline); err == nil {
					thSt = &ts
				}
			}
			if (lastPMSync.IsZero() || now.Sub(lastPMSync) >= 6*time.Second) && s.GMWMI.Available() && !s.Simulate {
				lastPMSync = now
				c3, cancel3 := context.WithTimeout(ctx, 2*time.Second)
				if pm, _, err := s.GMWMI.ReadPowerMode(c3); err == nil && pm <= 2 {
					v := pm
					pmPtr = &v
				}
				cancel3()
			}
		}

		s.mu.Lock()
		if active {
			s.Sys = sys
			s.GPU = gpu
		}
		s.NL5 = st
		if fanMaxPtr != nil {
			s.FanMaxHW = fanMaxPtr
		}
		if winKeyPtr != nil {
			s.WinKeyLocked = winKeyPtr
		}
		if touchpadPtr != nil {
			s.HWStatus.TouchpadEnabled = *touchpadPtr
			s.HWStatus.Valid = true
		}
		if ecL1Ptr != nil {
			s.ECPowerBudgetL1 = *ecL1Ptr
		}
		if ecL2Ptr != nil {
			s.ECPowerBudgetL2 = *ecL2Ptr
		}
		if cpSt != nil {
			s.CPUPowerStatus = *cpSt
		}
		if thSt != nil {
			s.CPUThrottle = *thSt
		}
		if hasCPUW {
			s.CPUPowerW = cpuW
			s.HasCPUPowerW = true
		}
		if pmPtr != nil {
			s.PowerModeHW = pmPtr
			if int(*pmPtr) != s.Cfg.PowerMode {
				s.Cfg.PowerMode = int(*pmPtr)
			}
		}
		s.SelfMemMB = memclean.SelfAllocMB()
		s.AppGoroutines = runtime.NumGoroutine()
		manualBoost := s.ManualBoost
		boostStart := s.BoostStartedAt
		boostRule := s.Cfg.BoostAutoOff
		s.mu.Unlock()

		if manualBoost && !boostStart.IsZero() && s.Ctrl != nil {
			lt := s.Ctrl.Latest()
			if shouldOff, reason := checkBoostAutoOff(boostRule, time.Since(boostStart), lt.CPU, lt.GPU); shouldOff {
				s.Logger.Print("强冷自动关闭: " + reason)
				_ = s.SetFanBoost(false)
				s.mu.Lock()
				s.LastAlert = reason
				s.mu.Unlock()
			}
		}

		waitDur := time.Duration(refreshMS) * time.Millisecond
		if !active {
			waitDur = 15 * time.Second
		}
		timer := time.NewTimer(waitDur)
		select {
		case <-timer.C:
		case <-s.uiWake:
			timer.Stop()
		case <-ctx.Done():
			timer.Stop()
			return
		}
	}
}

func (s *Service) monitorOEM(ctx context.Context) {
	tk := time.NewTicker(4 * time.Second)
	defer tk.Stop()
	for {
		select {
		case <-tk.C:
			if v, ok := nl5.FanControlStatus(); ok && v != 0 {
				s.mu.RLock()
				eng := s.Cfg.WriteEngine
				s.mu.RUnlock()
				if eng == controller.EnginePawnIO {
					s.Logger.Print("检测到原厂控制中心重新接管风扇，自动切换回 Dry-Run 释放控制权")
					_ = s.SwitchWriteEngine(controller.EngineDryRun)
					s.mu.Lock()
					s.LastAlert = "原厂控制中心已接管风扇，已自动释放 EC 避免冲突"
					s.mu.Unlock()
				}
			}
		case <-ctx.Done():
			return
		}
	}
}

func (s *Service) watchEvents(ctx context.Context) {
	_ = s.GMWMI.WatchEvents(ctx, func(ev gmwmi.Event) {
		boostOn, isBoost := gmwmi.ParseBoostEvent(ev.RawHex)
		var cfg config.Config
		s.mu.Lock()
		s.Events = append(s.Events, ev)
		if len(s.Events) > 60 {
			s.Events = s.Events[len(s.Events)-60:]
		}
		if isBoost {
			b := boostOn
			s.FanMaxHW = &b
			s.ManualBoost = boostOn
			if boostOn {
				s.BoostStartedAt = time.Now()
			} else {
				s.BoostStartedAt = time.Time{}
			}
			cfg = s.Cfg.Clone()
		}
		s.mu.Unlock()
		if isBoost && s.Ctrl != nil {
			s.Ctrl.UpdateSettings(s.ctrlSettings(cfg))
			if boostOn && cfg.BoostMaxSpeed < 100 {
				go func() {
					_ = s.SetFanBoost(true)
				}()
			}
		}
		s.Logger.Printf("WMI 热键事件: %s (%s)", ev.Summary, ev.RawHex)
	})
}

func (s *Service) autoTrimLoop(ctx context.Context) {
	tk := time.NewTicker(30 * time.Second)
	defer tk.Stop()
	last := time.Now()
	for {
		select {
		case <-tk.C:
			s.mu.RLock()
			mins := s.Cfg.AutoTrimMinutes
			s.mu.RUnlock()
			if mins > 0 && time.Since(last) >= time.Duration(mins)*time.Minute {
				last = time.Now()
				rep := memclean.TrimSelf()
				s.Logger.Print(rep.Summary)
				s.mu.Lock()
				s.LastTrimMsg = rep.Summary
				s.mu.Unlock()
			}
		case <-ctx.Done():
			return
		}
	}
}

func (s *Service) TrimMemory(systemWide bool) string {
	var rep memclean.Report
	if systemWide {
		rep = memclean.TrimSystem()
	} else {
		rep = memclean.TrimSelf()
	}
	s.Logger.Print(rep.Summary)
	s.mu.Lock()
	s.LastTrimMsg = rep.Summary
	s.SelfMemMB = memclean.SelfAllocMB()
	s.mu.Unlock()
	return rep.Summary
}

// RefreshStartupState reloads scheduled task states for this app and the OEM ControlCenter.
func (s *Service) RefreshStartupState() {
	boot := startup.IsBootEnabled()
	oemEx, oemEn := startup.QueryOEMControlCenter()
	s.mu.Lock()
	s.BootOn = boot
	s.OEMTaskExists = oemEx
	s.OEMTaskEnabled = oemEn
	s.mu.Unlock()
}

func (s *Service) RefreshPlatformInfo() {
	plans, _ := powerplan.List()
	pstate := powerctl.ReadState()
	gcaps := gpuclk.Query()
	cam := hwswitch.QueryCamera()
	st := nl5.ReadState()
	oemEx, oemEn := startup.QueryOEMControlCenter()
	s.mu.Lock()
	s.PowerPlans = plans
	s.PowerState = pstate
	s.GPUCaps = gcaps
	s.Camera = cam
	s.NL5 = st
	s.BootOn = startup.IsBootEnabled()
	s.OEMTaskExists = oemEx
	s.OEMTaskEnabled = oemEn
	cp := s.CPUPower
	s.mu.Unlock()

	if cp != nil && !s.Simulate {
		if stCP, err := cp.ReadStatus(); err == nil {
			s.mu.Lock()
			s.CPUPowerStatus = stCP
			s.mu.Unlock()
		}
	}

	if !s.GMWMI.Available() || s.Simulate {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		if caps, err := s.GMWMI.Detect(ctx); err == nil {
			s.mu.Lock()
			s.Caps = caps
			s.mu.Unlock()
			s.Logger.Printf("GMWMI 能力探测: valid=%t ver=0x%04X model=%d rgb=%t 3fan=%t new_pwr=%t",
				caps.Valid, caps.RawVersion, caps.Model, caps.HasRGBKeyboard, caps.Support3Fan, caps.IsNewPowerMode)
		}
		// NOTE: Do NOT call GET 0x0202 (ReadHardwareStatusParsed) — SQ111 DSDT writes CMOS 0xB0 & EC DDSS even on read!
		if ds, _, err := s.GMWMI.ReadDisplayStatus(ctx); err == nil {
			v := ds.Mode
			s.mu.Lock()
			s.DisplayStatus = ds
			s.DisplayMode = &v
			s.mu.Unlock()
		}
		if pm, _, err := s.GMWMI.ReadPowerMode(ctx); err == nil && pm <= 2 {
			v := pm
			s.mu.Lock()
			s.PowerModeHW = &v
			s.Cfg.PowerMode = int(pm)
			s.mu.Unlock()
		}
		if hsr, _, err := s.GMWMI.ReadHSR(ctx); err == nil {
			v := hsr
			s.mu.Lock()
			s.HSRMode = &v
			s.mu.Unlock()
		}
		if led, err := s.GMWMI.ReadLED(ctx); err == nil {
			s.mu.Lock()
			s.LEDHex = hex.EncodeToString(led[:])
			s.mu.Unlock()
		}
	}()
}

// ReleaseFans clears ManualBoost, updates controller settings, releases EC[0xC3].b0
// and EC[0x2C/0x2D] back to BIOS auto control, and syncs FanMaxHW on readback.
func (s *Service) ReleaseFans(reason string) {
	s.mu.Lock()
	s.ManualBoost = false
	s.BoostStartedAt = time.Time{}
	cfg := s.Cfg.Clone()
	dev := s.PawnIODev
	s.mu.Unlock()

	if s.Ctrl != nil {
		s.Ctrl.UpdateSettings(s.ctrlSettings(cfg))
		s.Ctrl.ReleaseNow(reason)
	}
	if dev != nil && !s.Simulate {
		c, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		if v, err := dev.ReadECStable(c, controller.ECRegFanMax); err == nil {
			b := v&1 != 0
			s.mu.Lock()
			s.FanMaxHW = &b
			s.mu.Unlock()
		}
		cancel()
	}
}

// SetFanBoost atomically toggles EC[0xC3].b0 (FANM), the verified P006B0
// hardware Max-Fan Boost switch. The legacy WMI 0xFB00/0x0200 (a2=1) path is
// disabled because P006B0 treats EC[0xD6] as the TRTM overheat threshold.
func (s *Service) SetFanBoost(on bool) string {
	s.mu.Lock()
	cfg := s.Cfg.Clone()
	dev := s.PawnIODev
	if s.Simulate {
		s.ManualBoost = on
		if on {
			s.BoostStartedAt = time.Now()
		} else {
			s.BoostStartedAt = time.Time{}
		}
	}
	s.mu.Unlock()

	if s.Simulate {
		s.Ctrl.UpdateSettings(s.ctrlSettings(cfg))
		if on {
			if cfg.BoostMaxSpeed < 100 {
				return fmt.Sprintf("[模拟] 已开启静音强冷（保底 %d%% ≈ CPU %d / GPU %d RPM，高温时按曲线取最高直至满转）", cfg.BoostMaxSpeed, cfg.BoostMaxSpeed*54, cfg.BoostMaxSpeed*52)
			}
			return "[模拟] 已开启硬件强冷满速 (EC[0xC3].b0 FANM)"
		}
		return "[模拟] 已关闭强冷，恢复温控曲线"
	}

	if dev == nil {
		s.mu.Lock()
		s.ManualBoost = false
		s.BoostStartedAt = time.Time{}
		s.mu.Unlock()
		return "强冷控制需要启用 PawnIO EC 引擎并拥有管理员权限（已禁用误写 EC[0xD6] 的旧 WMI 通道）"
	}

	w := pawnio.NewWriter(dev, s.Logger.Logger)
	// Capped quiet boost (< 100%): keep EC[0xC3].b0=0 and let closed-loop controller drive EC[0x2C/0x2D] = cap.
	if on && cfg.BoostMaxSpeed < 100 {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		_, _ = w.WriteBit(ctx, controller.ECRegFanMax, 0x01, false)
		cancel()
		b := false
		s.mu.Lock()
		s.ManualBoost = true
		s.BoostStartedAt = time.Now()
		s.FanMaxHW = &b
		cfg = s.Cfg.Clone()
		s.mu.Unlock()
		s.Ctrl.UpdateSettings(s.ctrlSettings(cfg))
		s.Logger.Printf("静音强冷开启 | 保底=%d%% (EC[0xC3].b0=0, 高温时按曲线取最高直至满转)", cfg.BoostMaxSpeed)
		return fmt.Sprintf("已开启静音强冷（保底 %d%% ≈ CPU %d / GPU %d RPM，高温时按曲线取最高直至满转）", cfg.BoostMaxSpeed, cfg.BoostMaxSpeed*54, cfg.BoostMaxSpeed*52)
	}

	// Release EC 0x2C/0x2D first when hardware-boosting (100%) so manual targets do not interfere.
	if on {
		c2, cancel2 := context.WithTimeout(context.Background(), 2*time.Second)
		_ = w.WriteByte(c2, controller.ECRegFan1, controller.ECReleaseValue)
		_ = w.WriteByte(c2, controller.ECRegFan2, controller.ECReleaseValue)
		cancel2()
	}

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	got, ok := w.WriteBit(ctx, controller.ECRegFanMax, 0x01, on)
	cancel()
	if !ok {
		s.mu.Lock()
		s.ManualBoost = !on
		s.mu.Unlock()
		return "写入 EC[0xC3].b0 (FANM) 失败，请检查管理员权限或稍后重试"
	}

	b := got&1 != 0
	s.mu.Lock()
	s.ManualBoost = on
	if on {
		s.BoostStartedAt = time.Now()
	} else {
		s.BoostStartedAt = time.Time{}
	}
	s.FanMaxHW = &b
	cfg = s.Cfg.Clone()
	s.mu.Unlock()
	s.Ctrl.UpdateSettings(s.ctrlSettings(cfg))
	s.Logger.Printf("强冷切换=%t | EC[0xC3] FANM=%t (raw=0x%02X)", on, b, got)

	if on {
		return "已开启硬件强冷满速（EC[0xC3].b0 FANM=1，风扇正在拉满）"
	}
	return "已关闭强冷（EC[0xC3].b0 FANM=0，恢复温控）"
}

// SetBoostMaxSpeed saves the configured boost ceiling (60..100%) and immediately
// re-applies it live when boost is currently active.
func (s *Service) SetBoostMaxSpeed(pct int) string {
	if pct < 60 {
		pct = 60
	} else if pct > 100 {
		pct = 100
	}
	_ = s.ApplyConfig(func(c *config.Config) { c.BoostMaxSpeed = pct })
	s.mu.RLock()
	active := s.ManualBoost
	s.mu.RUnlock()
	if active {
		return s.SetFanBoost(true)
	}
	if pct >= 100 {
		return "强冷上限已设为 100%（硬件满速 FANM）"
	}
	return fmt.Sprintf("强冷上限已设为 %d%%（保底 ≈ CPU %d / GPU %d RPM，高温时按曲线取最高直至满转）", pct, pct*54, pct*52)
}

// ClearDiskLogs deletes active and rotated disk log files immediately.
func (s *Service) ClearDiskLogs() string {
	if err := s.Logger.ClearDiskLogs(); err != nil {
		return "清理磁盘日志失败: " + err.Error()
	}
	return "已清空磁盘日志文件与历史备份"
}

// SetTouchpad toggles the real hardware touchpad switch via 0xFB00/0x0202 (TPON/TPOF).
// Avoids calling GET 0x0202 afterwards (CMOS 0xB0 side-effect); verifies via EC[0x5F].b3 when PawnIO is open.
func (s *Service) SetTouchpad(enable bool) string {
	if s.Simulate {
		return map[bool]string{true: "[模拟] 触控板已启用", false: "[模拟] 触控板已禁用"}[enable]
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if _, err := s.GMWMI.SetTouchpad(ctx, enable); err != nil {
		return "触控板切换失败: " + err.Error()
	}
	s.mu.Lock()
	s.HWStatus.TouchpadEnabled = enable
	s.HWStatus.Valid = true
	dev := s.PawnIODev
	s.mu.Unlock()
	if dev != nil {
		c2, cancel2 := context.WithTimeout(context.Background(), 1*time.Second)
		if v, err := dev.ReadECStable(c2, 0x5F); err == nil {
			tp := (v>>3)&1 != 0
			s.mu.Lock()
			s.HWStatus.TouchpadEnabled = tp
			s.mu.Unlock()
		}
		cancel2()
	}
	return map[bool]string{true: "触控板已启用 (TPON)", false: "触控板已禁用 (TPOF)"}[enable]
}

// SetCPUPowerLimits writes Intel MSR 0x610 PL1/PL2 through signed PawnIO IntelMSR.bin.
func (s *Service) SetCPUPowerLimits(pl1W, pl2W int) string {
	if s.Simulate {
		return fmt.Sprintf("[模拟] 已设置 CPU 功耗墙: PL1=%dW / PL2=%dW", pl1W, pl2W)
	}
	s.mu.RLock()
	cp := s.CPUPower
	cpErr := s.CPUPowerErr
	s.mu.RUnlock()
	if cp == nil {
		if cpErr != "" {
			return "CPU 功耗墙不可用（需管理员且 PawnIO）: " + cpErr
		}
		return "CPU 功耗墙不可用：请先切换至 PawnIO 写入引擎并确保 assets\\pawnio\\IntelMSR.bin 存在"
	}
	if err := cp.SetLimits(pl1W, pl2W); err != nil {
		return "设置 CPU 功耗墙失败: " + err.Error()
	}
	if st, err := cp.ReadStatus(); err == nil {
		s.mu.Lock()
		s.CPUPowerStatus = st
		s.mu.Unlock()
	}
	return fmt.Sprintf("已应用 CPU 功耗墙: PL1=%dW / PL2=%dW（退出自动恢复 BIOS 默认）", pl1W, pl2W)
}

// RestoreCPUPowerLimits restores the original BIOS MSR 0x610 power limits.
func (s *Service) RestoreCPUPowerLimits() string {
	if s.Simulate {
		return "[模拟] 已恢复 CPU BIOS 默认功耗墙"
	}
	s.mu.RLock()
	cp := s.CPUPower
	s.mu.RUnlock()
	if cp == nil {
		return "CPU 功耗墙未连接，无需恢复"
	}
	if err := cp.Restore(); err != nil {
		return "恢复 CPU 功耗墙失败: " + err.Error()
	}
	if st, err := cp.ReadStatus(); err == nil {
		s.mu.Lock()
		s.CPUPowerStatus = st
		s.mu.Unlock()
	}
	return "已恢复 CPU 原始 BIOS 功耗墙"
}

// SetWinKey toggles the Win key lock via fixed SQ111 DSDT frame (a2=0, a6=1/0 -> DWNK).
func (s *Service) SetWinKey(locked bool) string {
	if s.Simulate {
		return map[bool]string{true: "[模拟] Win 键已锁定", false: "[模拟] Win 键已解锁"}[locked]
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if _, err := s.GMWMI.SetWinKey(ctx, locked); err != nil {
		return "Win 键设置失败: " + err.Error()
	}
	v := uint32(0)
	if locked {
		v = 1
	}
	_ = nl5.SetDWORD(nl5.ValueWinKey, v)

	s.mu.RLock()
	dev := s.PawnIODev
	s.mu.RUnlock()
	if dev != nil {
		c2, cancel2 := context.WithTimeout(context.Background(), 1*time.Second)
		if b, err := dev.ReadEC(c2, controller.ECRegWinKey); err == nil {
			lk := b&1 != 0
			s.mu.Lock()
			s.WinKeyLocked = &lk
			s.mu.Unlock()
			cancel2()
			return fmt.Sprintf("Win 键%s（硬件确认 DWNK=%t）", map[bool]string{true: "已锁定", false: "已解锁"}[locked], lk)
		}
		cancel2()
	}
	return map[bool]string{true: "Win 键已锁定", false: "Win 键已解锁"}[locked]
}

// SetPowerMode switches Quanta WMI performance mode (0=狂暴, 1=游戏, 2=办公),
// reads back EC[0x95] APMD to confirm hardware state, optionally links Max-Fan
// boost on 狂暴 mode, and optionally switches the matching Windows power scheme.
func (s *Service) SetPowerMode(mode int) string {
	_ = s.ApplyConfig(func(c *config.Config) { c.PowerMode = mode })
	names := map[int]string{0: "狂暴模式", 1: "游戏模式", 2: "办公模式"}
	label := names[mode]

	if s.Simulate {
		return fmt.Sprintf("[模拟] 已切换至 %s", label)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if _, err := s.GMWMI.SetPowerMode(ctx, uint32(mode)); err != nil {
		return "性能模式切换失败: " + err.Error()
	}
	_ = nl5.SetDWORD(nl5.ValueModeBeforeDC, uint32(mode))

	// Read back APMD to confirm real hardware accepted the switch.
	verifyNote := ""
	if actual, _, err := s.GMWMI.ReadPowerMode(ctx); err == nil {
		v := actual
		s.mu.Lock()
		s.PowerModeHW = &v
		s.mu.Unlock()
		if int(actual) == mode {
			verifyNote = fmt.Sprintf("硬件确认 APMD=%d", actual)
		} else {
			verifyNote = fmt.Sprintf("警告: 硬件返回 APMD=%d", actual)
		}
		s.Logger.Printf("SetPowerMode(%d) -> readback APMD=%d", mode, actual)
	}

	s.mu.RLock()
	link := s.Cfg.LinkPowerPlan
	turboBoost := s.Cfg.TurboLinkBoost
	manualBoost := s.ManualBoost
	plans := s.PowerPlans
	s.mu.RUnlock()

	autoBoostOffNote := ""
	if mode != 0 && manualBoost {
		_ = s.SetFanBoost(false)
		autoBoostOffNote = " · 已自动关闭强冷"
	} else if turboBoost && mode == 0 {
		_ = s.SetFanBoost(true)
	}

	if link {
		var kws []string
		switch mode {
		case 0:
			kws = []string{"HighPerformance", "高性能", "卓越"}
		case 1:
			kws = []string{"Gaming", "游戏", "平衡", "Balanced"}
		default:
			kws = []string{"Office", "办公", "节能", "Power saver", "Balanced"}
		}
		if sc, ok := powerplan.FindByKeyword(plans, kws...); ok {
			_ = powerplan.SetActive(sc.GUID)
			s.RefreshPlatformInfo()
			if verifyNote != "" {
				return fmt.Sprintf("已切换至 %s（%s · 电源方案 %s%s）", label, verifyNote, sc.Name, autoBoostOffNote)
			}
			return fmt.Sprintf("已切换至 %s（联动方案：%s%s）", label, sc.Name, autoBoostOffNote)
		}
	}
	if verifyNote != "" {
		return fmt.Sprintf("已切换至 %s（%s%s）", label, verifyNote, autoBoostOffNote)
	}
	return "已切换至 " + label + autoBoostOffNote
}

// RefreshECPowerTable toggles APMD (Office -> current mode, or Game -> Office when
// already in Office) via WMI 0xFB00/0x0300 so the Quanta EC reloads ECL1/ECL2 and
// MCHBAR 0x59A0 without unplugging AC. Leaves power plans and boost state untouched.
func (s *Service) RefreshECPowerTable() string {
	if s.Simulate {
		return "[模拟] 已免拔电重刷 EC 功耗表（办公 → 当前模式）"
	}
	if !s.GMWMI.Available() {
		return "GMWMI 不可用，无法重刷 EC 功耗表"
	}

	s.mu.RLock()
	prevMode := s.Cfg.PowerMode
	if s.PowerModeHW != nil && *s.PowerModeHW <= 2 {
		prevMode = int(*s.PowerModeHW)
	}
	if prevMode < 0 || prevMode > 2 {
		prevMode = 0
	}
	dev := s.PawnIODev
	cp := s.CPUPower
	acOnline := s.Sys.ACOnline
	s.mu.RUnlock()

	bounceMode := uint32(2)
	if prevMode == 2 {
		bounceMode = 1
	}
	ctx1, cancel1 := context.WithTimeout(context.Background(), 3*time.Second)
	_, err1 := s.GMWMI.SetPowerMode(ctx1, bounceMode)
	cancel1()
	if err1 != nil {
		return "重刷 EC 功耗表失败（切换过渡模式异常）: " + err1.Error()
	}
	time.Sleep(350 * time.Millisecond)

	ctx2, cancel2 := context.WithTimeout(context.Background(), 3*time.Second)
	_, err2 := s.GMWMI.SetPowerMode(ctx2, uint32(prevMode))
	cancel2()
	if err2 != nil {
		return "重刷 EC 功耗表失败（恢复原模式异常）: " + err2.Error()
	}
	time.Sleep(250 * time.Millisecond)

	var apmdNote string
	ctxR, cancelR := context.WithTimeout(context.Background(), 2*time.Second)
	if actual, _, err := s.GMWMI.ReadPowerMode(ctxR); err == nil && actual <= 2 {
		v := actual
		s.mu.Lock()
		s.PowerModeHW = &v
		s.mu.Unlock()
		apmdNote = fmt.Sprintf("APMD=%d", actual)
	}
	cancelR()

	if dev != nil {
		cEC, cancelEC := context.WithTimeout(context.Background(), 1500*time.Millisecond)
		l1, errL1 := dev.ReadEC(cEC, 0x34)
		l2, errL2 := dev.ReadEC(cEC, 0x35)
		cancelEC()
		s.mu.Lock()
		if errL1 == nil {
			s.ECPowerBudgetL1 = l1
		}
		if errL2 == nil {
			s.ECPowerBudgetL2 = l2
		}
		s.mu.Unlock()
	}

	var plNote string
	if cp != nil {
		if stCP, err := cp.ReadStatus(); err == nil {
			ts, errTS := cp.ReadThrottleStatus(stCP, acOnline)
			s.mu.Lock()
			s.CPUPowerStatus = stCP
			if errTS == nil {
				s.CPUThrottle = ts
			}
			s.mu.Unlock()
			if stCP.HasMCHBAR {
				plNote = fmt.Sprintf(" · MCHBAR %d/%dW", stCP.BIOSPL1W, stCP.BIOSPL2W)
			}
		}
	}

	names := map[int]string{0: "狂暴", 1: "游戏", 2: "办公"}
	msg := fmt.Sprintf("已免拔电重刷 EC 功耗表（%s → %s", names[int(bounceMode)], names[prevMode])
	if apmdNote != "" {
		msg += " · " + apmdNote
	}
	msg += plNote + "）"
	s.Logger.Print(msg)
	return msg
}

func (s *Service) RunReadOnlyWMIPreset(p gmwmi.CommandPreset) string {
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	buf, err := s.GMWMI.Transfer(ctx, gmwmi.NewRequest(p.A0, p.A1, 0, 0, 0))
	if err != nil {
		return "执行失败: " + err.Error()
	}
	h := hex.EncodeToString(buf[:])
	sum := fmt.Sprintf("a0=0x%04X a1=0x%04X a2=%d (0x%X) a3=%d a4=%d a5=%d",
		buf.A0(), buf.A1(), buf.A2(), buf.A2(), buf.A3(), buf.A4(), buf.A5())
	s.mu.Lock()
	s.LastWMIHex = h
	s.LastWMISum = p.Label + ": " + sum
	s.mu.Unlock()
	return p.Label + " → " + sum
}

func (s *Service) CaptureECDump() string {
	s.mu.RLock()
	dev := s.PawnIODev
	s.mu.RUnlock()
	if dev == nil {
		opened, err := pawnio.Open(s.Paths.PawnIOModule, s.Logger.Logger)
		if err != nil {
			return "读取 EC 快照失败（需管理员权限且已安装 PawnIO）: " + err.Error()
		}
		defer opened.Close()
		dev = opened
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	dump, err := dev.DumpAll(ctx)
	if err != nil {
		return "EC 快照中断: " + err.Error()
	}
	s.mu.Lock()
	if s.HasECDump {
		s.PrevECDump = s.ECDump
		s.HasPrevDump = true
	}
	s.ECDump = dump
	s.HasECDump = true
	s.mu.Unlock()
	return "已完成 256 字节 EC 只读快照"
}

// UISnapshot is a thread-safe read-only copy of dynamic service state for the UI.
type UISnapshot struct {
	Sys           sysinfo.Stats
	GPU           nvml.Stats
	Caps          gmwmi.Capabilities
	HWStatus      gmwmi.HardwareStatus
	DisplayStatus gmwmi.DisplayStatus
	PowerModeHW    *uint32
	ManualBoost    bool
	BoostStartedAt time.Time
	FanMaxHW       *bool
	WinKeyLocked   *bool
	DisplayMode    *uint32
	HSRMode       *uint32
	Camera        hwswitch.DeviceState
	LEDHex        string
	Events        []gmwmi.Event
	LastWMISum    string
	LastWMIHex    string
	HasECDump     bool
	HasPrevDump   bool
	ECDump        [256]byte
	PrevECDump    [256]byte
	ActivePlan    string
	PowerPlans    []powerplan.Scheme
	PowerState     powerctl.State
	GPUCaps        gpuclk.Caps
	ECVersion       string
	CPUPowerStatus  pawnio.CPUPowerStatus
	CPUThrottle     pawnio.CPUThrottleStatus
	CPUPowerErr     string
	CPUPowerW       float64
	HasCPUPowerW    bool
	ECPowerBudgetL1 byte
	ECPowerBudgetL2 byte
	SelfMemMB       float64
	AppGoroutines   int
	StartedAt       time.Time
	WatchdogActive  bool
	LastHealthCheck string
	HealthChecks    []HealthCheckItem
	LastTrimMsg     string
	BootOn          bool
	OEMTaskExists   bool
	OEMTaskEnabled  bool
	LastAlert       string
}

func checkBoostAutoOff(rule string, elapsed time.Duration, cpuTemp, gpuTemp *float64) (bool, string) {
	switch rule {
	case "3m":
		if elapsed >= 3*time.Minute {
			return true, "强冷已满 3 分钟，已自动关闭并恢复温控曲线"
		}
	case "5m":
		if elapsed >= 5*time.Minute {
			return true, "强冷已满 5 分钟，已自动关闭并恢复温控曲线"
		}
	case "10m":
		if elapsed >= 10*time.Minute {
			return true, "强冷已满 10 分钟，已自动关闭并恢复温控曲线"
		}
	case "temp50":
		if elapsed >= 30*time.Second && cpuTemp != nil && *cpuTemp <= 50 && (gpuTemp == nil || *gpuTemp <= 50) {
			return true, "温度已降至 50°C 以下，已自动关闭强冷并恢复温控"
		}
	case "temp55":
		if elapsed >= 30*time.Second && cpuTemp != nil && *cpuTemp <= 55 && (gpuTemp == nil || *gpuTemp <= 55) {
			return true, "温度已降至 55°C 以下，已自动关闭强冷并恢复温控"
		}
	}
	return false, ""
}

// BoostAutoOffDuration returns the timed auto-off limit for UI countdowns (0 if none).
func BoostAutoOffDuration(rule string) time.Duration {
	switch rule {
	case "3m":
		return 3 * time.Minute
	case "5m":
		return 5 * time.Minute
	case "10m":
		return 10 * time.Minute
	default:
		return 0
	}
}

func (s *Service) Snapshot() UISnapshot {
	s.mu.RLock()
	defer s.mu.RUnlock()
	snap := UISnapshot{
		Sys:           s.Sys,
		GPU:           s.GPU,
		Caps:          s.Caps,
		HWStatus:      s.HWStatus,
		DisplayStatus: s.DisplayStatus,
		PowerModeHW:   s.PowerModeHW,
		ManualBoost:     s.ManualBoost,
		BoostStartedAt:  s.BoostStartedAt,
		FanMaxHW:        s.FanMaxHW,
		WinKeyLocked:  s.WinKeyLocked,
		DisplayMode:   s.DisplayMode,
		HSRMode:       s.HSRMode,
		Camera:        s.Camera,
		LEDHex:        s.LEDHex,
		Events:        append([]gmwmi.Event(nil), s.Events...),
		LastWMISum:    s.LastWMISum,
		LastWMIHex:    s.LastWMIHex,
		HasECDump:     s.HasECDump,
		HasPrevDump:   s.HasPrevDump,
		ECDump:        s.ECDump,
		PrevECDump:    s.PrevECDump,
		PowerPlans:    append([]powerplan.Scheme(nil), s.PowerPlans...),
		PowerState:     s.PowerState,
		GPUCaps:        s.GPUCaps,
		ECVersion:      s.ECVersion,
		CPUPowerStatus:  s.CPUPowerStatus,
		CPUThrottle:     s.CPUThrottle,
		CPUPowerErr:     s.CPUPowerErr,
		CPUPowerW:       s.CPUPowerW,
		HasCPUPowerW:    s.HasCPUPowerW,
		ECPowerBudgetL1: s.ECPowerBudgetL1,
		ECPowerBudgetL2: s.ECPowerBudgetL2,
		SelfMemMB:       s.SelfMemMB,
		AppGoroutines:   s.AppGoroutines,
		StartedAt:       s.StartedAt,
		WatchdogActive:  s.hbStop != nil,
		LastHealthCheck: s.LastHealthCheck,
		HealthChecks:    append([]HealthCheckItem(nil), s.HealthChecks...),
		LastTrimMsg:     s.LastTrimMsg,
		BootOn:         s.BootOn,
		OEMTaskExists:  s.OEMTaskExists,
		OEMTaskEnabled: s.OEMTaskEnabled,
		LastAlert:      s.LastAlert,
	}
	for _, p := range s.PowerPlans {
		if p.Active {
			snap.ActivePlan = p.Name
			break
		}
	}
	return snap
}
