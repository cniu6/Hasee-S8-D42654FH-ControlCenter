package uiapp

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"shenzhou_fan/internal/admin"
	"shenzhou_fan/internal/app"
	"shenzhou_fan/internal/config"
	"shenzhou_fan/internal/controller"
	"shenzhou_fan/internal/engine/gmwmi"
	"shenzhou_fan/internal/engine/gpuclk"
	"shenzhou_fan/internal/engine/hwswitch"
	"shenzhou_fan/internal/engine/powerctl"
	"shenzhou_fan/internal/engine/powerplan"
	"shenzhou_fan/internal/engine/sysinfo"
	"shenzhou_fan/internal/memclean"
	"shenzhou_fan/internal/nl5"
	"shenzhou_fan/internal/startup"
)

func (a *App) renderPerfDetail() {
	ui.Show(func() bool { return a.perfSubTab.Get() == perfSubOverview }, a.perfViewOverview)
	ui.Show(func() bool { return a.perfSubTab.Get() == perfSubCPU }, a.perfViewCPU)
	ui.Show(func() bool { return a.perfSubTab.Get() == perfSubMemory }, a.perfViewMemory)
	ui.Show(func() bool { return a.perfSubTab.Get() == perfSubGPU }, a.perfViewGPU)
	ui.Show(func() bool { return a.perfSubTab.Get() == perfSubFans }, a.perfViewFans)
}

func (a *App) renderSecondaryPage() {
	ui.Show(func() bool { return a.nav.Get() == pageIDCooling }, a.pageCooling)
	ui.Show(func() bool { return a.nav.Get() == pageIDLighting && a.hasRGB.Get() }, a.pageLighting)
	ui.Show(func() bool { return a.nav.Get() == pageIDPlatform }, a.pagePlatform)
	ui.Show(func() bool { return a.nav.Get() == pageIDDiag }, a.pageDiagnostics)
	ui.Show(func() bool { return a.nav.Get() == pageIDSettings }, a.pageSettings)
}

// dryRunBanner makes it impossible to miss when EC fan writes are not active.
func (a *App) dryRunBanner() {
	ui.Show(func() bool { return a.engineKey.Get() == controller.EngineDryRun }, func() {
		ui.Row().Style(s.Of(
			s.Width(s.Fill),
			s.Padding(10, 14),
			s.Radius(10),
			s.Gap(12),
			s.Align(s.Center),
			s.Background(a.col(func(t Theme) s.Color { return t.WarnSoft })),
			s.BorderWidth(1),
			s.BorderColor(a.col(func(t Theme) s.Color { return t.WarnBdr })),
		)).Children(func() {
			ui.Icon(IconShield).Style(s.Of(s.Width(16), s.Height(16), s.Shrink(0), s.TextColor(a.col(func(t Theme) s.Color { return t.Warn }))))
			ui.Column().Style(s.Of(s.Grow(1), s.MinWidth(0), s.Gap(1))).Children(func() {
				ui.Text("当前处于只读预演模式，曲线调速与强冷开关不会写入 EC").Style(s.Of(s.FontSize(12), s.FontWeight(s.Bold), s.TextColor(a.col(func(t Theme) s.Color { return t.Warn }))))
				ui.Text("性能模式切换 (WMI) 仍可直接下发；点击右侧启用 PawnIO EC 即可激活闭环调速与硬件强冷 (FANM)。").Style(s.Of(s.FontSize(11), s.TextColor(s.Palette.TextMuted)))
			})
			if admin.IsElevated() {
				ui.PrimaryButton("立即启用 PawnIO").Style(s.Of(s.Height(30), s.Shrink(0))).OnClick(func() {
					go func() {
						msg := a.svc.SwitchWriteEngine(controller.EnginePawnIO)
						eng := a.svc.ConfigSnapshot().WriteEngine
						a.postUI(func() {
							a.writeEngine.Set(eng)
							a.refreshSnapshot()
							a.toastMsg(msg)
						})
					}()
				})
			} else {
				ui.PrimaryButton("以管理员重启启用").Style(s.Of(s.Height(30), s.Shrink(0))).OnClick(func() {
					go func() {
						if err := admin.RelaunchElevated([]string{"--wait-mutex"}); err != nil {
							a.toastMsg(err.Error())
							return
						}
						mygo.App.Quit()
					}()
				})
			}
		})
	})
}

// fanBoostToggleBtn toggles the verified P006B0 hardware Max-Fan Boost (EC[0xC3].b0 FANM).
// Works at ANY low temperature via PawnIO (unsafe EC[0xD6] WMI path is disabled).
func (a *App) fanBoostToggleBtn(fillWidth bool) {
	extra := s.Attr(s.Shrink(0))
	if fillWidth {
		extra = s.Width(s.Fill)
	}
	ui.Button(func() string {
		capPct := a.boostMaxSpeed.Get()
		if a.boostActive.Get() {
			lbl := "强冷满速中"
			if capPct > 0 && capPct < 100 {
				lbl = fmt.Sprintf("静音强冷 %d%%", capPct)
			}
			if rem := a.boostRemainStr.Get(); rem != "" {
				return lbl + " " + rem + " · 点击关闭"
			}
			return lbl + " · 点击关闭"
		}
		if capPct > 0 && capPct < 100 {
			return fmt.Sprintf("一键强冷 (%d%%)", capPct)
		}
		return "一键强冷满速"
	}).Style(s.Of(
		extra,
		s.Height(32),
		s.Padding(0, 14),
		s.Radius(8),
		s.FontSize(12),
		s.FontWeight(s.Bold),
		s.BorderWidth(1),
		s.Cursor(s.CursorPointer),
		s.Background(func() s.Color {
			if a.boostActive.Get() {
				return a.th().DangerSoft
			}
			return a.th().AccentSoft
		}),
		s.BorderColor(func() s.Color {
			if a.boostActive.Get() {
				return a.th().Danger
			}
			return a.th().AccentBorder
		}),
		s.TextColor(func() s.Color {
			if a.boostActive.Get() {
				return a.th().Danger
			}
			return a.th().Accent
		}),
		s.Hover(s.BorderColor(s.Palette.BorderStrong)),
	)).OnClick(func() {
		next := !a.boostActive.Peek()
		a.boostActive.Set(next)
		go func() {
			msg := a.svc.SetFanBoost(next)
			a.postRefreshAndToast(msg)
		}()
	})
}

// ---------------------------------------------------------------------------
// 1. Performance Monitor Views (Argus open borderless master-detail style)
// ---------------------------------------------------------------------------
func (a *App) openStatCell(label string, valFn func() string, unit string) {
	ui.Column().Style(s.Of(s.Gap(2), s.MinWidth(0))).Children(func() {
		ui.Text(label).Style(s.Of(s.FontSize(11), s.SingleLine(true), s.TextColor(a.col(func(t Theme) s.Color { return t.TextMuted }))))
		ui.Row().Style(s.Of(s.Align(s.End), s.Gap(3))).Children(func() {
			ui.Text(valFn).Style(s.Of(s.FontSize(20), s.Font(MonoFont), s.FontWeight(s.Medium), s.SingleLine(true), s.TextColor(s.Palette.Text)))
			if unit != "" {
				ui.Text(unit).Style(s.Of(s.FontSize(11), s.Padding(0, 0, 3, 0), s.Font(MonoFont), s.TextColor(a.col(func(t Theme) s.Color { return t.TextMuted }))))
			}
		})
	})
}

func (a *App) specRow(k string, vFn func() string) {
	ui.Row().Style(s.Of(s.Width(s.Fill), s.Align(s.Center), s.Padding(2, 0), s.Gap(12))).Children(func() {
		ui.Text(k).Style(s.Of(s.FontSize(11.5), s.Width(104), s.Shrink(0), s.TextColor(a.col(func(t Theme) s.Color { return t.TextMuted }))))
		ui.Text(vFn).Style(s.Of(s.FontSize(11.5), s.SingleLine(true), s.TextColor(s.Palette.Text)))
	})
}

func (a *App) hairlineDivider() {
	ui.Box().Style(s.Of(s.Width(s.Fill), s.Height(1), s.Background(a.col(func(t Theme) s.Color { return t.Divider }))))
}

func (a *App) subtleModeSeg() {
	ui.Row().Style(s.Of(
		s.Padding(2), s.Radius(6), s.Gap(2), s.Align(s.Center),
		s.Background(a.col(func(t Theme) s.Color { return t.SurfaceSubtle })),
		s.BorderWidth(1), s.BorderColor(s.Palette.Border),
	)).Children(func() {
		for _, m := range []struct {
			id    int
			label string
		}{
			{0, "狂暴 65/115W"},
			{1, "游戏 45/80W"},
			{2, "办公 35/80W"},
		} {
			mm := m
			isAct := func() bool { return a.powerMode.Get() == mm.id }
			ui.Button(mm.label).Style(s.Of(
				s.Height(24), s.Padding(0, 10), s.Radius(4),
				s.FontSize(11), s.FontWeight(s.Medium),
				s.Cursor(s.CursorPointer), s.BorderWidth(0),
				s.Background(func() s.Color {
					if isAct() {
						return a.th().SurfaceHover
					}
					return s.Transparent
				}),
				s.TextColor(func() s.Color {
					if isAct() {
						return a.th().Text
					}
					return a.th().TextMuted
				}),
				s.Hover(s.Background(s.Palette.SurfaceHover), s.TextColor(s.Palette.Text)),
				smoothHover(),
			)).OnClick(func() {
				a.powerMode.Set(mm.id)
				id := mm.id
				go func() {
					msg := a.svc.SetPowerMode(id)
					a.postRefreshAndToast(msg)
				}()
			})
		}
	})
}

func (a *App) muxStatusPill() {
	ui.Row().Style(s.Of(
		s.Height(26),
		s.Padding(0, 10),
		s.Radius(999),
		s.Gap(6),
		s.Align(s.Center),
		s.Shrink(0),
		s.Cursor(s.CursorPointer),
		s.Background(func() s.Color {
			t := a.th()
			switch a.displayModeVal.Get() {
			case gmwmi.DisplayDiscrete:
				return t.AccentSoft
			case gmwmi.DisplayHybrid:
				return t.SuccessSoft
			case gmwmi.DisplayUMA:
				return t.WarnSoft
			default:
				return t.SurfaceSubtle
			}
		}),
		s.BorderWidth(1),
		s.BorderColor(func() s.Color {
			t := a.th()
			switch a.displayModeVal.Get() {
			case gmwmi.DisplayDiscrete:
				return t.AccentBorder
			case gmwmi.DisplayHybrid:
				return t.SuccessBdr
			case gmwmi.DisplayUMA:
				return t.WarnBdr
			default:
				return t.Border
			}
		}),
		s.Hover(s.BorderColor(s.Palette.BorderStrong)),
		smoothHover(),
	)).OnClick(func() {
		a.nav.Set(pageIDPlatform)
		a.platformTab.Set(1)
	}).Children(func() {
		ui.Box().Style(s.Of(s.Width(6), s.Height(6), s.Radius(3), s.Shrink(0), s.Background(func() s.Color {
			t := a.th()
			switch a.displayModeVal.Get() {
			case gmwmi.DisplayDiscrete:
				return t.Accent
			case gmwmi.DisplayHybrid:
				return t.Success
			case gmwmi.DisplayUMA:
				return t.Warn
			default:
				return t.TextDim
			}
		})))
		ui.Text(func() string {
			lbl := a.displayModeShortStr.Get()
			if lbl == "" || lbl == "未探测" {
				return "显卡输出 · 待探测"
			}
			return "显卡输出 · " + lbl
		}).Style(s.Of(s.FontSize(11), s.FontWeight(s.Medium), s.SingleLine(true), s.TextColor(func() s.Color {
			t := a.th()
			switch a.displayModeVal.Get() {
			case gmwmi.DisplayDiscrete:
				return t.Accent
			case gmwmi.DisplayHybrid:
				return t.Success
			case gmwmi.DisplayUMA:
				return t.Warn
			default:
				return t.TextMuted
			}
		})))
		ui.Text("↗").Style(s.Of(s.FontSize(10.5), s.TextColor(a.col(func(t Theme) s.Color { return t.TextDim }))))
	})
}

func (a *App) muxModeCard(mode uint32, title, badge, desc string, softFn, colFn func(Theme) s.Color) {
	active := func() bool { return a.displayModeVal.Get() == int(mode) }
	ui.Column().Style(s.Of(
		s.Grow(1),
		s.MinWidth(0),
		s.Padding(14, 16),
		s.Gap(6),
		s.Radius(10),
		s.Cursor(s.CursorPointer),
		s.BorderWidth(func() float32 {
			if active() {
				return 1.5
			}
			return 1
		}),
		s.Background(func() s.Color {
			if active() {
				return softFn(a.th())
			}
			return a.th().SurfaceAlt
		}),
		s.BorderColor(func() s.Color {
			if active() {
				return colFn(a.th())
			}
			return a.th().Border
		}),
		s.Hover(s.Background(s.Palette.SurfaceHover), s.BorderColor(s.Palette.BorderStrong)),
		smoothHover(),
	)).OnClick(func() {
		a.setDisplayMode(mode, title)
	}).Children(func() {
		ui.Row().Style(s.Of(s.Width(s.Fill), s.Align(s.Center), s.Gap(8))).Children(func() {
			ui.Text(title).Style(s.Of(
				s.FontSize(14),
				s.FontWeight(s.Bold),
				s.SingleLine(true),
				s.TextColor(func() s.Color {
					if active() {
						return colFn(a.th())
					}
					return a.th().Text
				}),
			))
			ui.Box().Style(s.Of(
				s.Padding(1, 7), s.Radius(999), s.Shrink(0),
				s.Background(func() s.Color {
					if active() {
						return a.th().Surface
					}
					return a.th().SurfaceSubtle
				}),
				s.BorderWidth(1),
				s.BorderColor(func() s.Color {
					if active() {
						return colFn(a.th())
					}
					return a.th().Border
				}),
			)).Children(func() {
				ui.Text(func() string {
					if active() {
						return "当前生效"
					}
					return badge
				}).Style(s.Of(s.FontSize(10.5), s.FontWeight(s.Medium), s.TextColor(func() s.Color {
					if active() {
						return colFn(a.th())
					}
					return a.th().TextDim
				})))
			})
			ui.Spacer()
			ui.Box().Style(s.Of(
				s.Width(8), s.Height(8), s.Radius(4), s.Shrink(0),
				s.Background(func() s.Color {
					if active() {
						return colFn(a.th())
					}
					return a.th().Border
				}),
			))
		})
		ui.Text(desc).Style(s.Of(s.FontSize(11.5), s.TextColor(s.Palette.TextMuted)))
	})
}

func (a *App) perfViewOverview() {
	ui.Column().Style(s.Of(s.Width(s.Fill), s.Gap(11), pageTransition())).Children(func() {
		// Minimal header + inline mode switch + prominent clickable MUX status pill + boost button
		ui.Row().Style(s.Of(s.Width(s.Fill), s.Align(s.Center), s.Gap(12), s.Wrap(true))).Children(func() {
			ui.Text("总览").Style(s.Of(s.FontSize(24), s.FontWeight(s.Medium), s.TextColor(s.Palette.Text)))
			a.subtleModeSeg()
			a.muxStatusPill()
			ui.Spacer()
			a.fanBoostToggleBtn(false)
		})

		a.dryRunBanner()

		// Open 4-column hero telemetry strip (pure white figures + hairline separators, zero neon boxes)
		ui.Row().Style(s.Of(s.Width(s.Fill), s.Align(s.Stretch))).Children(func() {
			heroCol := func(dotCol func(Theme) s.Color, title string, mainNum func() string, unit string, rightVal func() string, sub func() string, withDivider bool, targetSub int) {
				if withDivider {
					ui.Box().Style(s.Of(s.Width(1), s.MarginX(16), s.Background(a.col(func(t Theme) s.Color { return t.Divider }))))
				}
				ui.Column().Style(s.Of(
					s.Grow(1), s.MinWidth(0), s.Gap(4), s.Cursor(s.CursorPointer),
					s.Padding(4, 2), s.Radius(6),
					s.Hover(s.Background(s.Palette.SurfaceHover)),
					smoothHover(),
				)).OnClick(func() {
					a.perfSubTab.Set(targetSub)
				}).Children(func() {
					ui.Row().Style(s.Of(s.Width(s.Fill), s.Align(s.Center), s.Gap(6))).Children(func() {
						ui.Box().Style(s.Of(s.Width(6), s.Height(6), s.Radius(3), s.Background(a.col(dotCol))))
						ui.Text(title).Style(s.Of(s.FontSize(11.5), s.TextColor(a.col(func(t Theme) s.Color { return t.TextMuted }))))
						ui.Spacer()
						ui.Text(rightVal).Style(s.Of(s.FontSize(11.5), s.Font(MonoFont), s.FontWeight(s.Medium), s.TextColor(a.col(dotCol))))
					})
					ui.Row().Style(s.Of(s.Align(s.End), s.Gap(4))).Children(func() {
						ui.Text(mainNum).Style(s.Of(s.FontSize(28), s.Font(MonoFont), s.FontWeight(s.Medium), s.SingleLine(true), s.TextColor(s.Palette.Text)))
						ui.Text(unit).Style(s.Of(s.FontSize(12), s.Padding(0, 0, 5, 0), s.Font(MonoFont), s.TextColor(a.col(func(t Theme) s.Color { return t.TextMuted }))))
					})
					ui.Text(sub).Style(s.Of(s.FontSize(10.5), s.SingleLine(true), s.TextColor(a.col(func(t Theme) s.Color { return t.TextDim }))))
				})
			}

			heroCol(func(t Theme) s.Color { return t.Accent }, "CPU", a.cpuTempNum.Get, "°C", a.cpuPowerWStr.Get, func() string { return a.cpuUtilBadge.Get() + " · " + a.cpuFooterL.Get() }, false, perfSubCPU)
			heroCol(func(t Theme) s.Color { return t.GPU }, "GPU 0", a.gpuTempNum.Get, "°C", a.gpuPowerWStr.Get, func() string { return a.gpuUtilBadge.Get() + " · " + a.gpuFooterL.Get() }, true, perfSubGPU)
			heroCol(func(t Theme) s.Color { return t.Success }, "CPU 风扇", a.cpuFanNum.Get, "RPM", a.cpuFanPctStr.Get, func() string { return a.cpuFanFooterL.Get() + " · " + a.cpuFanFooterR.Get() }, true, perfSubFans)
			heroCol(func(t Theme) s.Color { return t.Warn }, "GPU 风扇", a.gpuFanNum.Get, "RPM", a.gpuFanPctStr.Get, func() string { return a.gpuFanFooterL.Get() + " · " + a.gpuFanFooterR.Get() }, true, perfSubFans)
		})

		// Open trend chart directly on canvas (zero wrapping box)
		ui.Column().Style(s.Of(s.Width(s.Fill), s.Gap(8))).Children(func() {
			ui.Row().Style(s.Of(s.Width(s.Fill), s.Align(s.Center), s.Gap(8))).Children(func() {
				ui.Text("温度与目标转速趋势").Style(s.Of(s.FontSize(12.5), s.FontWeight(s.Medium), s.TextColor(s.Palette.Text)))
				ui.Text("原子同步").Style(s.Of(s.FontSize(10.5), s.TextColor(a.col(func(t Theme) s.Color { return t.TextDim }))))
				ui.Spacer()
				ui.Row().Style(s.Gap(4)).Children(func() {
					for _, m := range []int{1, 5, 15, 60} {
						minVal := m
						lbl := fmt.Sprintf("%d 分钟", m)
						ui.Button(lbl).Style(a.chipStyle(func() bool { return a.histMins.Get() == minVal })).OnClick(func() {
							a.histMins.Set(minVal)
							_ = a.svc.ApplyConfig(func(c *config.Config) { c.HistoryMinutes = minVal })
							a.refreshHistory()
						})
					}
				})
			})
			renderHistoryChart(a.th, a.history, a.histMins)
		})

		a.hairlineDivider()

		// Open 2x5 summary stat matrix (matches Argus bottom stat rhythm)
		ui.Box().Style(s.Of(s.Width(s.Fill), s.Columns(s.Repeat(5, s.Fr(1))), s.GapY(9), s.GapX(16))).Children(func() {
			a.openStatCell("性能核频率", a.pCoreFreqNum.Get, "GHz")
			a.openStatCell("能效核频率", a.eCoreFreqNum.Get, "GHz")
			a.openStatCell("物理内存", a.memPctNum.Get, "%")
			a.openStatCell("系统缓存", a.memCacheNum.Get, "GB")
			a.openStatCell("CPU 温度", a.cpuTempNum.Get, "°C")

			a.openStatCell("已提交内存", a.memCommitNum.Get, "GB")
			a.openStatCell("可用内存", a.memAvailNum.Get, "GB")
			a.openStatCell("GPU 显存", func() string { return strings.Split(a.gpuVRAMStr.Get(), " /")[0] }, "GB")
			a.openStatCell("进程", a.procOnlyStr.Get, "")
			a.openStatCell("正常运行时间", a.uptimeClockStr.Get, "")
		})

		a.hairlineDivider()

		ui.Row().Style(s.Of(s.Width(s.Fill), s.Gap(24))).Children(func() {
			ui.Column().Style(s.Of(s.Grow(1), s.MinWidth(0), s.Gap(4))).Children(func() {
				a.specRow("主板与 EC", a.capsSummary.Get)
				a.specRow("功耗墙 (MSR)", a.cpuMSRPLSpecStr.Get)
				a.specRow("系统线程 / 句柄", a.sysThreadHandleStr.Get)
				a.specRow("显卡输出模式", func() string {
					lbl := a.displayModeShortStr.Get()
					if lbl == "" || lbl == "未探测" {
						return "未探测（点击顶部胶囊切换）"
					}
					if a.hdmiPlugged.Get() {
						return lbl + " · HDMI 已接入"
					}
					return lbl + " · 内屏直驱"
				})
			})
			ui.Column().Style(s.Of(s.Grow(1), s.MinWidth(0), s.Gap(4))).Children(func() {
				a.specRow("电源方案", func() string {
					if lbl := strings.TrimSpace(a.powerPlanLabel.Get()); lbl != "" {
						return lbl
					}
					return "--"
				})
				a.specRow("内核缓冲池", a.memKernelStr.Get)
				a.specRow("供电与电池", func() string {
					if d := a.powerSupplyDetailStr.Get(); d != "" && d != "--" {
						return d
					}
					return a.powerStr.Get()
				})
				a.specRow("控风引擎", a.engineLabel.Get)
			})
		})
	})
}

