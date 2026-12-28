package openai

import (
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

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Literals an upstream leaves at the end of an answer's text right before a
// tool call it has parsed. tailWide holds fullwidth characters.
const (
	tailASCII = "<|tool|function_calls"
	tailWide  = "<｜tool｜function_calls"
)

// tailSettings is a channel's settings as stored, with literals for model-a
// only.
const tailSettings = `{"allow_safety_identifier":true,"tool_call_text_tail_strip":{"model-a":["<|tool|function_calls","<｜tool｜function_calls",""]}}`

func decodeTailSettings(t *testing.T, raw string) dto.ChannelOtherSettings {
	t.Helper()
	var settings dto.ChannelOtherSettings
	require.NoError(t, common.UnmarshalJsonStr(raw, &settings))
	return settings
}

// tailChunk is one upstream stream frame of choice 0, with the top-level keys
// the gateway does not know.
func tailChunk(delta string, finishReason string) string {
	finish := "null"
	if finishReason != "" {
		finish = `"` + finishReason + `"`
	}
	return `{"id":"chatcmpl-tail","object":"chat.completion.chunk","created":1,"model":"model-a","service_tier":"default","choices":[{"index":0,"delta":` + delta + `,"logprobs":null,"finish_reason":` + finish + `}],"obfuscation":"x7Pq"}`
}

func tailTextChunk(t *testing.T, text string) string {
	t.Helper()
	encoded, err := common.Marshal(text)
	require.NoError(t, err)
	return tailChunk(`{"content":`+string(encoded)+`}`, "")
}

var (
	tailRoleChunk   = tailChunk(`{"role":"assistant","content":""}`, "")
	tailEmptyChunk  = tailChunk(`{}`, "")
	tailToolChunk   = tailChunk(`{"tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"lookup","arguments":"{\"q\":\"x\"}"}}]}`, "")
	tailFinishTool  = tailChunk(`{"content":""}`, "tool_calls")
	tailFinishStop  = tailChunk(`{"content":""}`, "stop")
	tailUsageChunk  = `{"id":"chatcmpl-tail","object":"chat.completion.chunk","created":1,"model":"model-a","service_tier":"default","choices":[],"usage":{"prompt_tokens":10,"completion_tokens":5,"total_tokens":15},"obfuscation":"x7Pq"}`
	tailClosingTool = []string{tailEmptyChunk, tailEmptyChunk, tailEmptyChunk, tailToolChunk, tailFinishTool, tailUsageChunk}
	tailClosingStop = []string{tailFinishStop, tailUsageChunk}
)

type tailStreamResult struct {
	lines []string // data payloads the client received, [DONE] included
	usage *dto.Usage
}

// runTailStream relays upstream frames through OaiStreamHandler to a client
// of the given format. The upstream body ends with [DONE] when done is set,
// else at EOF.
func runTailStream(t *testing.T, format types.RelayFormat, model string, settings dto.ChannelOtherSettings, done bool, frames ...string) tailStreamResult {
	t.Helper()
	oldTimeout := constant.StreamingTimeout
	constant.StreamingTimeout = 30
	t.Cleanup(func() { constant.StreamingTimeout = oldTimeout })

	var body strings.Builder
	for _, frame := range frames {
		body.WriteString("data: " + frame + "\n\n")
	}
	if done {
		body.WriteString("data: [DONE]\n\n")
	}
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	info := &relaycommon.RelayInfo{
		ChannelMeta:        &relaycommon.ChannelMeta{UpstreamModelName: model, ChannelOtherSettings: settings},
		IsStream:           true,
		RelayFormat:        format,
		RelayMode:          relayconstant.RelayModeChatCompletions,
		ShouldIncludeUsage: true,
		DisablePing:        true,
	}
	if format == types.RelayFormatClaude {
		info.ClaudeConvertInfo = &relaycommon.ClaudeConvertInfo{LastMessagesType: relaycommon.LastMessageTypeNone}
	}
	usage, apiErr := OaiStreamHandler(c, info, &http.Response{Body: io.NopCloser(strings.NewReader(body.String()))})
	require.Nil(t, apiErr)
	return tailStreamResult{lines: extractDataLines(recorder.Body.String()), usage: usage}
}

// deliveredText joins the text deltas of the frames a client received, and
// the part of it written before the first frame that carries a tool call.
func deliveredText(t *testing.T, lines []string) (text string, beforeTool string, sawTool bool) {
	t.Helper()
	var b strings.Builder
	for _, line := range lines {
		if line == "[DONE]" || strings.HasPrefix(line, `{"error"`) {
			continue
		}
		var frame dto.ChatCompletionsStreamResponse
		require.NoError(t, common.UnmarshalJsonStr(line, &frame), line)
		for _, choice := range frame.Choices {
			if len(choice.Delta.ToolCalls) > 0 && !sawTool {
				sawTool = true
				beforeTool = b.String()
			}
			b.WriteString(choice.Delta.GetContentString())
		}
	}
	return b.String(), beforeTool, sawTool
}

// assertSubsequence checks that every frame of want reaches the client
// byte for byte and in order.
func assertSubsequence(t *testing.T, want, got []string) {
	t.Helper()
	next := 0
	for _, line := range got {
		if next < len(want) && line == want[next] {
			next++
		}
	}
	assert.Equal(t, len(want), next, "frames delivered as they came, in order: missing %v", want[min(next, len(want)-1)])
}

func TestOaiStreamHandlerToolCallTextTailStrip(t *testing.T) {
	gin.SetMode(gin.TestMode)
	settings := decodeTailSettings(t, tailSettings)
	assert.Equal(t, []string{tailASCII, tailWide}, settings.ToolCallTextTails("model-a"))
	assert.Nil(t, settings.ToolCallTextTails("model-b"))

	tests := []struct {
		name  string
		text  []string // text deltas of the answer, after the role frame
		close []string // frames after the text
		done  bool     // the upstream ends with [DONE], else at EOF
		// unchanged lists the text deltas, by position, that must reach the
		// client as they came.
		unchanged  []int
		wantText   string
		wantBefore string // text written before the tool call frame
	}{
		{
			name: "whole literal after prose in one frame, then a tool call: dropped",
			text: []string{"Let me look.", "\n\n" + tailASCII}, close: tailClosingTool, done: true,
			unchanged: []int{0}, wantText: "Let me look.\n\n", wantBefore: "Let me look.\n\n",
		},
		{
			name: "literal alone in a frame, then a tool call: dropped",
			text: []string{"Let me look.\n\n", tailASCII}, close: tailClosingTool, done: true,
			unchanged: []int{0}, wantText: "Let me look.\n\n", wantBefore: "Let me look.\n\n",
		},
		{
			name: "split after the first character",
			text: []string{"Let me look.\n\n" + tailASCII[:1], tailASCII[1:]}, close: tailClosingTool, done: true,
			wantText: "Let me look.\n\n", wantBefore: "Let me look.\n\n",
		},
		{
			name: "split after the second delimiter",
			text: []string{"Let me look.\n\n" + tailASCII[:len("<|tool|")], tailASCII[len("<|tool|"):]}, close: tailClosingTool, done: true,
			wantText: "Let me look.\n\n", wantBefore: "Let me look.\n\n",
		},
		{
			name: "split after ...function",
			text: []string{"Let me look.\n\n" + tailASCII[:len("<|tool|function")], tailASCII[len("<|tool|function"):]}, close: tailClosingTool, done: true,
			wantText: "Let me look.\n\n", wantBefore: "Let me look.\n\n",
		},
		{
			name: "split after ...function_c",
			text: []string{"Let me look.\n\n" + tailASCII[:len("<|tool|function_c")], tailASCII[len("<|tool|function_c"):]}, close: tailClosingTool, done: true,
			wantText: "Let me look.\n\n", wantBefore: "Let me look.\n\n",
		},
		{
			name: "fullwidth literal split after the second fullwidth bar",
			text: []string{"Let me look.\n\n" + tailWide[:len("<｜tool｜")], tailWide[len("<｜tool｜"):]}, close: tailClosingTool, done: true,
			wantText: "Let me look.\n\n", wantBefore: "Let me look.\n\n",
		},
		{
			name: "split literal followed by more text: released unchanged and in order",
			text: []string{"See " + tailASCII[:len("<|tool|")], tailASCII[len("<|tool|"):], " here."}, close: tailClosingStop, done: true,
			wantText: "See " + tailASCII + " here.",
		},
		{
			name: "text that only starts like a literal is released with the next delta",
			text: []string{"a <|to", "p b"}, close: tailClosingStop, done: true,
			wantText: "a <|top b",
		},
		{
			name: "whole literal and no tool call: released before the finish frame",
			text: []string{"Let me look.\n\n" + tailASCII}, close: tailClosingStop, done: true,
			wantText: "Let me look.\n\n" + tailASCII,
		},
		{
			name: "whole literal then [DONE]: released before the closing frames",
			text: []string{"Let me look.\n\n" + tailASCII}, done: true,
			wantText: "Let me look.\n\n" + tailASCII,
		},
		{
			name:      "whole literal then a cut: released before the interruption",
			text:      []string{"Let me look.\n\n", tailASCII},
			unchanged: []int{0}, wantText: "Let me look.\n\n" + tailASCII,
		},
		{
			name: "two copies in one frame after prose, then a tool call: the run is dropped",
			text: []string{"Let me look.\n\n" + tailASCII + "\n\n" + tailASCII}, close: tailClosingTool, done: true,
			wantText: "Let me look.\n\n", wantBefore: "Let me look.\n\n",
		},
		{
			name: "five copies split across frames, white space after the last, then a tool call: the run is dropped",
			text: []string{
				"Let me look.\n\n" + tailASCII, "\n\n", tailASCII[:1], tailASCII[1:] + "\n\n" + tailASCII[:len("<|tool|")],
				tailASCII[len("<|tool|"):] + "\n \n" + tailASCII + "\n\n", tailASCII, "\n",
			},
			close: tailClosingTool, done: true,
			wantText: "Let me look.\n\n", wantBefore: "Let me look.\n\n",
		},
		{
			name: "fullwidth run of two copies split across frames, then a tool call: dropped",
			text: []string{"Let me look.\n\n" + tailWide + "\n", "\n" + tailWide[:len("<｜tool｜")], tailWide[len("<｜tool｜"):]}, close: tailClosingTool, done: true,
			wantText: "Let me look.\n\n", wantBefore: "Let me look.\n\n",
		},
		{
			name: "a run followed by more text: released unchanged and in order",
			text: []string{"See " + tailASCII + "\n\n" + tailASCII[:5], tailASCII[5:] + "\n\nand more."}, close: tailClosingStop, done: true,
			wantText: "See " + tailASCII + "\n\n" + tailASCII + "\n\nand more.",
		},
		{
			name: "a run of five copies and no tool call: released before the finish frame",
			text: []string{"Let me look.\n\n" + strings.Repeat(tailASCII+"\n\n", 4), tailASCII}, close: tailClosingStop, done: true,
			wantText: "Let me look.\n\n" + strings.Repeat(tailASCII+"\n\n", 4) + tailASCII,
		},
		{
			name: "64 copies are held and dropped",
			text: []string{"Let me look.\n\n" + strings.Repeat(tailASCII+"\n\n", 63), tailASCII}, close: tailClosingTool, done: true,
			wantText: "Let me look.\n\n", wantBefore: "Let me look.\n\n",
		},
		{
			name: "a run past 64 copies is released in order",
			text: []string{"Let me look.\n\n" + strings.Repeat(tailASCII+"\n\n", 64), tailASCII}, close: tailClosingTool, done: true,
			wantText:   "Let me look.\n\n" + strings.Repeat(tailASCII+"\n\n", 64) + tailASCII,
			wantBefore: "Let me look.\n\n" + strings.Repeat(tailASCII+"\n\n", 64) + tailASCII,
		},
		{
			name: "part of a literal when the tool call arrives: released before it",
			text: []string{"Let me look.\n\n" + tailASCII[:len("<|tool|func")]}, close: tailClosingTool, done: true,
			wantText: "Let me look.\n\n" + tailASCII[:len("<|tool|func")], wantBefore: "Let me look.\n\n" + tailASCII[:len("<|tool|func")],
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			upstream := []string{tailRoleChunk}
			var unchanged []string
			for _, text := range tt.text {
				upstream = append(upstream, tailTextChunk(t, text))
			}
			for _, i := range tt.unchanged {
				unchanged = append(unchanged, upstream[1+i])
			}
			upstream = append(upstream, tt.close...)
			baseline := runTailStream(t, types.RelayFormatOpenAI, "model-a", dto.ChannelOtherSettings{}, tt.done, upstream...)

			got := runTailStream(t, types.RelayFormatOpenAI, "model-a", settings, tt.done, upstream...)

			text, before, sawTool := deliveredText(t, got.lines)
			assert.Equal(t, tt.wantText, text)
			if tt.wantBefore != "" {
				require.True(t, sawTool)
				assert.Equal(t, tt.wantBefore, before)
			}
			assertSubsequence(t, append(append([]string{tailRoleChunk}, unchanged...), tt.close...), got.lines)
			for _, line := range got.lines {
				if strings.Contains(line, `"choices":[{`) {
					assert.Contains(t, line, `"obfuscation":"x7Pq"`)
					assert.Contains(t, line, `"service_tier":"default"`)
				}
			}
			assert.Equal(t, baseline.lines[len(baseline.lines)-1], got.lines[len(got.lines)-1], "the stream closes as before")
			assert.Equal(t, baseline.usage, got.usage, "usage is the upstream's")
		})
	}

	t.Run("a model without an entry and an absent setting forward every frame as it came", func(t *testing.T) {
		upstream := append([]string{tailRoleChunk, tailTextChunk(t, "Let me look.\n\n"+tailASCII[:3]), tailTextChunk(t, tailASCII[3:])}, tailClosingTool...)
		want := append(append([]string{}, upstream...), "[DONE]")
		for _, run := range []struct {
			model    string
			settings dto.ChannelOtherSettings
		}{
			{model: "model-b", settings: settings},
			{model: "model-a", settings: decodeTailSettings(t, `{"allow_safety_identifier":true}`)},
			{model: "model-a", settings: decodeTailSettings(t, `{"tool_call_text_tail_strip":{"model-a":[""]}}`)},
		} {
			got := runTailStream(t, types.RelayFormatOpenAI, run.model, run.settings, true, upstream...)
			assert.Equal(t, want, got.lines)
		}
	})
}

