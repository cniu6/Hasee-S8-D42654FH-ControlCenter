package uiapp

import (
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

const (
	UIFont   = "Microsoft YaHei UI"
	MonoFont = "Cascadia Mono"
)

// Theme holds semantic color tokens for a refined native Windows 11
// graphite-slate palette with crisp sky-blue accents and high-contrast text.
type Theme struct {
	Dark            bool
	Bg              s.Color
	BgGlass         s.Color
	BgInactive      s.Color
	Chrome          s.Color // Title bar, top tabs, left monitor rail, bottom status bar
	ChromeGlass     s.Color // Translucent Chrome for Acrylic/Mica blur
	ChromeInactive  s.Color
	Sidebar         s.Color // Alias of Chrome for compatibility
	Surface         s.Color
	SurfaceGlass    s.Color
	SurfaceAlt      s.Color
	SurfaceAltGlass s.Color
	SurfaceSubtle   s.Color // Active rail row / subtle segmented tracks
	SurfaceHover    s.Color
	ChartBg         s.Color // Quiet recessed waveform plot background
	ChartBgGlass    s.Color
	Border          s.Color
	BorderStrong    s.Color
	GridLine        s.Color
	Divider         s.Color
	Text            s.Color
	TextMuted       s.Color
	TextDim         s.Color
	TabAccent       s.Color // Crisp sky-blue active tab underline / indicator
	TabAccentSoft   s.Color
	TabAccentBdr    s.Color
	InactiveAccent  s.Color
	Accent          s.Color // Sky cyan - CPU / P-Core waveform
	AccentSoft      s.Color
	AccentBorder    s.Color
	ECore           s.Color // Indigo slate - E-Core / Memory waveform
	ECoreSoft       s.Color
	ECoreBdr        s.Color
	GPU             s.Color // Coral rose - GPU waveform
	GPUSoft         s.Color
	GPUBdr          s.Color
	Success         s.Color // Emerald - CPU Fan / Safe
	SuccessSoft     s.Color
	SuccessBdr      s.Color
	Warn            s.Color // Amber - GPU Fan / Caution
	WarnSoft        s.Color
	WarnBdr         s.Color
	Danger          s.Color // Rose crimson - Boost / Release
	DangerSoft      s.Color
	DangerBdr       s.Color
}

var DarkTheme = Theme{
	Dark:            true,
	Bg:              s.RGB(28, 30, 36),
	BgGlass:         s.RGBA(28, 30, 36, 0.88),
	BgInactive:      s.RGB(23, 25, 30),
	Chrome:          s.RGB(22, 24, 30),
	ChromeGlass:     s.RGBA(22, 24, 30, 0.92),
	ChromeInactive:  s.RGB(18, 20, 25),
	Sidebar:         s.RGB(22, 24, 30),
	Surface:         s.RGB(36, 39, 46),
	SurfaceGlass:    s.RGBA(36, 39, 46, 0.90),
	SurfaceAlt:      s.RGB(31, 34, 41),
	SurfaceAltGlass: s.RGBA(31, 34, 41, 0.86),
	SurfaceSubtle:   s.RGBA(255, 255, 255, 0.065),
	SurfaceHover:    s.RGBA(255, 255, 255, 0.11),
	ChartBg:         s.RGB(20, 22, 28),
	ChartBgGlass:    s.RGBA(20, 22, 28, 0.82),
	Border:          s.RGBA(255, 255, 255, 0.11),
	BorderStrong:    s.RGBA(255, 255, 255, 0.22),
	GridLine:        s.RGBA(255, 255, 255, 0.065),
	Divider:         s.RGBA(255, 255, 255, 0.09),
	Text:            s.RGB(244, 246, 250),
	TextMuted:       s.RGB(196, 203, 214),
	TextDim:         s.RGB(154, 163, 178),
	TabAccent:       s.RGB(96, 165, 250),
	TabAccentSoft:   s.RGBA(96, 165, 250, 0.15),
	TabAccentBdr:    s.RGBA(96, 165, 250, 0.36),
	InactiveAccent:  s.RGB(108, 120, 140),
	Accent:          s.RGB(56, 189, 248),
	AccentSoft:      s.RGBA(56, 189, 248, 0.14),
	AccentBorder:    s.RGBA(56, 189, 248, 0.34),
	ECore:           s.RGB(129, 140, 248),
	ECoreSoft:       s.RGBA(129, 140, 248, 0.15),
	ECoreBdr:        s.RGBA(129, 140, 248, 0.34),
	GPU:             s.RGB(251, 113, 133),
	GPUSoft:         s.RGBA(251, 113, 133, 0.14),
	GPUBdr:          s.RGBA(251, 113, 133, 0.34),
	Success:         s.RGB(52, 211, 153),
	SuccessSoft:     s.RGBA(52, 211, 153, 0.14),
	SuccessBdr:      s.RGBA(52, 211, 153, 0.34),
	Warn:            s.RGB(251, 191, 36),
	WarnSoft:        s.RGBA(251, 191, 36, 0.14),
	WarnBdr:         s.RGBA(251, 191, 36, 0.34),
	Danger:          s.RGB(244, 63, 94),
	DangerSoft:      s.RGBA(244, 63, 94, 0.14),
	DangerBdr:       s.RGBA(244, 63, 94, 0.36),
}

var LightTheme = Theme{
	Dark:            false,
	Bg:              s.RGB(243, 245, 248),
	BgGlass:         s.RGBA(243, 245, 248, 0.90),
	BgInactive:      s.RGB(239, 242, 247),
	Chrome:          s.RGB(248, 250, 252),
	ChromeGlass:     s.RGBA(248, 250, 252, 0.94),
	ChromeInactive:  s.RGB(238, 241, 246),
	Sidebar:         s.RGB(248, 250, 252),
	Surface:         s.RGB(255, 255, 255),
	SurfaceGlass:    s.RGBA(255, 255, 255, 0.92),
	SurfaceAlt:      s.RGB(241, 245, 249),
	SurfaceAltGlass: s.RGBA(241, 245, 249, 0.88),
	SurfaceSubtle:   s.RGBA(15, 23, 42, 0.05),
	SurfaceHover:    s.RGBA(15, 23, 42, 0.085),
	ChartBg:         s.RGB(248, 250, 252),
	ChartBgGlass:    s.RGBA(248, 250, 252, 0.84),
	Border:          s.RGBA(15, 23, 42, 0.11),
	BorderStrong:    s.RGBA(15, 23, 42, 0.20),
	GridLine:        s.RGBA(15, 23, 42, 0.06),
	Divider:         s.RGBA(15, 23, 42, 0.09),
	Text:            s.RGB(15, 23, 42),
	TextMuted:       s.RGB(71, 85, 105),
	TextDim:         s.RGB(100, 116, 139),
	TabAccent:       s.RGB(2, 132, 199),
	TabAccentSoft:   s.RGBA(2, 132, 199, 0.11),
	TabAccentBdr:    s.RGBA(2, 132, 199, 0.30),
	InactiveAccent:  s.RGB(148, 163, 184),
	Accent:          s.RGB(2, 132, 199),
	AccentSoft:      s.RGBA(2, 132, 199, 0.11),
	AccentBorder:    s.RGBA(2, 132, 199, 0.28),
	ECore:           s.RGB(79, 70, 229),
	ECoreSoft:       s.RGBA(79, 70, 229, 0.10),
	ECoreBdr:        s.RGBA(79, 70, 229, 0.26),
	GPU:             s.RGB(225, 29, 72),
	GPUSoft:         s.RGBA(225, 29, 72, 0.10),
	GPUBdr:          s.RGBA(225, 29, 72, 0.26),
	Success:         s.RGB(5, 150, 105),
	SuccessSoft:     s.RGBA(5, 150, 105, 0.11),
	SuccessBdr:      s.RGBA(5, 150, 105, 0.28),
	Warn:            s.RGB(217, 119, 6),
	WarnSoft:        s.RGBA(217, 119, 6, 0.11),
	WarnBdr:         s.RGBA(217, 119, 6, 0.28),
	Danger:          s.RGB(225, 29, 72),
	DangerSoft:      s.RGBA(225, 29, 72, 0.11),
	DangerBdr:       s.RGBA(225, 29, 72, 0.28),
}

var (
	cardShadowDark = []s.BoxShadow{
		{Y: 1, Blur: 6, Color: s.RGBA(0, 0, 0, 0.22)},
	}
	cardShadowLight = []s.BoxShadow{
		{Y: 1, Blur: 3, Color: s.RGBA(15, 23, 42, 0.055)},
	}
)

// MyGoDarkTheme configures all native MyGo widgets with the graphite-slate palette.
func MyGoDarkTheme() *ui.Theme {
	t := ui.DarkTheme()
	t.Dark = true
	t.Background = DarkTheme.Bg
	t.Surface = DarkTheme.Surface
	t.SurfaceHover = s.RGB(48, 52, 62)
	t.SurfacePressed = s.RGB(56, 61, 72)
	t.Border = DarkTheme.Border
	t.BorderStrong = DarkTheme.BorderStrong
	t.Text = DarkTheme.Text
	t.TextMuted = DarkTheme.TextMuted
	t.Accent = DarkTheme.TabAccent
	t.AccentHover = s.RGB(125, 185, 252)
	t.AccentPressed = s.RGB(59, 130, 246)
	t.AccentText = s.RGB(12, 18, 28)
	t.InactiveAccent = DarkTheme.InactiveAccent
	t.Danger = DarkTheme.Danger
	t.Warning = DarkTheme.Warn
	t.Success = DarkTheme.Success
	t.Selection = s.RGBA(96, 165, 250, 0.28)
	t.Focus = s.RGBA(96, 165, 250, 0.65)
	t.FocusRingWidth = 2
	t.FocusRingOffset = 1
	t.Scrollbar = s.RGBA(255, 255, 255, 0.22)
	t.ScrollbarWidth = 6
	t.Inverse = s.RGB(46, 51, 61)
	t.InverseText = DarkTheme.Text
	t.MenuHighlight = s.RGBA(96, 165, 250, 0.18)
	t.MenuHighlightText = DarkTheme.Text
	t.Radius = 7
	t.FontSize = 13
	t.Font = UIFont
	t.Spacing = 4
	return t
}

// MyGoLightTheme configures all native MyGo widgets with the crisp slate-light palette.
func MyGoLightTheme() *ui.Theme {
	t := ui.LightTheme()
	t.Dark = false
	t.Background = LightTheme.Bg
	t.Surface = LightTheme.Surface
	t.SurfaceHover = s.RGB(232, 237, 244)
	t.SurfacePressed = s.RGB(220, 227, 236)
	t.Border = LightTheme.Border
	t.BorderStrong = LightTheme.BorderStrong
	t.Text = LightTheme.Text
	t.TextMuted = LightTheme.TextMuted
	t.Accent = LightTheme.TabAccent
	t.AccentHover = s.RGB(3, 105, 161)
	t.AccentPressed = s.RGB(7, 89, 133)
	t.AccentText = s.RGB(255, 255, 255)
	t.InactiveAccent = LightTheme.InactiveAccent
	t.Danger = LightTheme.Danger
	t.Warning = LightTheme.Warn
	t.Success = LightTheme.Success
	t.Selection = s.RGBA(2, 132, 199, 0.18)
	t.Focus = s.RGBA(2, 132, 199, 0.55)
	t.FocusRingWidth = 2
	t.FocusRingOffset = 1
	t.Scrollbar = s.RGBA(15, 23, 42, 0.20)
	t.ScrollbarWidth = 6
	t.Inverse = s.RGB(30, 41, 59)
	t.InverseText = s.RGB(248, 250, 252)
	t.MenuHighlight = s.RGBA(2, 132, 199, 0.12)
	t.MenuHighlightText = LightTheme.Text
	t.Radius = 7
	t.FontSize = 13
	t.Font = UIFont
	t.Spacing = 4
	return t
}

// smoothHover returns a GPU-accelerated color/border/shadow transition with zero layout jitter.
func smoothHover() s.Attr {
	return ui.Animate(&ui.Transition{
		Animation: ui.Animation{
			Duration: 150 * time.Millisecond,
			Ease:     ui.EaseOut,
			Oklab:    true,
		},
		Colors: true,
		Shadow: true,
	})
}

// pageTransition fades newly opened pages smoothly without shifting layout.
func pageTransition() s.Attr {
	return s.Of(
		s.Enter(s.Opacity(0)),
		ui.Animate(&ui.Transition{
			Animation: ui.Animation{
				Duration:  140 * time.Millisecond,
				Ease:      ui.EaseOut,
				NonMotion: true,
			},
			Opacity: true,
		}),
	)
}

func watchChange[T comparable](get func() T, fn func(v T)) {
	initialized := false
	ui.Watch(get, func(v, _ T) {
		if !initialized {
			initialized = true
			return
		}
		fn(v)
	})
}

func mustSVG(d string) *ui.SVG {
	src := `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round">` + d + `</svg>`
	svg, _ := ui.ParseSVG([]byte(src))
	return svg
}

// Crisp inline SVG vector icons (zero emojis).
var (
	IconDashboard = mustSVG(`<rect x="3" y="3" width="7" height="9" rx="1"/><rect x="14" y="3" width="7" height="5" rx="1"/><rect x="14" y="12" width="7" height="9" rx="1"/><rect x="3" y="16" width="7" height="5" rx="1"/>`)
	IconFan       = mustSVG(`<path d="M12 12c-2-2.67-4-4-6-4a4 4 0 1 0 0 8c2 0 4-1.33 6-4Zm0 0c2 2.67 4 4 6 4a4 4 0 0 0 0-8c-2 0-4 1.33-6 4Z"/><circle cx="12" cy="12" r="2"/>`)
	IconLight     = mustSVG(`<path d="M15 14c.2-1 .7-1.7 1.5-2.5 1-.9 1.5-2.2 1.5-3.5A6 6 0 0 0 6 8c0 1 .2 2.2 1.5 3.5.7.7 1.3 1.5 1.5 2.5"/><path d="M9 18h6"/><path d="M10 22h4"/>`)
	IconChip      = mustSVG(`<rect x="4" y="4" width="16" height="16" rx="2"/><rect x="9" y="9" width="6" height="6"/><path d="M15 2v2M15 20v2M2 15h2M2 9h2M20 15h2M20 9h2M9 2v2M9 20v2"/>`)
	IconTerminal  = mustSVG(`<polyline points="4 17 10 11 4 5"/><line x1="12" x2="20" y1="19" y2="19"/>`)
	IconSettings  = mustSVG(`<circle cx="12" cy="12" r="3"/><path d="M12 1v2M12 21v2M4.22 4.22l1.42 1.42M18.36 18.36l1.42 1.42M1 12h2M21 12h2M4.22 19.78l1.42-1.42M18.36 5.64l1.42-1.42"/>`)
	IconShield    = mustSVG(`<path d="M12 22s8-4 8-10V5l-8-3-8 3v7c0 6 8 10 8 10z"/>`)
	IconBolt      = mustSVG(`<polygon points="13 2 3 14 12 14 11 22 21 10 12 10 13 2"/>`)
	IconPower     = mustSVG(`<path d="M12 2v10"/><path d="M18.4 6.6a9 9 0 1 1-12.77.04"/>`)
	IconPause     = mustSVG(`<rect x="6" y="4" width="4" height="16" rx="1"/><rect x="14" y="4" width="4" height="16" rx="1"/>`)
	IconPlay      = mustSVG(`<polygon points="6 4 20 12 6 20 6 4"/>`)
	IconPlus      = mustSVG(`<line x1="12" y1="5" x2="12" y2="19"/><line x1="5" y1="12" x2="19" y2="12"/>`)
	IconClose     = mustSVG(`<line x1="18" y1="6" x2="6" y2="18"/><line x1="6" y1="6" x2="18" y2="18"/>`)
)
