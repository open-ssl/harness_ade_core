// Package router is the decision engine in front of a turn: it picks the model tier and
// effort by the cognitive difficulty of the request, cheapest signal first (local
// heuristics, then optionally a light model with a strict JSON answer).
package router

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"time"
)

// Decision: tier (light | mid | heavy), effort and why.
type Decision struct {
	Tier       string  `json:"tier"`
	Effort     string  `json:"effort"`
	Reason     string  `json:"reason"`
	Source     string  `json:"source"` // heuristic | fallback | sticky | cache | manual_override | the answering backend
	Confidence float64 `json:"confidence"`
}

// Input of one decision.
type Input struct {
	Text  string
	Files int
	// PrevTier: the tier the chat is already on ("" = first turn); kept unless the shift is clear.
	PrevTier string
	// MinTier / MaxTier: the mode's tier bounds; "" = light / heavy.
	// Every decision except a manual pick is clamped into them, after stickiness.
	MinTier string
	MaxTier string
	// Manual: the model the user picked in the composer ("" = auto). ManualTier: its tier
	// (light | mid | heavy, "custom" for a model outside the mode). A manual pick always wins;
	// the router still records what it would have chosen (heuristics only, no model call).
	Manual     string
	ManualTier string
	// WarmTokens: context tokens cached for the chat's current model (0 = cold: first turn or
	// the 1h cache expired). The prompt cache is per model: a switch re-writes all of it.
	WarmTokens int
	// Profile: how requests are classified (nil = Coding).
	Profile *Profile
}

// Profile: a classification scheme. Heuristics are optional (Coding has them; a chat bot may
// rely on the classifier alone); the classifier answers {"class": "...", "confidence": 0..1} and
// Classes maps each class to a tier/effort.
type Profile struct {
	Name       string               `json:"name"`
	Heuristics bool                 `json:"heuristics"`
	Prompt     string               `json:"prompt"`
	Classes    map[string]ClassTier `json:"classes"`
	Default    ClassTier            `json:"default"` // when the classifier is unavailable
}

// ClassTier: what a class means for the run.
type ClassTier struct {
	Tier   string `json:"tier"`
	Effort string `json:"effort"`
}

// Coding: difficulty of a coding-agent request (the built-in heuristics + classifier).
var Coding = &Profile{
	Name: "coding", Heuristics: true,
	Prompt: `Classify the difficulty of this coding-agent request. Reply with JSON only:
{"class":"low|medium|high","confidence":0..1}
low = lookup, rename, typo, formatting, one obvious edit. medium = implement a concrete change, tests, refactor in 1-3 files. high = architecture, planning, unclear bugs (races, leaks, crashes), multi-module changes.
Request:
`,
	Classes: map[string]ClassTier{"low": {"light", "low"}, "medium": {"mid", "medium"}, "high": {"heavy", "high"}},
	Default: ClassTier{"mid", "medium"},
}

// Chat: a team/chat bot: small talk and questions vs real work.
var Chat = &Profile{
	Name: "chat",
	Prompt: `Is this message small talk / a quick question, or a task that needs real work (code changes, bugs, deploys, analysis)? Reply with JSON only:
{"class":"chat|task","confidence":0..1}
Message:
`,
	Classes: map[string]ClassTier{"chat": {"light", "low"}, "task": {"heavy", "high"}},
	Default: ClassTier{"heavy", "high"},
}

// Profiles by name (config files refer to them).
var Profiles = map[string]*Profile{"coding": Coding, "chat": Chat}

// WarmSwitchMin: above this warm context a model switch costs more than it can save
// (re-writing N tokens at 2x input on the new model, and again on the way back, vs reading them
// at 0.1x). Measured on real sessions: Opus→Haiku→Opus at 300k context ≈ 490k written tokens.
const WarmSwitchMin = 30000

