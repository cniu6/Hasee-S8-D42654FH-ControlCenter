//go:build windows

package sysinfo

import (
	"encoding/binary"
	"math"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows/registry"
)

// CoreStat holds per-logical-CPU real-time frequency, load, and hybrid core type.
type CoreStat struct {
	Index   int     `json:"index"`
	FreqMHz float64 `json:"freq_mhz"`
	LoadPct float64 `json:"load_pct"`
	IsECore bool    `json:"is_e_core"`
}

// Stats holds pure user-mode OS telemetry (replaces ControlCenter64.sys + ControlCenterC64.dll).
type Stats struct {
	CPULoadPct       float64    `json:"cpu_load_pct"`
	CPUFreqMHz       float64    `json:"cpu_freq_mhz"`
	CPUMaxMHz        float64    `json:"cpu_max_mhz"`
	CPUMaxCoreMHz    float64    `json:"cpu_max_core_mhz"`
	CPUMinCoreMHz    float64    `json:"cpu_min_core_mhz"`
	CPUModelName     string     `json:"cpu_model_name"`
	HasHybridCores   bool       `json:"has_hybrid_cores"`
	PCoreCount       int        `json:"p_core_count"`
	ECoreCount       int        `json:"e_core_count"`
	PCoreAvgMHz      float64    `json:"p_core_avg_mhz"`
	ECoreAvgMHz      float64    `json:"e_core_avg_mhz"`
	Cores            []CoreStat `json:"cores,omitempty"`
	MemUsedGB        float64    `json:"mem_used_gb"`
	MemTotalGB       float64    `json:"mem_total_gb"`
	MemAvailGB       float64    `json:"mem_avail_gb"`
	MemLoadPct       uint32     `json:"mem_load_pct"`
	CommitUsedGB     float64    `json:"commit_used_gb"`
	CommitLimitGB    float64    `json:"commit_limit_gb"`
	CommitPct        uint32     `json:"commit_pct"`
	SystemCacheGB    float64    `json:"system_cache_gb"`
	KernelPagedMB    float64    `json:"kernel_paged_mb"`
	KernelNonpagedMB float64    `json:"kernel_nonpaged_mb"`
	ProcessCount     uint32     `json:"process_count"`
	ThreadCount      uint32     `json:"thread_count"`
	HandleCount      uint32     `json:"handle_count"`
	UptimeSec        uint64     `json:"uptime_sec"`
	ACOnline           bool    `json:"ac_online"`
	BatteryPct         int     `json:"battery_pct"`
	BatteryKnown       bool    `json:"battery_known"`
	CPUMhzLimit        uint32  `json:"cpu_mhz_limit"`
	BatteryPresent     bool    `json:"battery_present"`
	BatteryCharging    bool    `json:"battery_charging"`
	BatteryDischarging bool    `json:"battery_discharging"`
	BatteryMaxWh       float64 `json:"battery_max_wh"`
	BatteryRemainWh    float64 `json:"battery_remain_wh"`
	BatteryRateW       float64 `json:"battery_rate_w"`
	BatteryEstMin      int     `json:"battery_est_min"`
}

type fileTime struct{ Low, High uint32 }

func (f fileTime) uint64() uint64 { return uint64(f.High)<<32 | uint64(f.Low) }

type memoryStatusEx struct {
	Length               uint32
	MemoryLoad           uint32
	TotalPhys            uint64
	AvailPhys            uint64
	TotalPageFile        uint64
	AvailPageFile        uint64
	TotalVirtual         uint64
	AvailVirtual         uint64
	AvailExtendedVirtual uint64
}

type systemPowerStatus struct {
	ACLineStatus        byte
	BatteryFlag         byte
	BatteryLifePercent  byte
	SystemStatusFlag    byte
	BatteryLifeTime     uint32
	BatteryFullLifeTime uint32
}

// systemBatteryState mirrors Windows SYSTEM_BATTERY_STATE (32 bytes).
type systemBatteryState struct {
	AcOnLine          byte
	BatteryPresent    byte
	Charging          byte
	Discharging       byte
	Spare1            [3]byte
	Tag               byte
	MaxCapacity       uint32
	RemainingCapacity uint32
	Rate              int32
	EstimatedTime     uint32
	DefaultAlert1     uint32
	DefaultAlert2     uint32
}

type processorPowerInformation struct {
	Number           uint32
	MaxMhz           uint32
	CurrentMhz       uint32
	MhzLimit         uint32
	MaxIdleState     uint32
	CurrentIdleState uint32
}

