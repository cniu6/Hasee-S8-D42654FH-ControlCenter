package uiapp

import (
	"fmt"
	"math"
	"sync"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

const sparkMaxSamples = 48

type sparkStore struct {
	mu   sync.RWMutex
	vals []float64
	rev  *ui.Signal[uint64]
}

func newSparkStore() *sparkStore {
	return &sparkStore{
		vals: make([]float64, 0, sparkMaxSamples),
		rev:  ui.NewSignal(uint64(0)),
	}
}

func (st *sparkStore) Push(v float64) {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return
	}
	st.mu.Lock()
	if len(st.vals) >= sparkMaxSamples {
		copy(st.vals, st.vals[1:])
		st.vals[len(st.vals)-1] = v
	} else {
		st.vals = append(st.vals, v)
	}
	st.mu.Unlock()
	st.rev.Set(st.rev.Peek() + 1)
}

func (st *sparkStore) Set(vals []float64) {
	if len(vals) > sparkMaxSamples {
		vals = vals[len(vals)-sparkMaxSamples:]
	}
	st.mu.Lock()
	st.vals = append(st.vals[:0], vals...)
	st.mu.Unlock()
	st.rev.Set(st.rev.Peek() + 1)
}

func (st *sparkStore) View(fn func(vals []float64)) {
	_ = st.rev.Get()
	st.mu.RLock()
	fn(st.vals)
	st.mu.RUnlock()
}

func colorAlpha(c s.Color, a float32) s.Color {
	return s.RGBA(c.R, c.G, c.B, a)
}

// smoothSeries produces a light 3-point moving-average trace to emulate Argus's dual-layer waveform feel.
func smoothSeries(vals []float64) []float64 {
	if len(vals) < 3 {
		return vals
	}
	out := make([]float64, len(vals))
	out[0] = vals[0]
	for i := 1; i < len(vals)-1; i++ {
		out[i] = vals[i-1]*0.25 + vals[i]*0.5 + vals[i+1]*0.25
	}
	out[len(vals)-1] = vals[len(vals)-1]
	return out
}

func renderMiniSparkline(
	th func() Theme,
	store *sparkStore,
	maxVal float64,
	colFn func(Theme) s.Color,
	width, height float32,
) ui.Element {
	el := ui.Box().Style(s.Of(s.Width(width), s.Height(height), s.Shrink(0)))
	el.Draw(func(p *ui.Painter, r ui.Rect) {
		t := th()
		col := colFn(t)
		p.Fill(r, t.ChartBg, 4)
		p.Border(r, t.Border, 1, 4)
		p.Line(r.X+1, r.Y+r.H*0.5, r.X+r.W-1, r.Y+r.H*0.5, 1, t.GridLine)

		store.View(func(vals []float64) {
			if len(vals) < 2 || maxVal <= 0 {
				return
			}
			pad := float32(2)
			pw := r.W - pad*2
			ph := r.H - pad*2
			if pw <= 4 || ph <= 4 {
				return
			}
			pts := make([][2]float32, len(vals))
			step := pw / float32(len(vals)-1)
			for i, v := range vals {
				fy := float32(math.Max(0, math.Min(1, v/maxVal)))
				pts[i] = [2]float32{
					r.X + pad + float32(i)*step,
					r.Y + pad + (1-fy)*ph,
				}
			}
			p.Clip(ui.Rect{X: r.X + 1, Y: r.Y + 1, W: r.W - 2, H: r.H - 2}, 3, func() {
				p.FillPathGradient(buildAreaPath(pts, r.Y+r.H-1), ui.LinearGradient{
					From:  colorAlpha(col, 0.24),
					To:    colorAlpha(col, 0.02),
					Angle: 180,
				})
				p.StrokePolyline(pts, 1.3, col)
			})
		})
	})
	return el
}

