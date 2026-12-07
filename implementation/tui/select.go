// Interactive pick-list for the model switcher (requirement 051).
//
// SelectFromList renders a scrolling list of choices and lets the user pick
// one with the arrow keys. On a terminal it runs in raw mode and repaints in
// place; when stdin is not a terminal (piped input, CI, tests) it degrades to
// a numbered list read as a line of text, so the caller gets the same choice
// either way.
//
// Rendering rules that keep the in-place repaint correct:
//   - every line is truncated to the terminal width, so no line wraps and one
//     logical line is always one physical line (the repaint moves the cursor
//     up a fixed number of lines);
//   - the frame is capped to the terminal height, so it never scrolls off the
//     top of the screen where the repaint could not reach it;
//   - every redrawn line is cleared (\033[2K) before being written, so no
//     fragment of the previous frame survives.

package tui

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"

	"golang.org/x/term"

	"github.com/coding-agent/harness/colors"
)

// ErrSelectCancelled is returned when the user aborts a selection (Esc,
// Ctrl+C, EOF, or an unusable entry in the numbered fallback). It is a
// sentinel so callers match with errors.Is instead of message text.
var ErrSelectCancelled = errors.New("selection cancelled")

// Defaults for terminals whose size cannot be determined.
const (
	selectDefaultWidth  = 80
	selectDefaultHeight = 24
	// selectFrameOverhead is the number of frame lines that are not list
	// rows: the title and the key hint. Further slack is left for the
	// caller's intro line, the prompt bar and general margin, so the frame
	// plus its surroundings always fit on screen and the in-place repaint
	// can never be pushed off the top.
	selectFrameOverhead = 2
	selectFrameSlack    = 2
)

// selectKey is one recognized input event of the pick-list.
type selectKey int

const (
	selectKeyIgnore selectKey = iota // unrecognized byte: keep waiting
	selectKeyEnter
	selectKeyUp
	selectKeyDown
	selectKeyCancel
)

// SelectFromList presents items as an interactive pick-list and returns the
// index of the chosen entry. initial is the pre-selected row and is clamped
// into range. The list scrolls when there are more items than fit on screen
// (GitHub Copilot lists hundreds of models).
//
// A cancelled selection returns (-1, ErrSelectCancelled); an empty item list
// is a programming error and returns an error.
func SelectFromList(title string, items []string, initial int) (int, error) {
	if len(items) == 0 {
		return -1, fmt.Errorf("no items to select from")
	}
	initial = clampSelectIndex(initial, len(items))

	fd := int(os.Stdin.Fd())
	oldState, err := term.GetState(fd)
	if err != nil {
		// Raw mode needs a real terminal; fall back to a numbered prompt.
		return selectFromListFallback(title, items, initial)
	}
	rawState, err := term.MakeRaw(fd)
	if err != nil {
		return selectFromListFallback(title, items, initial)
	}
	defer term.Restore(fd, rawState)
	defer term.Restore(fd, oldState)

	width, height := selectTerminalSize(fd)
	viewport := selectViewportHeight(height, len(items))

	cursor := initial
	top := 0
	if cursor >= viewport {
		top = cursor - viewport + 1
	}

	linesDrawn := 0
	for {
		linesDrawn = drawSelectList(title, items, cursor, top, viewport, width, linesDrawn)
		switch readSelectKey() {
		case selectKeyUp:
			if cursor > 0 {
				cursor--
				if cursor < top {
					top = cursor
				}
			}
		case selectKeyDown:
			if cursor < len(items)-1 {
				cursor++
				if cursor >= top+viewport {
					top = cursor - viewport + 1
				}
			}
		case selectKeyEnter:
			fmt.Println()
			return cursor, nil
		case selectKeyCancel:
			fmt.Println()
			return -1, ErrSelectCancelled
		default: // selectKeyIgnore: repaint and keep waiting
		}
	}
}

// clampSelectIndex keeps an initial selection inside the list.
func clampSelectIndex(initial, count int) int {
	if initial < 0 {
		return 0
	}
	if initial >= count {
		return count - 1
	}
	return initial
}

// selectTerminalSize reports the terminal size, falling back to conservative
// defaults when it cannot be determined.
func selectTerminalSize(fd int) (width, height int) {
	w, h, err := term.GetSize(fd)
	if err != nil || w <= 0 || h <= 0 {
		return selectDefaultWidth, selectDefaultHeight
	}
	return w, h
}

// selectViewportHeight is how many list rows fit on screen: the frame
// (title + rows + hint) must stay within the terminal so the in-place repaint
// can always reach its first line.
func selectViewportHeight(height, itemCount int) int {
	viewport := height - selectFrameOverhead - selectFrameSlack
	if viewport < 1 {
		viewport = 1
	}
	if viewport > itemCount {
		viewport = itemCount
	}
	return viewport
}

