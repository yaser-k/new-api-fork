package openai

import (
	"fmt"
	"strings"

	"github.com/QuantumNous/new-api/relaykit/dto"
)

// responsesToolCallTailMaxEvents bounds the events a Responses stream holds
// back while a tail may follow; one more writes them as they came.
const responsesToolCallTailMaxEvents = 256

// responsesTailEvent is one event of a Responses stream: its type, for the
// event line, and its data as it is written.
type responsesTailEvent struct {
	Type string
	Data string
	text string // a held event's decoded delta or text, the value a strip rewrites
}

// responsesToolCallTailStrip is a run removed from a message's text while
// streaming, to be removed from the terminal event's output as well.
type responsesToolCallTailStrip struct {
	outputIndex  int
	contentIndex int
	itemID       string
	run          string
}

// responsesToolCallTailFilter applies the channel's tool_call_text_tail_strip
// literals to a streamed Responses answer, without splitting or adding an
// event. From the first output_text delta after which the part's text ends
// with a run of one literal (whole copies with white space between and after
// them, then possibly the start of another copy), that event and every event
// after it are held back. When the part and its message item are done with a
// run that ends with a whole copy, and a function_call item is added next,
// the held events are written with the run removed from their delta and text
// fields, and the terminal event's output loses the same run. Anything else
// writes the held events as they came.
type responsesToolCallTailFilter struct {
	tails []string

	held         []responsesTailEvent
	outputIndex  int    // output_index of the part being held
	contentIndex int    // content_index of the part being held
	keep         int    // bytes of the first held delta before the run
	run          string // the end of the part's text being held
	itemDone     bool   // the message item's output_item.done is held
	itemID       string // that item's id

	strips []responsesToolCallTailStrip
}

func newResponsesToolCallTailFilter(tails []string) *responsesToolCallTailFilter {
	if len(tails) == 0 {
		return nil
	}
	return &responsesToolCallTailFilter{tails: tails}
}

// Events returns the events to write, in order, for one upstream event.
func (f *responsesToolCallTailFilter) Events(event *dto.ResponsesStreamResponse, data string) []responsesTailEvent {
	current := responsesTailEvent{Type: event.Type, Data: data}
	if len(f.held) == 0 {
		return f.open(event, current)
	}
	sameItem := event.OutputIndex != nil && *event.OutputIndex == f.outputIndex
	samePart := sameItem && event.ContentIndex != nil && *event.ContentIndex == f.contentIndex
	switch {
	case event.Type == "response.output_text.delta" && samePart:
		combined := f.run + event.Delta
		run, _ := heldToolCallTailRun(f.tails, combined)
		if len(run) == len(combined) {
			f.run = combined
			current.text = event.Delta
			return f.hold(current)
		}
		// The text no longer ends with the held run; a new one may start in
		// this delta. A run past the bounds is not held at all.
		released := f.Release()
		if run != "" && len(run) <= len(event.Delta) {
			f.begin(event, current, run)
			return released
		}
		return append(released, current)
	case event.Type == "response.output_text.done" && samePart && !f.itemDone:
		if event.Text != nil {
			current.text = *event.Text
		}
		return f.hold(current)
	case event.Type == "response.content_part.done" && samePart && !f.itemDone:
		if event.Part != nil {
			current.text = event.Part.Text
		}
		return f.hold(current)
	case strings.HasPrefix(event.Type, "response.output_text.") && samePart && !f.itemDone:
		return f.hold(current)
	case event.Type == "response.output_item.done" && sameItem && !f.itemDone && event.Item != nil && event.Item.Type == "message":
		f.itemDone = true
		f.itemID = event.Item.ID
		if f.contentIndex < len(event.Item.Content) {
			current.text = event.Item.Content[f.contentIndex].Text
		}
		return f.hold(current)
	case event.Type == "response.output_item.added" && f.itemDone && event.Item != nil && event.Item.Type == dto.BuildInCallFunctionCall:
		return append(f.strip(), current)
	}
	// Anything else ends the hold; a new one can start with this event.
	return append(f.Release(), f.open(event, current)...)
}

