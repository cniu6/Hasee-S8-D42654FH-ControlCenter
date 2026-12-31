package uiapp

import (
	_ "embed"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"shenzhou_fan/internal/admin"
	"shenzhou_fan/internal/app"
	"shenzhou_fan/internal/config"
	"shenzhou_fan/internal/controller"
	"shenzhou_fan/internal/engine/gmwmi"
	"shenzhou_fan/internal/engine/powerplan"
)

//go:embed assets/app_icon.png
var appIconPNG []byte

//go:embed assets/tray_icon.png
var trayIconPNG []byte

const (
	pageIDDashboard = 0
	pageIDCooling   = 1
	pageIDLighting  = 2
	pageIDPlatform  = 3
	pageIDDiag      = 4
	pageIDSettings  = 5

	perfSubOverview = 0
	perfSubCPU      = 1
	perfSubMemory   = 2
	perfSubGPU      = 3
	perfSubFans     = 4
)

type toastEvent struct {
	seq uint64
	msg string
}

type presetEntry struct {
	Key     string
	Label   string
	Builtin bool
}

type curveNodeItem struct {
	Idx       int
	Temp      float64
	Speed     float64
	CanDelete bool
}

type topTabIndicator struct{}
type railActiveIndicator struct{}

func equalPowerPlans(a, b []powerplan.Scheme) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func equalPresetList(a, b []presetEntry) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func equalCurveNodes(a, b []curveNodeItem) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].Idx != b[i].Idx || a[i].CanDelete != b[i].CanDelete {
			return false
		}
	}
	return true
}

func formatComma(n uint32) string {
	str := strconv.FormatUint(uint64(n), 10)
	if len(str) <= 3 {
		return str
	}
	var out strings.Builder
	rem := len(str) % 3
	if rem > 0 {
		out.WriteString(str[:rem])
		if len(str) > rem {
			out.WriteByte(',')
		}
	}
	for i := rem; i < len(str); i += 3 {
		if i > rem {
			out.WriteByte(',')
		}
		out.WriteString(str[i : i+3])
	}
	return out.String()
}

func formatUptime(sec uint64) string {
	if sec == 0 {
		return "已运行 --"
	}
	days := sec / 86400
	hours := (sec % 86400) / 3600
	mins := (sec % 3600) / 60
	switch {
	case days > 0:
		return fmt.Sprintf("已运行 %d天 %d小时", days, hours)
	case hours > 0:
		return fmt.Sprintf("已运行 %d小时 %d分", hours, mins)
	default:
		return fmt.Sprintf("已运行 %d分", mins)
	}
}

func formatUptimeClock(sec uint64) string {
	if sec == 0 {
		return "--:--:--"
	}
	days := sec / 86400
	hours := (sec % 86400) / 3600
	mins := (sec % 3600) / 60
	secs := sec % 60
	if days > 0 {
		return fmt.Sprintf("%d天 %02d:%02d:%02d", days, hours, mins, secs)
	}
	return fmt.Sprintf("%02d:%02d:%02d", hours, mins, secs)
}

func formatRefreshLabel(ms int) string {
	if ms%1000 == 0 {
		return fmt.Sprintf("每 %d 秒刷新", ms/1000)
	}
	return fmt.Sprintf("每 %.1f 秒刷新", float64(ms)/1000.0)
}

func shortenCPUModel(m string) string {
	m = strings.ReplaceAll(m, "(R)", "")
	m = strings.ReplaceAll(m, "(TM)", "")
	m = strings.ReplaceAll(m, "Core ", "")
	return strings.Join(strings.Fields(m), " ")
}

func shortenGPUModel(m string) string {
	m = strings.ReplaceAll(m, "GeForce ", "")
	m = strings.ReplaceAll(m, " Laptop GPU", "")
	return strings.Join(strings.Fields(m), " ")
}

type App struct {
	svc       *app.Service
	win       *mygo.Window
	panelWin  *mygo.Window
	hudWin    *mygo.Window
	tray      *mygo.Tray
	titleIcon *ui.Bitmap

	nav            *ui.Signal[int]
	perfSubTab     *ui.Signal[int]
	cpuViewMode    *ui.Signal[int] // 0=逐核波形, 1=总体趋势
	platformTab    *ui.Signal[int]
	darkMode       *ui.Signal[bool]
	windowActive   *ui.Signal[bool]
	windowBackdrop *ui.Signal[string]
	windowOpacityPct *ui.Signal[int]
	windowOpacitySig *ui.Signal[float64]
	uiScalePct       *ui.Signal[int]
	uiScaleDraft     *ui.Signal[float64]
	uiScaleSeq       atomic.Uint64
	oemTaskExists    *ui.Signal[bool]
	oemTaskEnabled   *ui.Signal[bool]
	bootEnabled      *ui.Signal[bool]
	hideTrimSeq      atomic.Uint64
	isVibrant        *ui.Signal[bool]
	titleBarH      *ui.Signal[float32]
	titleBarPadR   *ui.Signal[float32]
	paused       *ui.Signal[bool]
	toastSeq     atomic.Uint64
	toastEv      *ui.Signal[toastEvent]
	histMins     *ui.Signal[int]
	history      *historyStore
	cores        *coreStore
	curve        *curveStore

	// Live waveform ring buffers
	cpuSpark  *sparkStore
	gpuSpark  *sparkStore
	fanSpark  *sparkStore
	fan2Spark *sparkStore
	memSpark  *sparkStore

	selectedCurveIdx *ui.Signal[int]
	curveNodes       *ui.Signal[[]curveNodeItem]

	strategy     *ui.Signal[string]
	activePreset *ui.Signal[string]
	presetList   *ui.Signal[[]presetEntry]
	powerMode    *ui.Signal[int]
	writeEngine  *ui.Signal[string]
	sensorEngine *ui.Signal[string]
	powerPlans   *ui.Signal[[]powerplan.Scheme]

	// Hardware capability flags (hide fake/unsupported features on SQ111)
	hasRGB      *ui.Signal[bool]
	supportsHSR *ui.Signal[bool]
	boostActive    *ui.Signal[bool]
	boostAtMax     *ui.Signal[bool]
	boostMaxSpeed  *ui.Signal[int]
	turboBoost     *ui.Signal[bool]
	boostAutoOff   *ui.Signal[string]
	boostRemainStr *ui.Signal[string]
	diskLogMode    *ui.Signal[string]
	touchpadOn  *ui.Signal[bool]
	winKeyLock  *ui.Signal[bool]
	hdmiPlugged *ui.Signal[bool]

	// Lifted control state so switching tabs keeps user selections intact
	cpuMaxSig    *ui.Signal[float64]
	cpuMinSig    *ui.Signal[float64]
	eppSig       *ui.Signal[float64]
	boostMode    *ui.Signal[int]
	aspmMode     *ui.Signal[int]
	cpuPL1Sig    *ui.Signal[float64]
	cpuPL2Sig    *ui.Signal[float64]
	cpuTauSig    *ui.Signal[float64]
	cpuTauStr    *ui.Signal[string]
	cpuPowerStr  *ui.Signal[string]
	ecVersionStr *ui.Signal[string]
	gpuPL        *ui.Signal[float64]
	gpuMaxClk    *ui.Signal[float64]
	ledColor     *ui.Signal[s.Color]
	zoneSeg      *ui.Signal[int]
	ledMode      *ui.Signal[int]
	ledBright    *ui.Signal[float64]

	liveTargetTemp *ui.Signal[float64]
	hasLiveTemp    *ui.Signal[bool]
	targetTemp     *ui.Signal[float64]
	targetHyst     *ui.Signal[float64]
	targetKP       *ui.Signal[float64]
	targetMin      *ui.Signal[float64]
	manualSpeed    *ui.Signal[float64]
	panicCPU       *ui.Signal[float64]
	panicGPU       *ui.Signal[float64]

	refreshMS       *ui.Signal[float64]
	refreshLabelStr *ui.Signal[string]
	pollMS          *ui.Signal[float64]
	samplesCnt      *ui.Signal[float64]
	hbSec           *ui.Signal[float64]
	hystTemp        *ui.Signal[float64]
	procPriority    *ui.Signal[string]
	memLimitMB      *ui.Signal[int]
	autoTrimMin     *ui.Signal[int]
	selfMemStr         *ui.Signal[string]
	selfMemValStr      *ui.Signal[string]
	appUptimeStr       *ui.Signal[string]
	appGoroutineStr    *ui.Signal[string]
	appWriteCountStr   *ui.Signal[string]
	watchdogStatusStr  *ui.Signal[string]
	watchdogOK         *ui.Signal[bool]
	sysThreadHandleStr *ui.Signal[string]
	gpuCapsStr         *ui.Signal[string]
	hudVisible         *ui.Signal[bool]

	// Symmetric numeric/unit hero telemetry
	cpuTempStr   *ui.Signal[string]
	cpuTempNum   *ui.Signal[string]
	cpuPowerNum  *ui.Signal[string]
	cpuPowerWStr *ui.Signal[string]
	cpuUtilNum   *ui.Signal[string]
	cpuUtilBadge *ui.Signal[string]
	cpuSpeedNum  *ui.Signal[string]
	cpuFooterL   *ui.Signal[string]
	cpuFooterR   *ui.Signal[string]
	cpuTempRatio *ui.Signal[float32]

	gpuTempStr   *ui.Signal[string]
	gpuTempNum   *ui.Signal[string]
	gpuPowerNum  *ui.Signal[string]
	gpuPowerWStr *ui.Signal[string]
	gpuUtilNum   *ui.Signal[string]
	gpuUtilBadge *ui.Signal[string]
	gpuClkNum    *ui.Signal[string]
	gpuMemClkNum *ui.Signal[string]
	gpuVRAMStr   *ui.Signal[string]
	gpuPLRange   *ui.Signal[string]
	gpuModelStr  *ui.Signal[string]
	gpuFooterL   *ui.Signal[string]
	gpuFooterR   *ui.Signal[string]
	gpuTempRatio *ui.Signal[float32]

	cpuRPMStr     *ui.Signal[string]
	cpuFanNum     *ui.Signal[string]
	cpuFanPctNum  *ui.Signal[string]
	cpuFanPctStr  *ui.Signal[string]
	cpuFanFooterL *ui.Signal[string]
	cpuFanFooterR *ui.Signal[string]
	fanRatio      *ui.Signal[float32]

	gpuRPMStr     *ui.Signal[string]
	gpuFanNum     *ui.Signal[string]
	gpuFanPctNum  *ui.Signal[string]
	gpuFanPctStr  *ui.Signal[string]
	gpuFanFooterL *ui.Signal[string]
	gpuFanFooterR *ui.Signal[string]
	gpuFanRatio   *ui.Signal[float32]

	// Left hardware rail 2-line compact summaries
	railOvSub1  *ui.Signal[string]
	railOvSub2  *ui.Signal[string]
	railCpuSub1 *ui.Signal[string]
	railCpuSub2 *ui.Signal[string]
	railMemSub1 *ui.Signal[string]
	railMemSub2 *ui.Signal[string]
	railGpuSub1 *ui.Signal[string]
	railGpuSub2 *ui.Signal[string]
	railFanSub1 *ui.Signal[string]
	railFanSub2 *ui.Signal[string]

	// CPU detail view stats & specs
	cpuModelStr      *ui.Signal[string]
	coreSummaryStr   *ui.Signal[string]
	pCoreFreqNum     *ui.Signal[string]
	eCoreFreqNum     *ui.Signal[string]
	pCoreFreqStr     *ui.Signal[string]
	eCoreFreqStr     *ui.Signal[string]
	cpuBaseMHzStr    *ui.Signal[string]
	cpuCoresSpecStr  *ui.Signal[string]
	cpuThreadsSpec   *ui.Signal[string]
	cpuMinMaxMHzStr  *ui.Signal[string]
	cpuMSRPLSpecStr  *ui.Signal[string]
	cpuBIOSPLSpecStr *ui.Signal[string]
	panicSpecStr     *ui.Signal[string]
	procOnlyStr      *ui.Signal[string]
	threadOnlyStr    *ui.Signal[string]
	handleOnlyStr    *ui.Signal[string]
	uptimeClockStr   *ui.Signal[string]

	// Throttle reason & power supply telemetry (v2.2.3)
	throttleSummaryStr   *ui.Signal[string]
	throttleActive       *ui.Signal[bool]
	throttleAvailable    *ui.Signal[bool]
	throttleProchot      *ui.Signal[bool]
	throttleThermal      *ui.Signal[bool]
	throttlePower        *ui.Signal[bool]
	throttleCurrent      *ui.Signal[bool]
	throttleCross        *ui.Signal[bool]
	throttleMCHBAR       *ui.Signal[bool]
	throttleLoggedStr    *ui.Signal[string]
	cpuVcoreStr          *ui.Signal[string]
	cpuTjMaxStr          *ui.Signal[string]
	cpuMSRRaw1Str        *ui.Signal[string]
	cpuMSRRaw2Str        *ui.Signal[string]
	cpuMhzLimitStr       *ui.Signal[string]
	powerSupplyBadgeStr  *ui.Signal[string]
	powerSupplyDetailStr *ui.Signal[string]
	powerSupplyWarn      *ui.Signal[bool]
	ecPowerBudgetStr     *ui.Signal[string]

	// Memory breakdown
	memStr              *ui.Signal[string]
	memTotalSpecStr     *ui.Signal[string]
	memUsedNum          *ui.Signal[string]
	memAvailNum         *ui.Signal[string]
	memCommitNum        *ui.Signal[string]
	memCacheNum         *ui.Signal[string]
	memPctNum           *ui.Signal[string]
	memRatio            *ui.Signal[float32]
	memCacheRatio       *ui.Signal[float32]
	memAvailStr         *ui.Signal[string]
	memCommitStr        *ui.Signal[string]
	memCommitRatio      *ui.Signal[float32]
	memCacheStr         *ui.Signal[string]
	memKernelStr        *ui.Signal[string]
	kernelPagedOnlyStr  *ui.Signal[string]
	kernelNonPagedStr   *ui.Signal[string]
	statusPagedStr      *ui.Signal[string]
	statusCacheStr      *ui.Signal[string]
	procThreadStr       *ui.Signal[string]
	uptimeStr           *ui.Signal[string]
	cpuSideLine1        *ui.Signal[string]
	gpuSideLine1        *ui.Signal[string]
	cpuSideFanStr       *ui.Signal[string]
	gpuSideFanStr       *ui.Signal[string]
	globalFanBadge      *ui.Signal[string]
	fanModeShortStr     *ui.Signal[string]
	powerStr            *ui.Signal[string]
	powerModeBadge      *ui.Signal[string]
	engineKey           *ui.Signal[string]
	engineLabel         *ui.Signal[string]
	capsSummary         *ui.Signal[string]
	capsRaw             *ui.Signal[string]
	powerPlanLabel      *ui.Signal[string]
	displayModeStr      *ui.Signal[string]
	displayModeShortStr *ui.Signal[string]
	displayModeVal      *ui.Signal[int]
	hsrModeStr          *ui.Signal[string]
	hsrModeVal          *ui.Signal[int]
	cameraEnabled       *ui.Signal[bool]
	cameraStr           *ui.Signal[string]
	ledStatus           *ui.Signal[string]
	eventsText          *ui.Signal[string]
	wmiLastSum     *ui.Signal[string]
	wmiLastHex     *ui.Signal[string]
	ecDumpText     *ui.Signal[string]
	ecDiagSummary  *ui.Signal[string]
	ecDiagHasData  *ui.Signal[bool]
	ecDecoded      *ui.Signal[app.ECDecoded]
	healthSummary  *ui.Signal[string]
	healthChecks   *ui.Signal[[]app.HealthCheckItem]
	p006b0ModeTab  *ui.Signal[int]
	logExpanded    *ui.Signal[bool]
	logText        *ui.Signal[string]
	lastAlertSeen  string
	syncedPowerCtl bool
	syncedCPUPower bool
}