func (a *App) perfViewCPU() {
	ui.Column().Style(s.Of(s.Width(s.Fill), s.Gap(12), pageTransition())).Children(func() {
		// Exact Argus Image #6 header: CPU + [逐核波形 | 总体趋势] + right model name
		ui.Row().Style(s.Of(s.Width(s.Fill), s.Align(s.Center), s.Gap(14))).Children(func() {
			ui.Text("CPU").Style(s.Of(s.FontSize(24), s.FontWeight(s.Medium), s.TextColor(s.Palette.Text)))
			ui.Row().Style(s.Of(
				s.Padding(2), s.Radius(6), s.Gap(2),
				s.Background(a.col(func(t Theme) s.Color { return t.SurfaceSubtle })),
				s.BorderWidth(1), s.BorderColor(s.Palette.Border),
			)).Children(func() {
				for _, vm := range []struct {
					id    int
					label string
				}{{0, "逐核波形"}, {1, "总体趋势"}} {
					m := vm
					isAct := func() bool { return a.cpuViewMode.Get() == m.id }
					ui.Button(m.label).Style(s.Of(
						s.Height(22), s.Padding(0, 10), s.Radius(4),
						s.FontSize(11), s.FontWeight(s.Medium),
						s.Cursor(s.CursorPointer), s.BorderWidth(0),
						s.Background(func() s.Color {
							if isAct() {
								return a.th().SurfaceHover
							}
							return s.Transparent
						}),
						s.TextColor(func() s.Color {
							if isAct() {
								return a.th().Text
							}
							return a.th().TextMuted
						}),
						s.Hover(s.Background(s.Palette.SurfaceHover), s.TextColor(s.Palette.Text)),
						smoothHover(),
					)).OnClick(func() {
						a.cpuViewMode.Set(m.id)
					})
				}
			})
			// Clickable live IntelMSR throttle status pill -> Diagnostics page
			ui.Row().Style(s.Of(
				s.Height(24), s.Padding(0, 10), s.Radius(999), s.Gap(6), s.Align(s.Center),
				s.Cursor(s.CursorPointer),
				s.Background(func() s.Color {
					t := a.th()
					if !a.throttleAvailable.Get() {
						return t.SurfaceSubtle
					}
					if a.throttleActive.Get() {
						return t.DangerSoft
					}
					return t.SuccessSoft
				}),
				s.BorderWidth(1),
				s.BorderColor(func() s.Color {
					t := a.th()
					if !a.throttleAvailable.Get() {
						return t.Border
					}
					if a.throttleActive.Get() {
						return t.DangerBdr
					}
					return t.SuccessBdr
				}),
				s.Hover(s.BorderColor(s.Palette.BorderStrong)),
				smoothHover(),
			)).OnClick(func() {
				a.nav.Set(pageIDDiag)
			}).Children(func() {
				ui.Box().Style(s.Of(s.Width(6), s.Height(6), s.Radius(3), s.Shrink(0), s.Background(func() s.Color {
					t := a.th()
					if !a.throttleAvailable.Get() {
						return t.TextDim
					}
					if a.throttleActive.Get() {
						return t.Danger
					}
					return t.Success
				})))
				ui.Text(a.throttleSummaryStr).Style(s.Of(s.FontSize(11), s.FontWeight(s.Medium), s.SingleLine(true), s.TextColor(func() s.Color {
					t := a.th()
					if !a.throttleAvailable.Get() {
						return t.TextMuted
					}
					if a.throttleActive.Get() {
						return t.Danger
					}
					return t.Success
				})))
				ui.Text("↗").Style(s.Of(s.FontSize(10), s.TextColor(a.col(func(t Theme) s.Color { return t.TextDim }))))
			})
			ui.Spacer()
			ui.Text(a.cpuModelStr).Style(s.Of(s.FontSize(12.5), s.TextColor(a.col(func(t Theme) s.Color { return t.TextMuted }))))
		})

		ui.Show(func() bool { return a.cpuViewMode.Get() == 0 }, func() {
			ui.Column().Style(s.Of(s.Width(s.Fill), s.Gap(8))).Children(func() {
				renderCoreGrid(a.th, a.cores)
				ui.Row().Style(s.Of(s.Width(s.Fill), s.Align(s.Center), s.Gap(16))).Children(func() {
					ui.Row().Style(s.Of(s.Align(s.Center), s.Gap(6))).Children(func() {
						ui.Box().Style(s.Of(s.Width(10), s.Height(2.5), s.Radius(1), s.Background(s.Palette.Accent)))
						ui.Text("性能核").Style(s.Of(s.FontSize(10.5), s.TextColor(s.Palette.TextMuted)))
					})
					ui.Row().Style(s.Of(s.Align(s.Center), s.Gap(6))).Children(func() {
						ui.Box().Style(s.Of(s.Width(10), s.Height(2.5), s.Radius(1), s.Background(a.col(func(t Theme) s.Color { return t.ECore }))))
						ui.Text("能效核").Style(s.Of(s.FontSize(10.5), s.TextColor(s.Palette.TextMuted)))
					})
					ui.Spacer()
					ui.Text(a.coreSummaryStr).Style(s.Of(s.FontSize(10.5), s.TextColor(a.col(func(t Theme) s.Color { return t.TextDim }))))
				})
			})
		}, func() {
			renderDetailAreaChart(a.th, a.cpuSpark, 100, "%", func(t Theme) s.Color { return t.Accent }, 296)
		})

		// Exact Argus 2x5 open stat grid
		ui.Box().Style(s.Of(s.Width(s.Fill), s.Padding(6, 0, 2, 0), s.Columns(s.Repeat(5, s.Fr(1))), s.GapY(12), s.GapX(16))).Children(func() {
			a.openStatCell("利用率", a.cpuUtilNum.Get, "%")
			a.openStatCell("速度", a.cpuSpeedNum.Get, "GHz")
			a.openStatCell("性能核频率", a.pCoreFreqNum.Get, "GHz")
			a.openStatCell("能效核频率", a.eCoreFreqNum.Get, "GHz")
			a.openStatCell("温度", a.cpuTempNum.Get, "°C")

			a.openStatCell("功耗", a.cpuPowerNum.Get, "W")
			a.openStatCell("进程", a.procOnlyStr.Get, "")
			a.openStatCell("线程", a.threadOnlyStr.Get, "")
			a.openStatCell("句柄", a.handleOnlyStr.Get, "")
			a.openStatCell("正常运行时间", a.uptimeClockStr.Get, "")
		})

		a.hairlineDivider()

		// Open 2-column hardware specification table (matches Argus bottom spec table)
		ui.Row().Style(s.Of(s.Width(s.Fill), s.Gap(24))).Children(func() {
			ui.Column().Style(s.Of(s.Grow(1), s.MinWidth(0), s.Gap(4))).Children(func() {
				a.specRow("基准速度", a.cpuBaseMHzStr.Get)
				a.specRow("内核", a.cpuCoresSpecStr.Get)
				a.specRow("逻辑处理器", a.cpuThreadsSpec.Get)
				a.specRow("单核频率范围", a.cpuMinMaxMHzStr.Get)
				a.specRow("核心电压 / 倍频", a.cpuVcoreStr.Get)
				a.specRow("Windows 频限", a.cpuMhzLimitStr.Get)
			})
			ui.Column().Style(s.Of(s.Grow(1), s.MinWidth(0), s.Gap(4))).Children(func() {
				a.specRow("功耗墙 (MSR)", a.cpuMSRPLSpecStr.Get)
				a.specRow("功耗墙 (BIOS)", a.cpuBIOSPLSpecStr.Get)
				a.specRow("主板与 EC", a.capsSummary.Get)
				a.specRow("高温保护阈值", a.panicSpecStr.Get)
				a.specRow("温度墙 (TjMax)", a.cpuTjMaxStr.Get)
				a.specRow("限频历史标志", a.throttleLoggedStr.Get)
			})
		})
	})
}

func (a *App) perfViewMemory() {
	ui.Column().Style(s.Of(s.Width(s.Fill), s.Gap(16), pageTransition())).Children(func() {
		ui.Row().Style(s.Of(s.Width(s.Fill), s.Align(s.Center), s.Gap(12))).Children(func() {
			ui.Text("内存").Style(s.Of(s.FontSize(24), s.FontWeight(s.Medium), s.TextColor(s.Palette.Text)))
			ui.Spacer()
			ui.Text(a.memTotalSpecStr).Style(s.Of(s.FontSize(12.5), s.TextColor(a.col(func(t Theme) s.Color { return t.TextMuted }))))
			ui.Button("释放系统工作集").Style(a.softBtnStyle(
				func(t Theme) s.Color { return t.SuccessSoft },
				func(t Theme) s.Color { return t.SuccessBdr },
				func(t Theme) s.Color { return t.Success },
			)).OnClick(func() {
				go func() {
					msg := a.svc.TrimMemory(true)
					a.postRefreshAndToast(msg)
				}()
			})
		})

		renderDetailAreaChart(a.th, a.memSpark, 100, "%", func(t Theme) s.Color { return t.ECore }, 236)

		// Clean segmented memory composition bar
		usedAnim := ui.AnimateTo(a.memRatio.Get, ui.Smooth)
		cacheAnim := ui.AnimateTo(a.memCacheRatio.Get, ui.Smooth)
		ui.Column().Style(s.Of(s.Width(s.Fill), s.Gap(6))).Children(func() {
			ui.Box().Style(s.Of(s.Width(s.Fill), s.Height(10))).Draw(func(p *ui.Painter, r ui.Rect) {
				t := a.th()
				p.Fill(r, t.ChartBg, 5)
				p.Border(r, t.Border, 1, 5)
				ur := max(float32(0), min(float32(1), usedAnim.Get()))
				cr := max(float32(0), min(1-ur, cacheAnim.Get()))
				p.Clip(r, 5, func() {
					if ur > 0 {
						p.Fill(ui.Rect{X: r.X, Y: r.Y, W: r.W * ur, H: r.H}, t.ECore, 0)
					}
					if cr > 0 {
						p.Fill(ui.Rect{X: r.X + r.W*ur, Y: r.Y, W: r.W * cr, H: r.H}, colorAlpha(t.Accent, 0.72), 0)
					}
				})
			})
			ui.Row().Style(s.Of(s.Gap(16), s.Align(s.Center))).Children(func() {
				ui.Text("● 正在使用").Style(s.Of(s.FontSize(10.5), s.TextColor(a.col(func(t Theme) s.Color { return t.ECore }))))
				ui.Text("● 系统缓存").Style(s.Of(s.FontSize(10.5), s.TextColor(a.col(func(t Theme) s.Color { return t.Accent }))))
				ui.Text("● 空闲可用").Style(s.Of(s.FontSize(10.5), s.TextColor(a.col(func(t Theme) s.Color { return t.TextDim }))))
			})
		})

		ui.Box().Style(s.Of(s.Width(s.Fill), s.Columns(s.Repeat(4, s.Fr(1))), s.GapY(16), s.GapX(16))).Children(func() {
			a.openStatCell("使用中", a.memUsedNum.Get, "GB")
			a.openStatCell("可用", a.memAvailNum.Get, "GB")
			a.openStatCell("已提交", a.memCommitNum.Get, "GB")
			a.openStatCell("已缓存", a.memCacheNum.Get, "GB")

			a.openStatCell("分页缓冲池", a.kernelPagedOnlyStr.Get, "MB")
			a.openStatCell("非分页缓冲池", a.kernelNonPagedStr.Get, "MB")
			a.openStatCell("占用率", a.memPctNum.Get, "%")
			a.openStatCell("控制台占用", func() string { return strings.TrimSuffix(a.selfMemValStr.Get(), " MB") }, "MB")
		})

		a.hairlineDivider()

		ui.Row().Style(s.Of(s.Width(s.Fill), s.Gap(24))).Children(func() {
			ui.Column().Style(s.Of(s.Grow(1), s.MinWidth(0), s.Gap(4))).Children(func() {
				a.specRow("物理内存", a.memStr.Get)
				a.specRow("提交限额", a.memCommitStr.Get)
			})
			ui.Column().Style(s.Of(s.Grow(1), s.MinWidth(0), s.Gap(4))).Children(func() {
				a.specRow("内核缓冲池", a.memKernelStr.Get)
				a.specRow("系统运行时间", a.uptimeClockStr.Get)
			})
		})
	})
}

func (a *App) perfViewGPU() {
	ui.Column().Style(s.Of(s.Width(s.Fill), s.Gap(16), pageTransition())).Children(func() {
		ui.Row().Style(s.Of(s.Width(s.Fill), s.Align(s.Center), s.Gap(12))).Children(func() {
			ui.Text("GPU 0").Style(s.Of(s.FontSize(24), s.FontWeight(s.Medium), s.TextColor(s.Palette.Text)))
			a.muxStatusPill()
			ui.Spacer()
			ui.Text(a.gpuModelStr).Style(s.Of(s.FontSize(12.5), s.TextColor(a.col(func(t Theme) s.Color { return t.TextMuted }))))
		})

		renderDetailAreaChart(a.th, a.gpuSpark, 100, "%", func(t Theme) s.Color { return t.GPU }, 256)

		ui.Box().Style(s.Of(s.Width(s.Fill), s.Columns(s.Repeat(4, s.Fr(1))), s.GapY(16), s.GapX(16))).Children(func() {
			a.openStatCell("GPU 占用", a.gpuUtilNum.Get, "%")
			a.openStatCell("核心温度", a.gpuTempNum.Get, "°C")
			a.openStatCell("实时功耗", a.gpuPowerNum.Get, "W")
			a.openStatCell("核心频率", a.gpuClkNum.Get, "MHz")

			a.openStatCell("显存频率", a.gpuMemClkNum.Get, "MHz")
			a.openStatCell("显存占用", func() string { return strings.Split(a.gpuVRAMStr.Get(), " /")[0] }, "GB")
			a.openStatCell("GPU 风扇", a.gpuFanNum.Get, "RPM")
			a.openStatCell("风扇占比", a.gpuFanPctNum.Get, "%")
		})

		a.hairlineDivider()

		ui.Row().Style(s.Of(s.Width(s.Fill), s.Gap(24))).Children(func() {
			ui.Column().Style(s.Of(s.Grow(1), s.MinWidth(0), s.Gap(4))).Children(func() {
				a.specRow("显存总量", a.gpuVRAMStr.Get)
				a.specRow("功耗墙范围", a.gpuPLRange.Get)
			})
			ui.Column().Style(s.Of(s.Grow(1), s.MinWidth(0), s.Gap(4))).Children(func() {
				a.specRow("输出模式", a.displayModeShortStr.Get)
				a.specRow("高温保护阈值", a.panicSpecStr.Get)
			})
		})
	})
}

func (a *App) perfViewFans() {
	ui.Column().Style(s.Of(s.Width(s.Fill), s.Gap(16), pageTransition())).Children(func() {
		ui.Row().Style(s.Of(s.Width(s.Fill), s.Align(s.Center), s.Gap(12))).Children(func() {
			ui.Text("双风扇").Style(s.Of(s.FontSize(24), s.FontWeight(s.Medium), s.TextColor(s.Palette.Text)))
			ui.Button("编辑曲线 →").Style(a.secondaryBtnStyle()).OnClick(func() {
				a.nav.Set(pageIDCooling)
			})
			ui.Spacer()
			a.fanBoostToggleBtn(false)
		})

		ui.Column().Style(s.Of(s.Width(s.Fill), s.Gap(8))).Children(func() {
			renderDualAreaChart(a.th, a.fanSpark, a.fan2Spark, 100, func(t Theme) s.Color { return t.Success }, func(t Theme) s.Color { return t.Warn }, 248)
			ui.Row().Style(s.Of(s.Gap(18), s.Align(s.Center))).Children(func() {
				ui.Text("— CPU 风扇 (满转 5400 RPM)").Style(s.Of(s.FontSize(10.5), s.TextColor(a.col(func(t Theme) s.Color { return t.Success }))))
				ui.Text("— GPU 风扇 (满转 5200 RPM)").Style(s.Of(s.FontSize(10.5), s.TextColor(a.col(func(t Theme) s.Color { return t.Warn }))))
			})
		})

		ui.Box().Style(s.Of(s.Width(s.Fill), s.Columns(s.Repeat(4, s.Fr(1))), s.GapY(16), s.GapX(16))).Children(func() {
			a.openStatCell("CPU 转速", a.cpuFanNum.Get, "RPM")
			a.openStatCell("CPU 占比", a.cpuFanPctNum.Get, "%")
			a.openStatCell("GPU 转速", a.gpuFanNum.Get, "RPM")
			a.openStatCell("GPU 占比", a.gpuFanPctNum.Get, "%")

			a.openStatCell("当前调速模式", a.fanModeShortStr.Get, "")
			a.openStatCell("控风引擎", a.engineLabel.Get, "")
			a.openStatCell("强冷状态", func() string {
				if a.boostActive.Get() {
					return "运行中"
				}
				return "待机"
			}, "")
			a.openStatCell("CPU / GPU 温度", func() string { return a.cpuTempNum.Get() + " / " + a.gpuTempNum.Get() }, "°C")
		})

		a.hairlineDivider()

		ui.Row().Style(s.Of(s.Width(s.Fill), s.Gap(24))).Children(func() {
			ui.Column().Style(s.Of(s.Grow(1), s.MinWidth(0), s.Gap(4))).Children(func() {
				a.specRow("CPU 状态", a.cpuFanFooterL.Get)
				a.specRow("EC 固件", a.capsSummary.Get)
			})
			ui.Column().Style(s.Of(s.Grow(1), s.MinWidth(0), s.Gap(4))).Children(func() {
				a.specRow("GPU 状态", a.gpuFanFooterL.Get)
				a.specRow("高温释放阈值", a.panicSpecStr.Get)
			})
		})
	})
}

func (a *App) modeCardButton(mode int, title, desc string, softFn, colFn func(Theme) s.Color) {
	active := func() bool { return a.powerMode.Get() == mode }
	ui.Column().Style(s.Of(
		s.Grow(1),
		s.MinWidth(0),
		s.Padding(12, 14),
		s.Gap(6),
		s.Radius(10),
		s.Cursor(s.CursorPointer),
		s.BorderWidth(func() float32 {
			if active() {
				return 1.5
			}
			return 1
		}),
		s.Background(func() s.Color {
			if active() {
				return softFn(a.th())
			}
			return a.th().SurfaceAlt
		}),
		s.BorderColor(func() s.Color {
			if active() {
				return colFn(a.th())
			}
			return a.th().Border
		}),
		s.Hover(s.Background(s.Palette.SurfaceHover), s.BorderColor(s.Palette.BorderStrong)),
	)).OnClick(func() {
		a.powerMode.Set(mode)
		go func() {
			msg := a.svc.SetPowerMode(mode)
			a.postRefreshAndToast(msg)
		}()
	}).Children(func() {
		ui.Row().Style(s.Of(s.Width(s.Fill), s.Align(s.Center), s.Gap(6))).Children(func() {
			ui.Text(title).Style(s.Of(
				s.FontSize(14),
				s.FontWeight(s.Bold),
				s.TextColor(func() s.Color {
					if active() {
						return colFn(a.th())
					}
					return a.th().Text
				}),
			))
			ui.Spacer()
			ui.Box().Style(s.Of(
				s.Width(8), s.Height(8), s.Radius(4), s.Shrink(0),
				s.Background(func() s.Color {
					if active() {
						return colFn(a.th())
					}
					return a.th().Border
				}),
			))
		})
		ui.Text(desc).Style(s.Of(s.FontSize(11), s.SingleLine(true), s.TextColor(s.Palette.TextMuted)))
	})
}

