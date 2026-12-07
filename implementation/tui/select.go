// Interactive pick-list for the model switcher (requirement 051).
//
// SelectFromList renders a scrolling list of choices and lets the user pick
// one with the arrow keys. On a terminal it runs in raw mode and repaints in
// place; when stdin is not a terminal (piped input, CI, tests) it degrades to
// a numbered list read as a line of text, so the caller gets the same choice
// either way.
//
// Rendering rules that keep the in-place repaint correct even when the
// terminal size cannot be trusted:
//   - the pick-list runs on the terminal's ALTERNATE SCREEN: the frame is
//     drawn on a clean canvas from the first row, so it always fits (the
//     viewport math from row 0 is exact) and can never scroll, and the
//     caller's conversation output is restored untouched when the selector
//     exits;
//   - the terminal size is re-queried before every frame (stdout first: the
//     output side decides how lines wrap), so resizes are handled and a stale
//     or missing size only costs cosmetics, never alignment;
//   - the frame start is saved with the cursor-save sequence (ESC 7) before
//     the first frame; every repaint returns to it (ESC 8) and erases
//     everything below it (\033[J). ESC 7 / ESC 8 are the sequences every
//     terminfo entry exposes as sc/rc (xterm, linux console, screen, tmux),
//     so repositioning works everywhere and never depends on counting
//     output lines: a line that nevertheless wrapped (unknown width, wide
//     characters) can not desynchronise later frames;
//   - lines are truncated to the terminal's display width (East Asian wide
//     characters count as two columns), so in the normal case nothing wraps
//     in the first place;
//   - every line ends with an explicit CR+LF: raw mode disables the kernel's
//     output processing (OPOST), so a bare LF would move the cursor down
//     while keeping the column and staircase the frame one line further
//     right with every row;
//   - the frame is capped to the terminal height, so it never scrolls off
//     the top of the screen where the repaint could not reach it.

package tui

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"unicode"

	"golang.org/x/term"

	"github.com/coding-agent/harness/colors"
)

// ErrSelectCancelled is returned when the user aborts a selection (Esc,
// Ctrl+C, EOF, or an unusable entry in the numbered fallback). It is a
// sentinel so callers match with errors.Is instead of message text.
var ErrSelectCancelled = errors.New("selection cancelled")

// Defaults for terminals whose size cannot be determined. A wrong default
// only affects cosmetics: the repaint repositions via cursor save/restore,
// never via line counting.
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
// On a terminal the pick-list runs on the alternate screen, so whatever the
// caller printed before stays untouched and reappears when the selection
// ends.
//
// A cancelled selection returns (-1, ErrSelectCancelled); an empty item list
// is a programming error and returns an error.
func SelectFromList(title string, items []string, initial int) (int, error) {
	return selectFromList("", title, items, initial)
}

// SelectFromListWithIntro is SelectFromList with an informational line drawn
// above the list (for example which model is pre-selected and why). The
// intro belongs to the pick-list screen: on the alternate screen it would
// otherwise be orphaned on the caller's screen while the list is shown.
func SelectFromListWithIntro(intro, title string, items []string, initial int) (int, error) {
	return selectFromList(intro, title, items, initial)
}

