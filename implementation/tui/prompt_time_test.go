package tui

import (
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/coding-agent/harness/config"
)

// clockPattern matches the prompt-bar timestamp segment, e.g. [09:05:03].
var clockPattern = regexp.MustCompile(`\[\d{2}:\d{2}:\d{2}\]`)

func TestFormatPromptElapsed(t *testing.T) {
	tests := []struct {
		d    time.Duration
		want string
	}{
		{0, "0s"},
		{45 * time.Second, "45s"},
		{59 * time.Second, "59s"},
		{60 * time.Second, "1m00s"},
		{125 * time.Second, "2m05s"},
		{59*time.Minute + 59*time.Second, "59m59s"},
		{time.Hour, "1h00m"},
		{90 * time.Minute, "1h30m"},
		{25 * time.Hour, "25h00m"},
		// A clock jumping backwards must not render a negative counter.
		{-5 * time.Second, "0s"},
	}
	for _, tt := range tests {
		if got := formatPromptElapsed(tt.d); got != tt.want {
			t.Errorf("formatPromptElapsed(%v) = %q, want %q", tt.d, got, tt.want)
		}
	}
}

func TestFormatPromptClock(t *testing.T) {
	ts := time.Date(2025, 11, 14, 9, 5, 3, 0, time.UTC)
	if got := formatPromptClock(ts); got != "09:05:03" {
		t.Errorf("formatPromptClock() = %q, want %q", got, "09:05:03")
	}
}

// The prompt bar carries a clock so the user can see when a turn ended, and
// it leads the bar ahead of the context indicator.
func TestPromptBarShowsTimestamp(t *testing.T) {
	tui := NewTUI(config.DefaultConfig())
	tui.SetContextSize(100, 1000)

	out := captureStdout(t, func() {
		tui.printContextSize()
	})

	match := clockPattern.FindString(out)
	if match == "" {
		t.Fatalf("prompt bar is missing the timestamp: %q", out)
	}
	if !strings.Contains(out, "[Context:") {
		t.Errorf("prompt bar lost the context indicator: %q", out)
	}
	if strings.Index(out, match) > strings.Index(out, "[Context:") {
		t.Error("the timestamp should precede the context indicator")
	}
}

// A fresh session has no prior prompt, so no elapsed counter is shown.
func TestPromptBarOmitsElapsedWithoutPriorPrompt(t *testing.T) {
	tui := NewTUI(config.DefaultConfig())
	tui.SetContextSize(100, 1000)

	out := captureStdout(t, func() {
		tui.printContextSize()
	})
	if strings.Contains(out, "[+") {
		t.Errorf("a fresh TUI has no prior prompt, so no elapsed counter should show: %q", out)
	}
}

// Once a prompt has been submitted the bar reports how long ago it was, so
// the user can read off how long the agent worked since their last input.
func TestPromptBarShowsElapsedSinceLastPrompt(t *testing.T) {
	tui := NewTUI(config.DefaultConfig())
	tui.SetContextSize(100, 1000)
	tui.mu.Lock()
	tui.lastPromptTime = time.Now().Add(-125 * time.Second)
	tui.mu.Unlock()

	out := captureStdout(t, func() {
		tui.printContextSize()
	})
	// The exact second may tick during the capture, so accept any 2mXXs.
	if !regexp.MustCompile(`\[\+2m\d{2}s\]`).MatchString(out) {
		t.Errorf("prompt bar is missing the elapsed counter: %q", out)
	}
	if strings.Index(out, "[+") > strings.Index(out, "[Context:") {
		t.Error("the elapsed counter should precede the context indicator")
	}
}

// feedStdin points os.Stdin at a pipe pre-filled with s for the duration of
// fn, restoring the original stdin afterwards.
func feedStdin(t *testing.T, s string, fn func()) {
	t.Helper()

	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("pipe: %v", err)
	}
	saved := os.Stdin
	os.Stdin = r
	if _, err := w.WriteString(s); err != nil {
		t.Fatalf("write: %v", err)
	}
	w.Close()

	defer func() {
		os.Stdin = saved
		r.Close()
	}()

	fn()
}

// Submitting a prompt records the submission time, which the next prompt bar
// uses as the baseline for the elapsed counter.
func TestPromptRecordsSubmissionTime(t *testing.T) {
	tui := NewTUI(config.DefaultConfig())

	before := time.Now()
	var input string
	var promptErr error
	feedStdin(t, "fix the tests\n", func() {
		captureStdout(t, func() {
			input, promptErr = tui.Prompt()
		})
	})
	after := time.Now()

	if promptErr != nil {
		t.Fatalf("Prompt() returned an error: %v", promptErr)
	}
	if input != "fix the tests" {
		t.Errorf("Prompt() = %q, want %q", input, "fix the tests")
	}

	tui.mu.Lock()
	stamped := tui.lastPromptTime
	tui.mu.Unlock()
	if stamped.IsZero() {
		t.Fatal("submitting a prompt should record the submission time")
	}
	if stamped.Before(before) || stamped.After(after) {
		t.Errorf("recorded time %v is outside the prompt window [%v, %v]", stamped, before, after)
	}
}

// An empty submission triggers no agent work, so it must not reset the
// elapsed baseline.
func TestPromptEmptyInputDoesNotStamp(t *testing.T) {
	tui := NewTUI(config.DefaultConfig())

	baseline := time.Now().Add(-10 * time.Minute)
	tui.mu.Lock()
	tui.lastPromptTime = baseline
	tui.mu.Unlock()

	var input string
	var promptErr error
	feedStdin(t, "\n", func() {
		captureStdout(t, func() {
			input, promptErr = tui.Prompt()
		})
	})

	if promptErr != nil {
		t.Fatalf("Prompt() returned an error: %v", promptErr)
	}
	if input != "" {
		t.Errorf("Prompt() = %q, want empty input", input)
	}
	tui.mu.Lock()
	stamped := tui.lastPromptTime
	tui.mu.Unlock()
	if !stamped.Equal(baseline) {
		t.Errorf("empty submission moved the baseline from %v to %v", baseline, stamped)
	}
}

// Prompt-line repaints (history navigation, scheduled notices) go through
// the same bar renderer, so the clock and elapsed counter survive them with
// a fresh reading.
func TestRepaintKeepsTimeInfo(t *testing.T) {
	tui := NewTUI(config.DefaultConfig())
	tui.SetContextSize(100, 1000)
	tui.SetScheduleCount(1)
	tui.mu.Lock()
	tui.promptActive = true
	tui.inputLine = "ping"
	tui.lastPromptTime = time.Now().Add(-90 * time.Second)
	tui.mu.Unlock()

	out := captureStdout(t, func() {
		tui.SetScheduleCount(2)
	})
	if !clockPattern.MatchString(out) {
		t.Errorf("repainted prompt bar lost the timestamp: %q", out)
	}
	if !strings.Contains(out, "[+1m") {
		t.Errorf("repainted prompt bar lost the elapsed counter: %q", out)
	}
	if !strings.Contains(out, promptGlyph()+"ping") {
		t.Errorf("the typed input should survive the redraw, got %q", out)
	}
}