// ---------------------------------------------------------------------------
// 2. Cooling & Fan Curves (风扇与曲线)
// ---------------------------------------------------------------------------
func (a *App) pageCooling() {
	modeSeg := ui.NewSignal(0)
	switch a.svc.ConfigSnapshot().ControlMode {
	case controller.ControlModeTarget:
		modeSeg.Set(1)
	case controller.ControlModeManual:
		modeSeg.Set(2)
	}
	watchChange(modeSeg.Get, func(idx int) {
		m := controller.ControlModeCurve
		label := "曲线模式"
		if idx == 1 {
			m = controller.ControlModeTarget
			label = "目标温度"
		} else if idx == 2 {
			m = controller.ControlModeManual
			label = "手动定速"
		}
		_ = a.svc.ApplyConfig(func(c *config.Config) { c.ControlMode = m })
		if a.boostActive.Peek() {
			a.boostActive.Set(false)
			go func() {
				_ = a.svc.SetFanBoost(false)
				a.postRefreshAndToast("已切换至 " + label + "（已自动关闭强冷）")
			}()
			return
		}
		a.toastMsg("风扇控制模式已切换为: " + label)
	})

	watchChange(a.boostAtMax.Get, func(on bool) {
		_ = a.svc.ApplyConfig(func(c *config.Config) { c.BoostAtMax = on })
		a.toastMsg(map[bool]string{true: "已开启高挡位自动强冷 (≥95% 置位 EC[0xC3].b0 FANM)", false: "已关闭高挡位自动强冷"}[on])
	})
	watchChange(a.turboBoost.Get, func(on bool) {
		_ = a.svc.ApplyConfig(func(c *config.Config) { c.TurboLinkBoost = on })
		a.toastMsg(map[bool]string{true: "狂暴模式将同步触发强冷满速", false: "已取消狂暴模式强冷联动"}[on])
	})

	newPresetName := ui.NewSignal("")
	showAdd := ui.NewSignal(false)

	ui.Column().Style(s.Of(s.Width(s.Fill), s.Gap(16))).Children(func() {
		a.dryRunBanner()

		// Control mode + real Max-Fan Boost + reactive preset bar
		a.card(s.Of(s.Width(s.Fill), s.Gap(12)), func() {
			ui.Row().Style(s.Of(s.Width(s.Fill), s.Align(s.Center), s.Gap(10), s.Wrap(true))).Children(func() {
				ui.Segmented(modeSeg, "曲线模式", "目标温度", "手动定速").Label("风扇控制模式")
				ui.Spacer()
				a.fanBoostToggleBtn(false)
				ui.Button("交还 BIOS 自动").Style(a.softBtnStyle(
					func(t Theme) s.Color { return t.WarnSoft },
					func(t Theme) s.Color { return t.WarnBdr },
					func(t Theme) s.Color { return t.Warn },
				)).OnClick(func() {
					go func() {
						a.svc.ReleaseFans("用户点击：交还 BIOS 原厂曲线")
						a.postUI(func() {
							a.boostActive.Set(false)
							a.refreshSnapshot()
							a.toastMsg("已关闭强冷并释放风扇控制权至 BIOS")
						})
					}()
				})
			})

			// Honest hardware explanation strip + Boost toggles (subtle matte styling)
			ui.Column().Style(s.Of(
				s.Width(s.Fill), s.Padding(10, 12), s.Radius(6), s.Gap(8),
				s.Background(a.col(func(t Theme) s.Color { return t.SurfaceSubtle })),
				s.BorderWidth(1), s.BorderColor(s.Palette.Border),
			)).Children(func() {
				ui.Text("SQ111 / P006B0 逆向实锤：EC[0x2C/0x2D] 为 0–100% 闭环目标转速（Fan1=目标×54 RPM，Fan2=目标×52 RPM），低温下也能主动拉高转速；一键强冷直接原子置位 EC[0xC3].b0 (FANM)，已彻底屏蔽误报过热的 EC[0xD6]。").Style(s.Of(s.FontSize(11), s.TextColor(s.Palette.Text)))
				ui.Row().Style(s.Of(s.Width(s.Fill), s.Gap(24), s.Align(s.Center), s.Wrap(true))).Children(func() {
					ui.Row().Style(s.Of(s.Align(s.Center), s.Gap(8))).Children(func() {
						ui.Switch(a.boostAtMax, "").Label("高挡位自动触发强冷")
						ui.Text("高挡位 / 100% 自动触发强冷提速").Style(s.Of(s.FontSize(12), s.TextColor(s.Palette.Text)))
					})
					ui.Row().Style(s.Of(s.Align(s.Center), s.Gap(8))).Children(func() {
						ui.Switch(a.turboBoost, "").Label("狂暴模式联动强冷")
						ui.Text("切换狂暴模式时同步拉满强冷").Style(s.Of(s.FontSize(12), s.TextColor(s.Palette.Text)))
					})
				})
				ui.Row().Style(s.Of(s.Width(s.Fill), s.Gap(6), s.Align(s.Center), s.Wrap(true))).Children(func() {
					ui.Text("强冷转速上限").Style(s.Of(s.FontSize(11.5), s.TextColor(s.Palette.TextMuted), s.Padding(0, 4, 0, 0)))
					for _, opt := range []struct {
						pct int
						lbl string
					}{
						{70, "70% 安静"},
						{80, "80% 均衡"},
						{85, "85%"},
						{90, "90%"},
						{100, "100% 硬件满转"},
					} {
						pVal, pLbl := opt.pct, opt.lbl
						ui.Button(pLbl).Style(a.chipStyle(func() bool { return a.boostMaxSpeed.Get() == pVal })).OnClick(func() {
							a.boostMaxSpeed.Set(pVal)
							go func() {
								msg := a.svc.SetBoostMaxSpeed(pVal)
								a.postRefreshAndToast(msg)
							}()
						})
					}
					ui.Spacer()
					ui.Text(func() string {
						p := a.boostMaxSpeed.Get()
						if p >= 100 {
							return "原子置位 EC[0xC3].b0 FANM 满转"
						}
						return fmt.Sprintf("强冷保底 %d%% (≈%d/%d RPM)，高温曲线更高时自动取最高直至满转", p, p*54, p*52)
					}).Style(s.Of(s.FontSize(10.5), s.TextColor(a.col(func(t Theme) s.Color { return t.TextDim }))))
				})
				ui.Row().Style(s.Of(s.Width(s.Fill), s.Gap(6), s.Align(s.Center), s.Wrap(true))).Children(func() {
					ui.Text("强冷自动关闭").Style(s.Of(s.FontSize(11.5), s.TextColor(s.Palette.TextMuted), s.Padding(0, 4, 0, 0)))
					for _, opt := range []struct {
						key string
						lbl string
					}{
						{"off", "手动关闭"},
						{"3m", "3 分钟"},
						{"5m", "5 分钟 (默认)"},
						{"10m", "10 分钟"},
						{"temp50", "≤50°C 自动停"},
						{"temp55", "≤55°C 自动停"},
					} {
						ok, ol := opt.key, opt.lbl
						ui.Button(ol).Style(a.chipStyle(func() bool { return a.boostAutoOff.Get() == ok })).OnClick(func() {
							a.boostAutoOff.Set(ok)
							_ = a.svc.ApplyConfig(func(c *config.Config) { c.BoostAutoOff = ok })
							a.refreshSnapshot()
							a.toastMsg("强冷自动关闭已设为: " + ol)
						})
					}
					ui.Spacer()
					ui.Text("切换办公/游戏模式或切换曲线方案时自动退出强冷").Style(s.Of(s.FontSize(10.5), s.TextColor(a.col(func(t Theme) s.Color { return t.TextDim }))))
				})
			})

			ui.Row().Style(s.Of(s.Width(s.Fill), s.Align(s.Center), s.Gap(8), s.Wrap(true))).Children(func() {
				ui.Text("曲线方案").Style(s.Of(s.FontSize(12), s.TextColor(s.Palette.TextMuted)))
				ui.For(a.presetList, func(p presetEntry) string { return p.Key }, func(p presetEntry) {
					pk, plabel := p.Key, p.Label
					ui.Button(plabel).Style(a.chipStyle(func() bool { return a.activePreset.Get() == pk })).OnClick(func() {
						a.applyCurvePreset(pk, plabel, modeSeg)
					})
				})
				ui.Spacer()
				ui.Button("还原默认").Style(a.secondaryBtnStyle()).OnClick(func() {
					a.resetCurrentPreset()
				})
				ui.Button("保存至当前").Style(a.softBtnStyle(
					func(t Theme) s.Color { return t.AccentSoft },
					func(t Theme) s.Color { return t.AccentBorder },
					func(t Theme) s.Color { return t.Accent },
				)).OnClick(func() {
					k := a.activePreset.Get()
					label := k
					if p, ok := a.svc.ConfigSnapshot().Presets[k]; ok && p.Label != "" {
						label = p.Label
					}
					_ = a.svc.ApplyConfig(func(c *config.Config) { config.SavePreset(c, k) })
					a.toastMsg("已将当前曲线保存至方案: " + label)
				})
				ui.Button("+ 新建方案").Style(a.chipStyle(showAdd.Get)).OnClick(func() {
					showAdd.Set(!showAdd.Get())
				})
			})

			ui.Show(showAdd.Get, func() {
				ui.Row().Style(s.Of(
					s.Width(s.Fill), s.Padding(10, 12), s.Radius(10),
					s.Gap(8), s.Align(s.Center),
					s.Background(a.surfaceAltBg),
					s.BorderWidth(1), s.BorderColor(s.Palette.Border),
				)).Children(func() {
					ui.TextInput(newPresetName).Placeholder("输入自定义方案名称…").Style(s.Width(220))
					ui.PrimaryButton("创建").Style(s.Height(30)).OnClick(func() {
						name := strings.TrimSpace(newPresetName.Get())
						if name == "" {
							return
						}
						var created string
						_ = a.svc.ApplyConfig(func(c *config.Config) { created, _ = config.AddPreset(c, name) })
						if created != "" {
							a.activePreset.Set(created)
							a.refreshPresetList()
							newPresetName.Set("")
							showAdd.Set(false)
							a.toastMsg("已创建自定义方案: " + name)
						}
					})
					ui.Button("删除当前").Style(a.softBtnStyle(
						func(t Theme) s.Color { return t.DangerSoft },
						func(t Theme) s.Color { return t.DangerBdr },
						func(t Theme) s.Color { return t.Danger },
					)).OnClick(func() {
						k := a.activePreset.Get()
						if !config.IsBuiltin(k) {
							_ = a.svc.ApplyConfig(func(c *config.Config) { config.DeletePreset(c, k) })
							a.activePreset.Set(a.svc.ConfigSnapshot().ActivePreset)
							a.curve.Set(a.svc.ConfigSnapshot().Curve)
							a.syncCurveNodes()
							a.refreshPresetList()
							a.toastMsg("已删除自定义方案")
						} else {
							a.toastMsg("内置方案不可删除")
						}
					})
				})
			})
		})

		// Interactive multi-node curve editor (3..12 nodes)
		a.card(s.Of(s.Width(s.Fill), s.Gap(12)), func() {
			ui.Row().Style(s.Of(s.Width(s.Fill), s.Align(s.Center), s.Gap(8), s.Wrap(true))).Children(func() {
				ui.Column().Style(s.Gap(1)).Children(func() {
					ui.Row().Style(s.Of(s.Align(s.Center), s.Gap(8))).Children(func() {
						ui.Text("风扇曲线编辑器").Style(s.Of(s.FontSize(14), s.FontWeight(s.Bold), s.TextColor(s.Palette.Text)))
						ui.Box().Style(s.Of(
							s.Padding(2, 8), s.Radius(999),
							s.Background(a.col(func(t Theme) s.Color { return t.AccentSoft })),
							s.BorderWidth(1), s.BorderColor(a.col(func(t Theme) s.Color { return t.AccentBorder })),
						)).Children(func() {
							ui.Text(func() string {
								return fmt.Sprintf("%d / %d 节点", len(a.curve.Get()), controller.MaxCurvePoints)
							}).Style(s.Of(s.FontSize(10.5), s.FontWeight(s.Bold), s.TextColor(s.Palette.Accent)))
						})
					})
					ui.Text("拖动节点微调 · 点击画布空白处加点 · 右键节点删除（支持 3–12 个节点）").Style(s.Of(s.FontSize(11), s.TextColor(a.col(func(t Theme) s.Color { return t.TextDim }))))
				})
				ui.Spacer()
				ui.Button("+ 添加节点").Style(a.softBtnStyle(
					func(t Theme) s.Color { return t.AccentSoft },
					func(t Theme) s.Color { return t.AccentBorder },
					func(t Theme) s.Color { return t.Accent },
				)).OnClick(func() {
					a.addCurveNode()
				})
				ui.Button("重置当前曲线").Style(a.secondaryBtnStyle()).OnClick(func() {
					a.resetCurrentPreset()
				})
			})

			// One-click upgrade prompt when user's persisted config still holds an older <8-node curve
			ui.Show(func() bool { return len(a.curve.Get()) < 8 }, func() {
				ui.Row().Style(s.Of(
					s.Width(s.Fill), s.Padding(9, 12), s.Radius(8), s.Gap(8), s.Align(s.Center), s.Wrap(true),
					s.Background(a.col(func(t Theme) s.Color { return t.AccentSoft })),
					s.BorderWidth(1), s.BorderColor(a.col(func(t Theme) s.Color { return t.AccentBorder })),
				)).Children(func() {
					ui.Text(func() string {
						return fmt.Sprintf("当前保存的旧曲线仅含 %d 个节点，可一键升级为更平滑的多节点曲线", len(a.curve.Get()))
					}).Style(s.Of(s.FontSize(11.5), s.FontWeight(s.Medium), s.TextColor(s.Palette.Text)))
					ui.Spacer()
					ui.Button("升级 8 节点均衡").Style(a.secondaryBtnStyle()).OnClick(func() {
						a.applyCurvePreset("balanced", "均衡曲线", modeSeg)
					})
					ui.Button("切换 10 节点精细").Style(a.secondaryBtnStyle()).OnClick(func() {
						a.applyCurvePreset("fine10", "10 节点精细", modeSeg)
					})
					ui.Button("切换 12 节点极细").Style(a.secondaryBtnStyle()).OnClick(func() {
						a.applyCurvePreset("ultra12", "12 节点极细", modeSeg)
					})
				})
			})

			ui.Row().Style(s.Of(s.Width(s.Fill), s.Align(s.Center), s.Gap(6), s.Wrap(true))).Children(func() {
				ui.Text("测温策略").Style(s.Of(s.FontSize(12), s.TextColor(s.Palette.TextMuted)))
				shortLabels := map[string]string{
					"weighted": "加权",
					"max":      "取最大",
					"cpu":      "仅 CPU",
					"gpu":      "仅 GPU",
				}
				for _, st := range controller.Strategies {
					sk := st.Key
					sl := shortLabels[sk]
					if sl == "" {
						sl = st.Label
					}
					ui.Button(sl).Style(a.chipStyle(func() bool { return a.strategy.Get() == sk })).OnClick(func() {
						a.strategy.Set(sk)
						_ = a.svc.ApplyConfig(func(c *config.Config) { c.Strategy = sk })
						a.toastMsg("温度合成策略: " + st.Label)
					})
				}
			})

			renderCurveCanvas(a.th, a.curve, a.selectedCurveIdx, a.liveTargetTemp, a.hasLiveTemp,
				func() bool { return modeSeg.Get() != 0 },
				func(pts []controller.Point) {
					a.syncCurveNodes()
					_ = a.svc.ApplyConfig(func(c *config.Config) { c.Curve = pts })
					a.toastMsg(fmt.Sprintf("曲线已保存 (%d 节点) 并下发至控制器", len(pts)))
				})

			// Dynamic 4-column node editor grid (3..12 nodes)
			ui.Box().Style(s.Of(
				s.Width(s.Fill),
				s.Columns(s.Repeat(4, s.Fr(1))),
				s.Gap(8),
			)).Children(func() {
				ui.For(a.curveNodes, func(n curveNodeItem) string { return fmt.Sprintf("%d", n.Idx) }, func(n curveNodeItem) {
					idx := n.Idx
					isSel := func() bool { return a.selectedCurveIdx.Get() == idx }
					ui.Column().Style(s.Of(
						s.MinWidth(0),
						s.Padding(9, 10),
						s.Radius(9),
						s.Gap(5),
						s.Background(func() s.Color {
							if isSel() {
								return a.th().AccentSoft
							}
							return a.surfaceAltBg()
						}),
						s.BorderWidth(1),
						s.BorderColor(func() s.Color {
							if isSel() {
								return a.th().AccentBorder
							}
							return a.th().Border
						}),
						smoothHover(),
					)).OnClick(func() {
						a.selectedCurveIdx.Set(idx)
					}).Children(func() {
						ui.Row().Style(s.Of(s.Width(s.Fill), s.Align(s.Center))).Children(func() {
							ui.Text(fmt.Sprintf("节点 %d", idx+1)).Style(s.Of(s.FontSize(10), s.TextColor(a.col(func(t Theme) s.Color { return t.TextDim }))))
							ui.Spacer()
							ui.Show(func() bool { return len(a.curve.Get()) > controller.MinCurvePoints }, func() {
								ui.Button("×").Style(s.Of(
									s.Width(18), s.Height(18), s.Padding(0), s.Radius(4),
									s.FontSize(11), s.Background(s.Transparent), s.BorderWidth(0),
									s.TextColor(a.col(func(t Theme) s.Color { return t.TextDim })),
									s.Hover(s.Background(s.Palette.SurfaceHover), s.TextColor(s.Palette.Danger)),
									s.Cursor(s.CursorPointer),
								)).OnClick(func() {
									a.deleteCurveNode(idx)
								})
							})
						})
						ui.Row().Style(s.Of(s.Width(s.Fill), s.Align(s.Center), s.Gap(4))).Children(func() {
							ui.Text(func() string {
								pts := a.curve.Get()
								if idx < len(pts) {
									return fmt.Sprintf("%.0f°C → %.0f%%", pts[idx][0], pts[idx][1])
								}
								return "--"
							}).Style(s.Of(s.FontSize(12), s.FontWeight(s.Bold), s.Font(MonoFont), s.SingleLine(true), s.TextColor(s.Palette.Text)))
							ui.Spacer()
							ui.Text(func() string {
								pts := a.curve.Get()
								if idx < len(pts) {
									rpm := int(pts[idx][1]) * (controller.Fan1MaxRPM / 100)
									return fmt.Sprintf("≈%d", rpm)
								}
								return ""
							}).Style(s.Of(s.FontSize(9.5), s.Font(MonoFont), s.SingleLine(true), s.TextColor(a.col(func(t Theme) s.Color { return t.TextDim }))))
						})
						ui.Row().Style(s.Of(s.Gap(4))).Children(func() {
							ui.Button("-°").Style(a.miniBtnStyle()).OnClick(func() { a.nudgeCurvePoint(idx, -1, 0) })
							ui.Button("+°").Style(a.miniBtnStyle()).OnClick(func() { a.nudgeCurvePoint(idx, 1, 0) })
							ui.Button("-%").Style(a.miniBtnStyle()).OnClick(func() { a.nudgeCurvePoint(idx, 0, -5) })
							ui.Button("+%").Style(a.miniBtnStyle()).OnClick(func() { a.nudgeCurvePoint(idx, 0, 5) })
						})
					})
				})
			})
		})

		// Mode-specific decks
		ui.Show(func() bool { return modeSeg.Get() == 1 }, func() {
			a.card(s.Of(s.Width(s.Fill), s.Gap(10)), func() {
				ui.Text("目标温度闭环参数").Style(s.Of(s.FontSize(14), s.FontWeight(s.Bold), s.TextColor(s.Palette.Text)))
				ui.Text("基于比例律、死区与速率限制动态调节闭环目标转速").Style(s.Of(s.FontSize(11), s.TextColor(a.col(func(t Theme) s.Color { return t.TextDim }))))
				a.sliderRow("目标温度", "°C", a.targetTemp, 40, 90, 0, func(v float64) {
					_ = a.svc.ApplyConfig(func(c *config.Config) { c.Target.Temp = v })
				})
				a.sliderRow("滞回死区", "°C", a.targetHyst, 1, 10, 0, func(v float64) {
					_ = a.svc.ApplyConfig(func(c *config.Config) { c.Target.Hysteresis = v })
				})
				a.sliderRow("比例系数 KP", "", a.targetKP, 1, 15, 1, func(v float64) {
					_ = a.svc.ApplyConfig(func(c *config.Config) { c.Target.KP = v })
				})
				a.sliderRow("最低转速", "%", a.targetMin, 0, 100, 0, func(v float64) {
					_ = a.svc.ApplyConfig(func(c *config.Config) { c.Target.Min = int(v) })
				})
			})
		})

		ui.Show(func() bool { return modeSeg.Get() == 2 }, func() {
			a.card(s.Of(s.Width(s.Fill), s.Gap(12)), func() {
				ui.Text("手动定速控制（闭环目标转速）").Style(s.Of(s.FontSize(14), s.FontWeight(s.Bold), s.TextColor(s.Palette.Text)))
				ui.Text("0–94% 通过 EC[0x2C/0x2D] 直接设定双风扇闭环目标转速（低温同样可拉高）；设到 95–100% 且开启自动强冷时原子置位 EC[0xC3].b0 (FANM)").Style(s.Of(s.FontSize(11), s.TextColor(a.col(func(t Theme) s.Color { return t.TextDim }))))
				a.sliderRow("目标百分比", "%", a.manualSpeed, 0, 100, 0, func(v float64) {
					_ = a.svc.ApplyConfig(func(c *config.Config) { c.ManualSpeed = int(v) })
				})
				ui.Text(func() string {
					sp := int(a.manualSpeed.Get())
					return fmt.Sprintf("预计闭环转速：CPU 风扇 ≈ %d RPM · GPU 风扇 ≈ %d RPM", sp*54, sp*52)
				}).Style(s.Of(s.FontSize(11.5), s.TextColor(s.Palette.Accent)))
				ui.Row().Style(s.Of(s.Gap(8), s.Align(s.Center), s.Wrap(true))).Children(func() {
					ui.Text("快捷定速").Style(s.Of(s.FontSize(12), s.TextColor(s.Palette.TextMuted)))
					for _, q := range []struct {
						val float64
						lbl string
					}{
						{0, "0% 停转"},
						{35, "35% 静音"},
						{60, "60% 均衡"},
						{80, "80% 强风"},
						{100, "100% 满速强冷"},
					} {
						val, lbl := q.val, q.lbl
						ui.Button(lbl).Style(a.chipStyle(func() bool { return int(a.manualSpeed.Get()) == int(val) })).OnClick(func() {
							a.manualSpeed.Set(val)
							_ = a.svc.ApplyConfig(func(c *config.Config) { c.ManualSpeed = int(val) })
						})
					}
				})
			})
		})

		// Polling / fan tuning frequencies
		a.card(s.Of(s.Width(s.Fill), s.Gap(10)), func() {
			ui.Text("采样与调速频率").Style(s.Of(s.FontSize(14), s.FontWeight(s.Bold), s.TextColor(s.Palette.Text)))
			ui.Text("实时生效，可按静音稳定性与响应速度微调").Style(s.Of(s.FontSize(11), s.TextColor(a.col(func(t Theme) s.Color { return t.TextDim }))))
			a.sliderRow("采样间隔", "ms", a.pollMS, 250, 5000, 0, func(v float64) {
				_ = a.svc.ApplyConfig(func(c *config.Config) { c.PollIntervalMS = int(v) })
			})
			a.sliderRow("平滑采样点数", "次", a.samplesCnt, 1, 12, 0, func(v float64) {
				_ = a.svc.ApplyConfig(func(c *config.Config) { c.SamplesPerCycle = int(v) })
			})
			a.sliderRow("EC 心跳回写", "s", a.hbSec, 5, 60, 0, func(v float64) {
				_ = a.svc.ApplyConfig(func(c *config.Config) { c.HeartbeatSec = int(v) })
			})
			a.sliderRow("温差滞回", "°C", a.hystTemp, 0.5, 5.0, 1, func(v float64) {
				_ = a.svc.ApplyConfig(func(c *config.Config) { c.HysteresisTemp = v })
			})
		})
	})
}

