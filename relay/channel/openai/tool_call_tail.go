package openai

import (
	"strings"
	"unicode"
)

// stripToolCallTextTail removes from the end of a buffered answer's text a
// run of one of the channel's literals: every copy of the longest literal the
// text ends with once its trailing white space is set aside, and the white
// space between, before and after the copies. ok is false when the text ends
// with none of the literals.
func stripToolCallTextTail(text string, tails []string) (stripped string, ok bool) {
	trimmed := strings.TrimRightFunc(text, unicode.IsSpace)
	longest := ""
	for _, tail := range tails {
		if len(tail) > len(longest) && strings.HasSuffix(trimmed, tail) {
			longest = tail
		}
	}
	if longest == "" {
		return text, false
	}
	for strings.HasSuffix(trimmed, longest) {
		trimmed = strings.TrimRightFunc(trimmed[:len(trimmed)-len(longest)], unicode.IsSpace)
	}
	return trimmed, true
}
