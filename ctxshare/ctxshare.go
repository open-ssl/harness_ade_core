// Package ctxshare: a shared, model-independent chat context.
//
// The prompt cache belongs to one model on one account; switching models (manually, or to
// another provider) starts cold and would re-send the whole history. Instead the new model gets a
// Digest: a compact, sectioned markdown note with fixed headings and an index line, so any model
// finds what it needs quickly. It is also written to a memory vault (e.g. Obsidian) as the chat's
// durable context, and every model reads the same note.
package ctxshare

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// Fixed section order and anchors: models learn the layout once, readers can jump by anchor.
var Sections = []string{"Goal", "Decisions", "Plan", "Files", "Done", "Open", "Recent"}

// Digest of a chat.
type Digest struct {
	ChatID                             string
	Title                              string
	Model                              string // who worked on it last
	Goal                               string
	Decisions, Plan, Files, Done, Open []string
	Recent                             []Turn // the last few exchanges, verbatim but clipped
}

type Turn struct{ User, Assistant string }

// MaxChars keeps the digest a fraction of a typical cached history (~6k tokens).
const MaxChars = 24_000

// Markdown renders the digest with an index line and stable anchors.
func (d Digest) Markdown() string {
	var b strings.Builder
	fmt.Fprintf(&b, "---\nchat: %s\nmodel: %s\n---\n# %s\n\n", d.ChatID, d.Model, d.Title)
	b.WriteString("Index: " + strings.Join(func() []string {
		var l []string
		for _, s := range Sections {
			l = append(l, "[["+"#"+s+"]]")
		}
		return l
	}(), " · ") + "\n\n")
	list := func(h string, items []string) {
		fmt.Fprintf(&b, "## %s\n", h)
		if len(items) == 0 {
			b.WriteString("- (none)\n\n")
			return
		}
		for _, it := range items {
			b.WriteString("- " + strings.TrimSpace(it) + "\n")
		}
		b.WriteString("\n")
	}
	fmt.Fprintf(&b, "## Goal\n%s\n\n", strings.TrimSpace(d.Goal))
	list("Decisions", d.Decisions)
	list("Plan", d.Plan)
	list("Files", d.Files)
	list("Done", d.Done)
	list("Open", d.Open)
	b.WriteString("## Recent\n")
	for _, t := range d.Recent {
		fmt.Fprintf(&b, "**User:** %s\n\n**Assistant:** %s\n\n", clip(t.User, 1200), clip(t.Assistant, 2000))
	}
	s := b.String()
	if r := []rune(s); len(r) > MaxChars {
		s = string(r[:MaxChars]) + "\n…"
	}
	return s
}

// Seed: the first message context for a model taking over the chat.
func (d Digest) Seed() string {
	return "You are taking over this chat from another model. Its shared context follows; use it instead of asking for history.\n\n" + d.Markdown()
}

// WriteVault stores the digest as <vault>/chats/<chatID>.md (atomic). vault "" = skip.
func (d Digest) WriteVault(vault string) (string, error) {
	if vault == "" {
		return "", nil
	}
	p := filepath.Join(vault, "chats", d.ChatID+".md")
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return "", err
	}
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, []byte(d.Markdown()), 0o644); err != nil {
		return "", err
	}
	return p, os.Rename(tmp, p)
}

func clip(s string, n int) string {
	r := []rune(strings.TrimSpace(s))
	if len(r) > n {
		return string(r[:n]) + "…"
	}
	return string(r)
}