// drawSelectList repaints the pick-list and returns the number of lines it
// wrote. When linesDrawn is greater than zero the previous frame is erased
// first by moving the cursor up and clearing each line, so navigation does not
// scroll the terminal.
func drawSelectList(title string, items []string, cursor, top, viewport, width, linesDrawn int) int {
	if linesDrawn > 0 {
		fmt.Printf("\033[%dA", linesDrawn)
	}

	reset := colors.GetColor("reset")
	cyanBold := colors.GetColor("cyan") + colors.GetColor("bold")

	var b strings.Builder

	fmt.Fprintf(&b, "%s%s%s\n", cyanBold, truncateToWidth(title, width), reset)

	end := min(top+viewport, len(items))
	for i := top; i < end; i++ {
		if i == cursor {
			fmt.Fprintf(&b, "%s \u276f %s%s\n", cyanBold,
				truncateToWidth(items[i], width-3), reset)
		} else {
			fmt.Fprintf(&b, "   %s\n", truncateToWidth(items[i], width-3))
		}
	}

	hint := fmt.Sprintf("  [%d-%d of %d]  \u2191/\u2193 move \u00b7 Enter select \u00b7 Esc cancel",
		top+1, end, len(items))
	fmt.Fprintf(&b, "%s%s%s\n", colors.GetColor("dim"), truncateToWidth(hint, width), reset)

	out := b.String()
	if linesDrawn > 0 {
		// Clear each line *before* writing to it, so no fragment of the
		// previous frame survives and the new content is not erased again
		// by a trailing clear.
		var cleared strings.Builder
		for _, line := range strings.SplitAfter(out, "\n") {
			if line == "" {
				continue
			}
			cleared.WriteString("\033[2K")
			cleared.WriteString(line)
		}
		out = cleared.String()
	}
	fmt.Fprint(os.Stdout, out)
	return strings.Count(b.String(), "\n")
}

// TruncateToWidth shortens s to at most width runes, marking the cut with an
// ellipsis. Callers outside the package use it for lines printed next to a
// pick-list, which must never wrap.
func TruncateToWidth(s string, width int) string {
	return truncateToWidth(s, width)
}

// truncateToWidth shortens s to at most width runes, marking the cut with an
// ellipsis. Lines must never wrap: the in-place repaint counts logical lines,
// and a wrapped line would desynchronise the cursor-up.
func truncateToWidth(s string, width int) string {
	if width <= 0 {
		return ""
	}
	r := []rune(s)
	if len(r) <= width {
		return s
	}
	if width == 1 {
		return "\u2026"
	}
	return string(r[:width-1]) + "\u2026"
}

// readSelectKey reads one key event from stdin in raw mode.
//
// The whole key burst is read in one Read: terminals deliver an arrow key as
// a single 3-byte write (ESC [ A / ESC [ B), so a read that returns only one
// byte after ESC is a lone Esc -- cancel -- rather than a sequence that has
// not finished arriving. Reading the bytes one at a time instead would block
// until the next keypress, making Esc appear dead.
func readSelectKey() selectKey {
	var buf [3]byte
	n, err := os.Stdin.Read(buf[:])
	if err != nil || n == 0 {
		return selectKeyCancel
	}

	if buf[0] == 0x1b {
		if n == 1 {
			return selectKeyCancel // lone Esc: nothing else arrived with it
		}
		if buf[1] != '[' {
			return selectKeyCancel // Alt-<key> and friends cancel
		}
		final := byte('x') // unrecognized sequence final byte
		if n == 3 {
			final = buf[2]
		} else {
			// ESC [ arrived but the final byte has not: the sequence is in
			// flight, so a short blocking read is safe here.
			var last [1]byte
			if _, err := os.Stdin.Read(last[:]); err != nil {
				return selectKeyCancel
			}
			final = last[0]
		}
		switch final {
		case 'A':
			return selectKeyUp
		case 'B':
			return selectKeyDown
		}
		return selectKeyCancel
	}

	switch buf[0] {
	case 13, 10: // Enter (CR or LF)
		return selectKeyEnter
	case 3, 4: // Ctrl+C / Ctrl+D
		return selectKeyCancel
	}
	return selectKeyIgnore
}

// selectFromListFallback is the non-terminal path: print a numbered list and
// read the choice as a line of text. An empty line, EOF or an unusable entry
// cancels the selection.
func selectFromListFallback(title string, items []string, initial int) (int, error) {
	reset := colors.GetColor("reset")
	fmt.Printf("%s%s%s\n", colors.GetColor("cyan")+colors.GetColor("bold"), title, reset)
	for i, item := range items {
		marker := " "
		if i == initial {
			marker = ">"
		}
		fmt.Printf(" %s %3d. %s\n", marker, i+1, item)
	}
	fmt.Printf("%sEnter a number 1-%d (Enter cancels):%s ", colors.GetColor("dim"), len(items), reset)

	reader := bufio.NewReader(os.Stdin)
	line, err := reader.ReadString('\n')
	if err != nil && line == "" {
		return -1, ErrSelectCancelled
	}
	line = strings.TrimSpace(line)
	if line == "" {
		return -1, ErrSelectCancelled
	}
	n, convErr := strconv.Atoi(line)
	if convErr != nil || n < 1 || n > len(items) {
		return -1, ErrSelectCancelled
	}
	return n - 1, nil
}
