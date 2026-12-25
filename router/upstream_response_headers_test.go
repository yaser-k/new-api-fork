package router

import (
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/config"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// upstreamAnswerHeader is one header of the stand-in upstream's answer. Its
// value is one no other source produces, so a case can tell the upstream's
// header from one the gateway or its server sets under the same name: own
// marks the names the gateway answers with itself.
type upstreamAnswerHeader struct {
	name, value string
	own         bool
}

// upstreamAnswerHeaders is what an upstream's API, its proxy and its CDN put
// on an answer: the account behind it, that account's limits, the upstream's
// own ids and banners, a cookie and browser policy of its origin. The last
// name is one nobody could have put on a list of names to remove.
var upstreamAnswerHeaders = []upstreamAnswerHeader{
	{name: "Anthropic-Organization-Id", value: "upstream-organization-7301"},
	{name: "Anthropic-Ratelimit-Requests-Remaining", value: "7302"},
	{name: "Anthropic-Ratelimit-Tokens-Reset", value: "2001-02-03T04:05:06Z"},
	{name: "Request-Id", value: "req_upstream_7304"},
	{name: "X-Request-Id", value: "req_upstream_7305"},
	{name: "Openai-Organization", value: "upstream-organization-7306"},
	{name: "Openai-Processing-Ms", value: "7307"},
	{name: "Openai-Version", value: "2001-02-03"},
	{name: "X-Ratelimit-Remaining-Tokens", value: "7309"},
	{name: "X-Ratelimit-Limit-Requests", value: "7310"},
	{name: "Retry-After", value: "7311"},
	{name: "Cf-Ray", value: "7312abcdef-UPS"},
	{name: "Cf-Cache-Status", value: "UPSTREAM-7313"},
	{name: "Via", value: "1.1 upstream-proxy-7314"},
	{name: "Server", value: "upstream-server/7315"},
	{name: "X-Powered-By", value: "upstream-engine-7316"},
	{name: "X-New-Api-Version", value: "upstream-v7317", own: true},
	{name: "Set-Cookie", value: "upstream_session=7318; Domain=upstream.example; Path=/"},
	{name: "Access-Control-Allow-Origin", value: "https://upstream-7319.example", own: true},
	{name: "Strict-Transport-Security", value: "max-age=7320; includeSubDomains"},
	{name: "Alt-Svc", value: `h3=":7321"; ma=86400`},
	{name: "Date", value: "Sat, 03 Feb 2001 04:05:06 GMT", own: true},
	{name: "Cache-Control", value: "public, max-age=7323", own: true},
	{name: "X-Never-Listed-By-Anyone", value: "nobody-listed-7324"},
}

const (
	passThroughResponseHeadersOption = "global.pass_through_response_headers"
	upstreamOwnRequestID             = "upstream-request-id-7325"

	messagesBody   = `{"model":"` + relayTestModel + `","max_tokens":32,"messages":[{"role":"user","content":"hello there"}]}`
	messagesReply  = `{"id":"msg_1","type":"message","role":"assistant","model":"gpt-4o-mini","content":[{"type":"text","text":"hi"}],"stop_reason":"end_turn","stop_sequence":null,"usage":{"input_tokens":1000,"output_tokens":2000}}`
	messagesStream = "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"id\":\"msg_1\",\"type\":\"message\",\"role\":\"assistant\",\"model\":\"gpt-4o-mini\",\"content\":[],\"stop_reason\":null,\"stop_sequence\":null,\"usage\":{\"input_tokens\":1000,\"output_tokens\":1}}}\n\n" +
		"event: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"text\",\"text\":\"\"}}\n\n" +
		"event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"hi\"}}\n\n" +
		"event: content_block_stop\ndata: {\"type\":\"content_block_stop\",\"index\":0}\n\n" +
		"event: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"end_turn\",\"stop_sequence\":null},\"usage\":{\"output_tokens\":2000}}\n\n" +
		"event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n"

	responsesBody   = `{"model":"` + relayTestModel + `","input":"hello there"}`
	responsesReply  = `{"id":"resp_1","object":"response","created_at":1730000000,"status":"completed","model":"gpt-4o-mini","output":[{"type":"message","id":"msg_1","status":"completed","role":"assistant","content":[{"type":"output_text","text":"hi","annotations":[]}]}],"usage":{"input_tokens":1000,"output_tokens":2000,"total_tokens":3000}}`
	responsesStream = "event: response.created\ndata: {\"type\":\"response.created\",\"sequence_number\":0,\"response\":{\"id\":\"resp_1\",\"object\":\"response\",\"created_at\":1730000000,\"status\":\"in_progress\",\"model\":\"gpt-4o-mini\",\"output\":[]}}\n\n" +
		"event: response.output_text.delta\ndata: {\"type\":\"response.output_text.delta\",\"sequence_number\":1,\"item_id\":\"msg_1\",\"output_index\":0,\"content_index\":0,\"delta\":\"hi\"}\n\n" +
		"event: response.completed\ndata: {\"type\":\"response.completed\",\"sequence_number\":2,\"response\":" + responsesReply + "}\n\n"

	generateContentBody   = `{"contents":[{"role":"user","parts":[{"text":"hello there"}]}]}`
	generateContentReply  = `{"candidates":[{"content":{"role":"model","parts":[{"text":"hi"}]},"finishReason":"STOP","index":0}],"usageMetadata":{"promptTokenCount":1000,"candidatesTokenCount":2000,"totalTokenCount":3000},"modelVersion":"gpt-4o-mini"}`
	generateContentStream = "data: " + generateContentReply + "\n\n"

	speechBody       = `{"model":"` + relayTestModel + `","input":"hello there","voice":"alloy"}`
	speechStreamBody = `{"model":"` + relayTestModel + `","input":"hello there","voice":"alloy","stream_format":"sse"}`
	speechAudio      = "ID3\x03\x00\x00\x00\x00\x00\x0astand-in audio"
	speechStream     = "data: {\"type\":\"speech.audio.delta\",\"audio\":\"c3RhbmQtaW4=\"}\n\n" +
		"data: {\"type\":\"speech.audio.done\",\"usage\":{\"input_tokens\":1000,\"output_tokens\":2000,\"total_tokens\":3000}}\n\n"
	otherSpeechReply = `{"data":{"audio":"7374616e642d696e","status":2},"extra_info":{"usage_characters":11},"trace_id":"trace-1","base_resp":{"status_code":0,"status_msg":"success"}}`
)

// upstreamHeaderGateway is the relay harness behind what main.go puts in
// front of the relay routes, so that a client's answer carries the gateway's
// own request id and version beside whatever the relay copies.
type upstreamHeaderGateway struct {
	*relayHarness
	mu sync.Mutex
	// gatewayRequestID and upstreamRequestID are what the last request's
	// context held once its handler returned.
	gatewayRequestID, upstreamRequestID string
}

func newUpstreamHeaderGateway(t *testing.T) *upstreamHeaderGateway {
	t.Helper()
	gateway := &upstreamHeaderGateway{relayHarness: newRelayHarness(t)}
	engine := gin.New()
	engine.Use(func(c *gin.Context) {
		c.Next()
		gateway.mu.Lock()
		defer gateway.mu.Unlock()
		gateway.gatewayRequestID, gateway.upstreamRequestID = c.GetString(common.RequestIdKey), c.GetString(common.UpstreamRequestIdKey)
	})
	engine.Use(middleware.RequestId(), middleware.Version())
	SetRelayRouter(engine)
	SetTaskPluginProtocolRouter(engine)
	gateway.gateway = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gateway.active.Add(1)
		defer gateway.active.Add(-1)
		engine.ServeHTTP(w, r)
	}))
	t.Cleanup(gateway.gateway.Close)
	if common.OptionMap == nil {
		common.OptionMap = map[string]string{}
		t.Cleanup(func() { common.OptionMap = nil })
	}
	t.Cleanup(func() {
		require.NoError(t, config.GlobalConfig.LoadFromDB(map[string]string{passThroughResponseHeadersOption: ""}))
	})
	// The stand-in upstream answers every relayed format, each time with the
	// whole header set.
	gateway.answerWith(nil)
	return gateway
}

