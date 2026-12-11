// Package openaicompat: any OpenAI-compatible Chat Completions endpoint — opencode Zen,
// OpenRouter, OpenAI, DeepSeek, a self-hosted vLLM, or Ollama (http://localhost:11434/v1).
// Stateless: the conversation is kept by this adapter per session id (in memory), and the
// stable system prompt goes first so the provider's prefix cache applies.
package openaicompat

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/open-ssl/harness_ade_core/provider"
)

// Config of one account.
type Config struct {
	Account string `json:"account"`
	BaseURL string `json:"baseUrl"` // e.g. https://opencode.ai/zen/v1
	// KeyEnv: the environment variable with the API key ("" = no auth, e.g. local Ollama).
	KeyEnv string `json:"keyEnv"`
}

type msg struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type Client struct {
	cfg  Config
	http *http.Client
	mu   sync.Mutex
	hist map[string][]msg
}

func New(cfg Config) *Client {
	return &Client{cfg: cfg, http: &http.Client{Timeout: 10 * time.Minute}, hist: map[string][]msg{}}
}

func (c *Client) Account() string { return c.cfg.Account }

func (c *Client) call(ctx context.Context, model string, msgs []msg, json bool) (string, provider.Usage, error) {
	body := map[string]any{"model": model, "messages": msgs}
	if json {
		body["response_format"] = map[string]string{"type": "json_object"}
	}
	b, _ := jsonMarshal(body)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(c.cfg.BaseURL, "/")+"/chat/completions", bytes.NewReader(b))
	if err != nil {
		return "", provider.Usage{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	if c.cfg.KeyEnv != "" {
		key := os.Getenv(c.cfg.KeyEnv)
		if key == "" {
			return "", provider.Usage{}, fmt.Errorf("%s is not set", c.cfg.KeyEnv)
		}
		req.Header.Set("Authorization", "Bearer "+key)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return "", provider.Usage{}, err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	if resp.StatusCode/100 != 2 {
		return "", provider.Usage{}, fmt.Errorf("%s: %s", resp.Status, strings.TrimSpace(string(raw)))
	}
	var r struct {
		Choices []struct {
			Message msg `json:"message"`
		} `json:"choices"`
		Usage struct {
			Prompt     int `json:"prompt_tokens"`
			Completion int `json:"completion_tokens"`
			Details    struct {
				Cached int `json:"cached_tokens"`
			} `json:"prompt_tokens_details"`
		} `json:"usage"`
	}
	if err := jsonUnmarshal(raw, &r); err != nil {
		return "", provider.Usage{}, err
	}
	if len(r.Choices) == 0 {
		return "", provider.Usage{}, errors.New("empty answer")
	}
	u := provider.Usage{Input: r.Usage.Prompt - r.Usage.Details.Cached, Output: r.Usage.Completion, CacheRead: r.Usage.Details.Cached}
	return r.Choices[0].Message.Content, u, nil
}

// Ask: one stateless call.
func (c *Client) Ask(ctx context.Context, model, prompt string, json bool) (string, error) {
	s, _, err := c.call(ctx, model, []msg{{"user", prompt}}, json)
	return s, err
}

// Run: one turn of a session (no tools: text in, text out).
func (c *Client) Run(ctx context.Context, r provider.Request, on func(provider.Event)) (provider.Result, error) {
	sid := r.SessionID
	if sid == "" {
		sid = fmt.Sprintf("oc-%d", time.Now().UnixNano())
	}
	c.mu.Lock()
	h := append([]msg(nil), c.hist[sid]...)
	c.mu.Unlock()
	if len(h) == 0 && r.System != "" {
		h = append(h, msg{"system", r.System})
	}
	h = append(h, msg{"user", r.Prompt})
	text, u, err := c.call(ctx, r.Model, h, false)
	if err != nil {
		return provider.Result{SessionID: sid, IsError: true, Text: err.Error()}, err
	}
	h = append(h, msg{"assistant", text})
	c.mu.Lock()
	c.hist[sid] = h
	c.mu.Unlock()
	if on != nil {
		on(provider.Event{Kind: "text", Text: text})
	}
	return provider.Result{SessionID: sid, Text: text, Model: r.Model, Usage: u, ContextTokens: u.Input + u.CacheRead}, nil
}

var (
	jsonMarshal   = json.Marshal
	jsonUnmarshal = json.Unmarshal
)
