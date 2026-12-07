// Package tui implements the terminal user interface.
package tui

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"time"

	"golang.org/x/term"

	"github.com/coding-agent/harness/agent"
	"github.com/coding-agent/harness/colors"
	"github.com/coding-agent/harness/config"
	"github.com/coding-agent/harness/inference"
)

// TUI represents the terminal user interface.
type TUI struct {
	config                    *config.Config
	output                    []string
	history                   []string
	historyIndex              int
	maxHistory                int
	cancelled                 bool
	mu                        sync.Mutex
	streaming                 bool
	streamBuffer              strings.Builder // Normal (non-reasoning) content
	reasoningBuffer           strings.Builder // Reasoning/thinking content
	contextSize               int
	lastContentWasToolCall    bool
	maxContextSize            int
	inputLine                 string // Current input line buffer (shared with history navigation)
	currentInput              string // Stores typed input when navigating to history
	transitionedFromReasoning bool   // Whether we've transitioned from reasoning to normal content
	scheduleCount             int    // Number of scheduled messages (prompt-bar counter, req 048)
	promptActive              bool   // Whether the prompt input line is currently displayed
	// lastPromptTime records when the most recent non-empty prompt was
	// submitted. The prompt bar shows the time elapsed since then, so the
	// user can see how long the agent has been working since the last human
	// input (requirement 053). It stays zero until the first prompt is
	// submitted, and the elapsed counter is omitted until then.
	lastPromptTime time.Time
	// lastOutputNewline records whether the most recent streamed output ended on
	// a newline, so a repaint after an asynchronous run does not erase output
	// that is still mid-line (requirement 048).
	lastOutputNewline bool
	// tw renders streamed model output one character at a time (requirement
	// 049). It is the only writer for streamed text, so ordering between tokens,
	// separators and tool-call lines survives the buffering.
	tw *Typewriter
}

// NewTUI creates a new TUI instance.
func NewTUI(cfg *config.Config) *TUI {
	maxHistory := 100
	if val := os.Getenv("CODING_AGENT_MAX_HISTORY"); val != "" {
		if n, err := fmt.Sscanf(val, "%d", &maxHistory); err != nil || n == 0 {
			maxHistory = 100
		}
	}

	t := &TUI{
		config:         cfg,
		output:         make([]string, 0),
		history:        make([]string, 0),
		historyIndex:   -1,
		maxHistory:     maxHistory,
		inputLine:      "",
		currentInput:   "",
		contextSize:    0,
		maxContextSize: cfg.ContextSize,
	}

	// Streamed model output is buffered briefly and released a character at a
	// time (requirement 049). The typewriter takes t.mu itself, so its callers
	// must never hold it.
	t.tw = NewTypewriter(cfg.Typewriter, func(s string) {
		t.mu.Lock()
		defer t.mu.Unlock()
		fmt.Print(s)
	})
	t.tw.SetSegmentEndHook(func(lineEnd bool) {
		t.mu.Lock()
		defer t.mu.Unlock()
		t.lastOutputNewline = lineEnd
		// A scheduled run can print model output while the user is sitting at
		// the prompt, which would otherwise leave the input line garbled.
		// Repaint at line boundaries only, to avoid flicker while streaming
		// (requirement 048).
		if t.promptActive && lineEnd {
			t.redrawPromptLineInternal()
		}
	})

	return t
}

// ErrCancelled is returned when the user aborts the prompt with Ctrl+C.
// It is a sentinel so callers can match it with errors.Is instead of
// comparing error strings -- a reworded message would otherwise turn a clean
// exit into a reported failure.
var ErrCancelled = errors.New("cancelled")

// ErrEOF is returned when standard input ends (Ctrl+D). It wraps io.EOF so
// errors.Is(err, io.EOF) keeps working.
var ErrEOF = fmt.Errorf("%w", io.EOF)