// answerWith makes the stand-in upstream send extra beside the header set.
func (g *upstreamHeaderGateway) answerWith(extra map[string]string) {
	g.upstream.respond = func(w http.ResponseWriter, _ int, request capturedRequest) {
		for _, header := range upstreamAnswerHeaders {
			w.Header().Set(header.name, header.value)
		}
		for name, value := range extra {
			w.Header().Set(name, value)
		}
		streamed := strings.Contains(request.Body, `"stream":true`) || strings.Contains(request.Body, `"stream_format":"sse"`) || strings.Contains(request.URL, "streamGenerateContent")
		contentType, body := "application/json", chatReply
		switch {
		case strings.Contains(request.URL, "/t2a_v2"):
			body = otherSpeechReply
		case strings.Contains(request.URL, "/audio/speech") && streamed:
			contentType, body = "text/event-stream", speechStream
		case strings.Contains(request.URL, "/audio/speech"):
			contentType, body = "audio/mpeg", speechAudio
		case strings.Contains(request.URL, "/messages") && streamed:
			contentType, body = "text/event-stream", messagesStream
		case strings.Contains(request.URL, "/messages"):
			body = messagesReply
		case strings.Contains(request.URL, "/responses") && streamed:
			contentType, body = "text/event-stream", responsesStream
		case strings.Contains(request.URL, "/responses"):
			body = responsesReply
		case strings.Contains(request.URL, "GenerateContent") && streamed:
			contentType, body = "text/event-stream", generateContentStream
		case strings.Contains(request.URL, "generateContent"):
			body = generateContentReply
		case streamed:
			contentType, body = "text/event-stream", chatStream
		}
		w.Header().Set("Content-Type", contentType)
		_, _ = io.WriteString(w, body)
	}
}

