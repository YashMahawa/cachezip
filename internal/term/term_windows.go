package term

import (
	"os"
	"time"

	"golang.org/x/sys/windows"
)

func rawMode() (func(), error) {
	in, out := windows.Handle(os.Stdin.Fd()), windows.Handle(os.Stdout.Fd())
	var oldIn, oldOut uint32
	if err := windows.GetConsoleMode(in, &oldIn); err != nil {
		return nil, err
	}
	if err := windows.GetConsoleMode(out, &oldOut); err != nil {
		return nil, err
	}
	raw := oldIn &^ (windows.ENABLE_ECHO_INPUT | windows.ENABLE_LINE_INPUT | windows.ENABLE_PROCESSED_INPUT | windows.ENABLE_QUICK_EDIT_MODE)
	raw |= windows.ENABLE_VIRTUAL_TERMINAL_INPUT | windows.ENABLE_EXTENDED_FLAGS
	if err := windows.SetConsoleMode(in, raw); err != nil {
		return nil, err
	}
	if err := windows.SetConsoleMode(out, oldOut|windows.ENABLE_PROCESSED_OUTPUT|windows.ENABLE_VIRTUAL_TERMINAL_PROCESSING); err != nil {
		windows.SetConsoleMode(in, oldIn)
		return nil, err
	}
	return func() {
		windows.SetConsoleMode(in, oldIn)
		windows.SetConsoleMode(out, oldOut)
	}, nil
}

// Size is the terminal's width and height in cells.
func (t *Term) Size() (int, int) {
	var info windows.ConsoleScreenBufferInfo
	if windows.GetConsoleScreenBufferInfo(windows.Handle(os.Stdout.Fd()), &info) != nil {
		return 80, 24
	}
	return int(info.Window.Right-info.Window.Left) + 1, int(info.Window.Bottom-info.Window.Top) + 1
}

// Windows has no resize signal, so the size is checked twice a second.
func watchResize(events chan<- Event) {
	t := &Term{}
	go func() {
		w, h := t.Size()
		for range time.Tick(500 * time.Millisecond) {
			if nw, nh := t.Size(); nw != w || nh != h {
				w, h = nw, nh
				events <- Event{Key: "resize"}
			}
		}
	}()
}
