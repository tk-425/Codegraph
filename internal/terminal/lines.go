// Package terminal formats human-readable messages, not CLI data formats.
package terminal

import (
	"fmt"
	"io"
	"strings"
)

// Lines prefixes each nonblank line with an emoji and one space. Carriage
// returns are preserved so a progress update can still replace its line.
func Lines(emoji, text string) string {
	var out strings.Builder
	for len(text) > 0 {
		end := strings.IndexAny(text, "\r\n")
		if end == -1 {
			end = len(text)
		}
		line := strings.TrimLeft(text[:end], " \t")
		if line != "" {
			out.WriteString(emoji)
			out.WriteByte(' ')
			out.WriteString(line)
		}
		if end == len(text) {
			break
		}
		out.WriteByte(text[end])
		text = text[end+1:]
	}
	return out.String()
}

// Printf formats a human message, keeping its original line endings.
func Printf(out io.Writer, emoji, format string, args ...any) (int, error) {
	return io.WriteString(out, Lines(emoji, fmt.Sprintf(format, args...)))
}
