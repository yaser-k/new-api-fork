package openai

import (
	"cmp"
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
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/setting/operation_setting"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

// Members of its own that an upstream adds to an answer. ownKept is one no
// test lists for removal; its spacing and number spelling must reach the
// client as they came.
const (
	ownBilling  = `"billing":{"status":"settled","billed_cost_usd":"0.000157","currency":"USD","effective_discount_percent":15.590}`
	ownVendorID = `"vendor_request_id":"11111111-1111-4111-8111-111111111111"`
	ownKept     = `"upstream_latency_ms" : 12.50`
)

// dropFieldsResponsesStream is responsesTailStream with ownKept in the
// terminal event's response. upstream also holds ownBilling among that
// response's members and ownVendorID after them; plain is the same stream
// without the two. The response of a terminal event is a buffered answer's
// body as well.
func dropFieldsResponsesStream(t *testing.T, deltas []string, text string, next string) (upstream []string, plain []string) {
	t.Helper()
	plain = responsesTailStream(t, deltas, text, next)
	last := len(plain) - 1
	plain[last] = strings.Replace(plain[last], `"created_at":1,"status":"completed"`, `"created_at":1, `+ownKept+`,"status":"completed"`, 1)
	require.Contains(t, plain[last], ownKept)

	upstream = append([]string{}, plain...)
	upstream[last] = strings.Replace(upstream[last], `"status":"completed","model"`, `"status":"completed",`+ownBilling+`,"model"`, 1)
	upstream[last] = strings.Replace(upstream[last], `"total_tokens":15}}`, `"total_tokens":15},`+ownVendorID+`}`, 1)
	require.Contains(t, upstream[last], ownBilling)
	require.Contains(t, upstream[last], ownVendorID)
	return upstream, plain
}

// dropFieldsChatBody is a buffered Chat Completions answer whose message
// holds content (JSON text) and, with toolCalls, a tool call. own adds
// ownBilling among its members and ownVendorID after them.
func dropFieldsChatBody(content string, toolCalls bool, own bool) string {
	message, billing, vendorID := `{"role":"assistant","content":`+content, "", ""
	if toolCalls {
		message += `,"tool_calls":[{"id":"call_1","type":"function","function":{"name":"lookup","arguments":"{\"q\":\"x\"}"}}]`
	}
	if own {
		billing, vendorID = ownBilling+",", ","+ownVendorID
	}
	return `{"id":"chatcmpl-b","object":"chat.completion","created":1,"model":"model-a",` + billing + `"choices":[{"index":0,"message":` + message + `},"logprobs":null,"finish_reason":"stop"}],` +
		`"usage":{"prompt_tokens":10,"completion_tokens":5,"total_tokens":15}, ` + ownKept + vendorID + `}`
}

// dropFieldsChatUsageChunk is a Chat Completions stream's usage chunk; own
// adds ownBilling to it.
func dropFieldsChatUsageChunk(own bool) string {
	if !own {
		return tailUsageChunk
	}
	return strings.Replace(tailUsageChunk, `"choices":[]`, ownBilling+`,"choices":[]`, 1)
}

// responsesClientSSE is what a Responses client is sent for events: each
// under its own event name, in order, once.
func responsesClientSSE(events []string) string {
	var body strings.Builder
	for _, event := range events {
		body.WriteString("event: " + gjson.Get(event, "type").Str + "\ndata: " + event + "\n\n")
	}
	return body.String()
}

// dropFieldsInfo is the state of a request for model-a whose client asked in
// format, on a channel with settings.
func dropFieldsInfo(format types.RelayFormat, mode int, stream bool, settings dto.ChannelOtherSettings) *relaycommon.RelayInfo {
	return &relaycommon.RelayInfo{
		OriginModelName: "model-a", IsStream: stream, RelayFormat: format, RelayMode: mode,
		ShouldIncludeUsage: true, DisablePing: true,
		ClaudeConvertInfo: &relaycommon.ClaudeConvertInfo{LastMessagesType: relaycommon.LastMessageTypeNone},
		ChannelMeta:       &relaycommon.ChannelMeta{UpstreamModelName: "model-a", ChannelOtherSettings: settings},
	}
}

// dropFieldsRead is what the gateway read from an answer it relayed.
type dropFieldsRead struct {
	usage   dto.Usage
	tools   map[string]int
	outcome relaycommon.StreamOutcome
}

// relayAnswer relays one upstream answer through handle, as the relay does,
// and returns the client's bytes and what the gateway read. The function
// named lookup is priced, so its calls count.
func relayAnswer(t *testing.T, info *relaycommon.RelayInfo, upstream string,
	handle func(*gin.Context, *relaycommon.RelayInfo, *http.Response) (*dto.Usage, *types.NewAPIError)) (string, dropFieldsRead) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	oldTimeout := constant.StreamingTimeout
	constant.StreamingTimeout = 30
	operation_setting.SetToolPriceForTest("lookup", 5.0)
	t.Cleanup(func() {
		constant.StreamingTimeout = oldTimeout
		operation_setting.DeleteToolPriceForTest("lookup")
	})

	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	c.Set(common.RequestIdKey, "drop-fields-test")
	resp := &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(upstream))}
	if strings.HasPrefix(upstream, "data: ") {
		resp.Header.Set("Content-Type", "text/event-stream")
	}
	usage, apiErr := handle(c, info, resp)
	require.Nil(t, apiErr)
	require.NotNil(t, usage)
	if length := recorder.Header().Get("Content-Length"); length != "" {
		assert.Equal(t, fmt.Sprint(recorder.Body.Len()), length)
	}

	read := dropFieldsRead{usage: *usage, tools: map[string]int{}, outcome: info.StreamStatus.OutcomeSnapshot()}
	if info.ResponsesUsageInfo != nil {
		for name, tool := range info.ResponsesUsageInfo.BuiltInTools {
			read.tools[name] = tool.CallCount
		}
	}
	return recorder.Body.String(), read
}

