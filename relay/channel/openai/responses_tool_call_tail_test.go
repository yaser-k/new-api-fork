package openai

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relaykit/dto"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func responsesTailJSON(t *testing.T, s string) string {
	t.Helper()
	encoded, err := common.Marshal(s)
	require.NoError(t, err)
	return string(encoded)
}

// responsesTailStream builds an upstream Responses stream: a message item
// whose output_text part arrives in deltas, then the item that follows it
// ("function_call", "reasoning" or none), then response.completed. text is
// the part's text in the done events and the terminal output, normally the
// deltas joined.
func responsesTailStream(t *testing.T, deltas []string, text string, next string) []string {
	t.Helper()
	var events []string
	// add appends an event of type kind; fields follow its sequence number.
	add := func(kind, fields string) {
		events = append(events, `{"type":"`+kind+`","sequence_number":`+fmt.Sprint(len(events))+fields+`}`)
	}
	message := func(status, text string) string {
		return `{"id":"msg_1","type":"message","status":"` + status + `","role":"assistant","content":[{"type":"output_text","annotations":[],"logprobs":[],"text":` + responsesTailJSON(t, text) + `}]}`
	}
	const functionCall = `{"id":"fc_1","type":"function_call","status":"completed","arguments":"{\"q\":\"x\"}","call_id":"call_1","name":"lookup"}`
	const reasoning = `{"id":"rs_1","type":"reasoning","summary":[]}`
	const inProgress = `,"response":{"id":"resp_1","object":"response","created_at":1,"status":"in_progress","model":"model-a","output":[]}`
	const part = `,"item_id":"msg_1","output_index":0,"content_index":0`

	add("response.created", inProgress)
	add("response.in_progress", inProgress)
	add("response.output_item.added", `,"output_index":0,"item":{"id":"msg_1","type":"message","status":"in_progress","role":"assistant","content":[]}`)
	add("response.content_part.added", part+`,"part":{"type":"output_text","annotations":[],"logprobs":[],"text":""}`)
	for _, delta := range deltas {
		add("response.output_text.delta", part+`,"delta":`+responsesTailJSON(t, delta)+`,"logprobs":[],"obfuscation":"x7Pq"`)
	}
	add("response.output_text.done", part+`,"text":`+responsesTailJSON(t, text)+`,"logprobs":[]`)
	add("response.content_part.done", part+`,"part":{"type":"output_text","annotations":[],"logprobs":[],"text":`+responsesTailJSON(t, text)+`}`)
	add("response.output_item.done", `,"output_index":0,"item":`+message("completed", text))
	output := message("completed", text)
	switch next {
	case "function_call":
		add("response.output_item.added", `,"output_index":1,"item":{"id":"fc_1","type":"function_call","status":"in_progress","arguments":"","call_id":"call_1","name":"lookup"}`)
		add("response.function_call_arguments.delta", `,"item_id":"fc_1","output_index":1,"delta":"{\"q\":\"x\"}","obfuscation":"y8Rs"`)
		add("response.function_call_arguments.done", `,"item_id":"fc_1","output_index":1,"arguments":"{\"q\":\"x\"}"`)
		add("response.output_item.done", `,"output_index":1,"item":`+functionCall)
		output += "," + functionCall
	case "reasoning":
		add("response.output_item.added", `,"output_index":1,"item":`+reasoning)
		add("response.output_item.done", `,"output_index":1,"item":`+reasoning)
		output += "," + reasoning
	}
	add("response.completed", `,"response":{"id":"resp_1","object":"response","created_at":1,"status":"completed","model":"model-a","output":[`+output+`],"usage":{"input_tokens":10,"input_tokens_details":{"cached_tokens":0},"output_tokens":5,"output_tokens_details":{"reasoning_tokens":0},"total_tokens":15}},"service_tier":"default"`)
	return events
}

type responsesTailEventSeen struct {
	name string
	data string
}

// runResponsesTailStream relays upstream events through
// OaiResponsesStreamHandler and returns the events the client received. The
// upstream ends with [DONE] when done is set, else at EOF.
func runResponsesTailStream(t *testing.T, model string, settings dto.ChannelOtherSettings, done bool, events []string) ([]responsesTailEventSeen, *dto.Usage) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	oldTimeout := constant.StreamingTimeout
	constant.StreamingTimeout = 30
	t.Cleanup(func() { constant.StreamingTimeout = oldTimeout })

	var body strings.Builder
	for _, event := range events {
		body.WriteString("data: " + event + "\n\n")
	}
	if done {
		body.WriteString("data: [DONE]\n\n")
	}
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	info := &relaycommon.RelayInfo{
		OriginModelName: model,
		IsStream:        true,
		RelayMode:       relayconstant.RelayModeResponses,
		DisablePing:     true,
		ChannelMeta:     &relaycommon.ChannelMeta{UpstreamModelName: model, ChannelOtherSettings: settings},
	}
	resp := &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body.String())), Header: http.Header{"Content-Type": {"text/event-stream"}}}
	usage, apiErr := OaiResponsesStreamHandler(c, info, resp)
	require.Nil(t, apiErr)

	var seen []responsesTailEventSeen
	for frame := range strings.SplitSeq(recorder.Body.String(), "\n\n") {
		if frame == "" {
			continue
		}
		name, data, ok := strings.Cut(frame, "\n")
		require.True(t, ok, frame)
		seen = append(seen, responsesTailEventSeen{name: strings.TrimPrefix(name, "event: "), data: strings.TrimPrefix(data, "data: ")})
	}
	return seen, usage
}