func equalHealthChecks(a, b []app.HealthCheckItem) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func backdropToVibrancy(mode string) mygo.Vibrancy {
	switch mode {
	case "mica":
		return mygo.VibrancyMica
	case "tabbed":
		return mygo.VibrancyTabbed
	case "solid":
		return mygo.VibrancyNone
	default:
		return mygo.VibrancyAcrylic
	}
}

func buildCurveNodeItems(pts []controller.Point) []curveNodeItem {
	canDel := len(pts) > controller.MinCurvePoints
	out := make([]curveNodeItem, len(pts))
	for i, pt := range pts {
		out[i] = curveNodeItem{Idx: i, Temp: pt[0], Speed: pt[1], CanDelete: canDel}
	}
	return out
}

func buildPresetList(cfg config.Config) []presetEntry {
	out := make([]presetEntry, 0, len(cfg.Presets))
	// Preserve natural progression of built-in presets: 静音 -> 均衡 -> 激进 -> 10节点 -> 12节点.
	seen := make(map[string]bool, len(controller.BuiltinPresets))
	for _, bp := range controller.BuiltinPresets {
		if p, ok := cfg.Presets[bp.Key]; ok {
			out = append(out, presetEntry{Key: bp.Key, Label: p.Label, Builtin: true})
			seen[bp.Key] = true
		}
	}
	var customKeys []string
	for k := range cfg.Presets {
		if !seen[k] {
			customKeys = append(customKeys, k)
		}
	}
	sort.Strings(customKeys)
	for _, k := range customKeys {
		out = append(out, presetEntry{
			Key:     k,
			Label:   cfg.Presets[k].Label,
			Builtin: config.IsBuiltin(k),
		})
	}
	return out
}

func humanEngineName(key string) string {
	switch strings.ToLower(strings.TrimSpace(key)) {
	case controller.EnginePawnIO:
		return "PawnIO EC"
	default:
		return "只读预演"
	}
}

func calcFanPct(rpm uint16, maxRPM int) int {
	if maxRPM <= 0 || rpm == 0 {
		return 0
	}
	p := int(math.Round(float64(rpm) * 100.0 / float64(maxRPM)))
	if p < 0 {
		return 0
	}
	if p > 100 {
		return 100
	}
	return p
}

func formatFanTargetShort(lt controller.Latest, boostOn bool, boostCap int) string {
	if lt.FailSafe {
		return "传感失效"
	}
	if lt.SafetyHold {
		return "高温保护"
	}
	if boostOn || lt.BoostActive {
		if boostCap > 0 && boostCap < 100 {
			return fmt.Sprintf("强冷 %d%%", boostCap)
		}
		return "强冷 FANM"
	}
	if strings.EqualFold(lt.Engine, controller.EngineDryRun) {
		return "只读预演"
	}
	if lt.Speed == 0xFF {
		return "BIOS 自动"
	}
	switch {
	case lt.Mode == controller.ControlModeManual:
		return fmt.Sprintf("手动 %d%%", lt.Speed)
	case lt.Mode == controller.ControlModeTarget:
		return fmt.Sprintf("温控 %d%%", lt.Speed)
	default:
		return fmt.Sprintf("目标 %d%%", lt.Speed)
	}
}

func powerModeName(mode int) string {
	switch mode {
	case 0:
		return "狂暴"
	case 1:
		return "游戏"
	default:
		return "办公"
	}
}

func New(svc *app.Service) *App {
	cfg := svc.ConfigSnapshot()
	snap := svc.Snapshot()

	cpuMax, cpuMin, epp := 100.0, 5.0, 30.0
	boostInit, aspmInit := -1, -1
	if snap.PowerState.MaxPct > 0 {
		cpuMax = float64(snap.PowerState.MaxPct)
	}
	if snap.PowerState.MinPct >= 0 {
		cpuMin = float64(snap.PowerState.MinPct)
	}
	if snap.PowerState.EPPPct >= 0 {
		epp = float64(snap.PowerState.EPPPct)
	}
	if snap.PowerState.BoostMode >= 0 {
		boostInit = snap.PowerState.BoostMode
	}
	if snap.PowerState.ASPMMode >= 0 {
		aspmInit = snap.PowerState.ASPMMode
	}
	gpuPL := 70.0
	if snap.GPUCaps.Available && snap.GPUCaps.DefaultW >= 15 {
		gpuPL = snap.GPUCaps.DefaultW
	}
	initEngine := strings.ToLower(cfg.WriteEngine)
	if svc.Simulate {
		initEngine = controller.EngineDryRun
	}

	titleBmp, _ := ui.DecodeBitmap(appIconPNG)
	return &App{
		svc:              svc,
		titleIcon:        titleBmp,
		nav:              ui.NewSignal(pageIDDashboard),
		perfSubTab:       ui.NewSignal(perfSubOverview),
		cpuViewMode:      ui.NewSignal(0),
		platformTab:      ui.NewSignal(0),
		darkMode:         ui.NewSignal(cfg.Theme != "light"),
		windowActive:     ui.NewSignal(true),
		windowBackdrop:   ui.NewSignal(cfg.WindowBackdrop),
		windowOpacityPct: ui.NewSignal(cfg.WindowOpacityPct),
		windowOpacitySig: ui.NewSignal(float64(cfg.WindowOpacityPct)),
		uiScalePct:       ui.NewSignal(cfg.UIScalePct),
		uiScaleDraft:     ui.NewSignal(float64(cfg.UIScalePct)),
		oemTaskExists:    ui.NewSignal(snap.OEMTaskExists),
		oemTaskEnabled:   ui.NewSignal(snap.OEMTaskEnabled),
		bootEnabled:      ui.NewSignal(snap.BootOn),
		isVibrant:        ui.NewSignal(false),
		titleBarH:        ui.NewSignal(float32(34)),
		titleBarPadR:     ui.NewSignal(float32(12)),
		paused:           ui.NewSignal(false),
		toastEv:          ui.NewSignal(toastEvent{}),
		histMins:         ui.NewSignal(cfg.HistoryMinutes),
		history:          newHistoryStore(),
		cores:            newCoreStore(),
		curve:            newCurveStore(cfg.Curve),
		cpuSpark:         newSparkStore(),
		gpuSpark:         newSparkStore(),
		fanSpark:         newSparkStore(),
		fan2Spark:        newSparkStore(),
		memSpark:         newSparkStore(),
		selectedCurveIdx: ui.NewSignal(-1),
		curveNodes:       ui.NewSignalFunc(buildCurveNodeItems(cfg.Curve), equalCurveNodes),
		strategy:         ui.NewSignal(cfg.Strategy),
		activePreset:     ui.NewSignal(cfg.ActivePreset),
		presetList:       ui.NewSignalFunc(buildPresetList(cfg), equalPresetList),
		powerMode:        ui.NewSignal(cfg.PowerMode),
		writeEngine:      ui.NewSignal(initEngine),
		sensorEngine:     ui.NewSignal(cfg.SensorEngine),
		powerPlans:       ui.NewSignalFunc(snap.PowerPlans, equalPowerPlans),
		hasRGB:           ui.NewSignal(snap.Caps.Valid && snap.Caps.HasRGBKeyboard),
		supportsHSR:      ui.NewSignal(snap.HWStatus.Valid && snap.HWStatus.SupportsHSR),
		boostActive:      ui.NewSignal(snap.ManualBoost),
		boostAtMax:       ui.NewSignal(cfg.BoostAtMax),
		boostMaxSpeed:    ui.NewSignal(cfg.BoostMaxSpeed),
		turboBoost:       ui.NewSignal(cfg.TurboLinkBoost),
		boostAutoOff:     ui.NewSignal(cfg.BoostAutoOff),
		boostRemainStr:   ui.NewSignal(""),
		diskLogMode:      ui.NewSignal(cfg.DiskLogMode),
		touchpadOn:       ui.NewSignal(snap.HWStatus.TouchpadEnabled),
		winKeyLock:       ui.NewSignal(false),
		hdmiPlugged:      ui.NewSignal(snap.DisplayStatus.HDMIPlugged),
		cpuMaxSig:        ui.NewSignal(cpuMax),
		cpuMinSig:        ui.NewSignal(cpuMin),
		eppSig:           ui.NewSignal(epp),
		boostMode:        ui.NewSignal(boostInit),
		aspmMode:         ui.NewSignal(aspmInit),
		cpuPL1Sig:        ui.NewSignal(45.0),
		cpuPL2Sig:        ui.NewSignal(80.0),
		cpuTauSig:        ui.NewSignal(28.0),
		cpuTauStr:        ui.NewSignal("28.0 s"),
		cpuPowerStr:      ui.NewSignal("等待 PawnIO IntelMSR / IntelMCHBAR 读取…"),
		ecVersionStr:     ui.NewSignal(""),
		gpuPL:            ui.NewSignal(gpuPL),
		gpuMaxClk:        ui.NewSignal(2500.0),
		ledColor:         ui.NewSignal(s.Hex("#38BDF8")),
		zoneSeg:          ui.NewSignal(0),
		ledMode:          ui.NewSignal(1),
		ledBright:        ui.NewSignal(100.0),
		liveTargetTemp:   ui.NewSignal(0.0),
		hasLiveTemp:      ui.NewSignal(false),
		targetTemp:       ui.NewSignal(cfg.Target.Temp),
		targetHyst:       ui.NewSignal(cfg.Target.Hysteresis),
		targetKP:         ui.NewSignal(cfg.Target.KP),
		targetMin:        ui.NewSignal(float64(cfg.Target.Min)),
		manualSpeed:      ui.NewSignal(float64(cfg.ManualSpeed)),
		panicCPU:         ui.NewSignal(cfg.PanicCPUTemp),
		panicGPU:         ui.NewSignal(cfg.PanicGPUTemp),
		refreshMS:        ui.NewSignal(float64(cfg.RefreshIntervalMS)),
		refreshLabelStr:  ui.NewSignal(formatRefreshLabel(cfg.RefreshIntervalMS)),
		pollMS:           ui.NewSignal(float64(cfg.PollIntervalMS)),
		samplesCnt:       ui.NewSignal(float64(cfg.SamplesPerCycle)),
		hbSec:            ui.NewSignal(float64(cfg.HeartbeatSec)),
		hystTemp:         ui.NewSignal(cfg.HysteresisTemp),
		procPriority:     ui.NewSignal(cfg.ProcessPriority),
		memLimitMB:       ui.NewSignal(cfg.MemLimitMB),
		autoTrimMin:      ui.NewSignal(cfg.AutoTrimMinutes),
		selfMemStr:         ui.NewSignal("自身内存: -- MB"),
		selfMemValStr:      ui.NewSignal("-- MB"),
		appUptimeStr:       ui.NewSignal("已守护 00:00:00"),
		appGoroutineStr:    ui.NewSignal("协程 --"),
		appWriteCountStr:   ui.NewSignal("已提交 0 次"),
		watchdogStatusStr:  ui.NewSignal("只读预演"),
		watchdogOK:         ui.NewSignal(false),
		sysThreadHandleStr: ui.NewSignal("线程 -- / 句柄 --"),
		gpuCapsStr:         ui.NewSignal("正在检测 GPU 能力…"),
		hudVisible:         ui.NewSignal(cfg.ShowHUD),

		cpuTempStr:   ui.NewSignal("--°C"),
		cpuTempNum:   ui.NewSignal("--"),
		cpuPowerNum:  ui.NewSignal("--"),
		cpuPowerWStr: ui.NewSignal("-- W"),
		cpuUtilNum:   ui.NewSignal("--"),
		cpuUtilBadge: ui.NewSignal("负载 --%"),
		cpuSpeedNum:  ui.NewSignal("--"),
		cpuFooterL:   ui.NewSignal("-- GHz"),
		cpuFooterR:   ui.NewSignal("PL --/--W"),
		cpuTempRatio: ui.NewSignal(float32(0)),

		gpuTempStr:   ui.NewSignal("--°C"),
		gpuTempNum:   ui.NewSignal("--"),
		gpuPowerNum:  ui.NewSignal("--"),
		gpuPowerWStr: ui.NewSignal("-- W"),
		gpuUtilNum:   ui.NewSignal("--"),
		gpuUtilBadge: ui.NewSignal("占用 --%"),
		gpuClkNum:    ui.NewSignal("--"),
		gpuMemClkNum: ui.NewSignal("--"),
		gpuVRAMStr:   ui.NewSignal("-- / -- GB"),
		gpuPLRange:   ui.NewSignal("--"),
		gpuModelStr:  ui.NewSignal("正在检测独立显卡…"),
		gpuFooterL:   ui.NewSignal("-- MHz"),
		gpuFooterR:   ui.NewSignal("显存 --/--G"),
		gpuTempRatio: ui.NewSignal(float32(0)),

		cpuRPMStr:     ui.NewSignal("-- RPM"),
		cpuFanNum:     ui.NewSignal("--"),
		cpuFanPctNum:  ui.NewSignal("--"),
		cpuFanPctStr:  ui.NewSignal("--%"),
		cpuFanFooterL: ui.NewSignal("等待读取"),
		cpuFanFooterR: ui.NewSignal(fmt.Sprintf("满转 %d", controller.Fan1MaxRPM)),
		fanRatio:      ui.NewSignal(float32(0)),

		gpuRPMStr:     ui.NewSignal("-- RPM"),
		gpuFanNum:     ui.NewSignal("--"),
		gpuFanPctNum:  ui.NewSignal("--"),
		gpuFanPctStr:  ui.NewSignal("--%"),
		gpuFanFooterL: ui.NewSignal("等待读取"),
		gpuFanFooterR: ui.NewSignal(fmt.Sprintf("满转 %d", controller.Fan2MaxRPM)),
		gpuFanRatio:   ui.NewSignal(float32(0)),

		railOvSub1:  ui.NewSignal("待同步"),
		railOvSub2:  ui.NewSignal("CPU -- · GPU --"),
		railCpuSub1: ui.NewSignal("正在读取型号…"),
		railCpuSub2: ui.NewSignal("--%  -- GHz"),
		railMemSub1: ui.NewSignal("-- GB 物理内存"),
		railMemSub2: ui.NewSignal("-- / -- GB"),
		railGpuSub1: ui.NewSignal("独立显卡"),
		railGpuSub2: ui.NewSignal("--%  --°C  -- W"),
		railFanSub1: ui.NewSignal(humanEngineName(initEngine)),
		railFanSub2: ui.NewSignal("C --% · G --%"),

		cpuModelStr:      ui.NewSignal("正在读取处理器型号…"),
		coreSummaryStr:   ui.NewSignal("等待核心采样…"),
		pCoreFreqNum:     ui.NewSignal("--"),
		eCoreFreqNum:     ui.NewSignal("--"),
		pCoreFreqStr:     ui.NewSignal("-- GHz"),
		eCoreFreqStr:     ui.NewSignal("-- GHz"),
		cpuBaseMHzStr:    ui.NewSignal("-- GHz"),
		cpuCoresSpecStr:  ui.NewSignal("--"),
		cpuThreadsSpec:   ui.NewSignal("--"),
		cpuMinMaxMHzStr:  ui.NewSignal("--"),
		cpuMSRPLSpecStr:  ui.NewSignal("--"),
		cpuBIOSPLSpecStr: ui.NewSignal("--"),
		panicSpecStr:     ui.NewSignal(fmt.Sprintf("CPU %.0f°C / GPU %.0f°C", cfg.PanicCPUTemp, cfg.PanicGPUTemp)),
		procOnlyStr:      ui.NewSignal("--"),
		threadOnlyStr:    ui.NewSignal("--"),
		handleOnlyStr:    ui.NewSignal("--"),
		uptimeClockStr:   ui.NewSignal("--:--:--"),

		throttleSummaryStr:   ui.NewSignal("待提权读取"),
		throttleActive:       ui.NewSignal(false),
		throttleAvailable:    ui.NewSignal(false),
		throttleProchot:      ui.NewSignal(false),
		throttleThermal:      ui.NewSignal(false),
		throttlePower:        ui.NewSignal(false),
		throttleCurrent:      ui.NewSignal(false),
		throttleCross:        ui.NewSignal(false),
		throttleMCHBAR:       ui.NewSignal(false),
		throttleLoggedStr:    ui.NewSignal("--"),
		cpuVcoreStr:          ui.NewSignal("--"),
		cpuTjMaxStr:          ui.NewSignal("--"),
		cpuMSRRaw1Str:        ui.NewSignal("--"),
		cpuMSRRaw2Str:        ui.NewSignal("--"),
		cpuMhzLimitStr:       ui.NewSignal("--"),
		powerSupplyBadgeStr:  ui.NewSignal("检测中"),
		powerSupplyDetailStr: ui.NewSignal("--"),
		powerSupplyWarn:      ui.NewSignal(false),
		ecPowerBudgetStr:     ui.NewSignal("--"),

		memStr:              ui.NewSignal("--"),
		memTotalSpecStr:     ui.NewSignal("-- GB 物理内存"),
		memUsedNum:          ui.NewSignal("--"),
		memAvailNum:         ui.NewSignal("--"),
		memCommitNum:        ui.NewSignal("--"),
		memCacheNum:         ui.NewSignal("--"),
		memPctNum:           ui.NewSignal("--"),
		memRatio:            ui.NewSignal(float32(0)),
		memCacheRatio:       ui.NewSignal(float32(0)),
		memAvailStr:         ui.NewSignal("-- GB"),
		memCommitStr:        ui.NewSignal("-- / -- GB"),
		memCommitRatio:      ui.NewSignal(float32(0)),
		memCacheStr:         ui.NewSignal("-- GB"),
		memKernelStr:        ui.NewSignal("-- / -- MB"),
		kernelPagedOnlyStr:  ui.NewSignal("--"),
		kernelNonPagedStr:   ui.NewSignal("--"),
		statusPagedStr:      ui.NewSignal("分页缓冲池 --"),
		statusCacheStr:      ui.NewSignal("缓存 --"),
		procThreadStr:       ui.NewSignal("进程 -- · 线程 -- · 句柄 --"),
		uptimeStr:           ui.NewSignal("已运行 --"),
		cpuSideLine1:        ui.NewSignal("--°C · -- W"),
		gpuSideLine1:        ui.NewSignal("--°C · -- W"),
		cpuSideFanStr:       ui.NewSignal("--% · -- RPM"),
		gpuSideFanStr:       ui.NewSignal("--% · -- RPM"),
		globalFanBadge:      ui.NewSignal("待同步"),
		fanModeShortStr:     ui.NewSignal("曲线调速"),
		powerStr:            ui.NewSignal("--"),
		powerModeBadge:      ui.NewSignal("待同步"),
		engineKey:           ui.NewSignal(initEngine),
		engineLabel:         ui.NewSignal(humanEngineName(initEngine)),
		capsSummary:         ui.NewSignal(svc.Platform.ShortBadge()),
		capsRaw:             ui.NewSignal("待探测 / 未响应"),
		powerPlanLabel:      ui.NewSignal(snap.ActivePlan),
		displayModeStr:      ui.NewSignal("尚未探测显卡输出状态"),
		displayModeShortStr: ui.NewSignal("未探测"),
		displayModeVal:      ui.NewSignal(-1),
		hsrModeStr:          ui.NewSignal("本机面板不支持 HSR"),
		hsrModeVal:          ui.NewSignal(-1),
		cameraEnabled:       ui.NewSignal(true),
		cameraStr:           ui.NewSignal("检测中…"),
		ledStatus:           ui.NewSignal("尚未读取固件状态"),
		eventsText:          ui.NewSignal("等待 Fn 热键或硬件事件…"),
		wmiLastSum:          ui.NewSignal("点击上方只读预设按钮即可探测本机 SQ111 响应"),
		wmiLastHex:          ui.NewSignal(""),
		ecDumpText:          ui.NewSignal("点击「抓取只读快照」通过 PawnIO 读取 0x00–0xFF（需管理员权限）"),
		ecDiagSummary:       ui.NewSignal("尚未抓取 256 字节快照，点击右侧按钮实时解码隐藏寄存器"),
		ecDiagHasData:       ui.NewSignal(false),
		ecDecoded:           ui.NewSignal(app.ECDecoded{}),
		healthSummary:       ui.NewSignal("100% 只读体检 · 未执行"),
		healthChecks:        ui.NewSignalFunc([]app.HealthCheckItem{}, equalHealthChecks),
		p006b0ModeTab:       ui.NewSignal(0),
		logExpanded:         ui.NewSignal(false),
		logText:             ui.NewSignal("暂无日志记录"),
		syncedPowerCtl:      snap.PowerState.MaxPct > 0 || snap.PowerState.MinPct >= 0,
	}
}