// relayThroughAdaptor relays an answer as the adaptor dispatches it: by the
// request's mode and by whether it is a stream.
func relayThroughAdaptor(t *testing.T, info *relaycommon.RelayInfo, upstream string) (string, dropFieldsRead) {
	t.Helper()
	return relayAnswer(t, info, upstream, func(c *gin.Context, info *relaycommon.RelayInfo, resp *http.Response) (*dto.Usage, *types.NewAPIError) {
		usage, apiErr := (&Adaptor{}).DoResponse(c, resp, info)
		if apiErr != nil {
			return nil, apiErr
		}
		return usage.(*dto.Usage), nil
	})
}

const dropFieldsCompaction = `{"id":"cmp_1","object":"response.compaction","created_at":1,` + ownBilling + `,"output":[{"type":"compaction","encrypted_content":"abc"}],` +
	`"usage":{"input_tokens":10,"output_tokens":5,"total_tokens":15}, ` + ownKept + `,` + ownVendorID + `}`

// A channel that lists nothing sends the upstream's bytes: the buffered body
// and every stream event or chunk, the members the gateway does not know
// included.
func TestAnswerWithoutResponseDropFieldsIsSentAsItCame(t *testing.T) {
	events, _ := dropFieldsResponsesStream(t, []string{"Let me ", "look."}, "Let me look.", "function_call")
	chunks := []string{tailRoleChunk, tailTextChunk(t, "hello there"), tailFinishStop, dropFieldsChatUsageChunk(true)}
	for _, tt := range []struct {
		name     string
		format   types.RelayFormat
		mode     int
		upstream string
		want     string // empty: the upstream's body
	}{
		{name: "a buffered Responses answer", format: types.RelayFormatOpenAIResponses, mode: relayconstant.RelayModeResponses,
			upstream: gjson.Get(events[len(events)-1], "response").Raw},
		{name: "a Responses stream", format: types.RelayFormatOpenAIResponses, mode: relayconstant.RelayModeResponses,
			upstream: sseBody(true, events...), want: responsesClientSSE(events)},
		{name: "a compaction answer", format: types.RelayFormatOpenAIResponses, mode: relayconstant.RelayModeResponsesCompact,
			upstream: dropFieldsCompaction},
		{name: "a buffered Chat Completions answer", format: types.RelayFormatOpenAI, mode: relayconstant.RelayModeChatCompletions,
			upstream: dropFieldsChatBody(`"hello there"`, false, true)},
		{name: "a Chat Completions stream", format: types.RelayFormatOpenAI, mode: relayconstant.RelayModeChatCompletions,
			upstream: sseBody(true, chunks...)},
	} {
		t.Run(tt.name, func(t *testing.T) {
			stream := strings.HasPrefix(tt.upstream, "data: ")
			for _, settings := range []dto.ChannelOtherSettings{{}, {ResponseDropFields: []string{}}} {
				client, _ := relayThroughAdaptor(t, dropFieldsInfo(tt.format, tt.mode, stream, settings), tt.upstream)
				assert.Equal(t, cmp.Or(tt.want, tt.upstream), client)
			}
		})
	}
}

