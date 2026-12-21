package openai

import (
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/constant"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/operation_setting"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// interruptedOn is a channel's settings as stored with interrupted_answer
// on, next to another setting.
const interruptedOn = `{"allow_safety_identifier":true,"interrupted_answer":"error"}`

const interruptedPrompt = 100

// The upstream's answer frames: text, then the end the case gives it.
var (
	interruptedRole   = tailChunk(`{"role":"assistant","content":""}`, "")
	interruptedText1  = tailChunk(`{"content":"partial "}`, "")
	interruptedText2  = tailChunk(`{"content":"answer"}`, "")
	interruptedTool   = tailChunk(`{"tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"cut_lookup","arguments":"{}"}}]}`, "")
	interruptedFinish = tailChunk(`{}`, "stop")
	interruptedUsage  = tailUsageChunk
)

// fakeUpstream serves body once with the content type given and closes the
// connection, as an upstream does when it ends an answer.
func fakeUpstream(t *testing.T, contentType string, body string) *http.Response {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", contentType)
		w.Header().Set("Connection", "close")
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(server.Close)
	resp, err := http.Post(server.URL+"/v1/chat/completions", "application/json", strings.NewReader(`{}`))
	require.NoError(t, err)
	return resp
}

func sseBody(done bool, frames ...string) string {
	var body strings.Builder
	for _, frame := range frames {
		body.WriteString("data: " + frame + "\n\n")
	}
	if done {
		body.WriteString("data: [DONE]\n\n")
	}
	return body.String()
}

type interruptedRun struct {
	c        *gin.Context
	recorder *httptest.ResponseRecorder
	info     *relaycommon.RelayInfo
	usage    *dto.Usage
	apiErr   *types.NewAPIError
}

func newInterruptedRun(t *testing.T, format types.RelayFormat, rawSettings string, stream bool) interruptedRun {
	t.Helper()
	gin.SetMode(gin.TestMode)
	oldTimeout := constant.StreamingTimeout
	constant.StreamingTimeout = 30
	t.Cleanup(func() { constant.StreamingTimeout = oldTimeout })

	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	var settings dto.ChannelOtherSettings
	if rawSettings != "" {
		settings = decodeTailSettings(t, rawSettings)
	}
	info := &relaycommon.RelayInfo{
		ChannelMeta:        &relaycommon.ChannelMeta{UpstreamModelName: "model-a", ChannelOtherSettings: settings},
		IsStream:           stream,
		RelayFormat:        format,
		RelayMode:          relayconstant.RelayModeChatCompletions,
		ShouldIncludeUsage: true,
		DisablePing:        true,
	}
	info.SetEstimatePromptTokens(interruptedPrompt)
	if format == types.RelayFormatClaude {
		info.ClaudeConvertInfo = &relaycommon.ClaudeConvertInfo{LastMessagesType: relaycommon.LastMessageTypeNone}
	}
	return interruptedRun{c: c, recorder: recorder, info: info}
}

func runInterruptedStream(t *testing.T, format types.RelayFormat, rawSettings string, body string) interruptedRun {
	t.Helper()
	run := newInterruptedRun(t, format, rawSettings, true)
	run.usage, run.apiErr = OaiStreamHandler(run.c, run.info, fakeUpstream(t, "text/event-stream", body))
	return run
}

func runInterruptedBuffered(t *testing.T, rawSettings string, body string) interruptedRun {
	t.Helper()
	run := newInterruptedRun(t, types.RelayFormatOpenAI, rawSettings, false)
	run.usage, run.apiErr = OpenaiHandler(run.c, run.info, fakeUpstream(t, "application/json", body))
	return run
}

// interruptionFrames counts the frames that name the cut: the OpenAI-format
// stream_interrupted error, or the Claude-format error event.
func interruptionFrames(body string) int {
	return strings.Count(body, "upstream stream ended before the response completed")
}

// toolCalls is the count of a priced tool's calls the request is billed for.
func toolCalls(info *relaycommon.RelayInfo, name string) int {
	if info.ResponsesUsageInfo == nil || info.ResponsesUsageInfo.BuiltInTools[name] == nil {
		return 0
	}
	return info.ResponsesUsageInfo.BuiltInTools[name].CallCount
}

// logRow is the other info the request's consume log row stores.
func (r interruptedRun) logRow() string {
	return service.GenerateTextOtherInfo(r.c, r.info, 1, 1, 1, 0, 0, 0, 1).JSONString()
}

func TestInterruptedAnswerErrorBillsNothingForAStreamCutAfterOutput(t *testing.T) {
	operation_setting.SetToolPriceForTest("cut_lookup", 5)
	t.Cleanup(func() { operation_setting.DeleteToolPriceForTest("cut_lookup") })

	for _, format := range []types.RelayFormat{types.RelayFormatOpenAI, types.RelayFormatClaude} {
		t.Run(string(format), func(t *testing.T) {
			run := runInterruptedStream(t, format, interruptedOn, sseBody(false, interruptedRole, interruptedText1, interruptedText2, interruptedTool))
			require.Nil(t, run.apiErr)
			body := run.recorder.Body.String()

			// The client keeps what it received and learns once that the
			// answer was cut; a Claude-format client also gets the text the
			// conversion still held.
			assert.Contains(t, body, "partial ")
			assert.Contains(t, body, "answer")
			assert.Contains(t, body, "cut_lookup")
			assert.Equal(t, 1, interruptionFrames(body))
			if format == types.RelayFormatClaude {
				// message_start went out with the prompt estimate before the
				// cut; no closing message_delta reports the answer's usage.
				assert.NotContains(t, body, "message_delta")
				assert.NotContains(t, body, "message_stop")
			} else {
				assert.NotContains(t, body, `"usage"`, "no frame reports usage")
			}

			require.NotNil(t, run.usage)
			assert.Equal(t, dto.Usage{}, *run.usage, "nothing is billed")
			assert.Zero(t, toolCalls(run.info, "cut_lookup"), "no tool call surcharge either")
			assert.Contains(t, run.logRow(), interruptedAnswerNotCharged, "the log row says why")
		})
	}
}

// A stream without a single event belongs to the no-output switch, which
// interrupted_answer does not widen: with that switch off it is billed on the
// prompt estimate.
func TestInterruptedAnswerErrorLeavesAStreamWithoutEventsToTheNoOutputSwitch(t *testing.T) {
	run := runInterruptedStream(t, types.RelayFormatOpenAI, interruptedOn, "")
	require.Nil(t, run.apiErr)
	require.True(t, run.info.StreamStatus.EndedWithoutEvent())
	require.NotNil(t, run.usage)
	// review/stream-abort-billing already bills such a stream nothing; the
	// setting adds no reason of its own to the log row.
	assert.Zero(t, run.usage.TotalTokens)
	assert.NotContains(t, run.logRow(), interruptedAnswerNotCharged)
}

func TestInterruptedAnswerOffBillsACutStreamOnTheEstimate(t *testing.T) {
	run := runInterruptedStream(t, types.RelayFormatOpenAI, "", sseBody(false, interruptedRole, interruptedText1, interruptedText2))
	require.Nil(t, run.apiErr)
	body := run.recorder.Body.String()
	assert.Contains(t, body, "partial ")
	assert.Equal(t, 1, interruptionFrames(body))

	estimate := service.ResponseText2Usage(run.c, "partial answer", "model-a", interruptedPrompt)
	require.NotNil(t, run.usage)
	assert.Equal(t, estimate.PromptTokens, run.usage.PromptTokens)
	assert.Equal(t, estimate.CompletionTokens, run.usage.CompletionTokens)
	assert.Positive(t, run.usage.CompletionTokens)
	assert.NotContains(t, run.logRow(), interruptedAnswerNotCharged)
}

func TestInterruptedAnswerErrorBillsAFinishedStreamOnItsUsage(t *testing.T) {
	run := runInterruptedStream(t, types.RelayFormatOpenAI, interruptedOn, sseBody(true, interruptedRole, interruptedText1, interruptedText2, interruptedFinish, interruptedUsage))
	require.Nil(t, run.apiErr)
	body := run.recorder.Body.String()
	assert.Contains(t, body, "[DONE]")
	assert.Zero(t, interruptionFrames(body))

	require.NotNil(t, run.usage)
	assert.Equal(t, 10, run.usage.PromptTokens)
	assert.Equal(t, 5, run.usage.CompletionTokens)
	assert.Equal(t, 15, run.usage.TotalTokens)
	assert.NotContains(t, run.logRow(), interruptedAnswerNotCharged)
}

// bufferedAnswer is a buffered upstream answer of one choice per finish
// reason given ("" writes null), with usage only when one is given.
func bufferedAnswer(usage string, finishReasons ...string) string {
	choices := make([]string, 0, len(finishReasons))
	for i, reason := range finishReasons {
		finish := "null"
		if reason != "" {
			finish = `"` + reason + `"`
		}
		choices = append(choices, `{"index":`+strconv.Itoa(i)+`,"message":{"role":"assistant","content":"partial answer"},"logprobs":null,"finish_reason":`+finish+`}`)
	}
	answer := `{"id":"chatcmpl-b","object":"chat.completion","created":1,"model":"model-a","choices":[` + strings.Join(choices, ",") + `]`
	if usage != "" {
		answer += `,"usage":` + usage
	}
	return answer + `}`
}

func TestInterruptedAnswerErrorFailsABufferedAnswerThatNeverFinished(t *testing.T) {
	for name, body := range map[string]string{
		"one choice":          bufferedAnswer("", ""),
		"every choice":        bufferedAnswer("", "", ""),
		"usage of zero count": bufferedAnswer(`{"prompt_tokens":0,"completion_tokens":0,"total_tokens":0}`, ""),
	} {
		t.Run(name, func(t *testing.T) {
			run := runInterruptedBuffered(t, interruptedOn, body)
			require.NotNil(t, run.apiErr)
			assert.Nil(t, run.usage)
			assert.Equal(t, http.StatusBadGateway, run.apiErr.StatusCode)
			assert.Equal(t, types.ErrorCodeBadResponse, run.apiErr.GetErrorCode())
			assert.Equal(t, string(types.ErrorTypeUpstreamError), run.apiErr.ToOpenAIError().Type)
			assert.Equal(t, "upstream", service.RelayErrorSource(run.apiErr))
			assert.Equal(t, "retry", service.DecideRelayRetry(run.c, run.apiErr, 1).Action, "another channel can answer")
			assert.False(t, run.c.Writer.Written(), "nothing reaches the client")
			assert.Empty(t, run.recorder.Body.String())
		})
	}
}

func TestInterruptedAnswerErrorBillsAFinishedBufferedAnswerOnTheEstimate(t *testing.T) {
	for name, body := range map[string]string{
		"stop":                       bufferedAnswer("", "stop"),
		"one of two choices stopped": bufferedAnswer("", "", "stop"),
	} {
		t.Run(name, func(t *testing.T) {
			run := runInterruptedBuffered(t, interruptedOn, body)
			require.Nil(t, run.apiErr)
			assert.Contains(t, run.recorder.Body.String(), "partial answer")
			require.NotNil(t, run.usage)
			assert.Equal(t, interruptedPrompt, run.usage.PromptTokens)
			assert.Positive(t, run.usage.CompletionTokens)
		})
	}

	t.Run("no finish reason but the upstream's usage", func(t *testing.T) {
		run := runInterruptedBuffered(t, interruptedOn, bufferedAnswer(`{"prompt_tokens":10,"completion_tokens":5,"total_tokens":15}`, ""))
		require.Nil(t, run.apiErr)
		require.NotNil(t, run.usage)
		assert.Equal(t, 10, run.usage.PromptTokens)
		assert.Equal(t, 5, run.usage.CompletionTokens)
	})
}

func TestInterruptedAnswerOfAnotherShapeIsOff(t *testing.T) {
	for _, value := range []string{`true`, `1`, `{"mode":"error"}`, `["error"]`, `null`, `"Error"`, `"charge"`} {
		t.Run(value, func(t *testing.T) {
			raw := `{"allow_safety_identifier":true,"interrupted_answer":` + value + `}`
			settings := decodeTailSettings(t, raw)
			assert.True(t, settings.AllowSafetyIdentifier, "the channel's other settings still apply")
			assert.False(t, settings.FailsInterruptedAnswers())

			cut := runInterruptedStream(t, types.RelayFormatOpenAI, raw, sseBody(false, interruptedRole, interruptedText1, interruptedText2))
			require.Nil(t, cut.apiErr)
			require.NotNil(t, cut.usage)
			assert.Equal(t, interruptedPrompt, cut.usage.PromptTokens, "a cut stream is billed on the estimate")
			assert.Positive(t, cut.usage.CompletionTokens)

			unfinished := runInterruptedBuffered(t, raw, bufferedAnswer("", ""))
			require.Nil(t, unfinished.apiErr, "an unfinished buffered answer is billed")
			require.NotNil(t, unfinished.usage)
			assert.Equal(t, interruptedPrompt, unfinished.usage.PromptTokens)
		})
	}
}
