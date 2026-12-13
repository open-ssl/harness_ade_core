package supervisor

// Reconnaissance: the harness itself fans a read-only question out to scouts, in parallel, before
// the lead's first turn. The lead no longer has to decide to delegate (models prefer to read the
// code themselves, one call per round trip, which is the slowest way): it gets the findings of
// all scouts in one prompt and answers or edits from them. Provider-independent: a scout is an
// ordinary read-only Task on the light or mid tier, whatever model runs it.

import (
	"fmt"
	"path"
	"sort"
	"strings"
)

const (
	// ReconMinFiles: below this a project is small enough for one agent to read: no fan-out.
	ReconMinFiles = 30
	// ReconCalls: tool calls a scout may use before the host forces its final report;
	// ReconTimeoutSec: its hard time budget, so one slow scout cannot hold the whole phase.
	ReconCalls      = 8
	ReconTimeoutSec = 25
)

// Area is one slice of the project, read by one scout.
type Area struct {
	Name  string   // short label, e.g. "internal/agent + internal/claude"
	Paths []string // directories (or files) of the slice
	Files int
}

// containers: top-level directories that hold several independent units one level down.
var containers = map[string]bool{
	"internal": true, "src": true, "services": true, "cmd": true, "pkg": true, "apps": true,
	"packages": true, "lib": true, "app": true, "modules": true, "crates": true,
}

// skippedDirs / skippedExt: generated or binary content no scout should read.
var skippedDirs = map[string]bool{
	"node_modules": true, "vendor": true, "dist": true, "build": true, "out": true, "target": true,
	".git": true, ".venv": true, "venv": true, "__pycache__": true, ".next": true, "coverage": true,
	"dist-wails": true, ".self_ide": true,
}
var skippedExt = map[string]bool{
	".png": true, ".jpg": true, ".jpeg": true, ".gif": true, ".ico": true, ".icns": true, ".svg": true,
	".woff": true, ".woff2": true, ".ttf": true, ".pdf": true, ".zip": true, ".gz": true, ".lock": true,
	".sum": true, ".map": true, ".min.js": true, ".dmg": true, ".exe": true, ".bin": true, ".db": true,
}

// unitOf: the directory a file belongs to for balancing: the first path component, or the first two
// under a container ("internal/agent"). Root-level files belong to no unit.
func unitOf(file string) string {
	parts := strings.Split(file, "/")
	if len(parts) < 2 {
		return ""
	}
	if skippedDirs[parts[0]] {
		return ""
	}
	if containers[parts[0]] && len(parts) >= 3 {
		return parts[0] + "/" + parts[1]
	}
	return parts[0]
}

// SplitAreas groups the project's tracked files (paths relative to the root, slash separated) into
// at most n balanced areas. nil when the project is small (under ReconMinFiles) or has a single unit.
func SplitAreas(files []string, n int) []Area {
	if n < 2 {
		return nil
	}
	count := map[string]int{}
	total := 0
	for _, f := range files {
		if skippedExt[strings.ToLower(path.Ext(f))] {
			continue
		}
		u := unitOf(f)
		if u == "" {
			continue
		}
		count[u]++
		total++
	}
	if total < ReconMinFiles || len(count) < 2 {
		return nil
	}
	units := make([]string, 0, len(count))
	for u := range count {
		units = append(units, u)
	}
	sort.Slice(units, func(i, j int) bool {
		if count[units[i]] != count[units[j]] {
			return count[units[i]] > count[units[j]]
		}
		return units[i] < units[j]
	})
	if n > len(units) {
		n = len(units)
	}
	// Largest unit first into the lightest area: balanced slices, so no scout is the slow one.
	areas := make([]Area, n)
	for _, u := range units {
		k := 0
		for i := range areas {
			if areas[i].Files < areas[k].Files {
				k = i
			}
		}
		areas[k].Paths = append(areas[k].Paths, u)
		areas[k].Files += count[u]
	}
	out := areas[:0]
	for _, a := range areas {
		if len(a.Paths) == 0 {
			continue
		}
		sort.Strings(a.Paths)
		a.Name = strings.Join(a.Paths, ", ")
		out = append(out, a)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Paths[0] < out[j].Paths[0] })
	return out
}

// ReconOptions: limits and helpers of a scouting round.
type ReconOptions struct {
	MaxToolCalls int // per scout (0 = ReconCalls)
	TimeoutSec   int // per scout (0 = ReconTimeoutSec)
	// Prescan returns the host's own grep of the area for the request (matches with context lines, capped).
	// The scout starts from it instead of spending its first round trips on searching. May be nil.
	Prescan func(Area) string
}

// ReconPlan: one read-only scout task per area, all independent (they run at the same time).
// tier is the executor tier ("mid" falls back to light when the host has no mid model).
func ReconPlan(question string, areas []Area, tier string) Plan {
	return ReconPlanWith(question, areas, tier, ReconOptions{})
}