// performanceInformation mirrors Windows amd64 PERFORMANCE_INFORMATION (104 bytes).
type performanceInformation struct {
	Cb                uint32
	CommitTotal       uintptr
	CommitLimit       uintptr
	CommitPeak        uintptr
	PhysicalTotal     uintptr
	PhysicalAvailable uintptr
	SystemCache       uintptr
	KernelTotal       uintptr
	KernelPaged       uintptr
	KernelNonpaged    uintptr
	PageSize          uintptr
	HandleCount       uint32
	ProcessCount      uint32
	ThreadCount       uint32
}

const (
	pdhFmtDouble uint32 = 0x00000200
	maxPDHCores         = 64
)

type pdhFmtCounterValue struct {
	CStatus     uint32
	DoubleValue float64 // Go inserts 4-byte padding on amd64 to match C PDH_FMT_COUNTERVALUE (16 bytes)
}

var (
	kernel32                      = syscall.NewLazyDLL("kernel32.dll")
	powrprof                      = syscall.NewLazyDLL("powrprof.dll")
	pdh                           = syscall.NewLazyDLL("pdh.dll")
	psapi                         = syscall.NewLazyDLL("psapi.dll")
	procGetSystemTimes            = kernel32.NewProc("GetSystemTimes")
	procGlobalMemoryStatusEx      = kernel32.NewProc("GlobalMemoryStatusEx")
	procGetSystemPowerStatus      = kernel32.NewProc("GetSystemPowerStatus")
	procGetLogicalProcessorInfoEx = kernel32.NewProc("GetLogicalProcessorInformationEx")
	procGetTickCount64            = kernel32.NewProc("GetTickCount64")
	procCallNtPowerInfo           = powrprof.NewProc("CallNtPowerInformation")
	procGetPerformanceInfo        = psapi.NewProc("GetPerformanceInfo")
	procPdhOpenQueryW             = pdh.NewProc("PdhOpenQueryW")
	procPdhAddEnglishCounterW     = pdh.NewProc("PdhAddEnglishCounterW")
	procPdhCollectQueryData       = pdh.NewProc("PdhCollectQueryData")
	procPdhGetFormattedCounterVal = pdh.NewProc("PdhGetFormattedCounterValue")
	procPdhCloseQuery             = pdh.NewProc("PdhCloseQuery")
)

type coreCounter struct {
	index        int
	freqCounter  uintptr
	freqIsActual bool
	loadCounter  uintptr
}

type Reader struct {
	mu             sync.Mutex
	prevIdle       uint64
	prevKern       uint64
	prevUser       uint64
	hasPrev        bool
	pdhQuery       uintptr
	pdhCounter     uintptr
	pdhOK          bool
	coreCounters   []coreCounter
	cpuModelName   string
	isECoreMap     map[int]bool
	hasHybridCores bool
	pCoreCount     int
	eCoreCount     int
}

func readCPUModelName() string {
	k, err := registry.OpenKey(registry.LOCAL_MACHINE, `HARDWARE\DESCRIPTION\System\CentralProcessor\0`, registry.QUERY_VALUE)
	if err != nil {
		return ""
	}
	defer k.Close()
	name, _, err := k.GetStringValue("ProcessorNameString")
	if err != nil {
		return ""
	}
	return strings.Join(strings.Fields(name), " ")
}

func detectCoreTopology() (isECore map[int]bool, hasHybrid bool, pCount, eCount int) {
	var bufLen uint32
	_, _, _ = procGetLogicalProcessorInfoEx.Call(0, 0, uintptr(unsafe.Pointer(&bufLen)))
	if bufLen == 0 {
		return nil, false, 0, 0
	}
	buf := make([]byte, bufLen)
	ok, _, _ := procGetLogicalProcessorInfoEx.Call(0, uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&bufLen)))
	if ok == 0 || bufLen == 0 {
		return nil, false, 0, 0
	}
	raw := buf[:bufLen]
	type coreRec struct {
		eff  byte
		mask uint64
	}
	var recs []coreRec
	effCounts := make(map[byte]int)
	var minEff byte = 255
	off := 0
	for off+8 <= len(raw) {
		rel := binary.LittleEndian.Uint32(raw[off : off+4])
		size := int(binary.LittleEndian.Uint32(raw[off+4 : off+8]))
		if size <= 0 || off+size > len(raw) {
			break
		}
		if rel == 0 && size >= 40 && off+40 <= len(raw) {
			eff := raw[off+9]
			mask := binary.LittleEndian.Uint64(raw[off+32 : off+40])
			recs = append(recs, coreRec{eff: eff, mask: mask})
			effCounts[eff]++
			if eff < minEff {
				minEff = eff
			}
		}
		off += size
	}
	if len(recs) == 0 {
		return nil, false, 0, 0
	}
	isECore = make(map[int]bool)
	if len(effCounts) > 1 {
		hasHybrid = true
		for _, rec := range recs {
			if rec.eff == minEff {
				eCount++
				for i := 0; i < 64; i++ {
					if (rec.mask>>i)&1 != 0 {
						isECore[i] = true
					}
				}
			} else {
				pCount++
			}
		}
	} else {
		pCount = len(recs)
	}
	return isECore, hasHybrid, pCount, eCount
}

