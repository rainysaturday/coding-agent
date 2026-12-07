# Requirement 051: Interactive Model Switcher

## Description
The agent must let the user choose the session's model interactively, from the
models the inference server actually reports:

1. A `/model` command (alias `/mod`) opens an interactive pick-list of the
   server's models and switches the session to the chosen one.
   `/model <name>` switches to that name directly, without a query.
2. When the session starts interactively and the server reports **several**
   models, the same pick-list is offered at startup, with the first model
   (the one auto-detection would adopt, requirement 050) pre-selected.

## Motivation
Requirement 050 made startup adopt the first model a server reports when
several are on offer, and said so on stderr. That is a safe default, but on a
server with several models loaded — or a hosted catalog — the user very often
wants a different one, and previously the only way to get it was to restart
with `--model`. Switching should be a session action, not a relaunch, and the
startup pick should be a question rather than a note.

## Behaviour
1. **`/model` opens the switcher.** The agent queries the same model-list
   endpoint as startup detection (same URL rules, credentials and headers —
   `ListModels` on the session's own client), bounded by its own 10 second
   timeout so a dead endpoint costs seconds, not the 24-hour chat timeout.
   The pick-list is pre-selected at the model currently in use when the
   server's listing recognises it.
2. **`/model <name>` switches directly.** A named model is used verbatim and
   the server is never queried: the user has named the model, and a server
   that accepts models its list endpoint does not report should not be
   second-guessed.
3. **`/mod` is an alias** of `/model`.
4. **Switching keeps the session.** The conversation context is untouched;
   only the model the inference client talks to changes. The config records
   the new name (so the startup banner's "detected" label is cleared — a
   model picked through `/model` is user-chosen), and `CODING_AGENT_MODEL`
   is refreshed so subagents spawned later inherit it.
5. **Cancellation is clean.** Esc/Ctrl+C (terminal) or an empty line
   (fallback) leaves the model untouched and says the switch was cancelled.
   A failed model-list query is reported and likewise leaves the model alone.
6. **Startup: several models means a choice.** In an interactive session on
   a real terminal, a multi-model listing no longer just prints the
   requirement-050 note: the pick-list is shown with the first model
   pre-selected, so pressing Enter immediately accepts the auto-detected
   default. Cancelling keeps the first model and prints the note instead.
7. **Startup: everything else is unchanged (requirement 050).** A
   user-explicit model still skips the query entirely; a single model is
   still adopted silently; one-shot mode, `--quiet` and non-terminal stdin
   still get the stderr note rather than a pick-list; `--version`, `--help`
   and `--list-tools` stay offline.
8. **The pick-list degrades gracefully.** Without a usable terminal (piped
   stdin) it prints a numbered list and reads the choice as a line of text,
   so the choice exists in every environment the selector can be reached in.

## User Interface
- **`/model`** — lists the server's models (`❯` marks the current choice),
  navigated with ↑/↓, confirmed with Enter, cancelled with Esc or Ctrl+C.
  A position hint (`[3-4 of 5]`) keeps long catalogs (Copilot lists hundreds)
  navigable inside a scrolling viewport.
- **`/model <name>`** — prints `[Model switched to: <name>]` immediately.
- **Startup with several models** — a dim line names the endpoint, the count
  and the pre-selected model, then the pick-list runs before the banner.
  Cancelling prints `Note: kept the first model (X) of the N offered; run
  /model to switch later.` on stderr.
- **Help output** lists `/model [name]` and the `/mod` alias.

## Acceptance Criteria
- [x] `/model` queries the server's model list and offers an interactive
      pick-list, pre-selected at the model in use
- [x] Choosing an entry switches the session's model; the conversation
      context is kept and subsequent requests carry the new name
- [x] `/model <name>` switches to the named model without querying the server
- [x] `/mod` behaves identically to `/model`
- [x] Esc/Ctrl+C cancels the switch and leaves the model untouched
- [x] A failed model-list query is reported and leaves the model untouched
- [x] An empty server listing is reported as such
- [x] Switching clears the "auto-detected" label and refreshes
      `CODING_AGENT_MODEL` for later subagents
- [x] Interactive startup with several models offered shows the pick-list
      with the first model pre-selected; Enter keeps the auto-detected pick
- [x] Cancelling the startup switcher keeps the first model and prints the
      fallback note on stderr
- [x] A single reported model never triggers the startup switcher
- [x] An explicit model (`--model`, env, config file) still skips the query
      and the switcher (requirement 050 unchanged)
- [x] One-shot mode, `--quiet` and non-terminal stdin never see a pick-list
- [x] Without a terminal the pick-list degrades to a numbered prompt
- [x] The model-list query for `/model` is bounded by its own timeout
- [x] `--help` documents `/model` and `/mod`
- [x] No external dependencies are introduced (requirement 024)

## Implementation Notes
- `implementation/tui/select.go` owns the pick-list: `SelectFromList`
  renders a scrolling viewport in raw mode (arrow keys, Enter, Esc) and
  falls back to a numbered prompt when raw mode is unavailable.
- The pick-list runs on the terminal's **alternate screen**
  (`\033[?1049h` ... `\033[?1049l`): the frame is drawn on a clean canvas
  from row 0, so it always fits and can never scroll, and the caller's
  conversation output reappears untouched when the selection ends. This
  matters mid-session, where banner/conversation content above the frame
  would otherwise push it off the screen and desynchronise the repaint.
  The startup intro line is drawn by the selector itself
  (`SelectFromListWithIntro`) so it is not orphaned on the caller's screen.
- The in-place repaint is correct under these rendering rules, each covered
  by a test:
  - the terminal size is re-queried before every frame (stdout first, since
    the output side decides wrapping), falling back to conservative defaults;
    a wrong size costs cosmetics only, never alignment;
  - repositioning uses cursor save/restore — `ESC 7` before the first frame,
    `ESC 8` + `\033[J` (erase below) before every repaint. `ESC 7`/`ESC 8`
    are the sequences every terminfo entry exposes as `sc`/`rc` (xterm,
    linux console, screen, tmux), so the repaint never depends on counting
    output lines and a wrapped line cannot desynchronise later frames;
  - every line (title, rows, hint, intro) is truncated to the terminal's
    **display width** — East Asian wide characters and emoji count as two
    columns — so in the normal case nothing wraps in the first place;
  - every line (title, rows, hint, intro) ends with an explicit **CR+LF**:
    raw mode disables the kernel's output processing (OPOST), so a bare LF
    would move the cursor down while keeping its column and staircase the
    frame one line further right with every row;
  - the frame is capped to the terminal height (minus title, hint and
    slack), so it always fits on the clean canvas.
- Key reading takes the whole burst in one `Read`: terminals deliver an
  arrow key as a single 3-byte write, so a read returning one byte after
  ESC is a lone Esc (cancel) rather than an unfinished sequence. Reading
  byte-by-byte instead blocks until the next keypress, which makes Esc
  appear dead.
- `inference.InferenceClient.SetModel`/`GetModel` change the model used in
  request bodies; `inference.DetectModelList` is `DetectModel`'s
  listing-level variant returning every id in the server's order, so the
  switcher and startup detection share one query implementation.
- `agent.SetModel`/`Model`/`ListModels` expose the switch to the front end.
- `main.go`: `switchModel` implements the command, `applyModelSwitch`
  updates agent, config and exported environment; `resolveModelAtStartup`
  offers the startup switcher through `canOfferStartupModelSwitch` (a
  variable, so tests can drive it without a terminal) and
  `promptStartupModelSwitch`.

## Related Requirements
- 050 — Model auto-detection (the startup switcher refines its "first wins"
  path; every other behaviour of 050 is unchanged)
- 007 — Inference backend
- 024 — Zero external dependencies
- 025 — Non-interactive one-shot mode (never offers the switcher)
- 031 — GitHub Copilot backend (endpoint-specific model-list paths)
- 040 — Subagent tool (inherits the switched model via the environment)