// ---------------------------------------------------------------------------
// 3. Lighting & Backlight (only mounted when caps.HasRGBKeyboard == true)
// ---------------------------------------------------------------------------
func (a *App) pageLighting() {
	swatches := []struct {
		name string
		hex  string
	}{
		{"极光青", "#22D3EE"},
		{"星云蓝", "#60A5FA"},
		{"电光紫", "#8B94FF"},
		{"翡翠绿", "#10B981"},
		{"琥珀橙", "#F59E0B"},
		{"绯红", "#F43F5E"},
		{"纯白", "#FFFFFF"},
		{"熄灭", "#000000"},
	}

	ui.Column().Style(s.Of(s.Width(s.Fill), s.Gap(16))).Children(func() {
		a.card(s.Of(s.Width(s.Fill), s.Gap(14)), func() {
			ui.Row().Style(s.Of(s.Width(s.Fill), s.Align(s.Center))).Children(func() {
				ui.Column().Style(s.Gap(1)).Children(func() {
					ui.Text("键盘背光与分区灯效").Style(s.Of(s.FontSize(14), s.FontWeight(s.Bold), s.TextColor(s.Palette.Text)))
					ui.Text("底层接口 WMI 0x0100 · 支持读取状态与多区色彩下发").Style(s.Of(s.FontSize(11), s.TextColor(a.col(func(t Theme) s.Color { return t.TextDim }))))
				})
				ui.Spacer()
				ui.Text(a.ledStatus).Style(s.Of(s.FontSize(11), s.TextColor(s.Palette.TextMuted)))
			})

			ui.Row().Style(s.Of(s.Width(s.Fill), s.Gap(12), s.Align(s.Center), s.Wrap(true))).Children(func() {
				ui.Segmented(a.zoneSeg, "全区", "左区 A", "中区 B", "右区 C").Label("灯光区域")
				ui.ColorWell(a.ledColor)
				ui.Spacer()
				ui.Button("读取当前状态").Style(a.secondaryBtnStyle()).OnClick(func() {
					go func() {
						ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
						defer cancel()
						buf, err := a.svc.GMWMI.ReadLED(ctx)
						if err != nil {
							a.toastMsg("读取 LED 失败: " + err.Error())
							return
						}
						a.toastMsg(fmt.Sprintf("LED 状态: a0=0x%04X a1=0x%04X a2=0x%08X", buf.A0(), buf.A1(), buf.A2()))
					}()
				})
				ui.PrimaryButton("应用颜色").Style(s.Height(30)).OnClick(func() {
					c := a.ledColor.Get()
					r, g, b := colorRGB(c)
					br := uint32(a.ledBright.Get())
					data32 := (br << 24) | (uint32(r) << 16) | (uint32(g) << 8) | uint32(b)
					zone := uint32(a.zoneSeg.Get())
					go func() {
						ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
						defer cancel()
						_, err := a.svc.GMWMI.SetLED(ctx, zone, data32)
						if err != nil {
							a.toastMsg("写入 LED 失败: " + err.Error())
							return
						}
						a.toastMsg(fmt.Sprintf("已下发灯效至区域 %d", zone))
					}()
				})
			})

			a.sliderRow("亮度 / 强度", "%", a.ledBright, 0, 100, 0, nil)

			ui.Row().Style(s.Of(s.Gap(8), s.Align(s.Center), s.Wrap(true))).Children(func() {
				ui.Text("灯效模式").Style(s.Of(s.FontSize(12), s.TextColor(s.Palette.TextMuted), s.Width(64)))
				for _, lm := range []struct {
					v int
					l string
				}{{0, "关闭"}, {1, "常亮"}, {3, "呼吸"}, {6, "炫彩循环"}, {7, "氛围"}} {
					m := lm
					ui.Button(m.l).Style(a.chipStyle(func() bool { return a.ledMode.Get() == m.v })).OnClick(func() {
						a.ledMode.Set(m.v)
						zone := uint32(a.zoneSeg.Get())
						modeVal, modeLbl := uint32(m.v), m.l
						go func() {
							ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
							defer cancel()
							data32 := modeVal << 24
							_, err := a.svc.GMWMI.SetLED(ctx, zone, data32)
							if err != nil {
								a.toastMsg("写入灯效失败: " + err.Error())
							} else {
								a.toastMsg("已发送灯效模式: " + modeLbl)
							}
						}()
					})
				}
			})

			ui.Row().Style(s.Of(s.Gap(10), s.Align(s.Center), s.Wrap(true))).Children(func() {
				ui.Text("快捷色板").Style(s.Of(s.FontSize(12), s.TextColor(s.Palette.TextMuted), s.Width(64)))
				for _, sw := range swatches {
					col := s.Hex(sw.hex)
					label := sw.name
					selected := func() bool {
						cur := a.ledColor.Get()
						return cur.R == col.R && cur.G == col.G && cur.B == col.B
					}
					ui.Row().Style(s.Of(
						s.Padding(4, 10, 4, 6),
						s.Radius(999),
						s.Gap(6),
						s.Align(s.Center),
						s.Cursor(s.CursorPointer),
						s.BorderWidth(1),
						s.Background(func() s.Color {
							if selected() {
								return a.th().AccentSoft
							}
							return a.th().SurfaceAlt
						}),
						s.BorderColor(func() s.Color {
							if selected() {
								return a.th().Accent
							}
							return a.th().Border
						}),
						s.Hover(s.Background(s.Palette.SurfaceHover)),
					)).OnClick(func() {
						a.ledColor.Set(col)
					}).Children(func() {
						ui.Box().Style(s.Of(
							s.Width(16), s.Height(16), s.Radius(8),
							s.Background(col),
							s.BorderWidth(1),
							s.BorderColor(s.Palette.BorderStrong),
						))
						ui.Text(label).Style(s.Of(s.FontSize(11), s.TextColor(s.Palette.Text)))
					})
				}
			})
		})
	})
}

