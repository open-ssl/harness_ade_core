// Package binding maps tiers to concrete models on concrete subscriptions, independent of the
// provider. A space can take its light executor from one account and its heavy orchestrator from
// another (e.g. heavy = Anthropic "work", light = OpenAI "personal").
package binding

import (
	"errors"
	"fmt"
)

// Tiers, cheapest first.
const (
	Light = "light"
	Mid   = "mid"
	Heavy = "heavy"
)

// Account: one connected subscription/API key of a provider.
type Account struct {
	ID       string `json:"id"`       // "anthropic-work"
	Provider string `json:"provider"` // "anthropic" | "openai" | "google" | …
	Label    string `json:"label"`
	// CacheTTLms: how long the provider keeps a prompt prefix (0 = no prefix cache).
	CacheTTLms int64 `json:"cacheTtlMs"`
}

// Model on an account.
type Model struct {
	Account string `json:"account"`
	ID      string `json:"id"`
}

func (m Model) Key() string { return m.Account + "/" + m.ID }

// Tiers: the model per tier for a space or mode. Mid "" = Heavy.
type Tiers struct {
	Light Model `json:"light"`
	Mid   Model `json:"mid"`
	Heavy Model `json:"heavy"`
}

// For returns the model of a tier.
func (t Tiers) For(tier string) Model {
	switch tier {
	case Light:
		return t.Light
	case Mid:
		if t.Mid.ID != "" {
			return t.Mid
		}
	}
	return t.Heavy
}

// Registry: accounts and the tier bindings of each space (space "" = global default).
type Registry struct {
	Accounts []Account        `json:"accounts"`
	Spaces   map[string]Tiers `json:"spaces"`
}

func (r Registry) Account(id string) (Account, bool) {
	for _, a := range r.Accounts {
		if a.ID == id {
			return a, true
		}
	}
	return Account{}, false
}

// Tiers of a space, falling back to the global binding.
func (r Registry) TiersFor(space string) (Tiers, error) {
	if t, ok := r.Spaces[space]; ok {
		return t, r.validate(t)
	}
	if t, ok := r.Spaces[""]; ok {
		return t, r.validate(t)
	}
	return Tiers{}, errors.New("no model binding configured")
}

func (r Registry) validate(t Tiers) error {
	for _, m := range []Model{t.Light, t.Heavy} {
		if _, ok := r.Account(m.Account); !ok {
			return fmt.Errorf("model %s: account %q is not connected", m.ID, m.Account)
		}
	}
	return nil
}

// SameCache: two models share a prompt cache only when they are the same model on the same
// account. Everything else (other model, other account, other provider) starts cold.
func SameCache(a, b Model) bool { return a.Key() == b.Key() }
