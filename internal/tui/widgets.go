package tui

import (
	"image/color"
	"math"
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/inferal-oss/ainspect/internal/theme"
)

var (
	colBorder   = theme.Border
	colBorderHi = theme.Accent
	colOK       = theme.OK
	colWarn     = theme.Warn
	colErr      = theme.Err
)

var (
	styleDim    = lipgloss.NewStyle().Foreground(theme.Dim)
	styleText   = lipgloss.NewStyle().Foreground(theme.Text)
	styleTitle  = lipgloss.NewStyle().Foreground(theme.Title).Bold(true)
	styleHeader = lipgloss.NewStyle().Foreground(theme.Accent).Bold(true)
	styleKey    = lipgloss.NewStyle().Foreground(theme.Accent).Bold(true)
	gradStyle   = theme.Grad
)

func clamp01(f float64) float64 { return theme.Clamp01(f) }

// box draws a rounded panel with the title embedded in the top border and
// one cell of horizontal padding. Body lines are truncated or padded to fit
// exactly boxInner(w) cells.
func box(title, right string, body []string, w, h int, focused bool) string {
	if w < 4 || h < 2 {
		return ""
	}
	bc := colBorder
	if focused {
		bc = colBorderHi
	}
	bs := lipgloss.NewStyle().Foreground(bc)
	inner := w - 2

	t := ""
	if title != "" {
		t = " " + styleTitle.Render(title) + " "
		if ansi.StringWidth(t) > w-3 {
			t = ansi.Truncate(t, w-3, "")
		}
	}
	rt, end := "", "╮"
	if right != "" {
		rt, end = " "+right+" ", "─╮"
	}
	fill := w - 2 - ansi.StringWidth(t) - ansi.StringWidth(rt) - ansi.StringWidth(end)
	if fill < 0 {
		rt, end = "", "╮"
		fill = max(w-2-ansi.StringWidth(t)-1, 0)
	}
	var b strings.Builder
	b.WriteString(bs.Render("╭─"))
	b.WriteString(t)
	b.WriteString(bs.Render(strings.Repeat("─", fill)))
	b.WriteString(rt)
	b.WriteString(bs.Render(end))
	b.WriteByte('\n')
	side := bs.Render("│")
	for i := 0; i < h-2; i++ {
		line := ""
		if i < len(body) {
			line = body[i]
		}
		b.WriteString(side)
		b.WriteByte(' ')
		b.WriteString(fit(line, boxInner(w)))
		b.WriteByte(' ')
		b.WriteString(side)
		b.WriteByte('\n')
	}
	b.WriteString(bs.Render("╰" + strings.Repeat("─", inner) + "╯"))
	return b.String()
}

// boxInner is the content width of a box of outer width w.
func boxInner(w int) int { return w - 4 }

// selectedRow renders a row as a solid highlight bar. Inner styling is
// dropped so the background is uninterrupted and the row reads at a glance.
func selectedRow(line string, w int, active bool) string {
	st := styleSelected
	if !active {
		st = styleSelectedDim
	}
	return st.Render(fit(ansi.Strip(line), w))
}

var (
	styleSelected    = lipgloss.NewStyle().Background(theme.Accent).Foreground(lipgloss.Color("#1b1f27")).Bold(true)
	styleSelectedDim = lipgloss.NewStyle().Background(theme.SelBg).Foreground(theme.Title).Bold(true)
)

// fit truncates or right-pads s (which may contain ANSI) to exactly w cells.
func fit(s string, w int) string {
	if w <= 0 {
		return ""
	}
	sw := ansi.StringWidth(s)
	if sw > w {
		return ansi.Truncate(s, w, "…")
	}
	return s + strings.Repeat(" ", w-sw)
}

// padLeft right-aligns plain text in w cells.
func padLeft(s string, w int) string {
	sw := ansi.StringWidth(s)
	if sw >= w {
		return ansi.Truncate(s, w, "")
	}
	return strings.Repeat(" ", w-sw) + s
}

var brailleLeft = [4]rune{0x40, 0x04, 0x02, 0x01}  // bottom → top
var brailleRight = [4]rune{0x80, 0x20, 0x10, 0x08} // bottom → top

// graph renders values (each in [0,1]) as a braille area chart, newest on
// the right, two samples per cell, coloured by height.
func graph(vals []float64, w, h int) []string {
	n := 2 * w
	pts := make([]float64, n)
	if len(vals) > n {
		vals = vals[len(vals)-n:]
	}
	copy(pts[n-len(vals):], vals)
	levels := 4 * h
	lines := make([]string, h)
	for r := 0; r < h; r++ {
		fromBottom := h - 1 - r
		style := gradStyle(float64(fromBottom) / float64(max(h-1, 1)))
		var sb strings.Builder
		for x := 0; x < w; x++ {
			var bits rune
			for side, v := range []float64{pts[2*x], pts[2*x+1]} {
				lv := int(math.Round(clamp01(v) * float64(levels)))
				if v > 0 && lv == 0 && fromBottom == 0 {
					lv = 1 // keep any activity visible
				}
				k := min(max(lv-fromBottom*4, 0), 4)
				for d := 0; d < k; d++ {
					if side == 0 {
						bits |= brailleLeft[d]
					} else {
						bits |= brailleRight[d]
					}
				}
			}
			sb.WriteRune(0x2800 + bits)
		}
		lines[r] = style.Render(sb.String())
	}
	return lines
}

var sparkChars = []rune("▁▂▃▄▅▆▇█")

// sparkline renders the last w values (each in [0,1]) as one row of blocks.
func sparkline(vals []float64, w int) string {
	if len(vals) > w {
		vals = vals[len(vals)-w:]
	}
	var b strings.Builder
	b.WriteString(strings.Repeat(" ", w-len(vals)))
	for _, v := range vals {
		v = clamp01(v)
		if v == 0 {
			b.WriteString(styleDim.Render("·"))
			continue
		}
		i := int(math.Round(v * float64(len(sparkChars)-1)))
		b.WriteString(gradStyle(v).Render(string(sparkChars[i])))
	}
	return b.String()
}

// meter renders a btop-style bar of w cells filled to f.
func meter(f float64, w int) string {
	f = clamp01(f)
	filled := int(math.Round(f * float64(w)))
	var b strings.Builder
	for i := 0; i < w; i++ {
		if i < filled {
			b.WriteString(gradStyle(float64(i) / float64(max(w-1, 1))).Render("■"))
		} else {
			b.WriteString(styleDim.Render("■"))
		}
	}
	return b.String()
}

// setAccent recolours the UI accent: focused borders, headers, key hints and
// the selection bar. When tint is set, unfocused borders take a muted shade
// of it too, so the whole screen reads as the accent at a glance.
func setAccent(c color.Color, tint bool) {
	colBorderHi = c
	styleHeader = lipgloss.NewStyle().Foreground(c).Bold(true)
	styleKey = lipgloss.NewStyle().Foreground(c).Bold(true)
	styleSelected = lipgloss.NewStyle().Background(c).Foreground(lipgloss.Color("#1b1f27")).Bold(true)
	colBorder = theme.Border
	if tint {
		colBorder = theme.Blend(theme.Border, c, 0.5)
	}
}
