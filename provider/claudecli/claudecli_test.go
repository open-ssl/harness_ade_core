package claudecli

import (
	"slices"
	"strings"
	"testing"

	"github.com/open-ssl/harness_ade_core/provider"
)

func TestArgsAndStream(t *testing.T) {
	c := New(Config{GuardHook: "guard"})
	a := c.Args(provider.Request{Model: "opus", Tools: []string{"Read"}, System: "s", SessionID: "x", GuardJSON: "{}"})
	if !slices.Contains(a, "--resume") || !slices.Contains(a, "--settings") || !slices.Contains(a, "Read") {
		t.Fatal(a)
	}
	stream := `{"type":"assistant","message":{"model":"claude-opus-5-5","usage":{"input_tokens":2,"cache_read_input_tokens":1000},"content":[{"type":"text","text":"hi"}]}}
{"type":"rate_limit_event","rate_limit_info":{"five_hour":{"utilization":0.3,"resetsAt":1}}}
{"type":"result","session_id":"S","result":"done","total_cost_usd":0.1,"usage":{"cache_read_input_tokens":1000}}`
	r := ParseStream(strings.NewReader(stream), nil)
	if r.SessionID != "S" || r.ContextTokens != 1002 || len(r.Limits) != 1 || r.Usage.CacheRead != 1000 {
		t.Fatalf("%+v", r)
	}
}
