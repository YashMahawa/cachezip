package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/YashMahawa/cachezip/internal/engine"
)

// show keeps a line about the running operation on stderr, if that is a terminal.
func show(ctx context.Context, verb, path string, quiet bool) (context.Context, func()) {
	info, err := os.Stderr.Stat()
	if quiet || err != nil || info.Mode()&os.ModeCharDevice == 0 {
		return ctx, func() {}
	}
	p := &engine.Progress{}
	stop, stopped := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(stopped)
		tick := time.NewTicker(200 * time.Millisecond)
		defer tick.Stop()
		for {
			select {
			case <-stop:
				fmt.Fprint(os.Stderr, "\r\x1b[K")
				return
			case <-tick.C:
				now := "    "
				if share, ok := p.Share(); ok {
					now = fmt.Sprintf("%3d%%", int(share*100))
				}
				if len(path) > 56 {
					path = "…" + strings.ToValidUTF8(path[len(path)-55:], "")
				}
				fmt.Fprintf(os.Stderr, "\r\x1b[K%s %s %s", now, verb, path)
			}
		}
	}()
	return engine.WithProgress(ctx, p), func() { close(stop); <-stopped }
}

type freed struct {
	engine.Step
	Done  bool   `json:"done"`
	Freed int64  `json:"freed_bytes,omitempty"`
	Why   string `json:"why_not,omitempty"`
}

// free does what suits each cache, or only says what that would be.
func free(ctx context.Context, env engine.Env, yes, asJSON bool, out func(any, string) error) error {
	items, err := env.Scan(ctx, nil)
	if err != nil {
		return err
	}
	now, later := env.Plan(items)
	var b strings.Builder
	if !yes {
		var total int64
		for _, s := range now {
			total += s.Saves
			fmt.Fprintf(&b, "%9s  %-8s  %s\n", engine.Bytes(s.Saves), s.Action, s.Path)
		}
		switch {
		case len(now) == 0:
			b.WriteString("nothing worth doing now")
		default:
			fmt.Fprintf(&b, "\nabout %s can be freed; cachezip free --yes does it", engine.Bytes(total))
		}
		if len(later) > 0 {
			fmt.Fprintf(&b, "\n%d more are in use too recently to archive", len(later))
		}
		if now == nil {
			now = []engine.Step{}
		}
		return out(map[string]any{"now": now, "later": later, "saves_bytes": total}, b.String())
	}
	results := []freed{}
	var total int64
	for _, s := range now {
		r := freed{Step: s}
		work, end := show(ctx, map[string]string{"compress": "compressing", "archive": "archiving"}[s.Action], s.Path, asJSON)
		n, err := env.Do(work, s)
		end()
		r.Done, r.Freed = err == nil, n
		total += n
		if err != nil {
			r.Why = err.Error()
			if !asJSON {
				fmt.Printf("%9s  %s: %s\n", "skipped", s.Path, r.Why)
			}
		} else if !asJSON {
			fmt.Printf("%9s  %s\n", engine.Bytes(n), s.Path)
		}
		results = append(results, r)
		if ctx.Err() != nil {
			return errors.New("stopped; what was finished stays")
		}
	}
	return out(map[string]any{"results": results, "freed_bytes": total}, "\nfreed "+engine.Bytes(total))
}
