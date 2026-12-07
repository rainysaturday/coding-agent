# Requirement 052: Subagent Model Parameter

## Description
The `subagent` tool must let the calling model choose which model a
subagent runs on:

1. The tool gains an optional `model` parameter naming the model the
   subagent should use.
2. When `model` is omitted, behaviour is exactly as before (requirement
   040): the subagent inherits the session's model through
   `CODING_AGENT_MODEL`.
3. When `model` is given, it is validated best-effort against the
   inference server's model listing before the subagent is spawned, and
   is forwarded to the child process as `--model`.

## Motivation
Subagents previously had no say in their own model: the parent exports
the resolved session model to `CODING_AGENT_MODEL` and the child
inherits it, so a caller could only run a subagent on whatever model
the session happened to use. That blocks legitimate patterns — a cheap
fast model for bulk mechanical work while the session stays on a
stronger one, or a specialist model for a domain task — and gives the
calling model no way to express them.

## Behaviour
1. **Optional parameter.** `model` (string) joins `prompt` (required)
   and `persona` (optional) in the tool schema and description. A
   present-but-wrong-typed value is a type error ("model must be a
   string"); a blank or whitespace-only value counts as omitted.
2. **Validation is best-effort.** Before spawning, the parent queries
   the server's model listing — same URL rules, credentials and
   response shapes as startup detection and `/model` (requirement
   050/051), bounded by its own 10-second timeout. If the listing
   arrives and does not contain the name, the call fails immediately
   with an error naming the rejected model and listing the available
   ones, and **the child process is never spawned**.
3. **Unreachable listings pass through.** If the query fails (server
   down, no models endpoint, malformed response), the name is passed
   through untouched: the subagent's own inference calls surface the
   real error, and a server that accepts models its listing does not
   report should not be second-guessed (same principle as
   `/model <name>` in requirement 051).
4. **Forwarding.** A valid model is passed to the child as `--model
   <name>`. The CLI flag overrides the `CODING_AGENT_MODEL`
   environment variable the child would otherwise inherit, so the
   subagent runs on the requested model while the parent session is
   untouched. Without the parameter, no flag is passed and inheritance
   works exactly as in requirement 040.
5. **Attribution.** The completion line names the model when one was
   requested (`[Subagent] Task completed (model: X)`), so a run is
   attributable to the model that actually did the work. The tool
   result's `Extra` records the model either way.
6. **Everything else is unchanged (requirement 040).** Timeout,
   cancellation, nested-debug marking, summary extraction, tool and
   read-only forwarding all behave as before; the subagent still runs
   on the parent's endpoint, key and context limits.

## User Interface
- Tool schema: `subagent(prompt: string, persona?: string, model?: string)`.
- Success line: `[Subagent] Task completed (model: beta-model)` when a
  model was requested; unchanged otherwise.
- Failure line: `[Failed] Subagent` / `Error: model "nope-model" is not
  served by <endpoint>; available models: alpha-model, beta-model, ...`.

## Acceptance Criteria
- [x] The tool schema and description expose an optional `model` string
- [x] A served model is forwarded to the child as `--model` and the
      subagent's requests carry it, while the parent keeps its own model
- [x] An unserved model fails the call before any child process is
      spawned, with an error listing the available models
- [x] An unreachable or missing model listing passes the name through
      instead of blocking the call
- [x] Omitting `model` inherits the session model exactly as before
      (no `--model` flag passed)
- [x] A blank/whitespace model counts as omitted; a non-string model is
      a type error
- [x] The completion line names the model when one was requested
- [x] The models URL rules match the inference client (default `/v1/models`,
      Copilot `/models`, GitHub Models `/inference/models`)
- [x] The model-list query is bounded by its own timeout and response limit
- [x] No external dependencies are introduced (requirement 024)

## Implementation Notes
- `implementation/tools/subagent.go`: `validateSubagentModel` performs
  the best-effort check via `fetchServerModels`/`subagentModelsURL`
  (the `tools` package cannot import `inference` — it would be a cycle —
  so the listing query is a small self-contained HTTP call reusing the
  exported `config.IsGitHubCopilotEndpoint`/`IsGitHubModelsEndpoint`
  host rules). The endpoint and key come from the environment the
  parent already exports (`CODING_AGENT_API_ENDPOINT`,
  `CODING_AGENT_API_KEY`).
- The `--model` flag works because `config.ParseArgs` parses command
  line arguments after the environment, so the flag overrides the
  inherited `CODING_AGENT_MODEL`.
- `agent/tool_defs.go` carries the schema and description;
  `agent/agent_format.go` renders the attribution; `agent/agent_prompt.go`
  mentions the parameter to the calling model.

## Related Requirements
- 040 — Subagent tool (process model, inheritance, timeout, summary)
- 050 — Model auto-detection (listing query rules)
- 051 — Interactive model switcher (pass-through principle for named
  models; session model unaffected by this feature)
- 024 — Zero external dependencies
- 031 — GitHub Copilot backend (endpoint-specific model-list paths)