package relay

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relay/channel/claude"
	"github.com/QuantumNous/new-api/relay/channel/gemini"
	"github.com/QuantumNous/new-api/relay/channel/openai"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/model_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

// The client asks for answerAsked, the channel maps it to answerMapped and the
// upstream declares answerDeclared in its answers.
const (
	answerAsked    = "public-name-x"
	answerMapped   = "vendor.model-x-v1:0"
	answerDeclared = "model-x-20260101"

	answerOptionKey = "global.answer_requested_model_name"
	// answerGolden holds what every route of answerRoutes answered before the
	// option existed. ANSWER_MODEL_GOLDEN=update writes it anew, which is only
	// right on a tree where the option changes nothing.
	answerGolden = "testdata/answer_requested_model.golden"
)

type answerHandler func(*gin.Context, *relaycommon.RelayInfo, *http.Response) (*dto.Usage, *types.NewAPIError)

type answerRoute struct {
	name   string
	path   string
	client types.RelayFormat
	mode   int
	stream bool
	// answer is the upstream's answer when it declares the given name. Only
	// the member that declares the answer's model follows the name: the text,
	// the tool arguments and the nested members always hold answerDeclared.
	answer func(name string) string
	handle answerHandler
	// forwarded: the client gets the upstream's own bytes. Otherwise the
	// gateway builds the answer, stamped with its clock and its own ids.
	forwarded bool
	// members is how many members declare the answer's model in what the
	// client gets.
	members int
}

func setAnswerRequestedModelName(t testing.TB, on bool) {
	t.Helper()
	settings := model_setting.GetGlobalSettings()
	old := settings.AnswerRequestedModelName
	settings.AnswerRequestedModelName = on
	t.Cleanup(func() { settings.AnswerRequestedModelName = old })
}

// answerContext is a request the distributor has passed: the context holds the
// name the client asked for and the channel's model mapping.
func answerContext(t testing.TB, path, asked string) (*gin.Context, *httptest.ResponseRecorder) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, path, nil)
	c.Set(common.RequestIdKey, "answer-model-test")
	if asked != "" {
		common.SetContextKey(c, constant.ContextKeyOriginalModel, asked)
	}
	c.Set("model_mapping", `{"`+answerAsked+`":"`+answerMapped+`"}`)
	return c, recorder
}

// relayAnswerRoute gives the route's handler the upstream's answer, declared
// under the given name, for a client that asked for asked.
func relayAnswerRoute(t *testing.T, route answerRoute, on bool, asked, declared string) (string, *relaycommon.RelayInfo, *dto.Usage) {
	t.Helper()
	oldTimeout := constant.StreamingTimeout
	constant.StreamingTimeout = 30
	t.Cleanup(func() { constant.StreamingTimeout = oldTimeout })
	setAnswerRequestedModelName(t, on)

	c, recorder := answerContext(t, route.path, asked)
	info := &relaycommon.RelayInfo{
		OriginModelName: asked, IsStream: route.stream, RelayFormat: route.client, RelayMode: route.mode,
		ShouldIncludeUsage: true, DisablePing: true,
		ClaudeConvertInfo: &relaycommon.ClaudeConvertInfo{LastMessagesType: relaycommon.LastMessageTypeNone},
	}
	info.InitChannelMeta(c)
	require.NoError(t, helper.ModelMappedHelper(c, info, &dto.GeneralOpenAIRequest{Model: asked}))
	require.Equal(t, answerMapped, info.UpstreamModelName, "the channel's mapping names what goes upstream")
	require.Equal(t, asked, info.OriginModelName, "the mapping leaves the client's name alone")

	resp := &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(route.answer(declared)))}
	if route.stream {
		resp.Header.Set("Content-Type", "text/event-stream")
	}
	usage, apiErr := route.handle(c, info, resp)
	require.Nil(t, apiErr)
	require.NotNil(t, usage)
	client := recorder.Body.String()
	if !route.forwarded {
		client = answerUnstamped(client)
	}
	return client, info, usage
}

var (
	// answerStamps are what differs between two runs of an answer the gateway
	// builds: its clock and the ids it draws.
	answerStamps = regexp.MustCompile(`"(created|created_at)":\d+|call_[0-9a-f]{32}`)
	// answerMembers finds the members that declare the answer's model in the
	// answers of answerRoutes. None of them opens its object there, which is
	// what tells them from the nested members the answers also hold.
	answerMembers = regexp.MustCompile(`(, ?"(?:model|modelVersion)":)"(?:` + regexp.QuoteMeta(answerDeclared) + `|` + regexp.QuoteMeta(answerMapped) + `)"`)
)

func answerUnstamped(client string) string {
	return answerStamps.ReplaceAllStringFunc(client, func(stamp string) string {
		if strings.HasPrefix(stamp, "call_") {
			return "call_0"
		}
		return stamp[:strings.IndexByte(stamp, ':')+1] + "0"
	})
}

// answerNamed is the answer with every member that declares its model holding
// name, and how many members that is.
func answerNamed(client, name string) (string, int) {
	count := len(answerMembers.FindAllString(client, -1))
	return answerMembers.ReplaceAllString(client, `${1}"`+name+`"`), count
}