func (a *App) syncCurveNodes() {
	a.curveNodes.Set(buildCurveNodeItems(a.curve.Peek()))
}

func (a *App) th() Theme {
	if a.darkMode.Get() {
		return DarkTheme
	}
	return LightTheme
}

func (a *App) col(fn func(Theme) s.Color) func() s.Color {
	return func() s.Color { return fn(a.th()) }
}

func (a *App) bindWindowTheme(c *ui.Context, syncNative bool) {
	ui.Effect(func() {
		dark := a.darkMode.Get()
		if dark {
			c.SetTheme(MyGoDarkTheme())
			if syncNative && a.win != nil {
				mygo.Theme.SetSource(mygo.ThemeDark)
			}
		} else {
			c.SetTheme(MyGoLightTheme())
			if syncNative && a.win != nil {
				mygo.Theme.SetSource(mygo.ThemeLight)
			}
		}
	})
}

func (a *App) refreshPresetList() {
	a.presetList.Set(buildPresetList(a.svc.ConfigSnapshot()))
}

// postUI schedules fn on the MyGo main UI thread via Window.Update so
// signals, toasts, and UI snapshots are never mutated from background goroutines.
// Falls back to panelWin.Update when running headless in tray-only mode before
// the lazy-loaded main window is created.
func (a *App) postUI(fn func()) {
	if fn == nil {
		return
	}
	if a.win != nil {
		a.win.Update(fn)
		return
	}
	if a.panelWin != nil {
		a.panelWin.Update(fn)
		return
	}
	fn()
}

func (a *App) toastMsg(msg string) {
	if strings.TrimSpace(msg) == "" {
		return
	}
	a.postUI(func() {
		n := a.toastSeq.Add(1)
		a.toastEv.Set(toastEvent{seq: n, msg: msg})
	})
}

func (a *App) postRefreshAndToast(msg string) {
	a.postUI(func() {
		a.refreshSnapshot()
		if strings.TrimSpace(msg) != "" {
			n := a.toastSeq.Add(1)
			a.toastEv.Set(toastEvent{seq: n, msg: msg})
		}
	})
}

func (a *App) cycleRefreshInterval() {
	cur := int(a.refreshMS.Peek())
	next := 2000
	switch {
	case cur < 1500:
		next = 2000
	case cur < 2500:
		next = 3000
	case cur < 4500:
		next = 5000
	default:
		next = 1000
	}
	a.refreshMS.Set(float64(next))
	a.refreshLabelStr.Set(formatRefreshLabel(next))
	_ = a.svc.ApplyConfig(func(c *config.Config) { c.RefreshIntervalMS = next })
	a.toastMsg("刷新间隔已切换为: " + formatRefreshLabel(next))
}

func (a *App) surfaceBg() s.Color {
	t := a.th()
	if a.isVibrant.Get() {
		op := max(float32(0.60), min(float32(1.0), float32(a.windowOpacityPct.Get())/100.0+0.02))
		return colorAlpha(t.Surface, op)
	}
	return t.Surface
}

func (a *App) surfaceAltBg() s.Color {
	t := a.th()
	if a.isVibrant.Get() {
		op := max(float32(0.60), min(float32(1.0), float32(a.windowOpacityPct.Get())/100.0-0.02))
		return colorAlpha(t.SurfaceAlt, op)
	}
	return t.SurfaceAlt
}

func (a *App) chromeBg() s.Color {
	t := a.th()
	base := t.Chrome
	if !a.windowActive.Get() {
		base = t.ChromeInactive
	}
	if a.isVibrant.Get() {
		op := max(float32(0.60), min(float32(1.0), float32(a.windowOpacityPct.Get())/100.0+0.04))
		return colorAlpha(base, op)
	}
	return base
}

func (a *App) rootBg() s.Color {
	t := a.th()
	base := t.Bg
	if !a.windowActive.Get() {
		base = t.BgInactive
	}
	if a.isVibrant.Get() {
		op := max(float32(0.60), min(float32(1.0), float32(a.windowOpacityPct.Get())/100.0))
		return colorAlpha(base, op)
	}
	return base
}

func (a *App) applyUIScale(pct int, persist bool) {
	if pct < 10 {
		pct = 10
	} else if pct > 250 {
		pct = 250
	}
	a.uiScalePct.Set(pct)
	a.uiScaleDraft.Set(float64(pct))
	if persist {
		_ = a.svc.ApplyConfig(func(c *config.Config) { c.UIScalePct = pct })
		if pct < 25 {
			a.toastMsg(fmt.Sprintf("已保存缩放 %d%%（受渲染下限保护实际按 25%% 显示，Ctrl+0 恢复 110%%）", pct))
		} else {
			a.toastMsg(fmt.Sprintf("全局界面缩放已设为 %d%%（Ctrl+0 恢复 110%%）", pct))
		}
	}
}

func (a *App) applyWindowOpacity(pct int) {
	if pct < 60 {
		pct = 60
	} else if pct > 100 {
		pct = 100
	}
	a.windowOpacityPct.Set(pct)
	a.windowOpacitySig.Set(float64(pct))
	_ = a.svc.ApplyConfig(func(c *config.Config) { c.WindowOpacityPct = pct })
}

func (a *App) applyBackdrop(mode string) {
	switch mode {
	case "acrylic", "mica", "tabbed", "solid":
	default:
		mode = "acrylic"
	}
	a.windowBackdrop.Set(mode)
	_ = a.svc.ApplyConfig(func(c *config.Config) { c.WindowBackdrop = mode })
	if a.win != nil {
		a.win.SetVibrancy(backdropToVibrancy(mode))
	}
	labels := map[string]string{
		"acrylic": "亚克力模糊 Acrylic",
		"mica":    "云母 Mica",
		"tabbed":  "标签云母 Tabbed",
		"solid":   "纯色不透明",
	}
	a.toastMsg("窗口材质已切换为: " + labels[mode])
}

func (a *App) anyWindowVisible() bool {
	if a.win != nil && a.win.IsVisible() {
		return true
	}
	if a.panelWin != nil && a.panelWin.IsVisible() {
		return true
	}
	if a.hudWin != nil && a.hudWin.IsVisible() {
		return true
	}
	return false
}

func (a *App) syncUIActiveState() {
	active := a.anyWindowVisible()
	a.svc.SetUIActive(active)
	if active {
		a.hideTrimSeq.Add(1) // cancel any pending idle trim
	}
}

func (a *App) scheduleHideTrim(delay time.Duration) {
	if a.anyWindowVisible() {
		return
	}
	seq := a.hideTrimSeq.Add(1)
	go func() {
		time.Sleep(delay)
		if a.hideTrimSeq.Load() != seq || a.anyWindowVisible() {
			return
		}
		a.postUI(func() {
			if a.hideTrimSeq.Load() != seq || a.anyWindowVisible() {
				return
			}
			go func() {
				_ = a.svc.TrimMemory(false)
			}()
		})
	}()
}

func (a *App) ensureMainWindow(hidden bool) {
	if a.win != nil {
		return
	}
	cfg := a.svc.ConfigSnapshot()
	initVib := backdropToVibrancy(cfg.WindowBackdrop)
	if initVib == mygo.VibrancyNone {
		// Windows requires creating with a non-empty Vibrancy so SetVibrancy can toggle live later.
		initVib = mygo.VibrancyAcrylic
	}
	a.win = mygo.NewWindow(mygo.WindowOptions{
		Title:          "神舟控制台 · QNLXS",
		TitleBarStyle:  mygo.TitleBarHidden,
		TitleBarHeight: 34,
		Vibrancy:       initVib,
		Width:          1240,
		Height:         820,
		MinWidth:       960,
		MinHeight:      620,
		Hidden:         hidden,
		Content:        ui.View(a.mainView),
	})
	_ = mygo.App.Dock.SetIcon(appIconPNG)
	if cfg.WindowBackdrop == "solid" {
		a.win.SetVibrancy(mygo.VibrancyNone)
	}
	a.win.OnClose(func(e *mygo.CloseEvent) {
		if !e.Quitting && a.svc.ConfigSnapshot().MinimizeToTray {
			e.PreventDefault()
			a.win.Hide()
			a.syncUIActiveState()
			a.scheduleHideTrim(2 * time.Second)
		}
	})
}

