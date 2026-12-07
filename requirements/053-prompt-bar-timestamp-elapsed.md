# Requirement 053: Prompt Bar Timestamp and Elapsed Time

## Description
The interactive prompt bar already reports context usage (requirement 021)
and, when any exist, scheduled messages (requirement 048). It must also
show:

1. **A timestamp** — the current local time, so the user can see when a
   turn ended or when the bar was (re)drawn.
2. **Time elapsed since the last prompt was started** — the time since the
   user's most recent prompt submission, which measures how long the agent
   has been working since the last human input.

## Motivation
Without a clock on the bar there is no way to tell, from the session alone,
when a turn finished or how long a task actually took. Users running
long agentic turns want a quick read of "it is 15:04 and the agent has
been working for 2m30s since my last message" without opening the
statistics panel.

## Behaviour
1. **Bar layout.** The time info leads the bar, ahead of the context
   indicator:
   ```
   [15:04:05] [+2m30s] [Context: 100000 / 128000 (78.1%) ⚠] [Schedules: 2] ❯
   ```
2. **Timestamp.** `[HH:MM:SS]`, 24-hour local time, rendered dim. It is
   computed when the bar is drawn, so every draw — the initial prompt, a
   history-navigation repaint, a scheduled-message repaint — shows a fresh
   reading.
3. **Elapsed counter.** `[+<duration>]`, rendered cyan, shows the time
   since the most recent non-empty prompt was submitted. The baseline is
   the submission instant, so the counter reads as "how long the agent has
   been working since my last input" once the next bar appears.
4. **Duration format.** Compact and fixed-width within each unit range:
   `45s` below a minute, `2m05s` below an hour, `1h05m` from an hour up.
   Negative deltas (a clock jumping backwards) clamp to `0s`.
5. **No prior prompt, no counter.** Until the first prompt of the session
   is submitted there is no meaningful baseline, so the elapsed segment is
   omitted entirely rather than shown as `+0s`.
6. **Empty submissions do not reset the baseline.** Pressing Enter on an
   empty line starts no agent work; the counter keeps measuring the
   previous prompt.
7. **Ordering preserved.** The context indicator and the schedule counter
   keep their existing relative order (requirement 048's test asserts the
   schedule counter follows the context indicator).
8. **Scope.** Interactive mode only. One-shot mode (requirement 025) never
   draws the bar and is unaffected.

## User Interface
```
[09:05:03] [+45s] [Context: 10234 / 128000 (8.0%) ✓] ❯
```
- `[09:05:03]` — current time (dim).
- `[+45s]` — 45 seconds have passed since the previous prompt was submitted
  (cyan); absent on the session's first prompt.
- `[Context: ...]` — unchanged from requirement 021.
- `[Schedules: N]` — unchanged from requirement 048.

## Acceptance Criteria
- [x] Every prompt-bar draw shows a 24-hour `HH:MM:SS` timestamp
- [x] The bar shows `[+<duration>]` since the most recent submitted prompt
- [x] The elapsed counter is omitted until the first prompt is submitted
- [x] Submitting a non-empty prompt records the submission time
- [x] Empty submissions leave the elapsed baseline untouched
- [x] Durations render compactly (`45s`, `2m05s`, `1h05m`) and clamp
      negatives to `0s`
- [x] The timestamp and elapsed counter survive prompt-line repaints
      (history navigation, scheduled notices) with fresh readings
- [x] The context indicator and schedule counter keep their positions and
      relative order
- [x] No external dependencies are introduced (requirement 024)

## Implementation Notes
- `implementation/tui/tui.go`:
  - `TUI.lastPromptTime` records the submission instant (zero until the
    first prompt).
  - `Prompt()` stamps `lastPromptTime` when a non-empty input is accepted.
  - `printTimeInfoInternal` renders the two segments and is called from
    `printContextSizeInternal`, so every bar draw — initial, history
    navigation, and scheduled repaints — picks the new segments up through
    the single existing renderer.
  - `formatPromptClock` / `formatPromptElapsed` own the rendering formats.
- Tests live in `implementation/tui/prompt_time_test.go`; the submission
  path is exercised by feeding `Prompt()` through a stdin pipe.

## Related Requirements
- 021 — TUI context size display (the indicator this feature sits beside)
- 048 — Schedule ping tool (schedule counter ordering on the prompt bar)
- 002 — TUI input prompt (the bar being extended)
- 019 — TUI history navigation (repaints must keep the new segments)
- 024 — Zero external dependencies
- 025 — Non-interactive one-shot mode (out of scope, unaffected)
