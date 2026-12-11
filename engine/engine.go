// Package engine: the single entry point. A host describes its accounts and profiles in a Config,
// then for each message calls Run (or Prepare → its own execution → Commit). Every decision —
// tier, model and account, stable prefix, guard, model-switch handling, budgets — is made here,
// the same way for every host and provider.
package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/open-ssl/harness_ade_core/binding"
	"github.com/open-ssl/harness_ade_core/limits"
	"github.com/open-ssl/harness_ade_core/prefix"
	"github.com/open-ssl/harness_ade_core/provider"
	"github.com/open-ssl/harness_ade_core/provider/claudecli"
	"github.com/open-ssl/harness_ade_core/provider/openaicompat"
	"github.com/open-ssl/harness_ade_core/provider/opencodecli"
	"github.com/open-ssl/harness_ade_core/router"
	"github.com/open-ssl/harness_ade_core/session"
	"github.com/open-ssl/harness_ade_core/supervisor"
)

// AccountConfig: one connected subscription / key. Kind selects the adapter.
type AccountConfig struct {
	binding.Account
	Kind      string               `json:"kind"` // claude-cli | opencode-cli | openai-compatible
	ClaudeCLI *claudecli.Config    `json:"claudeCli,omitempty"`
	OpenCode  *opencodecli.Config  `json:"opencode,omitempty"`
	OpenAI    *openaicompat.Config `json:"openai,omitempty"`
}

// Profile: how one kind of conversation is handled (an agent mode, a group chat…).
type Profile struct {
	Router  string          `json:"router"` // coding | chat (router.Profiles)
	Team    supervisor.Mode `json:"team"`   // general | supervisor
	CanEdit bool            `json:"canEdit"`
	Tiers   binding.Tiers   `json:"tiers"`
	MinTier string          `json:"minTier,omitempty"`
	MaxTier string          `json:"maxTier,omitempty"`
}

// Config of a host.
type Config struct {
	Accounts []AccountConfig    `json:"accounts"`
	Profiles map[string]Profile `json:"profiles"`
	// Light: the decision models (classification, titles, digests), tried in order. Empty =
	// heuristics only. A VM without local models lists a cheap cloud model here.
	Light []binding.Model `json:"light"`
	// NewChatAtK / PlanChatAtK: context size (k tokens) after which a new conversation is
	// suggested; conversations with a plan go on longer. 0 = defaults (150 / 800).
	NewChatAtK  int `json:"newChatAtK"`
	PlanChatAtK int `json:"planChatAtK"`
}

func LoadConfig(path string) (Config, error) {
	var c Config
	b, err := os.ReadFile(path)
	if err != nil {
		return c, err
	}
	return c, json.Unmarshal(b, &c)
}

type Engine struct {
	cfg       Config
	providers map[string]provider.Provider
	chain     provider.Chain
	store     session.Store
	Limits    *limits.Board
	now       func() int64
}

// New builds providers from the config. Extra providers (tests, custom adapters) override by account.
func New(cfg Config, store session.Store, extra ...provider.Provider) (*Engine, error) {
	e := &Engine{cfg: cfg, providers: map[string]provider.Provider{}, store: store, Limits: limits.NewBoard(),
		now: func() int64 { return time.Now().UnixMilli() }}
	for _, a := range cfg.Accounts {
		switch {
		case a.Kind == "claude-cli":
			c := claudecli.Config{}
			if a.ClaudeCLI != nil {
				c = *a.ClaudeCLI
			}
			c.Account = a.ID
			e.providers[a.ID] = claudecli.New(c)
		case a.Kind == "opencode-cli":
			c := opencodecli.Config{}
			if a.OpenCode != nil {
				c = *a.OpenCode
			}
			c.Account = a.ID
			e.providers[a.ID] = opencodecli.New(c)
		case a.Kind == "openai-compatible" && a.OpenAI != nil:
			c := *a.OpenAI
			c.Account = a.ID
			e.providers[a.ID] = openaicompat.New(c)
		}
	}
	for _, p := range extra {
		e.providers[p.Account()] = p
	}
	for _, m := range cfg.Light {
		p, ok := e.providers[m.Account]
		if !ok {
			return nil, fmt.Errorf("light model %s: account %q is not configured", m.ID, m.Account)
		}
		e.chain = append(e.chain, provider.FromProvider(p, m.ID, 10*time.Second))
	}
	return e, nil
}

