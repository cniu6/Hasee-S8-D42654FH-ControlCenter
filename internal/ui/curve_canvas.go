package uiapp

import (
	"fmt"
	"math"
	"sort"
	"sync"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"shenzhou_fan/internal/controller"
)

type curveStore struct {
	mu  sync.RWMutex
	pts []controller.Point
	rev *ui.Signal[uint64]
}

func newCurveStore(pts []controller.Point) *curveStore {
	return &curveStore{pts: append([]controller.Point(nil), pts...), rev: ui.NewSignal(uint64(0))}
}

func (c *curveStore) Set(pts []controller.Point) {
	c.mu.Lock()
	c.pts = append([]controller.Point(nil), pts...)
	c.mu.Unlock()
	c.rev.Set(c.rev.Peek() + 1)
}

func (c *curveStore) Peek() []controller.Point {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return append([]controller.Point(nil), c.pts...)
}

func (c *curveStore) Get() []controller.Point {
	_ = c.rev.Get()
	return c.Peek()
}

const (
	cvPadL = 46.0
	cvPadR = 20.0
	cvPadT = 22.0
	cvPadB = 34.0
)

type curveCanvasState struct {
	dragging   int
	hoverIdx   int
	pointerPos [2]float32
	inside     bool
}

func renderCurveCanvas(
	th func() Theme,
	curve *curveStore,
	selectedIdx *ui.Signal[int],
	liveTemp *ui.Signal[float64],
	hasLive *ui.Signal[bool],
	disabled func() bool,
	onCommit func([]controller.Point),
) ui.Element {
	st := &curveCanvasState{dragging: -1, hoverIdx: -1}
	el := ui.Box().Style(
		s.Width(s.Fill),
		s.Height(264),
		s.Cursor(s.CursorPointer),
	)

	toPlot := func(r ui.Rect, temp, speed float64) (float32, float32) {
		pw := r.W - cvPadL - cvPadR
		ph := r.H - cvPadT - cvPadB
		fx := float32((temp - controller.CurveTempMin) / (controller.CurveTempMax - controller.CurveTempMin))
		fy := float32((speed - controller.CurveSpeedMin) / (controller.CurveSpeedMax - controller.CurveSpeedMin))
		return r.X + cvPadL + fx*pw, r.Y + cvPadT + (1-fy)*ph
	}

	fromPlot := func(r ui.Rect, x, y float32) (float64, float64) {
		pw := float64(max(1, r.W-cvPadL-cvPadR))
		ph := float64(max(1, r.H-cvPadT-cvPadB))
		fx := float64(x-cvPadL) / pw
		fy := 1.0 - float64(y-cvPadT)/ph
		if fx < 0 {
			fx = 0
		} else if fx > 1 {
			fx = 1
		}
		if fy < 0 {
			fy = 0
		} else if fy > 1 {
			fy = 1
		}
		temp := controller.CurveTempMin + fx*(controller.CurveTempMax-controller.CurveTempMin)
		speed := controller.CurveSpeedMin + fy*(controller.CurveSpeedMax-controller.CurveSpeedMin)
		return math.Round(temp), math.Round(speed)
	}

	var lastRect ui.Rect
	el.OnPointer(func(e ui.PointerEvent) {
		if disabled() {
			st.dragging = -1
			return
		}
		r := lastRect
		if r.W <= 0 || r.H <= 0 {
			return
		}
		pts := append([]controller.Point(nil), curve.Peek()...)
		if len(pts) == 0 {
			return
		}
		localRect := ui.Rect{X: 0, Y: 0, W: r.W, H: r.H}
		st.pointerPos = [2]float32{e.X, e.Y}
		st.inside = true

		hit := func() int {
			best := -1
			bestD := float32(22)
			for i, pt := range pts {
				px, py := toPlot(localRect, pt[0], pt[1])
				d := float32(math.Hypot(float64(e.X-px), float64(e.Y-py)))
				if d < bestD {
					bestD = d
					best = i
				}
			}
			return best
		}

		switch e.Kind {
		case ui.PointerPress:
			idx := hit()
			if e.Button == 1 {
				// Secondary button (right-click) in MyGo: delete hit handle (min 3 nodes).
				if idx >= 0 && len(pts) > controller.MinCurvePoints {
					pts = append(pts[:idx], pts[idx+1:]...)
					curve.Set(pts)
					if selectedIdx != nil {
						if idx >= len(pts) {
							selectedIdx.Set(len(pts) - 1)
						} else {
							selectedIdx.Set(idx)
						}
					}
					st.hoverIdx = -1
					if onCommit != nil {
						onCommit(pts)
					}
					el.Repaint()
				}
				return
			}
			if e.Button == 0 {
				if idx >= 0 {
					st.dragging = idx
					if selectedIdx != nil {
						selectedIdx.Set(idx)
					}
					el.Repaint()
					return
				}
				// Click on empty plot area inserts a new node (max 12, >= 2°C gap).
				inPlot := e.X >= cvPadL && e.X <= r.W-cvPadR && e.Y >= cvPadT && e.Y <= r.H-cvPadB
				if inPlot && len(pts) < controller.MaxCurvePoints {
					t, sp := fromPlot(localRect, e.X, e.Y)
					tooClose := false
					for _, pt := range pts {
						if math.Abs(pt[0]-t) < 2 {
							tooClose = true
							break
						}
					}
					if !tooClose {
						pts = append(pts, controller.Point{t, sp})
						sort.Slice(pts, func(i, j int) bool { return pts[i][0] < pts[j][0] })
						newIdx := 0
						for i, pt := range pts {
							if pt[0] == t && pt[1] == sp {
								newIdx = i
								break
							}
						}
						curve.Set(pts)
						if selectedIdx != nil {
							selectedIdx.Set(newIdx)
						}
						st.dragging = newIdx
						st.hoverIdx = newIdx
						if onCommit != nil {
							onCommit(pts)
						}
						el.Repaint()
					}
				}
			}
		case ui.PointerMove:
			if st.dragging >= 0 && st.dragging < len(pts) {
				t, sp := fromPlot(localRect, e.X, e.Y)
				if st.dragging > 0 && t <= pts[st.dragging-1][0]+1 {
					t = pts[st.dragging-1][0] + 1
				}
				if st.dragging < len(pts)-1 && t >= pts[st.dragging+1][0]-1 {
					t = pts[st.dragging+1][0] - 1
				}
				pts[st.dragging] = controller.Point{t, sp}
				curve.Set(pts)
				el.Repaint()
			} else {
				h := hit()
				if h != st.hoverIdx {
					st.hoverIdx = h
					el.Repaint()
				}
			}
		case ui.PointerRelease, ui.PointerCancel:
			if st.dragging >= 0 {
				st.dragging = -1
				if onCommit != nil {
					onCommit(pts)
				}
				el.Repaint()
			}
		}
	})

	el.Draw(func(p *ui.Painter, r ui.Rect) {
		lastRect = r
		t := th()
		pw := r.W - cvPadL - cvPadR
		ph := r.H - cvPadT - cvPadB
		if pw <= 10 || ph <= 10 {
			return
		}

		p.Fill(r, t.ChartBg, 6)
		p.Border(r, t.Border, 1, 6)

		lblStyle := s.Of(s.FontSize(10), s.Font(MonoFont))

		// Horizontal speed grid lines (0, 25, 50, 75, 100%)
		for _, sp := range []float64{0, 25, 50, 75, 100} {
			_, gy := toPlot(r, 30, sp)
			p.Line(r.X+cvPadL, gy, r.X+r.W-cvPadR, gy, 1, t.GridLine)
			l := p.ShapeText(fmt.Sprintf("%3d%%", int(sp)), lblStyle, 0)
			p.Text(l, r.X+8, gy-6, t.TextDim)
		}

		// Vertical temperature grid lines (30..100 step 10)
		for _, tm := range []float64{30, 40, 50, 60, 70, 80, 90, 100} {
			gx, _ := toPlot(r, tm, 0)
			p.Line(gx, r.Y+cvPadT, gx, r.Y+r.H-cvPadB, 1, t.GridLine)
			l := p.ShapeText(fmt.Sprintf("%d°C", int(tm)), lblStyle, 0)
			p.Text(l, gx-13, r.Y+r.H-cvPadB+7, t.TextDim)
		}

		// Subtle top-left interactive hint (avoids overlapping high-temp 100% handles at top-right)
		hint := p.ShapeText("点击空白处加点 · 右键节点删除", s.Of(s.FontSize(10)), 0)
		p.Text(hint, r.X+cvPadL+4, r.Y+4, t.TextDim)

		pts := curve.Get()
		if len(pts) == 0 {
			return
		}

		lineColor := t.Accent
		if disabled() {
			lineColor = t.TextDim
		}

		var areaPath ui.Path
		x0, yBase := toPlot(r, controller.CurveTempMin, 0)
		areaPath.MoveTo(x0, yBase)
		firstX, firstY := toPlot(r, pts[0][0], pts[0][1])
		areaPath.LineTo(x0, firstY)
		areaPath.LineTo(firstX, firstY)
		poly := make([][2]float32, 0, len(pts)+2)
		poly = append(poly, [2]float32{x0, firstY})
		for _, pt := range pts {
			px, py := toPlot(r, pt[0], pt[1])
			areaPath.LineTo(px, py)
			poly = append(poly, [2]float32{px, py})
		}
		xEnd, lastY := toPlot(r, controller.CurveTempMax, pts[len(pts)-1][1])
		areaPath.LineTo(xEnd, lastY)
		areaPath.LineTo(xEnd, yBase)
		areaPath.Close()
		poly = append(poly, [2]float32{xEnd, lastY})

		p.FillPathGradient(&areaPath, ui.LinearGradient{
			From:  colorAlpha(lineColor, 0.24),
			To:    colorAlpha(lineColor, 0.0),
			Angle: 180,
		})
		p.StrokePolyline(poly, 2.4, lineColor)

		// Live temperature marker
		if hasLive.Get() {
			lt := liveTemp.Get()
			if lt >= controller.CurveTempMin && lt <= controller.CurveTempMax {
				lx, _ := toPlot(r, lt, 0)
				sp := controller.InterpolateCurve(pts, lt)
				_, ly := toPlot(r, lt, sp)
				p.Line(lx, r.Y+cvPadT, lx, r.Y+r.H-cvPadB, 1.5, colorAlpha(t.Warn, 0.55))
				p.Fill(ui.Rect{X: lx - 8, Y: ly - 8, W: 16, H: 16}, t.WarnSoft, 8)
				p.Fill(ui.Rect{X: lx - 4.5, Y: ly - 4.5, W: 9, H: 9}, t.Warn, 5)
				tagTxt := fmt.Sprintf("实时 %.0f°C → %.0f%%", lt, sp)
				tag := p.ShapeText(tagTxt, s.Of(s.FontSize(10), s.FontWeight(s.Bold)), 0)
				tx := min(lx+10, r.X+r.W-cvPadR-108)
				p.Fill(ui.Rect{X: tx - 6, Y: r.Y + cvPadT + 4, W: tag.Width + 12, H: 20}, t.WarnSoft, 6)
				p.Border(ui.Rect{X: tx - 6, Y: r.Y + cvPadT + 4, W: tag.Width + 12, H: 20}, t.WarnBdr, 1, 6)
				p.Text(tag, tx, r.Y+cvPadT+7, t.Warn)
			}
		}

		sel := -1
		if selectedIdx != nil {
			sel = selectedIdx.Get()
		}

		// Draggable control point handles with index labels & RPM tooltip
		for i, pt := range pts {
			px, py := toPlot(r, pt[0], pt[1])
			active := i == st.dragging || i == st.hoverIdx || i == sel
			rad := float32(6.5)
			if i == st.dragging || i == st.hoverIdx {
				rad = 8.5
				p.Fill(ui.Rect{X: px - rad - 5, Y: py - rad - 5, W: (rad + 5) * 2, H: (rad + 5) * 2}, t.AccentSoft, rad+5)
			} else if i == sel {
				rad = 7.5
				p.Fill(ui.Rect{X: px - rad - 3, Y: py - rad - 3, W: (rad + 3) * 2, H: (rad + 3) * 2}, colorAlpha(lineColor, 0.16), rad+3)
			}
			p.Fill(ui.Rect{X: px - rad, Y: py - rad, W: rad * 2, H: rad * 2}, lineColor, rad)
			p.Fill(ui.Rect{X: px - (rad - 2.3), Y: py - (rad - 2.3), W: (rad - 2.3) * 2, H: (rad - 2.3) * 2}, t.Surface, rad-2.3)

			// Tiny node number beneath each dot (or above when near 0%)
			numTxt := p.ShapeText(fmt.Sprintf("%d", i+1), s.Of(s.FontSize(9), s.Font(MonoFont)), 0)
			ny := py + rad + 2
			if pt[1] <= 12 {
				ny = py - rad - 13
			}
			numCol := t.TextDim
			if active {
				numCol = t.Text
			}
			p.Text(numTxt, px-numTxt.Width/2, ny, numCol)

			if i == st.dragging || i == st.hoverIdx {
				estRPM := int(math.Round(pt[1])) * (controller.Fan1MaxRPM / 100)
				lbl := p.ShapeText(fmt.Sprintf("#%d  %.0f°C · %.0f%% (≈%d RPM)", i+1, pt[0], pt[1], estRPM), s.Of(s.FontSize(10), s.FontWeight(s.Bold)), 0)
				w := lbl.Width + 14
				bx := max(r.X+cvPadL, min(px-w/2, r.X+r.W-cvPadR-w))
				by := max(r.Y+4, py-31)
				p.Fill(ui.Rect{X: bx, Y: by, W: w, H: 20}, t.Surface, 6)
				p.Border(ui.Rect{X: bx, Y: by, W: w, H: 20}, lineColor, 1, 6)
				p.Text(lbl, bx+7, by+3, t.Text)
			}
		}
	})

	return el
}
