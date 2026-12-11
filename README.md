# Harness ade core

A decision layer in front of LLM calls. A host — a desktop app, a chat bot on a VM, a server worker — describes its connected subscriptions and how each kind of conversation should be handled. For every message, the core decides which model on which account runs it, what prompt prefix it gets, which tools it may use, and when a conversation should move on. The host keeps its own I/O: chat transport, repositories, sandboxes, UI. The rules are the same for every host and every provider. To change how agents behave, change it here.

## Install

```
go get github.com/open-ssl/harness_ade_core@v0.1.0
```

## What the core owns and what the host owns

The core decides; the host executes and keeps its own conversation.

| Core (`session`) | Host |
| --- | --- |
| Routing state per conversation: provider session id per model, tier, effort, prefix snapshot, context size, last turn time, whether the conversation follows a plan, the shared digest | The conversation itself (messages, plans, attachments, titles), the transport (UI, chat bot), repositories, sandboxes, permissions UI |

A host may use only some packages. For example, it can keep its own chat model and its own CLI runner and take just `router` and `prefix`. It can also hand whole turns to `engine.Run`. The decisions are the same either way.

## How a turn goes

```
host: message ─► engine.Prepare ─► provider.Run ─► engine.Commit ─► host: reply
                 │ router: tier + effort (profile classifier, cache-aware)
                 │ binding: tier → model on an account
                 │ prefix: stable system/tools, guard, per-turn notes
                 │ supervisor: team for the profile
                 │ session: model switch → own session or shared digest
```

`engine.Run` does all three steps. A host that executes turns itself calls `Prepare` and `Commit` around its own run.

## Packages

| Package | Role |
| --- | --- |
| `engine` | Entry point: config, `Prepare` / `Commit` / `Run`, model-switch handling, conversation budgets |
| `router` | Tier and effort per message. Profiles: `coding` (difficulty, with heuristics) and `chat` (small talk vs task). It does not switch the model of a warm session. |
| `binding` | Accounts and tier → model bindings. Light, mid and heavy can come from different subscriptions or providers. |
| `prefix` | Keeps the cached prefix (tools → system) byte-stable. Changes go into the message, and narrower limits are enforced by a `Guard` when a tool is called. |
| `supervisor` | `general`: one model does the work. `supervisor`: the main model analyses, plans, designs and verifies; light and mid models only execute, and every result returns to the main model. |
| `session` | Per-conversation state: provider session per model, tier, prefix snapshot, context size. Comes with a file store; hosts may bring their own. |
| `ctxshare` | A sectioned digest of a conversation with fixed anchors, for a model taking over (and for a memory vault) |
| `limits` | Usage windows per account, with pinned accounts first |
| `provider` | The backend interface and the light-model `Chain` |
| `provider/claudecli` | A Claude subscription through the Claude Code CLI |
| `provider/opencodecli` | An opencode subscription through `opencode run`, with opencode's own agent loop and tools. Option names are configurable (`flags`): check them against `opencode run --help` of the installed version. |
| `provider/openaicompat` | Any OpenAI-compatible endpoint (opencode Zen, OpenRouter, OpenAI, DeepSeek, vLLM, Ollama). Text only, no tools: for chat answers and light decisions. |

## Configuration

See `examples/config.json`.

- `accounts`: each connected subscription or key and its adapter (`kind`): `claude-cli`, `opencode-cli` or `openai-compatible`.
- `profiles`: per kind of conversation, the router profile, the team mode and the model for each tier. A profile may mix accounts, for example heavy on Claude and light on opencode.
- `light`: the models that make decisions (classification, titles, digests), tried in order. A machine without local models lists a cheap cloud model here. With an empty list, the router uses heuristics and profile defaults.
- `newChatAtK` **/** `planChatAtK`: the context size after which a new conversation is advised. Conversations that follow a plan get the larger limit.

Any combination of accounts works: Claude only, opencode only, both, or several of each.

Tool limits: `claude-cli` enforces a mode's narrower tools through a hook command (`guardHook`, which reads the guard from `HARNESS_MODE_GUARD`). `opencode-cli` relies on the permissions of the opencode agent in its `configFile`.

## Cache rules (every provider with prefix caching)

1. **Tools and the system prompt do not change within a session.** Per-turn data goes into the message.
2. **Narrow tools with a guard, not by removing schemas.** Widen the schema only when a mode needs a tool the session lacks: one re-write, after which nothing changes.
3. **A cache belongs to one model on one account.** A warm session (≥30k tokens) keeps its model. A deliberate switch resumes that model's own session if one exists, and otherwise starts from the `ctxshare` digest instead of the history.
4. A cold session (cache TTL passed) may reshape for free.**

## Tests

```
go test ./...
```