// Prompt displays the prompt and reads user input with history navigation.
// Ctrl+C can be pressed during agent operation to cancel.
func (t *TUI) Prompt() (string, error) {
	// The prompt bar is drawn on its own line, so the previous stream must be
	// fully on screen first.
	t.tw.Flush()

	t.mu.Lock()
	t.cancelled = false
	t.mu.Unlock()

	// Display context size
	t.printContextSize()

	// Display prompt
	fmt.Print(promptGlyph())

	// Reset input buffer for new input
	t.mu.Lock()
	t.inputLine = ""
	t.promptActive = true
	t.mu.Unlock()

	// Read input with history navigation support
	input, err := t.readLineWithHistory()

	t.mu.Lock()
	t.promptActive = false
	t.mu.Unlock()

	if err != nil {
		if t.cancelled {
			return "", ErrCancelled
		}
		return "", err
	}

	input = strings.TrimSpace(input)
	if input == "" {
		return "", nil
	}

	// Remember when this prompt was submitted. The next prompt bar shows how
	// long the agent has been working since this human input (requirement
	// 053). Empty submissions do not reset the baseline: no agent work
	// follows them, so the counter keeps measuring the previous prompt.
	t.mu.Lock()
	t.lastPromptTime = time.Now()
	t.mu.Unlock()

	// Add to history
	t.addToHistory(input)

	return input, nil
}

// readLineWithHistory reads a line with arrow key and Ctrl+P/N history navigation.
// Uses raw mode to capture individual characters and escape sequences.
func (t *TUI) readLineWithHistory() (string, error) {
	fd := int(os.Stdin.Fd())

	// Save current terminal state
	oldState, err := term.GetState(fd)
	if err != nil {
		// Fallback to buffered reading if raw mode is not available
		reader := bufio.NewReader(os.Stdin)
		input, err := reader.ReadString('\n')
		if err != nil {
			return "", err
		}
		return strings.TrimRight(input, "\r\n"), nil
	}
	defer term.Restore(fd, oldState)

	// Enter raw mode
	newState, err := term.MakeRaw(fd)
	if err != nil {
		return "", err
	}
	defer term.Restore(fd, newState)

	for {
		// Read a single byte
		var buf [1]byte
		_, err := os.Stdin.Read(buf[:])
		if err != nil {
			t.mu.Lock()
			current := t.inputLine
			t.mu.Unlock()
			if errors.Is(err, io.EOF) {
				return current, ErrEOF
			}
			return current, err
		}
		b := buf[0]

		// Handle escape sequences (arrow keys start with ESC = 0x1b)
		if b == 0x1b {
			// Read next two bytes for escape sequence
			var seq [2]byte
			_, err1 := os.Stdin.Read(seq[0:1])
			if err1 == nil {
				_, err2 := os.Stdin.Read(seq[1:2])
				_ = err2
				if seq[0] == '[' {
					switch seq[1] {
					case 'A': // Up arrow
						t.handleHistoryUp()
						continue
					case 'B': // Down arrow
						t.handleHistoryDown()
						continue
					}
				}
			}
			// Not a recognized escape sequence, treat as regular characters
			t.mu.Lock()
			t.inputLine += string(b) + string(seq[0]) + string(seq[1])
			t.mu.Unlock()
			os.Stdout.Write([]byte{b, seq[0], seq[1]})
			continue
		}

		// Handle control characters
		switch b {
		case 3: // Ctrl+C
			t.mu.Lock()
			t.cancelled = true
			t.mu.Unlock()
			fmt.Printf("%s[Cancelled]%s\n", colors.GetColor("yellow"), colors.GetColor("reset"))
			return "", ErrCancelled
		case 16: // Ctrl+P - Previous history
			t.handleHistoryUp()
			continue
		case 14: // Ctrl+N - Next history
			t.handleHistoryDown()
			continue
		case 13: // Enter/Carriage Return
			fmt.Println()
			t.mu.Lock()
			current := t.inputLine
			t.mu.Unlock()
			return current, nil
		case 127, 8: // Backspace/Delete
			t.mu.Lock()
			hasInput := len(t.inputLine) > 0
			if hasInput {
				t.inputLine = t.inputLine[:len(t.inputLine)-1]
			}
			t.mu.Unlock()
			if hasInput {
				fmt.Print("\b \b")
			}
			continue
		case 4: // Ctrl+D - End of input
			if len(t.inputLine) == 0 {
				fmt.Printf("%sGoodbye!%s\n", colors.GetColor("dim"), colors.GetColor("reset"))
				return "", fmt.Errorf("EOF")
			}
			// If there's text, treat as Enter
			fmt.Println()
			t.mu.Lock()
			current := t.inputLine
			t.mu.Unlock()
			return current, nil
		default:
			// Regular printable character
			if b >= 32 && b < 127 || b >= 0x80 {
				t.mu.Lock()
				t.inputLine += string(b)
				t.mu.Unlock()
				os.Stdout.Write([]byte{b})
			}
		}
	}
}