// ---------------------------------------------------------------------------
// 4. Platform & Hardware (性能与硬件)
// ---------------------------------------------------------------------------
func (a *App) pagePlatform() {
	ui.Column().Style(s.Of(s.Width(s.Fill), s.Gap(16))).Children(func() {
		ui.Segmented(a.platformTab, "性能与功耗", "硬件开关").FillEqually().Label("性能与硬件分类")

		// Sub-tab 0: Performance, GPU Power & Windows Power Plans
		ui.Show(func() bool { return a.platformTab.Get() == 0 }, func() {
			ui.Column().Style(s.Of(s.Width(s.Fill), s.Gap(16))).Children(func() {
				// Live frequency, wattage & Tau time-window summary bar
				a.card(s.Of(s.Width(s.Fill), s.Padding(14, 16)), func() {
					ui.Row().Style(s.Of(s.Width(s.Fill), s.Align(s.Stretch))).Children(func() {
						platMetric := func(dotCol func(Theme) s.Color, title string, mainFn, subFn func() string, withDiv bool) {
							if withDiv {
								ui.Box().Style(s.Of(s.Width(1), s.MarginX(14), s.Background(a.col(func(t Theme) s.Color { return t.Divider }))))
							}
							ui.Column().Style(s.Of(s.Grow(1), s.MinWidth(0), s.Gap(3))).Children(func() {
								ui.Row().Style(s.Of(s.Align(s.Center), s.Gap(6))).Children(func() {
									ui.Box().Style(s.Of(s.Width(6), s.Height(6), s.Radius(3), s.Background(a.col(dotCol))))
									ui.Text(title).Style(s.Of(s.FontSize(11), s.TextColor(a.col(func(t Theme) s.Color { return t.TextMuted }))))
								})
								ui.Text(mainFn).Style(s.Of(s.FontSize(17), s.Font(MonoFont), s.FontWeight(s.Bold), s.SingleLine(true), s.TextColor(s.Palette.Text)))
								ui.Text(subFn).Style(s.Of(s.FontSize(10.5), s.SingleLine(true), s.TextColor(a.col(func(t Theme) s.Color { return t.TextDim }))))
							})
						}
						platMetric(func(t Theme) s.Color { return t.Accent }, "CPU 频率与功耗",
							func() string { return a.cpuFooterL.Get() + " · " + a.cpuPowerWStr.Get() },
							func() string { return "P核 " + a.pCoreFreqStr.Get() + " / E核 " + a.eCoreFreqStr.Get() },
							false)
						platMetric(func(t Theme) s.Color { return t.ECore }, "功耗墙与时间窗",
							func() string { return a.cpuMSRPLSpecStr.Get() },
							func() string { return "Tau 时间窗口 " + a.cpuTauStr.Get() },
							true)
						platMetric(func(t Theme) s.Color { return t.GPU }, "GPU 频率与功耗",
							func() string { return a.gpuClkNum.Get() + " MHz · " + a.gpuPowerWStr.Get() },
							func() string { return "显存频率 " + a.gpuMemClkNum.Get() + " MHz" },
							true)
						platMetric(func(t Theme) s.Color { return t.Success }, "当前调度模式",
							func() string { return powerModeName(a.powerMode.Get()) + "模式" },
							func() string {
								if lbl := strings.TrimSpace(a.powerPlanLabel.Get()); lbl != "" {
									return a.powerModeBadge.Get() + " · " + lbl
								}
								return a.powerModeBadge.Get()
							},
							true)
					})
				})

				// CPU Frequency & Power Policy
				a.card(s.Of(s.Width(s.Fill), s.Gap(12)), func() {
					ui.Row().Style(s.Of(s.Width(s.Fill), s.Align(s.Center))).Children(func() {
						ui.Column().Style(s.Gap(1)).Children(func() {
							ui.Text("CPU 频率与睿频策略").Style(s.Of(s.FontSize(14), s.FontWeight(s.Bold), s.TextColor(s.Palette.Text)))
							ui.Text("通过 Windows 原生电源策略调整，免驱动立即生效").Style(s.Of(s.FontSize(11), s.TextColor(a.col(func(t Theme) s.Color { return t.TextDim }))))
						})
						ui.Spacer()
						ui.PrimaryButton("应用 CPU 策略").Style(s.Height(30)).OnClick(func() {
							mx, mn, ep := int(a.cpuMaxSig.Get()), int(a.cpuMinSig.Get()), int(a.eppSig.Get())
							go func() {
								if err := powerctl.SetCPUMaxPct(mx); err != nil {
									a.toastMsg(err.Error())
									return
								}
								_ = powerctl.SetCPUMinPct(mn)
								_ = powerctl.SetEPP(ep)
								a.svc.RefreshPlatformInfo()
								a.toastMsg(fmt.Sprintf("已应用 CPU 策略: %d%%–%d%% · EPP %d", mn, mx, ep))
							}()
						})
					})

					a.sliderRow("最大处理器状态", "%", a.cpuMaxSig, 20, 100, 0, nil)
					a.sliderRow("最小处理器状态", "%", a.cpuMinSig, 5, 100, 0, nil)
					a.sliderRow("能效偏好 (0 性能 / 100 省电)", "", a.eppSig, 0, 100, 0, nil)

					ui.Row().Style(s.Of(s.Width(s.Fill), s.Gap(8), s.Align(s.Center), s.Wrap(true))).Children(func() {
						ui.Text("睿频模式").Style(s.Of(s.FontSize(12), s.TextColor(s.Palette.TextMuted), s.Width(72)))
						for _, bm := range []struct {
							id  int
							lbl string
						}{{0, "禁用睿频"}, {1, "启用睿频"}, {2, "积极睿频"}, {4, "高效积极"}} {
							m := bm
							ui.Button(m.lbl).Style(a.chipStyle(func() bool { return a.boostMode.Get() == m.id })).OnClick(func() {
								a.boostMode.Set(m.id)
								go func() {
									if err := powerctl.SetBoostMode(m.id); err != nil {
										a.toastMsg(err.Error())
										return
									}
									a.toastMsg("已切换睿频模式: " + m.lbl)
								}()
							})
						}
					})

					ui.Row().Style(s.Of(s.Width(s.Fill), s.Gap(8), s.Align(s.Center), s.Wrap(true))).Children(func() {
						ui.Text("PCIe 节能").Style(s.Of(s.FontSize(12), s.TextColor(s.Palette.TextMuted), s.Width(72)))
						for _, am := range []struct {
							id  int
							lbl string
						}{{0, "关闭"}, {1, "中等省电"}, {2, "最大省电"}} {
							m := am
							ui.Button(m.lbl).Style(a.chipStyle(func() bool { return a.aspmMode.Get() == m.id })).OnClick(func() {
								a.aspmMode.Set(m.id)
								go func() {
									if err := powerctl.SetASPM(m.id); err != nil {
										a.toastMsg(err.Error())
										return
									}
									a.toastMsg("已设置 PCIe 节能: " + m.lbl)
								}()
							})
						}
					})
				})

				// Real CPU PL1/PL2/Tau Power Limits via PawnIO IntelMSR / IntelMCHBAR
				a.card(s.Of(s.Width(s.Fill), s.Gap(12)), func() {
					ui.Column().Style(s.Gap(1)).Children(func() {
						ui.Text("CPU 真实功耗墙（PawnIO IntelMSR PL1 / PL2 / Tau）").Style(s.Of(s.FontSize(14), s.FontWeight(s.Bold), s.TextColor(s.Palette.Text)))
						ui.Text(a.cpuPowerStr).Style(s.Of(s.FontSize(11), s.SingleLine(true), s.TextColor(a.col(func(t Theme) s.Color { return t.TextDim }))))
					})
					a.sliderRow("长时功耗上限 (PL1)", "W", a.cpuPL1Sig, 15, 65, 0, nil)
					a.sliderRow("短时功耗上限 (PL2)", "W", a.cpuPL2Sig, 30, 115, 0, nil)
					ui.Row().Style(s.Of(s.Gap(8), s.Align(s.Center), s.Wrap(true))).Children(func() {
						ui.Text("PL1 时间窗口 (Tau)").Style(s.Of(s.FontSize(12), s.TextColor(s.Palette.TextMuted), s.Width(132)))
						for _, tw := range []struct {
							sec float64
							lbl string
						}{
							{8, "8 秒"},
							{16, "16 秒"},
							{28, "28 秒 (默认)"},
							{56, "56 秒"},
						} {
							secVal, lbl := tw.sec, tw.lbl
							ui.Button(lbl).Style(a.chipStyle(func() bool {
								return int(a.cpuTauSig.Get()) == int(secVal)
							})).OnClick(func() {
								a.cpuTauSig.Set(secVal)
								a.cpuTauStr.Set(fmt.Sprintf("%.0f s", secVal))
							})
						}
					})
					ui.Row().Style(s.Of(s.Gap(8), s.Align(s.Center), s.Wrap(true))).Children(func() {
						ui.Text("APMD 预设").Style(s.Of(s.FontSize(12), s.TextColor(s.Palette.TextMuted), s.Width(132)))
						for _, pp := range []struct {
							lbl string
							pl1 int
							pl2 int
						}{
							{"办公 35/80W", 35, 80},
							{"游戏 45/80W", 45, 80},
							{"狂暴 65/115W", 65, 115},
						} {
							lbl, p1, p2 := pp.lbl, pp.pl1, pp.pl2
							ui.Button(lbl).Style(a.chipStyle(func() bool {
								return int(a.cpuPL1Sig.Get()) == p1 && int(a.cpuPL2Sig.Get()) == p2
							})).OnClick(func() {
								a.cpuPL1Sig.Set(float64(p1))
								a.cpuPL2Sig.Set(float64(p2))
								tau := a.cpuTauSig.Get()
								go func() {
									a.toastMsg(a.svc.SetCPUPowerLimitsWithTau(p1, p2, tau))
								}()
							})
						}
					})
					ui.Row().Style(s.Of(s.Gap(8), s.Align(s.Center), s.Wrap(true))).Children(func() {
						ui.PrimaryButton("应用 CPU 功耗墙").Style(s.Height(30)).OnClick(func() {
							p1, p2, tau := int(a.cpuPL1Sig.Get()), int(a.cpuPL2Sig.Get()), a.cpuTauSig.Get()
							go func() {
								a.toastMsg(a.svc.SetCPUPowerLimitsWithTau(p1, p2, tau))
							}()
						})
						ui.Button("恢复 BIOS 默认").Style(a.secondaryBtnStyle()).OnClick(func() {
							go func() {
								a.toastMsg(a.svc.RestoreCPUPowerLimits())
							}()
						})
					})
				})

				// NVIDIA RTX 4060 Power Limit & Clock Lock
				a.card(s.Of(s.Width(s.Fill), s.Gap(12)), func() {
					ui.Column().Style(s.Gap(1)).Children(func() {
						ui.Text("NVIDIA 显卡功耗墙与锁频").Style(s.Of(s.FontSize(14), s.FontWeight(s.Bold), s.TextColor(s.Palette.Text)))
						ui.Text(a.gpuCapsStr).Style(s.Of(s.FontSize(11), s.SingleLine(true), s.TextColor(a.col(func(t Theme) s.Color { return t.TextDim }))))
					})
					a.sliderRow("目标功耗上限", "W", a.gpuPL, 15, 105, 0, nil)
					a.sliderRow("核心频率上限", "MHz", a.gpuMaxClk, 400, 3105, 0, nil)
					ui.Row().Style(s.Of(s.Gap(8), s.Align(s.Center), s.Wrap(true))).Children(func() {
						ui.PrimaryButton("应用功耗墙").Style(s.Height(30)).OnClick(func() {
							w := int(a.gpuPL.Get())
							go func() {
								if err := gpuclk.SetPowerLimitW(w); err != nil {
									a.toastMsg(err.Error())
									return
								}
								a.svc.RefreshPlatformInfo()
								a.toastMsg(fmt.Sprintf("已设置显卡功耗上限为 %d W", w))
							}()
						})
						ui.Button("锁定频率上限").Style(a.secondaryBtnStyle()).OnClick(func() {
							mx := int(a.gpuMaxClk.Get())
							go func() {
								if err := gpuclk.LockCoreClock(210, mx); err != nil {
									a.toastMsg(err.Error())
									return
								}
								a.toastMsg(fmt.Sprintf("已锁定显卡频率上限为 %d MHz", mx))
							}()
						})
						ui.Button("恢复默认频率").Style(a.secondaryBtnStyle()).OnClick(func() {
							go func() {
								if err := gpuclk.ResetCoreClock(); err != nil {
									a.toastMsg(err.Error())
									return
								}
								a.toastMsg("已恢复显卡默认动态频率")
							}()
						})
					})
				})

				// Reactive Windows Power Plans list
				a.card(s.Of(s.Width(s.Fill), s.Gap(10)), func() {
					ui.Row().Style(s.Of(s.Width(s.Fill), s.Align(s.Center))).Children(func() {
						ui.Column().Style(s.Gap(1)).Children(func() {
							ui.Text("Windows 电源方案").Style(s.Of(s.FontSize(14), s.FontWeight(s.Bold), s.TextColor(s.Palette.Text)))
							ui.Text("原生 Unicode 枚举，实时同步系统当前方案").Style(s.Of(s.FontSize(11), s.TextColor(a.col(func(t Theme) s.Color { return t.TextDim }))))
						})
						ui.Spacer()
						ui.Button("刷新列表").Style(a.secondaryBtnStyle()).OnClick(func() {
							go func() {
								a.svc.RefreshPlatformInfo()
								a.postRefreshAndToast("电源方案列表已刷新")
							}()
						})
					})

					ui.Column().Style(s.Of(s.Width(s.Fill), s.Gap(6))).Children(func() {
						ui.For(a.powerPlans, func(sc powerplan.Scheme) string { return sc.GUID }, func(scheme powerplan.Scheme) {
							ui.Row().Style(s.Of(
								s.Width(s.Fill),
								s.Padding(10, 14),
								s.Radius(10),
								s.Gap(12),
								s.Align(s.Center),
								s.Background(func() s.Color {
									if scheme.Active {
										return a.th().AccentSoft
									}
									return a.th().SurfaceAlt
								}),
								s.BorderWidth(1),
								s.BorderColor(func() s.Color {
									if scheme.Active {
										return a.th().AccentBorder
									}
									return a.th().Border
								}),
							)).Children(func() {
								ui.Column().Style(s.Of(s.Grow(1), s.MinWidth(0), s.Gap(2))).Children(func() {
									ui.Row().Style(s.Of(s.Align(s.Center), s.Gap(8))).Children(func() {
										ui.Text(scheme.Name).Style(s.Of(s.FontSize(13), s.FontWeight(s.Medium), s.SingleLine(true), s.TextColor(s.Palette.Text)))
										if scheme.Active {
											ui.Box().Style(s.Of(
												s.Padding(2, 8), s.Radius(999), s.Shrink(0),
												s.Background(a.col(func(t Theme) s.Color { return t.SuccessSoft })),
												s.BorderWidth(1), s.BorderColor(a.col(func(t Theme) s.Color { return t.SuccessBdr })),
											)).Children(func() {
												ui.Text("当前生效").Style(s.Of(s.FontSize(10), s.FontWeight(s.Bold), s.TextColor(a.col(func(t Theme) s.Color { return t.Success }))))
											})
										}
									})
									ui.Text(scheme.GUID).Style(s.Of(s.FontSize(10), s.Font(MonoFont), s.SingleLine(true), s.TextColor(a.col(func(t Theme) s.Color { return t.TextDim }))))
								})
								if scheme.Active {
									ui.Box().Style(s.Of(
										s.Width(72), s.Height(30), s.Radius(8), s.Shrink(0),
										s.Align(s.Center), s.Justify(s.Center),
										s.Background(a.col(func(t Theme) s.Color { return t.Surface })),
										s.BorderWidth(1), s.BorderColor(a.col(func(t Theme) s.Color { return t.AccentBorder })),
									)).Children(func() {
										ui.Text("已启用").Style(s.Of(s.FontSize(12), s.FontWeight(s.Medium), s.TextColor(s.Palette.Accent)))
									})
								} else {
									ui.Button("切换").Style(s.Of(a.secondaryBtnStyle(), s.Width(72), s.Shrink(0))).OnClick(func() {
										go func() {
											if err := powerplan.SetActive(scheme.GUID); err != nil {
												a.toastMsg("切换失败: " + err.Error())
												return
											}
											a.svc.RefreshPlatformInfo()
											a.postRefreshAndToast("已切换电源方案: " + scheme.Name)
										}()
									})
								}
							})
						})
					})
				})
			})
		})

		// Sub-tab 1: 100% REAL SQ111 Hardware Switches (MUX Hero, Touchpad, WinKey, Camera)
		ui.Show(func() bool { return a.platformTab.Get() == 1 }, func() {
			ui.Column().Style(s.Of(s.Width(s.Fill), s.Gap(16))).Children(func() {
				// 1. Full-width Hero Display MUX card
				a.card(s.Of(s.Width(s.Fill), s.Gap(14)), func() {
					ui.Row().Style(s.Of(s.Width(s.Fill), s.Align(s.Center), s.Gap(10), s.Wrap(true))).Children(func() {
						ui.Column().Style(s.Gap(2)).Children(func() {
							ui.Text("显卡输出模式 (Display MUX)").Style(s.Of(s.FontSize(15), s.FontWeight(s.Bold), s.TextColor(s.Palette.Text)))
							ui.Text("独显直连硬件开关 · WMI 0xFB00/0x0203 写入 BIOS Setup[0xC71]").Style(s.Of(s.FontSize(11.5), s.TextColor(a.col(func(t Theme) s.Color { return t.TextDim }))))
						})
						ui.Spacer()
						// Current HDMI indicator pill
						ui.Row().Style(s.Of(
							s.Height(26), s.Padding(0, 10), s.Radius(999), s.Gap(6), s.Align(s.Center),
							s.Background(func() s.Color {
								if a.hdmiPlugged.Get() {
									return a.th().SuccessSoft
								}
								return a.th().SurfaceSubtle
							}),
							s.BorderWidth(1),
							s.BorderColor(func() s.Color {
								if a.hdmiPlugged.Get() {
									return a.th().SuccessBdr
								}
								return a.th().Border
							}),
						)).Children(func() {
							ui.Box().Style(s.Of(s.Width(6), s.Height(6), s.Radius(3), s.Background(func() s.Color {
								if a.hdmiPlugged.Get() {
									return a.th().Success
								}
								return a.th().TextDim
							})))
							ui.Text(func() string {
								if a.hdmiPlugged.Get() {
									return "HDMI 已接入"
								}
								return "未接 HDMI"
							}).Style(s.Of(s.FontSize(11), s.TextColor(a.col(func(t Theme) s.Color { return t.TextMuted }))))
						})
						ui.Button("重新探测").Style(a.secondaryBtnStyle()).OnClick(func() {
							go func() {
								a.svc.RefreshPlatformInfo()
								a.postRefreshAndToast("已刷新显卡输出模式与硬件开关状态")
							}()
						})
					})

					ui.Row().Style(s.Of(s.Width(s.Fill), s.Gap(12))).Children(func() {
						a.muxModeCard(gmwmi.DisplayHybrid, "混合输出 (Hybrid)", "模式 1",
							"核显输出 + 独显按需渲染，兼顾办公静音与电池续航",
							func(t Theme) s.Color { return t.SuccessSoft },
							func(t Theme) s.Color { return t.Success })
						a.muxModeCard(gmwmi.DisplayDiscrete, "独显直连 (Discrete)", "模式 2",
							"RTX 4060 直连内屏，最低渲染延迟与满血游戏帧率",
							func(t Theme) s.Color { return t.AccentSoft },
							func(t Theme) s.Color { return t.Accent })
						a.muxModeCard(gmwmi.DisplayUMA, "纯核显 (UMA)", "模式 3",
							"关闭独显输出通道，极限低功耗与超长移动续航",
							func(t Theme) s.Color { return t.WarnSoft },
							func(t Theme) s.Color { return t.Warn })
					})

					ui.Row().Style(s.Of(s.Width(s.Fill), s.Align(s.Center), s.Gap(8))).Children(func() {
						ui.Text(a.displayModeStr).Style(s.Of(s.FontSize(11.5), s.TextColor(s.Palette.TextMuted)))
						ui.Spacer()
						ui.Text("切换后需重启电脑方可生效").Style(s.Of(s.FontSize(11), s.TextColor(a.col(func(t Theme) s.Color { return t.TextDim }))))
					})
				})

				ui.Row().Style(s.Of(s.Width(s.Fill), s.Gap(12))).Children(func() {
					// 2. Real Touchpad Hardware Switch (replaces unsupported HSR on SQ111!)
					a.card(s.Of(s.Grow(1), s.MinWidth(0), s.Gap(12)), func() {
						ui.Row().Style(s.Of(s.Width(s.Fill), s.Align(s.Center))).Children(func() {
							ui.Column().Style(s.Gap(2)).Children(func() {
								ui.Text("触控板硬件开关").Style(s.Of(s.FontSize(14), s.FontWeight(s.Bold), s.TextColor(s.Palette.Text)))
								ui.Text("WMI 0x0202 · 直写 EC TPON / TPOF").Style(s.Of(s.FontSize(11), s.TextColor(a.col(func(t Theme) s.Color { return t.TextDim }))))
							})
							ui.Spacer()
							ui.Text(func() string {
								if a.touchpadOn.Get() {
									return "已启用"
								}
								return "已禁用"
							}).Style(s.Of(s.FontSize(11), s.FontWeight(s.Bold), s.TextColor(func() s.Color {
								if a.touchpadOn.Get() {
									return a.th().Success
								}
								return a.th().Warn
							})))
						})
						ui.Text("硬件级启停笔记本触控板，打游戏防误触即时生效").Style(s.Of(s.FontSize(12), s.TextColor(s.Palette.TextMuted)))
						ui.Row().Style(s.Of(s.Gap(8))).Children(func() {
							ui.Button("启用触控板").Style(a.chipStyle(a.touchpadOn.Get)).OnClick(func() {
								go func() {
									msg := a.svc.SetTouchpad(true)
									a.postRefreshAndToast(msg)
								}()
							})
							ui.Button("禁用触控板").Style(a.chipStyle(func() bool { return !a.touchpadOn.Get() })).OnClick(func() {
								go func() {
									msg := a.svc.SetTouchpad(false)
									a.postRefreshAndToast(msg)
								}()
							})
						})
					})

					// 3. Fixed WinKey Lock (a2=0, a6=1/0 -> DWNK)
					a.card(s.Of(s.Grow(1), s.MinWidth(0), s.Gap(12)), func() {
						ui.Row().Style(s.Of(s.Width(s.Fill), s.Align(s.Center))).Children(func() {
							ui.Column().Style(s.Gap(2)).Children(func() {
								ui.Text("游戏 Win 键锁定").Style(s.Of(s.FontSize(14), s.FontWeight(s.Bold), s.TextColor(s.Palette.Text)))
								ui.Text("WMI 0x0200 (a2=0,a6=1/0) · EC[0x50].b0 DWNK").Style(s.Of(s.FontSize(11), s.TextColor(a.col(func(t Theme) s.Color { return t.TextDim }))))
							})
							ui.Spacer()
							ui.Text(func() string {
								if a.winKeyLock.Get() {
									return "已锁定"
								}
								return "已解锁"
							}).Style(s.Of(s.FontSize(11), s.FontWeight(s.Bold), s.TextColor(func() s.Color {
								if a.winKeyLock.Get() {
									return a.th().Warn
								}
								return a.th().Success
							})))
						})
						ui.Text("独立读写 EC[0x50].b0 (DWNK)，与强冷开关 EC[0xC3].b0 完全解耦").Style(s.Of(s.FontSize(12), s.TextColor(s.Palette.TextMuted)))
						ui.Row().Style(s.Of(s.Gap(8))).Children(func() {
							ui.Button("锁定 Win 键").Style(a.chipStyle(a.winKeyLock.Get)).OnClick(func() {
								go func() {
									msg := a.svc.SetWinKey(true)
									a.postRefreshAndToast(msg)
								}()
							})
							ui.Button("解锁 Win 键").Style(a.chipStyle(func() bool { return !a.winKeyLock.Get() })).OnClick(func() {
								go func() {
									msg := a.svc.SetWinKey(false)
									a.postRefreshAndToast(msg)
								}()
							})
						})
					})

				})

				ui.Row().Style(s.Of(s.Width(s.Fill), s.Gap(12))).Children(func() {
					// 4. Real Camera PnP switch
					a.card(s.Of(s.Grow(1), s.MinWidth(0), s.Gap(12)), func() {
						ui.Row().Style(s.Of(s.Width(s.Fill), s.Align(s.Center))).Children(func() {
							ui.Column().Style(s.Gap(2)).Children(func() {
								ui.Text("摄像头硬件开关").Style(s.Of(s.FontSize(14), s.FontWeight(s.Bold), s.TextColor(s.Palette.Text)))
								ui.Text("基于 PnP 设备启停（需要管理员权限）").Style(s.Of(s.FontSize(11), s.TextColor(a.col(func(t Theme) s.Color { return t.TextDim }))))
							})
							ui.Spacer()
							ui.Text(func() string {
								if a.cameraEnabled.Get() {
									return "已启用"
								}
								return "已禁用"
							}).Style(s.Of(s.FontSize(11), s.FontWeight(s.Bold), s.TextColor(func() s.Color {
								if a.cameraEnabled.Get() {
									return a.th().Success
								}
								return a.th().Warn
							})))
						})
						ui.Text(a.cameraStr).Style(s.Of(s.FontSize(11), s.Font(MonoFont), s.SingleLine(true), s.TextColor(s.Palette.TextMuted)))
						ui.Row().Style(s.Of(s.Gap(8))).Children(func() {
							ui.Button("启用摄像头").Style(a.chipStyle(a.cameraEnabled.Get)).OnClick(func() { a.toggleCamera(true) })
							ui.Button("禁用摄像头").Style(a.chipStyle(func() bool { return !a.cameraEnabled.Get() })).OnClick(func() { a.toggleCamera(false) })
						})
					})
				})

				// Only show HSR card when hardware actually reports SupportsHSR == true
				ui.Show(a.supportsHSR.Get, func() {
					a.card(s.Of(s.Width(s.Fill), s.Gap(10)), func() {
						ui.Text("HSR 高刷新率模式").Style(s.Of(s.FontSize(14), s.FontWeight(s.Bold), s.TextColor(s.Palette.Text)))
						ui.Text(a.hsrModeStr).Style(s.Of(s.FontSize(12), s.TextColor(s.Palette.TextMuted)))
						ui.Row().Style(s.Of(s.Gap(8))).Children(func() {
							ui.Button("关闭 HSR").Style(a.chipStyle(func() bool { return a.hsrModeVal.Get() == 0 })).OnClick(func() { a.setHSR(1) })
							ui.Button("开启 HSR").Style(a.chipStyle(func() bool { return a.hsrModeVal.Get() == 1 })).OnClick(func() { a.setHSR(2) })
						})
					})
				})

				// GMC_WMIEvent live feed
				a.card(s.Of(s.Width(s.Fill), s.Gap(10)), func() {
					ui.Text("热键与硬件事件流").Style(s.Of(s.FontSize(14), s.FontWeight(s.Bold), s.TextColor(s.Palette.Text)))
					ui.Text("实时监听 GMC_WMIEvent 广播的 Fn 快捷键与状态变化").Style(s.Of(s.FontSize(11), s.TextColor(a.col(func(t Theme) s.Color { return t.TextDim }))))
					a.monoBox(a.eventsText, 100)
				})
			})
		})
	})
}