// serve makes a channel of channelType the only one.
func (g *upstreamHeaderGateway) serve(t *testing.T, channelType int) {
	t.Helper()
	g.install(t, g.newChannel(channelType, "sk-upstream"))
}

// ask sends one request as a browser-side client would, with an Origin, so
// that the gateway answers with its own CORS header.
func (g *upstreamHeaderGateway) ask(t *testing.T, path, body string) *http.Response {
	t.Helper()
	request, err := http.NewRequest(http.MethodPost, g.gateway.URL+path, strings.NewReader(body))
	require.NoError(t, err)
	request.Header.Set("Authorization", "Bearer "+relayTestToken)
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Origin", "https://client.example")
	response, err := http.DefaultClient.Do(request)
	require.NoError(t, err)
	received, err := io.ReadAll(response.Body)
	require.NoError(t, response.Body.Close())
	require.NoError(t, err)
	g.waitIdle(t)
	response.Body = io.NopCloser(strings.NewReader(string(received)))
	require.Equal(t, http.StatusOK, response.StatusCode, string(received))
	return response
}

func answerBody(t *testing.T, response *http.Response) string {
	t.Helper()
	body, err := io.ReadAll(response.Body)
	require.NoError(t, err)
	return string(body)
}

// setPassThroughResponseHeaders stores the option the way the options API
// does, on the running gateway.
func setPassThroughResponseHeaders(t *testing.T, value string) {
	t.Helper()
	require.NoError(t, model.UpdateOption(passThroughResponseHeadersOption, value))
}

// assertUpstreamHeadersWithheld checks, one named case for each header of the
// set, that the client's answer does not carry the upstream's. A name the
// gateway answers with itself may be there with the gateway's own value.
func assertUpstreamHeadersWithheld(t *testing.T, answer http.Header, passed ...string) {
	t.Helper()
	for _, header := range upstreamAnswerHeaders {
		t.Run(header.name, func(t *testing.T) {
			values := answer.Values(header.name)
			if slices.Contains(passed, header.name) {
				assert.Equal(t, []string{header.value}, values, "the option names this header")
				return
			}
			if header.own {
				assert.NotContains(t, strings.Join(values, "\n"), header.value, "the gateway's own header, never the upstream's")
				return
			}
			assert.Empty(t, values, "a header of the upstream's answer that no list names")
		})
	}
}

