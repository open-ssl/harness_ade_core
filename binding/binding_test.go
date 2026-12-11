package binding

import "testing"

func TestCrossAccountTiers(t *testing.T) {
	r := Registry{
		Accounts: []Account{{ID: "anthropic-work", Provider: "anthropic"}, {ID: "openai-home", Provider: "openai"}},
		Spaces:   map[string]Tiers{"": {Heavy: Model{"anthropic-work", "claude-opus-5-5"}, Light: Model{"openai-home", "gpt-mini"}}},
	}
	tr, err := r.TiersFor("any")
	if err != nil || tr.For(Light).Account != "openai-home" || tr.For(Mid).ID != "claude-opus-5-5" {
		t.Fatal(tr, err)
	}
	if SameCache(tr.Light, tr.Heavy) {
		t.Fatal("different accounts never share a cache")
	}
	r.Spaces["x"] = Tiers{Heavy: Model{"missing", "m"}, Light: Model{"openai-home", "m"}}
	if _, err := r.TiersFor("x"); err == nil {
		t.Fatal("unconnected account must fail")
	}
}
