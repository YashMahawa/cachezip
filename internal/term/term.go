// Package term is the small part of a terminal library this program needs.
package term

import (
	"bytes"
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

// Event is a key press, a mouse action or news from the terminal.
type Event struct {
	// "up", "enter", "esc", "ctrl+c", "resize", the typed character, or a mouse
	// action: "click", "rclick", "drag", "hover", "release", "wheelup", "wheeldown".
	// "fg" and "bg" report the terminal's own colours in RGB.
	Key  string
	X, Y int
	RGB  uint32
}

// Term is the screen while the program owns it.
type Term struct {
	Events  chan Event
	restore func()
	last    *Canvas
}

// Open switches to raw mode and the alternate screen.
func Open() (*Term, error) {
	restore, err := rawMode()
	if err != nil {
		return nil, err
	}
	t := &Term{Events: make(chan Event, 64), restore: restore}
	// Report all mouse movement, and ask for the text and background colours.
	os.Stdout.WriteString("\x1b[?1049h\x1b[?25l\x1b[?1003h\x1b[?1006h\x1b]10;?\x07\x1b]11;?\x07")
	go func() {
		buf := make([]byte, 1024)
		var rest []byte
		for {
			n, err := os.Stdin.Read(buf)
			if err != nil {
				t.Events <- Event{Key: "ctrl+c"}
				return
			}
			var events []Event
			events, rest = Parse(append(rest, buf[:n]...))
			for _, e := range events {
				t.Events <- e
			}
		}
	}()
	watchResize(t.Events)
	return t, nil
}

// Close puts the terminal back.
func (t *Term) Close() {
	os.Stdout.WriteString("\x1b[0m\x1b[?1006l\x1b[?1003l\x1b[?25h\x1b[?1049l")
	t.restore()
}

// Draw shows a frame, sending only the lines that changed.
func (t *Term) Draw(c *Canvas) {
	var b strings.Builder
	fresh := t.last == nil || t.last.W != c.W || t.last.H != c.H
	if fresh {
		b.WriteString("\x1b[0m\x1b[2J")
	}
	for y := range c.H {
		if fresh || !slices.Equal(c.row(y), t.last.row(y)) {
			fmt.Fprintf(&b, "\x1b[%d;1H", y+1)
			c.encode(&b, y)
		}
	}
	t.last = c
	if b.Len() > 0 {
		os.Stdout.WriteString(b.String())
	}
}

var final = map[byte]string{'A': "up", 'B': "down", 'C': "right", 'D': "left", 'H': "home", 'F': "end", 'Z': "shift+tab"}
var tilde = map[string]string{"1": "home", "4": "end", "5": "pgup", "6": "pgdown", "3": "delete", "7": "home", "8": "end"}
var mouse = map[int]string{0: "click", 2: "rclick", 32: "drag", 35: "hover", 64: "wheelup", 65: "wheeldown"}
var control = map[byte]string{0x1b: "esc", '\r': "enter", '\n': "enter", '\t': "tab", 0x7f: "backspace", 8: "backspace", 3: "ctrl+c"}

// Parse turns raw input into events. It also returns the start of a sequence
// that has not fully arrived, to be put before the next input.
func Parse(b []byte) (out []Event, rest []byte) {
	for len(b) > 0 {
		c := b[0]
		switch {
		case c == 0x1b && len(b) > 1 && b[1] == ']': // a colour report
			end := bytes.IndexAny(b[2:], "\x07\x1b") + 2
			if end < 2 || b[end] == 0x1b && end+1 == len(b) {
				return out, b
			}
			if e, ok := colour(string(b[2:end])); ok {
				out = append(out, e)
			}
			if b[end] == 0x1b {
				end++
			}
			b = b[end+1:]
		case c == 0x1b && len(b) > 1 && (b[1] == '[' || b[1] == 'O'):
			end := 2
			for end < len(b) && (b[end] < 0x40 || b[end] > 0x7e) {
				end++
			}
			if end == len(b) {
				return out, b
			}
			if e := sequence(string(b[2:end]), b[end]); e.Key != "" {
				out = append(out, e)
			}
			b = b[end+1:]
		case c < 0x20 || c == 0x7f:
			if k := control[c]; k != "" {
				out = append(out, Event{Key: k})
			}
			b = b[1:]
		default:
			if !utf8.FullRune(b) {
				return out, b
			}
			r, n := utf8.DecodeRune(b)
			out = append(out, Event{Key: string(r)})
			b = b[n:]
		}
	}
	return out, nil
}

func sequence(params string, end byte) Event {
	if !strings.HasPrefix(params, "<") {
		if end == '~' {
			return Event{Key: tilde[params]}
		}
		if k := final[end]; k != "" && strings.HasSuffix(params, ";2") {
			return Event{Key: "shift+" + k}
		}
		return Event{Key: final[end]}
	}
	p := strings.Split(params[1:], ";")
	if len(p) != 3 {
		return Event{}
	}
	button, _ := strconv.Atoi(p[0])
	x, _ := strconv.Atoi(p[1])
	y, _ := strconv.Atoi(p[2])
	e := Event{Key: mouse[button&^(4|8|16)], X: x - 1, Y: y - 1} // without shift, alt, ctrl
	if end == 'm' {
		e.Key = "release"
	}
	return e
}

// colour reads "11;rgb:1c1c/1c1c/1c1c".
func colour(s string) (Event, bool) {
	which, spec, _ := strings.Cut(s, ";")
	key := map[string]string{"10": "fg", "11": "bg"}[which]
	parts := strings.Split(strings.TrimPrefix(spec, "rgb:"), "/")
	if key == "" || len(parts) != 3 {
		return Event{}, false
	}
	var rgb uint32
	for _, p := range parts {
		if len(p) < 2 {
			return Event{}, false
		}
		v, err := strconv.ParseUint(p[:2], 16, 8)
		if err != nil {
			return Event{}, false
		}
		rgb = rgb<<8 | uint32(v)
	}
	return Event{Key: key, RGB: rgb}, true
}