func addPDHCounter(q uintptr, path string) uintptr {
	p, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return 0
	}
	var c uintptr
	if ret, _, _ := procPdhAddEnglishCounterW.Call(q, uintptr(unsafe.Pointer(p)), 0, uintptr(unsafe.Pointer(&c))); ret == 0 && c != 0 {
		return c
	}
	return 0
}

func New() *Reader {
	r := &Reader{
		cpuModelName: readCPUModelName(),
	}
	r.isECoreMap, r.hasHybridCores, r.pCoreCount, r.eCoreCount = detectCoreTopology()
	var q uintptr
	if ret, _, _ := procPdhOpenQueryW.Call(0, 0, uintptr(unsafe.Pointer(&q))); ret == 0 && q != 0 {
		totalCnt := addPDHCounter(q, `\Processor Information(_Total)\% Processor Performance`)
		if totalCnt != 0 {
			r.pdhCounter = totalCnt
		}

		numCPU := runtime.NumCPU()
		if numCPU > maxPDHCores {
			numCPU = maxPDHCores
		}
		for i := 0; i < numCPU; i++ {
			cc := coreCounter{index: i}
			if c := addPDHCounter(q, `\Processor Information(0,`+itoa(i)+`)\Actual Frequency`); c != 0 {
				cc.freqCounter = c
				cc.freqIsActual = true
			} else if c := addPDHCounter(q, `\Processor Information(0,`+itoa(i)+`)\% Processor Performance`); c != 0 {
				cc.freqCounter = c
				cc.freqIsActual = false
			}
			cc.loadCounter = addPDHCounter(q, `\Processor Information(0,`+itoa(i)+`)\% Processor Utility`)
			if cc.freqCounter != 0 || cc.loadCounter != 0 {
				r.coreCounters = append(r.coreCounters, cc)
			}
		}

		if r.pdhCounter != 0 || len(r.coreCounters) > 0 {
			r.pdhQuery = q
			r.pdhOK = true
			// Initial warm-up sample so the next Read() produces valid deltas.
			_, _, _ = procPdhCollectQueryData.Call(q)
		} else {
			_, _, _ = procPdhCloseQuery.Call(q)
		}
	}
	return r
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var buf [12]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	return string(buf[i:])
}

func (r *Reader) Close() {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.pdhQuery != 0 {
		_, _, _ = procPdhCloseQuery.Call(r.pdhQuery)
		r.pdhQuery = 0
		r.pdhCounter = 0
		r.coreCounters = nil
		r.pdhOK = false
	}
}

func readPDHDouble(counter uintptr) (float64, bool) {
	if counter == 0 {
		return 0, false
	}
	var val pdhFmtCounterValue
	if ret, _, _ := procPdhGetFormattedCounterVal.Call(counter, uintptr(pdhFmtDouble), 0, uintptr(unsafe.Pointer(&val))); ret == 0 && (val.CStatus == 0 || val.CStatus == 1) && !math.IsNaN(val.DoubleValue) && !math.IsInf(val.DoubleValue, 0) {
		return val.DoubleValue, true
	}
	return 0, false
}

func clampFreqMHz(f float64) float64 {
	if f < 400 {
		return 400
	}
	if f > 6500 {
		return 6500
	}
	return f
}