// handleHistoryUp navigates to the previous history entry.
func (t *TUI) handleHistoryUp() {
	t.mu.Lock()
	defer t.mu.Unlock()

	if len(t.history) == 0 {
		return
	}

	// Save current typed input when first entering history mode
	if t.historyIndex == -1 {
		t.currentInput = t.inputLine
	}

	if t.historyIndex == -1 {
		t.historyIndex = 0
	} else if t.historyIndex < len(t.history)-1 {
		t.historyIndex++
	}

	// Clear entire line and set input to history entry
	t.inputLine = ""
	fmt.Print("\033[2K\r")
	t.printContextSizeInternal()
	fmt.Print(promptGlyph())
	if t.historyIndex < len(t.history) {
		t.inputLine = t.history[t.historyIndex]
		fmt.Print(t.history[t.historyIndex])
	}
}

// handleHistoryDown navigates to the next history entry.
func (t *TUI) handleHistoryDown() {
	t.mu.Lock()
	defer t.mu.Unlock()

	if len(t.history) == 0 {
		return
	}

	if t.historyIndex > 0 {
		t.historyIndex--
		fmt.Print("\033[2K\r")
		t.printContextSizeInternal()
		fmt.Print(promptGlyph())
		t.inputLine = t.history[t.historyIndex]
		fmt.Print(t.history[t.historyIndex])
	} else {
		// Exiting history mode - restore the current typed input
		fmt.Print("\033[2K\r")
		t.printContextSizeInternal()
		fmt.Print(promptGlyph())
		t.inputLine = t.currentInput
		if t.currentInput != "" {
			fmt.Print(t.currentInput)
		}
		t.historyIndex = -1
	}
}

// AddOutput adds output to be displayed.
func (t *TUI) AddOutput(message string) {
	// Anything still animating belongs to the stream and has to appear first.
	t.tw.Flush()

	t.mu.Lock()
	defer t.mu.Unlock()

	t.output = append(t.output, message)
	fmt.Println(message)
}

// AddOutputf formats and adds output.
func (t *TUI) AddOutputf(format string, args ...interface{}) {
	t.AddOutput(fmt.Sprintf(format, args...))
}

// StreamChunk outputs a chunk of streaming text immediately.
// This is the legacy method that defaults to normal content type.
func (t *TUI) StreamChunk(text string) {
	t.StreamChunkWithType(text, inference.StreamingContentTypeNormal)
}

