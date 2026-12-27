package term

import (
	"strings"
	"testing"
)

func TestParse(t *testing.T) {
	in := "a\x1b[A\x1b[1;2B\x1b[6~\r\x1b[<0;5;3M\x1b[<0;5;3m\x1b[<35;2;2M\x1b[<65;1;1M é\x7f\x1b]11;rgb:1c1c/2020/ffff\x1b\\\x1b]10;rgb:ff/ff/ff\x07\x1b[Z\x1b"
	want := "a up shift+down pgdown enter click release hover wheeldown   é backspace bg fg shift+tab esc"
	ev, rest := Parse([]byte(in))
	var got []string
	for _, e := range ev {
		got = append(got, e.Key)
	}
	if strings.Join(got, " ") != want || len(rest) != 0 || ev[5].X != 4 || ev[5].Y != 2 || ev[12].RGB != 0x1c20ff {
		t.Fatalf("\n%s\n%s", strings.Join(got, " "), want)
	}
	// A sequence cut anywhere after its first two bytes is finished by the next read.
	for _, s := range []string{"\x1b[<35;22;2M", "\x1b]11;rgb:1c1c/2020/ffff\x1b\\", "\x1b[6~"} {
		for i := 2; i < len(s); i++ {
			a, rest := Parse([]byte(s[:i]))
			b, end := Parse(append(rest, s[i:]...))
			if len(a) != 0 || len(b) != 1 || len(end) != 0 {
				t.Fatalf("%q cut at %d: %v %v", s, i, a, b)
			}
		}
	}
}

func TestText(t *testing.T) {
	if Width("hello") != 5 || Head("hello world", 6) != "hello…" || Width("日本") != 4 || Head("日本語", 4) != "日…" {
		t.Fatal(Head("hello world", 6), Head("日本語", 4))
	}
	if Tail("/a/b/target", 7) != "…target" || Clean("a\x1bb") != "a?b" {
		t.Fatal(Tail("/a/b/target", 7))
	}
	for _, l := range Wrap("one two three four five", 9) {
		if Width(l) > 9 {
			t.Fatal(l)
		}
	}
}

func TestCanvas(t *testing.T) {
	c := NewCanvas(10, 3)
	c.Box(0, 0, 10, 3, Style{})
	c.Put(1, 1, 8, "日本 and more", Style{Bold: true})
	c.Put(8, 9, 5, "outside", Style{})
	c.Tint(-5, -5, 100, 100, Mix(0, 0xffffff, .5), Style{})
	want := "╭────────╮\n│日本 an…│\n╰────────╯\n"
	if c.Text() != want {
		t.Fatalf("\n%s%s", c.Text(), want)
	}
	var b strings.Builder
	c.encode(&b, 1)
	if !strings.Contains(b.String(), "\x1b[0;1;48;") {
		t.Fatalf("%q", b.String())
	}
}