// Asker is the light model chain configured by the host: the answer and the backend that gave
// it (e.g. "ollama:qwen2.5:1.5b", "openai:gpt-mini"); nil = heuristics only.
type Asker func(prompt string, timeout time.Duration) (text, source string, err error)

var (
	// heavyRe: strong signals of hard work (heavy without asking the classifier).
	heavyRe = regexp.MustCompile(`(?i)\b(architect\w*|redesign|race condition|data race|deadlock|memory leak|concurren\w*|root cause|migrat\w*|rewrite|security)\b|архитектур|гонк[аиу] данных|утечк[аиу] памяти|дедлок|взаимоблок|перепиш|миграц`)
	// weakRe: words that often mean "explain" or "look at it" (why, debug, plan): never heavy on
	// their own; the classifier decides, mid when it is unavailable.
	weakRe  = regexp.MustCompile(`(?i)\b(why|design|debug\w*|investigat\w*|performance|optimi[sz]\w*|plan)\b|почему|отлад|спроектир|(?:^|[^\p{L}])план`)
	lightRe = regexp.MustCompile(`(?i)\b(rename|typo|format|lint|comment|docstring|bump|what is|where is|find|list|show|explain this line)\b|переимен|опечатк|отформат|где (находится|объявлен)|найди|покажи|что такое`)
	midRe   = regexp.MustCompile(`(?i)\b(add|implement|write (a )?tests?|unit tests?|fix (the )?test|update|change|extract|move)\b|добав|реализ|напиши тест|поправь|измени|вынеси`)
	traceRe = regexp.MustCompile(`(?m)(^\s+at \S+\(|Traceback \(most recent call last\)|panic: |goroutine \d+ \[|^\s+File ".+", line \d+)`)
)

var tierRank = map[string]int{"light": 0, "mid": 1, "heavy": 2}

// Heuristic: free, deterministic tier 0/1 signal. ok=false when the signals are weak.
func Heuristic(in Input) (Decision, bool) {
	t := strings.TrimSpace(in.Text)
	n := len([]rune(t))
	h, l, md := len(heavyRe.FindAllString(t, -1)), len(lightRe.FindAllString(t, -1)), len(midRe.FindAllString(t, -1))
	w := len(weakRe.FindAllString(t, -1))
	switch {
	case traceRe.MatchString(t):
		return Decision{"heavy", "high", "stack trace / crash to debug", "heuristic", 0.8}, true
	case h > 0 && h > l+md:
		return Decision{"heavy", "high", "architecture, concurrency or migration request", "heuristic", 0.75}, true
	case n > 1500 || in.Files > 5:
		// Size is not difficulty (a pasted log is long, not hard): the classifier decides.
		return Decision{"mid", "medium", "large request or many files; classifier decides", "heuristic", 0.5}, false
	case l > 0 && h == 0 && md == 0 && n < 300:
		return Decision{"light", "low", "small lookup or mechanical change", "heuristic", 0.75}, true
	case md > 0 && h == 0 && n < 800:
		return Decision{"mid", "medium", "concrete implementation task", "heuristic", 0.7}, true
	case w > 0 || h > 0:
		return Decision{"mid", "medium", "question or analysis request; classifier decides", "heuristic", 0.5}, false
	}
	return Decision{"mid", "medium", "no clear signal", "heuristic", 0.4}, false
}