// response_drop_fields on a Responses-format answer forwarded as it came: a
// listed path is removed from the buffered body, from every stream event
// that holds it and from the compaction answer, and from nothing else. What
// the gateway reads, it reads from the upstream's bytes.
func TestResponsesDropFields(t *testing.T) {
	upstream, plain := dropFieldsResponsesStream(t, []string{"Let me ", "look."}, "Let me look.", "function_call")
	last := len(upstream) - 1
	body, plainBody := gjson.Get(upstream[last], "response").Raw, gjson.Get(plain[last], "response").Raw
	relay := func(t *testing.T, mode int, answer string, settings dto.ChannelOtherSettings) (string, dropFieldsRead) {
		t.Helper()
		return relayThroughAdaptor(t, dropFieldsInfo(types.RelayFormatOpenAIResponses, mode, strings.HasPrefix(answer, "data: "), settings), answer)
	}
	drop := func(paths ...string) dto.ChannelOtherSettings {
		return dto.ChannelOtherSettings{ResponseDropFields: paths}
	}
	withoutObfuscation := strings.NewReplacer(`,"obfuscation":"x7Pq"`, "", `,"obfuscation":"y8Rs"`, "")

	_, bufferedRead := relay(t, relayconstant.RelayModeResponses, body, drop())
	require.Equal(t, 10, bufferedRead.usage.PromptTokens)
	require.Equal(t, 5, bufferedRead.usage.CompletionTokens)
	require.Equal(t, 1, bufferedRead.tools["lookup"])

	t.Run("a buffered answer", func(t *testing.T) {
		for _, tt := range []struct {
			name string
			drop []string
			want string // empty: only what the gateway read is checked
		}{
			{name: "two top-level members are removed and nothing else", drop: []string{"billing", "vendor_request_id"}, want: plainBody},
			{name: "a blank path and a path the body does not hold change nothing", drop: []string{"", "  ", "absent", "usage.absent", "response.billing"}, want: body},
			{name: "a nested path keeps the rest of its object", drop: []string{"billing.billed_cost_usd", " usage.output_tokens_details "},
				want: strings.NewReplacer(`"billed_cost_usd":"0.000157",`, "", `,"output_tokens_details":{"reasoning_tokens":0}`, "").Replace(body)},
			{name: "a path that cannot be removed leaves the body as it was", drop: []string{"bill*", "output.#.id"}, want: body},
			{name: "members the gateway reads are read before they are removed", drop: []string{"usage", "model", "output", "status"}},
		} {
			t.Run(tt.name, func(t *testing.T) {
				client, read := relay(t, relayconstant.RelayModeResponses, body, drop(tt.drop...))
				if tt.want != "" {
					assert.Equal(t, tt.want, client)
				}
				for _, path := range tt.drop {
					if tt.want == "" {
						assert.False(t, gjson.Get(client, path).Exists(), path)
					}
				}
				assert.Equal(t, bufferedRead, read)
			})
		}
	})

	_, streamRead := relay(t, relayconstant.RelayModeResponses, sseBody(true, upstream...), drop())
	require.Equal(t, 10, streamRead.usage.PromptTokens)
	require.Equal(t, 5, streamRead.usage.CompletionTokens)
	require.Equal(t, 1, streamRead.tools["lookup"])
	require.Equal(t, relaycommon.ResponseOutcomeCompleted, streamRead.outcome.Response)

	t.Run("a stream", func(t *testing.T) {
		everyEvent := func(edit func(string) string) []string {
			edited := make([]string, len(upstream))
			for i, event := range upstream {
				edited[i] = edit(event)
			}
			return edited
		}
		for _, tt := range []struct {
			name string
			drop []string
			want []string // nil: only what the gateway read is checked
		}{
			{name: "the terminal event loses two members of its response and nothing else", drop: []string{"response.billing", "response.vendor_request_id"}, want: plain},
			{name: "a blank path and paths no event holds change nothing", drop: []string{"", "  ", "billing", "vendor_request_id", "response.absent"}, want: upstream},
			{name: "a path is removed from every event that holds it, whatever its type", drop: []string{"obfuscation"}, want: everyEvent(withoutObfuscation.Replace)},
			{name: "a path that cannot be removed leaves the event as it was", drop: []string{"response.bill*"}, want: upstream},
			{name: "members the gateway reads are read before they are removed", drop: []string{"response.usage", "response.output", "response.status", "response.model", "item", "delta"}},
		} {
			t.Run(tt.name, func(t *testing.T) {
				client, read := relay(t, relayconstant.RelayModeResponses, sseBody(true, upstream...), drop(tt.drop...))
				if tt.want != nil {
					// The client's bytes: every event under its name, in the
					// upstream's order, the terminal event once.
					assert.Equal(t, responsesClientSSE(tt.want), client)
				} else {
					for _, data := range extractDataLines(client) {
						for _, path := range tt.drop {
							assert.False(t, gjson.Get(data, path).Exists(), "%s in %s", path, data)
						}
					}
				}
				assert.Equal(t, 1, strings.Count(client, "event: response.completed\n"))
				assert.Equal(t, len(upstream), strings.Count(client, "event: "))
				assert.Equal(t, streamRead, read)
			})
		}
	})

	t.Run("a compaction answer", func(t *testing.T) {
		_, baseline := relay(t, relayconstant.RelayModeResponsesCompact, dropFieldsCompaction, drop())
		require.Equal(t, 10, baseline.usage.PromptTokens)

		client, read := relay(t, relayconstant.RelayModeResponsesCompact, dropFieldsCompaction, drop("billing", "vendor_request_id"))
		assert.Equal(t, strings.NewReplacer(ownBilling+",", "", ","+ownVendorID, "").Replace(dropFieldsCompaction), client)
		assert.Equal(t, baseline, read)

		client, read = relay(t, relayconstant.RelayModeResponsesCompact, dropFieldsCompaction, drop("absent", "usage"))
		assert.False(t, gjson.Get(client, "usage").Exists())
		assert.Contains(t, client, ownBilling)
		assert.Equal(t, baseline, read, "usage is read from the upstream's body")
	})

	t.Run("with the tool call tail strip on the same channel both act", func(t *testing.T) {
		tailed, tailedPlain := dropFieldsResponsesStream(t, []string{"Let me look.", "\n\n" + tailASCII}, "Let me look.\n\n"+tailASCII, "function_call")
		tailedBody, tailedPlainBody := gjson.Get(tailed[last], "response").Raw, gjson.Get(tailedPlain[last], "response").Raw
		tailOnly := decodeTailSettings(t, tailSettings)
		both := decodeTailSettings(t, tailSettings)
		both.ResponseDropFields = []string{"billing", "vendor_request_id", "response.billing", "response.vendor_request_id"}
		// The literal as the upstream's JSON text spells it.
		tail := strings.Trim(responsesTailJSON(t, tailASCII), `"`)
		require.Contains(t, tailedBody, tail)

		// What the tail strip alone sends for the answer without the two
		// members is what both settings send for the answer with them.
		wantBody, wantBodyRead := relay(t, relayconstant.RelayModeResponses, tailedPlainBody, tailOnly)
		require.NotContains(t, wantBody, tail)
		require.Contains(t, wantBody, `"text":"Let me look."`)
		client, read := relay(t, relayconstant.RelayModeResponses, tailedBody, both)
		assert.Equal(t, wantBody, client)
		assert.Equal(t, wantBodyRead, read)

		wantStream, wantStreamRead := relay(t, relayconstant.RelayModeResponses, sseBody(true, tailedPlain...), tailOnly)
		require.NotContains(t, wantStream, tail)
		require.Equal(t, len(tailedPlain), strings.Count(wantStream, "event: "))
		client, read = relay(t, relayconstant.RelayModeResponses, sseBody(true, tailed...), both)
		assert.Equal(t, wantStream, client)
		assert.Equal(t, wantStreamRead, read)

		// The upstream is cut while the events from the tail on are held:
		// they are released as they came, without the listed path.
		cut := len(tailed)
		for i, event := range tailed {
			if gjson.Get(event, "item.type").Str == dto.BuildInCallFunctionCall {
				cut = i
				break
			}
		}
		filter := newResponsesToolCallTailFilter(tailOnly.ToolCallTextTails("model-a"))
		for _, data := range tailed[:cut] {
			var event dto.ResponsesStreamResponse
			require.NoError(t, common.UnmarshalJsonStr(data, &event))
			filter.Events(&event, data)
		}
		require.NotEmpty(t, filter.Release(), "the cut comes while events are held")

		both.ResponseDropFields = []string{"obfuscation", "sequence_number"}
		released := make([]string, cut)
		for i, event := range tailed[:cut] {
			released[i] = strings.Replace(withoutObfuscation.Replace(event), fmt.Sprintf(`,"sequence_number":%d`, i), "", 1)
		}
		client, _ = relay(t, relayconstant.RelayModeResponses, sseBody(false, tailed[:cut]...), both)
		assert.Equal(t, responsesClientSSE(released), client)
		assert.Contains(t, client, tail, "a tail no tool call followed stays")
	})
}

