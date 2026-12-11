// Package claudecli: a Claude subscription through the Claude Code CLI (`claude -p`, stream-json).
// Sessions live in the CLI (--resume); the stable prefix is passed as --append-system-prompt and
// --tools / --disallowedTools; the mode guard runs as a PreToolUse hook command.
package claudecli

import (
	"bufio"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"strings"

	"github.com/open-ssl/harness_ade_core/limits"
	"github.com/open-ssl/harness_ade_core/provider"
)

type Config struct {
	Account string `json:"account"`
	Bin     string `json:"bin"`       // "" = claude on PATH
	Config  string `json:"configDir"` // CLAUDE_CONFIG_DIR of this account ("" = default login)
	// GuardHook: the command run as PreToolUse hook to enforce Request.GuardJSON ("" = none);
	// it receives the guard in HARNESS_MODE_GUARD.
	GuardHook string `json:"guardHook"`
}

type CLI struct{ cfg Config }

func New(cfg Config) *CLI { return &CLI{cfg: cfg} }

func (c *CLI) Account() string { return c.cfg.Account }

func (c *CLI) bin() string {
	if c.cfg.Bin != "" {
		return c.cfg.Bin
	}
	return "claude"
}

func (c *CLI) env(extra ...string) []string {
	env := os.Environ()
	if c.cfg.Config != "" {
		env = append(env, "CLAUDE_CONFIG_DIR="+c.cfg.Config)
	}
	return append(env, extra...)
}

// Args builds the CLI arguments for a request (exported for tests and dry runs).
func (c *CLI) Args(r provider.Request) []string {
	a := []string{"-p", "--input-format", "stream-json", "--output-format", "stream-json", "--verbose", "--strict-mcp-config", "--model", r.Model}
	if r.Effort != "" {
		a = append(a, "--effort", r.Effort)
	}
	if r.Tools != nil {
		a = append(a, "--tools", strings.Join(r.Tools, ","))
	}
	if len(r.Deny) > 0 {
		a = append(a, "--disallowedTools", strings.Join(r.Deny, ","))
	}
	if r.System != "" {
		a = append(a, "--append-system-prompt", r.System)
	}
	if r.GuardJSON != "" && c.cfg.GuardHook != "" {
		s, _ := json.Marshal(map[string]any{"hooks": map[string]any{"PreToolUse": []any{map[string]any{
			"matcher": "*", "hooks": []any{map[string]any{"type": "command", "command": c.cfg.GuardHook, "timeout": 10}}}}}})
		a = append(a, "--settings", string(s))
	}
	if r.MaxTurns > 0 {
		a = append(a, "--max-turns", itoa(r.MaxTurns))
	}
	if r.SessionID != "" {
		a = append(a, "--resume", r.SessionID)
	}
	return append(a, r.Extra...)
}

func (c *CLI) Run(ctx context.Context, r provider.Request, on func(provider.Event)) (provider.Result, error) {
	cmd := exec.CommandContext(ctx, c.bin(), c.Args(r)...)
	cmd.Dir = r.Cwd
	cmd.Env = c.env("HARNESS_MODE_GUARD=" + r.GuardJSON)
	in, _ := json.Marshal(map[string]any{"type": "user", "message": map[string]any{"role": "user", "content": r.Prompt}})
	cmd.Stdin = strings.NewReader(string(in) + "\n")
	out, err := cmd.StdoutPipe()
	if err != nil {
		return provider.Result{}, err
	}
	if err := cmd.Start(); err != nil {
		return provider.Result{}, err
	}
	res := ParseStream(out, on)
	err = cmd.Wait()
	if res.IsError && err == nil {
		err = context.Canceled
	}
	return res, err
}

// ParseStream reads stream-json events into a Result.
func ParseStream(r interface{ Read([]byte) (int, error) }, on func(provider.Event)) provider.Result {
	var res provider.Result
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 1<<20), 64<<20)
	for sc.Scan() {
		var e map[string]any
		if json.Unmarshal(sc.Bytes(), &e) != nil {
			continue
		}
		switch e["type"] {
		case "assistant":
			m, _ := e["message"].(map[string]any)
			if u, ok := m["usage"].(map[string]any); ok {
				res.ContextTokens = num(u["input_tokens"]) + num(u["cache_read_input_tokens"]) + num(u["cache_creation_input_tokens"])
			}
			if mdl, _ := m["model"].(string); mdl != "" {
				res.Model = mdl
			}
			for _, b := range list(m["content"]) {
				bm, _ := b.(map[string]any)
				switch bm["type"] {
				case "text":
					if on != nil {
						on(provider.Event{Kind: "text", Text: str(bm["text"])})
					}
				case "tool_use":
					if on != nil {
						on(provider.Event{Kind: "tool", Tool: str(bm["name"])})
					}
				}
			}
		case "rate_limit_event":
			info, _ := e["rate_limit_info"].(map[string]any)
			for k, v := range info {
				w, ok := v.(map[string]any)
				if !ok {
					continue
				}
				res.Limits = append(res.Limits, limits.Window{Name: k, Used: fnum(w["utilization"]), ResetsAt: fnum(w["resetsAt"])})
			}
		case "result":
			res.SessionID, res.Text = str(e["session_id"]), str(e["result"])
			res.IsError, _ = e["is_error"].(bool)
			res.Usage.CostUSD = fnum(e["total_cost_usd"])
			if u, ok := e["usage"].(map[string]any); ok {
				res.Usage.Input, res.Usage.Output = num(u["input_tokens"]), num(u["output_tokens"])
				res.Usage.CacheRead, res.Usage.CacheWrite = num(u["cache_read_input_tokens"]), num(u["cache_creation_input_tokens"])
			}
		}
	}
	return res
}

// Ask: one stateless call without tools or session.
func (c *CLI) Ask(ctx context.Context, model, prompt string, _ bool) (string, error) {
	cmd := exec.CommandContext(ctx, c.bin(), "-p", prompt, "--model", model, "--tools", "", "--output-format", "json",
		"--no-session-persistence", "--strict-mcp-config", "--settings", `{"disableAllHooks":true}`)
	cmd.Env = c.env()
	cmd.Dir = os.TempDir()
	out, err := cmd.Output()
	if err != nil {
		return "", err
	}
	var r struct {
		Result string `json:"result"`
	}
	if err := json.Unmarshal(out, &r); err != nil {
		return "", err
	}
	return r.Result, nil
}

func str(v any) string   { s, _ := v.(string); return s }
func list(v any) []any   { l, _ := v.([]any); return l }
func fnum(v any) float64 { f, _ := v.(float64); return f }
func num(v any) int      { return int(fnum(v)) }
func itoa(n int) string  { b, _ := json.Marshal(n); return string(b) }
