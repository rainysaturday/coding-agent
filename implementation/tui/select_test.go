package tui

import (
	"errors"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"
)

// cursorUpRe matches the "move cursor up N lines" escape the redraw emits;
// plain color codes must not be mistaken for it.
var cursorUpRe = regexp.MustCompile(`\x1b\[\d+A`)

// withStdin runs fn with os.Stdin replaced by a pipe pre-filled with input,
// then restores the original. The pick-list reads keys and fallback lines
// straight from os.Stdin, so this is how the non-terminal paths are exercised.
func withStdin(t *testing.T, input string, fn func()) {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe: %v", err)
	}
	if _, err := w.WriteString(input); err != nil {
		t.Fatalf("write pipe: %v", err)
	}
	w.Close()
	old := os.Stdin
	os.Stdin = r
	defer func() {
		os.Stdin = old
		r.Close()
	}()
	fn()
}

// withStdinWriter runs fn with os.Stdin replaced by the read end of a pipe
// whose write end is handed to fn, so the test controls when (and whether)
// bytes arrive and can keep the writer open.
func withStdinWriter(t *testing.T, fn func(w *os.File)) {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe: %v", err)
	}
	old := os.Stdin
	os.Stdin = r
	defer func() {
		os.Stdin = old
		r.Close()
		w.Close()
	}()
	fn(w)
}

func TestSelectFromList_EmptyItems(t *testing.T) {
	_, err := SelectFromList("pick one", nil, 0)
	if err == nil {
		t.Fatal("an empty list should be an error, not a selection")
	}
	if errors.Is(err, ErrSelectCancelled) {
		t.Error("an empty list is a programming error, not a cancellation")
	}
}

func TestSelectFromList_FallbackSelectsNumber(t *testing.T) {
	// A pipe is not a terminal, so the selector degrades to the numbered
	// prompt and reads the choice from stdin.
	withStdin(t, "2\n", func() {
		idx, err := SelectFromList("Select a model", []string{"big", "small", "tiny"}, 0)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if idx != 1 {
			t.Errorf("expected item 1 (\"small\"), got %d", idx)
		}
	})
}

func TestSelectFromList_FallbackFirstAndLast(t *testing.T) {
	for _, tc := range []struct {
		input string
		want  int
	}{
		{"1\n", 0},
		{"  3  \n", 2},
	} {
		withStdin(t, tc.input, func() {
			idx, err := SelectFromList("t", []string{"a", "b", "c"}, 0)
			if err != nil {
				t.Fatalf("input %q: unexpected error: %v", tc.input, err)
			}
			if idx != tc.want {
				t.Errorf("input %q: expected %d, got %d", tc.input, tc.want, idx)
			}
		})
	}
}

func TestSelectFromList_FallbackCancellations(t *testing.T) {
	items := []string{"a", "b"}
	for _, tc := range []struct {
		name  string
		input string
	}{
		{"empty line", "\n"},
		{"EOF without input", ""},
		{"not a number", "banana\n"},
		{"zero", "0\n"},
		{"out of range", "3\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			withStdin(t, tc.input, func() {
				idx, err := SelectFromList("t", items, 0)
				if !errors.Is(err, ErrSelectCancelled) {
					t.Errorf("expected ErrSelectCancelled, got idx=%d err=%v", idx, err)
				}
			})
		})
	}
}

func TestClampSelectIndex(t *testing.T) {
	if got := clampSelectIndex(-5, 3); got != 0 {
		t.Errorf("negative initial should clamp to 0, got %d", got)
	}
	if got := clampSelectIndex(7, 3); got != 2 {
		t.Errorf("too-large initial should clamp to the last item, got %d", got)
	}
	if got := clampSelectIndex(1, 3); got != 1 {
		t.Errorf("in-range initial should be kept, got %d", got)
	}
}

func TestSelectViewportHeight(t *testing.T) {
	tests := []struct {
		name      string
		height    int
		itemCount int
		want      int
	}{
		{"large screen, short list", 24, 3, 3},
		{"large screen, long list", 24, 100, 20}, // 24 - title - hint - slack
		{"tiny screen", 3, 10, 1},
		{"degenerate screen", 1, 10, 1},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := selectViewportHeight(tc.height, tc.itemCount); got != tc.want {
				t.Errorf("selectViewportHeight(%d, %d) = %d, want %d", tc.height, tc.itemCount, got, tc.want)
			}
		})
	}
}

