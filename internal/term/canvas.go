package term

import (
	"fmt"
	"os"
	"strings"
)

// Style is how a cell looks. FG is an ANSI colour, 30-37 or 90-97, so the
// terminal's own theme decides the shade; 0 is the normal text colour.
type Style struct {
	FG                    uint8
	Bold, Dim, Under, Rev bool
}

type cell struct {
	r     rune // 0 marks the right half of a wide rune
	style Style
	bg    uint32 // 1<<24 | rgb, 0 for the terminal's background
}

// Canvas is one frame.
type Canvas struct {
	W, H  int
	cells []cell
}

func NewCanvas(w, h int) *Canvas {
	c := &Canvas{W: w, H: h, cells: make([]cell, w*h)}
	for i := range c.cells {
		c.cells[i].r = ' '
	}
	return c
}

func (c *Canvas) row(y int) []cell { return c.cells[y*c.W : (y+1)*c.W] }

// Put writes s at x,y in at most w cells and returns where it ended.
func (c *Canvas) Put(x, y, w int, s string, st Style) int {
	if y < 0 || y >= c.H || w <= 0 {
		return x
	}
	for _, r := range Head(s, min(w, c.W-x)) {
		n := runeWidth(r)
		if n == 0 || x < 0 || x+n > c.W {
			continue
		}
		for i := range n {
			at := &c.cells[y*c.W+x+i]
			at.r, at.style = r, st
			if i > 0 {
				at.r = 0
			}
		}
		x += n
	}
	return x
}

// Right writes s so that it ends just before x.
func (c *Canvas) Right(x, y, w int, s string, st Style) {
	s = Head(s, w)
	c.Put(x-Width(s), y, w, s, st)
}

// Each changes every cell in a rectangle.
func (c *Canvas) each(x, y, w, h int, f func(*cell)) {
	for j := max(0, y); j < min(c.H, y+h); j++ {
		for i := max(0, x); i < min(c.W, x+w); i++ {
			f(&c.cells[j*c.W+i])
		}
	}
}

// Tint sets the background. Tone 0 means the shade is unknown, so mark is used.
func (c *Canvas) Tint(x, y, w, h int, tone uint32, mark Style) {
	c.each(x, y, w, h, func(p *cell) {
		if tone != 0 {
			p.bg = tone
			return
		}
		p.style.Rev = p.style.Rev || mark.Rev
		p.style.Under = p.style.Under || mark.Under
		p.style.Bold = p.style.Bold || mark.Bold
	})
}

// Fade dims everything drawn so far, for a dialog to sit on.
func (c *Canvas) Fade() {
	c.each(0, 0, c.W, c.H, func(p *cell) { p.style, p.bg = Style{Dim: true}, 0 })
}

// Clear blanks a rectangle.
func (c *Canvas) Clear(x, y, w, h int) {
	c.each(x, y, w, h, func(p *cell) { *p = cell{r: ' '} })
}

// Box draws a rounded frame.
func (c *Canvas) Box(x, y, w, h int, st Style) {
	line := strings.Repeat("─", max(0, w-2))
	c.Put(x, y, w, "╭"+line+"╮", st)
	c.Put(x, y+h-1, w, "╰"+line+"╯", st)
	for j := y + 1; j < y+h-1; j++ {
		c.Put(x, j, 1, "│", st)
		c.Put(x+w-1, j, 1, "│", st)
	}
}

// Text is the frame without styling, for tests.
func (c *Canvas) Text() string {
	var b strings.Builder
	for y := range c.H {
		for _, p := range c.row(y) {
			if p.r != 0 {
				b.WriteRune(p.r)
			}
		}
		b.WriteByte('\n')
	}
	return b.String()
}

var (
	noColor   = os.Getenv("NO_COLOR") != ""
	trueColor = strings.Contains(os.Getenv("COLORTERM"), "truecolor") || strings.Contains(os.Getenv("COLORTERM"), "24bit") || os.Getenv("WT_SESSION") != ""
)

func (c *Canvas) encode(b *strings.Builder, y int) {
	var last cell
	b.WriteString("\x1b[0m")
	for _, p := range c.row(y) {
		if p.r == 0 {
			continue
		}
		if p.style != last.style || p.bg != last.bg {
			b.WriteString("\x1b[0")
			for _, f := range []struct {
				on   bool
				code string
			}{{p.style.Bold, ";1"}, {p.style.Dim, ";2"}, {p.style.Under, ";4"}, {p.style.Rev, ";7"}} {
				if f.on {
					b.WriteString(f.code)
				}
			}
			if p.style.FG != 0 && !noColor {
				fmt.Fprintf(b, ";%d", p.style.FG)
			}
			if p.bg != 0 {
				r, g, bl := p.bg>>16&255, p.bg>>8&255, p.bg&255
				if trueColor {
					fmt.Fprintf(b, ";48;2;%d;%d;%d", r, g, bl)
				} else { // the tones are close to grey
					fmt.Fprintf(b, ";48;5;%d", 232+min(23, max(0, (int(r+g+bl)/3-8+5)/10)))
				}
			}
			b.WriteByte('m')
			last = p
		}
		b.WriteRune(p.r)
	}
	b.WriteString("\x1b[0m")
}

// Mix moves a colour a share of the way toward another, as a tone for Tint.
func Mix(from, to uint32, share float64) uint32 {
	out := uint32(1)
	for _, shift := range []int{16, 8, 0} {
		a, b := float64(from>>shift&255), float64(to>>shift&255)
		out = out<<8 | uint32(a+(b-a)*share)
	}
	return out
}