// ---------------------------------------------------------------------------
// 5. Engine & Diagnostics (引擎诊断)
// ---------------------------------------------------------------------------
func (a *App) pageDiagnostics() {
	ui.Column().Style(s.Of(s.Width(s.Fill), s.Gap(16))).Children(func() {
		// 1. One-click 6-point read-only hardware health check & report export
		a.card(s.Of(s.Width(s.Fill), s.Gap(10)), func() {
			ui.Row().Style(s.Of(s.Width(s.Fill), s.Align(s.Center), s.Gap(8), s.Wrap(true))).Children(func() {
				ui.Column().Style(s.Gap(1)).Children(func() {
					ui.Text("一键全面硬件体检").Style(s.Of(s.FontSize(14), s.FontWeight(s.Bold), s.TextColor(s.Palette.Text)))
					ui.Text(a.healthSummary).Style(s.Of(s.FontSize(11), s.TextColor(a.col(func(t Theme) s.Color { return t.TextDim }))))
				})
				ui.Spacer()
				ui.Button("导出诊断报告").Style(a.secondaryBtnStyle()).OnClick(func() {
					go func() {
						msg := a.svc.ExportDiagnosticsReport()
						a.postRefreshAndToast(msg)
					}()
				})
				ui.PrimaryButton("开始全面体检").Style(s.Height(30)).OnClick(func() {
					go func() {
						sum, checks := a.svc.RunFullHealthCheck()
						a.postUI(func() {
							a.healthSummary.Set(sum)
							a.healthChecks.Set(checks)
							a.toastMsg("全面体检完成: " + sum)
						})
					}()
				})
			})
			ui.Show(func() bool { return len(a.healthChecks.Get()) > 0 }, func() {
				ui.Box().Style(s.Of(s.Width(s.Fill), s.Columns(s.Repeat(2, s.Fr(1))), s.Gap(8))).Children(func() {
					ui.For(a.healthChecks, func(it app.HealthCheckItem) string { return it.Name }, func(it app.HealthCheckItem) {
						ui.Row().Style(s.Of(
							s.Padding(8, 10), s.Radius(6), s.Align(s.Center), s.Gap(8),
							s.Background(a.surfaceAltBg),
							s.BorderWidth(1), s.BorderColor(s.Palette.Border),
						)).Children(func() {
							ui.Box().Style(s.Of(s.Width(7), s.Height(7), s.Radius(4), s.Shrink(0), s.Background(func() s.Color {
								if it.OK {
									return a.th().Success
								}
								return a.th().Warn
							})))
							ui.Column().Style(s.Of(s.Grow(1), s.MinWidth(0), s.Gap(1))).Children(func() {
								ui.Row().Style(s.Of(s.Width(s.Fill), s.Align(s.Center))).Children(func() {
									ui.Text(it.Name).Style(s.Of(s.FontSize(11.5), s.FontWeight(s.Medium), s.TextColor(s.Palette.Text)))
									ui.Spacer()
									ui.Text(it.Status).Style(s.Of(s.FontSize(10.5), s.FontWeight(s.Bold), s.TextColor(func() s.Color {
										if it.OK {
											return a.th().Success
										}
										return a.th().Warn
									})))
								})
								ui.Text(it.Detail).Style(s.Of(s.FontSize(10.5), s.SingleLine(true), s.TextColor(a.col(func(t Theme) s.Color { return t.TextDim }))))
							})
						})
					})
				})
			})
		})

		// 2. Real-time IntelMSR CPU Throttle Reasons & Power Supply Card
		a.card(s.Of(s.Width(s.Fill), s.Gap(12)), func() {
			ui.Row().Style(s.Of(s.Width(s.Fill), s.Align(s.Center), s.Gap(8), s.Wrap(true))).Children(func() {
				ui.Column().Style(s.Gap(1)).Children(func() {
					ui.Text("CPU 实时限频原因与供电状态（IntelMSR 只读）").Style(s.Of(s.FontSize(14), s.FontWeight(s.Bold), s.TextColor(s.Palette.Text)))
					ui.Text("实时解码 0x19C / 0x1B1 / 0x1A2 / 0x198 与 Windows 适配器/电池供电状态").Style(s.Of(s.FontSize(11), s.TextColor(a.col(func(t Theme) s.Color { return t.TextDim }))))
				})
				ui.Spacer()
				// Live summary status pill
				ui.Row().Style(s.Of(
					s.Height(26), s.Padding(0, 10), s.Radius(999), s.Gap(6), s.Align(s.Center),
					s.Background(func() s.Color {
						t := a.th()
						if !a.throttleAvailable.Get() {
							return t.SurfaceSubtle
						}
						if a.throttleActive.Get() {
							return t.DangerSoft
						}
						return t.SuccessSoft
					}),
					s.BorderWidth(1),
					s.BorderColor(func() s.Color {
						t := a.th()
						if !a.throttleAvailable.Get() {
							return t.Border
						}
						if a.throttleActive.Get() {
							return t.DangerBdr
						}
						return t.SuccessBdr
					}),
				)).Children(func() {
					ui.Box().Style(s.Of(s.Width(6), s.Height(6), s.Radius(3), s.Shrink(0), s.Background(func() s.Color {
						t := a.th()
						if !a.throttleAvailable.Get() {
							return t.TextDim
						}
						if a.throttleActive.Get() {
							return t.Danger
						}
						return t.Success
					})))
					ui.Text(a.throttleSummaryStr).Style(s.Of(s.FontSize(11), s.FontWeight(s.Bold), s.SingleLine(true), s.TextColor(func() s.Color {
						t := a.th()
						if !a.throttleAvailable.Get() {
							return t.TextMuted
						}
						if a.throttleActive.Get() {
							return t.Danger
						}
						return t.Success
					})))
				})
				ui.Button("免拔电重刷功耗表").Style(a.softBtnStyle(
					func(t Theme) s.Color { return t.AccentSoft },
					func(t Theme) s.Color { return t.AccentBorder },
					func(t Theme) s.Color { return t.Accent },
				)).OnClick(func() {
					go func() {
						msg := a.svc.RefreshECPowerTable()
						a.postRefreshAndToast(msg)
					}()
				})
			})

			// Clean 3x2 throttle flag tile grid
			throttleTile := func(title, desc string, activeFn func() bool) {
				ui.Row().Style(s.Of(
					s.MinWidth(0), s.Padding(9, 11), s.Radius(8), s.Gap(9), s.Align(s.Center),
					s.Background(func() s.Color {
						t := a.th()
						if a.throttleAvailable.Get() && activeFn() {
							return t.DangerSoft
						}
						return t.SurfaceAlt
					}),
					s.BorderWidth(1),
					s.BorderColor(func() s.Color {
						t := a.th()
						if a.throttleAvailable.Get() && activeFn() {
							return t.DangerBdr
						}
						return t.Border
					}),
				)).Children(func() {
					ui.Box().Style(s.Of(s.Width(7), s.Height(7), s.Radius(4), s.Shrink(0), s.Background(func() s.Color {
						t := a.th()
						if !a.throttleAvailable.Get() {
							return t.TextDim
						}
						if activeFn() {
							return t.Danger
						}
						return t.Success
					})))
					ui.Column().Style(s.Of(s.Grow(1), s.MinWidth(0), s.Gap(1))).Children(func() {
						ui.Row().Style(s.Of(s.Width(s.Fill), s.Align(s.Center))).Children(func() {
							ui.Text(title).Style(s.Of(s.FontSize(11.5), s.FontWeight(s.Bold), s.SingleLine(true), s.TextColor(s.Palette.Text)))
							ui.Spacer()
							ui.Text(func() string {
								if !a.throttleAvailable.Get() {
									return "待读取"
								}
								if activeFn() {
									return "触发"
								}
								return "正常"
							}).Style(s.Of(s.FontSize(10.5), s.FontWeight(s.Bold), s.TextColor(func() s.Color {
								t := a.th()
								if !a.throttleAvailable.Get() {
									return t.TextDim
								}
								if activeFn() {
									return t.Danger
								}
								return t.Success
							})))
						})
						ui.Text(desc).Style(s.Of(s.FontSize(10.5), s.SingleLine(true), s.TextColor(a.col(func(t Theme) s.Color { return t.TextDim }))))
					})
				})
			}

			ui.Box().Style(s.Of(s.Width(s.Fill), s.Columns(s.Repeat(3, s.Fr(1))), s.Gap(8))).Children(func() {
				throttleTile("PROCHOT#", "EC 外部拉低 / BD PROCHOT", a.throttleProchot.Get)
				throttleTile("Thermal", "核心或封装触及温度墙", a.throttleThermal.Get)
				throttleTile("Power Limit", "PL1 / PL2 / PL4 功耗限制", a.throttlePower.Get)
				throttleTile("MCHBAR < 30W", "插电时 EC 功耗表锁死", a.throttleMCHBAR.Get)
				throttleTile("Current EDP", "供电电流墙 (IccMax)", a.throttleCurrent.Get)
				throttleTile("Cross-Domain", "核显/Ring 跨域限频", a.throttleCross.Get)
			})

			// Clean 2-col KV table
			ui.Box().Style(s.Of(s.Width(s.Fill), s.Columns(s.Repeat(2, s.Fr(1))), s.GapX(24), s.GapY(4))).Children(func() {
				thKV := func(k string, vFn func() string, mono bool, warnFn func() bool) {
					ui.Row().Style(s.Of(s.Width(s.Fill), s.Align(s.Center), s.Gap(8), s.Padding(3, 0), s.BorderWidth(0, 0, 1, 0), s.BorderColor(a.col(func(t Theme) s.Color { return t.Divider })))).Children(func() {
						ui.Text(k).Style(s.Of(s.FontSize(11.5), s.Shrink(0), s.TextColor(a.col(func(t Theme) s.Color { return t.TextMuted }))))
						st := s.Of(s.Grow(1), s.MinWidth(0), s.TextAlign(s.End), s.SingleLine(true), s.FontSize(11), s.FontWeight(s.Medium), s.TextColor(func() s.Color {
							if warnFn != nil && warnFn() {
								return a.th().Danger
							}
							return a.th().Text
						}))
						if mono {
							st = s.Of(st, s.Font(MonoFont))
						}
						ui.Text(vFn).Style(st)
					})
				}
				thKV("核心电压 / 硬件倍频", a.cpuVcoreStr.Get, true, nil)
				thKV("适配器 / 电池供电", a.powerSupplyDetailStr.Get, false, a.powerSupplyWarn.Get)
				thKV("温度墙 (TjMax / TCC)", a.cpuTjMaxStr.Get, true, nil)
				thKV("EC 供电预算 (0x34/0x35)", a.ecPowerBudgetStr.Get, true, nil)
				thKV("限频历史标志 (Sticky)", a.throttleLoggedStr.Get, false, nil)
				thKV("Windows 频率封顶", a.cpuMhzLimitStr.Get, true, nil)
				thKV("MSR 0x19C / 0x1B1", a.cpuMSRRaw1Str.Get, true, nil)
				thKV("MSR 0x1A2 / 0x198", a.cpuMSRRaw2Str.Get, true, nil)
			})
		})

		// 3. Real hardware capability truth matrix
		a.card(s.Of(s.Width(s.Fill), s.Gap(10)), func() {
			ui.Column().Style(s.Gap(2)).Children(func() {
				ui.Text("本机硬件能力实测矩阵").Style(s.Of(s.FontSize(14), s.FontWeight(s.Bold), s.TextColor(s.Palette.Text)))
				ui.Text(a.capsRaw).Style(s.Of(s.FontSize(11), s.TextColor(a.col(func(t Theme) s.Color { return t.TextDim }))))
			})
			a.capRow("EC 闭环转速控制 (0x2C/0x2D)", "已验证 · Fan1×54 / Fan2×52 RPM", true)
			a.capRow("EC 硬件强冷满速 (EC[0xC3].b0)", "已验证 · 已屏蔽危险 EC[0xD6]", true)
			a.capRow("性能模式 TDP 调度 (APMD/NPCF)", "支持 · 65/115W · 45/80W · 35/80W", true)
			a.capRow("CPU 真实功耗墙 (MSR 0x610)", "支持 · PawnIO IntelMSR", true)
			a.capRow("独显直连 MUX (0x0203)", "支持 · 1混合/2独显/3核显", true)
			a.capRow("触控板 / Win 键硬件开关", "支持 · TPON/TPOF + DWNK", true)
			ui.Row().Style(s.Of(s.Width(s.Fill), s.Align(s.Center), s.Padding(3, 0))).Children(func() {
				ui.Text("分区 RGB 键盘 (RGBK)").Style(s.Of(s.FontSize(12), s.TextColor(s.Palette.TextMuted)))
				ui.Spacer()
				ui.Text(func() string {
					if a.hasRGB.Get() {
						return "支持"
					}
					return "本机硬件无 RGB (model=48)"
				}).Style(s.Of(s.FontSize(12), s.FontWeight(s.Medium), s.TextColor(func() s.Color {
					if a.hasRGB.Get() {
						return a.th().Success
					}
					return a.th().TextDim
				})))
			})
			ui.Row().Style(s.Of(s.Width(s.Fill), s.Align(s.Center), s.Padding(3, 0))).Children(func() {
				ui.Text("HSR 双刷面板 (0x0204)").Style(s.Of(s.FontSize(12), s.TextColor(s.Palette.TextMuted)))
				ui.Spacer()
				ui.Text(func() string {
					if a.supportsHSR.Get() {
						return "支持"
					}
					return "本机面板不支持 (a4≠2)"
				}).Style(s.Of(s.FontSize(12), s.FontWeight(s.Medium), s.TextColor(func() s.Color {
					if a.supportsHSR.Get() {
						return a.th().Success
					}
					return a.th().TextDim
				})))
			})
		})

		// Engine switcher (removed fake RW_GMWMI 0x0205 fan writer!)
		a.card(s.Of(s.Width(s.Fill), s.Gap(12)), func() {
			ui.Text("读写引擎切换").Style(s.Of(s.FontSize(14), s.FontWeight(s.Bold), s.TextColor(s.Palette.Text)))
			ui.Row().Style(s.Of(s.Gap(8), s.Align(s.Center), s.Wrap(true))).Children(func() {
				ui.Text("风扇写入引擎").Style(s.Of(s.FontSize(12), s.TextColor(s.Palette.TextMuted), s.Width(84)))
				for _, pair := range [][2]string{
					{controller.EnginePawnIO, "PawnIO EC (硬件接管)"},
					{controller.EngineDryRun, "Dry-Run (只读预演)"},
				} {
					engKey, engLbl := pair[0], pair[1]
					ui.Button(engLbl).Style(a.chipStyle(func() bool { return a.writeEngine.Get() == engKey })).OnClick(func() {
						go func() {
							msg := a.svc.SwitchWriteEngine(engKey)
							eng := a.svc.ConfigSnapshot().WriteEngine
							a.postUI(func() {
								a.writeEngine.Set(eng)
								a.refreshSnapshot()
								a.toastMsg(msg)
							})
						}()
					})
				}
			})
			ui.Row().Style(s.Of(s.Gap(8), s.Align(s.Center), s.Wrap(true))).Children(func() {
				ui.Text("传感器读取源").Style(s.Of(s.FontSize(12), s.TextColor(s.Palette.TextMuted), s.Width(84)))
				for _, pair := range [][2]string{
					{controller.SensorAuto, "自动 (GMWMI+NVML)"},
					{controller.SensorGMWMI, "仅 GMWMI"},
					{controller.SensorLHM, "LHM 增强"},
					{controller.SensorPawnIO, "PawnIO EC"},
				} {
					sk, sl := pair[0], pair[1]
					ui.Button(sl).Style(a.chipStyle(func() bool { return a.sensorEngine.Get() == sk })).OnClick(func() {
						a.sensorEngine.Set(sk)
						_ = a.svc.ApplyConfig(func(c *config.Config) { c.SensorEngine = sk })
						a.toastMsg("传感器读取源已切换: " + sl)
					})
				}
			})
		})

		// RW_GMWMI read-only frame bench
		a.card(s.Of(s.Width(s.Fill), s.Gap(10)), func() {
			ui.Text("RW_GMWMI 32 字节帧只读测试台").Style(s.Of(s.FontSize(14), s.FontWeight(s.Bold), s.TextColor(s.Palette.Text)))
			ui.Row().Style(s.Of(s.Gap(6), s.Wrap(true))).Children(func() {
				for _, pr := range gmwmi.ReadOnlyPresets {
					preset := pr
					ui.Button(preset.Label).Style(a.secondaryBtnStyle()).OnClick(func() {
						go func() {
							res := a.svc.RunReadOnlyWMIPreset(preset)
							a.postRefreshAndToast(res)
						}()
					})
				}
			})
			ui.Column().Style(s.Of(
				s.Width(s.Fill), s.Padding(10, 12), s.Radius(8), s.Gap(4),
				s.Background(a.col(func(t Theme) s.Color { return t.SurfaceAlt })),
				s.BorderWidth(1), s.BorderColor(s.Palette.Border),
			)).Children(func() {
				ui.Text(a.wmiLastSum).Style(s.Of(s.FontSize(12), s.FontWeight(s.Medium), s.TextColor(s.Palette.Accent)))
				ui.Text(a.wmiLastHex).Style(s.Of(s.FontSize(11), s.Font(MonoFont), s.TextColor(a.col(func(t Theme) s.Color { return t.TextDim }))))
			})
		})

		// 3. Decoded EC Hidden Registers Panel (reads from live 256-byte snapshot)
		a.card(s.Of(s.Width(s.Fill), s.Gap(10)), func() {
			ui.Row().Style(s.Of(s.Width(s.Fill), s.Align(s.Center), s.Gap(8))).Children(func() {
				ui.Column().Style(s.Gap(1)).Children(func() {
					ui.Text("EC 隐藏寄存器实时解码面板").Style(s.Of(s.FontSize(14), s.FontWeight(s.Bold), s.TextColor(s.Palette.Text)))
					ui.Text(a.ecDiagSummary).Style(s.Of(s.FontSize(11), s.TextColor(a.col(func(t Theme) s.Color { return t.TextDim }))))
				})
				ui.Spacer()
				ui.PrimaryButton("实时抓取并解码").Style(s.Height(30)).OnClick(func() {
					go func() {
						msg := a.svc.CaptureECDump()
						a.postRefreshAndToast(msg)
					}()
				})
			})
			ui.Show(a.ecDiagHasData.Get, func() {
				ui.Box().Style(s.Of(s.Width(s.Fill), s.Columns(s.Repeat(2, s.Fr(1))), s.GapX(24), s.GapY(6))).Children(func() {
					diagKV := func(k string, vFn func() string, mono bool) {
						ui.Row().Style(s.Of(s.Width(s.Fill), s.Align(s.Center), s.Padding(3, 0), s.BorderWidth(0, 0, 1, 0), s.BorderColor(a.col(func(t Theme) s.Color { return t.Divider })))).Children(func() {
							ui.Text(k).Style(s.Of(s.FontSize(11.5), s.TextColor(a.col(func(t Theme) s.Color { return t.TextMuted }))))
							ui.Spacer()
							st := s.Of(s.FontSize(11.5), s.FontWeight(s.Medium), s.TextColor(s.Palette.Text))
							if mono {
								st = s.Of(st, s.Font(MonoFont))
							}
							ui.Text(vFn).Style(st)
						})
					}
					diagKV("EC 固件版本 (0xFA..0xFF)", func() string { return a.ecDecoded.Get().ECVersion }, true)
					diagKV("CPU / 主板热敏 TRTM (0x58/0x59)", func() string {
						d := a.ecDecoded.Get()
						return fmt.Sprintf("%d°C / %d°C", d.CPUTempC, d.TRTMTempC)
					}, true)
					diagKV("过热报警阈值 (0xD6 · 严禁写入)", func() string {
						v := a.ecDecoded.Get().TRTMOverheatThreshC
						if v == 0 {
							return "0°C (已禁用)"
						}
						return fmt.Sprintf("%d°C", v)
					}, false)
					diagKV("EC 功耗墙 ECL1 / ECL2 (0x34/0x35)", func() string {
						d := a.ecDecoded.Get()
						return fmt.Sprintf("%d W / %d W", d.ECL1W, d.ECL2W)
					}, true)
					diagKV("性能模式 APMD (0x95) / 强冷 FANM (0xC3.b0)", func() string {
						d := a.ecDecoded.Get()
						mode := powerModeName(int(d.APMD))
						boost := "关闭"
						if d.FanMaxBoost {
							boost = "开启"
						}
						return fmt.Sprintf("%s (%d) / %s", mode, d.APMD, boost)
					}, false)
					diagKV("双风扇目标与占空比 (0x2C/2D · 0x2E/2F)", func() string {
						d := a.ecDecoded.Get()
						return fmt.Sprintf("%d/%d%% · %d/%d%%", d.Fan1Target, d.Fan2Target, d.Fan1Duty, d.Fan2Duty)
					}, true)
					diagKV("双风扇转速 (0xB0..B3) / EPWM (0xB8)", func() string {
						d := a.ecDecoded.Get()
						return fmt.Sprintf("%d / %d RPM · 0x%02X", d.Fan1RPM, d.Fan2RPM, d.EPWM)
					}, true)
					diagKV("电池电量 (0xD0) / 型号 (0x70..0x82)", func() string {
						d := a.ecDecoded.Get()
						model := d.BatteryModel
						if model == "" {
							model = "--"
						}
						return fmt.Sprintf("%d%% · %s", d.BatteryPct, model)
					}, true)
					diagKV("Win 键锁 DWNK (0x50.b0) / 触控板 ENTP (0x5F.b3)", func() string {
						d := a.ecDecoded.Get()
						wk := "解锁"
						if d.WinKeyLocked {
							wk = "锁定"
						}
						tp := "禁用"
						if d.TouchpadEnabled {
							tp = "启用"
						}
						return wk + " / " + tp
					}, false)
				})
			})
		})

		// 4. Factory P006B0 12 Hidden Fan Tables Viewer (read-only reverse-engineered reference)
		a.card(s.Of(s.Width(s.Fill), s.Gap(10)), func() {
			ui.Row().Style(s.Of(s.Width(s.Fill), s.Align(s.Center), s.Gap(8), s.Wrap(true))).Children(func() {
				ui.Column().Style(s.Gap(1)).Children(func() {
					ui.Text("P006B0 原厂 12 张隐藏风扇表查阅器").Style(s.Of(s.FontSize(14), s.FontWeight(s.Bold), s.TextColor(s.Palette.Text)))
					ui.Text("每行 6 字节 [升/降温阈值 c0..c3 | RPM÷100 档位 c4 c5] · 只读查阅自 SQ111 EC 固件").Style(s.Of(s.FontSize(11), s.TextColor(a.col(func(t Theme) s.Color { return t.TextDim }))))
				})
				ui.Spacer()
				ui.Segmented(a.p006b0ModeTab, "狂暴 APMD=0", "游戏 APMD=1", "办公 APMD=2").Label("原厂风扇表模式")
			})
			tableText := ui.NewSignal(p006b0FanTableText(a.p006b0ModeTab.Get()))
			ui.Effect(func() {
				tableText.Set(p006b0FanTableText(a.p006b0ModeTab.Get()))
			})
			a.monoBox(tableText, 0)
		})

		// 5. SQ111 Hidden BIOS Engineering Menus & Security Locks (read-only)
		a.card(s.Of(s.Width(s.Fill), s.Gap(10)), func() {
			ui.Row().Style(s.Of(s.Width(s.Fill), s.Align(s.Center))).Children(func() {
				ui.Column().Style(s.Gap(1)).Children(func() {
					ui.Text("SQ111 隐藏 BIOS 工程菜单与固件锁档案").Style(s.Of(s.FontSize(14), s.FontWeight(s.Bold), s.TextColor(s.Palette.Text)))
					ui.Text("100% 只读档案 · 取自本机 SQ111 ROM 静态逆向，不修改 Flash 或 UEFI NVRAM").Style(s.Of(s.FontSize(11), s.TextColor(a.col(func(t Theme) s.Color { return t.TextDim }))))
				})
			})
			ui.Box().Style(s.Of(s.Width(s.Fill), s.Columns(s.Repeat(2, s.Fr(1))), s.GapX(24), s.GapY(4))).Children(func() {
				biosKV := func(k, v string, mono bool) {
					ui.Row().Style(s.Of(s.Width(s.Fill), s.Align(s.Center), s.Padding(3, 0), s.BorderWidth(0, 0, 1, 0), s.BorderColor(a.col(func(t Theme) s.Color { return t.Divider })))).Children(func() {
						ui.Text(k).Style(s.Of(s.FontSize(11.5), s.TextColor(a.col(func(t Theme) s.Color { return t.TextMuted }))))
						ui.Spacer()
						st := s.Of(s.FontSize(11), s.FontWeight(s.Medium), s.TextColor(s.Palette.Text))
						if mono {
							st = s.Of(st, s.Font(MonoFont))
						}
						ui.Text(v).Style(st)
					})
				}
				biosKV("FormSetGuid", "7B59104A-C00D-4158-87FF-F04D6396A915", true)
				biosKV("隐藏菜单门控 ROM[0x40436]", "0x00 (默认隐藏 0x2717..0x271C)", false)
				biosKV("CFG Lock (CpuSetup[0x43])", "Enabled (1)", true)
				biosKV("UnderVolt Protection (0x381)", "Enabled (1)", true)
				biosKV("OC Lock (CpuSetup[0x10E])", "Disabled (0)", true)
				biosKV("BIOS Lock (PchSetup[0x1C])", "Disabled (0)", true)
				biosKV("Tcc Offset (CpuSetup[0x7F])", "3 (97°C 降频点)", false)
				biosKV("Active Trip 1 / 0", "55°C (75%) / 71°C (100%)", true)
				biosKV("Wake on LAN (Setup[0xCC1])", "Enabled (1)", true)
				biosKV("Display Mode (Setup[0xC71])", "3 (出厂默认 1)", false)
			})
		})

		// 6. EC 256-byte raw snapshot
		a.card(s.Of(s.Width(s.Fill), s.Gap(10)), func() {
			ui.Row().Style(s.Of(s.Width(s.Fill), s.Align(s.Center))).Children(func() {
				ui.Column().Style(s.Gap(1)).Children(func() {
					ui.Text("EC 256 字节原始快照").Style(s.Of(s.FontSize(14), s.FontWeight(s.Bold), s.TextColor(s.Palette.Text)))
					ui.Text("通过 PawnIO 只读抓取 0x00–0xFF，星号 * 标出本次变化字节").Style(s.Of(s.FontSize(11), s.TextColor(a.col(func(t Theme) s.Color { return t.TextDim }))))
				})
				ui.Spacer()
				ui.Button("重新抓取").Style(a.secondaryBtnStyle()).OnClick(func() {
					go func() {
						msg := a.svc.CaptureECDump()
						a.postRefreshAndToast(msg)
					}()
				})
			})
			a.monoBox(a.ecDumpText, 0)
		})

		// 7. Compact collapsible log tail
		a.card(s.Of(s.Width(s.Fill), s.Gap(8)), func() {
			ui.Row().Style(s.Of(s.Width(s.Fill), s.Align(s.Center), s.Gap(8))).Children(func() {
				ui.Text(func() string {
					if a.logExpanded.Get() {
						return "运行日志（最近 30 条）"
					}
					return "运行日志（最近 8 条）"
				}).Style(s.Of(s.FontSize(13.5), s.FontWeight(s.Bold), s.TextColor(s.Palette.Text)))
				ui.Spacer()
				ui.Button("清空视图").Style(a.secondaryBtnStyle()).OnClick(func() {
					a.logText.Set("日志视图已清空（磁盘日志仍在持续记录）")
				})
				ui.Button(func() string {
					if a.logExpanded.Get() {
						return "收起"
					}
					return "展开 30 条"
				}).Style(a.secondaryBtnStyle()).OnClick(func() {
					a.logExpanded.Set(!a.logExpanded.Peek())
					a.refreshSnapshot()
				})
			})
			a.monoBox(a.logText, 0)
		})
	})
}