// assertResponsesTailEvents checks that the client got exactly want, each
// under its own event name.
func assertResponsesTailEvents(t *testing.T, want []string, got []responsesTailEventSeen) {
	t.Helper()
	require.Len(t, got, len(want))
	for i := range want {
		var event dto.ResponsesStreamResponse
		require.NoError(t, common.UnmarshalJsonStr(want[i], &event))
		assert.Equal(t, event.Type, got[i].name, "event %d", i)
		assert.Equal(t, want[i], got[i].data, "event %d", i)
	}
}

// collectJSONStrings gathers every string value of a decoded JSON value.
func collectJSONStrings(v any, out *[]string) {
	switch v := v.(type) {
	case string:
		*out = append(*out, v)
	case []any:
		for _, item := range v {
			collectJSONStrings(item, out)
		}
	case map[string]any:
		for _, item := range v {
			collectJSONStrings(item, out)
		}
	}
}

func TestOaiResponsesStreamHandlerToolCallTextTailStrip(t *testing.T) {
	settings := decodeTailSettings(t, tailSettings)
	const prose = "Let me look.\n\n"

	t.Run("the measured stream: 14 events, the literal in none, sequence numbers whole", func(t *testing.T) {
		upstream := responsesTailStream(t, []string{prose, tailASCII}, prose+tailASCII, "function_call")
		require.Len(t, upstream, 14)
		_, baselineUsage := runResponsesTailStream(t, "model-a", dto.ChannelOtherSettings{}, true, upstream)

		got, usage := runResponsesTailStream(t, "model-a", settings, true, upstream)

		assertResponsesTailEvents(t, responsesTailStream(t, []string{prose, ""}, prose, "function_call"), got)
		for i, event := range got {
			var decoded map[string]any
			require.NoError(t, common.UnmarshalJsonStr(event.data, &decoded))
			assert.EqualValues(t, i, decoded["sequence_number"])
			var texts []string
			collectJSONStrings(decoded, &texts)
			for _, text := range texts {
				assert.NotContains(t, text, tailASCII, "event %d", i)
			}
		}
		for i := 9; i < 13; i++ {
			assert.Equal(t, upstream[i], got[i].data, "the function_call events as they came")
		}
		assert.Contains(t, got[13].data, `"usage":{"input_tokens":10,"input_tokens_details":{"cached_tokens":0},"output_tokens":5,"output_tokens_details":{"reasoning_tokens":0},"total_tokens":15}`)
		assert.Equal(t, baselineUsage, usage, "usage is the upstream's")
	})

	tests := []struct {
		name       string
		deltas     []string
		next       string
		done       bool
		wantDeltas []string // nil: every event as it came
		wantText   string
	}{
		{
			name:   "literal split over two deltas",
			deltas: []string{prose, tailASCII[:len("<|tool|")], tailASCII[len("<|tool|"):]}, next: "function_call", done: true,
			wantDeltas: []string{prose, "", ""}, wantText: prose,
		},
		{
			name:   "prose and literal in one delta",
			deltas: []string{prose + tailASCII}, next: "function_call", done: true,
			wantDeltas: []string{prose}, wantText: prose,
		},
		{
			name:   "two copies",
			deltas: []string{prose, tailASCII + "\n\n" + tailASCII}, next: "function_call", done: true,
			wantDeltas: []string{prose, ""}, wantText: prose,
		},
		{
			name: "five copies split across deltas, white space after the last",
			deltas: []string{
				prose + tailASCII, "\n\n" + tailASCII[:3], tailASCII[3:] + "\n \n" + tailASCII,
				"\n\n" + tailASCII + "\n\n", tailASCII + "\n",
			},
			next: "function_call", done: true,
			wantDeltas: []string{prose, "", "", "", ""}, wantText: prose,
		},
		{
			name:   "fullwidth literal split after the second fullwidth bar",
			deltas: []string{prose, tailWide[:len("<｜tool｜")], tailWide[len("<｜tool｜"):]}, next: "function_call", done: true,
			wantDeltas: []string{prose, "", ""}, wantText: prose,
		},
		{
			name:   "literal followed by more text: every event as it came",
			deltas: []string{prose, tailASCII, " and more."}, next: "function_call", done: true,
		},
		{
			name:   "message ends with the literal and no function call: as it came",
			deltas: []string{prose, tailASCII}, done: true,
		},
		{
			name:   "an item of another type follows: as it came",
			deltas: []string{prose, tailASCII}, next: "reasoning", done: true,
		},
		{
			name:   "a run past 64 copies: as it came",
			deltas: []string{prose + strings.Repeat(tailASCII+"\n\n", 64), tailASCII}, next: "function_call", done: true,
		},
		{
			name:   "the upstream ends at EOF: as it came",
			deltas: []string{prose, tailASCII}, next: "function_call",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			text := strings.Join(tt.deltas, "")
			upstream := responsesTailStream(t, tt.deltas, text, tt.next)
			if !tt.done {
				// Cut after the message item: the function call never arrives.
				upstream = upstream[:4+len(tt.deltas)+3]
			}
			want := upstream
			if tt.wantDeltas != nil {
				want = responsesTailStream(t, tt.wantDeltas, tt.wantText, tt.next)
			}
			_, baselineUsage := runResponsesTailStream(t, "model-a", dto.ChannelOtherSettings{}, tt.done, upstream)

			got, usage := runResponsesTailStream(t, "model-a", settings, tt.done, upstream)

			assertResponsesTailEvents(t, want, got)
			assert.Equal(t, baselineUsage, usage)
		})
	}

	t.Run("a model without an entry and an absent setting: bytes equal, event by event", func(t *testing.T) {
		upstream := responsesTailStream(t, []string{prose, tailASCII}, prose+tailASCII, "function_call")
		for _, run := range []struct {
			model    string
			settings dto.ChannelOtherSettings
		}{
			{model: "model-b", settings: settings},
			{model: "model-a", settings: decodeTailSettings(t, `{"allow_safety_identifier":true}`)},
		} {
			got, _ := runResponsesTailStream(t, run.model, run.settings, true, upstream)
			assertResponsesTailEvents(t, upstream, got)
		}
	})
}