func readAnswerGolden(t *testing.T) map[string]string {
	t.Helper()
	data, err := os.ReadFile(answerGolden)
	require.NoError(t, err)
	golden := make(map[string]string)
	// Every section ends with the line break that closes it.
	for _, section := range strings.Split(strings.TrimSuffix(strings.TrimPrefix(string(data), "=== "), "\n"), "\n=== ") {
		name, client, found := strings.Cut(section, "\n")
		require.True(t, found, section)
		golden[name] = client
	}
	return golden
}

func claudeFirst(handle func(*gin.Context, *http.Response, *relaycommon.RelayInfo) (*dto.Usage, *types.NewAPIError)) answerHandler {
	return func(c *gin.Context, info *relaycommon.RelayInfo, resp *http.Response) (*dto.Usage, *types.NewAPIError) {
		return handle(c, resp, info)
	}
}

func answerSSE(frames ...string) string {
	return "data: " + strings.Join(frames, "\n\ndata: ") + "\n\n"
}

// The upstream's answers. Each holds the name it declares once per frame, and
// answerDeclared again where no member declares the answer's model: as text,
// as a tool's arguments and as a member of a nested object. The spacing and
// the escapes are the upstream's own.

func answerChatBody(name string) string {
	return `{"id":"chatcmpl-u1","object":"chat.completion","created":1767225600,"model":"` + name + `", "choices":[{"index":0,"message":{"role":"assistant","content":"\"model\":\"` + answerDeclared + `\"","tool_calls":[{"id":"call_1","type":"function","function":{"name":"lookup","arguments":"{\"model\":\"` + answerDeclared + `\"}"}}]},"logprobs":null,"finish_reason":"tool_calls"}],"usage":{"prompt_tokens":10,"completion_tokens":5,"total_tokens":15},"x_latency_ms" : 12.50,"provider":{"model":"` + answerDeclared + `"}}`
}

func answerChatFrames(name string) []string {
	head := `{"id":"chatcmpl-u1","object":"chat.completion.chunk","created":1767225600,"model":"` + name + `"`
	return []string{
		head + `,"system_fingerprint":"fp_1","choices":[{"index":0,"delta":{"role":"assistant","content":""},"logprobs":null,"finish_reason":null}]}`,
		head + `, "choices":[{"index":0,"delta":{"content":"Hel\u006co"},"finish_reason":null}],"x_latency_ms" : 12.50}`,
		`{"provider":{"model":"` + answerDeclared + `"},` + head[1:] + `,"choices":[{"index":0,"delta":{"content":"\"model\":\"` + answerDeclared + `\""},"finish_reason":null}]}`,
		head + `,"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"lookup","arguments":"{\"model\":\"` + answerDeclared + `\"}"}}]},"finish_reason":null}]}`,
		head + `,"choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}`,
		head + `,"choices":[],"usage":{"prompt_tokens":10,"completion_tokens":5,"total_tokens":15}}`,
	}
}

func answerChatStream(name string) string {
	return answerSSE(append(answerChatFrames(name), "[DONE]")...)
}

func answerMessagesBody(name string) string {
	return `{"id":"msg_u1","type":"message","role":"assistant","model":"` + name + `","content":[{"type":"text","text":"\"model\":\"` + answerDeclared + `\""},{"type":"tool_use","id":"toolu_1","name":"lookup","input":{"model":"` + answerDeclared + `"}}],"stop_reason":"tool_use","stop_sequence":null,"usage":{"input_tokens":10,"output_tokens":5}, "x_latency_ms" : 12.50}`
}

func answerMessagesStream(name string) string {
	return answerSSE(
		`{"type":"message_start","message":{"id":"msg_u1","type":"message","role":"assistant","model":"`+name+`","content":[],"stop_reason":null,"stop_sequence":null,"usage":{"input_tokens":10,"output_tokens":1}}}`,
		`{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"\"model\":\"`+answerDeclared+`\""}}`,
		`{"type":"content_block_stop","index":0}`,
		`{"type":"content_block_start","index":1,"content_block":{"type":"tool_use","id":"toolu_1","name":"lookup","input":{}}}`,
		`{"type":"content_block_delta","index":1,"delta":{"type":"input_json_delta","partial_json":"{\"model\":\"`+answerDeclared+`\"}"}}`,
		`{"type":"content_block_stop","index":1}`,
		`{"type":"message_delta","delta":{"stop_reason":"tool_use","stop_sequence":null},"usage":{"input_tokens":10,"output_tokens":5}}`,
		`{"type":"message_stop"}`,
	)
}

func answerResponsesBody(name string) string {
	return `{"id":"resp_u1","object":"response","created_at":1767225600,"status":"completed","model":"` + name + `","output":[{"type":"message","id":"msg_1","status":"completed","role":"assistant","content":[{"type":"output_text","text":"\"model\":\"` + answerDeclared + `\"","annotations":[]}]},{"type":"function_call","id":"fc_1","call_id":"call_1","name":"lookup","arguments":"{\"model\":\"` + answerDeclared + `\"}","status":"completed"}],"usage":{"input_tokens":10,"output_tokens":5,"total_tokens":15}, "x_latency_ms" : 12.50}`
}

