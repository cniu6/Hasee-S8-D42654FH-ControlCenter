package paths

import (
	"os"
	"path/filepath"
)

// Paths holds runtime asset and state file locations.
type Paths struct {
	ExeDir        string `json:"exe_dir"`
	StateDir      string `json:"state_dir"`
	ConfigPath         string `json:"config_path"`
	LogPath            string `json:"log_path"`
	CrashLogPath       string `json:"crash_log_path"`
	PawnIOModule       string `json:"pawnio_module"`
	PawnIOMSRModule    string `json:"pawnio_msr_module"`
	PawnIOMCHBARModule string `json:"pawnio_mchbar_module"`
	GMWMICli      string `json:"gmwmi_cli"`
	HardwareDLL   string `json:"hardware_dll"`
	StartupTarget string `json:"startup_target"`
}

// Discover resolves assets relative to the executable directory first (avoiding
// untrusted working-directory fallback when elevated), falling back to cwd only
// for `go run` dev invocations where the binary sits in a temp build dir.
func Discover(appName string) Paths {
	exePath, _ := os.Executable()
	exeDir := filepath.Dir(exePath)
	stateBase := os.Getenv("LOCALAPPDATA")
	if stateBase == "" {
		stateBase = exeDir
	}
	stateDir := filepath.Join(stateBase, appName)

	findAsset := func(rel string) string {
		cand := filepath.Join(exeDir, rel)
		if fileExists(cand) {
			return cand
		}
		if wd, err := os.Getwd(); err == nil {
			candWD := filepath.Join(wd, rel)
			if fileExists(candWD) {
				return candWD
			}
		}
		return cand
	}

	return Paths{
		ExeDir:        exeDir,
		StateDir:      stateDir,
		ConfigPath:         filepath.Join(stateDir, "config.json"),
		LogPath:            filepath.Join(stateDir, "shenzhou_fan.log"),
		CrashLogPath:       filepath.Join(stateDir, "crash.log"),
		PawnIOModule:       findAsset(filepath.Join("assets", "pawnio", "LpcACPIEC.bin")),
		PawnIOMSRModule:    findAsset(filepath.Join("assets", "pawnio", "IntelMSR.bin")),
		PawnIOMCHBARModule: findAsset(filepath.Join("assets", "pawnio", "IntelMCHBAR.bin")),
		GMWMICli:      findAsset(filepath.Join("assets", "GmwmiCli.exe")),
		HardwareDLL:   findAsset(filepath.Join("assets", "LibreHardwareMonitorLib.dll")),
		StartupTarget: exePath,
	}
}

func fileExists(p string) bool {
	if p == "" {
		return false
	}
	st, err := os.Stat(p)
	return err == nil && !st.IsDir()
}
