package uiapp

import (
	"fmt"
	"math"
	"sync"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"shenzhou_fan/internal/engine/sysinfo"
)

const coreHistoryLen = 40

type coreStore struct {
	mu      sync.RWMutex
	cores   []sysinfo.CoreStat
	history map[int][]float64
	rev     *ui.Signal[uint64]
}

func newCoreStore() *coreStore {
	return &coreStore{
		history: make(map[int][]float64),
		rev:     ui.NewSignal(uint64(0)),
	}
}

func (cs *coreStore) Push(cores []sysinfo.CoreStat) {
	cs.mu.Lock()
	cs.cores = append(cs.cores[:0], cores...)
	for _, c := range cores {
		val := math.Max(0, math.Min(100, c.LoadPct))
		h, ok := cs.history[c.Index]
		if !ok {
			h = make([]float64, 0, coreHistoryLen)
		}
		if len(h) >= coreHistoryLen {
			copy(h, h[1:])
			h[len(h)-1] = val
		} else {
			h = append(h, val)
		}
		cs.history[c.Index] = h
	}
	cs.mu.Unlock()
	cs.rev.Set(cs.rev.Peek() + 1)
}

func (cs *coreStore) SetWithHistory(cores []sysinfo.CoreStat, hist map[int][]float64) {
	cs.mu.Lock()
	cs.cores = append(cs.cores[:0], cores...)
	hcp := make(map[int][]float64, len(hist))
	for k, v := range hist {
		if len(v) > coreHistoryLen {
			v = v[len(v)-coreHistoryLen:]
		}
		buf := make([]float64, len(v), coreHistoryLen)
		copy(buf, v)
		hcp[k] = buf
	}
	cs.history = hcp
	cs.mu.Unlock()
	cs.rev.Set(cs.rev.Peek() + 1)
}

func (cs *coreStore) View(fn func(cores []sysinfo.CoreStat, hist map[int][]float64)) {
	_ = cs.rev.Get()
	cs.mu.RLock()
	fn(cs.cores, cs.history)
	cs.mu.RUnlock()
}

