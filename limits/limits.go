// Package limits: usage windows per connected account, so each provider's limits are shown
// (and pinned) separately.
package limits

import (
	"sort"
	"sync"
)

// Window: one usage window ("5h", "7d", "daily", "rpm"…); Used is 0..1, ResetsAt unix seconds.
type Window struct {
	Name     string  `json:"name"`
	Used     float64 `json:"used"`
	ResetsAt float64 `json:"resetsAt"`
}

// Account usage.
type Usage struct {
	Account  string   `json:"account"`
	Provider string   `json:"provider"`
	Windows  []Window `json:"windows"`
	At       int64    `json:"at"`
	Pinned   bool     `json:"pinned"`
}

type Board struct {
	mu sync.Mutex
	by map[string]*Usage
}

func NewBoard() *Board { return &Board{by: map[string]*Usage{}} }

// Observe merges windows reported for an account (by name).
func (b *Board) Observe(account, provider string, at int64, ws ...Window) {
	b.mu.Lock()
	defer b.mu.Unlock()
	u := b.by[account]
	if u == nil {
		u = &Usage{Account: account, Provider: provider}
		b.by[account] = u
	}
	u.At = at
	for _, w := range ws {
		found := false
		for i := range u.Windows {
			if u.Windows[i].Name == w.Name {
				u.Windows[i], found = w, true
			}
		}
		if !found {
			u.Windows = append(u.Windows, w)
		}
	}
}

func (b *Board) Pin(account string, on bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if u := b.by[account]; u != nil {
		u.Pinned = on
	}
}

// All: pinned accounts first, then by name.
func (b *Board) All() []Usage {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := make([]Usage, 0, len(b.by))
	for _, u := range b.by {
		c := *u
		c.Windows = append([]Window(nil), u.Windows...)
		out = append(out, c)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Pinned != out[j].Pinned {
			return out[i].Pinned
		}
		return out[i].Account < out[j].Account
	})
	return out
}

// Highest: the most used window of an account (what an auto loop should stop on).
func (b *Board) Highest(account string) (Window, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	u := b.by[account]
	if u == nil || len(u.Windows) == 0 {
		return Window{}, false
	}
	best := u.Windows[0]
	for _, w := range u.Windows[1:] {
		if w.Used > best.Used {
			best = w
		}
	}
	return best, true
}
