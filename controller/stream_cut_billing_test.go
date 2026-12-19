package controller

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/config"
	"github.com/aws/aws-sdk-go-v2/aws/protocol/eventstream"
	"github.com/aws/aws-sdk-go-v2/aws/protocol/eventstream/eventstreamapi"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The gateway tests below send a Claude stream that the upstream cuts through
// the whole relay, from token check to settlement, for an Anthropic channel
// and for a Bedrock channel. A stream cut after output is billed once, for
// what reached the client, and the client is told once; a stream cut before
// any event is billed nothing on a channel that does not charge failures
// without output.

const (
	cutStreamModel      = "cut-billing"
	cutStreamUserQuota  = 100000
	cutStreamTokenQuota = 3000
)

var cutStreamClaudeEvents = []string{
	`{"type":"message_start","message":{"id":"msg_cut","type":"message","role":"assistant","model":"claude-test","content":[],"usage":{"input_tokens":100,"output_tokens":1}}}`,
	`{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`,
	`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"partial answer"}}`,
}

type cutStreamGateway struct {
	user     *model.User
	token    *model.Token
	url      string
	attempts atomic.Int32
}

// newCutStreamGateway serves /v1/messages and /v1/chat/completions through a
// single channel of channelType whose upstream sends events and then ends
// the response without the closing events.
func newCutStreamGateway(t *testing.T, channelType int, events []string) *cutStreamGateway {
	t.Helper()
	upstream := func(w http.ResponseWriter, r *http.Request) {
		if channelType == constant.ChannelTypeAws {
			assert.True(t, strings.HasSuffix(r.URL.Path, "/invoke-with-response-stream"), r.URL.Path)
			w.Header().Set("Content-Type", "application/vnd.amazon.eventstream")
			w.Header().Set("X-Amzn-Bedrock-Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			for _, event := range events {
				require.NoError(t, writeBedrockChunk(w, event))
			}
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		for _, event := range events {
			_, _ = fmt.Fprintf(w, "data: %s\n\n", event)
		}
	}
	return newRelayGateway(t, channelType, upstream, dto.ChannelOtherSettings{})
}

// newRelayGateway serves /v1/messages and /v1/chat/completions through a
// single channel of channelType, with other settings, whose upstream is
// handler. A Bedrock channel reaches handler through the relay's own client.
func newRelayGateway(t *testing.T, channelType int, handler http.HandlerFunc, other dto.ChannelOtherSettings) *cutStreamGateway {
	t.Helper()
	require.NoError(t, i18n.Init())
	user, token := setupResponsesWSRequestTest(t)
	previousTimeout := constant.StreamingTimeout
	constant.StreamingTimeout = 30
	previousBatch, previousLogs, previousCount, previousQuota := common.BatchUpdateEnabled, common.LogConsumeEnabled, constant.CountToken, common.QuotaPerUnit
	common.BatchUpdateEnabled, common.LogConsumeEnabled, constant.CountToken, common.QuotaPerUnit = false, true, false, 500000
	saved := map[string]string{}
	require.NoError(t, config.GlobalConfig.SaveToDB(func(key, value string) error {
		switch key {
		case "billing_setting.billing_mode", "billing_setting.billing_expr", "group_ratio_setting.group_ratio":
			saved[key] = value
		}
		return nil
	}))
	t.Cleanup(func() {
		constant.StreamingTimeout = previousTimeout
		common.BatchUpdateEnabled, common.LogConsumeEnabled, constant.CountToken, common.QuotaPerUnit = previousBatch, previousLogs, previousCount, previousQuota
		require.NoError(t, config.GlobalConfig.LoadFromDB(saved))
	})
	require.NoError(t, config.GlobalConfig.LoadFromDB(map[string]string{
		"billing_setting.billing_mode":    fmt.Sprintf(`{%q:"tiered_expr"}`, cutStreamModel),
		"billing_setting.billing_expr":    fmt.Sprintf(`{%q:"tier(\"base\", p * 2 + c * 20)"}`, cutStreamModel),
		"group_ratio_setting.group_ratio": `{"default":1}`,
	}))
	require.NoError(t, model.DB.AutoMigrate(&model.Channel{}, &model.Ability{}))
	require.NoError(t, model.LOG_DB.AutoMigrate(&model.Log{}))
	require.NoError(t, model.DB.Model(user).Updates(map[string]any{"quota": cutStreamUserQuota, "setting": `{"billing_preference":"wallet_only"}`}).Error)
	require.NoError(t, model.DB.Model(token).Update("remain_quota", cutStreamTokenQuota).Error)
	gateway := &cutStreamGateway{user: user, token: token}

	channel := &model.Channel{Name: "cut-stream-upstream", Status: common.ChannelStatusEnabled, Type: channelType, Group: "default", Models: cutStreamModel}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gateway.attempts.Add(1)
		handler(w, r)
	}))
	t.Cleanup(upstream.Close)
	upstreamModel := map[int]string{
		constant.ChannelTypeAnthropic: "claude-test",
		constant.ChannelTypeAws:       "claude-3-haiku-20240307",
		constant.ChannelTypeOpenAI:    "gpt-test",
	}[channelType]
	require.NotEmpty(t, upstreamModel, "no upstream for channel type %d", channelType)
	mapping := fmt.Sprintf(`{%q:%q}`, cutStreamModel, upstreamModel)
	channel.ModelMapping = &mapping
	if channelType == constant.ChannelTypeAws {
		routeBedrockTo(t, upstream)
		channel.Key = "access-key|secret-key|us-east-1"
	} else {
		channel.Key = "sk-upstream-test"
		channel.BaseURL = &upstream.URL
	}
	channel.SetOtherSettings(other)
	channel.SetSetting(dto.ChannelSettings{NoChargeEmptyFailure: true})
	require.NoError(t, model.DB.Create(channel).Error)
	require.NoError(t, model.DB.Create(&model.Ability{ChannelId: channel.Id, Model: cutStreamModel, Group: "default", Enabled: true}).Error)
	t.Cleanup(func() {
		require.NoError(t, model.LOG_DB.Where("token_id = ?", token.Id).Delete(&model.Log{}).Error)
		require.NoError(t, model.DB.Where("channel_id = ?", channel.Id).Delete(&model.Ability{}).Error)
		require.NoError(t, model.DB.Delete(channel).Error)
	})

	engine := gin.New()
	engine.POST("/v1/messages", middleware.TokenAuth(), middleware.Distribute(), func(c *gin.Context) {
		Relay(c, types.RelayFormatClaude)
	})
	engine.POST("/v1/chat/completions", middleware.TokenAuth(), middleware.Distribute(), func(c *gin.Context) {
		Relay(c, types.RelayFormatOpenAI)
	})
	server := httptest.NewServer(engine)
	t.Cleanup(server.Close)
	gateway.url = server.URL
	return gateway
}

