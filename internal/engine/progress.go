package engine

import (
	"context"
	"sync/atomic"
)

// Progress is how far one operation is. The operation writes it, an interface
// reads it. All methods work on nil.
type Progress struct {
	done, total atomic.Int64
	phase       atomic.Value
}

type progressKey struct{}

// WithProgress has operations started with the context report to p.
func WithProgress(ctx context.Context, p *Progress) context.Context {
	return context.WithValue(ctx, progressKey{}, p)
}

func progressOf(ctx context.Context) *Progress {
	p, _ := ctx.Value(progressKey{}).(*Progress)
	return p
}

// Begin starts a phase of total steps; 0 if that is unknown.
func (p *Progress) Begin(phase string, total int64) {
	if p != nil {
		p.phase.Store(phase)
		p.done.Store(0)
		p.total.Store(total)
	}
}

func (p *Progress) add(n int64) {
	if p != nil {
		p.done.Add(n)
	}
}

// Set is for operations that count by themselves.
func (p *Progress) Set(done, total int) {
	if p != nil {
		p.done.Store(int64(done))
		p.total.Store(int64(total))
	}
}

// Phase is what is happening, in a word.
func (p *Progress) Phase() string {
	if p == nil {
		return ""
	}
	s, _ := p.phase.Load().(string)
	return s
}

// Share is the part done, from 0 to 1. False means it cannot be told.
func (p *Progress) Share() (float64, bool) {
	if p == nil || p.total.Load() <= 0 {
		return 0, false
	}
	return min(1, float64(p.done.Load())/float64(p.total.Load())), true
}