func (r *Reader) Read() Stats {
	r.mu.Lock()
	defer r.mu.Unlock()
	s := Stats{
		CPUModelName:   r.cpuModelName,
		HasHybridCores: r.hasHybridCores,
		PCoreCount:     r.pCoreCount,
		ECoreCount:     r.eCoreCount,
	}

	// CPU load via GetSystemTimes delta
	var idle, kern, user fileTime
	if ok, _, _ := procGetSystemTimes.Call(uintptr(unsafe.Pointer(&idle)), uintptr(unsafe.Pointer(&kern)), uintptr(unsafe.Pointer(&user))); ok != 0 {
		id, ke, us := idle.uint64(), kern.uint64(), user.uint64()
		if r.hasPrev {
			dIdle := float64(id - r.prevIdle)
			dSys := float64((ke - r.prevKern) + (us - r.prevUser))
			if dSys > 0 {
				s.CPULoadPct = math.Max(0, math.Min(100, (1.0-dIdle/dSys)*100.0))
			}
		}
		r.prevIdle, r.prevKern, r.prevUser, r.hasPrev = id, ke, us, true
	}

	// CPU base/fallback MHz via CallNtPowerInformation(ProcessorInformation=11) — pure user-mode!
	numCPU := runtime.NumCPU()
	var baseMHz []float64
	var curMHz []float64
	if numCPU > 0 {
		buf := make([]processorPowerInformation, numCPU)
		sz := uintptr(numCPU) * unsafe.Sizeof(buf[0])
		if st, _, _ := procCallNtPowerInfo.Call(11, 0, 0, uintptr(unsafe.Pointer(&buf[0])), sz); st == 0 {
			var sum, maxM, limM uint32
			baseMHz = make([]float64, numCPU)
			curMHz = make([]float64, numCPU)
			for i, p := range buf {
				sum += p.CurrentMhz
				curMHz[i] = float64(p.CurrentMhz)
				baseMHz[i] = float64(p.MaxMhz)
				if p.MaxMhz > maxM {
					maxM = p.MaxMhz
				}
				if p.MhzLimit > 0 && (limM == 0 || p.MhzLimit < limM) {
					limM = p.MhzLimit
				}
			}
			s.CPUFreqMHz = float64(sum) / float64(numCPU)
			s.CPUMaxMHz = float64(maxM)
			s.CPUMhzLimit = limM
		}
	}

	// Real-time turbo clock + per-core frequencies & utility load via single atomic PDH collect
	if r.pdhOK {
		if ret, _, _ := procPdhCollectQueryData.Call(r.pdhQuery); ret == 0 {
			if s.CPUMaxMHz > 0 {
				if v, ok := readPDHDouble(r.pdhCounter); ok && v > 1.0 {
					s.CPUFreqMHz = clampFreqMHz(s.CPUMaxMHz * (v / 100.0))
				}
			}

			if len(r.coreCounters) > 0 {
				cores := make([]CoreStat, 0, len(r.coreCounters))
				var sumFreq, pSum, eSum float64
				var countFreq, pCnt, eCnt int
				for _, cc := range r.coreCounters {
					cs := CoreStat{
						Index:   cc.index,
						IsECore: r.isECoreMap[cc.index],
					}
					if v, ok := readPDHDouble(cc.freqCounter); ok && v > 1.0 {
						if cc.freqIsActual {
							cs.FreqMHz = clampFreqMHz(v)
						} else {
							nominal := s.CPUMaxMHz
							if cc.index < len(baseMHz) && baseMHz[cc.index] > 0 {
								nominal = baseMHz[cc.index]
							}
							if nominal > 0 {
								cs.FreqMHz = clampFreqMHz(nominal * (v / 100.0))
							}
						}
					} else if cc.index < len(curMHz) && curMHz[cc.index] > 0 {
						cs.FreqMHz = curMHz[cc.index]
					}
					if v, ok := readPDHDouble(cc.loadCounter); ok {
						cs.LoadPct = math.Max(0, math.Min(100, v))
					}
					if cs.FreqMHz > 0 {
						sumFreq += cs.FreqMHz
						countFreq++
						if cs.IsECore {
							eSum += cs.FreqMHz
							eCnt++
						} else {
							pSum += cs.FreqMHz
							pCnt++
						}
						if cs.FreqMHz > s.CPUMaxCoreMHz {
							s.CPUMaxCoreMHz = cs.FreqMHz
						}
						if s.CPUMinCoreMHz == 0 || cs.FreqMHz < s.CPUMinCoreMHz {
							s.CPUMinCoreMHz = cs.FreqMHz
						}
					}
					cores = append(cores, cs)
				}
				s.Cores = cores
				if countFreq > 0 {
					s.CPUFreqMHz = sumFreq / float64(countFreq)
				}
				if pCnt > 0 {
					s.PCoreAvgMHz = pSum / float64(pCnt)
				}
				if eCnt > 0 {
					s.ECoreAvgMHz = eSum / float64(eCnt)
				}
			}
		}
	}

	// Memory (GlobalMemoryStatusEx + GetPerformanceInfo)
	const gb = 1024.0 * 1024.0 * 1024.0
	const mb = 1024.0 * 1024.0
	var ms memoryStatusEx
	ms.Length = uint32(unsafe.Sizeof(ms))
	if ok, _, _ := procGlobalMemoryStatusEx.Call(uintptr(unsafe.Pointer(&ms))); ok != 0 {
		s.MemLoadPct = ms.MemoryLoad
		s.MemTotalGB = float64(ms.TotalPhys) / gb
		s.MemAvailGB = float64(ms.AvailPhys) / gb
		s.MemUsedGB = float64(ms.TotalPhys-ms.AvailPhys) / gb
		if ms.TotalPageFile > 0 && ms.TotalPageFile >= ms.AvailPageFile {
			used := ms.TotalPageFile - ms.AvailPageFile
			s.CommitUsedGB = float64(used) / gb
			s.CommitLimitGB = float64(ms.TotalPageFile) / gb
			s.CommitPct = uint32((float64(used) / float64(ms.TotalPageFile)) * 100.0)
		}
	}
	var pi performanceInformation
	pi.Cb = uint32(unsafe.Sizeof(pi))
	if ok, _, _ := procGetPerformanceInfo.Call(uintptr(unsafe.Pointer(&pi)), uintptr(pi.Cb)); ok != 0 && pi.PageSize > 0 {
		ps := float64(pi.PageSize)
		if pi.CommitLimit > 0 {
			s.CommitUsedGB = float64(pi.CommitTotal) * ps / gb
			s.CommitLimitGB = float64(pi.CommitLimit) * ps / gb
			s.CommitPct = uint32(math.Min(100, (float64(pi.CommitTotal)/float64(pi.CommitLimit))*100.0))
		}
		s.SystemCacheGB = float64(pi.SystemCache) * ps / gb
		s.KernelPagedMB = float64(pi.KernelPaged) * ps / mb
		s.KernelNonpagedMB = float64(pi.KernelNonpaged) * ps / mb
		s.ProcessCount = pi.ProcessCount
		s.ThreadCount = pi.ThreadCount
		s.HandleCount = pi.HandleCount
	}

	if ticks, _, _ := procGetTickCount64.Call(); ticks > 0 {
		s.UptimeSec = uint64(ticks) / 1000
	}

	// AC & Battery (GetSystemPowerStatus + CallNtPowerInformation SystemBatteryState=5)
	var ps systemPowerStatus
	if ok, _, _ := procGetSystemPowerStatus.Call(uintptr(unsafe.Pointer(&ps))); ok != 0 {
		s.ACOnline = ps.ACLineStatus == 1
		if ps.BatteryLifePercent <= 100 {
			s.BatteryPct = int(ps.BatteryLifePercent)
			s.BatteryKnown = true
		}
	}
	var sbs systemBatteryState
	if st, _, _ := procCallNtPowerInfo.Call(5, 0, 0, uintptr(unsafe.Pointer(&sbs)), unsafe.Sizeof(sbs)); st == 0 {
		if sbs.AcOnLine != 0 {
			s.ACOnline = true
		}
		s.BatteryPresent = sbs.BatteryPresent != 0
		s.BatteryCharging = sbs.Charging != 0
		s.BatteryDischarging = sbs.Discharging != 0
		if sbs.MaxCapacity > 0 && sbs.MaxCapacity != 0xFFFFFFFF {
			s.BatteryMaxWh = float64(sbs.MaxCapacity) / 1000.0
		}
		if sbs.RemainingCapacity != 0xFFFFFFFF && (sbs.MaxCapacity == 0 || sbs.RemainingCapacity <= sbs.MaxCapacity*2) {
			s.BatteryRemainWh = float64(sbs.RemainingCapacity) / 1000.0
		}
		if sbs.Rate != math.MinInt32 {
			s.BatteryRateW = float64(sbs.Rate) / 1000.0
		}
		if sbs.EstimatedTime > 0 && sbs.EstimatedTime != 0xFFFFFFFF {
			s.BatteryEstMin = int(sbs.EstimatedTime / 60)
		}
		if !s.BatteryKnown && sbs.MaxCapacity > 0 && sbs.RemainingCapacity <= sbs.MaxCapacity {
			s.BatteryPct = int(math.Round(float64(sbs.RemainingCapacity) * 100.0 / float64(sbs.MaxCapacity)))
			s.BatteryKnown = true
		}
	}
	return s
}
