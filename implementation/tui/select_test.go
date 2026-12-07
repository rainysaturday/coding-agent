package tui

import (
	"errors"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"
)

// cursorUpRe matches the "move cursor up N lines" escape; repaints must
// never emit it (they reposition via cursor save/restore instead), and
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

func TestSelectFromListWithIntro_FallbackShowsIntro(t *testing.T) {
	// The non-terminal fallback prints the intro line above the numbered
	// list, mirroring what the pick-list screen shows.
	withStdin(t, "2\n", func() {
		var idx int
		var err error
		out := captureStdout(t, func() {
			idx, err = SelectFromListWithIntro("the intro line", "t", []string{"a", "b"}, 0)
		})
		if err != nil || idx != 1 {
			t.Fatalf("expected selection of item 1, got idx=%d err=%v", idx, err)
		}
		if !strings.Contains(out, "the intro line") {
			t.Errorf("fallback should print the intro line, got: %s", out)
		}
	})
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

func TestTerminalSize_FallbackDefaults(t *testing.T) {
	// Neither stdin nor stdout is a terminal under `go test` (pipes), so
	// conservative defaults must be returned.
	withStdin(t, "", func() {
		w, h := TerminalSize()
		if w <= 0 || h <= 0 {
			t.Errorf("expected positive defaults, got %dx%d", w, h)
		}
	})
}

func TestClampFrame(t *testing.T) {
	tests := []struct {
		name                string
		cursor, top         int
		viewport            int
		wantCursor, wantTop int
	}{
		{"cursor above window", 1, 3, 5, 1, 1},
		{"cursor below window scrolls it", 8, 0, 5, 8, 4},
		{"cursor inside window", 3, 1, 5, 3, 1},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			c, top := clampFrame(tc.cursor, tc.top, tc.viewport)
			if c != tc.wantCursor || top != tc.wantTop {
				t.Errorf("clampFrame(%d, %d, %d) = (%d, %d), want (%d, %d)",
					tc.cursor, tc.top, tc.viewport, c, top, tc.wantCursor, tc.wantTop)
			}
		})
	}
}

func TestDrawSelectList_FirstFrameSavesCursor(t *testing.T) {
	items := []string{"alpha", "beta", "gamma"}
	out := captureStdout(t, func() {
		lines := drawSelectList("Select a model", items, 1, 0, 10, 80, 0)
		if lines != 1+len(items)+1 {
			t.Errorf("expected %d lines drawn (title + %d items + hint), got %d", 1+len(items)+1, len(items), lines)
		}
	})
	// The first frame must save the cursor position (the frame start) with
	// ESC 7 (the universal terminfo sc sequence) so later repaints can
	// return to it without counting lines.
	if !strings.HasPrefix(out, "\0337") {
		t.Errorf("the first frame should start with cursor-save ESC 7, got: %q", out[:10])
	}
	if strings.Contains(out, "\0338") {
		t.Errorf("the first frame has nothing to restore to, got: %q", out)
	}
	if cursorUpRe.MatchString(out) {
		t.Errorf("the first frame must not move the cursor up, got: %q", out)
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

func TestDrawSelectList_RedrawRestoresAndErases(t *testing.T) {
	items := []string{"alpha", "beta"}
	captureStdout(t, func() {
		drawSelectList("t", items, 0, 0, 10, 80, 0)
	})
	// A repaint returns to the saved frame start (ESC 8) and erases
	// everything below it. It must NOT count lines and move up: a wrapped
	// line would make the count wrong and every later frame would drift.
	out := captureStdout(t, func() {
		drawSelectList("t", items, 1, 0, 10, 80, 4)
	})
	if !strings.HasPrefix(out, "\0338\033[J") {
		t.Errorf("redraw should start by restoring the cursor (ESC 8) and erasing below, got: %q", out)
	}
	if cursorUpRe.MatchString(out) {
		t.Errorf("redraw must not reposition by counting lines, got: %q", out)
	}
	if strings.Contains(out, "\0337") {
		t.Errorf("redraw must not re-save the cursor (it would drift), got: %q", out)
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
		// Strip ANSI escape sequences and the CR of the explicit CRLF
		// before measuring.
		plain := strings.ReplaceAll(ansiRe.ReplaceAllString(line, ""), "\r", "")
		if n := len([]rune(plain)); n > width {
			t.Errorf("line %d is %d runes, over the %d-column terminal: %q", i, n, width, plain)
		}
	}
	if !strings.Contains(ansiRe.ReplaceAllString(out, ""), "\u2026") {
		t.Error("truncated lines should be marked with an ellipsis")
	}
}

// ansiRe strips CSI sequences and bare two-byte escapes (ESC 7 / ESC 8 and
// friends) so line widths can be measured without the control codes.
var ansiRe = regexp.MustCompile("\x1b(?:\\[[0-9;]*[A-Za-z]|[78su])")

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
		// Wide characters occupy two columns each; counting runes would
		// let these wrap on a real terminal.
		{"模型模型", 5, "模型\u2026"}, // 2+2+1 = 5 columns
		{"模型模型", 4, "模\u2026"},  // 模 fits in budget 3, 型 would not
		{"模型", 1, "\u2026"},     // no room even for the first char
		{"a模b", 4, "a模b"},       // 1+2+1 = 4: exact fit, unchanged
		{"a模b", 3, "a\u2026"},   // 模 would exceed the budget of 2
	}
	for _, tc := range tests {
		if got := truncateToWidth(tc.s, tc.width); got != tc.want {
			t.Errorf("truncateToWidth(%q, %d) = %q, want %q", tc.s, tc.width, got, tc.want)
		}
	}
}

func TestRuneWidth(t *testing.T) {
	tests := []struct {
		r    rune
		want int
	}{
		{'a', 1},
		{'\u276f', 1},     // heavy single-pointed angle: neutral width
		{'\u6a1f', 2},     // CJK ideograph
		{'\ud55c', 2},     // Hangul syllable
		{'\uff21', 2},     // fullwidth latin capital
		{'\U0001F600', 2}, // emoji
		{'\u0301', 0},     // combining acute accent
	}
	for _, tc := range tests {
		if got := runeWidth(tc.r); got != tc.want {
			t.Errorf("runeWidth(%U) = %d, want %d", tc.r, got, tc.want)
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
