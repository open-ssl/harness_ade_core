package router

import (
	"errors"
	"strings"
	"testing"
	"time"
)

func TestHeuristicTiers(t *testing.T) {
	cases := map[string]string{
		"rename variable foo to bar":                         "light",
		"переименуй переменную x":                            "light",
		"add a unit test for ParseLine":                      "mid",
		"why does this deadlock under load? design a fix":    "heavy",
		"почему не обновляется при нажатии на рефреш":        "mid",
		"покажи почему падает":                               "light",
		"нужен план работ":                                   "mid",
		"panic: runtime error\ngoroutine 1 [running]:\nmain": "heavy",
	}
	for text, want := range cases {
		d := Decide(Input{Text: text}, nil)
		if d.Tier != want {
			t.Errorf("%q: got %s (%s) want %s", text, d.Tier, d.Reason, want)
		}
	}
}

func TestModelFallbackAndParse(t *testing.T) {
	bad := func(string, time.Duration) (string, string, error) { return "", "", errors.New("down") }
	if d := Decide(Input{Text: "hmm"}, bad); d.Tier != "mid" || d.Source != "fallback" {
		t.Fatalf("fallback: %+v", d)
	}
	junk := func(string, time.Duration) (string, string, error) { return "not json", "claude:haiku", nil }
	if d := Decide(Input{Text: "hmm"}, junk); d.Source != "fallback" {
		t.Fatalf("junk: %+v", d)
	}
	ok := func(string, time.Duration) (string, string, error) {
		return "Sure: {\"complexity\":\"high\",\"confidence\":0.9}", "ollama:qwen2.5:1.5b", nil
	}
	if d := Decide(Input{Text: "hmm"}, ok); d.Tier != "heavy" || d.Source != "ollama:qwen2.5:1.5b" {
		t.Fatalf("model: %+v", d)
	}
}

func TestStickyAndBounds(t *testing.T) {
	low := func(string, time.Duration) (string, string, error) {
		return `{"complexity":"low","confidence":0.5}`, "ollama:qwen2.5:1.5b", nil
	}
	high := func(string, time.Duration) (string, string, error) {
		return `{"complexity":"high","confidence":0.5}`, "ollama:qwen2.5:1.5b", nil
	}
	// A heavy tier never sticks: an unsure "low" goes down.
	if d := Decide(Input{Text: "hmm", PrevTier: "heavy"}, low); d.Tier != "light" {
		t.Fatalf("heavy must not stick: %+v", d)
	}
	// A cheap tier holds against an unsure climb.
	if d := Decide(Input{Text: "hmm", PrevTier: "light"}, high); d.Tier != "light" || d.Source != "sticky" {
		t.Fatalf("sticky: %+v", d)
	}
	if d := Decide(Input{Text: "rename x", MinTier: "mid"}, nil); d.Tier != "mid" {
		t.Fatalf("floor: %+v", d)
	}
	if d := Decide(Input{Text: "redesign the architecture", MaxTier: "mid"}, nil); d.Tier != "mid" || d.Effort != "medium" {
		t.Fatalf("ceiling: %+v", d)
	}
	if d := Decide(Input{Text: "hmm", PrevTier: "heavy", MaxTier: "mid"}, high); d.Tier != "mid" {
		t.Fatalf("ceiling over sticky: %+v", d)
	}
}

func TestManualOverride(t *testing.T) {
	called := false
	ask := func(string, time.Duration) (string, string, error) { called = true; return "", "", errors.New("x") }
	d := Decide(Input{Text: "hmm", PrevTier: "light", Manual: "claude-opus-5-5", ManualTier: "heavy"}, ask)
	if d.Tier != "heavy" || d.Source != "manual_override" || called || !strings.Contains(d.Reason, "router suggested") {
		t.Fatalf("manual: %+v (asker called: %v)", d, called)
	}
}
