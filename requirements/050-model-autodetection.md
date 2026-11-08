# Requirement 050: Model Auto-Detection

## Description
When the user has not named a model, the agent must ask the inference server
which model it serves and use that name, instead of sending the built-in
default (`llama3`) and hoping the server happens to recognise it.

Startup must show which model the session will use, and say whether the name
was detected from the server or supplied by the user.

## Motivation
The usual deployment is a local inference server (llama.cpp, Ollama, vLLM, ...)
with exactly **one** model loaded. In that setup the model name is a fact about
the server, not a preference of the user, yet every invocation had to repeat it
with `--model` — or watch the first request fail with a model-not-found error
because the hardcoded `llama3` does not exist on that server.

## Behaviour
1. **User-specified wins.** A model named by `--model`, `CODING_AGENT_MODEL` or
   a `model=` line in the config file is used verbatim. The model list is never
   queried, so a configured setup pays no startup request.
2. **Otherwise ask the server.** `GET <endpoint>/v1/models` — the OpenAI
   convention — and use the single model it reports.
   The path follows the same endpoint rules as chat requests: `/models` for
   GitHub Copilot, `/inference/models` for GitHub Models, `/v1/models` for
   everything else (a configured endpoint ending in `/v1` is not doubled).
3. **Ambiguity is refused, not guessed.** If the server lists several models,
   picking one could silently run the entire session on the wrong model (a
   hosted endpoint such as Copilot lists hundreds). The configured default is
   kept and the user is told to pass `--model`, with the alternatives named.
4. **Failure is not fatal.** An unreachable endpoint, a non-2xx answer, a
   missing `/v1/models` route or an unparseable body all produce a warning on
   stderr and the configured default, which is exactly the pre-existing
   behaviour. Startup must not hang: the model query has its own 10 second
   bound rather than inheriting the 24-hour chat timeouts.
5. **Subagents inherit the result.** Detection happens before the resolved
   configuration is exported to `CODING_AGENT_*`, so spawned subagents receive
   the detected name through `CODING_AGENT_MODEL` and do not re-query.

## User Interface
- **Interactive**: the startup banner gains a `Model:` row, annotated when the
  name was detected — `Model: qwen36-27b (detected from http://localhost:8080)`.
- **Web UI**: the launch banner gains the same `Model:` row, and the state
  event sent to the browser already carries `cfg.Model`, so it shows the
  detected name without further changes.
- **One-shot (`-p`)**: output is routinely piped, so nothing extra is printed
  unless `--verbose` is given, when a `Model: ... (detected from ...)` line is
  written to **stderr**.
- **`--quiet`** suppresses the fallback warning too.
- `--version`, `--help` and `--list-tools` stay offline: they exit before any
  model query.

## Acceptance Criteria
- [x] With no model configured, the model list is queried and a single reported
      model is used for the session
- [x] The chat request carries the detected name (verified end to end against a
      server that echoes the `model` field it received)
- [x] `--model`, `CODING_AGENT_MODEL` and a config-file `model=` each mark the
      model as user-chosen, suppress the query, and are never overridden
- [x] An empty `model=` in a config file is treated as "not chosen" and does not
      clobber the default
- [x] The models path matches the endpoint type: `/v1/models`, `/models`
      (Copilot), `/inference/models` (GitHub Models), with no doubled `/v1`
- [x] The API key is sent to the models endpoint, and Copilot-specific headers
      are included there as well
- [x] Several reported models are not guessed between: the default is kept and
      the warning names the alternatives and the `--model` flag
- [x] A long listing is collapsed in the warning (Copilot lists hundreds) rather
      than dumped in full
- [x] An unreachable, erroring or non-conforming endpoint warns and falls back
      to the default instead of failing startup
- [x] The query is bounded by its own timeout, so a dead endpoint costs seconds
      at startup, not the 24-hour chat timeout
- [x] The detected model is exported to subagents, which then skip detection
- [x] The interactive and web banners show the model and label it as detected
- [x] One-shot mode stays pipe-clean; only `--verbose` prints a notice, to stderr
- [x] `--quiet` suppresses the fallback warning
- [x] `--version` / `--help` / `--list-tools` contact no server
- [x] No external dependencies are introduced (requirement 024)

## Implementation Notes
`implementation/inference/models.go` owns the query:

- `buildModelsURL()` mirrors `buildURL()` for the models route, so endpoint
  handling lives in one place and both stay in step.
- `ListModels(ctx)` decodes the OpenAI `{"object":"list","data":[{"id":...}]}`
  envelope, and also accepts a `{"models":[...]}` array of objects or bare
  strings, which some servers answer with instead. The body is read through a
  `LimitReader`, so an endpoint that replies with a huge payload on every path
  cannot balloon startup memory.
- `DetectModel(cfg)` is the policy layer: exactly one id is returned, anything
  else is an error explaining why, so the caller's fallback is always the
  documented one.

`resolveModelAtStartup(cfg)` in `main.go` is the only caller. It runs after the
`--version`/`--help`/`--list-tools` exits and before `exportResolvedConfigToEnv`,
which is what gives subagents the detected name and keeps those flags offline.

`config.Config` gained two booleans. `ModelExplicit` records whether any of the
three configuration layers wrote `Model` — without it there is no way to tell
"the user chose llama3" from "nobody said anything", since the default is filled
in by `DefaultConfig()` before parsing starts. `ModelAutoDetected` records the
provenance for display.

## Related Requirements
- 007 — Inference backend
- 024 — Zero external dependencies
- 025 — Non-interactive one-shot mode
- 031 — GitHub Copilot backend (endpoint-specific paths and headers)
- 040 — Subagent tool (configuration inheritance via the environment)
