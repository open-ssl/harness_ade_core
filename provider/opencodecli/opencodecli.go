// Package opencodecli: an opencode subscription through the opencode CLI (`opencode run`), with
// opencode's own agent loop and tools. Sessions live in opencode (resumed by id).
//
// The CLI flags are configurable (Flags) because opencode's run options change between releases;
// the defaults match opencode v2.5: `run --model <provider/model> --session <id> --agent <agent>
// --format json [--auto]`.
package opencodecli

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"strings"

	"github.com/open-ssl/harness_ade_core/provider"
)

// Flags: the option names of `opencode run` ("" = do not pass that option).
type Flags struct {
	Model   string `json:"model"`   // default --model
	Session string `json:"session"` // default --session
	Agent   string `json:"agent"`   // default --agent
	Format  string `json:"format"`  // default --format (value "json")
}

type Config struct {
	Account string `json:"account"`
	Bin     string `json:"bin"` // "" = opencode on PATH
	// Agent: the opencode agent for turns ("build" edits, "plan" is read-only); "" = default.
	Agent string `json:"agent"`
	// ConfigFile: an opencode.json for these runs (permissions, providers); passed as OPENCODE_CONFIG.
	ConfigFile string `json:"configFile"`
	Flags      *Flags `json:"flags,omitempty"`
	// AutoApprove: pass --auto (approve permissions that are not explicitly denied). Without it a
	// headless run waits for an approval nobody can give.
	AutoApprove bool `json:"autoApprove"`
	// Env: extra environment (e.g. provider keys) for the process.
	Env map[string]string `json:"env,omitempty"`
}

type CLI struct{ cfg Config }

func New(cfg Config) *CLI { return &CLI{cfg: cfg} }

func (c *CLI) Account() string { return c.cfg.Account }

func (c *CLI) flags() Flags {
	f := Flags{Model: "--model", Session: "--session", Agent: "--agent", Format: "--format"}
	if c.cfg.Flags != nil {
		f = *c.cfg.Flags
	}
	return f
}

func (c *CLI) bin() string {
	if c.cfg.Bin != "" {
		return c.cfg.Bin
	}
	return "opencode"
}

// Args for one run (exported for tests and dry runs). opencode has no separate system-prompt
// flag: the stable system text is sent once, in the first message of a session.
func (c *CLI) Args(r provider.Request, agent string) []string {
	f := c.flags()
	a := []string{"run"}
	if f.Model != "" && r.Model != "" {
		a = append(a, f.Model, r.Model)
	}
	if f.Session != "" && r.SessionID != "" {
		a = append(a, f.Session, r.SessionID)
	}
	if f.Agent != "" && agent != "" {
		a = append(a, f.Agent, agent)
	}
	if f.Format != "" {
		a = append(a, f.Format, "json")
	}
	if c.cfg.AutoApprove {
		a = append(a, "--auto")
	}
	a = append(a, r.Extra...)
	prompt := r.Prompt
	if r.SessionID == "" && r.System != "" {
		prompt = r.System + "\n\n---\n\n" + prompt
	}
	return append(a, prompt)
}

func (c *CLI) env() []string {
	env := os.Environ()
	if c.cfg.ConfigFile != "" {
		env = append(env, "OPENCODE_CONFIG="+c.cfg.ConfigFile)
	}
	for k, v := range c.cfg.Env {
		env = append(env, k+"="+v)
	}
	return env
}

func (c *CLI) run(ctx context.Context, args []string, cwd string, on func(provider.Event)) (provider.Result, error) {
	cmd := exec.CommandContext(ctx, c.bin(), args...)
	cmd.Dir, cmd.Env = cwd, c.env()
	out, err := cmd.StdoutPipe()
	if err != nil {
		return provider.Result{}, err
	}
	if err := cmd.Start(); err != nil {
		return provider.Result{}, err
	}
	res := ParseStream(out, on)
	if err := cmd.Wait(); err != nil {
		res.IsError = true
		return res, err
	}
	return res, nil
}

// Run: one turn. Tool limits (Request.Tools/Deny/GuardJSON) are not enforced by this adapter:
// opencode applies its agent's permissions from ConfigFile.
func (c *CLI) Run(ctx context.Context, r provider.Request, on func(provider.Event)) (provider.Result, error) {
	res, err := c.run(ctx, c.Args(r, c.cfg.Agent), r.Cwd, on)
	if res.Model == "" {
		res.Model = r.Model
	}
	if res.SessionID == "" {
		res.SessionID = r.SessionID
	}
	return res, err
}

// Ask: one stateless call (a fresh session each time).
func (c *CLI) Ask(ctx context.Context, model, prompt string, _ bool) (string, error) {
	res, err := c.run(ctx, c.Args(provider.Request{Model: model, Prompt: prompt}, ""), os.TempDir(), nil)
	return strings.TrimSpace(res.Text), err
}

// ParseStream reads JSON lines defensively: field names differ between opencode versions, so it
// looks for a session id (sessionID / session_id / sessionId), text (text / content / part.text),
// a tool name (tool / part.tool) and token counts (tokens.{input,output,cache.read,cache.write}).
// Lines that are not JSON count as plain answer text.
func ParseStream(r io.Reader, on func(provider.Event)) provider.Result {
	var res provider.Result
	var text []string
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 1<<20), 64<<20)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var e map[string]any
		if json.Unmarshal([]byte(line), &e) != nil {
			text = append(text, line)
			continue
		}
		part, _ := e["part"].(map[string]any)
		if sid := first(e, part, "sessionID", "session_id", "sessionId"); sid != "" {
			res.SessionID = sid
		}
		if m := first(e, part, "modelID", "model"); m != "" {
			res.Model = m
		}
		if tool := first(e, part, "tool"); tool != "" {
			if on != nil {
				on(provider.Event{Kind: "tool", Tool: tool})
			}
		} else if t := first(e, part, "text", "content"); t != "" {
			text = append(text, t)
			if on != nil {
				on(provider.Event{Kind: "text", Text: t})
			}
		}
		for _, src := range []map[string]any{e, part} {
			tk, _ := src["tokens"].(map[string]any)
			if tk == nil {
				continue
			}
			res.Usage.Input += num(tk["input"])
			res.Usage.Output += num(tk["output"])
			if cache, ok := tk["cache"].(map[string]any); ok {
				res.Usage.CacheRead += num(cache["read"])
				res.Usage.CacheWrite += num(cache["write"])
			}
			res.ContextTokens = num(tk["input"]) + res.Usage.CacheRead
			res.Usage.CostUSD += fnum(src["cost"])
		}
		if t, _ := e["type"].(string); t == "error" {
			res.IsError = true
		}
	}
	res.Text = strings.TrimSpace(strings.Join(text, "\n"))
	return res
}

func first(a, b map[string]any, keys ...string) string {
	for _, m := range []map[string]any{a, b} {
		for _, k := range keys {
			if s, ok := m[k].(string); ok && s != "" {
				return s
			}
		}
	}
	return ""
}

func fnum(v any) float64 { f, _ := v.(float64); return f }
func num(v any) int      { return int(fnum(v)) }
