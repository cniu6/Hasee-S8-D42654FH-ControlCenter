package platform

import (
	"strings"

	"golang.org/x/sys/windows/registry"
)

// Info describes the running laptop's SMBIOS identity and firmware profile.
type Info struct {
	Manufacturer string `json:"manufacturer"`
	ProductName  string `json:"product_name"`
	BIOSVendor   string `json:"bios_vendor"`
	BIOSVersion  string `json:"bios_version"`
	BIOSDate     string `json:"bios_date"`
	MajorRelease uint64 `json:"major_release"`
	MinorRelease uint64 `json:"minor_release"`
	ECMajor      uint64 `json:"ec_major"`
	ECMinor      uint64 `json:"ec_minor"`

	Profile      string `json:"profile"`       // "verified", "compatible-unverified", "unknown"
	ECWriteSafe  bool   `json:"ec_write_safe"` // true if known QNLXS/S8D6 EC map
	ProfileNote  string `json:"profile_note"`
}

// Detect reads SMBIOS strings from HKLM\HARDWARE\DESCRIPTION\System\BIOS
// without spawning subprocesses or loading drivers.
func Detect() Info {
	info := Info{
		Profile:     "unknown",
		ECWriteSafe: false,
		ProfileNote: "未识别机型，默认仅允许只读探测或 Dry-Run 预演",
	}
	k, err := registry.OpenKey(registry.LOCAL_MACHINE, `HARDWARE\DESCRIPTION\System\BIOS`, registry.QUERY_VALUE)
	if err != nil {
		return info
	}
	defer k.Close()

	info.Manufacturer, _, _ = k.GetStringValue("SystemManufacturer")
	info.ProductName, _, _ = k.GetStringValue("SystemProductName")
	info.BIOSVendor, _, _ = k.GetStringValue("BIOSVendor")
	info.BIOSVersion, _, _ = k.GetStringValue("BIOSVersion")
	info.BIOSDate, _, _ = k.GetStringValue("BIOSReleaseDate")
	info.MajorRelease, _, _ = k.GetIntegerValue("BiosMajorRelease")
	info.MinorRelease, _, _ = k.GetIntegerValue("BiosMinorRelease")
	info.ECMajor, _, _ = k.GetIntegerValue("ECFirmwareMajorRelease")
	info.ECMinor, _, _ = k.GetIntegerValue("ECFirmwareMinorRelease")

	prod := strings.ToUpper(strings.TrimSpace(info.ProductName))
	bios := strings.ToUpper(strings.TrimSpace(info.BIOSVersion))

	if strings.Contains(prod, "QNLXS") || strings.Contains(prod, "NLXB") {
		switch bios {
		case "SQ131", "SP122", "SQ111":
			info.Profile = "verified"
			info.ECWriteSafe = true
			info.ProfileNote = "已完成 EC 0x2C/0x2D/0x2E/0x2F/0x58/0x59 实机只读验证（与 GMWMI/NVML 交叉吻合）"
		default:
			info.Profile = "compatible-unverified"
			info.ECWriteSafe = true
			info.ProfileNote = "同主板平台（QNLXS/NLXB），但 BIOS " + bios + " 建议先只读探测核对寄存器再启用写入"
		}
	}
	return info
}

// ShortBadge returns a concise display tag for the top status bar.
func (i Info) ShortBadge() string {
	p := strings.TrimSpace(i.ProductName)
	b := strings.TrimSpace(i.BIOSVersion)
	if p == "" {
		p = "Unknown"
	}
	if b == "" {
		return p
	}
	return p + " · " + b
}