func TestSelectTerminalSize_FallbackDefaults(t *testing.T) {
	// A pipe has no size; conservative defaults must be returned.
	withStdin(t, "", func() {
		w, h := selectTerminalSize(int(os.Stdin.Fd()))
		if w <= 0 || h <= 0 {
			t.Errorf("expected positive defaults, got %dx%d", w, h)
		}
	})
}

func TestDrawSelectList_FirstFrameHasNoErase(t *testing.T) {
	items := []string{"alpha", "beta", "gamma"}
	out := captureStdout(t, func() {
		lines := drawSelectList("Select a model", items, 1, 0, 10, 80, 0)
		if lines != 1+len(items)+1 {
			t.Errorf("expected %d lines drawn (title + %d items + hint), got %d", 1+len(items)+1, len(items), lines)
		}
	})
	if cursorUpRe.MatchString(out) {
		t.Errorf("the first frame must not move the cursor up, got: %q", out)
	}
	if strings.Contains(out, "\033[2K") {
		t.Errorf("the first frame has nothing to clear, got: %q", out)
	}
	for _, item := range items {
		if !strings.Contains(out, item) {
			t.Errorf("list should contain %q, got: %s", item, out)
		}
	}
	if !strings.Contains(out, "Select a model") {
		t.Errorf("list should show the title, got: %s", out)
	}
	if !strings.Contains(out, "\u276f") {
		t.Errorf("the selected row should be marked, got: %s", out)
	}
}

func TestDrawSelectList_RedrawErasesPreviousFrame(t *testing.T) {
	items := []string{"alpha", "beta"}
	captureStdout(t, func() {
		drawSelectList("t", items, 0, 0, 10, 80, 0)
	})
	// 4 lines were drawn before, so the redraw moves up 4 lines first and
	// clears every line it overwrites.
	out := captureStdout(t, func() {
		drawSelectList("t", items, 1, 0, 10, 80, 4)
	})
	if !strings.HasPrefix(out, "\033[4A") {
		t.Errorf("redraw should start by moving up over the previous frame, got: %q", out)
	}
	if strings.Count(out, "\033[2K") < 4 {
		t.Errorf("redraw should clear each of the 4 lines, got: %q", out)
	}
	// The clear must precede the line's content, never follow it: a clear
	// after the content erases the line just written, blanking the frame.
	if strings.Contains(out, "\033[2K\n") {
		t.Errorf("a clear must not follow a line's content (it would erase it), got: %q", out)
	}
}

func TestDrawSelectList_ScrollingWindow(t *testing.T) {
	items := []string{"m1", "m2", "m3", "m4", "m5"}
	out := captureStdout(t, func() {
		// Viewport of 2 starting at item 3: only m3 and m4 are visible.
		drawSelectList("t", items, 2, 2, 2, 80, 0)
	})
	if !strings.Contains(out, "m3") || !strings.Contains(out, "m4") {
		t.Errorf("visible window should contain m3 and m4, got: %s", out)
	}
	if strings.Contains(out, "m1") || strings.Contains(out, "m5") {
		t.Errorf("items outside the window must not be drawn, got: %s", out)
	}
	if !strings.Contains(out, "[3-4 of 5]") {
		t.Errorf("the hint should report the position within the full list, got: %s", out)
	}
}

// TestDrawSelectList_NeverWraps is the regression test for the garbled
// repaint: a line longer than the terminal wraps to two physical lines, and
// the cursor-up that erases the frame then lands in the wrong place. Every
// drawn line must fit the width.
func TestDrawSelectList_NeverWraps(t *testing.T) {
	const width = 40
	long := strings.Repeat("x", 200)
	items := []string{long, "short"}
	out := captureStdout(t, func() {
		drawSelectList(strings.Repeat("t", 100), items, 0, 0, 10, width, 0)
	})
	for i, line := range strings.Split(out, "\n") {
		// Strip ANSI escape sequences before measuring.
		plain := ansiRe.ReplaceAllString(line, "")
		if n := len([]rune(plain)); n > width {
			t.Errorf("line %d is %d runes, over the %d-column terminal: %q", i, n, width, plain)
		}
	}
	if !strings.Contains(ansiRe.ReplaceAllString(out, ""), "\u2026") {
		t.Error("truncated lines should be marked with an ellipsis")
	}
}