// Turn: one incoming message.
type Turn struct {
	SessionID string
	Profile   string
	Text      string
	Files     int
	// Manual: a model the user picked ("" = auto routing).
	Manual *binding.Model
	// Mode: the host mode's prompt shape for this turn (kept stable by the prefix rules).
	ModeID, ModeLabel string
	System            string
	Tools, Deny       []string
	Caps              map[string]bool
	Notes             []string
	Cwd               string
	MaxTurns          int
	HasPlan           bool
}

// Plan: what will be sent and why.
type Plan struct {
	Session  *session.Session
	Provider provider.Provider
	Model    binding.Model
	Decision router.Decision
	Request  provider.Request
	Team     supervisor.Team
	Guard    *prefix.Guard
	// Seeded: the model changed and starts from the shared digest instead of the history.
	Seeded bool
	// Handover: a new conversation is advisable (context over budget); "" = no.
	Handover string
}

func (e *Engine) profile(name string) (Profile, error) {
	p, ok := e.cfg.Profiles[name]
	if !ok {
		p, ok = e.cfg.Profiles["default"]
	}
	if !ok {
		return p, fmt.Errorf("profile %q is not configured", name)
	}
	return p, nil
}

// Prepare decides the turn without running it.
func (e *Engine) Prepare(t Turn) (*Plan, error) {
	prof, err := e.profile(t.Profile)
	if err != nil {
		return nil, err
	}
	s, err := e.store.Get(t.SessionID)
	if err != nil {
		return nil, err
	}
	now := e.now()
	warm := s.WarmTokens(now)
	in := router.Input{Text: t.Text, Files: t.Files, PrevTier: s.Tier, MinTier: prof.MinTier, MaxTier: prof.MaxTier,
		WarmTokens: warm, Profile: router.Profiles[prof.Router]}
	var model binding.Model
	if t.Manual != nil {
		in.Manual, in.ManualTier = t.Manual.Key(), tierOf(prof.Tiers, *t.Manual)
		model = *t.Manual
	}
	d := router.Decide(in, e.chain.RouterAsker())
	if t.Manual == nil {
		model = prof.Tiers.For(d.Tier)
		// The last model was picked by hand outside the profile's tiers: a warm session stays on it.
		if last, ok := parseKey(s.ModelKey); ok && warm >= router.WarmSwitchMin && tierOf(prof.Tiers, last) == "custom" && last.Key() != model.Key() {
			model = last
			d.Source, d.Reason = "cache", fmt.Sprintf("kept %s: switching would re-write %dk cached tokens (%s)", last.Key(), warm/1000, d.Reason)
		}
	}
	p, ok := e.providers[model.Account]
	if !ok {
		return nil, fmt.Errorf("model %s: account %q is not connected", model.ID, model.Account)
	}
	plan := &Plan{Session: s, Provider: p, Model: model, Decision: d, Team: supervisor.Build(prof.Team, prof.CanEdit)}

	// Stable prefix per provider session: a different model or account is a different cache.
	sameModel := s.ModelKey == "" || s.ModelKey == model.Key()
	providerSID := s.ProviderSession[model.Key()]
	snap := s.Prefix
	if !sameModel {
		snap = nil // the other model's session has its own prefix (re-taken below)
		warm = 0
	}
	system := t.System
	if plan.Team.System != "" {
		system = joinPara(system, plan.Team.System)
	}
	ns, r := prefix.Stabilize(snap, prefix.Turn{ModeID: t.ModeID, ModeLabel: t.ModeLabel, System: system, Tools: t.Tools, Deny: t.Deny, Caps: t.Caps, Notes: t.Notes},
		providerSID != "" && warm > 0, now)
	s.Prefix = ns
	plan.Guard = r.Guard
	prompt := prefix.WithNotes(t.Text, r.Notes)
	if !sameModel && providerSID == "" && s.Digest != "" {
		// Switching models: the new one reads the shared digest, not the other model's history.
		prompt = "You are taking over this conversation from another model. Its shared context:\n\n" + s.Digest + "\n\n---\n\n" + prompt
		plan.Seeded = true
	}
	var guardJSON string
	if r.Guard != nil {
		b, _ := json.Marshal(r.Guard)
		guardJSON = string(b)
	}
	plan.Request = provider.Request{Model: model.ID, Effort: d.Effort, System: r.System, Tools: r.Tools, Deny: r.Deny, Prompt: prompt,
		SessionID: providerSID, Cwd: t.Cwd, MaxTurns: t.MaxTurns, GuardJSON: guardJSON}
	s.HasPlan = s.HasPlan || t.HasPlan
	plan.Handover = e.handover(s)
	return plan, nil
}

