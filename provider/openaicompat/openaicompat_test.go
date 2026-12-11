package openaicompat

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/open-ssl/harness_ade_core/provider"
)

func TestRunKeepsHistory(t *testing.T) {
	var got []int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var b struct {
			Messages []msg `json:"messages"`
		}
		_ = json.NewDecoder(r.Body).Decode(&b)
		got = append(got, len(b.Messages))
		_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"ok"}}],"usage":{"prompt_tokens":10,"completion_tokens":2,"prompt_tokens_details":{"cached_tokens":8}}}`))
	}))
	defer srv.Close()
	c := New(Config{Account: "oc", BaseURL: srv.URL})
	r1, err := c.Run(context.Background(), provider.Request{Model: "m", System: "sys", Prompt: "a"}, nil)
	if err != nil || r1.Usage.CacheRead != 8 {
		t.Fatal(err, r1)
	}
	_, _ = c.Run(context.Background(), provider.Request{Model: "m", Prompt: "b", SessionID: r1.SessionID}, nil)
	if got[0] != 2 || got[1] != 4 {
		t.Fatalf("history: %v", got)
	}
}
