package main

import (
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/charmbracelet/x/ansi"
)

const (
	cellW   = 8.4
	cellH   = 18.0
	fontPx  = 14
	padX    = 18.0
	padTop  = 44.0 // room for the window bar
	padBot  = 16.0
	bgColor = "#1b1f27"
	fgColor = "#d8dee9"
)

type style struct {
	fg, bg       string
	bold, italic bool
}

type run struct {
	col  int
	text []rune
	st   style
}

// toSVG converts a frame of ANSI-styled text (truecolor SGR, as lipgloss
// renders it) into an SVG terminal window.
func toSVG(frame string, cols, rows int) string {
	w := padX*2 + float64(cols)*cellW
	h := padTop + float64(rows)*cellH + padBot
	var b strings.Builder
	fmt.Fprintf(&b, `<svg xmlns="http://www.w3.org/2000/svg" width="%.0f" height="%.0f" viewBox="0 0 %.0f %.0f">`+"\n", w, h, w, h)
	fmt.Fprintf(&b, `<rect width="100%%" height="100%%" rx="10" fill="%s"/>`+"\n", bgColor)
	for i, c := range []string{"#ff5f57", "#febc2e", "#28c840"} {
		fmt.Fprintf(&b, `<circle cx="%d" cy="20" r="6" fill="%s"/>`+"\n", 22+i*20, c)
	}
	fmt.Fprintf(&b, `<text x="%.0f" y="25" fill="#6b7280" font-family="-apple-system, Segoe UI, sans-serif" font-size="13" text-anchor="middle">ainspect</text>`+"\n", w/2)
	b.WriteString(`<g font-family="'JetBrains Mono', 'SF Mono', SFMono-Regular, Menlo, Consolas, 'DejaVu Sans Mono', monospace" font-size="` + strconv.Itoa(fontPx) + `">` + "\n")
	for y, line := range strings.Split(frame, "\n") {
		if y >= rows {
			break
		}
		runs := parseLine(line)
		top := padTop + float64(y)*cellH
		for _, r := range runs {
			if r.st.bg != "" {
				fmt.Fprintf(&b, `<rect x="%.1f" y="%.1f" width="%.1f" height="%.1f" fill="%s"/>`+"\n",
					padX+float64(r.col)*cellW, top, float64(len(r.text))*cellW, cellH, r.st.bg)
			}
		}
		for _, r := range runs {
			text := string(r.text)
			if strings.TrimSpace(text) == "" {
				continue
			}
			fg := r.st.fg
			if fg == "" {
				fg = fgColor
			}
			attrs := ""
			if r.st.bold {
				attrs += ` font-weight="bold"`
			}
			if r.st.italic {
				attrs += ` font-style="italic"`
			}
			fmt.Fprintf(&b, `<text x="%.1f" y="%.1f" fill="%s" textLength="%.1f" lengthAdjust="spacingAndGlyphs" xml:space="preserve"%s>%s</text>`+"\n",
				padX+float64(r.col)*cellW, top+cellH-5, fg, float64(len(r.text))*cellW, attrs, escape(text))
		}
	}
	b.WriteString("</g>\n</svg>\n")
	return b.String()
}

// parseLine splits a line into runs of identically styled cells.
func parseLine(line string) []run {
	var runs []run
	var st style
	col := 0
	cur := run{st: st}
	flush := func() {
		if len(cur.text) > 0 {
			runs = append(runs, cur)
		}
		cur = run{col: col, st: st}
	}
	for i := 0; i < len(line); {
		if line[i] == 0x1b && i+1 < len(line) && line[i+1] == '[' {
			j := i + 2
			for j < len(line) && (line[j] < 0x40 || line[j] > 0x7e) {
				j++
			}
			if j < len(line) && line[j] == 'm' {
				flush()
				st = applySGR(st, line[i+2:j])
				cur.st = st
			}
			i = j + 1
			continue
		}
		r, size := utf8.DecodeRuneInString(line[i:])
		i += size
		cur.text = append(cur.text, r)
		col += max(ansi.StringWidth(string(r)), 1)
	}
	flush()
	return runs
}

func applySGR(st style, params string) style {
	if params == "" {
		return style{}
	}
	p := strings.Split(params, ";")
	for k := 0; k < len(p); k++ {
		n, _ := strconv.Atoi(p[k])
		switch {
		case n == 0:
			st = style{}
		case n == 1:
			st.bold = true
		case n == 3:
			st.italic = true
		case n == 22:
			st.bold = false
		case n == 23:
			st.italic = false
		case n == 39:
			st.fg = ""
		case n == 49:
			st.bg = ""
		case (n == 38 || n == 48) && k+4 < len(p) && p[k+1] == "2":
			r, _ := strconv.Atoi(p[k+2])
			g, _ := strconv.Atoi(p[k+3])
			bl, _ := strconv.Atoi(p[k+4])
			c := fmt.Sprintf("#%02x%02x%02x", r, g, bl)
			if n == 38 {
				st.fg = c
			} else {
				st.bg = c
			}
			k += 4
		case (n == 38 || n == 48) && k+2 < len(p) && p[k+1] == "5":
			k += 2 // 256-colour: not produced by lipgloss here
		}
	}
	return st
}

func escape(s string) string {
	r := strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;")
	return r.Replace(s)
}