func TestOaiStreamHandlerToolCallTextTailStripForClaudeClient(t *testing.T) {
	gin.SetMode(gin.TestMode)
	settings := decodeTailSettings(t, tailSettings)
	upstream := append([]string{tailRoleChunk, tailTextChunk(t, "Let me look.\n\n"+tailWide[:1]), tailTextChunk(t, tailWide[1:])}, tailClosingTool...)

	got := runTailStream(t, types.RelayFormatClaude, "model-a", settings, true, upstream...)

	var text, toolInput strings.Builder
	var blocks []string
	for _, line := range got.lines {
		var event dto.ClaudeResponse
		require.NoError(t, common.UnmarshalJsonStr(line, &event), line)
		switch event.Type {
		case "content_block_start":
			require.NotNil(t, event.ContentBlock)
			blocks = append(blocks, event.ContentBlock.Type)
			if event.ContentBlock.Type == "tool_use" {
				assert.Equal(t, "call_1", event.ContentBlock.Id)
				assert.Equal(t, "lookup", event.ContentBlock.Name)
			}
		case "content_block_delta":
			require.NotNil(t, event.Delta)
			if event.Delta.Text != nil {
				text.WriteString(*event.Delta.Text)
			}
			if event.Delta.PartialJson != nil {
				toolInput.WriteString(*event.Delta.PartialJson)
			}
		}
	}
	assert.Equal(t, []string{"text", "tool_use"}, blocks)
	assert.Equal(t, "Let me look.\n\n", text.String())
	assert.JSONEq(t, `{"q":"x"}`, toolInput.String())
	assert.Contains(t, got.lines[len(got.lines)-1], `"message_stop"`)
}