// StreamChunkWithType outputs a chunk of streaming text with a specific content type.
//
// Model output (normal and reasoning) is handed to the typewriter, which buffers
// it briefly and releases it one character at a time (requirement 049). Single
// messages -- goal, compression and scheduled-delivery notices -- are not a
// token stream, so they are queued as a whole and written in one step; animating
// them would only make them late. Tool call parameter updates (recognised by the
// "[Tool Call] " prefix) rewrite their line in place with ANSI cursor
// positioning and are queued verbatim for the same reason. Queued rather than
// written immediately, because they must not overtake the text ahead of them.
//
// t.mu must not be held here: the typewriter's writer and hook take it
// themselves, and Flush waits for the printer goroutine.
func (t *TUI) StreamChunkWithType(text string, contentType inference.StreamingContentType) {
	switch contentType {
	case inference.StreamingContentTypeReasoning:
		t.mu.Lock()
		t.reasoningBuffer.WriteString(text)
		t.mu.Unlock()
		t.tw.Push(text, colors.GetColor("dim"))

	case inference.StreamingContentTypeGoal:
		// Goal messages are displayed in magenta to stand out
		t.mu.Lock()
		t.streamBuffer.WriteString(text)
		t.mu.Unlock()
		t.tw.PushNow(text, colors.GetColor("magenta"))

	case inference.StreamingContentTypeCompression:
		// Context compression messages are displayed in magenta to stand out
		t.mu.Lock()
		t.streamBuffer.WriteString(text)
		t.mu.Unlock()
		t.tw.PushNow(text, colors.GetColor("magenta"))

	case inference.StreamingContentTypeSchedule:
		// Scheduled message deliveries are shown in cyan so they are clearly
		// distinguishable from model output (requirement 048).
		t.mu.Lock()
		t.streamBuffer.WriteString(text)
		t.mu.Unlock()
		// A delivery can arrive while the user is typing at the prompt; the
		// segment hook repaints the prompt bar and the typed text so the input
		// line stays intact.
		t.tw.PushNow(text, colors.GetColor("cyan"))

	default:
		toolCall := strings.HasPrefix(text, "[Tool Call] ")

		t.mu.Lock()
		// Transitioning from reasoning to normal content - add separator
		separator := !t.transitionedFromReasoning && t.reasoningBuffer.Len() > 0
		if separator {
			t.transitionedFromReasoning = true
		}
		// For non-tool-call content: ensure we start on a new line if the
		// previous content was a tool call.
		newlineBefore := t.lastContentWasToolCall && !toolCall
		t.lastContentWasToolCall = toolCall
		t.streamBuffer.WriteString(text)
		t.mu.Unlock()

		if separator {
			t.tw.PushRaw("\n" + colors.GetColor("dim") + " ─── thinking complete ───" + colors.GetColor("reset") + "\n\n")
		}

		if toolCall {
			// Use ANSI cursor positioning to update the line in place:
			// \033[2K - Clear entire current line
			// \r - Return cursor to start of line
			// Then print the new full tool call with parameters
			t.tw.PushRaw("\033[2K\r" + text)
			return
		}

		if newlineBefore {
			t.tw.PushRaw("\n")
		}
		// Regular content - animate it
		t.tw.Push(text, "")
	}
}

// FlushStream blocks until all buffered streaming text has been written. It is
// used by tests and by anything that must know the stream is fully on screen.
func (t *TUI) FlushStream() {
	t.tw.Flush()
}

// StreamReasoningChunk streams reasoning/thinking content with dim color.
func (t *TUI) StreamReasoningChunk(text string) {
	t.StreamChunkWithType(text, inference.StreamingContentTypeReasoning)
}

// StreamNormalChunk streams regular content with normal color.
func (t *TUI) StreamNormalChunk(text string) {
	t.StreamChunkWithType(text, inference.StreamingContentTypeNormal)
}

// StreamScheduleChunk streams a scheduled-message delivery notice in cyan.
func (t *TUI) StreamScheduleChunk(text string) {
	t.StreamChunkWithType(text, inference.StreamingContentTypeSchedule)
}