// ---------------------------------------------------------------------------
// 6. Settings (系统设置)
// ---------------------------------------------------------------------------
func (a *App) pageSettings() {
	darkOn := ui.NewSignal(a.darkMode.Get())
	watchChange(darkOn.Get, func(on bool) {
		a.darkMode.Set(on)
		thName := "light"
		if on {
			thName = "dark"
		}
		_ = a.svc.ApplyConfig(func(c *config.Config) { c.Theme = thName })
	})

	bootOn := ui.NewSignal(a.bootEnabled.Peek())
	watchChange(bootOn.Get, func(on bool) {
		go func() {
			if err := startup.SetBootEnabled(a.svc.Paths.StartupTarget, on); err != nil {
				a.toastMsg(err.Error())
				return
			}
			a.svc.RefreshStartupState()
			a.postRefreshAndToast(map[bool]string{true: "已启用最高级 SYSTEM 单自启（开机控风 + 登录后自动带托盘）", false: "已移除开机免登录自启"}[on])
		}()
	})

	linkPlan := ui.NewSignal(a.svc.ConfigSnapshot().LinkPowerPlan)
	watchChange(linkPlan.Get, func(on bool) {
		_ = a.svc.ApplyConfig(func(c *config.Config) { c.LinkPowerPlan = on })
	})

	minTray := ui.NewSignal(a.svc.ConfigSnapshot().MinimizeToTray)
	watchChange(minTray.Get, func(on bool) {
		_ = a.svc.ApplyConfig(func(c *config.Config) { c.MinimizeToTray = on })
	})

	autoElev := ui.NewSignal(a.svc.ConfigSnapshot().AutoElevate)
	watchChange(autoElev.Get, func(on bool) {
		_ = a.svc.ApplyConfig(func(c *config.Config) { c.AutoElevate = on })
	})

	// Debounce draft slider so dragging never fights live SetZoom reflow.
	watchChange(a.uiScaleDraft.Get, func(v float64) {
		pct := int(v + 0.5)
		if pct == a.uiScalePct.Peek() {
			return
		}
		seq := a.uiScaleSeq.Add(1)
		go func() {
			time.Sleep(350 * time.Millisecond)
			if a.uiScaleSeq.Load() == seq {
				a.postUI(func() {
					a.applyUIScale(pct, true)
				})
			}
		}()
	})

	ui.Column().Style(s.Of(s.Width(s.Fill), s.Gap(16))).Children(func() {
		// Card 1: Appearance, Opacity & Global UI Scale
		a.card(s.Of(s.Width(s.Fill), s.Gap(12)), func() {
			ui.Column().Style(s.Gap(2)).Children(func() {
				ui.Text("外观、透明度与全局缩放").Style(s.Of(s.FontSize(14), s.FontWeight(s.Bold), s.TextColor(s.Palette.Text)))
				ui.Text("石墨灰原生配色 · 失焦窗口自动柔和变暗 · 全局缩放默认 110%").Style(s.Of(s.FontSize(11.5), s.TextColor(a.col(func(t Theme) s.Color { return t.TextDim }))))
			})
			a.switchRow("深色石墨主题（暗 / 亮即时切换）", darkOn)
			ui.Row().Style(s.Of(s.Width(s.Fill), s.Gap(8), s.Align(s.Center), s.Wrap(true))).Children(func() {
				ui.Text("窗口模糊材质（Windows 11）").Style(s.Of(s.FontSize(12), s.TextColor(s.Palette.TextMuted)))
				ui.Spacer()
				for _, bd := range []struct {
					key string
					lbl string
				}{
					{"acrylic", "亚克力模糊 (默认)"},
					{"mica", "云母 Mica"},
					{"tabbed", "标签云母 Tabbed"},
					{"solid", "纯色不透明"},
				} {
					bk, bl := bd.key, bd.lbl
					ui.Button(bl).Style(a.chipStyle(func() bool { return a.windowBackdrop.Get() == bk })).OnClick(func() {
						a.applyBackdrop(bk)
					})
				}
			})

			ui.Row().Style(s.Of(s.Width(s.Fill), s.Gap(6), s.Align(s.Center), s.Wrap(true))).Children(func() {
				ui.Text("窗口不透明度").Style(s.Of(s.FontSize(12), s.TextColor(s.Palette.TextMuted)))
				ui.Spacer()
				for _, op := range []struct {
					pct int
					lbl string
				}{
					{75, "75%"},
					{88, "88% (默认)"},
					{95, "95%"},
					{100, "100%"},
				} {
					ov, ol := op.pct, op.lbl
					ui.Button(ol).Style(a.chipStyle(func() bool { return a.windowOpacityPct.Get() == ov })).OnClick(func() {
						a.applyWindowOpacity(ov)
						a.toastMsg(fmt.Sprintf("窗口不透明度已设为 %d%%", ov))
					})
				}
			})
			a.sliderRow("自定义不透明度", "%", a.windowOpacitySig, 60, 100, 0, func(v float64) {
				a.applyWindowOpacity(int(v + 0.5))
			})

			a.hairlineDivider()

			ui.Row().Style(s.Of(s.Width(s.Fill), s.Gap(6), s.Align(s.Center), s.Wrap(true))).Children(func() {
				ui.Text("全局界面缩放").Style(s.Of(s.FontSize(12), s.TextColor(s.Palette.TextMuted)))
				ui.Spacer()
				for _, sc := range []struct {
					pct int
					lbl string
				}{
					{85, "85%"},
					{100, "100%"},
					{110, "110% (默认)"},
					{125, "125%"},
					{150, "150%"},
					{200, "200%"},
				} {
					sv, sl := sc.pct, sc.lbl
					ui.Button(sl).Style(a.chipStyle(func() bool { return a.uiScalePct.Get() == sv })).OnClick(func() {
						a.applyUIScale(sv, true)
					})
				}
			})
			ui.Row().Style(s.Of(s.Width(s.Fill), s.Align(s.Center), s.Gap(10))).Children(func() {
				ui.Text("缩放滑块 (10–250%)").Style(s.Of(s.FontSize(12), s.Shrink(0), s.TextColor(s.Palette.TextMuted), s.Width(176)))
				ui.Slider(a.uiScaleDraft, 10, 250).Label("全局界面缩放").Style(s.Of(s.Grow(1), s.MinWidth(80)))
				ui.Box().Style(s.Of(
					s.Width(68), s.Height(26), s.Padding(0, 6), s.Radius(6), s.Shrink(0),
					s.Align(s.Center), s.Justify(s.Center),
					s.Background(a.surfaceAltBg),
					s.BorderWidth(1), s.BorderColor(s.Palette.Border),
				)).Children(func() {
					ui.Text(func() string {
						return fmt.Sprintf("%d%%", int(a.uiScaleDraft.Get()+0.5))
					}).Style(s.Of(s.FontSize(11.5), s.Font(MonoFont), s.FontWeight(s.Bold), s.TextColor(s.Palette.Accent)))
				})
				ui.Button("-5%").Style(a.secondaryBtnStyle()).OnClick(func() {
					a.applyUIScale(a.uiScalePct.Peek()-5, true)
				})
				ui.Button("+5%").Style(a.secondaryBtnStyle()).OnClick(func() {
					a.applyUIScale(a.uiScalePct.Peek()+5, true)
				})
				ui.PrimaryButton("立即应用").Style(s.Height(28)).OnClick(func() {
					a.applyUIScale(int(a.uiScaleDraft.Peek()+0.5), true)
				})
			})
			ui.Text("提示：拖动后 350ms 自动应用；随时按 Ctrl+0 一键恢复默认 110%（渲染安全下限 25%，防止过小看不见界面）。").Style(s.Of(s.Width(s.Fill), s.FontSize(11), s.TextColor(a.col(func(t Theme) s.Color { return t.TextDim }))))
		})

		// Card 2: Autostart Takeover (Disable OEM ControlCenter + Enable Dual ShenzhouFan Tasks)
		a.card(s.Of(s.Width(s.Fill), s.Gap(12)), func() {
			ui.Column().Style(s.Gap(2)).Children(func() {
				ui.Text("自启动接管与原厂控制台替换").Style(s.Of(s.FontSize(14), s.FontWeight(s.Bold), s.TextColor(s.Palette.Text)))
				ui.Text("一键停用原厂 \\ControlCenter\\ControlCenter，仅保留 1 条最高级 SYSTEM 开机自启（锁屏前控风，登录后自动拉起静默托盘）").Style(s.Of(s.FontSize(11.5), s.TextColor(a.col(func(t Theme) s.Color { return t.TextDim }))))
			})

			ui.Row().Style(s.Of(s.Width(s.Fill), s.Gap(8), s.Wrap(true), s.Align(s.Center))).Children(func() {
				// OEM task status pill
				ui.Row().Style(s.Of(
					s.Height(28), s.Padding(0, 10), s.Radius(6), s.Gap(6), s.Align(s.Center),
					s.Background(func() s.Color {
						if !a.oemTaskExists.Get() {
							return a.th().SurfaceSubtle
						}
						if a.oemTaskEnabled.Get() {
							return a.th().WarnSoft
						}
						return a.th().SuccessSoft
					}),
					s.BorderWidth(1),
					s.BorderColor(func() s.Color {
						if !a.oemTaskExists.Get() {
							return a.th().Border
						}
						if a.oemTaskEnabled.Get() {
							return a.th().WarnBdr
						}
						return a.th().SuccessBdr
					}),
				)).Children(func() {
					ui.Text(func() string {
						if !a.oemTaskExists.Get() {
							return "原厂控制台: 未发现任务"
						}
						if a.oemTaskEnabled.Get() {
							return "原厂控制台: 已启用（建议停用）"
						}
						return "原厂控制台: 已停用"
					}).Style(s.Of(s.FontSize(11.5), s.FontWeight(s.Medium), s.TextColor(func() s.Color {
						if !a.oemTaskExists.Get() {
							return a.th().TextMuted
						}
						if a.oemTaskEnabled.Get() {
							return a.th().Warn
						}
						return a.th().Success
					})))
				})

				// Boot task status pill
				ui.Row().Style(s.Of(
					s.Height(28), s.Padding(0, 10), s.Radius(6), s.Gap(6), s.Align(s.Center),
					s.Background(func() s.Color {
						if a.bootEnabled.Get() {
							return a.th().SuccessSoft
						}
						return a.th().SurfaceSubtle
					}),
					s.BorderWidth(1),
					s.BorderColor(func() s.Color {
						if a.bootEnabled.Get() {
							return a.th().SuccessBdr
						}
						return a.th().Border
					}),
				)).Children(func() {
					ui.Text(func() string {
						if a.bootEnabled.Get() {
							return "最高级开机自启 (SYSTEM): 已启用"
						}
						return "最高级开机自启 (SYSTEM): 未启用"
					}).Style(s.Of(s.FontSize(11.5), s.FontWeight(s.Medium), s.TextColor(func() s.Color {
						if a.bootEnabled.Get() {
							return a.th().Success
						}
						return a.th().TextMuted
					})))
				})
			})

			ui.Row().Style(s.Of(s.Gap(8), s.Wrap(true), s.Align(s.Center))).Children(func() {
				ui.PrimaryButton("停用原厂控制台并开启单任务自启").Style(s.Height(32)).OnClick(func() {
					go func() {
						msg, err := startup.TakeoverAutostart(a.svc.Paths.StartupTarget)
						a.svc.RefreshStartupState()
						if err != nil {
							a.postRefreshAndToast("接管自启动失败: " + err.Error())
							return
						}
						a.postUI(func() {
							bootOn.Set(true)
							a.refreshSnapshot()
							a.toastMsg(msg)
						})
					}()
				})
				ui.Button("恢复原厂自启").Style(a.secondaryBtnStyle()).OnClick(func() {
					go func() {
						if err := startup.SetOEMControlCenterEnabled(true); err != nil {
							a.toastMsg(err.Error())
							return
						}
						a.svc.RefreshStartupState()
						a.postRefreshAndToast("已恢复原厂 \\ControlCenter\\ControlCenter 计划任务")
					}()
				})
				ui.Button("刷新状态").Style(a.secondaryBtnStyle()).OnClick(func() {
					go func() {
						a.svc.RefreshStartupState()
						snap := a.svc.Snapshot()
						a.postUI(func() {
							bootOn.Set(snap.BootOn)
							a.refreshSnapshot()
							a.toastMsg("已刷新计划任务状态")
						})
					}()
				})
			})

			a.kvRow("当前自启目标路径", func() string { return a.svc.Paths.StartupTarget })
			ui.Text("说明：启动项中仅保留 1 条 SYSTEM 最高级开机任务（自动清理旧登录任务）；锁屏前直接控风，登录后由其免 UAC 自动拉起静默托盘并平滑移交；故意保留 HotKeyOSD / hkosdservice，确保 Fn 音量/亮度提示正常。").Style(s.Of(s.Width(s.Fill), s.FontSize(11), s.TextColor(a.col(func(t Theme) s.Color { return t.TextDim }))))

			a.hairlineDivider()

			a.switchRow("默认以管理员权限启动（持久化，下次自动提权）", autoElev)
			a.switchRow("开机免登录最高级自启动（SYSTEM 单任务 · 登录后自动带托盘）", bootOn)
			a.switchRow("关闭窗口时最小化到系统托盘", minTray)
			a.switchRow("切换性能模式时联动 Windows 电源方案", linkPlan)
			ui.Row().Style(s.Of(s.Gap(8), s.Align(s.Center), s.Padding(4, 0, 0, 0))).Children(func() {
				ui.Text("后台进程调度优先级").Style(s.Of(s.FontSize(12), s.TextColor(s.Palette.TextMuted)))
				ui.Spacer()
				for _, pr := range [][2]string{{"normal", "标准"}, {"above_normal", "高于标准"}, {"high", "高优先级"}} {
					pk, pl := pr[0], pr[1]
					ui.Button(pl).Style(a.chipStyle(func() bool { return a.procPriority.Get() == pk })).OnClick(func() {
						a.procPriority.Set(pk)
						sysinfo.SetProcessPriority(pk)
						_ = a.svc.ApplyConfig(func(c *config.Config) { c.ProcessPriority = pk })
						a.toastMsg("进程优先级已设为: " + pl)
					})
				}
			})
			ui.Row().Style(s.Of(s.Gap(8), s.Align(s.Center), s.Padding(6, 0, 0, 0), s.Wrap(true))).Children(func() {
				ui.Text("界面与遥测刷新间隔").Style(s.Of(s.FontSize(12), s.TextColor(s.Palette.TextMuted)))
				ui.Spacer()
				for _, preset := range []struct {
					ms  float64
					lbl string
				}{
					{1000, "1 秒"},
					{2000, "2 秒 (默认)"},
					{3000, "3 秒"},
					{5000, "5 秒"},
				} {
					msVal, lbl := preset.ms, preset.lbl
					ui.Button(lbl).Style(a.chipStyle(func() bool { return int(a.refreshMS.Get()) == int(msVal) })).OnClick(func() {
						a.refreshMS.Set(msVal)
						a.refreshLabelStr.Set(formatRefreshLabel(int(msVal)))
						_ = a.svc.ApplyConfig(func(c *config.Config) { c.RefreshIntervalMS = int(msVal) })
						a.toastMsg("界面与遥测刷新间隔已设为: " + lbl)
					})
				}
			})
			a.sliderRow("自定义刷新间隔", "ms", a.refreshMS, 500, 10000, 0, func(v float64) {
				ms := int(v)
				a.refreshLabelStr.Set(formatRefreshLabel(ms))
				_ = a.svc.ApplyConfig(func(c *config.Config) { c.RefreshIntervalMS = ms })
			})
		})

		a.card(s.Of(s.Width(s.Fill), s.Gap(12)), func() {
			ui.Row().Style(s.Of(s.Width(s.Fill), s.Align(s.Center))).Children(func() {
				ui.Text("内存清理与提交内存回收").Style(s.Of(s.FontSize(14), s.FontWeight(s.Bold), s.TextColor(s.Palette.Text)))
				ui.Spacer()
				ui.Box().Style(s.Of(
					s.Padding(3, 10), s.Radius(999),
					s.Background(a.col(func(t Theme) s.Color { return t.SuccessSoft })),
					s.BorderWidth(1), s.BorderColor(a.col(func(t Theme) s.Color { return t.SuccessBdr })),
				)).Children(func() {
					ui.Text(a.selfMemStr).Style(s.Of(s.FontSize(11), s.FontWeight(s.Bold), s.TextColor(a.col(func(t Theme) s.Color { return t.Success }))))
				})
			})
			ui.Row().Style(s.Of(s.Gap(8), s.Wrap(true))).Children(func() {
				ui.PrimaryButton("一键释放系统工作集").Style(s.Height(30)).OnClick(func() {
					go func() {
						msg := a.svc.TrimMemory(true)
						a.postRefreshAndToast(msg)
					}()
				})
				ui.Button("仅回收自身内存").Style(a.secondaryBtnStyle()).OnClick(func() {
					go func() {
						msg := a.svc.TrimMemory(false)
						a.postRefreshAndToast(msg)
					}()
				})
			})
			ui.Row().Style(s.Of(s.Gap(6), s.Align(s.Center), s.Wrap(true))).Children(func() {
				ui.Text("自动回收周期").Style(s.Of(s.FontSize(12), s.TextColor(s.Palette.TextMuted), s.Width(96)))
				for _, m := range []int{0, 1, 5, 15, 30} {
					mv := m
					lbl := "关闭"
					if mv > 0 {
						lbl = fmt.Sprintf("%d 分钟", mv)
					}
					ui.Button(lbl).Style(a.chipStyle(func() bool { return a.autoTrimMin.Get() == mv })).OnClick(func() {
						a.autoTrimMin.Set(mv)
						_ = a.svc.ApplyConfig(func(c *config.Config) { c.AutoTrimMinutes = mv })
						a.toastMsg("自动内存回收: " + lbl)
					})
				}
			})
			ui.Row().Style(s.Of(s.Gap(6), s.Align(s.Center), s.Wrap(true))).Children(func() {
				ui.Text("Go 内存软上限").Style(s.Of(s.FontSize(12), s.TextColor(s.Palette.TextMuted), s.Width(96)))
				for _, mb := range []int{32, 64, 128} {
					mv := mb
					ui.Button(fmt.Sprintf("%d MB", mv)).Style(a.chipStyle(func() bool { return a.memLimitMB.Get() == mv })).OnClick(func() {
						a.memLimitMB.Set(mv)
						memclean.SetGoMemoryLimitMB(mv)
						_ = a.svc.ApplyConfig(func(c *config.Config) { c.MemLimitMB = mv })
						a.toastMsg(fmt.Sprintf("已设定内存软上限 %d MB", mv))
					})
				}
			})
			ui.Row().Style(s.Of(s.Width(s.Fill), s.Gap(6), s.Align(s.Center), s.Wrap(true))).Children(func() {
				ui.Text("磁盘日志策略").Style(s.Of(s.FontSize(12), s.TextColor(s.Palette.TextMuted), s.Width(96)))
				for _, lm := range []struct {
					key string
					lbl string
				}{
					{"off", "纯内存 0 写盘"},
					{"events", "仅关键事件 (默认)"},
					{"verbose", "全量调试 (≤512KB×1)"},
				} {
					lk, ll := lm.key, lm.lbl
					ui.Button(ll).Style(a.chipStyle(func() bool { return a.diskLogMode.Get() == lk })).OnClick(func() {
						a.diskLogMode.Set(lk)
						_ = a.svc.ApplyConfig(func(c *config.Config) { c.DiskLogMode = lk })
						a.toastMsg("磁盘日志策略已设为: " + ll)
					})
				}
				ui.Spacer()
				ui.Button("清空磁盘日志").Style(a.secondaryBtnStyle()).OnClick(func() {
					go func() {
						msg := a.svc.ClearDiskLogs()
						a.postRefreshAndToast(msg)
					}()
				})
			})
			ui.Text("默认常规调速日志仅留内存（300 条环形缓冲）；看门狗已切换纯内核事件（零心跳文件）；WMI 已改为常驻管道（消除每秒拉起子进程）。").Style(s.Of(s.Width(s.Fill), s.FontSize(11), s.TextColor(a.col(func(t Theme) s.Color { return t.TextDim }))))
		})

		a.card(s.Of(s.Width(s.Fill), s.Gap(10)), func() {
			ui.Text("高温硬保护阈值").Style(s.Of(s.FontSize(14), s.FontWeight(s.Bold), s.TextColor(s.Palette.Text)))
			ui.Text("达到阈值时立即关闭强冷并交还 BIOS 原厂安全曲线").Style(s.Of(s.FontSize(11), s.TextColor(a.col(func(t Theme) s.Color { return t.TextDim }))))
			a.sliderRow("CPU 高温释放阈值", "°C", a.panicCPU, 80, 98, 0, func(v float64) {
				_ = a.svc.ApplyConfig(func(c *config.Config) { c.PanicCPUTemp = v })
			})
			a.sliderRow("GPU 高温释放阈值", "°C", a.panicGPU, 75, 92, 0, func(v float64) {
				_ = a.svc.ApplyConfig(func(c *config.Config) { c.PanicGPUTemp = v })
			})
		})

		a.card(s.Of(s.Width(s.Fill), s.Gap(9)), func() {
			ui.Text("机型档案与路径信息").Style(s.Of(s.FontSize(14), s.FontWeight(s.Bold), s.TextColor(s.Palette.Text)))
			a.kvRow("整机与 BIOS", func() string {
				return fmt.Sprintf("%s %s · %s (%s)", a.svc.Platform.Manufacturer, a.svc.Platform.ProductName, a.svc.Platform.BIOSVersion, a.svc.Platform.BIOSDate)
			})
			a.kvRow("验证状态", func() string { return a.svc.Platform.ProfileNote })
			a.kvRow("原厂共存状态", func() string {
				st := nl5.ReadState()
				if !st.Present {
					return "未检测到原厂控制中心"
				}
				return fmt.Sprintf("FanControlStatus=%d  ModeBeforeDC=%d  WinKey=%d", st.FanControlStatus, st.ModeBeforeDC, st.WinKey)
			})
			a.kvRow("配置文件", func() string { return a.svc.Paths.ConfigPath })
			a.kvRow("日志文件", func() string { return a.svc.Paths.LogPath })
			a.kvRow("崩溃日志", func() string {
				if tail := a.svc.ReadCrashLogTail(64); tail != "" {
					return a.svc.Paths.CrashLogPath + "（已有记录，可导出诊断报告查看）"
				}
				return a.svc.Paths.CrashLogPath + "（无异常记录）"
			})
		})
	})
}