// A buffered answer reaches the client with what describes its body and
// nothing else of the upstream's: not the account behind it, not that
// account's limits, not the upstream's ids, banners, cookie or browser
// policy, and not a header nobody ever heard of.
func TestBufferedAnswerCarriesNoUpstreamHeader(t *testing.T) {
	gateway := newUpstreamHeaderGateway(t)
	gateway.serve(t, constant.ChannelTypeOpenAI)

	answer := gateway.ask(t, "/v1/chat/completions", relayTestBody)
	body := answerBody(t, answer)

	assertUpstreamHeadersWithheld(t, answer.Header)
	assert.Equal(t, "application/json", answer.Header.Get("Content-Type"), "the content type is the upstream's")
	assert.EqualValues(t, len(body), answer.ContentLength, "the content length is the body's")
	assert.Equal(t, "*", answer.Header.Get("Access-Control-Allow-Origin"), "the gateway's own CORS answer")
	assert.Equal(t, common.Version, answer.Header.Get("X-New-Api-Version"), "the gateway's own version")
}

// The gateway's request id header is never the upstream's: the client reads
// the gateway's id, and the upstream's stays in the request's context for
// the logs.
func TestUpstreamRequestIDStaysInTheRequestContext(t *testing.T) {
	gateway := newUpstreamHeaderGateway(t)
	gateway.serve(t, constant.ChannelTypeOpenAI)
	gateway.answerWith(map[string]string{common.RequestIdKey: upstreamOwnRequestID})

	answer := gateway.ask(t, "/v1/chat/completions", relayTestBody)

	gateway.mu.Lock()
	gatewayID, upstreamID := gateway.gatewayRequestID, gateway.upstreamRequestID
	gateway.mu.Unlock()
	require.NotEmpty(t, gatewayID)
	assert.Equal(t, []string{gatewayID}, answer.Header.Values(common.RequestIdKey))
	assert.Equal(t, upstreamOwnRequestID, upstreamID)
}

// What describes the body goes with it.
func TestBufferedAnswerKeepsTheHeadersOfItsBody(t *testing.T) {
	gateway := newUpstreamHeaderGateway(t)
	gateway.serve(t, constant.ChannelTypeOpenAI)
	described := map[string]string{
		"Content-Encoding":    "identity",
		"Content-Language":    "en",
		"Content-Disposition": `inline; filename="answer.json"`,
	}
	gateway.answerWith(described)

	answer := gateway.ask(t, "/v1/chat/completions", relayTestBody)

	for name, value := range described {
		assert.Equal(t, []string{value}, answer.Header.Values(name), name)
	}
	assert.Equal(t, "application/json", answer.Header.Get("Content-Type"))
}

// One option widens the list, by name or by the beginning of a name, and a
// change to it acts on the next answer.
func TestPassThroughResponseHeadersOption(t *testing.T) {
	gateway := newUpstreamHeaderGateway(t)
	gateway.serve(t, constant.ChannelTypeOpenAI)
	gateway.answerWith(map[string]string{common.RequestIdKey: upstreamOwnRequestID})

	t.Run("one name", func(t *testing.T) {
		setPassThroughResponseHeaders(t, "Openai-Processing-Ms")
		assertUpstreamHeadersWithheld(t, gateway.ask(t, "/v1/chat/completions", relayTestBody).Header, "Openai-Processing-Ms")
	})
	t.Run("the beginning of a name", func(t *testing.T) {
		setPassThroughResponseHeaders(t, "x-ratelimit-*")
		assertUpstreamHeadersWithheld(t, gateway.ask(t, "/v1/chat/completions", relayTestBody).Header, "X-Ratelimit-Remaining-Tokens", "X-Ratelimit-Limit-Requests")
	})
	t.Run("another case and spaces around the entries", func(t *testing.T) {
		setPassThroughResponseHeaders(t, "  OPENAI-processing-MS ,, X-RATELIMIT-* \n cf-ray ")
		assertUpstreamHeadersWithheld(t, gateway.ask(t, "/v1/chat/completions", relayTestBody).Header, "Openai-Processing-Ms", "X-Ratelimit-Remaining-Tokens", "X-Ratelimit-Limit-Requests", "Cf-Ray")
	})
	t.Run("every header", func(t *testing.T) {
		setPassThroughResponseHeaders(t, "*")
		answer := gateway.ask(t, "/v1/chat/completions", relayTestBody)
		body := answerBody(t, answer)
		every := make([]string, 0, len(upstreamAnswerHeaders))
		for _, header := range upstreamAnswerHeaders {
			every = append(every, header.name)
		}
		assertUpstreamHeadersWithheld(t, answer.Header, every...)
		assert.EqualValues(t, len(body), answer.ContentLength, "the content length stays the gateway's")
		gateway.mu.Lock()
		gatewayID := gateway.gatewayRequestID
		gateway.mu.Unlock()
		assert.Equal(t, []string{gatewayID}, answer.Header.Values(common.RequestIdKey), "the request id stays the gateway's")
	})
	t.Run("emptied again", func(t *testing.T) {
		setPassThroughResponseHeaders(t, "x-ratelimit-*")
		setPassThroughResponseHeaders(t, "")
		assertUpstreamHeadersWithheld(t, gateway.ask(t, "/v1/chat/completions", relayTestBody).Header)
	})
}