func answerResponsesFrames(name string) []string {
	return []string{
		`{"type":"response.created","sequence_number":0,"response":{"id":"resp_u1","object":"response","created_at":1767225600,"status":"in_progress","model":"` + name + `","output":[]}}`,
		`{"type":"response.in_progress","sequence_number":1,"response":{"id":"resp_u1","object":"response","created_at":1767225600,"status":"in_progress","model":"` + name + `","output":[]}}`,
		`{"type":"response.output_item.added","sequence_number":2,"output_index":0,"item":{"type":"message","id":"msg_1","status":"in_progress","role":"assistant","content":[]}}`,
		`{"type":"response.output_text.delta","sequence_number":3,"item_id":"msg_1","output_index":0,"content_index":0,"delta":"\"model\":\"` + answerDeclared + `\""}`,
		`{"type":"response.output_item.done","sequence_number":4,"output_index":1,"item":{"type":"function_call","id":"fc_1","call_id":"call_1","name":"lookup","arguments":"{\"model\":\"` + answerDeclared + `\"}","status":"completed"}}`,
		`{"type":"response.completed","sequence_number":5,"response":` + answerResponsesBody(name) + `}`,
	}
}

func answerResponsesStream(name string) string {
	return answerSSE(answerResponsesFrames(name)...)
}

func answerCompactBody(name string) string {
	return `{"id":"cmp_u1","object":"response.compaction","created_at":1767225600,"model":"` + name + `","output":[{"type":"compaction","encrypted_content":"abc"}],"usage":{"input_tokens":10,"output_tokens":5,"total_tokens":15}, "x_latency_ms" : 12.50}`
}

func answerGenerateContentBody(name string) string {
	return `{"candidates":[{"content":{"role":"model","parts":[{"text":"\"modelVersion\":\"` + answerDeclared + `\""},{"functionCall":{"name":"lookup","args":{"modelVersion":"` + answerDeclared + `"}}}]},"finishReason":"STOP","index":0}],"usageMetadata":{"promptTokenCount":10,"candidatesTokenCount":5,"totalTokenCount":15}, "modelVersion":"` + name + `","responseId":"r1"}`
}

func answerGenerateContentStream(name string) string {
	return answerSSE(
		`{"candidates":[{"content":{"role":"model","parts":[{"text":"\"modelVersion\":\"`+answerDeclared+`\""}]},"index":0}],"modelVersion":"`+name+`","responseId":"r1"}`,
		`{"candidates":[{"content":{"role":"model","parts":[{"functionCall":{"name":"lookup","args":{"modelVersion":"`+answerDeclared+`"}}}]},"finishReason":"STOP","index":0}],"usageMetadata":{"promptTokenCount":10,"candidatesTokenCount":5,"totalTokenCount":15}, "modelVersion":"`+name+`","responseId":"r1"}`,
	)
}

func answerEmbeddingsBody(name string) string {
	return `{"object":"list","data":[{"object":"embedding","index":0,"embedding":[0.125,-0.5]}],"model":"` + name + `","usage":{"prompt_tokens":3,"total_tokens":3}, "x_latency_ms" : 12.50}`
}

