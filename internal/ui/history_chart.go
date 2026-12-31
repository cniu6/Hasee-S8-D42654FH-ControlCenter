package uiapp

import (
	"fmt"
	"math"
	"sync"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/chart"
	"shenzhou_fan/internal/controller"
)

type historyStore struct {
	mu   sync.RWMutex
	data []controller.HistorySample
	rev  *ui.Signal[uint64]
}

func newHistoryStore() *historyStore {
	return &historyStore{rev: ui.NewSignal(uint64(0))}
}

const historyMaxPlotPts = 180

func (h *historyStore) Set(data []controller.HistorySample) {
	h.mu.Lock()
	h.data = append(h.data[:0], data...)
	h.mu.Unlock()
	h.rev.Set(h.rev.Peek() + 1)
}

func (h *historyStore) View(fn func(data []controller.HistorySample)) {
	_ = h.rev.Get()
	h.mu.RLock()
	fn(h.data)
	h.mu.RUnlock()
}

// downsampleHistory keeps [start, end] samples capped at maxPts using peak-preserving
// buckets while always retaining the exact first and last sample for crisp trend lines.
func downsampleHistory(data []controller.HistorySample, start, end time.Time, maxPts int) []controller.HistorySample {
	in := make([]controller.HistorySample, 0, min(len(data), maxPts+16))
	for _, smp := range data {
		if !smp.Time.Before(start) && !smp.Time.After(end) {
			in = append(in, smp)
		}
	}
	if maxPts < 3 || len(in) <= maxPts {
		return in
	}
	out := make([]controller.HistorySample, 0, maxPts)
	out = append(out, in[0])
	inner := in[1 : len(in)-1]
	buckets := maxPts - 2
	for b := 0; b < buckets; b++ {
		lo := b * len(inner) / buckets
		hi := (b + 1) * len(inner) / buckets
		if hi <= lo {
			hi = lo + 1
		}
		if lo >= len(inner) {
			break
		}
		if hi > len(inner) {
			hi = len(inner)
		}
		best := inner[lo]
		bestScore := samplePeakScore(best)
		for _, cand := range inner[lo+1 : hi] {
			if sc := samplePeakScore(cand); sc > bestScore {
				best = cand
				bestScore = sc
			}
		}
		out = append(out, best)
	}
	out = append(out, in[len(in)-1])
	return out
}

func samplePeakScore(s controller.HistorySample) float64 {
	var score float64
	if s.CPU != nil && *s.CPU > score {
		score = *s.CPU
	}
	if s.GPU != nil && *s.GPU > score {
		score = *s.GPU
	}
	if float64(s.Speed) > score && s.Speed <= 100 {
		score = float64(s.Speed)
	}
	return score
}

func buildAreaPath(pts [][2]float32, yBottom float32) *ui.Path {
	var path ui.Path
	path.MoveTo(pts[0][0], yBottom)
	for _, pt := range pts {
		path.LineTo(pt[0], pt[1])
	}
	path.LineTo(pts[len(pts)-1][0], yBottom)
	path.Close()
	return &path
}