// EndScheduledOutput finishes asynchronous output from a scheduled run: it
// closes the output line and restores the prompt bar the user was typing into.
// Model output can end without a trailing newline, which would otherwise leave
// the prompt glued to the answer (requirement 048).
func (t *TUI) EndScheduledOutput() {
	// The run is over: drain the animation before deciding whether the output
	// line still needs closing.
	t.tw.Flush()

	t.mu.Lock()
	defer t.mu.Unlock()
	if !t.promptActive {
		return
	}
	if !t.lastOutputNewline {
		fmt.Println()
	}
	t.lastOutputNewline = true
	t.redrawPromptLineInternal()
}

// StreamGoalChunk streams goal-related content with magenta color.
func (t *TUI) StreamGoalChunk(text string) {
	t.StreamChunkWithType(text, inference.StreamingContentTypeGoal)
}

// StreamEnd finalizes a streaming session.
func (t *TUI) StreamEnd() {
	// Let the animation finish: the closing newline and the history entry must
	// not overtake the last tokens still in the buffer.
	t.tw.Flush()

	t.mu.Lock()
	defer t.mu.Unlock()

	// Ensure we're on a new line
	fmt.Println()

	// Store reasoning content if present
	reasoning := t.reasoningBuffer.String()
	if reasoning != "" {
		t.output = append(t.output, "[Reasoning] "+reasoning)
	}

	// Store the normal (non-reasoning) content
	content := t.streamBuffer.String()
	if content != "" {
		t.output = append(t.output, content)
	}

	t.streamBuffer.Reset()
	t.reasoningBuffer.Reset()
	t.transitionedFromReasoning = false
	t.streaming = false
}

// StartStream begins a new streaming session.
func (t *TUI) StartStream() {
	// Nothing should still be animating from a previous session.
	t.tw.Flush()

	t.mu.Lock()
	defer t.mu.Unlock()

	t.streaming = true
	t.streamBuffer.Reset()
	t.reasoningBuffer.Reset()
	t.transitionedFromReasoning = false
}

// IsStreaming returns whether we're currently streaming.
func (t *TUI) IsStreaming() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.streaming
}

// ClearOutput clears the output display.
func (t *TUI) ClearOutput() {
	// Finish painting before erasing, otherwise the buffer lands on the cleared
	// screen.
	t.tw.Flush()

	t.mu.Lock()
	defer t.mu.Unlock()

	t.output = make([]string, 0)
	clearScreen()
}

// DisplayStats displays the runtime statistics.
func (t *TUI) DisplayStats(stats *agent.Stats) {
	// The panel is drawn directly, so anything still animating goes first.
	t.tw.Flush()

	t.mu.Lock()
	size := t.contextSize
	max := t.maxContextSize
	t.mu.Unlock()

	// A light box-drawn panel reads more cleanly than '=' rules and keeps
	// label/value columns aligned.
	border := colors.GetColor("border")
	label := colors.GetColor("cyan")
	value := colors.GetColor("bold")
	reset := colors.GetColor("reset")

	contextValue := fmt.Sprintf("%d / %d", size, max)
	if max > 0 {
		contextValue += fmt.Sprintf("  (%.1f%%)", float64(size)/float64(max)*100)
	}

	fmt.Printf("%s╭─ %sRuntime statistics%s %s%s%s╮%s\n", border, label, reset, border, "────────────────────────────────", border, reset)
	statsRow := func(name, val string) {
		fmt.Printf("%s│%s  %s%-14s%s %s%s%s\n", border, reset, label, name, reset, value, val, reset)
	}
	statsRow("input tokens", fmt.Sprintf("%d", stats.InputTokens))
	statsRow("output tokens", fmt.Sprintf("%d", stats.OutputTokens))
	statsRow("tokens/sec", fmt.Sprintf("%.1f", stats.TokensPerSecond))
	statsRow("context", contextValue)
	statsRow("tool calls", fmt.Sprintf("%d", stats.ToolCalls))
	statsRow("failed calls", fmt.Sprintf("%d", stats.FailedToolCalls))
	statsRow("iterations", fmt.Sprintf("%d", stats.Iterations))
	if stats.CompressionCount > 0 {
		statsRow("compressions", fmt.Sprintf("%d", stats.CompressionCount))
	}
	if stats.Schedules > 0 {
		statsRow("schedules", fmt.Sprintf("%d", stats.Schedules))
	}
	if !stats.StartTime.IsZero() {
		statsRow("uptime", time.Since(stats.StartTime).Round(time.Second).String())
	}
	fmt.Printf("%s╰─────────────────────────────────────────────────╯%s\n", border, reset)
}