// ---------------------------------------------------------------------------
// Actions & Shared Components
// ---------------------------------------------------------------------------
func (a *App) setDisplayMode(mode uint32, label string) {
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_, err := a.svc.GMWMI.SetDisplayMode(ctx, mode)
		a.svc.RefreshPlatformInfo()
		if err != nil {
			a.toastMsg("MUX 切换失败: " + err.Error())
		} else {
			a.postUI(func() {
				a.displayModeVal.Set(int(mode))
				a.refreshSnapshot()
				a.toastMsg("已发送 " + label + " 指令，重启电脑后生效")
			})
		}
	}()
}

func (a *App) setHSR(mode uint32) {
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_, err := a.svc.GMWMI.SetHSR(ctx, mode)
		a.svc.RefreshPlatformInfo()
		if err != nil {
			a.toastMsg("HSR 切换失败: " + err.Error())
		} else {
			a.toastMsg(fmt.Sprintf("已发送 HSR=%d", mode))
		}
	}()
}

func (a *App) toggleCamera(enable bool) {
	go func() {
		cam := hwswitch.QueryCamera()
		if !cam.Found {
			a.toastMsg("未检测到摄像头设备")
			return
		}
		if err := hwswitch.SetDeviceEnabled(cam.ID, enable); err != nil {
			a.toastMsg("摄像头切换失败（需管理员权限）: " + err.Error())
			return
		}
		a.svc.RefreshPlatformInfo()
		a.postRefreshAndToast(map[bool]string{true: "摄像头已启用", false: "摄像头已禁用"}[enable])
	}()
}

func (a *App) capRow(name, status string, ok bool) {
	ui.Row().Style(s.Of(s.Width(s.Fill), s.Align(s.Center), s.Padding(3, 0))).Children(func() {
		ui.Text(name).Style(s.Of(s.FontSize(12), s.TextColor(s.Palette.TextMuted)))
		ui.Spacer()
		ui.Text(status).Style(s.Of(s.FontSize(12), s.FontWeight(s.Medium), s.TextColor(a.col(func(t Theme) s.Color {
			if ok {
				return t.Success
			}
			return t.TextDim
		}))))
	})
}

func (a *App) card(extra s.Attr, build func()) {
	ui.Column().Style(s.Of(
		s.Padding(16),
		s.Radius(8),
		s.Background(a.surfaceBg),
		s.BorderWidth(1),
		s.BorderColor(s.Palette.Border),
		s.Shadow(func() []s.BoxShadow {
			if a.darkMode.Get() {
				return cardShadowDark
			}
			return cardShadowLight
		}),
		extra,
	)).Children(build)
}

func (a *App) kvRow(k string, vFn func() string) {
	ui.Row().Style(s.Of(s.Width(s.Fill), s.Align(s.Start), s.Gap(16))).Children(func() {
		ui.Text(k).Style(s.Of(s.FontSize(12), s.Shrink(0), s.TextColor(s.Palette.TextMuted)))
		ui.Text(vFn).Style(s.Of(s.Grow(1), s.MinWidth(0), s.FontSize(12), s.FontWeight(s.Medium), s.TextAlign(s.End), s.TextColor(s.Palette.Text)))
	})
}

func (a *App) switchRow(label string, sig *ui.Signal[bool]) {
	ui.Row().Style(s.Of(s.Width(s.Fill), s.Align(s.Center), s.Padding(2, 0))).Children(func() {
		ui.Text(label).Style(s.Of(s.FontSize(13), s.TextColor(s.Palette.Text)))
		ui.Spacer()
		ui.Switch(sig, "").Label(label)
	})
}

func (a *App) sliderRow(label, unit string, sig *ui.Signal[float64], lo, hi float64, decimals int, onChange func(float64)) {
	if onChange != nil {
		watchChange(sig.Get, onChange)
	}
	suffix := ""
	if unit != "" {
		if unit == "%" || unit == "°C" {
			suffix = unit
		} else {
			suffix = " " + unit
		}
	}
	ui.Row().Style(s.Of(s.Width(s.Fill), s.Align(s.Center), s.Gap(12))).Children(func() {
		ui.Text(label).Style(s.Of(s.FontSize(12), s.Shrink(0), s.TextColor(s.Palette.TextMuted), s.Width(176)))
		ui.Slider(sig, lo, hi).Label(label).Style(s.Of(s.Grow(1), s.MinWidth(80)))
		ui.Box().Style(s.Of(
			s.Width(78), s.Height(26), s.Padding(0, 8), s.Radius(6), s.Shrink(0),
			s.Align(s.Center), s.Justify(s.Center),
			s.Background(a.surfaceAltBg),
			s.BorderWidth(1), s.BorderColor(s.Palette.Border),
		)).Children(func() {
			ui.Text(func() string {
				return strconv.FormatFloat(sig.Get(), 'f', decimals, 64) + suffix
			}).Style(s.Of(s.FontSize(11), s.Font(MonoFont), s.FontWeight(s.Bold), s.TextAlign(s.Center), s.TextColor(s.Palette.Accent)))
		})
	})
}

func (a *App) monoBox(textSig *ui.Signal[string], minH float32) {
	extra := s.Of(
		s.Width(s.Fill),
		s.Padding(12, 14),
		s.Radius(8),
		s.Background(a.surfaceAltBg),
		s.BorderWidth(1),
		s.BorderColor(s.Palette.Border),
	)
	if minH > 0 {
		extra = s.Of(extra, s.MinWidth(0))
	}
	ui.Box().Style(extra).Children(func() {
		txt := ui.Text(textSig).Style(s.Of(
			s.Width(s.Fill),
			s.Font(MonoFont),
			s.FontSize(11),
			s.LineHeight(1.48),
			s.TextColor(s.Palette.TextMuted),
		))
		if minH > 0 {
			txt.Style(s.MinWidth(0))
		}
	})
}

func (a *App) statusPill(label string, bgFn, bdrFn, fgFn func(Theme) s.Color) {
	ui.Row().Style(s.Of(
		s.Height(30), s.Padding(0, 12), s.Radius(8), s.Shrink(0),
		s.Align(s.Center), s.Gap(6),
		s.Background(a.col(bgFn)),
		s.BorderWidth(1), s.BorderColor(a.col(bdrFn)),
	)).Children(func() {
		ui.Box().Style(s.Of(s.Width(6), s.Height(6), s.Radius(3), s.Background(a.col(fgFn))))
		ui.Text(label).Style(s.Of(s.FontSize(12), s.FontWeight(s.Medium), s.TextColor(a.col(fgFn))))
	})
}

func (a *App) chipStyle(active func() bool) s.Attr {
	return s.Of(
		s.Height(28),
		s.Padding(0, 11),
		s.Radius(6),
		s.FontSize(11.5),
		s.FontWeight(s.Medium),
		s.Cursor(s.CursorPointer),
		s.BorderWidth(1),
		s.Background(func() s.Color {
			if active() {
				return a.th().TabAccentSoft
			}
			return a.th().SurfaceSubtle
		}),
		s.BorderColor(func() s.Color {
			if active() {
				return a.th().TabAccentBdr
			}
			return a.th().Border
		}),
		s.TextColor(func() s.Color {
			if active() {
				return a.th().Text
			}
			return a.th().TextMuted
		}),
		s.Hover(s.Background(s.Palette.SurfaceHover), s.BorderColor(s.Palette.BorderStrong)),
		smoothHover(),
	)
}

func (a *App) secondaryBtnStyle() s.Attr {
	return s.Of(
		s.Height(28),
		s.Padding(0, 11),
		s.Radius(6),
		s.FontSize(11.5),
		s.FontWeight(s.Medium),
		s.Cursor(s.CursorPointer),
		s.Background(a.col(func(t Theme) s.Color { return t.SurfaceSubtle })),
		s.BorderWidth(1),
		s.BorderColor(s.Palette.BorderStrong),
		s.TextColor(s.Palette.Text),
		s.Hover(s.Background(s.Palette.SurfaceHover)),
		smoothHover(),
	)
}

func (a *App) softBtnStyle(bgFn, bdrFn, fgFn func(Theme) s.Color) s.Attr {
	return s.Of(
		s.Height(30),
		s.Padding(0, 12),
		s.Radius(8),
		s.FontSize(12),
		s.FontWeight(s.Medium),
		s.BorderWidth(1),
		s.Cursor(s.CursorPointer),
		s.Background(a.col(bgFn)),
		s.BorderColor(a.col(bdrFn)),
		s.TextColor(a.col(fgFn)),
		s.Hover(s.BorderColor(s.Palette.BorderStrong)),
	)
}

func (a *App) applyCurvePreset(key, label string, modeSeg *ui.Signal[int]) {
	_ = a.svc.ApplyConfig(func(c *config.Config) { config.ApplyPreset(c, key) })
	cfg := a.svc.ConfigSnapshot()
	a.curve.Set(cfg.Curve)
	a.syncCurveNodes()
	a.selectedCurveIdx.Set(-1)
	a.strategy.Set(cfg.Strategy)
	a.activePreset.Set(cfg.ActivePreset)
	if modeSeg != nil {
		modeSeg.Set(0)
	}
	if a.boostActive.Peek() {
		a.boostActive.Set(false)
		count := len(cfg.Curve)
		go func() {
			_ = a.svc.SetFanBoost(false)
			a.postRefreshAndToast(fmt.Sprintf("已切换曲线方案: %s (%d 节点 · 已自动关闭强冷)", label, count))
		}()
		return
	}
	a.toastMsg(fmt.Sprintf("已切换曲线方案: %s (%d 节点)", label, len(cfg.Curve)))
}

func p006b0FanTableText(mode int) string {
	switch mode {
	case 0:
		return strings.Join([]string{
			"Fan1 (8-row @0x104F3, CCD9==0):  [0,99,33,0|26,24] [0,99,36,31|27,24] [0,99,39,34|32,27] [66,99,42,37|36,33]",
			"                                 [69,63,46,41|40,36] [72,66,50,45|47,41] [75,69,54,49|51,44] [127,72,127,53|54,52]",
			"Fan1 (10-row @0x1044B, CCD9!=0): [0,99,36,0|26,24] [0,99,38,35|27,24] [0,99,40,37|30,26] [0,99,42,39|32,27] [55,99,44,41|34,30]",
			"                                 [58,53,0,43|36,33] [61,56,0,99|42,37] [64,59,0,99|47,41] [67,62,0,99|51,44] [127,65,127,99|54,52]",
			"Fan2 (8-row @0x10637, 0A18==0):  [48,0,37,0|26,24] [51,45,39,32|27,24] [54,48,41,34|32,27] [60,51,43,36|36,33]",
			"                                 [63,57,45,38|40,36] [66,60,47,40|47,41] [69,63,49,42|51,44] [127,66,127,44|54,52]",
			"Fan2 (10-row @0x1058F, 0A18!=0): [0,0,36,0|26,24] [0,99,38,35|27,24] [0,99,40,37|30,26] [0,99,42,39|32,27] [57,99,44,41|34,30]",
			"                                 [59,54,0,43|36,33] [62,57,0,99|42,37] [64,59,0,99|47,41] [66,61,0,99|51,44] [127,63,127,99|54,52]",
		}, "\n")
	case 1:
		return strings.Join([]string{
			"Fan1 (8-row @0x104C3, CCD9==0):  [0,99,33,0|26,24] [0,99,36,31|27,24] [0,99,39,34|32,27] [0,99,42,37|34,29]",
			"                                 [66,99,46,41|36,33] [69,63,50,45|40,36] [72,66,54,49|47,41] [127,69,127,53|51,44]",
			"Fan1 (10-row @0x1040F, CCD9!=0): [0,0,36,0|26,24] [0,99,38,35|27,24] [0,99,40,37|30,26] [0,99,42,39|32,27] [55,99,44,41|34,30]",
			"                                 [58,53,0,43|36,33] [61,56,0,99|40,36] [64,59,0,99|44,38] [67,62,0,99|47,41] [127,65,127,99|51,44]",
			"Fan2 (8-row @0x10607, 0A18==0):  [48,0,35,0|26,24] [51,45,37,30|27,24] [54,48,39,32|32,27] [57,51,41,34|34,29]",
			"                                 [60,54,43,36|36,33] [63,57,45,38|40,36] [66,60,47,40|47,41] [127,63,127,42|51,44]",
			"Fan2 (10-row @0x10553, 0A18!=0): [0,0,36,0|26,24] [0,99,38,35|27,24] [0,99,40,37|30,26] [0,99,42,39|32,27] [57,99,44,41|34,30]",
			"                                 [59,54,0,43|36,33] [62,57,0,99|40,36] [64,59,0,99|44,38] [66,61,0,99|47,41] [127,63,127,99|51,44]",
		}, "\n")
	default:
		return strings.Join([]string{
			"Fan1 (8-row @0x10523, CCD9==0):  [0,99,33,0|26,24] [0,99,36,31|27,24] [0,99,39,34|32,27] [0,99,42,37|34,29]",
			"                                 [66,99,46,41|36,33] [69,63,50,45|40,36] [72,66,54,49|47,41] [127,69,127,53|51,44]",
			"Fan1 (10-row @0x10487, CCD9!=0): [0,99,36,0|26,24] [0,99,38,35|27,24] [0,99,40,37|30,26] [0,99,42,39|32,27] [55,99,44,41|34,30]",
			"                                 [58,53,0,43|36,33] [61,56,0,99|40,36] [64,59,0,99|44,38] [67,62,0,99|47,41] [127,65,127,99|51,44]",
			"Fan2 (8-row @0x10667, 0A18==0):  [48,0,35,0|26,24] [51,45,37,30|27,24] [54,48,39,32|32,27] [57,51,41,34|34,29]",
			"                                 [60,54,43,36|36,33] [63,57,45,38|40,36] [66,60,47,40|47,41] [127,63,127,42|51,44]",
			"Fan2 (10-row @0x105CB, 0A18!=0): [0,0,36,0|26,24] [0,99,38,35|27,24] [0,99,40,37|30,26] [0,99,42,39|32,27] [57,99,44,41|34,30]",
			"                                 [59,54,0,43|36,33] [62,57,0,99|40,36] [64,59,0,99|44,38] [66,61,0,99|47,41] [127,63,127,99|51,44]",
		}, "\n")
	}
}

func (a *App) addCurveNode() {
	pts := a.curve.Peek()
	if len(pts) >= controller.MaxCurvePoints {
		a.toastMsg(fmt.Sprintf("最多支持 %d 个曲线节点", controller.MaxCurvePoints))
		return
	}
	if len(pts) == 0 {
		pts = append([]controller.Point(nil), controller.DefaultCurve...)
		a.curve.Set(pts)
		a.syncCurveNodes()
		_ = a.svc.ApplyConfig(func(c *config.Config) { c.Curve = pts })
		return
	}
	// Insert at the midpoint of the largest temperature gap.
	bestIdx := 0
	bestGap := -1.0
	for i := 0; i < len(pts)-1; i++ {
		gap := pts[i+1][0] - pts[i][0]
		if gap > bestGap {
			bestGap = gap
			bestIdx = i
		}
	}
	var nt, ns float64
	if bestGap >= 2 {
		nt = float64(int((pts[bestIdx][0] + pts[bestIdx+1][0]) / 2))
		if nt <= pts[bestIdx][0] {
			nt = pts[bestIdx][0] + 1
		}
		ns = float64(int(controller.InterpolateCurve(pts, nt) + 0.5))
		pts = append(pts[:bestIdx+1], append([]controller.Point{{nt, ns}}, pts[bestIdx+1:]...)...)
		a.selectedCurveIdx.Set(bestIdx + 1)
	} else if pts[0][0] >= controller.CurveTempMin+2 {
		nt = pts[0][0] - 2
		ns = pts[0][1]
		pts = append([]controller.Point{{nt, ns}}, pts...)
		a.selectedCurveIdx.Set(0)
	} else if pts[len(pts)-1][0] <= controller.CurveTempMax-2 {
		nt = pts[len(pts)-1][0] + 2
		ns = pts[len(pts)-1][1]
		pts = append(pts, controller.Point{nt, ns})
		a.selectedCurveIdx.Set(len(pts) - 1)
	} else {
		a.toastMsg("当前节点间距过密，无法继续插入")
		return
	}
	a.curve.Set(pts)
	a.syncCurveNodes()
	_ = a.svc.ApplyConfig(func(c *config.Config) { c.Curve = pts })
	a.toastMsg(fmt.Sprintf("已添加节点 %.0f°C → %.0f%%（当前 %d 节点）", nt, ns, len(pts)))
}

func (a *App) deleteCurveNode(idx int) {
	pts := a.curve.Peek()
	if len(pts) <= controller.MinCurvePoints {
		a.toastMsg(fmt.Sprintf("至少保留 %d 个曲线节点", controller.MinCurvePoints))
		return
	}
	if idx < 0 || idx >= len(pts) {
		return
	}
	pts = append(pts[:idx], pts[idx+1:]...)
	a.curve.Set(pts)
	if a.selectedCurveIdx.Peek() >= len(pts) {
		a.selectedCurveIdx.Set(len(pts) - 1)
	}
	a.syncCurveNodes()
	_ = a.svc.ApplyConfig(func(c *config.Config) { c.Curve = pts })
	a.toastMsg(fmt.Sprintf("已删除节点（当前 %d 节点）", len(pts)))
}

func (a *App) resetCurrentPreset() {
	key := a.activePreset.Peek()
	label := key
	if cfg := a.svc.ConfigSnapshot(); cfg.Presets[key].Label != "" {
		label = cfg.Presets[key].Label
	}
	if config.IsBuiltin(key) {
		_ = a.svc.ApplyConfig(func(c *config.Config) { config.RestorePreset(c, key) })
		cfg := a.svc.ConfigSnapshot()
		a.curve.Set(cfg.Curve)
		a.selectedCurveIdx.Set(-1)
		a.strategy.Set(cfg.Strategy)
		a.syncCurveNodes()
		a.refreshPresetList()
		a.toastMsg(fmt.Sprintf("已重置「%s」为默认 %d 节点曲线", label, len(cfg.Curve)))
		return
	}
	_ = a.svc.ApplyConfig(func(c *config.Config) { config.ApplyPreset(c, key) })
	cfg := a.svc.ConfigSnapshot()
	a.curve.Set(cfg.Curve)
	a.selectedCurveIdx.Set(-1)
	a.strategy.Set(cfg.Strategy)
	a.syncCurveNodes()
	a.toastMsg(fmt.Sprintf("已还原自定义方案「%s」上次保存的曲线 (%d 节点)", label, len(cfg.Curve)))
}

func (a *App) nudgeCurvePoint(idx int, dTemp, dSpeed float64) {
	pts := a.curve.Peek()
	if idx < 0 || idx >= len(pts) {
		return
	}
	t := pts[idx][0] + dTemp
	sp := pts[idx][1] + dSpeed
	if t < controller.CurveTempMin {
		t = controller.CurveTempMin
	} else if t > controller.CurveTempMax {
		t = controller.CurveTempMax
	}
	if idx > 0 && t <= pts[idx-1][0]+1 {
		t = pts[idx-1][0] + 1
	}
	if idx < len(pts)-1 && t >= pts[idx+1][0]-1 {
		t = pts[idx+1][0] - 1
	}
	if sp < 0 {
		sp = 0
	} else if sp > 100 {
		sp = 100
	}
	pts[idx] = controller.Point{t, sp}
	a.curve.Set(pts)
	a.selectedCurveIdx.Set(idx)
	_ = a.svc.ApplyConfig(func(c *config.Config) { c.Curve = pts })
}

func (a *App) miniBtnStyle() s.Attr {
	return s.Of(
		s.Grow(1),
		s.Height(24),
		s.Padding(0, 4),
		s.Radius(6),
		s.FontSize(10),
		s.Font(MonoFont),
		s.Background(s.Palette.Surface),
		s.TextColor(s.Palette.Text),
		s.BorderWidth(1),
		s.BorderColor(s.Palette.Border),
		s.Cursor(s.CursorPointer),
		s.Hover(s.Background(s.Palette.SurfaceHover), s.BorderColor(s.Palette.Accent)),
	)
}

func colorRGB(c s.Color) (uint8, uint8, uint8) {
	return uint8(c.R), uint8(c.G), uint8(c.B)
}
