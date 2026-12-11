// Package prefix keeps a session's cached prompt prefix stable across turns, for any provider
// with prefix caching (Anthropic, OpenAI, Gemini, DeepSeek…: all cache "tools → system →
// messages" by exact prefix).
//
// Rule: anything that changes between turns goes into the message, never into the tools or the
// system prompt. A mode switch narrows tools through a Guard (checked at tool-call time, outside
// the prompt) and widens the schema only when the new mode needs a tool the session lacks.
package prefix

import (
	"slices"
	"strings"
)

// WarmMs: the cache is treated as warm this long after the last request (1h TTL minus margin).
const WarmMs = 55 * 60 * 1000

// Snapshot: what the session's cached prefix was built from.
type Snapshot struct {
	ModeID string `json:"modeId"`
	System string `json:"system"`
	// Tools: tool schemas of the session; nil = the provider's default set.
	Tools []string `json:"tools"`
	// Deny: tools whose schemas were removed from the session.
	Deny []string `json:"deny,omitempty"`
	// Caps: prefix-shaping capabilities (supervisor sub-agents, code index, skills…), only widened.
	Caps map[string]bool `json:"caps,omitempty"`
	At   int64           `json:"at"`
}

// Turn: what the current mode would send this turn.
type Turn struct {
	ModeID, ModeLabel string
	System            string
	Tools             []string // nil = provider default
	Deny              []string
	Caps              map[string]bool
	Notes             []string // per-message guidance (plan progress, task profile…)
}

// Guard: the current mode's tool limits, enforced when a tool is called (MCP tools pass).
type Guard struct {
	Label string   `json:"label"`
	Allow []string `json:"allow,omitempty"`
	Deny  []string `json:"deny,omitempty"`
}

// Result: what to send.
type Result struct {
	System string
	Tools  []string
	Deny   []string
	Caps   map[string]bool
	Guard  *Guard
	Notes  []string
	// Kept: the earlier prefix is reused; Widened: it had to grow once (one cache re-write).
	Kept, Widened bool
}

// Stabilize decides the prefix for this turn and updates snap (nil or cold → a fresh snapshot).
func Stabilize(snap *Snapshot, t Turn, warm bool, now int64) (*Snapshot, Result) {
	if snap == nil || !warm {
		s := &Snapshot{ModeID: t.ModeID, System: t.System, Tools: slices.Clone(t.Tools), Deny: slices.Clone(t.Deny), Caps: cloneCaps(t.Caps), At: now}
		return s, Result{System: t.System, Tools: t.Tools, Deny: t.Deny, Caps: t.Caps, Notes: t.Notes}
	}
	snap.At = now
	var notes []string
	if t.ModeID != snap.ModeID {
		notes = append(notes, `The chat is now in the "`+t.ModeLabel+`" mode. Its rules below apply from now on and override the rules of earlier modes in the system prompt.`)
	}
	notes = append(notes, NewParagraphs(snap.System, t.System)...)
	widened := false
	if snap.Tools != nil {
		if t.Tools == nil {
			snap.Tools, widened = nil, true
		} else {
			for _, x := range t.Tools {
				if !slices.Contains(snap.Tools, x) {
					snap.Tools, widened = append(snap.Tools, x), true
				}
			}
		}
	}
	keep := slices.DeleteFunc(slices.Clone(snap.Deny), func(x string) bool { return !slices.Contains(t.Deny, x) })
	if len(keep) != len(snap.Deny) {
		widened = true
	}
	snap.Deny = keep
	for k, v := range t.Caps {
		if v && !snap.Caps[k] {
			if snap.Caps == nil {
				snap.Caps = map[string]bool{}
			}
			snap.Caps[k], widened = true, true
		}
	}
	g := &Guard{Label: t.ModeLabel, Allow: slices.Clone(t.Tools)}
	for _, x := range t.Deny {
		if !slices.Contains(snap.Deny, x) {
			g.Deny = append(g.Deny, x)
		}
	}
	if g.Allow == nil && len(g.Deny) == 0 {
		g = nil
	}
	return snap, Result{System: snap.System, Tools: slices.Clone(snap.Tools), Deny: slices.Clone(snap.Deny), Caps: cloneCaps(snap.Caps),
		Guard: g, Notes: append(notes, t.Notes...), Kept: true, Widened: widened}
}

// Blocks: whether a tool call is outside the guard (MCP tools always pass).
func (g *Guard) Blocks(tool string) bool {
	if g == nil || tool == "" || strings.HasPrefix(tool, "mcp__") {
		return false
	}
	if slices.Contains(g.Deny, tool) {
		return true
	}
	return len(g.Allow) > 0 && !slices.Contains(g.Allow, tool)
}

// NewParagraphs: paragraphs of next that old does not have.
func NewParagraphs(old, next string) []string {
	have := map[string]bool{}
	for _, p := range Paragraphs(old) {
		have[p] = true
	}
	var out []string
	for _, p := range Paragraphs(next) {
		if !have[p] {
			out = append(out, p)
		}
	}
	return out
}

func Paragraphs(s string) []string {
	var out []string
	for _, p := range strings.Split(s, "\n\n") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// WithNotes appends per-turn guidance to the user's message.
func WithNotes(prompt string, notes []string) string {
	var keep []string
	for _, n := range notes {
		if n = strings.TrimSpace(n); n != "" {
			keep = append(keep, n)
		}
	}
	if len(keep) == 0 {
		return prompt
	}
	return prompt + "\n\n<turn-context>\n" + strings.Join(keep, "\n\n") + "\n</turn-context>"
}

func cloneCaps(m map[string]bool) map[string]bool {
	if m == nil {
		return nil
	}
	out := make(map[string]bool, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}
