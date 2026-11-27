package openai

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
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