func (e *Engine) handover(s *session.Session) string {
	limit := e.cfg.NewChatAtK
	if limit <= 0 {
		limit = 150
	}
	if s.HasPlan {
		limit = max(limit, e.cfg.PlanChatAtK, 800)
	}
	if s.ContextTokens >= limit*1000 {
		return fmt.Sprintf("~%dk tokens of context (limit %dk)", s.ContextTokens/1000, limit)
	}
	return ""
}

// Commit records a finished turn.
func (e *Engine) Commit(p *Plan, res provider.Result) error {
	s := p.Session
	if s.ProviderSession == nil {
		s.ProviderSession = map[string]string{}
	}
	if res.SessionID != "" {
		s.ProviderSession[p.Model.Key()] = res.SessionID
	}
	s.ModelKey, s.Tier, s.Effort = p.Model.Key(), p.Decision.Tier, p.Decision.Effort
	s.ContextTokens, s.LastAt = res.ContextTokens, e.now()
	s.Turns++
	if len(res.Limits) > 0 {
		e.Limits.Observe(p.Model.Account, p.Provider.Account(), s.LastAt, res.Limits...)
	}
	return e.store.Put(s)
}

// Run = Prepare + execute + Commit.
func (e *Engine) Run(ctx context.Context, t Turn, on func(provider.Event)) (*Plan, provider.Result, error) {
	p, err := e.Prepare(t)
	if err != nil {
		return nil, provider.Result{}, err
	}
	res, runErr := p.Provider.Run(ctx, p.Request, on)
	if err := e.Commit(p, res); err != nil {
		return p, res, errors.Join(runErr, err)
	}
	return p, res, runErr
}

// SetDigest stores the conversation's shared context (ctxshare markdown) for later model switches.
func (e *Engine) SetDigest(sessionID, md string) error {
	s, err := e.store.Get(sessionID)
	if err != nil {
		return err
	}
	s.Digest = md
	return e.store.Put(s)
}

func joinPara(a, b string) string {
	if a == "" {
		return b
	}
	return a + "\n\n" + b
}

// tierOf: the profile tier a model is bound to ("custom" when none).
func tierOf(t binding.Tiers, m binding.Model) string {
	for _, tier := range []string{binding.Heavy, binding.Mid, binding.Light} {
		if t.For(tier).Key() == m.Key() {
			return tier
		}
	}
	return "custom"
}

func parseKey(k string) (binding.Model, bool) {
	for i := 0; i < len(k); i++ {
		if k[i] == '/' {
			return binding.Model{Account: k[:i], ID: k[i+1:]}, true
		}
	}
	return binding.Model{}, false
}