// routeBedrockTo sends the relay's Bedrock requests to server. A channel
// without a proxy or transport options uses the shared direct client.
func routeBedrockTo(t *testing.T, server *httptest.Server) {
	t.Helper()
	client, err := service.GetHttpClientWithProxySettings("", dto.ChannelSettings{})
	require.NoError(t, err)
	target, err := url.Parse(server.URL)
	require.NoError(t, err)
	previous := client.Transport
	next := previous
	if next == nil {
		next = http.DefaultTransport
	}
	client.Transport = roundTripperFunc(func(request *http.Request) (*http.Response, error) {
		if strings.HasPrefix(request.URL.Host, "bedrock-runtime.") {
			request = request.Clone(request.Context())
			request.URL.Scheme, request.URL.Host, request.Host = target.Scheme, target.Host, target.Host
		}
		return next.RoundTrip(request)
	})
	t.Cleanup(func() { client.Transport = previous })
}

type roundTripperFunc func(*http.Request) (*http.Response, error)

func (f roundTripperFunc) RoundTrip(request *http.Request) (*http.Response, error) {
	return f(request)
}

func writeBedrockChunk(writer io.Writer, data string) error {
	payload, err := common.Marshal(struct {
		Bytes []byte `json:"bytes"`
	}{Bytes: []byte(data)})
	if err != nil {
		return err
	}
	if err := eventstream.NewEncoder().Encode(writer, eventstream.Message{
		Headers: eventstream.Headers{
			{Name: eventstreamapi.MessageTypeHeader, Value: eventstream.StringValue(eventstreamapi.EventMessageType)},
			{Name: eventstreamapi.EventTypeHeader, Value: eventstream.StringValue("chunk")},
			{Name: eventstreamapi.ContentTypeHeader, Value: eventstream.StringValue("application/json")},
		},
		Payload: payload,
	}); err != nil {
		return err
	}
	if flusher, ok := writer.(http.Flusher); ok {
		flusher.Flush()
	}
	return nil
}