func TestOpenaiHandlerToolCallTextTailStrip(t *testing.T) {
	gin.SetMode(gin.TestMode)
	settings := decodeTailSettings(t, tailSettings)
	const toolCalls = `[{"id":"call_1","type":"function","function":{"name":"lookup","arguments":"{\"q\":\"x\"}"}}]`
	body := func(content string, withTools bool, usage string) string {
		message := `{"role":"assistant","content":` + content
		if withTools {
			message += `,"tool_calls":` + toolCalls
		}
		message += `}`
		return `{"id":"chatcmpl-b","object":"chat.completion","created":1,"model":"model-a","choices":[{"index":0,"message":` + message + `,"logprobs":null,"finish_reason":"tool_calls"}],"usage":` + usage + `,"service_tier":"default","obfuscation":"x7Pq"}`
	}
	respond := func(t *testing.T, format types.RelayFormat, model string, settings dto.ChannelOtherSettings, upstream string) (string, *dto.Usage) {
		t.Helper()
		recorder := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(recorder)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
		info := &relaycommon.RelayInfo{
			ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: model, ChannelOtherSettings: settings},
			RelayFormat: format,
			RelayMode:   relayconstant.RelayModeChatCompletions,
		}
		resp := &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(upstream))}
		usage, apiErr := OpenaiHandler(c, info, resp)
		require.Nil(t, apiErr)
		return recorder.Body.String(), usage
	}
	const usage = `{"prompt_tokens":10,"completion_tokens":5,"total_tokens":15}`

	tests := []struct {
		name        string
		model       string
		content     string // JSON text of the upstream content
		withTools   bool
		wantContent string // JSON text written to the client; empty means unchanged
	}{
		{name: "literal after prose and white space is removed with that white space", model: "model-a", content: `"Let me look.\n\n<|tool|function_calls"`, withTools: true, wantContent: `"Let me look."`},
		{name: "fullwidth literal", model: "model-a", content: `"Let me look.\n\n<｜tool｜function_calls"`, withTools: true, wantContent: `"Let me look."`},
		{name: "white space after the literal is removed too", model: "model-a", content: `"Let me look.\n<|tool|function_calls\n "`, withTools: true, wantContent: `"Let me look."`},
		{name: "a text that is only the literal becomes empty", model: "model-a", content: `"<|tool|function_calls"`, withTools: true, wantContent: `""`},
		{name: "a run of two copies is removed with the white space between and around them", model: "model-a", content: `"Let me look.\n\n<|tool|function_calls\n\n<|tool|function_calls"`, withTools: true, wantContent: `"Let me look."`},
		{name: "a run of five copies is removed", model: "model-a", content: `"Let me look.\n\n<|tool|function_calls\n\n<|tool|function_calls \n<|tool|function_calls<|tool|function_calls\n\n<|tool|function_calls\n"`, withTools: true, wantContent: `"Let me look."`},
		{name: "a fullwidth run of two copies is removed", model: "model-a", content: `"Let me look.\n\n<｜tool｜function_calls\n\n<｜tool｜function_calls"`, withTools: true, wantContent: `"Let me look."`},
		{name: "copies with text between them: only the last run is removed", model: "model-a", content: `"<|tool|function_calls said\n\n<|tool|function_calls"`, withTools: true, wantContent: `"<|tool|function_calls said"`},
		{name: "no tool call: unchanged", model: "model-a", content: `"Let me look.\n\n<|tool|function_calls"`},
		{name: "literal not at the end: unchanged", model: "model-a", content: `"<|tool|function_calls and more"`, withTools: true},
		{name: "model without an entry: unchanged", model: "model-b", content: `"Let me look.\n\n<|tool|function_calls"`, withTools: true},
		{name: "a content that cannot be rewritten leaves the body as it came", model: "model-a", content: `"x","content":"Let me look.\n\n<|tool|function_calls"`, withTools: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			upstream := body(tt.content, tt.withTools, usage)
			want := upstream
			if tt.wantContent != "" {
				want = body(tt.wantContent, tt.withTools, usage)
			}
			got, gotUsage := respond(t, types.RelayFormatOpenAI, tt.model, settings, upstream)
			assert.Equal(t, want, got)
			assert.Equal(t, 10, gotUsage.PromptTokens)
			assert.Equal(t, 5, gotUsage.CompletionTokens)
		})
	}

	t.Run("usage counted locally still counts the upstream's text", func(t *testing.T) {
		upstream := body(`"Let me look.\n\n<|tool|function_calls"`, true, `{"prompt_tokens":0,"completion_tokens":0,"total_tokens":0}`)
		_, baseline := respond(t, types.RelayFormatOpenAI, "model-a", dto.ChannelOtherSettings{}, upstream)
		got, gotUsage := respond(t, types.RelayFormatOpenAI, "model-a", settings, upstream)
		assert.Contains(t, got, `"content":"Let me look."`)
		assert.Equal(t, baseline, gotUsage)
	})

	t.Run("a Claude-format client gets the text without the literal", func(t *testing.T) {
		got, _ := respond(t, types.RelayFormatClaude, "model-a", settings, body(`"Let me look.\n\n<|tool|function_calls"`, true, usage))
		var message dto.ClaudeResponse
		require.NoError(t, common.UnmarshalJsonStr(got, &message))
		require.Len(t, message.Content, 2)
		assert.Equal(t, "text", message.Content[0].Type)
		assert.Equal(t, "Let me look.", message.Content[0].GetText())
		assert.Equal(t, "tool_use", message.Content[1].Type)
		assert.Equal(t, "lookup", message.Content[1].Name)
	})
}