// The same setting on a Chat Completions answer that a client of that format
// is sent as the upstream wrote it: the buffered body and every stream chunk.
func TestChatCompletionsDropFields(t *testing.T) {
	relay := func(t *testing.T, answer string, settings dto.ChannelOtherSettings) (string, dropFieldsRead) {
		t.Helper()
		return relayThroughAdaptor(t, dropFieldsInfo(types.RelayFormatOpenAI, relayconstant.RelayModeChatCompletions, strings.HasPrefix(answer, "data: "), settings), answer)
	}
	drop := func(paths ...string) dto.ChannelOtherSettings {
		return dto.ChannelOtherSettings{ResponseDropFields: paths}
	}
	withoutObfuscation := strings.NewReplacer(`,"obfuscation":"x7Pq"`, "")

	t.Run("a buffered answer", func(t *testing.T) {
		body, plainBody := dropFieldsChatBody(`"hello there"`, true, true), dropFieldsChatBody(`"hello there"`, true, false)
		_, baseline := relay(t, body, drop())
		require.Equal(t, 10, baseline.usage.PromptTokens)
		require.Equal(t, 1, baseline.tools["lookup"])

		for _, tt := range []struct {
			name string
			drop []string
			want string // empty: only what the gateway read is checked
		}{
			{name: "two top-level members are removed and nothing else", drop: []string{"billing", "vendor_request_id"}, want: plainBody},
			{name: "a blank path and a path the body does not hold change nothing", drop: []string{"", "  ", "absent", "usage.absent"}, want: body},
			{name: "a nested path keeps the rest of its object", drop: []string{"choices.0.logprobs"}, want: strings.Replace(body, `,"logprobs":null`, "", 1)},
			{name: "a path that cannot be removed leaves the body as it was", drop: []string{"bill*"}, want: body},
			{name: "members the gateway reads are read before they are removed", drop: []string{"usage", "model", "choices.0.message.tool_calls"}},
		} {
			t.Run(tt.name, func(t *testing.T) {
				client, read := relay(t, body, drop(tt.drop...))
				if tt.want != "" {
					assert.Equal(t, tt.want, client)
				}
				for _, path := range tt.drop {
					if tt.want == "" {
						assert.False(t, gjson.Get(client, path).Exists(), path)
					}
				}
				assert.Equal(t, baseline, read)
			})
		}
	})

	t.Run("a stream", func(t *testing.T) {
		chunks := []string{tailRoleChunk, tailTextChunk(t, "hello"), tailTextChunk(t, " there"), tailToolChunk, tailFinishTool, dropFieldsChatUsageChunk(true)}
		_, baseline := relay(t, sseBody(true, chunks...), drop())
		require.Equal(t, 10, baseline.usage.PromptTokens)
		require.Equal(t, 1, baseline.tools["lookup"])

		everyChunk := func(edit func(string) string) []string {
			edited := make([]string, len(chunks))
			for i, chunk := range chunks {
				edited[i] = edit(chunk)
			}
			return edited
		}
		for _, tt := range []struct {
			name string
			drop []string
			want []string // nil: only what the gateway read is checked
		}{
			{name: "the chunk that holds a listed member loses it and nothing else", drop: []string{"billing"}, want: append(append([]string{}, chunks[:len(chunks)-1]...), tailUsageChunk)},
			{name: "a blank path and paths no chunk holds change nothing", drop: []string{"", "  ", "vendor_request_id", "usage.absent"}, want: chunks},
			{name: "a path is removed from every chunk that holds it", drop: []string{"obfuscation"}, want: everyChunk(withoutObfuscation.Replace)},
			{name: "a path that cannot be removed leaves the chunk as it was", drop: []string{"bill*"}, want: chunks},
			{name: "members the gateway reads are read before they are removed", drop: []string{"usage", "model", "choices.0.delta.tool_calls", "choices.0.finish_reason"}},
		} {
			t.Run(tt.name, func(t *testing.T) {
				client, read := relay(t, sseBody(true, chunks...), drop(tt.drop...))
				if tt.want != nil {
					assert.Equal(t, sseBody(true, tt.want...), client)
				} else {
					for _, data := range extractDataLines(client) {
						for _, path := range tt.drop {
							assert.False(t, gjson.Get(data, path).Exists(), "%s in %s", path, data)
						}
					}
				}
				assert.Equal(t, 1, strings.Count(client, "data: [DONE]"))
				assert.Equal(t, baseline, read)
			})
		}
	})

	t.Run("with the tool call tail strip on the same channel both act", func(t *testing.T) {
		tailOnly := decodeTailSettings(t, tailSettings)
		both := decodeTailSettings(t, tailSettings)
		both.ResponseDropFields = []string{"billing", "vendor_request_id"}
		// The literal as the upstream's JSON text spells it.
		tail := strings.Trim(responsesTailJSON(t, tailASCII), `"`)
		content := `"Let me look.\n\n` + tail + `"`

		wantBody, wantBodyRead := relay(t, dropFieldsChatBody(content, true, false), tailOnly)
		require.NotContains(t, wantBody, tail)
		require.Contains(t, wantBody, `"content":"Let me look."`)
		client, read := relay(t, dropFieldsChatBody(content, true, true), both)
		assert.Equal(t, wantBody, client)
		assert.Equal(t, wantBodyRead, read)

		chunks := append([]string{tailRoleChunk, tailTextChunk(t, "Let me look."), tailTextChunk(t, "\n\n"+tailASCII)}, tailClosingTool[:len(tailClosingTool)-1]...)
		wantStream, wantStreamRead := relay(t, sseBody(true, append(append([]string{}, chunks...), dropFieldsChatUsageChunk(false))...), tailOnly)
		require.NotContains(t, wantStream, tail)
		client, read = relay(t, sseBody(true, append(append([]string{}, chunks...), dropFieldsChatUsageChunk(true))...), both)
		assert.Equal(t, wantStream, client)
		assert.Equal(t, wantStreamRead, read)

		// The upstream is cut while the text from the tail on is held: it is
		// released without the listed path.
		both.ResponseDropFields = []string{"obfuscation"}
		held := chunks[:3]
		wantStream, _ = relay(t, sseBody(false, held...), tailOnly)
		require.Contains(t, wantStream, tail, "a tail no tool call followed stays")
		client, _ = relay(t, sseBody(false, held...), both)
		assert.Equal(t, withoutObfuscation.Replace(wantStream), client)
	})
}