// Decide runs heuristics, then the light model when they are unsure. It never fails: any
// error falls back to the heuristic guess. Hysteresis keeps the chat's tier unless the new
// decision is confident (switching models mid-chat drops the prompt cache).
func Decide(in Input, ask Asker) Decision {
	if in.Manual != "" {
		ask = nil
	}
	p := in.Profile
	if p == nil {
		p = Coding
	}
	var d Decision
	ok := false
	if p.Heuristics {
		d, ok = Heuristic(in)
	} else {
		d = Decision{Tier: p.Default.Tier, Effort: p.Default.Effort, Reason: "profile default", Source: "fallback", Confidence: 0.4}
	}
	if !ok && ask != nil {
		if md, err := askModel(p, in.Text, ask); err == nil {
			d = md
		} else {
			d.Source, d.Reason = "fallback", "classifier unavailable; default tier"
		}
	}
	if in.Manual != "" {
		d = clamp(d, in.MinTier, in.MaxTier)
		return Decision{Tier: in.ManualTier, Effort: d.Effort, Source: "manual_override", Confidence: 1,
			Reason: "user chose " + in.Manual + "; router suggested " + d.Tier + ": " + d.Reason}
	}
	// Stickiness only holds a cheaper tier: an unsure decision does not climb, but an expensive
	// tier never sticks (one hard turn must not keep the whole chat on the heavy model).
	prev := clampTier(in.PrevTier, in.MinTier, in.MaxTier)
	if prev != "" && tierRank[prev] < tierRank[d.Tier] && d.Confidence < 0.7 {
		d.Tier, d.Source, d.Reason = prev, "sticky", "kept the chat's tier: "+d.Reason
	}
	// Warm cache: never step down (a cheaper model would re-write the whole context into its own
	// cache and again when coming back); step up only when the decision is clear.
	if prev != "" && d.Tier != prev && in.WarmTokens >= WarmSwitchMin {
		if tierRank[d.Tier] < tierRank[prev] || d.Confidence < 0.85 {
			d.Tier, d.Source, d.Reason = prev, "cache", fmt.Sprintf("kept the chat's tier: switching models would re-write %dk cached tokens (%s)", in.WarmTokens/1000, d.Reason)
		}
	}
	return clamp(d, in.MinTier, in.MaxTier)
}

// clampTier bounds a tier by min/max ("" = no bound); "" stays "".
func clampTier(tier, lo, hi string) string {
	if tier == "" {
		return ""
	}
	if hi != "" && tierRank[tier] > tierRank[hi] {
		return hi
	}
	if lo != "" && tierRank[tier] < tierRank[lo] {
		return lo
	}
	return tier
}

func clamp(d Decision, lo, hi string) Decision {
	if t := clampTier(d.Tier, lo, hi); t != d.Tier {
		d.Reason += " (mode allows " + orDefault(lo, "light") + ".." + orDefault(hi, "heavy") + ": " + d.Tier + " → " + t + ")"
		d.Tier = t
		d.Effort = map[string]string{"light": "low", "mid": "medium", "heavy": "high"}[t]
	}
	return d
}

func orDefault(s, def string) string {
	if s == "" {
		return def
	}
	return s
}

func askModel(p *Profile, text string, ask Asker) (Decision, error) {
	if len(text) > 4000 {
		text = text[:4000]
	}
	out, src, err := ask(p.Prompt+text, 8*time.Second)
	if err != nil {
		return Decision{}, err
	}
	var r struct {
		Class      string  `json:"class"`
		Complexity string  `json:"complexity"` // older classifier answers
		Confidence float64 `json:"confidence"`
	}
	if i, j := strings.Index(out, "{"), strings.LastIndex(out, "}"); i >= 0 && j > i {
		out = out[i : j+1]
	}
	if err := json.Unmarshal([]byte(out), &r); err != nil {
		return Decision{}, err
	}
	if r.Class == "" {
		r.Class = r.Complexity
	}
	ct, ok := p.Classes[r.Class]
	if !ok {
		return Decision{}, errUnknown
	}
	d := Decision{ct.Tier, ct.Effort, "classifier: " + r.Class, "model", r.Confidence}
	if src != "" {
		d.Source = src
		d.Reason += " via " + src
	}
	return d, nil
}

type routeErr string

func (e routeErr) Error() string { return string(e) }

const errUnknown = routeErr("router: unknown complexity")

// Escalate returns the next tier up ("" when already heavy).
func Escalate(tier string) string {
	switch tierRank[tier] {
	case 0:
		return "mid"
	case 1:
		return "heavy"
	}
	return ""
}
