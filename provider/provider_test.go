package provider

import (
	"context"
	"errors"
	"testing"
)

func TestChainFallsThrough(t *testing.T) {
	c := Chain{
		{Source: "local", Ask: func(context.Context, string, bool) (string, error) { return "", errors.New("down") }},
		{Source: "cloud", Ask: func(context.Context, string, bool) (string, error) { return "yes", nil }},
	}
	s, src, err := c.Ask("q", false)
	if err != nil || s != "yes" || src != "cloud" {
		t.Fatal(s, src, err)
	}
	if (Chain{}).RouterAsker() != nil {
		t.Fatal("empty chain = heuristics only")
	}
}