func (a *App) showMainWindow() {
	if a.panelWin != nil {
		a.panelWin.Hide()
	}
	a.ensureMainWindow(false)
	a.win.Show()
	a.win.Focus()
	a.syncUIActiveState()
	a.refreshSnapshot()
}

func (a *App) Run(trayOnly bool) error {
	// Keep tray background daemon alive when all windows are hidden or not yet created.
	mygo.App.OnWindowAllClosed(func() {})
	mygo.App.WhenReady(func() {
		a.setupTray()
		a.setupHUD()
		if a.svc.ConfigSnapshot().ShowHUD && a.hudWin != nil {
			a.hudWin.Show()
		}
		if trayOnly {
			// Lazy-load main window: stay silent in system tray with zero main-GUI GPU surface.
			_ = mygo.App.Dock.SetIcon(appIconPNG)
			a.syncUIActiveState()
			a.scheduleHideTrim(5 * time.Second)
		} else {
			a.ensureMainWindow(false)
			a.syncUIActiveState()
		}
		mygo.App.OnWillQuit(func(*mygo.QuitEvent) {
			if a.tray != nil {
				a.tray.Destroy()
			}
			a.svc.Stop()
		})
	})
	return mygo.App.Run()
}

func (a *App) setupTray() {
	tr, err := mygo.NewTray(mygo.TrayOptions{
		Icon:    trayIconPNG,
		ToolTip: "神舟 S8 控制台 · 左键快捷面板 / 右键菜单",
	})
	if err != nil {
		a.svc.Logger.Printf("托盘初始化失败: %v", err)
		return
	}
	a.tray = tr

	a.panelWin = mygo.NewWindow(mygo.WindowOptions{
		Title:             "Shenzhou Quick Panel",
		Width:             332,
		Height:            286,
		Hidden:            true,
		Frameless:         true,
		DisableResize:     true,
		DisableMinimize:   true,
		DisableMaximize:   true,
		DisableFullScreen: true,
		AlwaysOnTop:       true,
		SkipTaskbar:       true,
		Content:           ui.View(a.quickPanelView),
	})
	a.panelWin.OnBlur(func() {
		a.panelWin.Hide()
		a.syncUIActiveState()
		a.scheduleHideTrim(2 * time.Second)
	})
	a.panelWin.OnClose(func(e *mygo.CloseEvent) {
		if !e.Quitting {
			e.PreventDefault()
			a.panelWin.Hide()
			a.syncUIActiveState()
			a.scheduleHideTrim(2 * time.Second)
		}
	})

	switchMode := func(mode int) func(*mygo.MenuItem, *mygo.Window) {
		return func(*mygo.MenuItem, *mygo.Window) {
			a.powerMode.Set(mode)
			go func() {
				msg := a.svc.SetPowerMode(mode)
				a.postRefreshAndToast(msg)
			}()
		}
	}

	menu := mygo.NewMenu([]*mygo.MenuItem{
		{Label: "打开主控制台", Click: func(*mygo.MenuItem, *mygo.Window) { a.showMainWindow() }},
		mygo.Separator(),
		{Label: "狂暴模式", Click: switchMode(0)},
		{Label: "游戏模式", Click: switchMode(1)},
		{Label: "办公模式", Click: switchMode(2)},
		{Label: "切换强冷满速", Click: func(*mygo.MenuItem, *mygo.Window) {
			next := !a.boostActive.Peek()
			go func() {
				msg := a.svc.SetFanBoost(next)
				a.postRefreshAndToast(msg)
			}()
		}},
		{Label: "清理内存工作集", Click: func(*mygo.MenuItem, *mygo.Window) {
			go func() {
				msg := a.svc.TrimMemory(true)
				a.postRefreshAndToast(msg)
			}()
		}},
		{Label: "交还 BIOS 自动", Click: func(*mygo.MenuItem, *mygo.Window) {
			go func() {
				a.svc.ReleaseFans("托盘菜单释放风扇")
				a.postUI(func() {
					a.boostActive.Set(false)
					a.refreshSnapshot()
				})
			}()
		}},
		mygo.Separator(),
		{Label: "退出（自动释放风扇）", Click: func(*mygo.MenuItem, *mygo.Window) { mygo.App.Quit() }},
	})
	a.tray.OnClick(a.toggleQuickPanel)
	a.tray.OnRightClick(func() {
		if a.panelWin != nil {
			a.panelWin.Hide()
			a.syncUIActiveState()
		}
		a.tray.SetMenu(menu)
		defer a.tray.SetMenu(nil)
		a.tray.PopUpMenu()
	})
}

func (a *App) toggleQuickPanel() {
	if a.panelWin == nil {
		return
	}
	if a.panelWin.IsVisible() {
		a.panelWin.Hide()
		a.syncUIActiveState()
		a.scheduleHideTrim(2 * time.Second)
		return
	}
	anchor := a.tray.Bounds()
	if anchor.Width == 0 || anchor.Height == 0 {
		a.panelWin.Center()
	} else {
		area := mygo.Screen.DisplayNearestPoint(mygo.Point{X: anchor.X, Y: anchor.Y}).WorkArea
		b := a.panelWin.Bounds()
		x := max(area.X, min(anchor.X+(anchor.Width-b.Width)/2, area.X+area.Width-b.Width))
		y := anchor.Y - b.Height - 8
		if y < area.Y {
			y = anchor.Y + anchor.Height + 8
		}
		a.panelWin.SetPosition(x, y)
	}
	a.panelWin.Show()
	a.syncUIActiveState()
	a.refreshSnapshot()
}

func (a *App) mainView() {
	c := ui.Current()
	a.bindWindowTheme(c, true)

	vibrant := c.Vibrancy()
	tb := c.TitleBar()
	winAct := c.WindowActive()
	c.Root().Style(s.Dynamic(func() s.Attr {
		if vibrant.Get() {
			return s.Background(s.Transparent)
		}
		return s.Attr{}
	}))
	ui.Effect(func() {
		a.isVibrant.Set(vibrant.Get())
	})
	ui.Effect(func() {
		a.windowActive.Set(winAct.Get())
	})
	ui.Effect(func() {
		pct := a.uiScalePct.Get()
		eff := float32(max(25, min(250, pct))) / 100.0
		c.SetZoom(eff)
	})
	ui.Effect(func() {
		b := tb.Get()
		h := b.Height
		if h < 34 {
			h = 34
		}
		a.titleBarH.Set(h)
		padR := b.Right
		if padR < 12 {
			padR = 12
		}
		a.titleBarPadR.Set(padR)
	})

	watchChange(a.toastEv.Get, func(ev toastEvent) {
		if ev.msg != "" {
			c.Toast(ev.msg)
		}
	})

	nextInterval := func() time.Duration {
		if !a.anyWindowVisible() {
			return 3 * time.Second
		}
		ms := int(a.refreshMS.Peek())
		if ms < 500 || ms > 10000 {
			ms = 2000
		}
		return time.Duration(ms) * time.Millisecond
	}
	var tick func()
	tick = func() {
		if !a.paused.Peek() && a.anyWindowVisible() {
			a.refreshSnapshot()
		}
		c.After(nextInterval(), tick)
	}
	a.refreshSnapshot()
	c.After(nextInterval(), tick)

	// Lift toasts cleanly above the 28px bottom status bar so they never cover app stats.
	ui.ToastViewport(func(v ui.Element) {
		v.Style(s.Of(s.Position(s.Absolute), s.Bottom(38), s.Left(0), s.Right(0), s.Align(s.Center)))
	})
	a.renderMainContent()
}

