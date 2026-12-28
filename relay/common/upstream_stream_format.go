package common

import "github.com/tidwall/gjson"

// UpstreamStreamFormat is the format an upstream streams its answer in. It
// is the format of the stream as it is read, whatever the client's format.
type UpstreamStreamFormat int

const (
	UpstreamStreamChatCompletions UpstreamStreamFormat = iota + 1
	UpstreamStreamMessages
	UpstreamStreamResponses
)

// messagesStreamEventTypes are the event types of a Messages stream: the
// ones the Messages stream handler has listed since it first kept an
// upstream's receipt from the client, which are the ones the format's
// reference names.
var messagesStreamEventTypes = eventTypeSet(
	"message_start",
	"content_block_start",
	"content_block_delta",
	"content_block_stop",
	"message_delta",
	"message_stop",
	"ping",
	"error",
)

// responsesStreamEventTypes are the event types of a Responses stream and of
// the frames an upstream sends on the Responses WebSocket route.
var responsesStreamEventTypes = eventTypeSet(
	// The stream events of the format's reference, as the SDK this module
	// pins declares them (openai-go, responses.ResponseStreamEventUnion).
	"error",
	"response.audio.delta",
	"response.audio.done",
	"response.audio.transcript.delta",
	"response.audio.transcript.done",
	"response.code_interpreter_call.completed",
	"response.code_interpreter_call.in_progress",
	"response.code_interpreter_call.interpreting",
	"response.code_interpreter_call_code.delta",
	"response.code_interpreter_call_code.done",
	"response.completed",
	"response.content_part.added",
	"response.content_part.done",
	"response.created",
	"response.failed",
	"response.file_search_call.completed",
	"response.file_search_call.in_progress",
	"response.file_search_call.searching",
	"response.function_call_arguments.delta",
	"response.function_call_arguments.done",
	"response.image_generation_call.completed",
	"response.image_generation_call.generating",
	"response.image_generation_call.in_progress",
	"response.image_generation_call.partial_image",
	"response.in_progress",
	"response.incomplete",
	"response.mcp_call.completed",
	"response.mcp_call.failed",
	"response.mcp_call.in_progress",
	"response.mcp_call_arguments.delta",
	"response.mcp_call_arguments.done",
	"response.mcp_list_tools.completed",
	"response.mcp_list_tools.failed",
	"response.mcp_list_tools.in_progress",
	"response.output_item.added",
	"response.output_item.done",
	"response.output_text.annotation.added",
	"response.output_text.delta",
	"response.output_text.done",
	"response.queued",
	"response.reasoning_summary.delta",
	"response.reasoning_summary.done",
	"response.reasoning_summary_part.added",
	"response.reasoning_summary_part.done",
	"response.reasoning_summary_text.delta",
	"response.reasoning_summary_text.done",
	"response.refusal.delta",
	"response.refusal.done",
	"response.web_search_call.completed",
	"response.web_search_call.in_progress",
	"response.web_search_call.searching",

	// Stream events the format's reference has gained since that SDK.
	"response.compaction.compacting",
	"response.custom_tool_call_input.delta",
	"response.custom_tool_call_input.done",
	"response.reasoning_text.delta",
	"response.reasoning_text.done",
	"response.shell_call_command.added",
	"response.shell_call_command.delta",
	"response.shell_call_command.done",
	"response.shell_call_output_content.delta",
	"response.shell_call_output_content.done",

	// Stream events the reference declared for a time and has withdrawn (its
	// Python SDK, openai-python, from 1.80.0 to 1.97.0). An upstream still
	// streams a reasoning model's text in them.
	"response.reasoning.delta",
	"response.reasoning.done",

	// Types of the release's own: the terminal and error types its handlers
	// and the WebSocket route switch on beside the reference's.
	"response.done",
	"response.error",
	"response.cancelled",
	"response.canceled",
)

func eventTypeSet(names ...string) map[string]struct{} {
	set := make(map[string]struct{}, len(names))
	for _, name := range names {
		set[name] = struct{}{}
	}
	return set
}