// The speech handler copies the upstream's headers itself: the content type
// of the audio goes through, and a streamed answer still tells a proxy in
// front that it is an event stream, not to be cached or buffered.
func TestSpeechAnswerCarriesNoUpstreamHeader(t *testing.T) {
	gateway := newUpstreamHeaderGateway(t)
	gateway.serve(t, constant.ChannelTypeOpenAI)

	t.Run("audio", func(t *testing.T) {
		answer := gateway.ask(t, "/v1/audio/speech", speechBody)
		assertUpstreamHeadersWithheld(t, answer.Header)
		assert.Equal(t, "audio/mpeg", answer.Header.Get("Content-Type"))
		assert.Equal(t, speechAudio, answerBody(t, answer))
	})
	t.Run("event stream", func(t *testing.T) {
		answer := gateway.ask(t, "/v1/audio/speech", speechStreamBody)
		assertUpstreamHeadersWithheld(t, answer.Header)
		assert.Equal(t, "text/event-stream", answer.Header.Get("Content-Type"))
		assert.Equal(t, "no-cache", answer.Header.Get("Cache-Control"))
		assert.Equal(t, "no", answer.Header.Get("X-Accel-Buffering"))
		assert.Contains(t, answerBody(t, answer), "speech.audio.done")
	})
}

// The other speech adaptor answers with audio it decoded itself.
func TestOtherSpeechAdaptorCarriesNoUpstreamHeader(t *testing.T) {
	gateway := newUpstreamHeaderGateway(t)
	gateway.serve(t, constant.ChannelTypeMiniMax)

	answer := gateway.ask(t, "/v1/audio/speech", speechBody)

	assertUpstreamHeadersWithheld(t, answer.Header)
	assert.Equal(t, "audio/mpeg", answer.Header.Get("Content-Type"))
	assert.Equal(t, "stand-in", answerBody(t, answer))
}

// A stream passes on the two headers a Codex client reads from the upstream,
// and nothing else of the upstream's.
func TestStreamKeepsTheCodexHeaders(t *testing.T) {
	gateway := newUpstreamHeaderGateway(t)
	gateway.serve(t, constant.ChannelTypeOpenAI)
	gateway.answerWith(map[string]string{"X-Reasoning-Included": "true", "X-Codex-Turn-State": "turn-state-7326"})

	answer := gateway.ask(t, "/v1/responses", strings.Replace(responsesBody, `"input"`, `"stream":true,"input"`, 1))

	assert.Equal(t, []string{"true"}, answer.Header.Values("X-Reasoning-Included"))
	assert.Equal(t, []string{"turn-state-7326"}, answer.Header.Values("X-Codex-Turn-State"))
	assertUpstreamHeadersWithheld(t, answer.Header)
}

