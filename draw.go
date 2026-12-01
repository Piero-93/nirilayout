package nirilayout

import (
	"fmt"
	"slices"
	"strings"

	"github.com/diamondburned/gotk4/pkg/cairo"
	"github.com/diamondburned/gotk4/pkg/gtk/v4"
)

const drawingSize = 200

type placedOutput struct {
	name           string
	style          outputStyle
	xp, yp, wp, hp int
	output         *Output
}

// Niri repositions outputs from scratch every time the output configuration
// changes (which includes monitors disconnecting and connecting). The following
// algorithm is used for positioning outputs.
//   - Collect all connected monitors and their logical sizes.
//   - Sort them by their name. This makes it so the automatic positioning does
//     not depend on the order the monitors are connected. This is important
//     because the connection order is non-deterministic at compositor startup.
//   - Try to place every output with explicitly configured position, in order.
//     If the output overlaps previously placed outputs, place it to the right
//     of all previously placed outputs. In this case, niri will also print a
//     warning.
//   - Place every output without explicitly configured position by putting it
//     to the right of all previously placed outputs.
func placeOutputs(outputs []*Output) []placedOutput {
	slices.SortFunc(outputs, func(a, b *Output) int {
		return strings.Compare(a.Name, b.Name)
	})

	var placed []placedOutput

	autoX := 0

	// place outputs with explicitly configured position
	for _, output := range outputs {
		if output.Position == nil {
			continue
		}

		x, y, w, h := output.LogicalRect()

		overlap := false
		for _, placedOutput := range placed {
			xp, yp, wp, hp := placedOutput.xp, placedOutput.yp, placedOutput.wp, placedOutput.hp
			if x+w > xp && x < xp+wp && y+h > yp && y < yp+hp {
				overlap = true
				break
			}
		}
		if overlap {
			x = autoX
			y = 0
		}
		name := output.Name
		if output.NameOverride != "" {
			name = output.NameOverride
		}
		placed = append(placed, placedOutput{
			name:   name,
			style:  output.resolvedStyle,
			xp:     x,
			yp:     y,
			wp:     w,
			hp:     h,
			output: output,
		})
		autoX = max(autoX, x+w)
	}

	// place outputs without explicitly configured position
	for _, output := range outputs {
		if output.Position != nil {
			continue
		}

		_, _, w, h := output.LogicalRect()
		x := autoX
		y := 0
		name := output.Name
		if output.NameOverride != "" {
			name = output.NameOverride
		}
		placed = append(placed, placedOutput{
			name:   name,
			style:  output.resolvedStyle,
			xp:     x,
			yp:     y,
			wp:     w,
			hp:     h,
			output: output,
		})
		autoX = x + w
	}

	return placed
}

// previewGapFraction caps the empty space the preview keeps between two
// outputs that do not touch, as a fraction of the smallest output's size on
// that axis. A wider gap is drawn at this size instead.
const previewGapFraction = 8

// compactGaps rearranges placed outputs for the preview only: it moves the
// arrangement to the origin and shrinks every empty gap between outputs down
// to a small fixed size. Outputs placed far apart on purpose (a mirrored
// layout keeps the external monitor at x=10000 so the pointer cannot reach it)
// would otherwise be drawn as two specks at opposite ends of the preview. The
// gap stays visible, so the preview still shows the outputs are not adjacent.
func compactGaps(placed []placedOutput) []placedOutput {
	if len(placed) == 0 {
		return placed
	}

	minW, minH := placed[0].wp, placed[0].hp
	for _, p := range placed {
		minW = min(minW, p.wp)
		minH = min(minH, p.hp)
	}

	xs := make([][2]int, len(placed))
	ys := make([][2]int, len(placed))
	for i, p := range placed {
		xs[i] = [2]int{p.xp, p.xp + p.wp}
		ys[i] = [2]int{p.yp, p.yp + p.hp}
	}
	mapX := compactAxis(xs, max(minW/previewGapFraction, 1))
	mapY := compactAxis(ys, max(minH/previewGapFraction, 1))

	out := make([]placedOutput, len(placed))
	for i, p := range placed {
		p.xp = mapX(p.xp)
		p.yp = mapY(p.yp)
		out[i] = p
	}
	return out
}

