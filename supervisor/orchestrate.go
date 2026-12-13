package supervisor

// Harness-driven orchestration of a supervisor turn.
//
// The main model does not call sub-agents. It returns a structured Plan; the host dispatches the
// light and mid tasks to their own models (any provider) through an Executor, runs its local
// checks, and hands the main model one compact, verified Report. The main model then accepts the
// work or returns a new plan. General mode never uses this: one model does the work.

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/open-ssl/harness_ade_core/binding"
)

// MaxRounds: plan → execute → report rounds per user message.
const MaxRounds = 4

// Task is one unit of work for a light or mid executor.
type Task struct {
	ID           string   `json:"id"`
	Tier         string   `json:"tier"` // binding.Light | binding.Mid
	Title        string   `json:"title,omitempty"`
	Prompt       string   `json:"prompt"`
	Scope        []string `json:"scope,omitempty"`      // files/dirs it may touch; tasks with overlapping scopes never run in parallel
	Acceptance   string   `json:"acceptance,omitempty"` // what the main model will check
	DependsOn    []string `json:"dependsOn,omitempty"`
	ReadOnly     bool     `json:"readOnly,omitempty"`     // lookup/analysis: must not change files
	TimeoutSec   int      `json:"timeoutSec,omitempty"`   // hard time budget for the executor (0 = the host's default)
	MaxToolCalls int      `json:"maxToolCalls,omitempty"` // hard cap on the executor's tool calls (0 = none): the host counts them and forces a final report
	Scout        bool     `json:"scout,omitempty"`        // a harness reconnaissance task: its prompt is complete, the host adds no rules to it
}

// Plan is what the main model returns instead of doing the work.
type Plan struct {
	Summary string `json:"summary,omitempty"`
	Tasks   []Task `json:"tasks"`
}

// ParsePlan finds the plan in the main model's reply: a ```json block, or the first JSON object
// that has a "tasks" array. ok=false: the reply is a final answer, not a plan.
func ParsePlan(text string) (Plan, bool) {
	for _, c := range jsonCandidates(text) {
		var p Plan
		if json.Unmarshal([]byte(c), &p) != nil || len(p.Tasks) == 0 {
			continue
		}
		return normalize(p), true
	}
	return Plan{}, false
}

func normalize(p Plan) Plan {
	seen := map[string]bool{}
	for i := range p.Tasks {
		t := &p.Tasks[i]
		t.Prompt = strings.TrimSpace(t.Prompt)
		if t.ID == "" || seen[t.ID] {
			t.ID = fmt.Sprintf("t%d", i+1)
		}
		seen[t.ID] = true
		if t.Tier != binding.Light {
			t.Tier = binding.Mid
		}
		if t.Title == "" {
			t.Title = firstLine(t.Prompt, 70)
		}
	}
	return p
}

func jsonCandidates(s string) []string {
	var out []string
	for rest := s; ; {
		i := strings.Index(rest, "```")
		if i < 0 {
			break
		}
		rest = rest[i+3:]
		j := strings.Index(rest, "```")
		if j < 0 {
			break
		}
		block := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(rest[:j]), "json"))
		if strings.HasPrefix(block, "{") {
			out = append(out, block)
		}
		rest = rest[j+3:]
	}
	// A bare object: balanced braces from each "{".
	for i := 0; i < len(s); i++ {
		if s[i] != '{' {
			continue
		}
		if end := balanced(s, i); end > 0 {
			out = append(out, s[i:end])
			i = end - 1
		}
	}
	return out
}

func balanced(s string, start int) int {
	depth, inStr, esc := 0, false, false
	for i := start; i < len(s); i++ {
		c := s[i]
		switch {
		case esc:
			esc = false
		case inStr && c == '\\':
			esc = true
		case c == '"':
			inStr = !inStr
		case inStr:
		case c == '{':
			depth++
		case c == '}':
			if depth--; depth == 0 {
				return i + 1
			}
		}
	}
	return 0
}

// Tiers names the model behind each executor tier (for the instructions and the report).
type Tiers struct {
	Light, Mid string // "" = the tier is not set: its tasks go to the other one
	CanEdit    bool
	Skills     bool // the session has Claude skills: only the main model can run them
}

