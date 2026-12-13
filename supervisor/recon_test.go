package supervisor

import (
	"fmt"
	"strings"
	"testing"
)

func files(prefix string, n int) []string {
	var out []string
	for i := 0; i < n; i++ {
		out = append(out, fmt.Sprintf("%s/f%d.go", prefix, i))
	}
	return out
}

func TestSplitAreasBalancesUnits(t *testing.T) {
	var fs []string
	fs = append(fs, files("internal/agent", 40)...)
	fs = append(fs, files("internal/claude", 20)...)
	fs = append(fs, files("internal/safeguard", 10)...)
	fs = append(fs, files("src/renderer", 30)...)
	fs = append(fs, "node_modules/x/index.js", "assets/logo.png", "go.mod", "dist-wails/app")
	a := SplitAreas(fs, 3)
	if len(a) != 3 {
		t.Fatalf("%+v", a)
	}
	total := 0
	for _, x := range a {
		total += x.Files
		if x.Files < 20 || x.Files > 45 {
			t.Errorf("unbalanced %+v", x)
		}
		for _, p := range x.Paths {
			if strings.HasPrefix(p, "node_modules") || strings.HasPrefix(p, "dist-wails") {
				t.Errorf("generated dir in a slice: %s", p)
			}
		}
	}
	if total != 100 {
		t.Fatalf("files counted %d, want 100 (images, lockfiles and generated dirs are skipped)", total)
	}
}

func TestSplitAreasSmallProjectStaysWithOneAgent(t *testing.T) {
	if SplitAreas(files("a", 10), 3) != nil || SplitAreas(append(files("a", 40), "b/x.go"), 1) != nil {
		t.Fatal("a small project or a single unit needs no fan-out")
	}
	// All files in one unit: nothing to split.
	if SplitAreas(files("internal/agent", 80), 3) != nil {
		t.Fatal("one unit")
	}
}

func TestReconPlanAndReport(t *testing.T) {
	areas := []Area{{Name: "internal/agent", Paths: []string{"internal/agent"}, Files: 40}, {Name: "src", Paths: []string{"src"}, Files: 30}}
	p := ReconPlan("why is Edit blocked for the lead?", areas, "mid")
	if len(p.Tasks) != 2 {
		t.Fatalf("%+v", p)
	}
	for _, tk := range p.Tasks {
		if !tk.Scout || !strings.Contains(tk.Prompt, "6 to 8 tool calls") || !strings.Contains(tk.Prompt, "ONE response") || strings.Contains(tk.Prompt, "rounds") {
			t.Fatalf("a scout is marked, batches its calls and has a 6-8 call budget without a fixed round count: %+v", tk)
		}
		if !tk.ReadOnly || tk.TimeoutSec != ReconTimeoutSec || tk.Tier != "mid" || len(tk.Scope) == 0 || len(tk.DependsOn) != 0 {
			t.Fatalf("a scout is read-only, bounded and independent: %+v", tk)
		}
		if !strings.Contains(tk.Prompt, "why is Edit blocked") || !strings.Contains(tk.Prompt, tk.Scope[0]) {
			t.Fatalf("the scout needs the request and its slice: %s", tk.Prompt)
		}
	}
	res := []Result{{Task: p.Tasks[0], Outcome: Outcome{Text: "guard.go:524 — text"}}, {Task: p.Tasks[1], Err: "timed out", Outcome: Outcome{Text: "partial"}}}
	r := ReconReport(p, res, "WRAPPED REQUEST", true, false, 0)
	for _, want := range []string{"WRAPPED REQUEST", "guard.go:524", "incomplete", "make it yourself with Edit", "cover their slices"} {
		if !strings.Contains(r, want) {
			t.Errorf("report lacks %q:\n%s", want, r)
		}
	}
	if off := ReconReport(p, res[:1], "Q", false, true, 0); !strings.Contains(off, "off for this turn") || ReconAllOK(res) || !ReconAllOK(res[:1]) {
		t.Fatalf("reads-off wording / all-ok: %s", off)
	}
	if ro := ReconReport(p, res[:1], "Q", false, false, 0); strings.Contains(ro, "Edit") || !strings.Contains(ro, "plain text") {
		t.Fatalf("a read-only lead only answers: %s", ro)
	}
}
