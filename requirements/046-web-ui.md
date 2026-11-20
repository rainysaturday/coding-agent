# Requirement 046: Web UI — **REMOVED**

> **Status: Withdrawn.** The web UI was removed from the codebase and is no
> longer a requirement. This file is kept as a decision record only; it must not
> be read as a specification to implement. Re-introducing a browser front end
> requires a new requirement, re-approved on its own merits.

## What was removed

The optional browser front end (`--web`) exposed the same interactions as the
terminal TUI from a browser: prompt entry with live token streaming, tool-call
cards, the context-size indicator, runtime statistics, input history,
cancellation, slash commands, and theme selection.

Removed components:

- `implementation/webui/` — the whole package: `server.go` (HTTP routing,
  same-origin guard), `session.go` (per-session agent state and run mutex),
  `handlers.go` (REST + SSE handlers), `events.go` (event types), `sse.go`
  (Server-Sent Events writer), `static.go` (`go:embed` loader).
- `implementation/webui/static/` — the embedded dependency-free frontend:
  `index.html`, `app.js`, `styles.css`.
- Its tests: `webui_test.go`, `sse_test.go`, `security_test.go`,
  `schedule_test.go`.
- CLI flags `--web`, `--web-addr`, `--web-port`,
  `--web-session-idle-timeout`.
- Config fields `Web`, `WebAddr`, `WebPort`, `WebSessionIdleTimeout`; the
  `web`, `web_addr`, `web_port` config-file keys; and the
  `CODING_AGENT_WEB`, `CODING_AGENT_WEB_ADDR`, `CODING_AGENT_WEB_PORT`,
  `CODING_AGENT_WEB_SESSION_IDLE_TIMEOUT` environment variables.
- `runWebMode()` and the web-mode dispatch in `main.go`.

## Rationale

The project is a *minimal* harness (Requirement 024) and the TUI already covers
every interaction the web UI offered. Carrying a second front end meant a
parallel implementation of prompt input, streaming, tool feedback, context
display, statistics, history, cancellation, slash commands, and theming that all
had to be kept in step with the TUI by hand. That duplicated surface was judged
not worth its ongoing maintenance cost.

An earlier code review of the tree (deleted from the repo; recover it with
`git log --all --oneline -- review.md` then `git show <commit>:review.md`)
recorded the same pressure: the package was the source of several findings — a
leaked session broadcast closure, unsynchronised theme globals reachable from
web handlers, and an unguarded SSE keep-alive goroutine.

## Consequences

- The TUI in `implementation/tui/` is the only interactive front end.
- `--web` now fails fast with `unknown flag: --web` rather than silently
  starting the terminal UI.
- Requirement 024 (zero external dependencies) is unaffected and easier to hold:
  no HTTP server, router, or websocket library is needed at all.
- Requirement 048 (scheduled messages), 042 (themes), 003 (statistics), 019
  (history) and 020 (cancellation) are now specified against the TUI only.
- `agent.Agent.GetConversation()` and the `agent.ConversationMessage` snapshot
  type survive, but their only production caller was the web UI's session
  rehydration; they are now exercised by tests alone and are candidates for
  future removal.

## Recovery

The implementation is intact in git history before the removal commit
(`git log --diff-filter=D -- implementation/webui`).

## Related Requirements

- **024-zero-external-dependencies.md**: the constraint this feature had to work
  within, and the one the removal makes easier to maintain.
- **002-tui-input-prompt.md**: the surviving front end.