func (gateway *cutStreamGateway) post(t *testing.T, path, body string) (int, string) {
	t.Helper()
	request, err := http.NewRequest(http.MethodPost, gateway.url+path, strings.NewReader(body))
	require.NoError(t, err)
	request.Header.Set("Authorization", "Bearer sk-"+gateway.token.Key)
	request.Header.Set("Content-Type", "application/json")
	response, err := (&http.Client{Timeout: 5 * time.Second}).Do(request)
	require.NoError(t, err)
	defer response.Body.Close()
	data, err := io.ReadAll(response.Body)
	require.NoError(t, err)
	return response.StatusCode, string(data)
}

func (gateway *cutStreamGateway) consumeLogs(t *testing.T) []model.Log {
	t.Helper()
	var logs []model.Log
	require.NoError(t, model.LOG_DB.Where("token_id = ? AND type = ?", gateway.token.Id, model.LogTypeConsume).Order("id").Find(&logs).Error)
	return logs
}

// assertCharged checks that the user and the token paid charged, no more and
// no less, once the settlement and any refund have run.
func (gateway *cutStreamGateway) assertCharged(t *testing.T, charged int) {
	t.Helper()
	require.EventuallyWithT(t, func(check *assert.CollectT) {
		var user model.User
		var token model.Token
		require.NoError(check, model.DB.First(&user, gateway.user.Id).Error)
		require.NoError(check, model.DB.First(&token, gateway.token.Id).Error)
		assert.Equal(check, cutStreamUserQuota-charged, user.Quota, "user quota")
		assert.Equal(check, charged, user.UsedQuota, "user used quota")
		assert.Equal(check, cutStreamTokenQuota-charged, token.RemainQuota, "token remaining quota")
		assert.Equal(check, charged, token.UsedQuota, "token used quota")
	}, 3*time.Second, 10*time.Millisecond)
}

var cutStreamRequests = []struct {
	name string
	path string
	body string
}{
	{"claude client", "/v1/messages", fmt.Sprintf(`{"model":%q,"max_tokens":32,"stream":true,"messages":[{"role":"user","content":"hello"}]}`, cutStreamModel)},
	{"openai client", "/v1/chat/completions", fmt.Sprintf(`{"model":%q,"max_tokens":32,"stream":true,"messages":[{"role":"user","content":"hello"}]}`, cutStreamModel)},
}

var cutStreamChannels = []struct {
	name string
	kind int
}{
	{"anthropic", constant.ChannelTypeAnthropic},
	{"bedrock", constant.ChannelTypeAws},
}

