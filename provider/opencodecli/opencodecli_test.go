package opencodecli

import (
	"slices"
	"strings"
	"testing"

	"github.com/open-ssl/harness_ade_core/provider"
)

func TestArgs(t *testing.T) {
	c := New(Config{Agent: "build"})
	a := c.Args(provider.Request{Model: "opencode/m", System: "sys", Prompt: "hi"}, "build")
	if !slices.Contains(a, "--model") || slices.Contains(a, "--session") || !strings.HasPrefix(a[len(a)-1], "sys") {
		t.Fatal(a)
	}
	a = c.Args(provider.Request{Model: "m", Prompt: "next", SessionID: "S"}, "")
	if !slices.Contains(a, "S") || a[len(a)-1] != "next" {
		t.Fatal("a resumed session gets the message only:", a)
	}
	if a := New(Config{AutoApprove: true}).Args(provider.Request{Model: "m", Prompt: "x"}, ""); !slices.Contains(a, "--auto") {
		t.Fatal("autoApprove must pass --auto", a)
	}
	custom := New(Config{Flags: &Flags{Model: "-m"}})
	if a := custom.Args(provider.Request{Model: "m", Prompt: "x"}, ""); a[1] != "-m" || slices.Contains(a, "--format") {
		t.Fatal(a)
	}
}

func TestParseStream(t *testing.T) {
	s := `{"type":"step_start","sessionID":"ses_1"}
{"type":"tool_use","part":{"tool":"bash"}}
{"type":"text","part":{"text":"done","sessionID":"ses_1"}}
{"type":"step_finish","part":{"tokens":{"input":5,"output":3,"cache":{"read":100,"write":0}},"cost":0.01}}
plain line`
	var tools []string
	r := ParseStream(strings.NewReader(s), func(e provider.Event) {
		if e.Kind == "tool" {
			tools = append(tools, e.Tool)
		}
	})
	if r.SessionID != "ses_1" || r.Text != "done\nplain line" || r.Usage.CacheRead != 100 || r.ContextTokens != 105 || len(tools) != 1 {
		t.Fatalf("%+v %v", r, tools)
	}
}
