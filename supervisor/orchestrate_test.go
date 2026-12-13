package supervisor

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestParsePlan(t *testing.T) {
	p, ok := ParsePlan("Plan:\n```json\n{\"summary\":\"s\",\"tasks\":[{\"id\":\"a\",\"tier\":\"light\",\"prompt\":\"find x\"},{\"prompt\":\"change y\",\"tier\":\"weird\"}]}\n```")
	if !ok || len(p.Tasks) != 2 || p.Tasks[1].Tier != "mid" || p.Tasks[1].ID != "t2" || p.Tasks[0].Title != "find x" {
		t.Fatalf("%v %+v", ok, p)
	}
	if _, ok := ParsePlan("Done. All {fine}. The tasks array is empty: {\"tasks\":[]}"); ok {
		t.Fatal("a final answer is not a plan")
	}
	if p, ok := ParsePlan(`text {"tasks":[{"prompt":"x"}]} tail`); !ok || len(p.Tasks) != 1 {
		t.Fatal("bare object")
	}
}

func TestDispatchWavesAndScopes(t *testing.T) {
	var cur, peak int32
	exec := func(ctx context.Context, tk Task) (Outcome, error) {
		n := atomic.AddInt32(&cur, 1)
		for {
			p := atomic.LoadInt32(&peak)
			if n <= p || atomic.CompareAndSwapInt32(&peak, p, n) {
				break
			}
		}
		time.Sleep(30 * time.Millisecond)
		atomic.AddInt32(&cur, -1)
		if tk.ID == "bad" {
			return Outcome{}, errors.New("boom")
		}
		return Outcome{Text: "done " + tk.ID}, nil
	}
	p := Plan{Tasks: []Task{
		{ID: "a", Prompt: "x", Scope: []string{"pkg/a"}}, {ID: "b", Prompt: "x", Scope: []string{"pkg/b"}},
		{ID: "c", Prompt: "x", Scope: []string{"pkg/a/sub"}}, // overlaps a
		{ID: "bad", Prompt: "x", Scope: []string{"z"}}, {ID: "after", Prompt: "x", Scope: []string{"y"}, DependsOn: []string{"bad"}},
	}}
	res := Dispatch(context.Background(), p, exec, Options{Parallel: 3})
	if len(res) != 5 || res[0].Err != "" || res[3].Err != "boom" || !res[4].Skipped {
		t.Fatalf("%+v", res)
	}
	if peak > 3 {
		t.Fatalf("peak %d", peak)
	}
	rep := Report(p, res, " 1 file changed", 1, 100)
	for _, w := range []string{"### a", "FAILED", "skipped", "Harness checks", "new plan JSON"} {
		if !strings.Contains(rep, w) {
			t.Errorf("report lacks %q:\n%s", w, rep)
		}
	}
}

func TestDispatchCancelAndCycle(t *testing.T) {
	p := Plan{Tasks: []Task{{ID: "a", Prompt: "x", DependsOn: []string{"b"}}, {ID: "b", Prompt: "x", DependsOn: []string{"a"}}}}
	res := Dispatch(context.Background(), p, func(context.Context, Task) (Outcome, error) { return Outcome{}, nil }, Options{})
	if !res[0].Skipped || !res[1].Skipped {
		t.Fatalf("%+v", res)
	}
}

func TestRouteAndInstructions(t *testing.T) {
	ti := Tiers{Mid: "m", CanEdit: true}
	if tier, model := ti.Route(Task{Tier: "light"}); tier != "mid" || model != "m" {
		t.Fatal(tier, model)
	}
	if !Orchestrated(Supervisor, ti) || Orchestrated(General, ti) || Orchestrated(Supervisor, Tiers{}) {
		t.Fatal("orchestrated")
	}
	if !strings.Contains(Instructions(Tiers{Light: "l", Mid: "m"}), "does not change files") {
		t.Fatal("read-only text")
	}
}

func TestInstructionsSkills(t *testing.T) {
	if !strings.Contains(Instructions(Tiers{Mid: "m", Skills: true}), "Skill tool") || strings.Contains(Instructions(Tiers{Mid: "m"}), "Skill tool") {
		t.Fatal("skills rule")
	}
}