// Where the gateway rebuilds an answer from its own structures, for a client
// that asked in another format or on a channel that forces the format, a
// member the gateway does not know never reaches the client, with or without
// response_drop_fields.
func TestRebuiltAnswersHoldNoMemberTheGatewayDoesNotKnow(t *testing.T) {
	const note = `"upstream_note":"upstream-own"`
	const billing = `"billing":{"note":"upstream-own"}`

	chatBody := `{"id":"chatcmpl-b","object":"chat.completion","created":1,"model":"model-a",` + billing + `,"choices":[{"index":0,"message":{"role":"assistant","content":"hello there",` + note + `},"finish_reason":"stop",` + note + `}],` +
		`"usage":{"prompt_tokens":10,"completion_tokens":5,"total_tokens":15,` + note + `},` + note + `}`
	chatChunk := func(delta, finish, usage string) string {
		return `{"id":"chatcmpl-s","object":"chat.completion.chunk","created":1,"model":"model-a",` + billing + `,"choices":[{"index":0,"delta":` + delta + `,"finish_reason":` + finish + `,` + note + `}]` + usage + `,` + note + `}`
	}
	chatStream := sseBody(true,
		chatChunk(`{"role":"assistant","content":"",`+note+`}`, "null", ""),
		chatChunk(`{"content":"hello there",`+note+`}`, "null", ""),
		chatChunk(`{`+note+`}`, `"stop"`, ""),
		`{"id":"chatcmpl-s","object":"chat.completion.chunk","created":1,"model":"model-a",`+billing+`,"choices":[],"usage":{"prompt_tokens":10,"completion_tokens":5,"total_tokens":15,`+note+`},`+note+`}`,
	)

	events := responsesTailStream(t, []string{"hello there"}, "hello there", "")
	for i, event := range events {
		event = strings.Replace(event, `{"type":`, `{`+note+`,"type":`, 1)
		event = strings.Replace(event, `"response":{`, `"response":{`+billing+`,`+note+`,`, 1)
		event = strings.Replace(event, `"item":{`, `"item":{`+note+`,`, 1)
		event = strings.Replace(event, `{"id":"msg_1",`, `{`+note+`,"id":"msg_1",`, 1)
		event = strings.Replace(event, `"part":{`, `"part":{`+note+`,`, 1)
		event = strings.Replace(event, `{"type":"output_text",`, `{`+note+`,"type":"output_text",`, 1)
		events[i] = strings.Replace(event, `"usage":{`, `"usage":{`+note+`,`, 1)
	}
	responsesBody := gjson.Get(events[len(events)-1], "response").Raw
	require.Equal(t, 4, strings.Count(responsesBody, note), "the body, its message, its text part and its usage")
	responsesStream := sseBody(true, events...)

	chatHandler := func(c *gin.Context, info *relaycommon.RelayInfo, resp *http.Response) (*dto.Usage, *types.NewAPIError) {
		if info.IsStream {
			return OaiStreamHandler(c, info, resp)
		}
		return OpenaiHandler(c, info, resp)
	}
	forced := func(info *relaycommon.RelayInfo) { info.ChannelSetting.ForceFormat = true }
	thinking := func(info *relaycommon.RelayInfo) { info.ChannelSetting.ThinkingToContent = true }

	type conversion struct {
		name     string
		upstream string
		format   types.RelayFormat
		adjust   func(*relaycommon.RelayInfo)
		handle   func(*gin.Context, *relaycommon.RelayInfo, *http.Response) (*dto.Usage, *types.NewAPIError)
		stream   bool // the client's request is a stream
	}
	conversions := []conversion{
		{name: "chat answer to a Messages client", upstream: chatBody, format: types.RelayFormatClaude, handle: chatHandler},
		{name: "chat answer to a Gemini client", upstream: chatBody, format: types.RelayFormatGemini, handle: chatHandler},
		{name: "chat answer to a chat client on a channel that forces the format", upstream: chatBody, format: types.RelayFormatOpenAI, adjust: forced, handle: chatHandler},
		{name: "chat answer to a Responses client", upstream: chatBody, format: types.RelayFormatOpenAIResponses, handle: OaiChatToResponsesHandler},
		{name: "chat stream to a Messages client", upstream: chatStream, format: types.RelayFormatClaude, handle: chatHandler, stream: true},
		{name: "chat stream to a Gemini client", upstream: chatStream, format: types.RelayFormatGemini, handle: chatHandler, stream: true},
		{name: "chat stream to a chat client on a channel that forces the format", upstream: chatStream, format: types.RelayFormatOpenAI, adjust: forced, handle: chatHandler, stream: true},
		{name: "chat stream to a chat client on a channel that turns thinking into content", upstream: chatStream, format: types.RelayFormatOpenAI, adjust: thinking, handle: chatHandler, stream: true},
		{name: "chat stream to a Responses client", upstream: chatStream, format: types.RelayFormatOpenAIResponses, handle: OaiChatToResponsesStreamHandler, stream: true},
	}
	for _, format := range []types.RelayFormat{types.RelayFormatOpenAI, types.RelayFormatClaude, types.RelayFormatGemini} {
		conversions = append(conversions,
			conversion{name: "Responses answer to a " + string(format) + " client", upstream: responsesBody, format: format, handle: OaiResponsesToChatHandler},
			conversion{name: "Responses stream to a " + string(format) + " client", upstream: responsesStream, format: format, handle: OaiResponsesToChatStreamHandler, stream: true},
			conversion{name: "Responses stream gathered for a " + string(format) + " client that asked for no stream", upstream: responsesStream, format: format, handle: OaiResponsesToChatBufferedStreamHandler},
		)
	}

	for _, tt := range conversions {
		t.Run(tt.name, func(t *testing.T) {
			for _, settings := range []dto.ChannelOtherSettings{{}, {ResponseDropFields: []string{"billing", "response.billing"}}} {
				info := dropFieldsInfo(tt.format, relayconstant.RelayModeChatCompletions, tt.stream, settings)
				if tt.adjust != nil {
					tt.adjust(info)
				}
				client, read := relayAnswer(t, info, tt.upstream, tt.handle)
				assert.Contains(t, client, "hello there", "the answer was relayed")
				assert.Equal(t, 10, read.usage.PromptTokens)
				for _, own := range []string{"upstream-own", "upstream_note", `"billing":`} {
					assert.NotContains(t, client, own)
				}
			}
		})
	}
}

