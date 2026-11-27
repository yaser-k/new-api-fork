package openai

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relaykit/dto"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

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