var answerRoutes = []answerRoute{
	{name: "chat completions, buffered", path: "/v1/chat/completions", client: types.RelayFormatOpenAI, mode: relayconstant.RelayModeChatCompletions,
		answer: answerChatBody, handle: openai.OpenaiHandler, forwarded: true, members: 1},
	{name: "chat completions, streamed", path: "/v1/chat/completions", client: types.RelayFormatOpenAI, mode: relayconstant.RelayModeChatCompletions, stream: true,
		answer: answerChatStream, handle: openai.OaiStreamHandler, forwarded: true, members: 6},
	{name: "embeddings", path: "/v1/embeddings", client: types.RelayFormatEmbedding, mode: relayconstant.RelayModeEmbeddings,
		answer: answerEmbeddingsBody, handle: openai.OpenaiHandler, forwarded: true, members: 1},
	{name: "messages, buffered", path: "/v1/messages", client: types.RelayFormatClaude, mode: relayconstant.RelayModeChatCompletions,
		answer: answerMessagesBody, handle: claudeFirst(claude.ClaudeHandler), forwarded: true, members: 1},
	{name: "messages, streamed", path: "/v1/messages", client: types.RelayFormatClaude, mode: relayconstant.RelayModeChatCompletions, stream: true,
		answer: answerMessagesStream, handle: claudeFirst(claude.ClaudeStreamHandler), forwarded: true, members: 1},
	{name: "messages client on a chat upstream, buffered", path: "/v1/messages", client: types.RelayFormatClaude, mode: relayconstant.RelayModeChatCompletions,
		answer: answerChatBody, handle: openai.OpenaiHandler, members: 1},
	{name: "messages client on a chat upstream, streamed", path: "/v1/messages", client: types.RelayFormatClaude, mode: relayconstant.RelayModeChatCompletions, stream: true,
		answer: answerChatStream, handle: openai.OaiStreamHandler, members: 1},
	{name: "chat client on a messages upstream, buffered", path: "/v1/chat/completions", client: types.RelayFormatOpenAI, mode: relayconstant.RelayModeChatCompletions,
		answer: answerMessagesBody, handle: claudeFirst(claude.ClaudeHandler), members: 1},
	{name: "chat client on a messages upstream, streamed", path: "/v1/chat/completions", client: types.RelayFormatOpenAI, mode: relayconstant.RelayModeChatCompletions, stream: true,
		answer: answerMessagesStream, handle: claudeFirst(claude.ClaudeStreamHandler), members: 7},
	{name: "responses, buffered", path: "/v1/responses", client: types.RelayFormatOpenAIResponses, mode: relayconstant.RelayModeResponses,
		answer: answerResponsesBody, handle: openai.OaiResponsesHandler, forwarded: true, members: 1},
	{name: "responses, streamed", path: "/v1/responses", client: types.RelayFormatOpenAIResponses, mode: relayconstant.RelayModeResponses, stream: true,
		answer: answerResponsesStream, handle: openai.OaiResponsesStreamHandler, forwarded: true, members: 3},
	{name: "responses, compact", path: "/v1/responses/compact", client: types.RelayFormatOpenAIResponsesCompaction, mode: relayconstant.RelayModeResponsesCompact,
		answer: answerCompactBody, handle: openai.OaiResponsesCompactionHandler, forwarded: true, members: 1},
	{name: "responses client on a chat upstream, buffered", path: "/v1/responses", client: types.RelayFormatOpenAIResponses, mode: relayconstant.RelayModeResponses,
		answer: answerChatBody, handle: openai.OaiChatToResponsesHandler, members: 1},
	{name: "responses client on a chat upstream, streamed", path: "/v1/responses", client: types.RelayFormatOpenAIResponses, mode: relayconstant.RelayModeResponses, stream: true,
		answer: answerChatStream, handle: openai.OaiChatToResponsesStreamHandler, members: 2},
	{name: "chat client on a responses upstream, buffered", path: "/v1/chat/completions", client: types.RelayFormatOpenAI, mode: relayconstant.RelayModeChatCompletions,
		answer: answerResponsesBody, handle: openai.OaiResponsesToChatHandler, members: 1},
	{name: "chat client on a responses upstream, streamed", path: "/v1/chat/completions", client: types.RelayFormatOpenAI, mode: relayconstant.RelayModeChatCompletions, stream: true,
		answer: answerResponsesStream, handle: openai.OaiResponsesToChatStreamHandler, members: 5},
	{name: "generate content, buffered", path: "/v1beta/models/" + answerAsked + ":generateContent", client: types.RelayFormatGemini, mode: relayconstant.RelayModeGemini,
		answer: answerGenerateContentBody, handle: gemini.GeminiTextGenerationHandler, forwarded: true, members: 1},
	{name: "generate content, streamed", path: "/v1beta/models/" + answerAsked + ":streamGenerateContent", client: types.RelayFormatGemini, mode: relayconstant.RelayModeGemini, stream: true,
		answer: answerGenerateContentStream, handle: gemini.GeminiTextGenerationStreamHandler, forwarded: true, members: 2},
	{name: "chat client on a generate content upstream, buffered", path: "/v1/chat/completions", client: types.RelayFormatOpenAI, mode: relayconstant.RelayModeChatCompletions,
		answer: answerGenerateContentBody, handle: gemini.GeminiChatHandler, members: 1},
	{name: "chat client on a generate content upstream, streamed", path: "/v1/chat/completions", client: types.RelayFormatOpenAI, mode: relayconstant.RelayModeChatCompletions, stream: true,
		answer: answerGenerateContentStream, handle: gemini.GeminiChatStreamHandler, members: 5},
}

// answerWrite is one frame or body on its way to the client through one of
// the gateway's writers.
type answerWrite struct {
	name  string
	frame string
	write func(*testing.T, *gin.Context, string)
}

func answerChunk(t *testing.T, c *gin.Context, frame string) {
	require.NoError(t, helper.StringData(c, frame))
}

func answerResponsesEvent(t *testing.T, c *gin.Context, frame string) {
	require.NoError(t, helper.ResponseChunkData(c, dto.ResponsesStreamResponse{Type: gjson.Get(frame, "type").String()}, frame))
}

func answerMessagesEvent(t *testing.T, c *gin.Context, frame string) {
	require.NoError(t, helper.ClaudeChunkData(c, dto.ClaudeResponse{Type: gjson.Get(frame, "type").String()}, frame))
}

func answerBody(status int) func(*testing.T, *gin.Context, string) {
	return func(_ *testing.T, c *gin.Context, body string) {
		service.IOCopyBytesGracefully(c, &http.Response{StatusCode: status, Header: http.Header{"Content-Type": {"application/json"}}}, []byte(body))
	}
}

func sendAnswerWrite(t *testing.T, write answerWrite, on bool, asked string) string {
	t.Helper()
	setAnswerRequestedModelName(t, on)
	c, recorder := answerContext(t, "/v1/chat/completions", asked)
	write.write(t, c, write.frame)
	return recorder.Body.String()
}