// Instructions: the main model's rules in orchestrated mode (append to its system prompt).
func Instructions(t Tiers) string {
	var b strings.Builder
	b.WriteString("You are the supervisor: you analyse, plan, design and verify. You do NOT call sub-agents and do not do routine work yourself. ")
	b.WriteString("The IDE harness runs the executors for you. To get work done, reply with ONE JSON object (in a ```json block) and nothing else:\n")
	b.WriteString(`{"summary":"…","tasks":[{"id":"t1","tier":"light|mid","title":"…","prompt":"complete, self-contained instruction","scope":["paths it may touch"],"acceptance":"how you will check it","dependsOn":["t0"],"readOnly":false}]}` + "\n")
	b.WriteString("Tiers: ")
	if t.Light != "" {
		b.WriteString(`"light" (` + t.Light + `) — lookups, file search, summaries, running tests/commands and reporting; `)
	}
	if t.Mid != "" && t.CanEdit {
		b.WriteString(`"mid" (` + t.Mid + `) — implementing one concrete, already-decided change; `)
	} else if t.Mid != "" {
		b.WriteString(`"mid" (` + t.Mid + `) — read-only analysis and review (this mode does not change files); `)
	}
	b.WriteString("executors know nothing of this chat: put all context in the prompt. Independent tasks run in parallel unless their scopes overlap or dependsOn orders them. ")
	if t.Skills {
		b.WriteString("Claude skills: executors cannot use them. When a skill applies, invoke it yourself with the Skill tool and work through it; hand only its small mechanical sub-steps (lookups, running commands, bulk edits by a clear recipe) to a light/mid task in a plan. ")
	}
	b.WriteString("The harness may already have run read-only scouts before your turn and put their findings in the prompt: work from them and do not re-explore. After the tasks the harness returns one report (results, diff stat, failures). Check it against your acceptance criteria; reply with a new plan JSON to fix or continue, or with a plain-text final answer for the user when the work is done. Never output a plan JSON in a final answer.")
	return b.String()
}

// Outcome of one executed task.
type Outcome struct {
	Text    string
	CostUSD float64
	Model   string
	// Partial: the executor hit its time budget (or call cap with no final report); Text holds what it had
	// found so far, not a finished report.
	Partial bool
}

// Executor runs one task on the model of its tier (the host owns providers and keys).
type Executor func(ctx context.Context, t Task) (Outcome, error)

// Result of a task after dispatch.
type Result struct {
	Task     Task
	Outcome  Outcome
	Err      string
	Duration time.Duration
	Skipped  bool // a dependency failed
}

// Options of Dispatch.
type Options struct {
	Parallel int            // 0 = 3
	OnStart  func(t Task)   // called before a task runs
	OnDone   func(r Result) // called after it finished
}

// Dispatch runs the plan in waves: a task starts when its dependencies are done and its scope does
// not overlap a running task. A task whose dependency failed is skipped. Order of results = plan order.
func Dispatch(ctx context.Context, p Plan, exec Executor, o Options) []Result {
	par := o.Parallel
	if par <= 0 {
		par = 3
	}
	res := make([]Result, len(p.Tasks))
	state := make([]int, len(p.Tasks)) // 0 pending, 1 running, 2 done
	idx := map[string]int{}
	for i, t := range p.Tasks {
		idx[t.ID] = i
	}
	var mu sync.Mutex
	cond := sync.NewCond(&mu)
	running := 0
	var wg sync.WaitGroup
	for {
		mu.Lock()
		start, pending := -1, 0
		for i, t := range p.Tasks {
			if state[i] != 0 {
				continue
			}
			pending++
			ready, failed := true, false
			for _, d := range t.DependsOn {
				j, ok := idx[d]
				if !ok {
					continue
				}
				if state[j] != 2 {
					ready = false
				} else if res[j].Err != "" {
					failed = true
				}
			}
			if ready && failed {
				state[i], res[i] = 2, Result{Task: t, Err: "skipped: a task it depends on failed", Skipped: true}
				pending--
				if o.OnDone != nil {
					o.OnDone(res[i])
				}
				continue
			}
			if ready && running < par && !overlaps(p.Tasks, state, i) && ctx.Err() == nil {
				start = i
				break
			}
		}
		if start < 0 {
			if pending == 0 {
				mu.Unlock()
				break
			}
			if running == 0 { // nothing can start: cycle, or cancelled
				for i, t := range p.Tasks {
					if state[i] == 0 {
						state[i], res[i] = 2, Result{Task: t, Err: "not run: " + reasonStuck(ctx), Skipped: true}
					}
				}
				mu.Unlock()
				break
			}
			cond.Wait()
			mu.Unlock()
			continue
		}
		state[start] = 1
		running++
		t := p.Tasks[start]
		mu.Unlock()
		wg.Add(1)
		go func(i int, t Task) {
			defer wg.Done()
			if o.OnStart != nil {
				o.OnStart(t)
			}
			t0 := time.Now()
			out, err := safeExec(ctx, exec, t)
			r := Result{Task: t, Outcome: out, Duration: time.Since(t0)}
			if err != nil {
				r.Err = err.Error()
			}
			if o.OnDone != nil {
				o.OnDone(r)
			}
			mu.Lock()
			res[i], state[i] = r, 2
			running--
			cond.Broadcast()
			mu.Unlock()
		}(start, t)
	}
	wg.Wait()
	return res
}