// Every relayed format answers without the upstream's headers, buffered and
// streamed, and with the body it had before: a stream never copied them, a
// buffered answer copied all of them.
func TestRelayedFormatsCarryNoUpstreamHeader(t *testing.T) {
	stream := func(body string) string { return strings.Replace(body, `{`, `{"stream":true,`, 1) }
	for name, tc := range map[string]struct {
		channelType      int
		path, body, want string
		eventStream      bool
	}{
		"chat completion":  {channelType: constant.ChannelTypeOpenAI, path: "/v1/chat/completions", body: relayTestBody, want: chatReply},
		"messages":         {channelType: constant.ChannelTypeAnthropic, path: "/v1/messages", body: messagesBody, want: messagesReply},
		"responses":        {channelType: constant.ChannelTypeOpenAI, path: "/v1/responses", body: responsesBody, want: responsesReply},
		"generate content": {channelType: constant.ChannelTypeGemini, path: "/v1beta/models/" + relayTestModel + ":generateContent", body: generateContentBody, want: generateContentReply},

		"chat completion stream": {channelType: constant.ChannelTypeOpenAI, path: "/v1/chat/completions", body: stream(relayTestBody), want: chatStream, eventStream: true},
		// The gateway completes the usage of the closing event itself.
		"messages stream": {channelType: constant.ChannelTypeAnthropic, path: "/v1/messages", body: stream(messagesBody), eventStream: true,
			want: strings.Replace(messagesStream, `"usage":{"output_tokens":2000}`, `"usage":{"output_tokens":2000,"input_tokens":1000}`, 1)},
		"responses stream": {channelType: constant.ChannelTypeOpenAI, path: "/v1/responses", body: stream(responsesBody), want: responsesStream, eventStream: true},
		"generate content stream": {channelType: constant.ChannelTypeGemini, path: "/v1beta/models/" + relayTestModel + ":streamGenerateContent?alt=sse", body: generateContentBody,
			want: generateContentStream, eventStream: true},
	} {
		t.Run(name, func(t *testing.T) {
			gateway := newUpstreamHeaderGateway(t)
			gateway.serve(t, tc.channelType)

			answer := gateway.ask(t, tc.path, tc.body)

			assertUpstreamHeadersWithheld(t, answer.Header)
			assert.Equal(t, tc.want, answerBody(t, answer))
			if tc.eventStream {
				assert.Equal(t, "text/event-stream", answer.Header.Get("Content-Type"))
				assert.Equal(t, "no-cache", answer.Header.Get("Cache-Control"))
				return
			}
			assert.Equal(t, "application/json", answer.Header.Get("Content-Type"))
			assert.EqualValues(t, len(tc.want), answer.ContentLength)
		})
	}
}

// A provider plugin hands the host a response that still carries the
// upstream's headers beside the content type of its own conversion; the host
// writes it by the same rule.
func TestProviderPluginAnswerCarriesNoUpstreamHeader(t *testing.T) {
	for name, tc := range map[string]struct {
		body, contentType, want string
	}{
		"converted body":   {body: relayTestBody, contentType: "application/json", want: `"content":"hi"`},
		"converted stream": {body: strings.Replace(relayTestBody, `{`, `{"stream":true,`, 1), contentType: "text/event-stream", want: "data: [DONE]"},
	} {
		t.Run(name, func(t *testing.T) {
			gateway := newUpstreamHeaderGateway(t)
			registerRelayPlugin(t, strings.ReplaceAll(convertingPlugin, "%KEY%", "relay-answer-headers"))
			gateway.install(t, gateway.pluginChannel("relay-answer-headers", "sk-upstream"))
			gateway.upstream.respond = func(w http.ResponseWriter, _ int, _ capturedRequest) {
				for _, header := range upstreamAnswerHeaders {
					w.Header().Set(header.name, header.value)
				}
				w.Header().Set("Content-Type", tc.contentType)
				if tc.contentType == "text/event-stream" {
					_, _ = io.WriteString(w, "data: {\"text\":\"hi\"}\n\n")
					return
				}
				_, _ = io.WriteString(w, `{"text":"hi","input":1000,"output":2000}`)
			}

			answer := gateway.ask(t, "/v1/chat/completions", tc.body)

			assertUpstreamHeadersWithheld(t, answer.Header)
			assert.True(t, strings.HasPrefix(answer.Header.Get("Content-Type"), tc.contentType), answer.Header.Get("Content-Type"))
			assert.Contains(t, answerBody(t, answer), tc.want)
		})
	}
}