// What the option must leave alone goes first: a frame without the member, a
// member that is no string, a member of the same name anywhere else, an error
// and anything that is no answer of a model.
func TestAnswerRequestedModelLeavesOtherFramesAlone(t *testing.T) {
	writes := []answerWrite{
		{"a chunk without the member", `{"id":"c1","choices":[{"index":0,"delta":{"content":"hi"}}]}`, answerChunk},
		{"a chunk whose member is null", `{"id":"c1","model":null,"choices":[]}`, answerChunk},
		{"a chunk whose member is a number", `{"id":"c1","model":20260101,"choices":[]}`, answerChunk},
		{"a chunk whose member is a boolean", `{"id":"c1","model":true,"choices":[]}`, answerChunk},
		{"a chunk whose member is an object", `{"id":"c1","model":{"name":"` + answerDeclared + `"},"choices":[]}`, answerChunk},
		{"a chunk whose member is a list", `{"id":"c1","model":["` + answerDeclared + `"],"choices":[]}`, answerChunk},
		{"a chunk with the name in nested members only", `{"id":"c1","choices":[{"index":0,"delta":{"content":"x","model":"` + answerDeclared + `"}}],"usage":{"model":"` + answerDeclared + `"}}`, answerChunk},
		{"a generate content chunk whose member is a number", `{"candidates":[],"modelVersion":7}`, answerChunk},
		{"the end of a stream", `[DONE]`, answerChunk},
		{"an error in a stream", `{"error":{"message":"the model ` + answerDeclared + ` is overloaded","type":"upstream_error","code":"overloaded","model":"` + answerDeclared + `"}}`, answerChunk},
		{"a line that is no object", `"model":"` + answerDeclared + `"`, answerChunk},

		{"a Responses event that carries no response", `{"type":"response.output_text.delta","delta":"x","model":"` + answerDeclared + `"}`, answerResponsesEvent},
		{"a Responses event of an output item", `{"type":"response.output_item.done","item":{"type":"message","model":"` + answerDeclared + `"},"response":{"model":"` + answerDeclared + `"}}`, answerResponsesEvent},
		{"a Responses event whose response has no member", `{"type":"response.created","model":"` + answerDeclared + `","response":{"id":"r1","output":[{"model":"` + answerDeclared + `"}]}}`, answerResponsesEvent},
		{"a Responses event whose member is null", `{"type":"response.completed","response":{"id":"r1","model":null}}`, answerResponsesEvent},
		{"a Responses event whose member is an object", `{"type":"response.completed","response":{"id":"r1","model":{"id":"` + answerDeclared + `"}}}`, answerResponsesEvent},
		{"a Responses error event", `{"type":"error","sequence_number":3,"error":{"type":"server_error","message":"m","model":"` + answerDeclared + `"},"model":"` + answerDeclared + `"}`, answerResponsesEvent},

		{"a Messages event of a content block", `{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"x"},"model":"` + answerDeclared + `","message":{"model":"` + answerDeclared + `"}}`, answerMessagesEvent},
		{"a Messages start whose message has no member", `{"type":"message_start","model":"` + answerDeclared + `","message":{"id":"m1","content":[{"model":"` + answerDeclared + `"}]}}`, answerMessagesEvent},
		{"a Messages start whose member is null", `{"type":"message_start","message":{"id":"m1","model":null}}`, answerMessagesEvent},
		{"a Messages error event", `{"type":"error","error":{"type":"overloaded_error","message":"m"},"model":"` + answerDeclared + `"}`, answerMessagesEvent},

		{"a body without the member", `{"object":"list","data":[{"model":"` + answerDeclared + `"}]}`, answerBody(http.StatusOK)},
		{"a body whose member is null", `{"object":"list", "model" : null}`, answerBody(http.StatusOK)},
		{"a body whose member is a number", `{"object":"list","model":5,"modelVersion":6}`, answerBody(http.StatusOK)},
		{"a body that is a list", `[{"model":"` + answerDeclared + `"}]`, answerBody(http.StatusOK)},
		{"a body that is text", `"model":"` + answerDeclared + `" was said`, answerBody(http.StatusOK)},
		{"a body that is no text", "ID3\x00\"model\":\"" + answerDeclared + "\"\xff\xfb", answerBody(http.StatusOK)},
		{"an error answer, 400", `{"model":"` + answerDeclared + `","error":{"message":"m","type":"invalid_request_error"}}`, answerBody(http.StatusBadRequest)},
		{"an error answer, 429", `{"model":"` + answerDeclared + `","error":{"message":"m","type":"rate_limit_error"}}`, answerBody(http.StatusTooManyRequests)},
		{"an error answer, 500", `{"model":"` + answerDeclared + `","modelVersion":"` + answerDeclared + `","error":{"message":"m"}}`, answerBody(http.StatusInternalServerError)},
	}
	for _, write := range writes {
		t.Run(write.name, func(t *testing.T) {
			off := sendAnswerWrite(t, write, false, answerAsked)
			require.Contains(t, off, write.frame)
			assert.Equal(t, off, sendAnswerWrite(t, write, true, answerAsked))
		})
	}

	t.Run("a request that holds no asked name", func(t *testing.T) {
		for _, write := range []answerWrite{
			{"chunk", answerChatFrames(answerDeclared)[0], answerChunk},
			{"responses event", answerResponsesFrames(answerDeclared)[0], answerResponsesEvent},
			{"body", answerChatBody(answerDeclared), answerBody(http.StatusOK)},
		} {
			off := sendAnswerWrite(t, write, false, "")
			require.Contains(t, off, write.frame)
			assert.Equal(t, off, sendAnswerWrite(t, write, true, ""), write.name)
		}
	})
}

