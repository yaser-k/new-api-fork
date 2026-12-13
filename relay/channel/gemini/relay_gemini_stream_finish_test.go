package gemini

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A client may stop reading at the first finish_reason, so payload chunks must
// not carry one: it is sent once, in an empty-delta chunk after all payload.
func TestGeminiChatStreamHandlerSendsFinishReasonOnlyInTerminalChunk(t *testing.T) {
	gin.SetMode(gin.TestMode)
	oldStreamingTimeout := constant.StreamingTimeout
	constant.StreamingTimeout = 300
	t.Cleanup(func() {
		constant.StreamingTimeout = oldStreamingTimeout
	})

	type toolCall struct {
		Name      string
		Arguments string
	}
	tests := []struct {
		name             string
		frames           []string
		wantFinishReason string
		wantText         string
		wantToolCalls    []toolCall
	}{
		{
			name: "two function calls in separate chunks then STOP",
			frames: []string{
				`{"candidates":[{"content":{"role":"model","parts":[{"functionCall":{"name":"get_weather","args":{"city":"Paris"}}}]},"index":0}]}`,
				`{"candidates":[{"content":{"role":"model","parts":[{"functionCall":{"name":"get_time","args":{"zone":"CET"}}}]},"index":0}]}`,
				`{"candidates":[{"content":{"role":"model"},"finishReason":"STOP","index":0}],"usageMetadata":{"promptTokenCount":12,"candidatesTokenCount":8,"totalTokenCount":20}}`,
			},
			wantFinishReason: constant.FinishReasonToolCalls,
			wantToolCalls: []toolCall{
				{Name: "get_weather", Arguments: `{"city":"Paris"}`},
				{Name: "get_time", Arguments: `{"zone":"CET"}`},
			},
		},
		{
			name: "MAX_TOKENS after text",
			frames: []string{
				`{"candidates":[{"content":{"role":"model","parts":[{"text":"The answer is"}]},"index":0}]}`,
				`{"candidates":[{"content":{"role":"model","parts":[{"text":" cut short"}]},"finishReason":"MAX_TOKENS","index":0}],"usageMetadata":{"promptTokenCount":12,"candidatesTokenCount":4,"totalTokenCount":16}}`,
			},
			wantFinishReason: constant.FinishReasonLength,
			wantText:         "The answer is cut short",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			recorder := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(recorder)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
			info := &relaycommon.RelayInfo{
				RelayFormat:     types.RelayFormatOpenAI,
				OriginModelName: "gemini-2.5-flash",
				ChannelMeta: &relaycommon.ChannelMeta{
					UpstreamModelName: "gemini-2.5-flash",
				},
			}
			var body strings.Builder
			for _, frame := range tt.frames {
				body.WriteString("data: " + frame + "\r\n\r\n")
			}
			resp := &http.Response{Body: io.NopCloser(bytes.NewReader([]byte(body.String())))}

			_, newAPIError := GeminiChatStreamHandler(c, info, resp)
			require.Nil(t, newAPIError)

			var chunks []dto.ChatCompletionsStreamResponse
			for line := range strings.SplitSeq(recorder.Body.String(), "\n") {
				payload, ok := strings.CutPrefix(strings.TrimSpace(line), "data: ")
				if !ok || payload == "[DONE]" {
					continue
				}
				var chunk dto.ChatCompletionsStreamResponse
				require.NoError(t, common.UnmarshalJsonStr(payload, &chunk), payload)
				chunks = append(chunks, chunk)
			}
			require.NotEmpty(t, chunks)

			var text strings.Builder
			var gotToolCalls []toolCall
			var finishChunks []int
			lastPayloadChunk := -1
			for i, chunk := range chunks {
				for _, choice := range chunk.Choices {
					finishReason := ""
					if choice.FinishReason != nil {
						finishReason = *choice.FinishReason
					}
					if finishReason != "" {
						finishChunks = append(finishChunks, i)
					}
					text.WriteString(choice.Delta.GetContentString())
					for _, call := range choice.Delta.ToolCalls {
						require.NotNil(t, call.Index, "chunk %d sends a tool call without an index", i)
						for len(gotToolCalls) <= *call.Index {
							gotToolCalls = append(gotToolCalls, toolCall{})
						}
						if call.Function.Name != "" {
							gotToolCalls[*call.Index].Name = call.Function.Name
						}
						gotToolCalls[*call.Index].Arguments += call.Function.Arguments
					}
					if choice.Delta.GetContentString() == "" && len(choice.Delta.ToolCalls) == 0 {
						continue
					}
					lastPayloadChunk = i
					assert.Emptyf(t, finishReason, "chunk %d carries a tool call or text and finish_reason %q before the stream has ended", i, finishReason)
				}
			}
			assert.Equal(t, tt.wantText, text.String())
			assert.Equal(t, tt.wantToolCalls, gotToolCalls)

			assert.Lenf(t, finishChunks, 1, "finish_reason must be sent in exactly one chunk; chunks carrying one: %v of %d", finishChunks, len(chunks))
			require.NotEmpty(t, finishChunks, "no chunk carries a finish_reason")
			terminalIndex := finishChunks[len(finishChunks)-1]
			terminal := chunks[terminalIndex]
			assert.Greaterf(t, terminalIndex, lastPayloadChunk, "the finish_reason chunk %d must come after the last payload chunk %d", terminalIndex, lastPayloadChunk)
			require.Len(t, terminal.Choices, 1)
			assert.Equalf(t, dto.ChatCompletionsStreamResponseChoiceDelta{}, terminal.Choices[0].Delta, "the finish_reason chunk %d must have an empty delta", terminalIndex)
			assert.Equal(t, tt.wantFinishReason, *terminal.Choices[0].FinishReason)
		})
	}
}