// AddToHistory adds a prompt to the history.
func (t *TUI) addToHistory(prompt string) {
	t.mu.Lock()
	defer t.mu.Unlock()

	// Add to beginning of history (newest first)
	t.history = append([]string{prompt}, t.history...)

	// Trim if exceeds max
	if t.maxHistory > 0 && len(t.history) > t.maxHistory {
		t.history = t.history[:t.maxHistory]
	}

	t.historyIndex = -1
}

// NavigateHistory navigates through history.
func (t *TUI) NavigateHistory(direction int) string {
	t.mu.Lock()
	defer t.mu.Unlock()

	if len(t.history) == 0 {
		return ""
	}

	t.historyIndex += direction

	// Clamp index
	if t.historyIndex < 0 {
		t.historyIndex = 0
	}
	if t.historyIndex >= len(t.history) {
		t.historyIndex = len(t.history)
		return "" // Empty for "new" input
	}

	return t.history[t.historyIndex]
}

// ClearHistory clears the input history.
func (t *TUI) ClearHistory() {
	t.mu.Lock()
	defer t.mu.Unlock()

	t.history = make([]string, 0)
	t.historyIndex = -1
	fmt.Println("History cleared.")
}

// CancelOperation cancels the current operation.
func (t *TUI) CancelOperation() {
	t.mu.Lock()
	defer t.mu.Unlock()

	t.cancelled = true
}

// SetContextSize updates the current context size.
func (t *TUI) SetContextSize(size, max int) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.contextSize = size
	t.maxContextSize = max
}

// ShowContextSize displays the current context size to the user.
func (t *TUI) ShowContextSize() {
	t.tw.Flush()

	t.mu.Lock()
	defer t.mu.Unlock()
	t.printContextSizeInternal()
	fmt.Println()
}

// printContextSize prints the current context size indicator.
func (t *TUI) printContextSize() {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.printContextSizeInternal()
}

// printContextSizeInternal prints the current context size indicator.
// Caller must hold t.mu.
func (t *TUI) printContextSizeInternal() {
	size := t.contextSize
	max := t.maxContextSize

	// The time info leads the bar (requirement 053): when the turn ended,
	// how long the agent worked since the last human input, then the usage
	// indicators.
	t.printTimeInfoInternal()

	if max > 0 {
		percentage := float64(size) / float64(max) * 100
		var indicator string
		var color string

		switch {
		case percentage < 50:
			indicator = "✓"
			color = colors.GetColor("green")
		case percentage < 75:
			indicator = "⚠"
			color = colors.GetColor("yellow")
		case percentage < 90:
			indicator = "⚠⚠"
			color = colors.GetColor("yellow")
		default:
			indicator = "⚠⚠⚠"
			color = colors.GetColor("red")
		}

		fmt.Printf("%s[Context: %d / %d (%.1f%%) %s]%s ", color, size, max, percentage, indicator, colors.GetColor("reset"))
	} else {
		fmt.Printf("[Context: %d tokens] ", size)
	}

	t.printScheduleCountInternal()
}

// printTimeInfoInternal prints the prompt-bar clock and, once at least one
// prompt has been submitted, the time elapsed since that prompt started —
// i.e. how long the agent has been working since the last human input
// (requirement 053). The elapsed counter is omitted until the first prompt
// is submitted, so a fresh session is not cluttered with a meaningless zero.
// Caller must hold t.mu.
func (t *TUI) printTimeInfoInternal() {
	fmt.Printf("%s[%s]%s ", colors.GetColor("dim"), formatPromptClock(time.Now()), colors.GetColor("reset"))
	if !t.lastPromptTime.IsZero() {
		fmt.Printf("%s[+%s]%s ", colors.GetColor("cyan"), formatPromptElapsed(time.Since(t.lastPromptTime)), colors.GetColor("reset"))
	}
}