// On a channel that charges by the upstream's cost, a line or event that is
// none of the stream's format is kept from the tool call tail strip as it is
// from the client: the filter holds, drops and releases what it does for the
// same stream without it.
func TestForeignLinesBesideTheToolCallTailStrip(t *testing.T) {
	const foreign = `{"type":"response.vendor.request","object":"vendor.request","vendor":{"receipt_version":1,"phase":"opening",` +
		`"request_id":"11111111-1111-4111-8111-111111111111","api_key_id":"22222222-2222-4222-8222-222222222222","requested_model":"model-a"}}`
	settings := decodeTailSettings(t, strings.Replace(tailSettings, `{`, `{"upstream_cost_billing":{"markup":1.1,"readers":[{"path":"vendor.billing.billed_cost_usd"}]},`, 1))
	require.NotNil(t, settings.ChargesUpstreamCost())
	require.NotEmpty(t, settings.ToolCallTextTails("model-a"))
	// around puts the upstream's own line before, between and after frames.
	around := func(frames []string) []string {
		mixed := []string{foreign}
		for _, frame := range frames {
			mixed = append(mixed, frame, foreign)
		}
		return mixed
	}

	t.Run("a Chat Completions stream", func(t *testing.T) {
		held := []string{tailRoleChunk, tailTextChunk(t, "Let me look."), tailTextChunk(t, "\n\n"+tailASCII)}
		frames := append(append([]string{}, held...), tailClosingTool...)
		want := runTailStream(t, types.RelayFormatOpenAI, "model-a", settings, true, frames...)
		text, _, sawTool := deliveredText(t, want.lines)
		require.Equal(t, "Let me look.\n\n", text)
		require.True(t, sawTool)
		got := runTailStream(t, types.RelayFormatOpenAI, "model-a", settings, true, around(frames)...)
		assert.Equal(t, want.lines, got.lines)
		assert.Equal(t, want.usage, got.usage)

		// The upstream is cut while the tail is held: it is released as it
		// came.
		want = runTailStream(t, types.RelayFormatOpenAI, "model-a", settings, false, held...)
		text, _, _ = deliveredText(t, want.lines)
		require.Equal(t, "Let me look.\n\n"+tailASCII, text)
		got = runTailStream(t, types.RelayFormatOpenAI, "model-a", settings, false, around(held)...)
		assert.Equal(t, want.lines, got.lines)
	})

	t.Run("a Responses stream", func(t *testing.T) {
		events := responsesTailStream(t, []string{"Let me look.", "\n\n" + tailASCII}, "Let me look.\n\n"+tailASCII, "function_call")
		relay := func(done bool, events []string) (string, dropFieldsRead) {
			return relayThroughAdaptor(t, dropFieldsInfo(types.RelayFormatOpenAIResponses, relayconstant.RelayModeResponses, true, settings), sseBody(done, events...))
		}
		tail := strings.Trim(responsesTailJSON(t, tailASCII), `"`)
		want, wantRead := relay(true, events)
		require.NotContains(t, want, tail)
		require.Equal(t, len(events), strings.Count(want, "event: "))
		got, read := relay(true, around(events))
		assert.Equal(t, want, got)
		assert.Equal(t, wantRead, read)

		cut := len(events)
		for i, event := range events {
			if gjson.Get(event, "item.type").Str == dto.BuildInCallFunctionCall {
				cut = i
				break
			}
		}
		want, wantRead = relay(false, events[:cut])
		require.Contains(t, want, tail, "a tail no tool call followed stays")
		got, read = relay(false, around(events[:cut]))
		assert.Equal(t, want, got)
		assert.Equal(t, wantRead, read)
	})
}