func selectFromList(intro, title string, items []string, initial int) (int, error) {
	if len(items) == 0 {
		return -1, fmt.Errorf("no items to select from")
	}
	initial = clampSelectIndex(initial, len(items))

	fd := int(os.Stdin.Fd())
	oldState, err := term.GetState(fd)
	if err != nil {
		// Raw mode needs a real terminal; fall back to a numbered prompt.
		return selectFromListFallback(intro, title, items, initial)
	}
	rawState, err := term.MakeRaw(fd)
	if err != nil {
		return selectFromListFallback(intro, title, items, initial)
	}
	defer term.Restore(fd, rawState)
	defer term.Restore(fd, oldState)

	// Run on the alternate screen: a clean canvas whose first row is known,
	// so the frame always fits and the repaint never fights scrolled
	// content. Terminals that do not know the sequence simply ignore it and
	// the list runs on the current screen instead.
	fmt.Print("\033[?1049h\033[2J\033[H")
	defer fmt.Print("\033[?1049l")

	width, height := TerminalSize()
	if intro != "" {
		fmt.Printf("%s%s%s\r\n", colors.GetColor("dim"), truncateToWidth(intro, width),
			colors.GetColor("reset"))
	}
	viewport := selectViewportHeight(height, len(items))
	cursor, top := clampFrame(initial, 0, viewport)

	linesDrawn := 0
	for {
		// Re-query the size every frame: the terminal may have been
		// resized, and a stale width is exactly what makes lines wrap and
		// repaints drift.
		width, height = TerminalSize()
		viewport = selectViewportHeight(height, len(items))
		cursor, top = clampFrame(cursor, top, viewport)

		linesDrawn = drawSelectList(title, items, cursor, top, viewport, width, linesDrawn)
		switch readSelectKey() {
		case selectKeyUp:
			if cursor > 0 {
				cursor--
			}
		case selectKeyDown:
			if cursor < len(items)-1 {
				cursor++
			}
		case selectKeyEnter:
			fmt.Print("\r\n")
			return cursor, nil
		case selectKeyCancel:
			fmt.Print("\r\n")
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

// clampFrame keeps the scroll window (top) consistent with the cursor and
// the current viewport, which may have shrunk after a terminal resize.
func clampFrame(cursor, top, viewport int) (int, int) {
	if top > cursor {
		top = cursor
	}
	if cursor >= top+viewport {
		top = cursor - viewport + 1
	}
	return cursor, top
}

// TerminalSize reports the size of the terminal the UI draws on. stdout is
// queried first because the output side is what decides how printed lines
// wrap; stdin is the fallback (the two normally agree). Conservative
// defaults are returned when neither can be queried -- a wrong size then
// costs cosmetics only, because repaints reposition via cursor
// save/restore instead of counting lines.
func TerminalSize() (width, height int) {
	for _, fd := range []int{int(os.Stdout.Fd()), int(os.Stdin.Fd())} {
		if w, h, err := term.GetSize(fd); err == nil && w > 0 && h > 0 {
			return w, h
		}
	}
	return selectDefaultWidth, selectDefaultHeight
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

// drawSelectList paints the pick-list frame and returns the number of lines
// it wrote. On the first call it saves the cursor position (the frame start)
// with ESC 7; on every later call it returns to that position with ESC 8 and
// erases everything below it with \033[J before repainting. ESC 7 / ESC 8
// are the universal terminfo sc/rc sequences. Because the repaint never
// counts output lines to move the cursor, a wrapped line can not
// desynchronise subsequent frames: stale fragments (including wrap
// leftovers) are always erased.
//
// Line endings are explicit CR+LF: the selector runs in raw mode, where the
// kernel no longer translates LF to CR+LF, and a bare LF would keep the
// cursor's column and staircase the frame.
func drawSelectList(title string, items []string, cursor, top, viewport, width, linesDrawn int) int {
	reset := colors.GetColor("reset")
	cyanBold := colors.GetColor("cyan") + colors.GetColor("bold")

	var b strings.Builder

	fmt.Fprintf(&b, "%s%s%s\r\n", cyanBold, truncateToWidth(title, width), reset)

	end := min(top+viewport, len(items))
	for i := top; i < end; i++ {
		if i == cursor {
			fmt.Fprintf(&b, "%s \u276f %s%s\r\n", cyanBold,
				truncateToWidth(items[i], width-3), reset)
		} else {
			fmt.Fprintf(&b, "   %s\r\n", truncateToWidth(items[i], width-3))
		}
	}

	hint := fmt.Sprintf("  [%d-%d of %d]  \u2191/\u2193 move \u00b7 Enter select \u00b7 Esc cancel",
		top+1, end, len(items))
	fmt.Fprintf(&b, "%s%s%s\r\n", colors.GetColor("dim"), truncateToWidth(hint, width), reset)

	var out strings.Builder
	if linesDrawn > 0 {
		out.WriteString("\0338\033[J") // back to frame start, erase below
	} else {
		out.WriteString("\0337") // remember frame start for repaints
	}
	out.WriteString(b.String())
	fmt.Fprint(os.Stdout, out.String())
	return strings.Count(b.String(), "\n")
}

// TruncateToWidth shortens s to at most width terminal columns, marking the
// cut with an ellipsis. Callers outside the package use it for lines printed
// next to a pick-list, which should not wrap.
func TruncateToWidth(s string, width int) string {
	return truncateToWidth(s, width)
}

// truncateToWidth shortens s so that it occupies at most width terminal
// columns, marking the cut with an ellipsis. The budget is measured in
// display columns, not runes: East Asian wide characters and emoji occupy
// two columns, and counting runes would let a "truncated" line wrap anyway.
func truncateToWidth(s string, width int) string {
	if width <= 0 {
		return ""
	}
	if displayWidth(s) <= width {
		return s
	}
	// Leave room for the ellipsis (one column).
	budget := width - 1
	used := 0
	for i, r := range s {
		rw := runeWidth(r)
		if used+rw > budget {
			return s[:i] + "\u2026"
		}
		used += rw
	}
	return s + "\u2026"
}

// displayWidth is the total terminal-column width of s.
func displayWidth(s string) int {
	width := 0
	for _, r := range s {
		width += runeWidth(r)
	}
	return width
}

// runeWidth reports how many terminal columns r occupies. The ranges are the
// standard wcwidth approximation: zero for control and combining characters,
// two for East Asian Wide/Fullwidth characters and emoji, one otherwise.
func runeWidth(r rune) int {
	if r == 0 || r < 32 {
		return 0
	}
	if unicode.In(r, unicode.Mn, unicode.Me, unicode.Cf) {
		return 0 // combining marks and format characters
	}
	switch {
	case (r >= 0x1100 && r <= 0x115F) || // Hangul Jamo
		(r >= 0x2E80 && r <= 0x303E) || // CJK Radicals ... CJK Symbols
		(r >= 0x3041 && r <= 0x33FF) ||
		(r >= 0x3400 && r <= 0x4DBF) ||
		(r >= 0x4E00 && r <= 0x9FFF) || // CJK Unified Ideographs
		(r >= 0xA000 && r <= 0xA4CF) ||
		(r >= 0xAC00 && r <= 0xD7A3) || // Hangul Syllables
		(r >= 0xF900 && r <= 0xFAFF) || // CJK Compatibility Ideographs
		(r >= 0xFE30 && r <= 0xFE4F) || // CJK Compatibility Forms
		(r >= 0xFF00 && r <= 0xFF60) || // Fullwidth Forms
		(r >= 0xFFE0 && r <= 0xFFE6) ||
		(r >= 0x1F300 && r <= 0x1F64F) || // Emoji
		(r >= 0x1F900 && r <= 0x1F9FF) ||
		(r >= 0x20000 && r <= 0x2FFFD):
		return 2
	}
	return 1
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
func selectFromListFallback(intro, title string, items []string, initial int) (int, error) {
	reset := colors.GetColor("reset")
	if intro != "" {
		fmt.Printf("%s%s%s\n", colors.GetColor("dim"), intro, reset)
	}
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