// formatPromptClock renders the prompt-bar timestamp: the local time of day
// in 24-hour HH:MM:SS form.
func formatPromptClock(t time.Time) string {
	return t.Format("15:04:05")
}

// formatPromptElapsed renders a duration for the prompt-bar elapsed counter:
// compact and fixed-width within each unit range ("45s", "2m05s", "1h05m").
// Negative durations (a clock jump backwards) clamp to zero.
func formatPromptElapsed(d time.Duration) string {
	total := int(d.Seconds())
	if total < 0 {
		total = 0
	}
	hours := total / 3600
	minutes := (total % 3600) / 60
	seconds := total % 60

	switch {
	case hours > 0:
		return fmt.Sprintf("%dh%02dm", hours, minutes)
	case minutes > 0:
		return fmt.Sprintf("%dm%02ds", minutes, seconds)
	default:
		return fmt.Sprintf("%ds", seconds)
	}
}

// printScheduleCountInternal prints the scheduled-message counter shown on the
// prompt bar. Nothing is printed when no schedules are registered.
// Caller must hold t.mu.
func (t *TUI) printScheduleCountInternal() {
	if t.scheduleCount <= 0 {
		return
	}
	fmt.Printf("%s[Schedules: %d]%s ", colors.GetColor("cyan"), t.scheduleCount, colors.GetColor("reset"))
}

// redrawPromptLineInternal repaints the prompt bar and the text typed so far, so
// asynchronous output (such as a scheduled message notice) does not leave the
// input line garbled. Caller must hold t.mu.
func (t *TUI) redrawPromptLineInternal() {
	fmt.Print("\033[2K\r")
	t.printContextSizeInternal()
	fmt.Print(promptGlyph() + t.inputLine)
}

// SetScheduleCount updates the scheduled-message counter shown on the prompt
// bar. When the user is typing at the prompt the prompt line is redrawn so the
// counter stays visible (requirement 048).
func (t *TUI) SetScheduleCount(count int) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.scheduleCount == count {
		return
	}
	t.scheduleCount = count
	if t.promptActive {
		t.redrawPromptLineInternal()
	}
}

// ScheduleCount returns the counter currently shown on the prompt bar.
func (t *TUI) ScheduleCount() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.scheduleCount
}

// printColored prints text with ANSI color.
func printColored(color, text string) {
	fmt.Printf("%s%s%s", color, text, colors.GetColor("reset"))
}

// ANSI color codes (aliases to the colors package for backwards compatibility)
const (
	ColorReset   = colors.ColorReset
	ColorRed     = colors.ColorRed
	ColorGreen   = colors.ColorGreen
	ColorYellow  = colors.ColorYellow
	ColorBlue    = colors.ColorBlue
	ColorMagenta = colors.ColorMagenta
	ColorCyan    = colors.ColorCyan
	ColorDim     = colors.ColorDim
)

// Clear screen ANSI code
const (
	ClearScreen = "\033[2J\033[H"
)

// clearScreen clears the terminal screen.
func clearScreen() {
	fmt.Print(ClearScreen)
}

// promptGlyph returns the styled prompt marker. A bold cyan "❯" gives the
// input line a clear, consistent anchor; it falls back to ASCII on the
// rare terminals that mishandle wide glyphs (set CODING_AGENT_ASCII=1).
func promptGlyph() string {
	if os.Getenv("CODING_AGENT_ASCII") != "" {
		return colors.GetColor("cyan") + "> " + colors.GetColor("reset")
	}
	return colors.GetColor("bold") + colors.GetColor("cyan") + "❯ " + colors.GetColor("reset")
}
