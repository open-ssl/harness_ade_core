// Package provider: how the core talks to any LLM backend. A host (a desktop app, a chat bot on a VM)
// registers one Provider per connected account; the engine decides, the provider executes.
package provider

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/open-ssl/harness_ade_core/limits"
)

// Request: one turn, already shaped by the engine (model, stable prefix, notes in Prompt).
type Request struct {
	Model     string
	Effort    string
	System    string   // the session's stable system prompt
	Tools     []string // tool schemas the session keeps (nil = provider default)
	Deny      []string // tool schemas removed from the session
	Prompt    string   // the user's message with per-turn notes appended
	SessionID string   // "" = new session
	Cwd       string
	MaxTurns  int
	// Guard: the current mode's tool limits (JSON for a hook); nil = none.
	GuardJSON string
	// Extra: provider-specific flags the host wants (e.g. CLI sandbox settings).
	Extra []string
}

// Usage of one turn.
type Usage struct {
	Input, Output, CacheRead, CacheWrite int
	CostUSD                              float64
}

// Result of a turn.
type Result struct {
	SessionID string
	Text      string
	Model     string
	Usage     Usage
	// ContextTokens: the prompt size of the last request (what is cached for the next turn).
	ContextTokens int
	Limits        []limits.Window
	IsError       bool
}

// Event streamed while a turn runs (text, tool, limits…), for live UIs.
type Event struct {
	Kind string // text | tool | limits | info
	Text string
	Tool string
}

// Provider executes turns on one account.
type Provider interface {
	// Account: the account id in the binding registry.
	Account() string
	Run(ctx context.Context, r Request, on func(Event)) (Result, error)
	// Ask: one stateless call (classification, titles, summaries).
	Ask(ctx context.Context, model, prompt string, json bool) (string, error)
}

// Asker: a light model for decisions. Source names it in logs ("openai:gpt-mini").
type Asker struct {
	Source  string
	Timeout time.Duration
	Ask     func(ctx context.Context, prompt string, json bool) (string, error)
}

// Chain tries askers in order (e.g. a local Ollama, then a cheap cloud model). Empty = no light
// model: the router uses heuristics and profile defaults only.
type Chain []Asker

// Ask returns the first answer and who gave it.
func (c Chain) Ask(prompt string, json bool) (string, string, error) {
	var errs []error
	for _, a := range c {
		t := a.Timeout
		if t <= 0 {
			t = 10 * time.Second
		}
		ctx, cancel := context.WithTimeout(context.Background(), t)
		s, err := a.Ask(ctx, prompt, json)
		cancel()
		if err == nil && s != "" {
			return s, a.Source, nil
		}
		errs = append(errs, fmt.Errorf("%s: %v", a.Source, err))
	}
	if len(errs) == 0 {
		return "", "", errors.New("no light model configured")
	}
	return "", "", errors.Join(errs...)
}

// RouterAsker adapts the chain to router.Asker (same signature, kept free of imports).
func (c Chain) RouterAsker() func(prompt string, timeout time.Duration) (string, string, error) {
	if len(c) == 0 {
		return nil
	}
	return func(prompt string, _ time.Duration) (string, string, error) { return c.Ask(prompt, true) }
}

// FromProvider: an Asker on a provider's model.
func FromProvider(p Provider, model string, timeout time.Duration) Asker {
	return Asker{Source: p.Account() + ":" + model, Timeout: timeout, Ask: func(ctx context.Context, prompt string, json bool) (string, error) {
		return p.Ask(ctx, model, prompt, json)
	}}
}