// With the option off every route answers as it did before the option
// existed, byte for byte.
func TestAnswerRequestedModelOffChangesNothing(t *testing.T) {
	if os.Getenv("ANSWER_MODEL_GOLDEN") == "update" {
		var golden bytes.Buffer
		for _, route := range answerRoutes {
			client, _, _ := relayAnswerRoute(t, route, false, answerAsked, answerDeclared)
			golden.WriteString("=== " + route.name + "\n" + client + "\n")
		}
		require.NoError(t, os.WriteFile(answerGolden, golden.Bytes(), 0o644))
	}
	golden := readAnswerGolden(t)
	require.Len(t, golden, len(answerRoutes))
	for _, route := range answerRoutes {
		t.Run(route.name, func(t *testing.T) {
			client, _, _ := relayAnswerRoute(t, route, false, answerAsked, answerDeclared)
			assert.Equal(t, golden[route.name], client)
			_, members := answerNamed(client, answerAsked)
			assert.Equal(t, route.members, members, "members that declare the answer's model")
			if route.forwarded {
				// The upstream's own bytes: the frames it sent, in its spacing.
				for _, frame := range strings.Split(strings.TrimSuffix(strings.TrimPrefix(route.answer(answerDeclared), "data: "), "\n\n"), "\n\ndata: ") {
					assert.Contains(t, client, frame)
				}
			}
		})
	}
}

// With the option on the member that declares the answer's model holds the
// name the client asked for, in every frame of every route, and nothing else
// of the answer changes.
func TestAnswerRequestedModelNamesTheAskedModel(t *testing.T) {
	golden := readAnswerGolden(t)
	for _, route := range answerRoutes {
		t.Run(route.name, func(t *testing.T) {
			off, offInfo, offUsage := relayAnswerRoute(t, route, false, answerAsked, answerDeclared)
			require.Equal(t, golden[route.name], off)
			client, info, usage := relayAnswerRoute(t, route, true, answerAsked, answerDeclared)

			want, members := answerNamed(off, answerAsked)
			require.Equal(t, route.members, members)
			assert.Equal(t, want, client, "the member that declares the answer's model holds the name the client asked for, and nothing else changes")
			if route.forwarded {
				// A forwarded answer is what the client would have got from
				// an upstream that declared the asked name itself.
				asUpstream, _, _ := relayAnswerRoute(t, route, false, answerAsked, answerAsked)
				assert.Equal(t, asUpstream, client)
			}
			_, left := answerNamed(client, answerAsked)
			assert.Zero(t, left, "members that still hold an upstream's id")
			for _, trap := range []string{`\"` + answerDeclared + `\"`, `{"model":"` + answerDeclared + `"}`, `{"modelVersion":"` + answerDeclared + `"}`} {
				assert.Equal(t, strings.Count(off, trap), strings.Count(client, trap), "the name inside the content stays: %s", trap)
			}

			// What the gateway read of the answer is what it read before.
			assert.Equal(t, offUsage, usage)
			assert.Equal(t, offInfo.ResponseModel, info.ResponseModel)
			if route.mode != relayconstant.RelayModeResponsesCompact {
				require.NotNil(t, info.ResponseModel)
				assert.Equal(t, relaycommon.ResponseModel{RequestedModel: answerAsked, UpstreamModel: answerMapped, ReturnedModel: answerDeclared}, *info.ResponseModel)
			}
			assert.Equal(t, offInfo.UpstreamModelName, info.UpstreamModelName)
			assert.Equal(t, answerAsked, info.OriginModelName)
		})
	}
}

// The asked name is the client's whole string: a suffix the gateway reads off
// it before the mapping stays in the answer.
func TestAnswerRequestedModelKeepsTheAskedSuffix(t *testing.T) {
	asked := answerAsked + "@thinking:on"
	for _, route := range answerRoutes {
		if route.client != types.RelayFormatOpenAI || !route.stream {
			continue
		}
		t.Run(route.name, func(t *testing.T) {
			off, _, _ := relayAnswerRoute(t, route, false, asked, answerDeclared)
			client, _, _ := relayAnswerRoute(t, route, true, asked, answerDeclared)
			want, members := answerNamed(off, asked)
			require.Equal(t, route.members, members)
			assert.Equal(t, want, client)
		})
	}
}