func (a *App) renderMainContent() {
	root := ui.Column().Style(s.Of(s.Width(s.Fill), s.Height(s.Fill), s.Background(a.rootBg)))
	root.OnShortcut(ui.Cmd, ui.Key0, func() { a.applyUIScale(110, true) })
	root.OnShortcut(ui.Cmd, ui.KeyEqual, func() { a.applyUIScale(a.uiScalePct.Peek()+10, true) })
	root.OnShortcut(ui.Cmd, ui.KeyMinus, func() { a.applyUIScale(a.uiScalePct.Peek()-10, true) })

	root.Children(func() {
		// Row 1: Slim integrated title bar
		ui.Row().DragWindow().Style(s.Dynamic(func() s.Attr {
			return s.Of(
				s.Width(s.Fill),
				s.Height(a.titleBarH.Get()),
				s.Padding(0, a.titleBarPadR.Get(), 0, 14),
				s.Align(s.Center),
				s.Gap(8),
				s.Shrink(0),
				s.Background(a.chromeBg()),
				smoothHover(),
			)
		})).Children(func() {
			if a.titleIcon != nil {
				ui.Image(a.titleIcon).Style(s.Of(
					s.Width(20), s.Height(20), s.Shrink(0),
					s.Opacity(func() float32 {
						if a.windowActive.Get() {
							return 1.0
						}
						return 0.55
					}),
					smoothHover(),
				))
			} else {
				ui.Icon(IconFan).Style(s.Of(s.Width(16), s.Height(16), s.Shrink(0), s.TextColor(func() s.Color {
					if a.windowActive.Get() {
						return s.RGB(125, 211, 252)
					}
					return a.th().TextDim
				})))
			}
			ui.Text("神舟控制台").Style(s.Of(s.FontSize(13), s.FontWeight(s.Bold), s.TextColor(func() s.Color {
				if a.windowActive.Get() {
					return a.th().Text
				}
				return a.th().TextDim
			})))
			ui.Text(a.svc.Platform.ShortBadge()).Style(s.Of(s.FontSize(11), s.Font(MonoFont), s.TextColor(a.col(func(t Theme) s.Color { return t.TextDim }))))

			ui.Spacer()

			ui.Show(func() bool { return !a.windowActive.Get() }, func() {
				ui.Text("后台非聚焦").Style(s.Of(s.FontSize(11), s.TextColor(a.col(func(t Theme) s.Color { return t.TextDim })), s.Padding(0, 6, 0, 0)))
			})

			ui.Button("悬浮 HUD").Style(a.ghostBarBtnStyle(a.hudVisible.Get)).OnClick(a.toggleHUD)
		})

		// Row 2: Horizontal top tab bar with focus-aware underline indicator
		ui.Row().Style(s.Of(
			s.Width(s.Fill),
			s.Height(40),
			s.Padding(0, 14),
			s.Align(s.Center),
			s.Gap(2),
			s.Shrink(0),
			s.Background(a.chromeBg),
			s.BorderWidth(0, 0, 1, 0),
			s.BorderColor(s.Palette.Border),
			smoothHover(),
		)).Children(func() {
			topTab := func(id int, label string) {
				isAct := func() bool { return a.nav.Get() == id }
				ui.Column().Style(s.Of(
					s.Height(40),
					s.Padding(0, 13),
					s.Justify(s.Center),
					s.Align(s.Center),
					s.Cursor(s.CursorPointer),
					s.Hover(s.Background(s.Palette.SurfaceHover)),
					smoothHover(),
				)).OnClick(func() {
					a.nav.Set(id)
				}).Children(func() {
					ui.Text(label).Style(s.Of(
						s.FontSize(13),
						s.FontWeight(func() s.Weight {
							if isAct() {
								return s.Bold
							}
							return s.Medium
						}),
						s.SingleLine(true),
						s.TextColor(func() s.Color {
							if isAct() {
								if a.windowActive.Get() {
									return a.th().Text
								}
								return a.th().TextMuted
							}
							return a.th().TextMuted
						}),
					))
					ui.Show(isAct, func() {
						ui.Box().Style(s.Of(
							s.Position(s.Absolute),
							s.Bottom(0), s.Left(8), s.Right(8),
							s.Height(2), s.Radius(1),
							s.Background(func() s.Color {
								if a.windowActive.Get() {
									return a.th().TabAccent
								}
								return a.th().InactiveAccent
							}),
							ui.Animate(&ui.Transition{Animation: ui.Snappy, Match: topTabIndicator{}}),
						))
					})
				})
			}

			topTab(pageIDDashboard, "性能监控")
			topTab(pageIDCooling, "风扇曲线")
			topTab(pageIDPlatform, "性能与硬件")
			ui.Show(a.hasRGB.Get, func() {
				topTab(pageIDLighting, "灯光")
			})
			topTab(pageIDDiag, "引擎诊断")
			topTab(pageIDSettings, "设置")

			ui.Spacer()

			// Minimal restrained right utility actions
			ui.Row().Style(s.Of(s.Align(s.Center), s.Gap(4), s.Shrink(0))).Children(func() {
				ui.Row().Style(s.Of(
					s.Height(28), s.Padding(0, 10), s.Radius(6), s.Gap(4), s.Align(s.Center),
					s.Cursor(s.CursorPointer),
					s.Background(func() s.Color {
						if a.boostActive.Get() {
							return a.th().DangerSoft
						}
						return s.Transparent
					}),
					s.BorderWidth(1),
					s.BorderColor(func() s.Color {
						if a.boostActive.Get() {
							return a.th().DangerBdr
						}
						return s.Transparent
					}),
					s.Hover(s.Background(s.Palette.SurfaceHover)),
					smoothHover(),
				)).OnClick(func() {
					next := !a.boostActive.Peek()
					a.boostActive.Set(next)
					go func() {
						msg := a.svc.SetFanBoost(next)
						a.postRefreshAndToast(msg)
					}()
				}).Children(func() {
					ui.Icon(IconBolt).Style(s.Of(s.Width(12), s.Height(12), s.TextColor(func() s.Color {
						if a.boostActive.Get() {
							return a.th().Danger
						}
						return a.th().TextMuted
					})))
					ui.Text(func() string {
						if a.boostActive.Get() {
							lbl := "强冷中"
							if capPct := a.boostMaxSpeed.Get(); capPct > 0 && capPct < 100 {
								lbl = fmt.Sprintf("强冷 %d%%", capPct)
							}
							if rem := a.boostRemainStr.Get(); rem != "" {
								return lbl + " " + rem
							}
							return lbl
						}
						return "强冷"
					}).Style(s.Of(s.FontSize(11.5), s.FontWeight(s.Medium), s.TextColor(func() s.Color {
						if a.boostActive.Get() {
							return a.th().Danger
						}
						return a.th().TextMuted
					})))
				})

				ui.Button("清理内存").Style(a.ghostBarBtnStyle(nil)).OnClick(func() {
					go func() {
						msg := a.svc.TrimMemory(true)
						a.postRefreshAndToast(msg)
					}()
				})

				ui.Button("交还 BIOS").Style(s.Of(
					s.Height(28), s.Padding(0, 10), s.Radius(6),
					s.FontSize(11.5), s.FontWeight(s.Medium),
					s.Cursor(s.CursorPointer),
					s.Background(s.Transparent),
					s.BorderWidth(0),
					s.TextColor(a.col(func(t Theme) s.Color { return t.TextMuted })),
					s.Hover(s.Background(s.Palette.SurfaceHover), s.TextColor(s.Palette.Danger)),
					smoothHover(),
				)).OnClick(func() {
					go func() {
						a.svc.ReleaseFans("顶栏释放风扇")
						a.postUI(func() {
							a.boostActive.Set(false)
							a.refreshSnapshot()
							a.toastMsg("已关闭强冷并释放风扇至 BIOS 自动曲线")
						})
					}()
				})
			})
		})

		// Body + Status wrapper gently dims when the window loses focus
		ui.Column().Style(s.Of(
			s.Grow(1), s.Width(s.Fill), s.MinHeight(0),
			s.Opacity(func() float32 {
				if a.windowActive.Get() {
					return 1.0
				}
				return 0.84
			}),
			ui.Animate(&ui.Transition{
				Animation: ui.Animation{Duration: 150 * time.Millisecond, Ease: ui.EaseOut},
				Opacity:   true,
			}),
		)).Children(func() {
			// Middle Body
			ui.Box().Style(s.Of(s.Grow(1), s.Width(s.Fill), s.MinHeight(0))).Children(func() {
				// Performance Monitor tab: Master-Detail split (left hardware rail + right open view)
				ui.Show(func() bool { return a.nav.Get() == pageIDDashboard }, func() {
					ui.Row().Style(s.Of(s.Width(s.Fill), s.Height(s.Fill))).Children(func() {
						// Left Hardware Monitor Rail
						ui.Column().Style(s.Of(
							s.Width(258),
							s.Height(s.Fill),
							s.Padding(10, 10),
							s.Gap(4),
							s.Shrink(0),
							s.Background(a.chromeBg),
							s.BorderWidth(0, 1, 0, 0),
							s.BorderColor(s.Palette.Border),
						)).Children(func() {
							a.railRow(perfSubOverview, "总览", a.railOvSub1, a.railOvSub2, a.cpuSpark, 100, func(t Theme) s.Color { return t.TabAccent })
							a.railRow(perfSubCPU, "CPU", a.railCpuSub1, a.railCpuSub2, a.cpuSpark, 100, func(t Theme) s.Color { return t.Accent })
							a.railRow(perfSubMemory, "内存", a.railMemSub1, a.railMemSub2, a.memSpark, 100, func(t Theme) s.Color { return t.ECore })
							a.railRow(perfSubGPU, "GPU 0", a.railGpuSub1, a.railGpuSub2, a.gpuSpark, 100, func(t Theme) s.Color { return t.GPU })
							a.railRow(perfSubFans, "双风扇", a.railFanSub1, a.railFanSub2, a.fanSpark, 100, func(t Theme) s.Color { return t.Success })

							ui.Spacer()

							// Minimal engine status footer (clickable -> Diagnostics)
							engCol := func() s.Color {
								if a.engineKey.Get() == controller.EnginePawnIO {
									return a.th().Success
								}
								return a.th().Warn
							}
							ui.Row().Style(s.Of(
								s.Width(s.Fill), s.Padding(8, 10), s.Radius(6),
								s.Align(s.Center), s.Gap(8), s.Cursor(s.CursorPointer),
								s.Hover(s.Background(s.Palette.SurfaceHover)),
								smoothHover(),
							)).OnClick(func() {
								a.nav.Set(pageIDDiag)
							}).Children(func() {
								ui.Box().Style(s.Of(s.Width(7), s.Height(7), s.Radius(4), s.Shrink(0), s.Background(engCol)))
								ui.Text(func() string {
									if a.svc.Simulate {
										return "模拟预览模式"
									}
									if a.engineKey.Get() == controller.EnginePawnIO {
										if ver := a.ecVersionStr.Get(); ver != "" {
											return "PawnIO EC · " + ver
										}
										return "PawnIO EC 已连接"
									}
									return "只读预演 · 点击启用"
								}).Style(s.Of(s.FontSize(11), s.SingleLine(true), s.TextColor(a.col(func(t Theme) s.Color { return t.TextMuted }))))
							})
						})

						// Right open detail workspace
						ui.ScrollView().Style(s.Of(s.Grow(1), s.Height(s.Fill))).Children(func() {
							ui.Column().Style(s.Of(s.Width(s.Fill), s.Padding(12, 24, 12, 24))).Children(a.renderPerfDetail)
						})
					})
				})

				// Secondary tabs: clean full-width scrollable workspace (great for 3-12 node curve editor!)
				ui.Show(func() bool { return a.nav.Get() != pageIDDashboard }, func() {
					ui.ScrollView().Style(s.Of(s.Width(s.Fill), s.Height(s.Fill))).Children(func() {
						ui.Column().Style(s.Of(s.Width(s.Fill), s.Padding(18, 24, 28, 24))).Children(a.renderSecondaryPage)
					})
				})
			})

			// Bottom status bar: THIS APP'S own runtime telemetry only (system stats live in Overview)
			ui.Row().Style(s.Of(
				s.Width(s.Fill),
				s.Height(30),
				s.Padding(0, 12),
				s.Align(s.Center),
				s.Gap(12),
				s.Shrink(0),
				s.Background(a.chromeBg),
				s.BorderWidth(1, 0, 0, 0),
				s.BorderColor(s.Palette.Border),
			)).Children(func() {
				ui.Text("神舟控制台 v2.3.1").Style(s.Of(s.FontSize(11), s.SingleLine(true), s.TextColor(a.col(func(t Theme) s.Color { return t.TextDim }))))

				// Clickable own-memory pill -> trim self memory immediately
				ui.Row().Style(s.Of(
					s.Height(21), s.Padding(0, 8), s.Radius(4), s.Gap(5), s.Align(s.Center),
					s.Cursor(s.CursorPointer),
					s.Background(a.col(func(t Theme) s.Color { return t.SurfaceSubtle })),
					s.Hover(s.Background(s.Palette.SurfaceHover)),
					smoothHover(),
				)).OnClick(func() {
					go func() {
						msg := a.svc.TrimMemory(false)
						a.postRefreshAndToast(msg)
					}()
				}).Children(func() {
					ui.Text("软件内存").Style(s.Of(s.FontSize(11), s.SingleLine(true), s.TextColor(a.col(func(t Theme) s.Color { return t.TextDim }))))
					ui.Text(a.selfMemValStr).Style(s.Of(s.FontSize(11), s.Font(MonoFont), s.SingleLine(true), s.TextColor(s.Palette.Text)))
				})

				ui.Text(a.appGoroutineStr).Style(s.Of(s.FontSize(11), s.SingleLine(true), s.TextColor(a.col(func(t Theme) s.Color { return t.TextMuted }))))

				ui.Row().Style(s.Of(s.Align(s.Center), s.Gap(5), s.Shrink(0))).Children(func() {
					ui.Box().Style(s.Of(s.Width(6), s.Height(6), s.Radius(3), s.Shrink(0), s.Background(func() s.Color {
						if a.watchdogOK.Get() {
							return a.th().Success
						}
						return a.th().Warn
					})))
					ui.Text(a.watchdogStatusStr).Style(s.Of(s.FontSize(11), s.SingleLine(true), s.TextColor(a.col(func(t Theme) s.Color { return t.TextMuted }))))
				})

				ui.Text(a.appUptimeStr).Style(s.Of(s.FontSize(11), s.SingleLine(true), s.TextColor(a.col(func(t Theme) s.Color { return t.TextMuted }))))

				ui.Show(func() bool { return a.engineKey.Get() == controller.EnginePawnIO }, func() {
					ui.Text(a.appWriteCountStr).Style(s.Of(s.FontSize(11), s.SingleLine(true), s.TextColor(a.col(func(t Theme) s.Color { return t.TextDim }))))
				})

				ui.Spacer()

				// Refresh cadence cycler pill
				ui.Row().Style(s.Of(
					s.Height(21), s.Padding(0, 8), s.Radius(4), s.Gap(5), s.Align(s.Center),
					s.Cursor(s.CursorPointer),
					s.Background(a.col(func(t Theme) s.Color { return t.SurfaceSubtle })),
					s.BorderWidth(1), s.BorderColor(s.Palette.Border),
					s.Hover(s.Background(s.Palette.SurfaceHover)),
					smoothHover(),
				)).OnClick(a.cycleRefreshInterval).Children(func() {
					ui.Box().Style(s.Of(s.Width(5), s.Height(5), s.Radius(3), s.Shrink(0), s.Background(func() s.Color {
						if a.paused.Get() {
							return a.th().Warn
						}
						return a.th().Accent
					})))
					ui.Text(a.refreshLabelStr).Style(s.Of(s.FontSize(11), s.SingleLine(true), s.TextColor(s.Palette.Text)))
				})

				// Minimal icon pause toggle
				ui.Row().Style(s.Of(
					s.Width(24), s.Height(21), s.Radius(4), s.Align(s.Center), s.Justify(s.Center),
					s.Cursor(s.CursorPointer),
					s.Background(func() s.Color {
						if a.paused.Get() {
							return a.th().WarnSoft
						}
						return a.th().SurfaceSubtle
					}),
					s.BorderWidth(1),
					s.BorderColor(func() s.Color {
						if a.paused.Get() {
							return a.th().WarnBdr
						}
						return a.th().Border
					}),
					s.Hover(s.Background(s.Palette.SurfaceHover)),
					smoothHover(),
				)).OnClick(func() {
					next := !a.paused.Peek()
					a.paused.Set(next)
					if !next {
						a.refreshSnapshot()
					}
				}).Children(func() {
					ui.Show(a.paused.Get, func() {
						ui.Icon(IconPlay).Style(s.Of(s.Width(10), s.Height(10), s.TextColor(a.col(func(t Theme) s.Color { return t.Warn }))))
					}, func() {
						ui.Icon(IconPause).Style(s.Of(s.Width(10), s.Height(10), s.TextColor(a.col(func(t Theme) s.Color { return t.TextMuted }))))
					})
				})

				// Crisp sky-blue Admin pill
				if admin.IsElevated() {
					ui.Row().Style(s.Of(
						s.Height(21), s.Padding(0, 8), s.Radius(4), s.Gap(4), s.Align(s.Center),
						s.Background(a.col(func(t Theme) s.Color { return t.TabAccentSoft })),
						s.BorderWidth(1), s.BorderColor(a.col(func(t Theme) s.Color { return t.TabAccentBdr })),
					)).Children(func() {
						ui.Icon(IconShield).Style(s.Of(s.Width(11), s.Height(11), s.TextColor(a.col(func(t Theme) s.Color { return t.TabAccent }))))
						ui.Text("管理员").Style(s.Of(s.FontSize(11), s.FontWeight(s.Medium), s.TextColor(a.col(func(t Theme) s.Color { return t.TabAccent }))))
					})
				} else {
					ui.Row().Style(s.Of(
						s.Height(21), s.Padding(0, 8), s.Radius(4), s.Gap(4), s.Align(s.Center),
						s.Cursor(s.CursorPointer),
						s.Background(a.col(func(t Theme) s.Color { return t.WarnSoft })),
						s.BorderWidth(1), s.BorderColor(a.col(func(t Theme) s.Color { return t.WarnBdr })),
						s.Hover(s.Background(s.Palette.SurfaceHover)),
						smoothHover(),
					)).OnClick(func() {
						go func() {
							if err := admin.RelaunchElevated([]string{"--wait-mutex"}); err != nil {
								a.toastMsg(err.Error())
								return
							}
							mygo.App.Quit()
						}()
					}).Children(func() {
						ui.Text("点击提权").Style(s.Of(s.FontSize(11), s.FontWeight(s.Medium), s.TextColor(a.col(func(t Theme) s.Color { return t.Warn }))))
					})
				}
			})
		})
	})
}

func (a *App) railRow(subID int, title string, sub1, sub2 *ui.Signal[string], spark *sparkStore, maxVal float64, colFn func(Theme) s.Color) {
	isAct := func() bool { return a.perfSubTab.Get() == subID }
	ui.Row().Style(s.Of(
		s.Width(s.Fill),
		s.Padding(9, 9, 9, 12),
		s.Radius(7),
		s.Align(s.Center),
		s.Gap(8),
		s.Cursor(s.CursorPointer),
		s.Background(func() s.Color {
			if isAct() {
				return a.th().SurfaceSubtle
			}
			return s.Transparent
		}),
		s.BorderWidth(1),
		s.BorderColor(func() s.Color {
			if isAct() {
				return a.th().Border
			}
			return s.Transparent
		}),
		s.Hover(s.Background(s.Palette.SurfaceHover)),
		smoothHover(),
	)).OnClick(func() {
		a.perfSubTab.Set(subID)
	}).Children(func() {
		ui.Show(isAct, func() {
			ui.Box().Style(s.Of(
				s.Position(s.Absolute),
				s.Left(0), s.Top(8), s.Bottom(8),
				s.Width(3), s.Radius(1.5),
				s.Background(func() s.Color {
					if a.windowActive.Get() {
						return colFn(a.th())
					}
					return a.th().InactiveAccent
				}),
				ui.Animate(&ui.Transition{Animation: ui.Snappy, Match: railActiveIndicator{}}),
			))
		})
		ui.Column().Style(s.Of(s.Grow(1), s.MinWidth(0), s.Gap(2))).Children(func() {
			ui.Text(title).Style(s.Of(
				s.FontSize(13), s.FontWeight(s.Semibold), s.SingleLine(true),
				s.TextColor(func() s.Color {
					if isAct() {
						return a.th().Text
					}
					return a.th().TextMuted
				}),
			))
			ui.Text(sub1).Style(s.Of(s.FontSize(11), s.SingleLine(true), s.TextColor(a.col(func(t Theme) s.Color { return t.TextDim }))))
			ui.Text(sub2).Style(s.Of(s.FontSize(11), s.Font(MonoFont), s.SingleLine(true), s.TextColor(func() s.Color {
				if isAct() {
					return a.th().Text
				}
				return a.th().TextMuted
			})))
		})
		renderMiniSparkline(a.th, spark, maxVal, colFn, 60, 32)
	})
}

func (a *App) ghostBarBtnStyle(active func() bool) s.Attr {
	return s.Of(
		s.Height(28), s.Padding(0, 10), s.Radius(6),
		s.FontSize(11.5), s.FontWeight(s.Medium),
		s.Cursor(s.CursorPointer),
		s.BorderWidth(0),
		s.Background(func() s.Color {
			if active != nil && active() {
				return a.th().SurfaceSubtle
			}
			return s.Transparent
		}),
		s.TextColor(func() s.Color {
			if active != nil && active() {
				return a.th().Text
			}
			return a.th().TextMuted
		}),
		s.Hover(s.Background(s.Palette.SurfaceHover), s.TextColor(s.Palette.Text)),
		smoothHover(),
	)
}

