package engine

import (
	"context"
	"strings"
	"testing"

	"github.com/open-ssl/harness_ade_core/binding"
	"github.com/open-ssl/harness_ade_core/provider"
	"github.com/open-ssl/harness_ade_core/session"
)

type fake struct {
	acct string
	reqs []provider.Request
}

func (f *fake) Account() string { return f.acct }
func (f *fake) Ask(context.Context, string, string, bool) (string, error) {
	return `{"class":"chat","confidence":0.9}`, nil
}
func (f *fake) Run(_ context.Context, r provider.Request, _ func(provider.Event)) (provider.Result, error) {
	f.reqs = append(f.reqs, r)
	return provider.Result{SessionID: f.acct + "-s", ContextTokens: 200_000, Text: "ok"}, nil
}

func newEngine(t *testing.T) (*Engine, *fake, *fake) {
	claude, oc := &fake{acct: "claude"}, &fake{acct: "opencode"}
	cfg := Config{
		Accounts: []AccountConfig{{Account: binding.Account{ID: "claude"}}, {Account: binding.Account{ID: "opencode"}}},
		Profiles: map[string]Profile{"bot": {Router: "chat", Team: "general",
			Tiers: binding.Tiers{Heavy: binding.Model{Account: "claude", ID: "opus"}, Light: binding.Model{Account: "opencode", ID: "mini"}}}},
		Light: []binding.Model{{Account: "opencode", ID: "mini"}},
	}
	e, err := New(cfg, &session.FileStore{Dir: t.TempDir()}, claude, oc)
	if err != nil {
		t.Fatal(err)
	}
	return e, claude, oc
}

func TestChatGoesLightOnOtherSubscription(t *testing.T) {
	e, _, oc := newEngine(t)
	p, _, err := e.Run(context.Background(), Turn{SessionID: "s1", Profile: "bot", Text: "привет, как дела?"}, nil)
	if err != nil || p.Model.Account != "opencode" || len(oc.reqs) != 1 {
		t.Fatalf("%+v %v", p, err)
	}
}

func TestWarmSessionKeepsModelAndPrefix(t *testing.T) {
	e, claude, _ := newEngine(t)
	man := binding.Model{Account: "claude", ID: "opus"}
	_, _, _ = e.Run(context.Background(), Turn{SessionID: "s2", Profile: "bot", Text: "fix the deploy", Manual: &man, System: "persona"}, nil)
	// Auto routing now says "chat" (light), but 200k tokens are warm on opus: stay.
	p, _, _ := e.Run(context.Background(), Turn{SessionID: "s2", Profile: "bot", Text: "ok thanks", System: "persona", Notes: []string{"usage 10%"}}, nil)
	if p.Model.Key() != "claude/opus" || p.Request.SessionID != "claude-s" || p.Decision.Source != "cache" {
		t.Fatalf("%+v", p.Decision)
	}
	if claude.reqs[1].System != claude.reqs[0].System || !strings.Contains(claude.reqs[1].Prompt, "usage 10%") {
		t.Fatal("system prompt must stay, notes go into the message")
	}
}

func TestManualSwitchSeedsFromDigest(t *testing.T) {
	e, _, oc := newEngine(t)
	man := binding.Model{Account: "claude", ID: "opus"}
	_, _, _ = e.Run(context.Background(), Turn{SessionID: "s3", Profile: "bot", Text: "task", Manual: &man}, nil)
	_ = e.SetDigest("s3", "## Goal\nKPI dashboard")
	other := binding.Model{Account: "opencode", ID: "mini"}
	p, _, _ := e.Run(context.Background(), Turn{SessionID: "s3", Profile: "bot", Text: "continue", Manual: &other}, nil)
	if !p.Seeded || p.Request.SessionID != "" || !strings.Contains(oc.reqs[0].Prompt, "KPI dashboard") {
		t.Fatalf("%+v", p.Request)
	}
}

func TestPlanBudget(t *testing.T) {
	e, _, _ := newEngine(t)
	s := &session.Session{ContextTokens: 300_000}
	if e.handover(s) == "" {
		t.Fatal("300k without a plan is over 150k")
	}
	s.HasPlan = true
	if e.handover(s) != "" {
		t.Fatal("a plan conversation goes on to 800k")
	}
}