// An upstream error frame ends the answer: text still held goes out before
// it in a frame of its own, and the error frame reaches the client once, as
// it came apart from the public text that replaces connection details.
func TestOaiStreamHandlerToolCallTextTailReleaseBeforeAnErrorFrame(t *testing.T) {
	gin.SetMode(gin.TestMode)
	settings := decodeTailSettings(t, tailSettings)
	errorFrame := `{"error":{"message":"dial tcp backend.test:8080: i/o timeout","type":"server_error","code":"upstream_error"}}`
	got := runTailStream(t, types.RelayFormatOpenAI, "model-a", settings, false,
		tailRoleChunk, tailTextChunk(t, "Let me look.\n\n"+tailASCII), errorFrame)

	var errors, releases int
	for _, line := range got.lines {
		if strings.Contains(line, "server_error") {
			errors++
			assert.NotContains(t, line, "choices", "the error frame carries no released text")
			assert.NotContains(t, line, "backend.test")
			assert.Contains(t, line, "Network connection failed or server not responding")
		}
		if strings.Contains(line, `"choices"`) && strings.Contains(line, "function_calls") {
			releases++
			assert.NotContains(t, line, `"error"`, "the release carries nothing of the error frame")
		}
	}
	assert.Equal(t, 1, errors, "the upstream error frame is handed on once: %v", got.lines)
	assert.Equal(t, 1, releases, "the held text is released once: %v", got.lines)
	text, _, _ := deliveredText(t, got.lines)
	assert.Equal(t, "Let me look.\n\n"+tailASCII, text, "every byte of text reaches the client")
}