func (a *App) quickPanelView() {
	a.bindWindowTheme(ui.Current(), false)
	ui.Column().Style(s.Of(
		s.Width(s.Fill), s.Height(s.Fill),
		s.Padding(12), s.Gap(9),
		s.Radius(10),
		s.Background(a.col(func(t Theme) s.Color { return t.Surface })),
		s.BorderWidth(1), s.BorderColor(s.Palette.BorderStrong),
	)).Children(func() {
		ui.Row().Style(s.Of(s.Width(s.Fill), s.Align(s.Center))).Children(func() {
			ui.Text("神舟控制台").Style(s.Of(s.FontSize(13), s.FontWeight(s.Bold), s.TextColor(s.Palette.Text)))
			ui.Spacer()
			ui.Text(a.engineLabel).Style(s.Of(s.FontSize(11), s.FontWeight(s.Medium), s.TextColor(func() s.Color {
				if a.engineKey.Get() == controller.EnginePawnIO {
					return a.th().Success
				}
				return a.th().Warn
			})))
		})
		ui.Row().Style(s.Of(s.Width(s.Fill), s.Gap(8))).Children(func() {
			ui.Column().Style(s.Of(s.Grow(1), s.Padding(9), s.Radius(8), s.Gap(2), s.Background(a.col(func(t Theme) s.Color { return t.ChartBg })), s.BorderWidth(1), s.BorderColor(s.Palette.Border))).Children(func() {
				ui.Row().Style(s.Of(s.Width(s.Fill), s.Align(s.Center))).Children(func() {
					ui.Text("CPU").Style(s.Of(s.FontSize(11), s.TextColor(a.col(func(t Theme) s.Color { return t.TextDim }))))
					ui.Spacer()
					ui.Text(a.cpuPowerWStr).Style(s.Of(s.FontSize(11), s.Font(MonoFont), s.TextColor(a.col(func(t Theme) s.Color { return t.Accent }))))
				})
				ui.Text(a.cpuTempStr).Style(s.Of(s.FontSize(16), s.Font(MonoFont), s.FontWeight(s.Bold), s.TextColor(s.Palette.Text)))
				ui.Text(a.cpuSideFanStr).Style(s.Of(s.FontSize(11), s.Font(MonoFont), s.TextColor(s.Palette.TextMuted)))
			})
			ui.Column().Style(s.Of(s.Grow(1), s.Padding(9), s.Radius(8), s.Gap(2), s.Background(a.col(func(t Theme) s.Color { return t.ChartBg })), s.BorderWidth(1), s.BorderColor(s.Palette.Border))).Children(func() {
				ui.Row().Style(s.Of(s.Width(s.Fill), s.Align(s.Center))).Children(func() {
					ui.Text("GPU").Style(s.Of(s.FontSize(11), s.TextColor(a.col(func(t Theme) s.Color { return t.TextDim }))))
					ui.Spacer()
					ui.Text(a.gpuPowerWStr).Style(s.Of(s.FontSize(11), s.Font(MonoFont), s.TextColor(a.col(func(t Theme) s.Color { return t.GPU }))))
				})
				ui.Text(a.gpuTempStr).Style(s.Of(s.FontSize(16), s.Font(MonoFont), s.FontWeight(s.Bold), s.TextColor(s.Palette.Text)))
				ui.Text(a.gpuSideFanStr).Style(s.Of(s.FontSize(11), s.Font(MonoFont), s.TextColor(s.Palette.TextMuted)))
			})
		})
		ui.Row().Style(s.Of(s.Width(s.Fill), s.Gap(6))).Children(func() {
			for _, m := range []struct {
				id   int
				name string
			}{{0, "狂暴"}, {1, "游戏"}, {2, "办公"}} {
				mm := m
				ui.Button(mm.name).Style(s.Of(s.Grow(1), a.chipStyle(func() bool { return a.powerMode.Get() == mm.id }))).OnClick(func() {
					a.powerMode.Set(mm.id)
					id := mm.id
					go func() {
						msg := a.svc.SetPowerMode(id)
						a.postRefreshAndToast(msg)
					}()
				})
			}
		})
		a.fanBoostToggleBtn(true)
		ui.Row().Style(s.Of(s.Width(s.Fill), s.Gap(6))).Children(func() {
			ui.Button("清理内存").Style(s.Of(s.Grow(1), a.secondaryBtnStyle(), s.Height(30))).OnClick(func() {
				go func() {
					msg := a.svc.TrimMemory(true)
					a.postRefreshAndToast(msg)
				}()
			})
			ui.PrimaryButton("打开主控制台").Style(s.Of(s.Grow(1), s.Height(30))).OnClick(a.showMainWindow)
		})
	})
}

func (a *App) refreshHistory() {
	d := time.Duration(a.histMins.Peek()) * time.Minute
	a.history.Set(a.svc.Ctrl.HistorySince(d))
}