func TestCutStreamAfterOutputIsBilledOnceAndNamedOnce(t *testing.T) {
	for _, channel := range cutStreamChannels {
		for _, request := range cutStreamRequests {
			t.Run(channel.name+"/"+request.name, func(t *testing.T) {
				gateway := newCutStreamGateway(t, channel.kind, cutStreamClaudeEvents)
				status, body := gateway.post(t, request.path, request.body)

				require.Equal(t, http.StatusOK, status, body)
				assert.Equal(t, int32(1), gateway.attempts.Load(), "a stream that delivered output is not tried again")
				assert.Contains(t, body, "partial answer")
				assert.Equal(t, 1, strings.Count(body, `"stream_interrupted"`)+strings.Count(body, `"type":"api_error"`), "one interruption, named once:\n%s", body)
				if request.path == "/v1/messages" {
					assert.Equal(t, 1, strings.Count(body, "event: error\n"), body)
					assert.NotContains(t, body, "message_stop")
				} else {
					assert.Equal(t, 1, strings.Count(body, `data: {"error"`), body)
					assert.NotContains(t, body, `"prompt_tokens"`, "no usage chunk after the error")
				}

				logs := gateway.consumeLogs(t)
				require.Len(t, logs, 1, "billed once")
				assert.Equal(t, 100, logs[0].PromptTokens)
				assert.Greater(t, logs[0].CompletionTokens, 1, "the delivered text is billed, not only the token message_start reported")
				assert.Equal(t, (2*logs[0].PromptTokens+20*logs[0].CompletionTokens)/2, logs[0].Quota)
				gateway.assertCharged(t, logs[0].Quota)
			})
		}
	}
}

func TestCutStreamBeforeAnyEventBillsNothing(t *testing.T) {
	for _, channel := range cutStreamChannels {
		for _, request := range cutStreamRequests {
			t.Run(channel.name+"/"+request.name, func(t *testing.T) {
				gateway := newCutStreamGateway(t, channel.kind, nil)
				// Count the prompt, so a stream billed on the estimate shows.
				constant.CountToken = true
				status, body := gateway.post(t, request.path, request.body)

				assert.Equal(t, http.StatusBadGateway, status, body)
				assert.Equal(t, int32(1), gateway.attempts.Load())
				assert.Equal(t, 1, strings.Count(body, "The upstream ended the response without returning anything"), "one error, named once:\n%s", body)
				assert.NotContains(t, body, "stream_interrupted")
				assert.Empty(t, gateway.consumeLogs(t), "nothing is billed")
				gateway.assertCharged(t, 0)
			})
		}
	}
}

func sseUpstream(status int, events ...string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(status)
		for _, event := range events {
			_, _ = fmt.Fprintf(w, "data: %s\n\n", event)
		}
	}
}

func jsonUpstream(status int, body string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}
}