// Release returns the held events as they came and ends the hold.
func (f *responsesToolCallTailFilter) Release() []responsesTailEvent {
	held := f.held
	f.held, f.run, f.itemDone, f.itemID = nil, "", false, ""
	return held
}

// open handles an event while nothing is held.
func (f *responsesToolCallTailFilter) open(event *dto.ResponsesStreamResponse, current responsesTailEvent) []responsesTailEvent {
	switch event.Type {
	case "response.output_text.delta":
		if event.OutputIndex == nil || event.ContentIndex == nil {
			break
		}
		run, _ := heldToolCallTailRun(f.tails, event.Delta)
		if run == "" {
			break
		}
		f.begin(event, current, run)
		return nil
	case "response.completed", "response.done", "response.incomplete", "response.failed":
		return []responsesTailEvent{f.stripOutput(event, current)}
	}
	return []responsesTailEvent{current}
}

// begin starts a hold with a delta whose text ends with run.
func (f *responsesToolCallTailFilter) begin(event *dto.ResponsesStreamResponse, current responsesTailEvent, run string) {
	current.text = event.Delta
	f.held = []responsesTailEvent{current}
	f.outputIndex, f.contentIndex = *event.OutputIndex, *event.ContentIndex
	f.keep = len(event.Delta) - len(run)
	f.run = run
}

func (f *responsesToolCallTailFilter) hold(current responsesTailEvent) []responsesTailEvent {
	f.held = append(f.held, current)
	if len(f.held) > responsesToolCallTailMaxEvents {
		return f.Release()
	}
	return nil
}

// strip returns the held events with the run removed, or as they came when
// the run does not end with a whole copy or an event cannot be rewritten.
func (f *responsesToolCallTailFilter) strip() []responsesTailEvent {
	if _, whole := heldToolCallTailRun(f.tails, f.run); !whole {
		return f.Release()
	}
	partText := fmt.Sprintf("item.content.%d.text", f.contentIndex)
	stripped := make([]responsesTailEvent, len(f.held))
	for i, event := range f.held {
		var path string
		switch event.Type {
		case "response.output_text.delta":
			path = "delta"
		case "response.output_text.done":
			path = "text"
		case "response.content_part.done":
			path = "part.text"
		case "response.output_item.done":
			path = partText
		default:
			stripped[i] = event
			continue
		}
		// The first held delta keeps what comes before the run, later ones
		// are within the run; a text must end with the run.
		text := ""
		switch {
		case i == 0:
			text = event.text[:f.keep]
		case path == "delta":
		case strings.HasSuffix(event.text, f.run):
			text = event.text[:len(event.text)-len(f.run)]
		default:
			return f.Release()
		}
		data, ok := replaceJSONText([]byte(event.Data), path, event.text, text)
		if !ok {
			return f.Release()
		}
		stripped[i] = responsesTailEvent{Type: event.Type, Data: string(data)}
	}
	f.strips = append(f.strips, responsesToolCallTailStrip{outputIndex: f.outputIndex, contentIndex: f.contentIndex, itemID: f.itemID, run: f.run})
	f.Release()
	return stripped
}

// stripOutput removes the runs removed while streaming from the messages'
// text in a terminal event's output; every other byte stays as it came.
func (f *responsesToolCallTailFilter) stripOutput(event *dto.ResponsesStreamResponse, current responsesTailEvent) responsesTailEvent {
	if len(f.strips) == 0 || event.Response == nil {
		return current
	}
	output := event.Response.Output
	for _, strip := range f.strips {
		if strip.outputIndex >= len(output) || output[strip.outputIndex].ID != strip.itemID ||
			strip.contentIndex >= len(output[strip.outputIndex].Content) {
			continue
		}
		old := output[strip.outputIndex].Content[strip.contentIndex].Text
		if !strings.HasSuffix(old, strip.run) {
			continue
		}
		path := fmt.Sprintf("response.output.%d.content.%d.text", strip.outputIndex, strip.contentIndex)
		if data, ok := replaceJSONText([]byte(current.Data), path, old, old[:len(old)-len(strip.run)]); ok {
			current.Data = string(data)
		}
	}
	return current
}
