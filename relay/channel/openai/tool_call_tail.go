package openai

import (
	"cmp"
	"fmt"
	"maps"
	"slices"
	"strings"
	"unicode"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/relaykit/dto"

	"github.com/MoeForge/moego/ojson"
)

// An upstream that is sent its own literal back in the history repeats it at
// the end of later answers, with white space between the copies. A streamed
// run is held back up to these bounds; a longer one is released.
const (
	toolCallTailMaxCopies = 64
	toolCallTailMaxGap    = 64 // bytes of white space between or after copies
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

// replaceJSONText sets the JSON string at path in body to text, when the
// value found there is the string old. Otherwise the text cannot be
// rewritten: ok is false and body is returned as it came. The check catches
// a body whose path leads to a value other than the one decoded, such as the
// first of two duplicate keys.
func replaceJSONText(body []byte, path, old, text string) (edited []byte, ok bool) {
	current := ojson.GetBytes(body, path)
	if current.Type != ojson.String || current.String() != old {
		return body, false
	}
	edited, err := ojson.SetBytes(body, path, text)
	if err != nil {
		return body, false
	}
	return edited, true
}

// toolCallTailRun describes text made of whole copies of one literal, with
// only white space between and after them, then possibly the start of
// another copy.
type toolCallTailRun struct {
	copies  int
	widest  int  // bytes of the longest white space between or after copies
	partial bool // the text ends with the start of a copy
}

// parseToolCallTailRun reads text as a run of tail. ok is false when text is
// not one, or is empty.
func parseToolCallTailRun(text, tail string) (run toolCallTailRun, ok bool) {
	for strings.HasPrefix(text, tail) {
		run.copies++
		rest := strings.TrimLeftFunc(text[len(tail):], unicode.IsSpace)
		run.widest = max(run.widest, len(text)-len(tail)-len(rest))
		text = rest
	}
	if text == "" {
		return run, run.copies > 0
	}
	run.partial = true
	return run, strings.HasPrefix(tail, text)
}

// toolCallTailFilter applies the channel's tool_call_text_tail_strip literals
// to a streamed chat answer. While the text of a choice ends with a run of one
// literal (whole copies separated by white space, then possibly the start of
// another copy), that run is held back. A held run that ends with a whole
// copy is dropped when a tool call of the same choice follows it; anything
// else held is released, in order, before the frame that ends the hold, so
// the client gets every other byte of text. Frames the filter does not change
// are handed on as they came.
type toolCallTailFilter struct {
	tails []string
	held  map[int]string // choice index -> text held back
	last  string         // the last frame with choices, the model of a release frame
}

func newToolCallTailFilter(tails []string) *toolCallTailFilter {
	if len(tails) == 0 {
		return nil
	}
	return &toolCallTailFilter{tails: tails, held: make(map[int]string)}
}

// toolCallTailRelease is a choice of a frame the filter adds to release held
// text.
type toolCallTailRelease struct {
	Index int `json:"index"`
	Delta struct {
		Content string `json:"content"`
	} `json:"delta"`
}

// Frames returns the frames to hand on, in order, for one upstream frame.
func (f *toolCallTailFilter) Frames(data string) []string {
	var chunk dto.ChatCompletionsStreamResponse
	if err := common.UnmarshalJsonStr(data, &chunk); err != nil {
		return []string{data}
	}
	if len(chunk.Choices) == 0 {
		// A frame without choices (usage, an error, a terminal frame) closes
		// the answer. The release is built on the last frame with choices,
		// so it carries nothing of this one.
		return append(f.Release(""), data)
	}
	f.last = data

	before := maps.Clone(f.held)
	frame := data
	var releases []toolCallTailRelease
	for pos, choice := range chunk.Choices {
		held := f.held[choice.Index]
		text := choice.Delta.GetContentString()
		if held == "" && text == "" {
			continue
		}
		toolCall := len(choice.Delta.ToolCalls) > 0
		closes := toolCall || (choice.FinishReason != nil && *choice.FinishReason != "")
		if text == "" {
			if !closes {
				continue
			}
			delete(f.held, choice.Index)
			if _, whole := heldToolCallTailRun(f.tails, held); toolCall && whole {
				continue
			}
			release := toolCallTailRelease{Index: choice.Index}
			release.Delta.Content = held
			releases = append(releases, release)
			continue
		}

		combined := held + text
		hold, whole := heldToolCallTailRun(f.tails, combined)
		emit := combined[:len(combined)-len(hold)]
		if closes {
			if !toolCall || !whole {
				emit = combined
			}
			hold = ""
		}
		if hold == "" {
			delete(f.held, choice.Index)
		} else {
			f.held[choice.Index] = hold
		}
		if emit == text {
			continue
		}
		edited, err := ojson.Set(frame, fmt.Sprintf("choices.%d.delta.content", pos), emit)
		if err != nil {
			// Keep every byte: what was held goes out before this frame as it came.
			f.held = before
			return append(f.Release(data), data)
		}
		frame = edited
	}
	if len(releases) == 0 {
		return []string{frame}
	}
	return []string{f.releaseFrame(data, releases), frame}
}

// Release returns the frame that releases all text still held, built on
// model, or on the last frame with choices when model is empty. It returns
// nothing when no text is held.
func (f *toolCallTailFilter) Release(model string) []string {
	if len(f.held) == 0 {
		return nil
	}
	if model == "" {
		model = f.last
	}
	releases := make([]toolCallTailRelease, 0, len(f.held))
	for index, held := range f.held {
		release := toolCallTailRelease{Index: index}
		release.Delta.Content = held
		releases = append(releases, release)
	}
	slices.SortFunc(releases, func(a, b toolCallTailRelease) int { return cmp.Compare(a.Index, b.Index) })
	clear(f.held)
	return []string{f.releaseFrame(model, releases)}
}

// releaseFrame builds a text frame from model, a frame of the same answer:
// its choices are the releases, and it carries no usage.
func (f *toolCallTailFilter) releaseFrame(model string, releases []toolCallTailRelease) string {
	choices, _ := common.Marshal(releases)
	frame, err := ojson.SetRaw(model, "choices", string(choices))
	if err == nil {
		frame, err = ojson.Delete(frame, "usage")
	}
	if err != nil {
		return `{"object":"chat.completion.chunk","choices":` + string(choices) + `}`
	}
	return frame
}

// heldToolCallTailRun returns the end of text to hold back: its longest end
// that is a run of one of the literals within the bounds. whole reports that
// the run ends with a whole copy, possibly followed by white space. A run
// past the bounds is not held, and neither is any part of it.
func heldToolCallTailRun(tails []string, text string) (held string, whole bool) {
	for pos := range len(text) {
		over := false
		for _, tail := range tails {
			if text[pos] != tail[0] {
				continue
			}
			run, ok := parseToolCallTailRun(text[pos:], tail)
			if !ok {
				continue
			}
			if run.copies > toolCallTailMaxCopies || run.widest > toolCallTailMaxGap {
				over = true
				continue
			}
			return text[pos:], !run.partial
		}
		if over {
			return "", false
		}
	}
	return "", false
}