// ReconPlanWith: ReconPlan with explicit limits and a prescan.
func ReconPlanWith(question string, areas []Area, tier string, o ReconOptions) Plan {
	if o.MaxToolCalls <= 0 {
		o.MaxToolCalls = ReconCalls
	}
	if o.TimeoutSec <= 0 {
		o.TimeoutSec = ReconTimeoutSec
	}
	p := Plan{Summary: fmt.Sprintf("Parallel scouts: %d slices of the project", len(areas))}
	for i, a := range areas {
		scan := ""
		if o.Prescan != nil {
			scan = o.Prescan(a)
		}
		p.Tasks = append(p.Tasks, Task{
			ID:           fmt.Sprintf("s%d", i+1),
			Tier:         tier,
			Title:        "Scout: " + a.Name,
			Prompt:       scoutPrompt(question, a, len(areas), o.MaxToolCalls, scan),
			Scope:        a.Paths,
			Acceptance:   "findings as path:line — fact, or 'Nothing relevant'",
			ReadOnly:     true,
			TimeoutSec:   o.TimeoutSec,
			MaxToolCalls: o.MaxToolCalls,
			Scout:        true,
		})
	}
	return normalize(p)
}

func scoutPrompt(question string, a Area, n, maxCalls int, prescan string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "You are one of %d scouts reading a project in parallel. Read only; change nothing.\n\n", n)
	fmt.Fprintf(&b, "The user's request (to the lead, who will answer it from the scouts' findings):\n<<<\n%s\n>>>\n\n", strings.TrimSpace(question))
	fmt.Fprintf(&b, "Your slice: %s (%d files). Stay inside it; other scouts cover the rest.\n\n", strings.Join(a.Paths, ", "), a.Files)
	if prescan = strings.TrimSpace(prescan); prescan != "" {
		b.WriteString("The harness already grepped your slice for the request's identifiers and phrases (matches with 2 lines of context, capped). Start from this; do not repeat these searches:\n<<<\n")
		b.WriteString(prescan)
		b.WriteString("\n>>>\n\n")
	}
	b.WriteString("How to work:\n")
	if prescan != "" {
		b.WriteString("1. Decide from the matches above what matters. Search again only for a term they do not cover, and read only the line ranges (about 120 lines at most) where a match needs its surroundings; never read a large file whole.\n")
	} else {
		b.WriteString("1. Pick the identifiers, strings, error texts and concepts from the request. Grep your slice for them first, with a few lines of context (grep -C), then read only the matching line ranges (about 120 lines per range at most); never read a large file whole.\n")
	}
	b.WriteString("2. Batch: put every independent Grep/Read call of a step into ONE response (they run in parallel) instead of one call per message.\n")
	fmt.Fprintf(&b, "3. Budget: %d to %d tool calls in all; the host stops you at %d and asks for the report. Stop as soon as you can answer; the budget is a limit, not a target.\n", max(maxCalls-2, 1), maxCalls, maxCalls)
	b.WriteString("4. Your final message is the only thing the lead sees, so write no commentary before it. Format: at most 15 lines of `path:line — fact` (quote the key line when it carries the meaning), then one line `Missing: …` for what you looked for and did not find. If nothing in your slice is relevant, answer exactly `Nothing relevant in this slice.` right away. No summaries of unrelated code, no advice, no code changes.")
	return b.String()
}

// ReconReport: the lead's prompt after the scouts: the original request, then every scout's findings.
// canEdit: the lead may change files (otherwise it only answers). readsOff: the harness took the
// lead's Read/Grep/Bash away for this turn (every scout finished): it answers from the findings only.
// maxChars bounds each scout's text.
func ReconReport(p Plan, res []Result, request string, canEdit, readsOff bool, maxChars int) string {
	if maxChars <= 0 {
		maxChars = 2500
	}
	var b strings.Builder
	b.WriteString(strings.TrimSpace(request))
	fmt.Fprintf(&b, "\n\n---\nThe harness already read the project for you: %d scouts ran in parallel, one per slice. Their findings:\n", len(res))
	var failed int
	for _, r := range res {
		fmt.Fprintf(&b, "\n### %s", r.Task.Title)
		if r.Err != "" {
			failed++
			fmt.Fprintf(&b, " (incomplete: %s)", clip(r.Err, 120))
		} else if r.Outcome.Partial {
			failed++
			b.WriteString(" (partial: the scout was stopped at its time budget)")
		}
		b.WriteString("\n")
		if t := strings.TrimSpace(r.Outcome.Text); t != "" {
			b.WriteString(clip(t, maxChars) + "\n")
		} else {
			b.WriteString("(no findings)\n")
		}
	}
	if readsOff {
		b.WriteString("\n---\nRead, Grep and shell are off for this turn: answer from these findings only, and say plainly what they do not cover. ")
	} else {
		b.WriteString("\n---\nWork from these findings; do not re-read what they already show. Open a file only to confirm a detail that is missing or contradictory (a few targeted Read/Grep calls, all in one response). ")
	}
	if failed > 0 {
		b.WriteString("Some scouts did not finish: cover their slices yourself, but only as far as the request needs. ")
	}
	if canEdit {
		b.WriteString("If the request asks for a change, make it yourself with Edit now (the files and lines are above); send a plan JSON only when the change splits into independent parts in different files. ")
	} else {
		b.WriteString("Answer the request in plain text, with file:line references. ")
	}
	b.WriteString("Never output a plan JSON in a final answer.")
	return b.String()
}

// ReconAllOK: every scout finished and reported something (the lead may then work from the findings alone).
func ReconAllOK(res []Result) bool {
	for _, r := range res {
		if r.Err != "" || r.Outcome.Partial || strings.TrimSpace(r.Outcome.Text) == "" {
			return false
		}
	}
	return len(res) > 0
}