func renderHistoryChart(
	th func() Theme,
	samples *historyStore,
	minutes *ui.Signal[int],
) ui.Element {
	el := ui.Box().Style(s.Width(s.Fill), s.Height(220))

	el.Draw(func(p *ui.Painter, r ui.Rect) {
		t := th()
		p.Fill(r, t.ChartBg, 5)
		p.Border(r, t.Border, 1, 5)

		padL, padR, padT, padB := float32(42), float32(18), float32(38), float32(26)
		plot := ui.Rect{X: r.X + padL, Y: r.Y + padT, W: r.W - padL - padR, H: r.H - padT - padB}
		if plot.W < 20 || plot.H < 20 {
			return
		}

		samples.View(func(data []controller.HistorySample) {
			cpuLeg := "CPU --"
			gpuLeg := "GPU --"
			fanLeg := "目标转速 --"
			if len(data) > 0 {
				last := data[len(data)-1]
				if last.CPU != nil {
					cpuLeg = fmt.Sprintf("CPU %.0f°C", *last.CPU)
				}
				if last.GPU != nil {
					gpuLeg = fmt.Sprintf("GPU %.0f°C", *last.GPU)
				}
				if last.Speed == 0xFF {
					fanLeg = "风扇 BIOS 自动"
				} else {
					fanLeg = fmt.Sprintf("目标转速 %d%%", last.Speed)
				}
			}

			legStyle := s.Of(s.FontSize(11), s.FontWeight(s.Medium))
			lx := r.X + padL
			lx += drawLegendItem(p, lx, r.Y+10, t.Accent, cpuLeg, t.TextMuted, legStyle) + 18
			lx += drawLegendItem(p, lx, r.Y+10, t.GPU, gpuLeg, t.TextMuted, legStyle) + 18
			drawLegendItem(p, lx, r.Y+10, t.Success, fanLeg, t.TextMuted, legStyle)

			lblStyle := s.Of(s.FontSize(10), s.Font(MonoFont))
			for _, v := range []float64{20, 40, 60, 80, 100} {
				fy := float32((v - 20) / 80.0)
				gy := chart.Y(plot, fy)
				p.Line(plot.X, gy, plot.X+plot.W, gy, 1, t.GridLine)
				l := p.ShapeText(fmt.Sprintf("%3d", int(v)), lblStyle, 0)
				p.Text(l, r.X+8, gy-6, t.TextDim)
			}

			if len(data) < 2 {
				msg := p.ShapeText("等待温度采样数据…", s.Of(s.FontSize(12)), 0)
				p.Text(msg, plot.X+plot.W/2-58, plot.Y+plot.H/2-8, t.TextDim)
				return
			}

			winDur := time.Duration(minutes.Get()) * time.Minute
			end := data[len(data)-1].Time
			start := end.Add(-winDur)
			if data[0].Time.After(start) {
				start = data[0].Time
			}
			span := end.Sub(start).Seconds()
			if span < 1 {
				span = 1
			}

			plotData := downsampleHistory(data, start, end, historyMaxPlotPts)
			cpuPts := make([][2]float32, 0, len(plotData))
			gpuPts := make([][2]float32, 0, len(plotData))
			fanPts := make([][2]float32, 0, len(plotData))

			for _, smp := range plotData {
				fx := float32(smp.Time.Sub(start).Seconds() / span)
				if fx < 0 {
					fx = 0
				} else if fx > 1 {
					fx = 1
				}
				px := chart.X(plot, fx)
				if smp.CPU != nil {
					fy := float32(math.Max(0, math.Min(1, (*smp.CPU-20)/80.0)))
					cpuPts = append(cpuPts, [2]float32{px, chart.Y(plot, fy)})
				}
				if smp.GPU != nil {
					fy := float32(math.Max(0, math.Min(1, (*smp.GPU-20)/80.0)))
					gpuPts = append(gpuPts, [2]float32{px, chart.Y(plot, fy)})
				}
				sp := smp.Speed
				if sp > 100 {
					sp = 100
				}
				fy := float32(math.Max(0, math.Min(1, (float64(sp)-20)/80.0)))
				fanPts = append(fanPts, [2]float32{px, chart.Y(plot, fy)})
			}

			yBottom := plot.Y + plot.H
			p.Clip(plot, 0, func() {
				if len(gpuPts) >= 2 {
					p.FillPathGradient(buildAreaPath(gpuPts, yBottom), ui.LinearGradient{
						From:  colorAlpha(t.GPU, 0.16),
						To:    colorAlpha(t.GPU, 0.0),
						Angle: 180,
					})
				}
				if len(cpuPts) >= 2 {
					p.FillPathGradient(buildAreaPath(cpuPts, yBottom), ui.LinearGradient{
						From:  colorAlpha(t.Accent, 0.22),
						To:    colorAlpha(t.Accent, 0.0),
						Angle: 180,
					})
				}

				if len(fanPts) >= 2 {
					p.StrokePolyline(fanPts, 1.8, t.Success)
				}
				if len(gpuPts) >= 2 {
					p.StrokePolyline(gpuPts, 2.2, t.GPU)
				}
				if len(cpuPts) >= 2 {
					p.StrokePolyline(cpuPts, 2.4, t.Accent)
				}

				if len(fanPts) > 0 {
					last := fanPts[len(fanPts)-1]
					p.Fill(ui.Rect{X: last[0] - 3, Y: last[1] - 3, W: 6, H: 6}, t.Success, 3)
				}
				if len(gpuPts) > 0 {
					last := gpuPts[len(gpuPts)-1]
					p.Fill(ui.Rect{X: last[0] - 3.5, Y: last[1] - 3.5, W: 7, H: 7}, t.GPU, 4)
				}
				if len(cpuPts) > 0 {
					last := cpuPts[len(cpuPts)-1]
					p.Fill(ui.Rect{X: last[0] - 3.5, Y: last[1] - 3.5, W: 7, H: 7}, t.Accent, 4)
				}
			})

			mid := start.Add(end.Sub(start) / 2)
			tLeft := p.ShapeText(start.Format("15:04:05"), lblStyle, 0)
			tMid := p.ShapeText(mid.Format("15:04:05"), lblStyle, 0)
			tRight := p.ShapeText(end.Format("15:04:05"), lblStyle, 0)
			p.Text(tLeft, plot.X, plot.Y+plot.H+7, t.TextDim)
			p.Text(tMid, plot.X+plot.W/2-26, plot.Y+plot.H+7, t.TextDim)
			p.Text(tRight, plot.X+plot.W-52, plot.Y+plot.H+7, t.TextDim)
		})
	})

	return el
}

func drawLegendItem(p *ui.Painter, x, y float32, dot s.Color, label string, textCol s.Color, st s.Attr) float32 {
	p.Fill(ui.Rect{X: x, Y: y + 3.5, W: 8, H: 8}, dot, 4)
	l := p.ShapeText(label, st, 0)
	p.Text(l, x+13, y, textCol)
	return 13 + l.Width
}