var ansiRe = regexp.MustCompile("\x1b\\[[0-9;]*[A-Za-z]")

func TestTruncateToWidth(t *testing.T) {
	tests := []struct {
		s     string
		width int
		want  string
	}{
		{"abc", 10, "abc"},
		{"abc", 3, "abc"},
		{"abcd", 3, "ab\u2026"},
		{"abc", 1, "\u2026"},
		{"abc", 0, ""},
		{"", 5, ""},
	}
	for _, tc := range tests {
		if got := truncateToWidth(tc.s, tc.width); got != tc.want {
			t.Errorf("truncateToWidth(%q, %d) = %q, want %q", tc.s, tc.width, got, tc.want)
		}
	}
}

func TestReadSelectKey(t *testing.T) {
	tests := []struct {
		name  string
		input string
		want  selectKey
	}{
		{"enter CR", "\r", selectKeyEnter},
		{"enter LF", "\n", selectKeyEnter},
		{"up arrow", "\x1b[A", selectKeyUp},
		{"down arrow", "\x1b[B", selectKeyDown},
		{"esc cancels", "\x1b", selectKeyCancel},
		{"esc with unknown sequence", "\x1b[Z", selectKeyCancel},
		{"esc with alt key", "\x1bx", selectKeyCancel},
		{"ctrl-c cancels", "\x03", selectKeyCancel},
		{"unknown key is ignored", "x", selectKeyIgnore},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			withStdin(t, tc.input, func() {
				if got := readSelectKey(); got != tc.want {
					t.Errorf("input %q: expected key %d, got %d", tc.input, tc.want, got)
				}
			})
		})
	}
}

// TestReadSelectKey_LoneEscDoesNotWait is the regression test for the dead
// Esc key: reading the ESC byte and then blocking for the rest of a sequence
// made a lone Esc appear to do nothing until the user pressed another key.
// A lone Esc must cancel immediately even though the writer stays open and
// no further byte will ever arrive.
func TestReadSelectKey_LoneEscDoesNotWait(t *testing.T) {
	done := make(chan selectKey, 1)
	withStdinWriter(t, func(w *os.File) {
		w.WriteString("\x1b") // writer stays OPEN: a blocking read would hang
		go func() {
			done <- readSelectKey()
		}()
		select {
		case got := <-done:
			if got != selectKeyCancel {
				t.Errorf("lone Esc should cancel, got key %d", got)
			}
		case <-time.After(2 * time.Second):
			t.Error("readSelectKey blocked on a lone Esc; it must cancel immediately")
		}
	})
}

// TestReadSelectKey_SplitArrowSequence checks that an arrow key whose bytes
// arrive in two bursts is still recognized: the first read returns ESC [ and
// the follow-up read supplies the final byte.
func TestReadSelectKey_SplitArrowSequence(t *testing.T) {
	done := make(chan selectKey, 1)
	withStdinWriter(t, func(w *os.File) {
		w.WriteString("\x1b[")
		go func() {
			time.Sleep(50 * time.Millisecond)
			w.WriteString("A")
		}()
		go func() {
			done <- readSelectKey()
		}()
		select {
		case got := <-done:
			if got != selectKeyUp {
				t.Errorf("split up-arrow should be recognized, got key %d", got)
			}
		case <-time.After(2 * time.Second):
			t.Error("readSelectKey never completed on a split arrow sequence")
		}
	})
}

func TestReadSelectKey_EOFCancels(t *testing.T) {
	// A closed pipe reads as EOF: the selection must be cancelled, not loop.
	withStdin(t, "", func() {
		if got := readSelectKey(); got != selectKeyCancel {
			t.Errorf("expected cancellation on EOF, got %d", got)
		}
	})
}