func reasonStuck(ctx context.Context) string {
	if ctx.Err() != nil {
		return "stopped"
	}
	return "its dependencies form a cycle"
}

func safeExec(ctx context.Context, exec Executor, t Task) (out Outcome, err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("executor panic: %v", r)
		}
	}()
	return exec(ctx, t)
}

// overlaps: task i writes files that a running task also touches. Read-only tasks never conflict;
// a task without a scope is assumed to touch everything.
func overlaps(tasks []Task, state []int, i int) bool {
	if tasks[i].ReadOnly {
		return false
	}
	for j, t := range tasks {
		if state[j] != 1 || t.ReadOnly {
			continue
		}
		if scopesOverlap(tasks[i].Scope, t.Scope) {
			return true
		}
	}
	return false
}

func scopesOverlap(a, b []string) bool {
	if len(a) == 0 || len(b) == 0 {
		return true
	}
	for _, x := range a {
		for _, y := range b {
			x, y = strings.TrimSuffix(x, "/"), strings.TrimSuffix(y, "/")
			if x == y || strings.HasPrefix(x, y+"/") || strings.HasPrefix(y, x+"/") {
				return true
			}
		}
	}
	return false
}

// Report: the compact, verified message for the main model. checks is the host's local
// verification (diff stat, tests…); maxChars bounds each executor output.
func Report(p Plan, res []Result, checks string, round int, maxChars int) string {
	if maxChars <= 0 {
		maxChars = 3000
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Executor report (round %d/%d). The harness ran %d task(s).\n", round, MaxRounds, len(res))
	var cost float64
	for _, r := range res {
		cost += r.Outcome.CostUSD
		status := "ok"
		if r.Err != "" {
			status = "FAILED"
		}
		fmt.Fprintf(&b, "\n### %s [%s%s] %s — %s, %s\n", r.Task.ID, r.Task.Tier, modelSuffix(r.Outcome.Model), r.Task.Title, status, r.Duration.Round(time.Second))
		if r.Task.Acceptance != "" {
			fmt.Fprintf(&b, "Acceptance: %s\n", r.Task.Acceptance)
		}
		if r.Err != "" {
			fmt.Fprintf(&b, "Error: %s\n", clip(r.Err, 600))
		}
		if t := strings.TrimSpace(r.Outcome.Text); t != "" {
			b.WriteString(clip(t, maxChars) + "\n")
		}
	}
	if c := strings.TrimSpace(checks); c != "" {
		b.WriteString("\n### Harness checks\n" + clip(c, 4000) + "\n")
	}
	if cost > 0 {
		fmt.Fprintf(&b, "\nExecutor cost: $%.4f\n", cost)
	}
	if round >= MaxRounds {
		b.WriteString("\nThis was the last round: reply with a final plain-text answer, no plan.\n")
	} else {
		b.WriteString("\nVerify against the acceptance criteria. Reply with a new plan JSON if something must be fixed or continued; otherwise give the final answer for the user in plain text.\n")
	}
	return b.String()
}

func modelSuffix(m string) string {
	if m == "" {
		return ""
	}
	return " " + m
}

func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n/2] + "\n…[" + fmt.Sprint(len(s)-n) + " chars cut]…\n" + s[len(s)-n/2:]
}

func firstLine(s string, n int) string {
	s = strings.TrimSpace(strings.SplitN(s, "\n", 2)[0])
	if len(s) > n {
		s = s[:n] + "…"
	}
	return s
}

// Orchestrated: whether a mode runs through the harness plan loop. Supervisor only, and only
// when at least one executor tier exists; general mode is untouched.
func Orchestrated(m Mode, t Tiers) bool {
	return m == Supervisor && (t.Light != "" || t.Mid != "")
}

// Route: the model of the tier a task runs on; a missing tier falls back to the other one.
func (t Tiers) Route(task Task) (tier, model string) {
	tier = task.Tier
	if tier == binding.Light && t.Light == "" || tier != binding.Light && t.Mid == "" {
		tier = map[bool]string{true: binding.Mid, false: binding.Light}[tier == binding.Light]
	}
	model = t.Mid
	if tier == binding.Light {
		model = t.Light
	}
	return tier, model
}

var _ = slices.Contains[[]string]