// ForeignStreamLine reports whether one data line, event or frame of the
// upstream's stream is foreign: the channel's upstream_cost_billing is in
// force with readers and the line does not belong to the stream's format. A
// foreign line is the upstream's own, such as a receipt. The cost readers
// read it as the upstream wrote it and nothing else does: it is not
// forwarded, converted, counted or handed to a filter. On a channel without
// the setting, and on one whose setting takes the cost from the table, no
// line is foreign.
func (info *RelayInfo) ForeignStreamLine(format UpstreamStreamFormat, data string) bool {
	if info == nil || info.ChannelMeta == nil {
		return false
	}
	billing := info.ChannelOtherSettings.ChargesUpstreamCost()
	if billing == nil || len(billing.Readers) == 0 {
		return false
	}
	return !belongsToStreamFormat(format, data, billing.ForwardEventTypes)
}

// belongsToStreamFormat is the one place that says what a stream format
// holds. A line that is no JSON object belongs to none. A Chat Completions
// line has a choices, usage or error member. A Messages or Responses event
// has a type of its format's list or one of forwarded, the types the
// channel's forward_event_types names; an object without a type that has an
// error member is the upstream's error line, which the handlers hand on.
func belongsToStreamFormat(format UpstreamStreamFormat, data string, forwarded []string) bool {
	if !gjson.Valid(data) {
		return false
	}
	line := gjson.Parse(data)
	if !line.IsObject() {
		return false
	}
	var eventTypes map[string]struct{}
	switch format {
	case UpstreamStreamChatCompletions:
		return line.Get("choices").Exists() || line.Get("usage").Exists() || line.Get("error").Exists()
	case UpstreamStreamMessages:
		eventTypes = messagesStreamEventTypes
	case UpstreamStreamResponses:
		eventTypes = responsesStreamEventTypes
	default:
		return true
	}
	eventType := line.Get("type")
	if !eventType.Exists() {
		return line.Get("error").Exists()
	}
	if eventType.Type != gjson.String {
		return false
	}
	if _, listed := eventTypes[eventType.Str]; listed {
		return true
	}
	for _, name := range forwarded {
		if name == eventType.Str {
			return true
		}
	}
	return false
}

// The keys of the count of withheld lines that are no event type: a line
// that is no JSON object, an object that names no type, and every type
// beyond the ones the count has room for.
const (
	WithheldNotAnObject = "(not an object)"
	WithheldUntyped     = "(untyped)"
	WithheldOtherTypes  = "(other)"

	maxWithheldTypes    = 16
	maxWithheldTypeName = 64
)

// CountWithheldStreamLine counts one foreign line of the current attempt for
// the administrator's log row, by its event type. Nothing else of the line
// is kept. The count holds at most maxWithheldTypes types, each name cut
// after maxWithheldTypeName characters; further types are summed under one
// key.
func (info *RelayInfo) CountWithheldStreamLine(data string) {
	key := WithheldNotAnObject
	var eventType gjson.Result
	if line := gjson.Parse(data); gjson.Valid(data) && line.IsObject() {
		key = WithheldUntyped
		eventType = line.Get("type")
	}
	if eventType.Type == gjson.String && eventType.Str != "" {
		key = eventType.Str
		characters := 0
		for end := range key {
			if characters == maxWithheldTypeName {
				key = key[:end]
				break
			}
			characters++
		}
		if _, counted := info.WithheldStreamLines[key]; !counted {
			types := len(info.WithheldStreamLines)
			for _, other := range []string{WithheldNotAnObject, WithheldUntyped, WithheldOtherTypes} {
				if _, held := info.WithheldStreamLines[other]; held {
					types--
				}
			}
			if types >= maxWithheldTypes {
				key = WithheldOtherTypes
			}
		}
	}
	if info.WithheldStreamLines == nil {
		info.WithheldStreamLines = make(map[string]int)
	}
	info.WithheldStreamLines[key]++
}