// An asked name is written as a JSON string, whatever characters it holds,
// and an answer that already holds it is left as it is.
func TestAnswerRequestedModelWritesTheAskedNameAsAString(t *testing.T) {
	asked := "a\"b\\c<d>\té"
	frame := answerChatFrames(answerDeclared)[1]
	for _, write := range []answerWrite{{"chunk", frame, answerChunk}, {"body", frame, answerBody(http.StatusOK)}} {
		sent := strings.TrimSuffix(strings.TrimPrefix(sendAnswerWrite(t, write, true, asked), "data: "), "\n\n")
		require.True(t, gjson.Valid(sent), sent)
		assert.Equal(t, asked, gjson.Get(sent, "model").String(), write.name)
		head, tail, found := strings.Cut(frame, `"`+answerDeclared+`"`)
		require.True(t, found)
		assert.True(t, strings.HasPrefix(sent, head) && strings.HasSuffix(sent, tail), "%s: %s", write.name, sent)
	}
	write := answerWrite{"chunk", answerChatFrames(answerAsked)[1], answerChunk}
	assert.Equal(t, sendAnswerWrite(t, write, false, answerAsked), sendAnswerWrite(t, write, true, answerAsked))
}

// The request is charged and logged as before: the name the answer carries is
// no input of the price, and the row keeps the id the upstream declared.
func TestAnswerRequestedModelLeavesTheChargeAndTheLogAlone(t *testing.T) {
	db := upstreamCostDB(t)
	for _, tc := range []struct {
		name     string
		upstream upstreamCostUpstream
		client   types.RelayFormat
		answer   string
		members  int
	}{
		// The client of these requests asked for no usage chunk, so the
		// stream it gets ends one chunk earlier than the one of answerRoutes.
		{"chat completions, streamed", chatUpstream, types.RelayFormatOpenAI, answerChatStream(answerDeclared), 5},
		{"responses, streamed", responsesUpstream, types.RelayFormatOpenAIResponses, answerResponsesStream(answerDeclared), 3},
		{"chat client on a responses upstream, streamed", responsesUpstream, types.RelayFormatOpenAI, answerResponsesStream(answerDeclared), 4},
	} {
		t.Run(tc.name, func(t *testing.T) {
			relay := func(on bool) upstreamCostOutcome {
				setAnswerRequestedModelName(t, on)
				return relayUpstreamCostRequest(t, db, upstreamCostRequest{upstream: tc.upstream, client: tc.client, stream: true, answer: tc.answer, settings: `{}`})
			}
			off, on := relay(false), relay(true)
			want, members := answerNamed(off.sent(), "m")
			require.Equal(t, tc.members, members)
			assert.Equal(t, want, on.sent())

			require.NotZero(t, off.log.Quota)
			assert.Equal(t, off.log.Quota, on.log.Quota)
			assert.Equal(t, off.spent, on.spent)
			assert.Equal(t, off.keySpent, on.keySpent)
			assert.Equal(t, off.log.PromptTokens, on.log.PromptTokens)
			assert.Equal(t, off.log.CompletionTokens, on.log.CompletionTokens)
			assert.Equal(t, "m", on.log.ModelName)
			returned := map[string]any{"requested_model": "m", "upstream_model": "m", "returned_model": answerDeclared}
			assert.Equal(t, returned, off.other["response_model"])
			assert.Equal(t, returned, on.other["response_model"], "the row keeps the id the upstream declared")
		})
	}
}

// The option is a stored setting: saving it changes the next answer, with no
// restart, and saving it off brings the upstream's bytes back.
func TestAnswerRequestedModelFollowsTheSavedOption(t *testing.T) {
	db := upstreamCostDB(t)
	require.NoError(t, db.AutoMigrate(&model.Option{}))
	common.OptionMapRWMutex.Lock()
	oldOptions := common.OptionMap
	common.OptionMap = map[string]string{}
	common.OptionMapRWMutex.Unlock()
	settings := model_setting.GetGlobalSettings()
	oldOn := settings.AnswerRequestedModelName
	t.Cleanup(func() {
		common.OptionMapRWMutex.Lock()
		common.OptionMap = oldOptions
		common.OptionMapRWMutex.Unlock()
		settings.AnswerRequestedModelName = oldOn
	})
	settings.AnswerRequestedModelName = false

	write := answerWrite{"chunk", answerChatFrames(answerDeclared)[1], answerChunk}
	sent := func() string {
		c, recorder := answerContext(t, "/v1/chat/completions", answerAsked)
		write.write(t, c, write.frame)
		return recorder.Body.String()
	}
	upstream := "data: " + answerChatFrames(answerDeclared)[1] + "\n\n"
	asked := "data: " + answerChatFrames(answerAsked)[1] + "\n\n"
	require.Equal(t, upstream, sent(), "off is the default")

	require.NoError(t, model.UpdateOption(answerOptionKey, "true"))
	assert.Equal(t, asked, sent(), "saved on")
	var stored model.Option
	require.NoError(t, db.Where(&model.Option{Key: answerOptionKey}).Take(&stored).Error)
	assert.Equal(t, "true", stored.Value)

	require.NoError(t, model.UpdateOption(answerOptionKey, "false"))
	assert.Equal(t, upstream, sent(), "saved off")
}

