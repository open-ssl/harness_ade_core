package supervisor

import (
	"strings"
	"testing"
)

func TestExtractTerms(t *testing.T) {
	strong, weak := ExtractTerms("Почему `shapeLead` в internal/agent/orchestrate.go отдаёт «not available in the current mode»? Это RunModeGuardHook или Send_all, claude?")
	has := func(list []string, want string) bool {
		for _, x := range list {
			if strings.EqualFold(x, want) {
				return true
			}
		}
		return false
	}
	for _, w := range []string{"shapeLead", "internal/agent/orchestrate.go", "not available in the current mode", "RunModeGuardHook", "Send_all"} {
		if !has(strong, w) {
			t.Errorf("strong lacks %q: %v", w, strong)
		}
	}
	if !has(weak, "claude") || has(weak, "shapeLead") {
		t.Errorf("weak: %v", weak)
	}
}

func TestTriageNarrowAndWide(t *testing.T) {
	// How many units a term touches, as a host would count them.
	units := map[string]int{"not available in the current mode": 1, "shapeLead": 1, "send": 5, "orchestrate": 4}
	spread := func(term string) int { return units[strings.ToLower(term)] + units[term] }
	cases := []struct {
		req  string
		wide bool
	}{
		{"Почему в internal/agent/orchestrate.go падает shapeLead при пустом режиме?", false},
		{"Объясни, почему лид получает отказ с текстом «not available in the current mode»: где формируется текст и кто задаёт deny.", false},
		{"fix the typo in `shapeLead` comment", false},
		{"Опиши полный путь пользовательского сообщения в этом проекте: от Send до ответа в чате, включая оркестрацию супервайзера.", true},
		{"Сделай рефактор всей работы с чатами, найди все места где читается chat.Items", true},
		{"Give me an overview of how the architecture handles sessions end-to-end", true},
	}
	for _, c := range cases {
		got := TriageRequest(c.req, spread)
		if got.Wide != c.wide {
			t.Errorf("%q → wide=%v (score %d: %s), want %v", c.req, got.Wide, got.Score, got.Reason, c.wide)
		}
	}
	// Without a spread function a camelCase symbol still marks a pointed request.
	if TriageRequest("what does shapeLead do exactly", nil).Wide {
		t.Error("a named symbol is narrow even when the host cannot count units")
	}
	if !TriageRequest("overview of the whole project", nil).Wide {
		t.Error("wide wording")
	}
}

func TestReconPlanLimitsPrescanAndPartial(t *testing.T) {
	areas := []Area{{Name: "a", Paths: []string{"a"}, Files: 40}, {Name: "b", Paths: []string{"b"}, Files: 30}}
	p := ReconPlanWith("how does X work across the code", areas, "mid", ReconOptions{
		MaxToolCalls: 6, TimeoutSec: 22,
		Prescan: func(a Area) string { return "a/x.go-12-func X() {  // prescan of " + a.Name },
	})
	for _, tk := range p.Tasks {
		if tk.MaxToolCalls != 6 || tk.TimeoutSec != 22 || !tk.Scout {
			t.Fatalf("limits must reach the task: %+v", tk)
		}
		if !strings.Contains(tk.Prompt, "prescan of "+strings.TrimPrefix(tk.Title, "Scout: ")) || !strings.Contains(tk.Prompt, "do not repeat these searches") || !strings.Contains(tk.Prompt, "stops you at 6") {
			t.Fatalf("the scout needs its prescan and its cap:\n%s", tk.Prompt)
		}
	}
	d := ReconPlan("q", areas, "mid")
	if d.Tasks[0].MaxToolCalls != ReconCalls || d.Tasks[0].TimeoutSec != ReconTimeoutSec || strings.Contains(d.Tasks[0].Prompt, "already grepped") {
		t.Fatalf("defaults: %+v", d.Tasks[0])
	}
	res := []Result{{Task: p.Tasks[0], Outcome: Outcome{Text: "a.go:1 — x"}}, {Task: p.Tasks[1], Outcome: Outcome{Text: "partial finds", Partial: true}}}
	if ReconAllOK(res) {
		t.Fatal("a partial scout must keep the lead's reads on")
	}
	if r := ReconReport(p, res, "Q", false, false, 0); !strings.Contains(r, "partial: the scout was stopped") || !strings.Contains(r, "cover their slices") {
		t.Fatalf("%s", r)
	}
}