// Every event type of the Responses format's reference, and the terminal
// and error types of the release's own, reaches the client of a channel that
// charges by the upstream's cost as it does without the setting. So does an
// error line that names no type.
func TestEveryResponsesStreamEventTypeArrivesBesideUpstreamCostBilling(t *testing.T) {
	names := []string{
		"error", "response.audio.delta", "response.audio.done", "response.audio.transcript.delta", "response.audio.transcript.done",
		"response.code_interpreter_call.completed", "response.code_interpreter_call.in_progress", "response.code_interpreter_call.interpreting",
		"response.code_interpreter_call_code.delta", "response.code_interpreter_call_code.done", "response.completed", "response.content_part.added",
		"response.content_part.done", "response.created", "response.failed", "response.file_search_call.completed",
		"response.file_search_call.in_progress", "response.file_search_call.searching", "response.function_call_arguments.delta",
		"response.function_call_arguments.done", "response.image_generation_call.completed", "response.image_generation_call.generating",
		"response.image_generation_call.in_progress", "response.image_generation_call.partial_image", "response.in_progress", "response.incomplete",
		"response.mcp_call.completed", "response.mcp_call.failed", "response.mcp_call.in_progress", "response.mcp_call_arguments.delta",
		"response.mcp_call_arguments.done", "response.mcp_list_tools.completed", "response.mcp_list_tools.failed", "response.mcp_list_tools.in_progress",
		"response.output_item.added", "response.output_item.done", "response.output_text.annotation.added", "response.output_text.delta",
		"response.output_text.done", "response.queued", "response.reasoning_summary.delta", "response.reasoning_summary.done",
		"response.reasoning_summary_part.added", "response.reasoning_summary_part.done", "response.reasoning_summary_text.delta",
		"response.reasoning_summary_text.done", "response.refusal.delta", "response.refusal.done", "response.web_search_call.completed",
		"response.web_search_call.in_progress", "response.web_search_call.searching", "response.compaction.compacting",
		"response.custom_tool_call_input.delta", "response.custom_tool_call_input.done", "response.reasoning_text.delta", "response.reasoning_text.done",
		"response.shell_call_command.added", "response.shell_call_command.delta", "response.shell_call_command.done",
		"response.shell_call_output_content.delta", "response.shell_call_output_content.done", "response.done", "response.error", "response.cancelled",
		"response.canceled",
		// The two the reference declared for a time and has withdrawn, which
		// an upstream still streams a reasoning model's text in.
		"response.reasoning.delta", "response.reasoning.done",
	}
	require.Len(t, names, 67)
	var events []string
	for i, name := range names {
		events = append(events, fmt.Sprintf(`{"type":%q,"sequence_number":%d}`, name, i))
	}
	events = append(events, `{"error":{"message":"the model is overloaded","type":"server_error"}}`)
	relay := func(settings string) (string, dropFieldsRead) {
		info := dropFieldsInfo(types.RelayFormatOpenAIResponses, relayconstant.RelayModeResponses, true, decodeTailSettings(t, settings))
		return relayThroughAdaptor(t, info, sseBody(true, events...))
	}
	off, offRead := relay(`{}`)
	require.Equal(t, responsesClientSSE(events), off)
	on, onRead := relay(`{"upstream_cost_billing":{"markup":1.1,"readers":[{"path":"vendor.billing.billed_cost_usd"}]}}`)
	assert.Equal(t, off, on)
	assert.Equal(t, offRead, onRead)
}