// On the Responses WebSocket route the events of the request name the asked
// model as the HTTP route's events do, and the frames stay the upstream's
// otherwise.
func TestAnswerRequestedModelOnTheResponsesWebSocket(t *testing.T) {
	db := responsesWSPricedDB(t)
	relay := func(on bool) ([]string, upstreamCostOutcome) {
		setAnswerRequestedModelName(t, on)
		return relayResponsesWSExchange(t, db, responsesWSExchange{frames: answerResponsesFrames(answerDeclared), settings: `{}`, group: "default"})
	}
	received, off := relay(false)
	require.Equal(t, answerResponsesFrames(answerDeclared), received)

	received, on := relay(true)
	assert.Equal(t, answerResponsesFrames("m"), received, "the client of this route asked for m")
	assert.Equal(t, off.log.Quota, on.log.Quota)
	assert.Equal(t, off.other["response_model"], on.other["response_model"])
	assert.Equal(t, map[string]any{"requested_model": "m", "upstream_model": "m", "returned_model": answerDeclared}, on.other["response_model"])
}

// On the realtime route the session the upstream opens declares its model,
// and the client gets it under the asked name; the session is settled as
// before.
func TestAnswerRequestedModelOnTheRealtimeRoute(t *testing.T) {
	opening := func(name string) string {
		return `{"type":"session.created","event_id":"event_1","session":{"id":"sess_1","object":"realtime.session","model":"` + name + `","instructions":"\"model\":\"acme-voice-2026-10\"","tools":[{"model":"acme-voice-2026-10"}]}, "x_latency_ms" : 12.50}`
	}
	for _, on := range []bool{false, true} {
		session := newRealtimeSession(t)
		session.opening = opening("acme-voice-2026-10")
		setAnswerRequestedModelName(t, on)
		session.run(t, constant.ChannelTypeCustom, session.upstreamURL+"/v1/realtime?model={model}", `{"`+realtimeRequestedModel+`":"acme-voice-2026-10"}`, realtimeBillingModel)

		assert.Equal(t, "acme-voice-2026-10", <-session.upstreamModels)
		if on {
			assert.Equal(t, []string{opening(realtimeRequestedModel)}, session.received)
		} else {
			assert.Equal(t, []string{session.opening}, session.received)
		}
		log, _ := session.consumeLog(t)
		assert.Equal(t, 2750, log.Quota)
		assert.Equal(t, realtimeBillingModel, log.ModelName)
	}
}

// The cost of the option per frame of a stream, off and on: a chat chunk of
// about 300 bytes, a Responses text delta, and one event of 1 MB of base64 in
// each of the two shapes.
func BenchmarkAnswerRequestedModel(b *testing.B) {
	image := strings.Repeat("QUJD", 1<<18)
	frames := []answerWrite{
		{"chat chunk", `{"id":"chatcmpl-u1","object":"chat.completion.chunk","created":1767225600,"model":"` + answerDeclared + `","system_fingerprint":"fp_1","choices":[{"index":0,"delta":{"content":"The quick brown fox jumps over the lazy dog, and then it rests."},"logprobs":null,"finish_reason":null}],"usage":null,"obfuscation":"aGVsbG8gd29ybGQ"}`, nil},
		{"responses delta", `{"type":"response.output_text.delta","sequence_number":3,"item_id":"msg_1","output_index":0,"content_index":0,"delta":"The quick brown fox jumps over the lazy dog.","logprobs":[],"obfuscation":"aGVsbG8gd29ybGQ"}`, nil},
		{"responses created", answerResponsesFrames(answerDeclared)[0], nil},
		{"chat chunk, 1 MB", `{"id":"chatcmpl-u1","object":"chat.completion.chunk","created":1767225600,"model":"` + answerDeclared + `","choices":[{"index":0,"delta":{"images":[{"type":"image_url","image_url":{"url":"data:image/png;base64,` + image + `"}}]},"finish_reason":null}]}`, nil},
		{"chat chunk, 1 MB before the member", `{"id":"chatcmpl-u1","choices":[{"index":0,"delta":{"images":[{"type":"image_url","image_url":{"url":"data:image/png;base64,` + image + `"}}]},"finish_reason":null}],"object":"chat.completion.chunk","created":1767225600,"model":"` + answerDeclared + `"}`, nil},
		{"responses image event, 1 MB", `{"type":"response.image_generation_call.partial_image","sequence_number":4,"item_id":"ig_1","output_index":0,"partial_image_index":0,"partial_image_b64":"` + image + `"}`, nil},
	}
	for _, frame := range frames {
		for _, on := range []bool{false, true} {
			name := frame.name + "/off"
			if on {
				name = frame.name + "/on"
			}
			b.Run(name, func(b *testing.B) {
				setAnswerRequestedModelName(b, on)
				c, recorder := answerContext(b, "/v1/chat/completions", answerAsked)
				event := dto.ResponsesStreamResponse{Type: gjson.Get(frame.frame, "type").String()}
				b.SetBytes(int64(len(frame.frame)))
				b.ReportAllocs()
				b.ResetTimer()
				for i := 0; i < b.N; i++ {
					recorder.Body.Reset()
					var err error
					if event.Type != "" {
						err = helper.ResponseChunkData(c, event, frame.frame)
					} else {
						err = helper.StringData(c, frame.frame)
					}
					if err != nil {
						b.Fatal(err)
					}
				}
			})
		}
	}
}