func (a *App) refreshSnapshot() {
	// Single-lock read so KPIs, left rail, and trend chart legend stay 100% synced.
	d := time.Duration(a.histMins.Peek()) * time.Minute
	lt, hist := a.svc.Ctrl.LatestAndHistory(d)
	a.history.Set(hist)

	snap := a.svc.Snapshot()
	sys := snap.Sys
	gpu := snap.GPU
	caps := snap.Caps
	hs := snap.HWStatus
	ds := snap.DisplayStatus
	cfg := a.svc.ConfigSnapshot()

	evs := make([]string, 0, len(snap.Events))
	for i := len(snap.Events) - 1; i >= 0 && len(evs) < 10; i-- {
		e := snap.Events[i]
		evs = append(evs, e.Timestamp+"  "+e.Summary+"  ("+e.RawHex+")")
	}

	// CPU
	if lt.CPU != nil {
		a.cpuTempNum.Set(fmt.Sprintf("%.0f", *lt.CPU))
		a.cpuTempStr.Set(fmt.Sprintf("%.0f°C", *lt.CPU))
		a.cpuTempRatio.Set(float32((*lt.CPU - 25) / 75.0))
	} else {
		a.cpuTempNum.Set("--")
		a.cpuTempStr.Set("--°C")
	}
	cpuWShort := "--"
	cpuWText := "-- W"
	if snap.HasCPUPowerW {
		cpuWShort = fmt.Sprintf("%.0f", snap.CPUPowerW)
		cpuWText = fmt.Sprintf("%.1f W", snap.CPUPowerW)
	}
	a.cpuPowerNum.Set(cpuWShort)
	a.cpuPowerWStr.Set(cpuWText)
	a.cpuUtilNum.Set(fmt.Sprintf("%.0f", sys.CPULoadPct))
	a.cpuUtilBadge.Set(fmt.Sprintf("负载 %.0f%%", sys.CPULoadPct))
	if sys.CPUFreqMHz > 0 {
		a.cpuSpeedNum.Set(fmt.Sprintf("%.2f", sys.CPUFreqMHz/1000.0))
		a.cpuFooterL.Set(fmt.Sprintf("%.2f GHz", sys.CPUFreqMHz/1000.0))
		a.railCpuSub2.Set(fmt.Sprintf("%.0f%%  %.2f GHz", sys.CPULoadPct, sys.CPUFreqMHz/1000.0))
	} else {
		a.cpuSpeedNum.Set("--")
		a.cpuFooterL.Set("-- GHz")
		a.railCpuSub2.Set(fmt.Sprintf("%.0f%%", sys.CPULoadPct))
	}
	if sys.CPUMaxMHz > 0 {
		a.cpuBaseMHzStr.Set(fmt.Sprintf("%.2f GHz", sys.CPUMaxMHz/1000.0))
	}
	if snap.CPUPowerStatus.Available {
		a.cpuFooterR.Set(fmt.Sprintf("PL %d/%dW", snap.CPUPowerStatus.MSRPL1W, snap.CPUPowerStatus.MSRPL2W))
		a.cpuMSRPLSpecStr.Set(fmt.Sprintf("%d / %d W", snap.CPUPowerStatus.MSRPL1W, snap.CPUPowerStatus.MSRPL2W))
		if snap.CPUPowerStatus.HasMCHBAR {
			a.cpuBIOSPLSpecStr.Set(fmt.Sprintf("%d / %d W", snap.CPUPowerStatus.BIOSPL1W, snap.CPUPowerStatus.BIOSPL2W))
		}
	} else {
		a.cpuFooterR.Set("PL --/--W")
	}
	if snap.HasCPUPowerW {
		a.cpuSideLine1.Set(fmt.Sprintf("%s · %.1fW", a.cpuTempStr.Peek(), snap.CPUPowerW))
		a.railCpuSub2.Set(fmt.Sprintf("%.0f%%  %.2f GHz  %.0fW", sys.CPULoadPct, sys.CPUFreqMHz/1000.0, snap.CPUPowerW))
	} else {
		a.cpuSideLine1.Set(fmt.Sprintf("%s · --W", a.cpuTempStr.Peek()))
	}
	a.cpuSpark.Push(sys.CPULoadPct)

	if sys.CPUModelName != "" {
		a.cpuModelStr.Set(sys.CPUModelName)
		a.railCpuSub1.Set(shortenCPUModel(sys.CPUModelName))
	}
	if sys.PCoreCount > 0 || sys.ECoreCount > 0 {
		if sys.HasHybridCores {
			a.cpuCoresSpecStr.Set(fmt.Sprintf("%d (%d 性能核 + %d 能效核)", sys.PCoreCount+sys.ECoreCount, sys.PCoreCount, sys.ECoreCount))
		} else {
			a.cpuCoresSpecStr.Set(fmt.Sprintf("%d", sys.PCoreCount))
		}
	}
	if len(sys.Cores) > 0 {
		a.cores.Push(sys.Cores)
		a.cpuThreadsSpec.Set(fmt.Sprintf("%d", len(sys.Cores)))
		a.coreSummaryStr.Set(fmt.Sprintf("%d 线程 · 平均 %.2f · 最高 %.2f GHz", len(sys.Cores), sys.CPUFreqMHz/1000.0, sys.CPUMaxCoreMHz/1000.0))
		if sys.CPUMinCoreMHz > 0 && sys.CPUMaxCoreMHz > 0 {
			a.cpuMinMaxMHzStr.Set(fmt.Sprintf("%.2f – %.2f GHz", sys.CPUMinCoreMHz/1000.0, sys.CPUMaxCoreMHz/1000.0))
		}
	}
	if sys.PCoreAvgMHz > 0 {
		a.pCoreFreqNum.Set(fmt.Sprintf("%.2f", sys.PCoreAvgMHz/1000.0))
		a.pCoreFreqStr.Set(fmt.Sprintf("%.2f GHz", sys.PCoreAvgMHz/1000.0))
	} else if sys.CPUFreqMHz > 0 {
		a.pCoreFreqNum.Set(fmt.Sprintf("%.2f", sys.CPUFreqMHz/1000.0))
		a.pCoreFreqStr.Set(fmt.Sprintf("%.2f GHz", sys.CPUFreqMHz/1000.0))
	}
	if sys.ECoreAvgMHz > 0 {
		a.eCoreFreqNum.Set(fmt.Sprintf("%.2f", sys.ECoreAvgMHz/1000.0))
		a.eCoreFreqStr.Set(fmt.Sprintf("%.2f GHz", sys.ECoreAvgMHz/1000.0))
	}

	// GPU
	if lt.GPU != nil {
		a.gpuTempNum.Set(fmt.Sprintf("%.0f", *lt.GPU))
		a.gpuTempStr.Set(fmt.Sprintf("%.0f°C", *lt.GPU))
		a.gpuTempRatio.Set(float32((*lt.GPU - 25) / 70.0))
	} else if gpu.Available && gpu.TempC > 0 {
		a.gpuTempNum.Set(fmt.Sprintf("%d", gpu.TempC))
		a.gpuTempStr.Set(fmt.Sprintf("%d°C", gpu.TempC))
		a.gpuTempRatio.Set(float32((float64(gpu.TempC) - 25) / 70.0))
	} else {
		a.gpuTempNum.Set("--")
		a.gpuTempStr.Set("--°C")
	}
	if gpu.Available {
		a.gpuModelStr.Set(gpu.Name)
		a.railGpuSub1.Set(shortenGPUModel(gpu.Name))
		a.gpuPowerNum.Set(fmt.Sprintf("%.1f", gpu.PowerW))
		a.gpuPowerWStr.Set(fmt.Sprintf("%.1f W", gpu.PowerW))
		a.gpuUtilNum.Set(fmt.Sprintf("%d", gpu.UtilGPU))
		a.gpuUtilBadge.Set(fmt.Sprintf("占用 %d%%", gpu.UtilGPU))
		a.gpuClkNum.Set(fmt.Sprintf("%d", gpu.ClockCore))
		a.gpuMemClkNum.Set(fmt.Sprintf("%d", gpu.ClockMem))
		a.gpuVRAMStr.Set(fmt.Sprintf("%.1f / %.1f GB", float64(gpu.MemUsedMB)/1024.0, float64(gpu.MemTotalMB)/1024.0))
		a.gpuFooterL.Set(fmt.Sprintf("%d MHz", gpu.ClockCore))
		a.gpuFooterR.Set(fmt.Sprintf("显存 %.1f/%.1fG", float64(gpu.MemUsedMB)/1024.0, float64(gpu.MemTotalMB)/1024.0))
		a.gpuSideLine1.Set(fmt.Sprintf("%s · %.1fW", a.gpuTempStr.Peek(), gpu.PowerW))
		a.railGpuSub2.Set(fmt.Sprintf("%d%%  %s  %.1fW", gpu.UtilGPU, a.gpuTempStr.Peek(), gpu.PowerW))
		a.gpuSpark.Push(float64(gpu.UtilGPU))
	} else {
		a.gpuPowerNum.Set("--")
		a.gpuPowerWStr.Set("-- W")
		a.gpuUtilNum.Set("--")
		a.gpuUtilBadge.Set("占用 --%")
		a.gpuFooterL.Set("-- MHz")
		a.gpuFooterR.Set("显存 --/--G")
		a.gpuSideLine1.Set(fmt.Sprintf("%s · --W", a.gpuTempStr.Peek()))
		a.railGpuSub2.Set("独显待读取")
	}

	if lt.TargetTemp != nil {
		a.liveTargetTemp.Set(*lt.TargetTemp)
		a.hasLiveTemp.Set(true)
	} else {
		a.hasLiveTemp.Set(false)
	}

	// Fans
	boostOn := snap.ManualBoost || lt.BoostActive
	if snap.FanMaxHW != nil {
		boostOn = *snap.FanMaxHW || snap.ManualBoost || lt.BoostActive
	}
	a.boostActive.Set(boostOn)
	if boostOn && !snap.BoostStartedAt.IsZero() {
		if lim := app.BoostAutoOffDuration(cfg.BoostAutoOff); lim > 0 {
			rem := lim - time.Since(snap.BoostStartedAt)
			if rem < 0 {
				rem = 0
			}
			sec := int(math.Ceil(rem.Seconds()))
			a.boostRemainStr.Set(fmt.Sprintf("%02d:%02d", sec/60, sec%60))
		} else {
			a.boostRemainStr.Set("")
		}
	} else {
		a.boostRemainStr.Set("")
	}
	fanTargetTxt := formatFanTargetShort(lt, boostOn, cfg.BoostMaxSpeed)
	a.boostMaxSpeed.Set(cfg.BoostMaxSpeed)
	a.diskLogMode.Set(cfg.DiskLogMode)
	a.globalFanBadge.Set(fanTargetTxt)
	switch cfg.ControlMode {
	case controller.ControlModeManual:
		a.fanModeShortStr.Set(fmt.Sprintf("手动 %d%%", cfg.ManualSpeed))
	case controller.ControlModeTarget:
		a.fanModeShortStr.Set(fmt.Sprintf("目标 %.0f°C", cfg.Target.Temp))
	default:
		a.fanModeShortStr.Set(fmt.Sprintf("曲线 (%d 节点)", len(cfg.Curve)))
	}

	var cPct, gPct int
	if lt.CPURPM != nil {
		cPct = calcFanPct(*lt.CPURPM, controller.Fan1MaxRPM)
		a.cpuFanNum.Set(fmt.Sprintf("%d", *lt.CPURPM))
		a.cpuFanPctNum.Set(fmt.Sprintf("%d", cPct))
		a.cpuFanPctStr.Set(fmt.Sprintf("%d%%", cPct))
		a.cpuRPMStr.Set(fmt.Sprintf("%d RPM", *lt.CPURPM))
		a.cpuSideFanStr.Set(fmt.Sprintf("%d%% · %d RPM", cPct, *lt.CPURPM))
		r := float32(*lt.CPURPM) / float32(controller.Fan1MaxRPM)
		if r > 1 {
			r = 1
		}
		a.fanRatio.Set(r)
		a.fanSpark.Push(float64(cPct))
	} else {
		a.cpuFanNum.Set("--")
		a.cpuFanPctNum.Set("--")
		a.cpuFanPctStr.Set("--%")
		a.cpuRPMStr.Set("-- RPM")
		a.cpuSideFanStr.Set("--% · -- RPM")
	}
	if lt.Duty1 != nil && !boostOn {
		a.cpuFanFooterL.Set(fmt.Sprintf("EC %d%% · %s", *lt.Duty1, fanTargetTxt))
	} else {
		a.cpuFanFooterL.Set(fanTargetTxt)
	}

	if lt.GPURPM != nil {
		gPct = calcFanPct(*lt.GPURPM, controller.Fan2MaxRPM)
		a.gpuFanNum.Set(fmt.Sprintf("%d", *lt.GPURPM))
		a.gpuFanPctNum.Set(fmt.Sprintf("%d", gPct))
		a.gpuFanPctStr.Set(fmt.Sprintf("%d%%", gPct))
		a.gpuRPMStr.Set(fmt.Sprintf("%d RPM", *lt.GPURPM))
		a.gpuSideFanStr.Set(fmt.Sprintf("%d%% · %d RPM", gPct, *lt.GPURPM))
		r := float32(*lt.GPURPM) / float32(controller.Fan2MaxRPM)
		if r > 1 {
			r = 1
		}
		a.gpuFanRatio.Set(r)
		a.fan2Spark.Push(float64(gPct))
	} else {
		a.gpuFanNum.Set("--")
		a.gpuFanPctNum.Set("--")
		a.gpuFanPctStr.Set("--%")
		a.gpuRPMStr.Set("-- RPM")
		a.gpuSideFanStr.Set("--% · -- RPM")
	}
	if lt.Duty2 != nil && !boostOn {
		a.gpuFanFooterL.Set(fmt.Sprintf("EC %d%% · %s", *lt.Duty2, fanTargetTxt))
	} else {
		a.gpuFanFooterL.Set(fanTargetTxt)
	}
	a.railFanSub1.Set(humanEngineName(lt.Engine))
	a.railFanSub2.Set(fmt.Sprintf("C %d%% · G %d%%", cPct, gPct))

	// Overview rail summary
	pmLabel := powerModeName(a.powerMode.Peek())
	a.railOvSub1.Set(pmLabel + " · " + fanTargetTxt)
	a.railOvSub2.Set(fmt.Sprintf("CPU %s · GPU %s", a.cpuTempStr.Peek(), a.gpuTempStr.Peek()))

	// Memory & Status Bar
	if sys.MemTotalGB > 0 {
		a.memStr.Set(fmt.Sprintf("%.1f / %.1f GB (%d%%)", sys.MemUsedGB, sys.MemTotalGB, sys.MemLoadPct))
		a.memTotalSpecStr.Set(fmt.Sprintf("%.0f GB 物理内存", math.Round(sys.MemTotalGB)))
		a.railMemSub1.Set(fmt.Sprintf("%.0f GB 物理内存", math.Round(sys.MemTotalGB)))
		a.railMemSub2.Set(fmt.Sprintf("%.1f / %.1f GB (%d%%)", sys.MemUsedGB, sys.MemTotalGB, sys.MemLoadPct))
		a.memUsedNum.Set(fmt.Sprintf("%.1f", sys.MemUsedGB))
		a.memAvailNum.Set(fmt.Sprintf("%.1f", sys.MemAvailGB))
		a.memPctNum.Set(fmt.Sprintf("%d", sys.MemLoadPct))
		a.memRatio.Set(float32(sys.MemUsedGB / sys.MemTotalGB))
		a.memCacheRatio.Set(float32(sys.SystemCacheGB / sys.MemTotalGB))
		a.memAvailStr.Set(fmt.Sprintf("%.1f GB", sys.MemAvailGB))
		a.memSpark.Push(float64(sys.MemLoadPct))
	}
	if sys.CommitLimitGB > 0 {
		a.memCommitNum.Set(fmt.Sprintf("%.1f", sys.CommitUsedGB))
		a.memCommitStr.Set(fmt.Sprintf("%.1f / %.1f GB (%d%%)", sys.CommitUsedGB, sys.CommitLimitGB, sys.CommitPct))
		a.memCommitRatio.Set(float32(sys.CommitUsedGB / sys.CommitLimitGB))
	}
	if sys.SystemCacheGB > 0 {
		a.memCacheNum.Set(fmt.Sprintf("%.2f", sys.SystemCacheGB))
		a.memCacheStr.Set(fmt.Sprintf("%.2f GB", sys.SystemCacheGB))
		a.statusCacheStr.Set(fmt.Sprintf("缓存 %.1f GB", sys.SystemCacheGB))
	}
	if sys.KernelPagedMB > 0 || sys.KernelNonpagedMB > 0 {
		a.memKernelStr.Set(fmt.Sprintf("分页 %.0f MB / 非分页 %.0f MB", sys.KernelPagedMB, sys.KernelNonpagedMB))
		a.kernelPagedOnlyStr.Set(fmt.Sprintf("%.0f", sys.KernelPagedMB))
		a.kernelNonPagedStr.Set(fmt.Sprintf("%.0f", sys.KernelNonpagedMB))
		a.statusPagedStr.Set(fmt.Sprintf("分页缓冲池 %.1f MB", sys.KernelPagedMB))
	}
	if sys.ProcessCount > 0 {
		a.procOnlyStr.Set(fmt.Sprintf("%d", sys.ProcessCount))
		a.threadOnlyStr.Set(formatComma(sys.ThreadCount))
		a.handleOnlyStr.Set(formatComma(sys.HandleCount))
		a.sysThreadHandleStr.Set(fmt.Sprintf("%s / %s", formatComma(sys.ThreadCount), formatComma(sys.HandleCount)))
		a.procThreadStr.Set(fmt.Sprintf("进程 %d · 线程 %s · 句柄 %s", sys.ProcessCount, formatComma(sys.ThreadCount), formatComma(sys.HandleCount)))
	}
	if sys.UptimeSec > 0 {
		a.uptimeStr.Set(formatUptime(sys.UptimeSec))
		a.uptimeClockStr.Set(formatUptimeClock(sys.UptimeSec))
	}
	a.panicSpecStr.Set(fmt.Sprintf("CPU %.0f°C / GPU %.0f°C", cfg.PanicCPUTemp, cfg.PanicGPUTemp))

	ac := "电池供电"
	if sys.ACOnline {
		ac = "电源已接入"
	}
	if sys.BatteryKnown {
		a.powerStr.Set(fmt.Sprintf("%s · %d%%", ac, sys.BatteryPct))
	} else {
		a.powerStr.Set(ac)
	}

	// Detailed adapter / battery supply telemetry (no-driver CallNtPowerInformation)
	if sys.ACOnline {
		if sys.BatteryDischarging && sys.BatteryRateW < -1.0 {
			a.powerSupplyWarn.Set(true)
			a.powerSupplyBadgeStr.Set("插电倒扣")
			a.powerSupplyDetailStr.Set(fmt.Sprintf("AC 在线 · 电池 %d%% · 倒扣 %.1f W", sys.BatteryPct, sys.BatteryRateW))
		} else if sys.BatteryCharging && sys.BatteryRateW > 0.1 {
			a.powerSupplyWarn.Set(false)
			a.powerSupplyBadgeStr.Set("AC 充电中")
			if sys.BatteryMaxWh > 0 {
				a.powerSupplyDetailStr.Set(fmt.Sprintf("AC 在线 · %d%% (%.1f/%.1f Wh) · 充电 +%.1f W", sys.BatteryPct, sys.BatteryRemainWh, sys.BatteryMaxWh, sys.BatteryRateW))
			} else {
				a.powerSupplyDetailStr.Set(fmt.Sprintf("AC 在线 · %d%% · 充电 +%.1f W", sys.BatteryPct, sys.BatteryRateW))
			}
		} else {
			a.powerSupplyWarn.Set(false)
			a.powerSupplyBadgeStr.Set("AC 直供")
			if sys.BatteryMaxWh > 0 {
				a.powerSupplyDetailStr.Set(fmt.Sprintf("AC 在线 · %d%% (%.1f/%.1f Wh) · 满电直供", sys.BatteryPct, sys.BatteryRemainWh, sys.BatteryMaxWh))
			} else if sys.BatteryKnown {
				a.powerSupplyDetailStr.Set(fmt.Sprintf("AC 在线 · %d%% · 满电直供", sys.BatteryPct))
			} else {
				a.powerSupplyDetailStr.Set("AC 在线 · 适配器直供")
			}
		}
	} else {
		a.powerSupplyWarn.Set(false)
		a.powerSupplyBadgeStr.Set("电池供电")
		detail := fmt.Sprintf("电池放电 · %d%%", sys.BatteryPct)
		if sys.BatteryMaxWh > 0 {
			detail += fmt.Sprintf(" (%.1f/%.1f Wh)", sys.BatteryRemainWh, sys.BatteryMaxWh)
		}
		if sys.BatteryRateW != 0 {
			detail += fmt.Sprintf(" · %+.1f W", sys.BatteryRateW)
		}
		if sys.BatteryEstMin > 0 {
			detail += fmt.Sprintf(" · 约 %d 分钟", sys.BatteryEstMin)
		}
		a.powerSupplyDetailStr.Set(detail)
	}

	if sys.CPUMhzLimit > 0 {
		if sys.CPUMaxMHz > 0 {
			if float64(sys.CPUMhzLimit) < sys.CPUMaxMHz*0.95 {
				a.cpuMhzLimitStr.Set(fmt.Sprintf("%d / %.0f MHz (受限)", sys.CPUMhzLimit, sys.CPUMaxMHz))
			} else {
				a.cpuMhzLimitStr.Set(fmt.Sprintf("%d / %.0f MHz (正常)", sys.CPUMhzLimit, sys.CPUMaxMHz))
			}
		} else {
			a.cpuMhzLimitStr.Set(fmt.Sprintf("%d MHz", sys.CPUMhzLimit))
		}
	} else {
		a.cpuMhzLimitStr.Set("--")
	}

	if snap.ECPowerBudgetL1 > 0 || snap.ECPowerBudgetL2 > 0 {
		a.ecPowerBudgetStr.Set(fmt.Sprintf("ECL1 %d W / ECL2 %d W", snap.ECPowerBudgetL1, snap.ECPowerBudgetL2))
	} else {
		a.ecPowerBudgetStr.Set("--")
	}

	// Real-time IntelMSR throttle status
	ts := snap.CPUThrottle
	a.throttleAvailable.Set(ts.Available)
	if ts.Available {
		a.throttleActive.Set(ts.AnyActive)
		a.throttleProchot.Set(ts.ProchotActive)
		a.throttleThermal.Set(ts.ThermalActive)
		a.throttlePower.Set(ts.PowerLimitActive)
		a.throttleCurrent.Set(ts.CurrentLimitActive)
		a.throttleCross.Set(ts.CrossDomainActive)
		a.throttleMCHBAR.Set(ts.MCHBARClamped)
		if ts.ActiveSummary != "" {
			a.throttleSummaryStr.Set(ts.ActiveSummary)
		} else if ts.AnyActive {
			a.throttleSummaryStr.Set("存在限频")
		} else {
			a.throttleSummaryStr.Set("无限频")
		}
		if ts.LoggedSummary != "" {
			a.throttleLoggedStr.Set(ts.LoggedSummary)
		} else {
			a.throttleLoggedStr.Set("无")
		}
		if ts.VcoreV > 0 && ts.RatioMHz > 0 {
			a.cpuVcoreStr.Set(fmt.Sprintf("%.3f V · %d MHz", ts.VcoreV, ts.RatioMHz))
		} else if ts.VcoreV > 0 {
			a.cpuVcoreStr.Set(fmt.Sprintf("%.3f V", ts.VcoreV))
		} else if ts.RatioMHz > 0 {
			a.cpuVcoreStr.Set(fmt.Sprintf("%d MHz", ts.RatioMHz))
		} else {
			a.cpuVcoreStr.Set("--")
		}
		if ts.TjMaxC > 0 {
			a.cpuTjMaxStr.Set(fmt.Sprintf("%d°C (TCC -%d → %d°C)", ts.TjMaxC, ts.TCCOffsetC, ts.EffectiveTCCMaxC))
		} else {
			a.cpuTjMaxStr.Set("--")
		}
		a.cpuMSRRaw1Str.Set(fmt.Sprintf("19C:%08X · 1B1:%08X", uint32(ts.Raw19C), uint32(ts.Raw1B1)))
		a.cpuMSRRaw2Str.Set(fmt.Sprintf("1A2:%08X · 198:%012X", uint32(ts.Raw1A2), ts.Raw198&0xFFFFFFFFFFFF))
	} else {
		a.throttleActive.Set(false)
		a.throttleProchot.Set(false)
		a.throttleThermal.Set(false)
		a.throttlePower.Set(false)
		a.throttleCurrent.Set(false)
		a.throttleCross.Set(false)
		a.throttleMCHBAR.Set(false)
		if snap.CPUPowerErr != "" {
			a.throttleSummaryStr.Set("需管理员 MSR")
		} else {
			a.throttleSummaryStr.Set("待读取")
		}
		a.throttleLoggedStr.Set("--")
		a.cpuVcoreStr.Set("--")
		a.cpuTjMaxStr.Set("--")
		a.cpuMSRRaw1Str.Set("--")
		a.cpuMSRRaw2Str.Set("--")
	}

	ek := strings.ToLower(lt.Engine)
	if ek == "" {
		ek = strings.ToLower(cfg.WriteEngine)
	}
	a.engineKey.Set(ek)
	a.engineLabel.Set(humanEngineName(ek))

	if caps.Valid {
		a.hasRGB.Set(caps.HasRGBKeyboard)
		if !caps.HasRGBKeyboard && a.nav.Get() == pageIDLighting {
			a.nav.Set(pageIDDashboard)
		}
		if snap.ECVersion != "" {
			a.ecVersionStr.Set(snap.ECVersion)
			a.capsSummary.Set(a.svc.Platform.ShortBadge() + " · " + snap.ECVersion)
		} else {
			a.capsSummary.Set(a.svc.Platform.ShortBadge())
		}
		a.capsRaw.Set(fmt.Sprintf("固件版本 0x%04X · model=%d · rgb=%t · new_pwr=%t · 3fan=%t", caps.RawVersion, caps.Model, caps.HasRGBKeyboard, caps.IsNewPowerMode, caps.Support3Fan))
	} else {
		if snap.ECVersion != "" {
			a.ecVersionStr.Set(snap.ECVersion)
			a.capsSummary.Set(a.svc.Platform.ShortBadge() + " · " + snap.ECVersion)
		} else {
			a.capsSummary.Set(a.svc.Platform.ShortBadge())
		}
	}

	if snap.CPUPowerStatus.Available {
		cp := snap.CPUPowerStatus
		lockNote := ""
		if cp.Locked {
			lockNote = " · BIOS已锁定"
		} else if cp.Overridden {
			lockNote = " · 已覆盖"
		}
		tauNote := ""
		if cp.MSRPL1TauSec >= 0.5 {
			tauNote = fmt.Sprintf(" · Tau %.0fs", cp.MSRPL1TauSec)
			a.cpuTauStr.Set(fmt.Sprintf("%.0f s", cp.MSRPL1TauSec))
		}
		if cp.HasMCHBAR {
			a.cpuPowerStr.Set(fmt.Sprintf("BIOS(MCHBAR) %d/%d W · 当前 MSR %d/%d W%s%s", cp.BIOSPL1W, cp.BIOSPL2W, cp.MSRPL1W, cp.MSRPL2W, tauNote, lockNote))
		} else {
			a.cpuPowerStr.Set(fmt.Sprintf("当前 MSR PL1/PL2: %d / %d W%s%s", cp.MSRPL1W, cp.MSRPL2W, tauNote, lockNote))
		}
		if !a.syncedCPUPower && cp.MSRPL1W >= 15 && cp.MSRPL2W >= 30 {
			a.syncedCPUPower = true
			a.cpuPL1Sig.Set(float64(cp.MSRPL1W))
			a.cpuPL2Sig.Set(float64(cp.MSRPL2W))
			if cp.MSRPL1TauSec >= 1.0 && cp.MSRPL1TauSec <= 56.0 {
				a.cpuTauSig.Set(math.Round(cp.MSRPL1TauSec))
			}
		}
	} else if snap.CPUPowerErr != "" {
		a.cpuPowerStr.Set("PawnIO CPU 功耗墙不可用（需管理员且已加载 IntelMSR.bin）")
	} else {
		a.cpuPowerStr.Set("切换至 PawnIO 写入引擎并提权后可读取/调节 PL1/PL2")
	}

	if hs.Valid {
		a.supportsHSR.Set(hs.SupportsHSR)
		a.touchpadOn.Set(hs.TouchpadEnabled)
	}
	if snap.WinKeyLocked != nil {
		a.winKeyLock.Set(*snap.WinKeyLocked)
	}

	if snap.PowerModeHW != nil && *snap.PowerModeHW <= 2 {
		pm := int(*snap.PowerModeHW)
		a.powerMode.Set(pm)
		a.powerModeBadge.Set(fmt.Sprintf("APMD=%d", pm))
	} else if a.svc.Simulate {
		a.powerModeBadge.Set("模拟模式")
	}

	a.powerPlans.Set(snap.PowerPlans)
	a.powerPlanLabel.Set(snap.ActivePlan)

	if !a.syncedPowerCtl && (snap.PowerState.MaxPct > 0 || snap.PowerState.MinPct >= 0 || snap.PowerState.BoostMode >= 0) {
		a.syncedPowerCtl = true
		if snap.PowerState.MaxPct > 0 {
			a.cpuMaxSig.Set(float64(snap.PowerState.MaxPct))
		}
		if snap.PowerState.MinPct >= 0 {
			a.cpuMinSig.Set(float64(snap.PowerState.MinPct))
		}
		if snap.PowerState.EPPPct >= 0 {
			a.eppSig.Set(float64(snap.PowerState.EPPPct))
		}
		if snap.PowerState.BoostMode >= 0 {
			a.boostMode.Set(snap.PowerState.BoostMode)
		}
		if snap.PowerState.ASPMMode >= 0 {
			a.aspmMode.Set(snap.PowerState.ASPMMode)
		}
	}

	if ds.Mode >= 1 && ds.Mode <= 3 {
		a.displayModeVal.Set(int(ds.Mode))
		a.hdmiPlugged.Set(ds.HDMIPlugged)
		hdmiNote := "未接 HDMI"
		if ds.HDMIPlugged {
			hdmiNote = "已接 HDMI"
		}
		switch ds.Mode {
		case gmwmi.DisplayHybrid:
			a.displayModeStr.Set("当前为混合输出 Hybrid · " + hdmiNote + "（切换需重启）")
			a.displayModeShortStr.Set("混合 Hybrid")
		case gmwmi.DisplayDiscrete:
			a.displayModeStr.Set("当前为独显直连 Discrete · " + hdmiNote + "（切换需重启）")
			a.displayModeShortStr.Set("独显直连")
		case gmwmi.DisplayUMA:
			a.displayModeStr.Set("当前为纯核显输出 UMA · " + hdmiNote + "（切换需重启）")
			a.displayModeShortStr.Set("纯核显 UMA")
		}
	} else if snap.DisplayMode != nil {
		a.displayModeVal.Set(int(*snap.DisplayMode))
		a.displayModeStr.Set(fmt.Sprintf("当前固件返回值: %d（切换需重启）", *snap.DisplayMode))
		a.displayModeShortStr.Set(fmt.Sprintf("模式 %d", *snap.DisplayMode))
	}

	if snap.HSRMode != nil && hs.Valid && hs.SupportsHSR {
		a.hsrModeVal.Set(int(*snap.HSRMode))
		if *snap.HSRMode == 0 {
			a.hsrModeStr.Set("当前已关闭 HSR 高刷扩展")
		} else {
			a.hsrModeStr.Set(fmt.Sprintf("当前已开启 HSR（状态值 %d）", *snap.HSRMode))
		}
	}

	st := strings.TrimSpace(snap.Camera.Status)
	if st == "" {
		st = "未知"
	}
	enabled := !strings.Contains(strings.ToLower(st), "disabled") && !strings.Contains(st, "禁用") && !strings.Contains(st, "已停用")
	a.cameraEnabled.Set(enabled)
	if snap.Camera.ID != "" {
		a.cameraStr.Set(st + " · " + snap.Camera.ID)
	} else {
		a.cameraStr.Set(st)
	}
	if snap.LEDHex != "" {
		a.ledStatus.Set("已读取固件状态: " + snap.LEDHex[:min(16, len(snap.LEDHex))] + "…")
	}
	if len(evs) > 0 {
		a.eventsText.Set(strings.Join(evs, "\n"))
	}
	if snap.LastWMISum != "" {
		a.wmiLastSum.Set(snap.LastWMISum)
	}
	if snap.LastWMIHex != "" {
		a.wmiLastHex.Set(snap.LastWMIHex)
	}
	if snap.HasECDump {
		var sb strings.Builder
		sb.WriteString("      00 01 02 03 04 05 06 07 08 09 0A 0B 0C 0D 0E 0F\n")
		for row := 0; row < 16; row++ {
			fmt.Fprintf(&sb, "0x%02X: ", row*16)
			for col := 0; col < 16; col++ {
				i := row*16 + col
				if snap.HasPrevDump && snap.ECDump[i] != snap.PrevECDump[i] {
					fmt.Fprintf(&sb, "%02X*", snap.ECDump[i])
				} else {
					fmt.Fprintf(&sb, "%02X ", snap.ECDump[i])
				}
			}
			sb.WriteByte('\n')
		}
		a.ecDumpText.Set(sb.String())
		dec := app.DecodeECSnapshot(snap.ECDump)
		a.ecDecoded.Set(dec)
		a.ecDiagHasData.Set(true)
		a.ecDiagSummary.Set(fmt.Sprintf("EC %s · CPU %d°C · 主板 %d°C · ECL %d/%dW · 电池 %d%% (%s)",
			dec.ECVersion, dec.CPUTempC, dec.TRTMTempC, dec.ECL1W, dec.ECL2W, dec.BatteryPct, dec.BatteryModel))
	}
	if snap.LastHealthCheck != "" {
		a.healthSummary.Set(snap.LastHealthCheck)
	}
	if len(snap.HealthChecks) > 0 {
		a.healthChecks.Set(snap.HealthChecks)
	}
	logLimit := 8
	if a.logExpanded.Peek() {
		logLimit = 30
	}
	lines := a.svc.Logger.RecentLines(logLimit)
	if len(lines) > 0 {
		a.logText.Set(strings.Join(lines, "\n"))
	}
	if snap.GPUCaps.Available {
		a.gpuCapsStr.Set(fmt.Sprintf("%s · 默认 %.0fW · 范围 %.0f–%.0fW · %s", snap.GPUCaps.Name, snap.GPUCaps.DefaultW, snap.GPUCaps.MinW, snap.GPUCaps.MaxW, snap.GPUCaps.PState))
		a.gpuPLRange.Set(fmt.Sprintf("%.0f – %.0f W (默认 %.0f W)", snap.GPUCaps.MinW, snap.GPUCaps.MaxW, snap.GPUCaps.DefaultW))
	} else {
		a.gpuCapsStr.Set("nvidia-smi 不可用（请确认 NVIDIA 驱动已安装）")
	}
	a.selfMemStr.Set(fmt.Sprintf("自身内存: %.1f MB", snap.SelfMemMB))
	a.selfMemValStr.Set(fmt.Sprintf("%.1f MB", snap.SelfMemMB))
	if !snap.StartedAt.IsZero() {
		a.appUptimeStr.Set("已守护 " + formatUptimeClock(uint64(time.Since(snap.StartedAt).Seconds())))
	}
	a.oemTaskExists.Set(snap.OEMTaskExists)
	a.oemTaskEnabled.Set(snap.OEMTaskEnabled)
	a.bootEnabled.Set(snap.BootOn)
	if snap.AppGoroutines > 0 {
		a.appGoroutineStr.Set(fmt.Sprintf("协程 %d", snap.AppGoroutines))
	}
	a.appWriteCountStr.Set(fmt.Sprintf("已提交 %d 次", lt.WriteCount))
	switch {
	case snap.WatchdogActive:
		a.watchdogOK.Set(true)
		a.watchdogStatusStr.Set("看门狗正常")
	case strings.EqualFold(ek, controller.EnginePawnIO):
		a.watchdogOK.Set(false)
		a.watchdogStatusStr.Set("看门狗待命")
	default:
		a.watchdogOK.Set(false)
		a.watchdogStatusStr.Set("只读预演")
	}
	if snap.LastAlert != "" && snap.LastAlert != a.lastAlertSeen {
		a.lastAlertSeen = snap.LastAlert
		a.toastMsg(snap.LastAlert)
	}
}