// compactAxis takes the spans [start, end) the outputs cover on one axis and
// returns a function mapping a span start to its compacted coordinate:
// overlapping or touching spans are merged into runs, the first run starts at
// 0, and the gap before every other run is at most maxGap.
func compactAxis(spans [][2]int, maxGap int) func(int) int {
	sorted := slices.Clone(spans)
	slices.SortFunc(sorted, func(a, b [2]int) int { return a[0] - b[0] })

	type run struct{ start, end, shift int }
	var runs []run
	for _, s := range sorted {
		if n := len(runs); n > 0 && s[0] <= runs[n-1].end {
			runs[n-1].end = max(runs[n-1].end, s[1])
			continue
		}
		runs = append(runs, run{start: s[0], end: s[1]})
	}

	// shift is what gets subtracted from every coordinate inside the run.
	newEnd := 0
	for i := range runs {
		newStart := 0
		if i > 0 {
			newStart = newEnd + min(runs[i].start-runs[i-1].end, maxGap)
		}
		runs[i].shift = runs[i].start - newStart
		newEnd = newStart + (runs[i].end - runs[i].start)
	}

	return func(v int) int {
		for i := len(runs) - 1; i >= 0; i-- {
			if v >= runs[i].start {
				return v - runs[i].shift
			}
		}
		return v - runs[0].shift
	}
}

func drawLayout(layout Layout) *gtk.DrawingArea {
	outputs := compactGaps(placeOutputs(layout.Outputs))

	da := gtk.NewDrawingArea()
	layoutWidth := float64(drawingSize)
	layoutHeight := float64(drawingSize)
	for _, o := range outputs {
		layoutWidth = max(layoutWidth, float64(o.xp)+float64(o.wp))
		layoutHeight = max(layoutHeight, float64(o.yp)+float64(o.hp))
	}
	scale := min(drawingSize/layoutWidth, drawingSize/layoutHeight)
	da.SetSizeRequest(int(layoutWidth*scale), int(layoutHeight*scale))

	da.SetDrawFunc(func(drawingArea *gtk.DrawingArea, cr *cairo.Context, width, height int) {
		cr.SetSourceRGBA(0, 0, 0, 0)
		cr.Paint()
		cr.MoveTo(0, 0)

		if len(outputs) == 0 {
			msg := T("No preview available")
			extents := cr.TextExtents(msg)
			cr.MoveTo(float64(width)/2-extents.Width/2-extents.XBearing, float64(height)/2-extents.Height/2-extents.YBearing)
			cr.SetSourceRGBA(rgba(gray400))
			cr.ShowText(msg)
			return
		}

		for _, o := range outputs {
			x, y, w, h := float64(o.xp)*scale, float64(o.yp)*scale,
				float64(o.wp)*scale, float64(o.hp)*scale
			borderWidth := float64(o.style.borderWidth)

			cr.Rectangle(x, y, w, h)
			cr.SetSourceRGBA(rgba(o.style.fillColor))
			cr.FillPreserve()
			cr.ClipPreserve()
			cr.SetLineWidth(borderWidth * 2)
			cr.SetSourceRGBA(rgba(o.style.borderColor))
			cr.Stroke()
			cr.ResetClip()

			cr.SelectFontFace(o.style.fontFamily, o.style.fontStyle, o.style.fontWeight)
			cr.SetFontSize(o.style.fontSize)
			cr.SetSourceRGBA(rgba(o.style.textColor))

			lines := []string{o.name}
			if !o.style.hideDetails {
				rw, rh := o.output.Resolution()
				scale := 1.0
				if o.output.Scale != 0 {
					scale = o.output.Scale
				}
				lines = append(lines,
					fmt.Sprintf("%dx%d", rw, rh),
					fmt.Sprintf("%.2g×", scale),
				)
			}
			extents := make([]cairo.TextExtents, len(lines))
			totalHeight := 0.0
			for i, line := range lines {
				ex := cr.TextExtents(line)
				extents[i] = ex
				totalHeight += ex.Height
				if i != len(lines)-1 {
					totalHeight += float64(o.style.lineSpacing)
				}
			}

			py := y + h/2 - totalHeight/2
			for i, line := range lines {
				ex := extents[i]
				cr.MoveTo(x+w/2-ex.Width/2-ex.XBearing, py-ex.YBearing)
				cr.ShowText(line)
				py += ex.Height
				py += float64(o.style.lineSpacing)
				if i == 0 {
					cr.SetSourceRGBA(rgba(applyBrightness(o.style.textColor, 0.8)))
				}
			}
		}
	})

	return da
}