func renderCoreGrid(th func() Theme, store *coreStore) ui.Element {
	el := ui.Box().Style(s.Width(s.Fill), s.Height(288))

	el.Draw(func(p *ui.Painter, r ui.Rect) {
		t := th()
		store.View(func(cores []sysinfo.CoreStat, histMap map[int][]float64) {
			if len(cores) == 0 {
				p.Fill(r, t.ChartBg, 5)
				p.Border(r, t.Border, 1, 5)
				msg := p.ShapeText("正在读取各核心实时波形…", s.Of(s.FontSize(12)), 0)
				p.Text(msg, r.X+(r.W-msg.Width)/2, r.Y+(r.H-msg.Height)/2, t.TextDim)
				return
			}

			hasHybrid := false
			for _, c := range cores {
				if c.IsECore {
					hasHybrid = true
					break
				}
			}

			cols := 4
			if len(cores) <= 2 {
				cols = len(cores)
			} else if len(cores) > 16 {
				cols = 6
			}
			rows := (len(cores) + cols - 1) / cols
			gapX, gapY := float32(8), float32(10)
			cellW := (r.W - gapX*float32(cols-1)) / float32(cols)
			cellH := (r.H - gapY*float32(rows-1)) / float32(rows)
			if cellW < 70 || cellH < 48 {
				return
			}

			badgeStyle := s.Of(s.FontSize(9), s.FontWeight(s.Bold))
			idxStyle := s.Of(s.FontSize(10.5), s.Font(MonoFont), s.FontWeight(s.Bold))
			freqStyle := s.Of(s.FontSize(10), s.Font(MonoFont))
			pctStyle := s.Of(s.FontSize(11), s.Font(MonoFont), s.FontWeight(s.Bold))

			for i, c := range cores {
				row := i / cols
				col := i % cols
				cx := r.X + float32(col)*(cellW+gapX)
				cy := r.Y + float32(row)*(cellH+gapY)

				lineCol := t.Accent
				badgeSoft := t.AccentSoft
				badgeTxt := "P"
				if c.IsECore {
					lineCol = t.ECore
					badgeSoft = t.ECoreSoft
					badgeTxt = "E"
				}

				hx := cx
				if hasHybrid {
					br := ui.Rect{X: hx, Y: cy + 1, W: 14, H: 14}
					p.Fill(br, badgeSoft, 3)
					bt := p.ShapeText(badgeTxt, badgeStyle, 0)
					p.Text(bt, br.X+(br.W-bt.Width)/2, br.Y+(br.H-bt.Height)/2-0.5, lineCol)
					hx += 19
				}
				idxTxt := p.ShapeText(fmt.Sprintf("%d", c.Index), idxStyle, 0)
				p.Text(idxTxt, hx, cy+1.5, t.Text)
				hx += idxTxt.Width + 6

				freqStr := "-- GHz"
				if c.FreqMHz > 0 {
					freqStr = fmt.Sprintf("%.2f GHz", c.FreqMHz/1000.0)
				}
				fTxt := p.ShapeText(freqStr, freqStyle, 0)
				p.Text(fTxt, hx, cy+2, t.TextMuted)

				pctTxt := p.ShapeText(fmt.Sprintf("%.0f%%", math.Round(c.LoadPct)), pctStyle, 0)
				p.Text(pctTxt, cx+cellW-pctTxt.Width, cy+1, t.Text)

				plot := ui.Rect{X: cx, Y: cy + 19, W: cellW, H: cellH - 19}
				p.Fill(plot, t.ChartBg, 4)
				p.Border(plot, t.Border, 1, 4)

				for gx := 1; gx <= 4; gx++ {
					x := plot.X + plot.W*float32(gx)/5
					p.Line(x, plot.Y+1, x, plot.Y+plot.H-1, 1, t.GridLine)
				}
				for gy := 1; gy <= 3; gy++ {
					y := plot.Y + plot.H*float32(gy)/4
					p.Line(plot.X+1, y, plot.X+plot.W-1, y, 1, t.GridLine)
				}

				hist := histMap[c.Index]
				if len(hist) >= 2 {
					pad := float32(2)
					pw := plot.W - pad*2
					ph := plot.H - pad*2
					step := pw / float32(len(hist)-1)
					pts := make([][2]float32, len(hist))
					smoothed := smoothSeries(hist)
					sPts := make([][2]float32, len(smoothed))
					for j, load := range hist {
						fy := float32(math.Max(0, math.Min(1, load/100.0)))
						sy := float32(math.Max(0, math.Min(1, smoothed[j]/100.0)))
						px := plot.X + pad + float32(j)*step
						pts[j] = [2]float32{px, plot.Y + pad + (1-fy)*ph}
						sPts[j] = [2]float32{px, plot.Y + pad + (1-sy)*ph}
					}
					p.Clip(ui.Rect{X: plot.X + 1, Y: plot.Y + 1, W: plot.W - 2, H: plot.H - 2}, 3, func() {
						p.FillPathGradient(buildAreaPath(pts, plot.Y+plot.H-1), ui.LinearGradient{
							From:  colorAlpha(lineCol, 0.22),
							To:    colorAlpha(lineCol, 0.01),
							Angle: 180,
						})
						p.StrokePolyline(sPts, 1.0, colorAlpha(lineCol, 0.35))
						p.StrokePolyline(pts, 1.5, lineCol)
					})
				} else if c.LoadPct > 0 {
					fy := float32(math.Max(0, math.Min(1, c.LoadPct/100.0)))
					y := plot.Y + 2 + (1-fy)*(plot.H-4)
					p.Line(plot.X+2, y, plot.X+plot.W-2, y, 1.5, colorAlpha(lineCol, 0.65))
				}
			}
		})
	})

	return el
}
