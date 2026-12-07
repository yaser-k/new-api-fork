package geminichat

import (
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/relaykit/dto"
	kitutil "github.com/QuantumNous/new-api/relaykit/relayconvert/kitutil"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// convertGeminiChatStream feeds upstream Gemini stream frames through one
// stream state and returns every chunk it emits, Finalize's included.
func convertGeminiChatStream(t *testing.T, frames []string) []*dto.ChatCompletionsStreamResponse {
	t.Helper()
	state := NewGeminiToChatStreamState("chatcmpl-test", 1)
	var chunks []*dto.ChatCompletionsStreamResponse
	for _, frame := range frames {
		var response dto.GeminiChatResponse
		require.NoError(t, kitutil.UnmarshalJsonStr(frame, &response))
		converted, err := state.ConvertChunk(&response, "gemini-test", nil)
		require.NoError(t, err)
		chunks = append(chunks, converted...)
	}
	final, err := state.Finalize("gemini-test")
	require.NoError(t, err)
	return append(chunks, final...)
}

// assertFinishReasonOnlyInTerminalChunk checks that no chunk carrying a tool
// call or text carries a finish_reason, and that exactly one chunk does: an
// empty-delta chunk after every payload chunk. A client may stop reading at
// the first finish_reason.
func assertFinishReasonOnlyInTerminalChunk(t *testing.T, chunks []*dto.ChatCompletionsStreamResponse, want string) {
	t.Helper()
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
			if choice.Delta.GetContentString() == "" && len(choice.Delta.ToolCalls) == 0 {
				continue
			}
			lastPayloadChunk = i
			assert.Emptyf(t, finishReason, "chunk %d carries a tool call or text and finish_reason %q before the stream has ended", i, finishReason)
		}
	}

	assert.Lenf(t, finishChunks, 1, "finish_reason must be sent in exactly one chunk; chunks carrying one: %v of %d", finishChunks, len(chunks))
	require.NotEmpty(t, finishChunks, "no chunk carries a finish_reason")
	terminalIndex := finishChunks[len(finishChunks)-1]
	terminal := chunks[terminalIndex]
	assert.Greaterf(t, terminalIndex, lastPayloadChunk, "the finish_reason chunk %d must come after the last payload chunk %d", terminalIndex, lastPayloadChunk)
	require.Len(t, terminal.Choices, 1)
	assert.Equalf(t, dto.ChatCompletionsStreamResponseChoiceDelta{}, terminal.Choices[0].Delta, "the finish_reason chunk %d must have an empty delta", terminalIndex)
	assert.Equal(t, want, *terminal.Choices[0].FinishReason)
}

func TestGeminiToChatStreamStateSendsNonStopFinishReasonInTerminalChunk(t *testing.T) {
	t.Parallel()

	chunks := convertGeminiChatStream(t, []string{
		`{"candidates":[{"content":{"role":"model","parts":[{"text":"The answer is"}]},"index":0}]}`,
		`{"candidates":[{"content":{"role":"model","parts":[{"text":" cut short"}]},"finishReason":"MAX_TOKENS","index":0}]}`,
	})

	var text strings.Builder
	for _, chunk := range chunks {
		for _, choice := range chunk.Choices {
			text.WriteString(choice.Delta.GetContentString())
		}
	}
	assert.Equal(t, "The answer is cut short", text.String())
	assertFinishReasonOnlyInTerminalChunk(t, chunks, types.FinishReasonLength)
}

func TestGeminiToChatStreamStateOmitsEmptyContentFromChunksWithoutText(t *testing.T) {
	t.Parallel()

	chunks := convertGeminiChatStream(t, []string{
		`{"candidates":[{"content":{"role":"model","parts":[{"functionCall":{"name":"get_weather","args":{"city":"Paris"}}}]},"index":0}]}`,
		`{"candidates":[{"content":{"role":"model","parts":[{"functionCall":{"name":"get_time","args":{"zone":"CET"}}}]},"index":0}]}`,
		`{"candidates":[{"content":{"role":"model"},"finishReason":"STOP","index":0}]}`,
	})

	var toolCalls []string
	for i, chunk := range chunks {
		for _, choice := range chunk.Choices {
			if choice.Delta.Content != nil {
				assert.NotEmptyf(t, *choice.Delta.Content, "chunk %d carries no text but an empty content string", i)
			}
			for _, call := range choice.Delta.ToolCalls {
				require.NotNil(t, call.Index, "chunk %d sends a tool call without an index", i)
				assert.Equal(t, len(toolCalls), *call.Index)
				toolCalls = append(toolCalls, call.Function.Name+call.Function.Arguments)
			}
		}
	}
	assert.Equal(t, []string{`get_weather{"city":"Paris"}`, `get_time{"zone":"CET"}`}, toolCalls)
	assertFinishReasonOnlyInTerminalChunk(t, chunks, types.FinishReasonToolCalls)
}