// The base keeps network details out of what a client reads and of what is
// stored. The channel options that rewrite an answer on its way out must not
// reopen that: response_drop_fields on a Claude answer forwarded as it came,
// and tool_call_text_tail_strip on an OpenAI stream.
func TestUpstreamNetworkErrorsStayPublicThroughAnswerFilters(t *testing.T) {
	const private = "dial tcp backend.test:8080: i/o timeout"
	const public = "Network connection failed or server not responding"
	claudeError := `{"type":"error","error":{"type":"overloaded_error","message":"` + private + `"}}`
	openAIError := `{"error":{"message":"` + private + `","type":"server_error","code":"upstream_error"}}`
	openAIText := `{"id":"chatcmpl-tail","object":"chat.completion.chunk","created":1,"model":"gpt-test","choices":[{"index":0,"delta":{"content":"partial answer<|end|>"},"finish_reason":null}]}`
	dropFields := dto.ChannelOtherSettings{ResponseDropFields: []string{"message.usage.service_tier"}}
	tailStrip := dto.ChannelOtherSettings{ToolCallTextTailStrip: map[string][]string{"gpt-test": {"<|end|>"}}}
	claudeStream := fmt.Sprintf(`{"model":%q,"max_tokens":32,"stream":true,"messages":[{"role":"user","content":"hello"}]}`, cutStreamModel)
	claudeAnswer := fmt.Sprintf(`{"model":%q,"max_tokens":32,"messages":[{"role":"user","content":"hello"}]}`, cutStreamModel)
	chatStream := fmt.Sprintf(`{"model":%q,"stream":true,"messages":[{"role":"user","content":"hello"}]}`, cutStreamModel)
	chatAnswer := fmt.Sprintf(`{"model":%q,"messages":[{"role":"user","content":"hello"}]}`, cutStreamModel)

	for _, tc := range []struct {
		name     string
		kind     int
		other    dto.ChannelOtherSettings
		path     string
		body     string
		upstream http.HandlerFunc
	}{
		{"drop fields/stream error after output", constant.ChannelTypeAnthropic, dropFields, "/v1/messages", claudeStream,
			sseUpstream(http.StatusOK, append(append([]string{}, cutStreamClaudeEvents...), claudeError)...)},
		{"drop fields/stream error before output", constant.ChannelTypeAnthropic, dropFields, "/v1/messages", claudeStream,
			sseUpstream(http.StatusOK, cutStreamClaudeEvents[0], claudeError)},
		{"drop fields/answer error", constant.ChannelTypeAnthropic, dropFields, "/v1/messages", claudeAnswer,
			jsonUpstream(529, claudeError)},
		{"tail strip/stream error after output", constant.ChannelTypeOpenAI, tailStrip, "/v1/chat/completions", chatStream,
			sseUpstream(http.StatusOK, openAIText, openAIError)},
		{"tail strip/stream error before output", constant.ChannelTypeOpenAI, tailStrip, "/v1/chat/completions", chatStream,
			sseUpstream(http.StatusOK, openAIError)},
		{"tail strip/answer error", constant.ChannelTypeOpenAI, tailStrip, "/v1/chat/completions", chatAnswer,
			jsonUpstream(http.StatusBadGateway, openAIError)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			gateway := newRelayGateway(t, tc.kind, tc.upstream, tc.other)
			_, body := gateway.post(t, tc.path, tc.body)

			assert.Contains(t, body, public)
			assert.NotContains(t, body, "backend.test")
			assert.NotContains(t, body, "8080")
			var logs []model.Log
			require.NoError(t, model.LOG_DB.Where("token_id = ?", gateway.token.Id).Find(&logs).Error)
			for _, log := range logs {
				assert.NotContains(t, log.Content+log.Other, "backend.test", "stored log type %d", log.Type)
			}
		})
	}
}

// An OpenAI-compatible channel cut after output: a Claude-format client gets
// the text the conversion held and one interruption, as an OpenAI-format
// client does, and the request is billed once. The answer is not failed as
// one that generated nothing.
func TestCutOpenAICompatibleStreamAfterOutputIsBilledOnceAndNamedOnce(t *testing.T) {
	chunk := func(delta string) string {
		return `{"id":"chatcmpl-cut","object":"chat.completion.chunk","created":1,"model":"gpt-test","choices":[{"index":0,"delta":` + delta + `,"finish_reason":null}]}`
	}
	for _, request := range cutStreamRequests {
		t.Run(request.name, func(t *testing.T) {
			gateway := newRelayGateway(t, constant.ChannelTypeOpenAI, sseUpstream(http.StatusOK,
				chunk(`{"role":"assistant","content":""}`), chunk(`{"content":"partial "}`), chunk(`{"content":"answer"}`)), dto.ChannelOtherSettings{})
			constant.CountToken = true
			status, body := gateway.post(t, request.path, request.body)

			require.Equal(t, http.StatusOK, status, body)
			assert.Equal(t, int32(1), gateway.attempts.Load(), "a stream that delivered output is not tried again")
			assert.Contains(t, body, "partial ")
			assert.Contains(t, body, "answer", "the frame the conversion held is delivered")
			assert.NotContains(t, body, "without generating any output")
			assert.Equal(t, 1, strings.Count(body, `"stream_interrupted"`)+strings.Count(body, `"type":"api_error"`), "one interruption, named once:\n%s", body)

			logs := gateway.consumeLogs(t)
			require.Len(t, logs, 1, "billed once")
			assert.Positive(t, logs[0].PromptTokens)
			assert.Equal(t, (2*logs[0].PromptTokens+20*logs[0].CompletionTokens)/2, logs[0].Quota)
			gateway.assertCharged(t, logs[0].Quota)
		})
	}
}