func TestOaiResponsesHandlerToolCallTextTailStrip(t *testing.T) {
	gin.SetMode(gin.TestMode)
	settings := decodeTailSettings(t, tailSettings)
	const functionCall = `{"id":"fc_1","type":"function_call","status":"completed","arguments":"{\"q\":\"x\"}","call_id":"call_1","name":"lookup"}`
	body := func(textField string, withCall bool) string {
		output := `{"id":"msg_1","type":"message","status":"completed","role":"assistant","content":[{"type":"output_text","annotations":[],"logprobs":[],` + textField + `}]}`
		if withCall {
			output += "," + functionCall
		}
		return `{"id":"resp_1","object":"response","created_at":1,"status":"completed","model":"model-a","output":[` + output + `],"usage":{"input_tokens":10,"output_tokens":5,"total_tokens":15},"service_tier":"default"}`
	}
	respond := func(t *testing.T, model string, upstream string) (string, *dto.Usage) {
		t.Helper()
		recorder := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(recorder)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
		info := &relaycommon.RelayInfo{
			OriginModelName: model,
			RelayMode:       relayconstant.RelayModeResponses,
			ChannelMeta:     &relaycommon.ChannelMeta{UpstreamModelName: model, ChannelOtherSettings: settings},
		}
		resp := &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(upstream))}
		usage, apiErr := OaiResponsesHandler(c, info, resp)
		require.Nil(t, apiErr)
		assert.Equal(t, fmt.Sprint(recorder.Body.Len()), recorder.Header().Get("Content-Length"))
		return recorder.Body.String(), usage
	}

	tests := []struct {
		name      string
		model     string
		textField string
		withCall  bool
		wantField string // empty: the body as it came
	}{
		{name: "a literal after prose is removed with the white space around it", model: "model-a", textField: `"text":"Let me look.\n\n<|tool|function_calls"`, withCall: true, wantField: `"text":"Let me look."`},
		{name: "two copies are removed", model: "model-a", textField: `"text":"Let me look.\n\n<|tool|function_calls\n\n<|tool|function_calls\n"`, withCall: true, wantField: `"text":"Let me look."`},
		{name: "a fullwidth literal is removed", model: "model-a", textField: `"text":"Let me look.\n\n<｜tool｜function_calls"`, withCall: true, wantField: `"text":"Let me look."`},
		{name: "no function_call after the message: unchanged", model: "model-a", textField: `"text":"Let me look.\n\n<|tool|function_calls"`},
		{name: "a literal not at the end: unchanged", model: "model-a", textField: `"text":"<|tool|function_calls and more"`, withCall: true},
		{name: "a model without an entry: unchanged", model: "model-b", textField: `"text":"Let me look.\n\n<|tool|function_calls"`, withCall: true},
		{name: "a text that cannot be rewritten leaves the body as it came", model: "model-a", textField: `"text":"x","text":"Let me look.\n\n<|tool|function_calls"`, withCall: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			upstream := body(tt.textField, tt.withCall)
			want := upstream
			if tt.wantField != "" {
				want = body(tt.wantField, tt.withCall)
			}
			got, usage := respond(t, tt.model, upstream)
			assert.Equal(t, want, got)
			assert.Equal(t, 10, usage.PromptTokens)
			assert.Equal(t, 5, usage.CompletionTokens)
		})
	}
}