func (a *App) setupHUD() {
	a.hudWin = mygo.NewWindow(mygo.WindowOptions{
		Title:             "Shenzhou HUD",
		Width:             432,
		Height:            64,
		Hidden:            true,
		Frameless:         true,
		DisableResize:     true,
		DisableMinimize:   true,
		DisableMaximize:   true,
		DisableFullScreen: true,
		AlwaysOnTop:       true,
		SkipTaskbar:       true,
		Content:           ui.View(a.hudView),
	})
	a.hudWin.OnClose(func(e *mygo.CloseEvent) {
		if !e.Quitting {
			e.PreventDefault()
			a.hudVisible.Set(false)
			a.hudWin.Hide()
			a.syncUIActiveState()
			a.scheduleHideTrim(2 * time.Second)
		}
	})
}

func (a *App) toggleHUD() {
	if a.hudWin == nil {
		return
	}
	show := !a.hudWin.IsVisible()
	a.hudVisible.Set(show)
	if show {
		a.hudWin.Show()
		a.syncUIActiveState()
		a.refreshSnapshot()
	} else {
		a.hudWin.Hide()
		a.syncUIActiveState()
		a.scheduleHideTrim(2 * time.Second)
	}
}

func (a *App) hudView() {
	a.bindWindowTheme(ui.Current(), false)
	ui.Row().DragWindow().Style(s.Of(
		s.Width(s.Fill), s.Height(s.Fill),
		s.Padding(8, 14), s.Gap(14), s.Align(s.Center),
		s.Radius(10),
		s.Background(s.RGBA(22, 24, 30, 0.96)),
		s.BorderWidth(1), s.BorderColor(s.RGBA(255, 255, 255, 0.14)),
	)).Children(func() {
		ui.Column().Style(s.Gap(1)).Children(func() {
			ui.Text("CPU").Style(s.Of(s.FontSize(10.5), s.TextColor(s.RGB(154, 163, 178))))
			ui.Text(a.cpuSideLine1).Style(s.Of(s.FontSize(12), s.Font(MonoFont), s.FontWeight(s.Bold), s.TextColor(s.RGB(56, 189, 248))))
		})
		ui.Column().Style(s.Gap(1)).Children(func() {
			ui.Text("GPU").Style(s.Of(s.FontSize(10.5), s.TextColor(s.RGB(154, 163, 178))))
			ui.Text(a.gpuSideLine1).Style(s.Of(s.FontSize(12), s.Font(MonoFont), s.FontWeight(s.Bold), s.TextColor(s.RGB(251, 113, 133))))
		})
		ui.Column().Style(s.Gap(1)).Children(func() {
			ui.Text("风扇").Style(s.Of(s.FontSize(10.5), s.TextColor(s.RGB(154, 163, 178))))
			ui.Text(a.cpuSideFanStr).Style(s.Of(s.FontSize(11.5), s.Font(MonoFont), s.FontWeight(s.Bold), s.TextColor(s.RGB(52, 211, 153))))
		})
		ui.Spacer()
		ui.Button("×").Style(s.Of(
			s.Width(24), s.Height(24), s.Padding(0), s.Radius(6),
			s.FontSize(13), s.Background(s.Transparent), s.BorderWidth(0),
			s.TextColor(s.RGB(154, 163, 178)),
			s.Hover(s.Background(s.RGBA(255, 255, 255, 0.10)), s.TextColor(s.RGB(244, 246, 250))),
		)).OnClick(a.toggleHUD)
	})
}