func renderDetailAreaChart(
	th func() Theme,
	store *sparkStore,
	maxVal float64,
	unit string,
	colFn func(Theme) s.Color,
	height float32,
) ui.Element {
	el := ui.Box().Style(s.Of(s.Width(s.Fill), s.Height(height)))
	el.Draw(func(p *ui.Painter, r ui.Rect) {
		t := th()
		col := colFn(t)
		p.Fill(r, t.ChartBg, 5)
		p.Border(r, t.Border, 1, 5)

		for gx := 1; gx <= 5; gx++ {
			x := r.X + r.W*float32(gx)/6
			p.Line(x, r.Y+1, x, r.Y+r.H-1, 1, t.GridLine)
		}
		for gy := 1; gy <= 3; gy++ {
			y := r.Y + r.H*float32(gy)/4
			p.Line(r.X+1, y, r.X+r.W-1, y, 1, t.GridLine)
		}

		lblStyle := s.Of(s.FontSize(9.5), s.Font(MonoFont))
		topLbl := p.ShapeText(fmt.Sprintf("%.0f%s", maxVal, unit), lblStyle, 0)
		midLbl := p.ShapeText(fmt.Sprintf("%.0f%s", maxVal/2, unit), lblStyle, 0)
		botLbl := p.ShapeText("0"+unit, lblStyle, 0)
		p.Text(topLbl, r.X+r.W-topLbl.Width-8, r.Y+5, t.TextDim)
		p.Text(midLbl, r.X+r.W-midLbl.Width-8, r.Y+r.H*0.5-6, t.TextDim)
		p.Text(botLbl, r.X+r.W-botLbl.Width-8, r.Y+r.H-botLbl.Height-5, t.TextDim)

		store.View(func(vals []float64) {
			if len(vals) < 2 || maxVal <= 0 {
				msg := p.ShapeText("等待实时采样…", s.Of(s.FontSize(12)), 0)
				p.Text(msg, r.X+(r.W-msg.Width)/2, r.Y+(r.H-msg.Height)/2, t.TextDim)
				return
			}
			pad := float32(3)
			pw := r.W - pad*2
			ph := r.H - pad*2
			pts := make([][2]float32, len(vals))
			step := pw / float32(len(vals)-1)
			for i, v := range vals {
				fy := float32(math.Max(0, math.Min(1, v/maxVal)))
				pts[i] = [2]float32{
					r.X + pad + float32(i)*step,
					r.Y + pad + (1-fy)*ph,
				}
			}
			p.Clip(ui.Rect{X: r.X + 1, Y: r.Y + 1, W: r.W - 2, H: r.H - 2}, 4, func() {
				p.FillPathGradient(buildAreaPath(pts, r.Y+r.H-1), ui.LinearGradient{
					From:  colorAlpha(col, 0.24),
					To:    colorAlpha(col, 0.01),
					Angle: 180,
				})
				p.StrokePolyline(pts, 1.8, col)
			})
		})
	})
	return el
}

func renderDualAreaChart(
	th func() Theme,
	s1, s2 *sparkStore,
	maxVal float64,
	col1, col2 func(Theme) s.Color,
	height float32,
) ui.Element {
	el := ui.Box().Style(s.Of(s.Width(s.Fill), s.Height(height)))
	el.Draw(func(p *ui.Painter, r ui.Rect) {
		t := th()
		c1, c2 := col1(t), col2(t)
		p.Fill(r, t.ChartBg, 5)
		p.Border(r, t.Border, 1, 5)

		for gx := 1; gx <= 5; gx++ {
			x := r.X + r.W*float32(gx)/6
			p.Line(x, r.Y+1, x, r.Y+r.H-1, 1, t.GridLine)
		}
		for gy := 1; gy <= 3; gy++ {
			y := r.Y + r.H*float32(gy)/4
			p.Line(r.X+1, y, r.X+r.W-1, y, 1, t.GridLine)
		}

		lblStyle := s.Of(s.FontSize(9.5), s.Font(MonoFont))
		topLbl := p.ShapeText(fmt.Sprintf("%.0f%%", maxVal), lblStyle, 0)
		midLbl := p.ShapeText(fmt.Sprintf("%.0f%%", maxVal/2), lblStyle, 0)
		botLbl := p.ShapeText("0%", lblStyle, 0)
		p.Text(topLbl, r.X+r.W-topLbl.Width-8, r.Y+5, t.TextDim)
		p.Text(midLbl, r.X+r.W-midLbl.Width-8, r.Y+r.H*0.5-6, t.TextDim)
		p.Text(botLbl, r.X+r.W-botLbl.Width-8, r.Y+r.H-botLbl.Height-5, t.TextDim)

		s1.View(func(v1 []float64) {
			s2.View(func(v2 []float64) {
				if len(v1) < 2 && len(v2) < 2 {
					msg := p.ShapeText("等待风扇转速采样…", s.Of(s.FontSize(12)), 0)
					p.Text(msg, r.X+(r.W-msg.Width)/2, r.Y+(r.H-msg.Height)/2, t.TextDim)
					return
				}
				pad := float32(3)
				pw := r.W - pad*2
				ph := r.H - pad*2
				build := func(vals []float64) [][2]float32 {
					pts := make([][2]float32, len(vals))
					step := pw / float32(len(vals)-1)
					for i, v := range vals {
						fy := float32(math.Max(0, math.Min(1, v/maxVal)))
						pts[i] = [2]float32{r.X + pad + float32(i)*step, r.Y + pad + (1-fy)*ph}
					}
					return pts
				}
				p.Clip(ui.Rect{X: r.X + 1, Y: r.Y + 1, W: r.W - 2, H: r.H - 2}, 4, func() {
					if len(v2) >= 2 {
						p2 := build(v2)
						p.FillPathGradient(buildAreaPath(p2, r.Y+r.H-1), ui.LinearGradient{
							From: colorAlpha(c2, 0.16), To: colorAlpha(c2, 0.01), Angle: 180,
						})
						p.StrokePolyline(p2, 1.6, c2)
					}
					if len(v1) >= 2 {
						p1 := build(v1)
						p.FillPathGradient(buildAreaPath(p1, r.Y+r.H-1), ui.LinearGradient{
							From: colorAlpha(c1, 0.22), To: colorAlpha(c1, 0.01), Angle: 180,
						})
						p.StrokePolyline(p1, 1.8, c1)
					}
				})
			})
		})
	})
	return el
}
