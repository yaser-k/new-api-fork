package relay

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/billingexpr"
	"github.com/QuantumNous/new-api/relay/channel/claude"
	"github.com/QuantumNous/new-api/relay/channel/openai"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	hosttypes "github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// The upstream of these tests reports each request's cost in three shapes: a
// "billing" member on a buffered answer, the same member on a Messages
// stream's message_delta or in the response of a Responses stream's last
// event, and one receipt line that is no chat chunk before a Chat Completions
// stream's [DONE].
const (
	upstreamCostStartingQuota = 10_000_000
	upstreamCostReservation   = 50_000
	// The answers count 1000 input and 500 output tokens; at ratios of 1 the
	// table charge is 1500 times the group ratio.
	upstreamCostTableQuota = 1500
	// 0.000157 USD at a markup of 1.1 and 500000 quota per USD is 86.35.
	upstreamCostReported = `"0.000157"`
	upstreamCostCharged  = 86

	upstreamCostReaders = `"readers":[` +
		`{"path":"billing.billed_cost_usd","require":{"billing.status":"settled","billing.currency":"USD"}},` +
		`{"path":"vendor.billing.billed_cost_usd","require":{"vendor.phase":"final","vendor.billing.status":"settled","vendor.billing.currency":"USD"}}]`
	upstreamCostSetting       = `{"upstream_cost_billing":{"markup":1.1,` + upstreamCostReaders + `}}`
	upstreamCostCappedSetting = `{"upstream_cost_billing":{"markup":1.1,"cap":true,` + upstreamCostReaders + `}}`
)

type upstreamCostUpstream int

const (
	chatUpstream upstreamCostUpstream = iota
	messagesUpstream
	responsesUpstream
)

// upstreamCostBillingMember is shape 1 and 2's member; cost is raw JSON.
func upstreamCostBillingMember(status, currency, cost string) string {
	return fmt.Sprintf(`"billing":{"status":%q,"billed_cost_usd":%s,"currency":%q,"zero_data_retention":false,"effective_discount_percent":15.59}`, status, cost, currency)
}

// upstreamCostReceipt is shape 3's line; cost is raw JSON.
func upstreamCostReceipt(phase, status, currency, cost string) string {
	return fmt.Sprintf(`{"type":"response.vendor.receipt","object":"vendor.receipt","vendor":{"receipt_version":1,"phase":%q,"complete":true,`+
		`"request_id":"11111111-1111-4111-8111-111111111111","api_key_id":"22222222-2222-4222-8222-222222222222","requested_model":"m","served_model":"m",`+
		`"billing":{"status":%q,"billed_cost_usd":%s,"currency":%q,"usage_known":true,"basis":"ledger"},`+
		`"tokens":{"input":7,"output":10,"cache_read":0,"cache_write":0,"reasoning":0}}}`, phase, status, cost, currency)
}

// upstreamCostAnswer builds one answer of the upstream. extra is the billing
// member for every shape but a Chat Completions stream, where it is the
// receipt line; empty leaves the cost out.
func upstreamCostAnswer(upstream upstreamCostUpstream, stream bool, extra string) string {
	member := ""
	if extra != "" {
		member = "," + extra
	}
	switch {
	case upstream == responsesUpstream:
		response := `{"id":"resp_1","object":"response","created_at":1710000000,"status":"completed","model":"m",` +
			`"output":[{"id":"msg_1","type":"message","status":"completed","role":"assistant","content":[{"type":"output_text","annotations":[],"text":"hello there"}]}],` +
			`"usage":{"input_tokens":1000,"output_tokens":500,"total_tokens":1500}` + member + `}`
		if !stream {
			return response
		}
		return strings.Join([]string{
			`data: {"type":"response.created","response":{"id":"resp_1","object":"response","created_at":1710000000,"status":"in_progress","model":"m","output":[]}}`,
			`data: {"type":"response.output_text.delta","item_id":"msg_1","output_index":0,"content_index":0,"delta":"hello there"}`,
			`data: {"type":"response.completed","response":` + response + `}`,
			`data: [DONE]`,
		}, "\n\n") + "\n\n"
	case upstream == chatUpstream && !stream:
		return `{"id":"c1","object":"chat.completion","created":1710000000,"model":"m","choices":[{"index":0,"message":{"role":"assistant","content":"hello there"},"finish_reason":"stop"}],` +
			`"usage":{"prompt_tokens":1000,"completion_tokens":500,"total_tokens":1500}` + member + `}`
	case upstream == chatUpstream:
		lines := upstreamCostChatStreamLines
		if extra != "" {
			lines = append(append([]string{}, lines...), extra)
		}
		return "data: " + strings.Join(lines, "\n\ndata: ") + "\n\ndata: [DONE]\n\n"
	case !stream:
		return `{"id":"msg_1","type":"message","role":"assistant","model":"m","content":[{"type":"text","text":"hello there"}],"stop_reason":"end_turn","stop_sequence":null,` +
			`"usage":{"input_tokens":1000,"output_tokens":500}` + member + `}`
	default:
		return strings.Join([]string{
			`data: {"type":"message_start","message":{"id":"msg_1","type":"message","role":"assistant","model":"m","content":[],"stop_reason":null,"usage":{"input_tokens":1000,"output_tokens":1}}}`,
			`data: {"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`,
			`data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"hello there"}}`,
			`data: {"type":"content_block_stop","index":0}`,
			`data: {"type":"message_delta","delta":{"stop_reason":"end_turn","stop_sequence":null},"usage":{"input_tokens":1000,"output_tokens":500}` + member + `}`,
			`data: {"type":"message_stop"}`,
		}, "\n\n") + "\n\n"
	}
}

var upstreamCostChatStreamLines = []string{
	`{"id":"c1","object":"chat.completion.chunk","created":1710000000,"model":"m","choices":[{"index":0,"delta":{"role":"assistant","content":"hello"},"finish_reason":null}]}`,
	`{"id":"c1","object":"chat.completion.chunk","created":1710000000,"model":"m","choices":[{"index":0,"delta":{"content":" there"},"finish_reason":"stop"}]}`,
	`{"id":"c1","object":"chat.completion.chunk","created":1710000000,"model":"m","choices":[],"usage":{"prompt_tokens":1000,"completion_tokens":500,"total_tokens":1500}}`,
}

// upstreamCostUsable is an answer that carries the usable cost
// upstreamCostReported in the shape of its format.
func upstreamCostUsable(upstream upstreamCostUpstream, stream bool) string {
	if upstream == chatUpstream && stream {
		return upstreamCostAnswer(upstream, stream, upstreamCostReceipt("final", "settled", "USD", upstreamCostReported))
	}
	return upstreamCostAnswer(upstream, stream, upstreamCostBillingMember("settled", "USD", upstreamCostReported))
}

type upstreamCostRequest struct {
	upstream     upstreamCostUpstream
	client       types.RelayFormat
	stream       bool
	answer       string
	settings     string // the channel's other settings, as saved
	groupRatio   float64
	group        string // set: the group the attempt is served in, at the ratio the group ratio setting gives it
	subscription bool
	// firstAttempt, when set, is a failed attempt on another channel before
	// the one that answers.
	firstAttempt *upstreamCostRequest
	// gathered: the upstream's stream is gathered into one answer for a
	// client that asked for no stream, as a Responses upstream is for a
	// client of another format.
	gathered bool
	// mayFail: the attempt may end in an error, which the outcome then names
	// in place of a consume row.
	mayFail bool
	// price, when set, changes the prices the table gives the request.
	price func(*hosttypes.PriceData)
	// expression, when set, is the billing expression that prices the
	// request in place of the table's ratios.
	expression string
	// exempt, when set, is why the gateway bills the request nothing.
	exempt string
}

type upstreamCostOutcome struct {
	log      model.Log
	other    map[string]any
	record   map[string]any // admin_info.upstream_cost of the consume row
	withheld map[string]any // admin_info.withheld of the consume row
	client   string
	failure  string // the error of an attempt that mayFail
	request  string // the request's id
	userID   int
	spent    int   // taken from the user's balance
	keySpent int   // taken from the key's remaining quota
	planUsed int64 // taken from the user's subscription
}

var upstreamCostSequence int

func upstreamCostDB(t *testing.T) *gorm.DB {
	t.Helper()
	require.NoError(t, i18n.Init())
	oldMode := gin.Mode()
	gin.SetMode(gin.TestMode)
	oldTimeout := constant.StreamingTimeout
	constant.StreamingTimeout = 30
	t.Cleanup(func() {
		gin.SetMode(oldMode)
		constant.StreamingTimeout = oldTimeout
	})

	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	require.NoError(t, db.AutoMigrate(&model.User{}, &model.Token{}, &model.Log{},
		&model.SubscriptionPlan{}, &model.UserSubscription{}, &model.SubscriptionPreConsumeRecord{}))
	oldDB, oldLogDB := model.DB, model.LOG_DB
	oldMainType, oldLogType := common.MainDatabaseType(), common.LogDatabaseType()
	oldCache, oldRedis := common.MemoryCacheEnabled, common.RedisEnabled
	model.DB, model.LOG_DB = db, db
	common.SetDatabaseTypes(common.DatabaseTypeSQLite, common.DatabaseTypeSQLite)
	common.MemoryCacheEnabled, common.RedisEnabled = false, false
	t.Cleanup(func() {
		model.DB, model.LOG_DB = oldDB, oldLogDB
		common.SetDatabaseTypes(oldMainType, oldLogType)
		common.MemoryCacheEnabled, common.RedisEnabled = oldCache, oldRedis
		_ = model.PurgeSubscriptionPlanCache()
		require.NoError(t, sqlDB.Close())
	})
	return db
}

// relayUpstreamCostRequest reserves the table charge, relays the upstream's
// answer through the handler of its format and settles, as the relay does.
func relayUpstreamCostRequest(t *testing.T, db *gorm.DB, request upstreamCostRequest) upstreamCostOutcome {
	t.Helper()
	upstreamCostSequence++
	name := fmt.Sprintf("upstream-cost-%d", upstreamCostSequence)
	user := model.User{Username: name, AffCode: name, Quota: upstreamCostStartingQuota, Status: common.UserStatusEnabled}
	require.NoError(t, db.Create(&user).Error)
	token := model.Token{UserId: user.Id, Key: name, Name: name, RemainQuota: upstreamCostStartingQuota, Status: common.TokenStatusEnabled}
	require.NoError(t, db.Create(&token).Error)
	preference := "wallet_only"
	var subscription model.UserSubscription
	if request.subscription {
		preference = "subscription_only"
		plan := model.SubscriptionPlan{Title: name, DurationUnit: model.SubscriptionDurationDay, DurationValue: 1,
			TotalAmount: upstreamCostStartingQuota, QuotaResetPeriod: model.SubscriptionResetNever, Enabled: true}
		require.NoError(t, db.Create(&plan).Error)
		now := model.GetDBTimestamp()
		subscription = model.UserSubscription{UserId: user.Id, PlanId: plan.Id, AmountTotal: upstreamCostStartingQuota,
			StartTime: now, EndTime: now + 3600, Status: "active"}
		require.NoError(t, db.Create(&subscription).Error)
	}

	path, mode := "/v1/chat/completions", relayconstant.RelayModeChatCompletions
	switch request.client {
	case types.RelayFormatClaude:
		path = "/v1/messages"
	case types.RelayFormatGemini:
		path = "/v1beta/models/m:streamGenerateContent"
	case types.RelayFormatOpenAIResponses:
		path, mode = "/v1/responses", relayconstant.RelayModeResponses
	}
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, path, nil)
	c.Set(common.RequestIdKey, name)
	if request.groupRatio == 0 {
		request.groupRatio = 1
	}
	// A key that tries several groups in turn starts as "auto", and every
	// attempt is told its group.
	group := "default"
	if request.group != "" {
		group = request.group
	}
	if request.firstAttempt != nil && request.firstAttempt.group != "" {
		group = "auto"
	}
	info := &relaycommon.RelayInfo{
		UserId: user.Id, TokenId: token.Id, TokenKey: token.Key, RequestId: name,
		OriginModelName: "m", UsingGroup: group, UserGroup: "default",
		UserSetting:     dto.UserSetting{BillingPreference: preference},
		ForcePreConsume: true, StartTime: time.Now(), IsStream: request.stream && !request.gathered, DisablePing: true,
		RelayFormat: request.client, RelayMode: mode,
		ClaudeConvertInfo: &relaycommon.ClaudeConvertInfo{LastMessagesType: relaycommon.LastMessageTypeNone},
		PriceData: hosttypes.PriceData{ModelRatio: 1, CompletionRatio: 1, CacheRatio: 0.1,
			GroupRatioInfo: hosttypes.GroupRatioInfo{GroupRatio: request.groupRatio, GroupSpecialRatio: -1}},
	}
	if request.price != nil {
		request.price(&info.PriceData)
	}
	info.SetEstimatePromptTokens(1000)
	require.Nil(t, service.PreConsumeBilling(c, upstreamCostReservation, info))

	attempt := func(request upstreamCostRequest) (*dto.Usage, *types.NewAPIError) {
		// The distributor puts the chosen channel's settings in the context,
		// and every attempt starts by reading them.
		var settings dto.ChannelOtherSettings
		require.NoError(t, common.UnmarshalJsonStr(request.settings, &settings))
		common.SetContextKey(c, constant.ContextKeyChannelOtherSetting, settings)
		common.SetContextKey(c, constant.ContextKeyOriginalModel, "m")
		if request.group != "" {
			// As the relay does for an attempt: the selector names the group
			// it took the channel from, and the group's ratio is read anew.
			if info.UsingGroup != request.group {
				common.SetContextKey(c, constant.ContextKeyAutoGroup, request.group)
			}
			info.PriceData.GroupRatioInfo = helper.HandleGroupRatio(c, info)
		}
		info.InitChannelMeta(c)
		if request.expression != "" {
			info.TieredBillingSnapshot = &billingexpr.BillingSnapshot{
				BillingMode: "tiered_expr", ExprString: request.expression, ExprHash: billingexpr.ExprHashString(request.expression),
				GroupRatio: info.PriceData.GroupRatioInfo.GroupRatio, QuotaPerUnit: common.QuotaPerUnit,
			}
		}
		if request.exempt != "" {
			common.SetContextKey(c, constant.ContextKeyBillingExemptReason, request.exempt)
		}
		resp := &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(request.answer))}
		if request.stream {
			resp.Header.Set("Content-Type", "text/event-stream")
		}
		// A stream for a client of another format goes to the conversion
		// the relay gives that pair of formats.
		toResponses := request.client == types.RelayFormatOpenAIResponses
		switch {
		case request.upstream == responsesUpstream && request.gathered:
			return openai.OaiResponsesToChatBufferedStreamHandler(c, info, resp)
		case request.upstream == responsesUpstream && request.stream && !toResponses:
			return openai.OaiResponsesToChatStreamHandler(c, info, resp)
		case request.upstream == responsesUpstream && request.stream:
			return openai.OaiResponsesStreamHandler(c, info, resp)
		case request.upstream == responsesUpstream:
			return openai.OaiResponsesHandler(c, info, resp)
		case request.upstream == chatUpstream && request.stream && toResponses:
			return openai.OaiChatToResponsesStreamHandler(c, info, resp)
		case request.upstream == chatUpstream && request.stream:
			return openai.OaiStreamHandler(c, info, resp)
		case request.upstream == chatUpstream:
			return openai.OpenaiHandler(c, info, resp)
		case request.stream && toResponses:
			return claude.ClaudeResponsesStreamHandler(c, resp, info)
		case request.stream:
			return claude.ClaudeStreamHandler(c, resp, info)
		default:
			return claude.ClaudeHandler(c, resp, info)
		}
	}
	if request.firstAttempt != nil {
		_, apiErr := attempt(*request.firstAttempt)
		require.NotNil(t, apiErr, "the first attempt must fail")
	}
	usage, apiErr := attempt(request)
	outcome := upstreamCostOutcome{userID: user.Id, request: name}
	if apiErr != nil && request.mayFail {
		outcome.client, outcome.failure = recorder.Body.String(), apiErr.Error()
		return outcome
	}
	require.Nil(t, apiErr)
	require.NotNil(t, usage)
	service.PostTextConsumeQuota(c, info, usage, nil)

	outcome.client = recorder.Body.String()
	require.NoError(t, db.Where("user_id = ? AND type = ?", user.Id, model.LogTypeConsume).Take(&outcome.log).Error)
	require.NoError(t, common.UnmarshalJsonStr(outcome.log.Other, &outcome.other))
	if adminInfo, ok := outcome.other["admin_info"].(map[string]any); ok {
		outcome.record, _ = adminInfo["upstream_cost"].(map[string]any)
		outcome.withheld, _ = adminInfo["withheld"].(map[string]any)
	}
	require.NoError(t, db.First(&user, user.Id).Error)
	require.NoError(t, db.First(&token, token.Id).Error)
	outcome.spent = upstreamCostStartingQuota - user.Quota
	outcome.keySpent = upstreamCostStartingQuota - token.RemainQuota
	if request.subscription {
		require.NoError(t, db.First(&subscription, subscription.Id).Error)
		outcome.planUsed = subscription.AmountUsed
	}
	return outcome
}

// upstreamCostClocks are the times a converted answer is stamped with.
var upstreamCostClocks = regexp.MustCompile(`"(created|created_at)":\d+`)

// sent is what the client received, without what differs between two
// requests of the same answer: the request's id and the gateway's clock.
func (outcome upstreamCostOutcome) sent() string {
	return upstreamCostClocks.ReplaceAllString(strings.ReplaceAll(outcome.client, outcome.request, "request"), `"$1":0`)
}

// The upstream of these tests also sends lines of its own that are no line of
// the stream's format. upstreamCostForeignLine opens a stream: it names the
// request and the key that paid, and no reader's path is in it. The receipt
// before the end is the other.
const upstreamCostForeignLine = `{"type":"response.vendor.request","object":"vendor.request","vendor":{"receipt_version":1,"phase":"opening",` +
	`"request_id":"11111111-1111-4111-8111-111111111111","api_key_id":"22222222-2222-4222-8222-222222222222","requested_model":"m"}}`

// assertNoForeignLine fails when sent holds a part of one of those lines: its
// type, its envelope member or one of its ids.
func assertNoForeignLine(t *testing.T, sent string, msgAndArgs ...any) {
	t.Helper()
	for _, part := range []string{"vendor", "receipt_version", "api_key_id", "requested_model",
		"11111111-1111-4111-8111-111111111111", "22222222-2222-4222-8222-222222222222"} {
		assert.NotContains(t, sent, part, msgAndArgs...)
	}
}

// upstreamCostClients are the formats a client asks in.
var upstreamCostClients = []struct {
	name   string
	format types.RelayFormat
}{
	{name: "a Chat Completions client", format: types.RelayFormatOpenAI},
	{name: "a Messages client", format: types.RelayFormatClaude},
	{name: "a Gemini client", format: types.RelayFormatGemini},
	{name: "a Responses client", format: types.RelayFormatOpenAIResponses},
}

// upstreamCostLines are the data lines of a streamed answer of the upstream,
// without the end marker.
func upstreamCostLines(upstream upstreamCostUpstream, extra string) []string {
	_, lines := sseEvents(upstreamCostAnswer(upstream, true, extra))
	if lines[len(lines)-1] == "[DONE]" {
		lines = lines[:len(lines)-1]
	}
	return lines
}

// upstreamCostWith returns lines with extra put before each of the places
// named in at; len(lines) is the place after the last line.
func upstreamCostWith(lines []string, extra string, at ...int) []string {
	var mixed []string
	for place := 0; place <= len(lines); place++ {
		if slices.Contains(at, place) {
			mixed = append(mixed, extra)
		}
		if place < len(lines) {
			mixed = append(mixed, lines[place])
		}
	}
	return mixed
}

// upstreamCostStream is the body of a stream of these data lines, ended by
// the end marker when done is set and cut after the last line otherwise.
func upstreamCostStream(done bool, lines ...string) string {
	body := "data: " + strings.Join(lines, "\n\ndata: ") + "\n\n"
	if done {
		body += "data: [DONE]\n\n"
	}
	return body
}

// sseEvents returns the event names and the data lines a client received.
func sseEvents(body string) (events []string, data []string) {
	for line := range strings.SplitSeq(body, "\n") {
		if name, ok := strings.CutPrefix(line, "event: "); ok {
			events = append(events, name)
		}
		if payload, ok := strings.CutPrefix(line, "data: "); ok {
			data = append(data, payload)
		}
	}
	return events, data
}

var upstreamCostRoutes = []struct {
	name     string
	upstream upstreamCostUpstream
	client   types.RelayFormat
	stream   bool
}{
	{name: "chat client on a chat upstream", upstream: chatUpstream, client: types.RelayFormatOpenAI},
	{name: "chat client on a chat upstream, streamed", upstream: chatUpstream, client: types.RelayFormatOpenAI, stream: true},
	{name: "messages client on a chat upstream", upstream: chatUpstream, client: types.RelayFormatClaude},
	{name: "messages client on a chat upstream, streamed", upstream: chatUpstream, client: types.RelayFormatClaude, stream: true},
	{name: "messages client on a messages upstream", upstream: messagesUpstream, client: types.RelayFormatClaude},
	{name: "messages client on a messages upstream, streamed", upstream: messagesUpstream, client: types.RelayFormatClaude, stream: true},
	{name: "chat client on a messages upstream", upstream: messagesUpstream, client: types.RelayFormatOpenAI},
	{name: "chat client on a messages upstream, streamed", upstream: messagesUpstream, client: types.RelayFormatOpenAI, stream: true},
}

// A channel's malformed upstream_cost_billing is refused where the channel is
// saved and counts as off where a request is charged; a well-formed one, or
// none, is accepted.
func TestUpstreamCostBillingSettingShape(t *testing.T) {
	db := upstreamCostDB(t)
	reader := `{"path":"billing.billed_cost_usd"}`
	malformed := map[string]string{
		"a string":                         `"on"`,
		"a boolean":                        `true`,
		"a number":                         `1.1`,
		"a list":                           `[]`,
		"an empty object":                  `{}`,
		"no markup":                        `{"readers":[` + reader + `]}`,
		"a markup of zero":                 `{"markup":0,"readers":[` + reader + `]}`,
		"a markup below zero":              `{"markup":-1.1,"readers":[` + reader + `]}`,
		"a markup beyond a finite number":  `{"markup":1e400,"readers":[` + reader + `]}`,
		"a markup that is a string":        `{"markup":"1.1","readers":[` + reader + `]}`,
		"a markup that is null":            `{"markup":null,"readers":[` + reader + `]}`,
		"no readers":                       `{"markup":1.1}`,
		"an empty reader list":             `{"markup":1.1,"readers":[]}`,
		"readers that are no list":         `{"markup":1.1,"readers":` + reader + `}`,
		"a reader that is a string":        `{"markup":1.1,"readers":["billing.billed_cost_usd"]}`,
		"a reader without a path":          `{"markup":1.1,"readers":[{"require":{"billing.status":"settled"}}]}`,
		"a reader with an empty path":      `{"markup":1.1,"readers":[{"path":" "}]}`,
		"a reader path that is no string":  `{"markup":1.1,"readers":[{"path":7}]}`,
		"requirements that are a list":     `{"markup":1.1,"readers":[{"path":"billing.billed_cost_usd","require":["settled"]}]}`,
		"a requirement of null":            `{"markup":1.1,"readers":[{"path":"billing.billed_cost_usd","require":{"billing.status":null}}]}`,
		"a requirement of an object":       `{"markup":1.1,"readers":[{"path":"billing.billed_cost_usd","require":{"billing":{"status":"settled"}}}]}`,
		"a requirement of a list":          `{"markup":1.1,"readers":[{"path":"billing.billed_cost_usd","require":{"billing.status":["settled"]}}]}`,
		"a requirement with an empty path": `{"markup":1.1,"readers":[{"path":"billing.billed_cost_usd","require":{"":"settled"}}]}`,
		"a cap that is no boolean":         `{"markup":1.1,"cap":"yes","readers":[` + reader + `]}`,
		"an unknown member":                `{"markup":1.1,"markups":2,"readers":[` + reader + `]}`,
		"an unknown member of a reader":    `{"markup":1.1,"readers":[{"path":"billing.billed_cost_usd","requires":{}}]}`,

		"group markups that are a list":           `{"markup":1.1,"markup_by_group":[1.5],"readers":[` + reader + `]}`,
		"group markups that are a number":         `{"markup":1.1,"markup_by_group":1.5,"readers":[` + reader + `]}`,
		"a group with an empty name":              `{"markup":1.1,"markup_by_group":{"":1.5},"readers":[` + reader + `]}`,
		"a group name with a leading space":       `{"markup":1.1,"markup_by_group":{" basic":1.5},"readers":[` + reader + `]}`,
		"a group name with a trailing space":      `{"markup":1.1,"markup_by_group":{"basic ":1.5},"readers":[` + reader + `]}`,
		"a group markup that is a string":         `{"markup":1.1,"markup_by_group":{"basic":"1.5"},"readers":[` + reader + `]}`,
		"a group markup that is null":             `{"markup":1.1,"markup_by_group":{"basic":null},"readers":[` + reader + `]}`,
		"a group markup that is an object":        `{"markup":1.1,"markup_by_group":{"basic":{"markup":1.5}},"readers":[` + reader + `]}`,
		"a group markup of zero":                  `{"markup":1.1,"markup_by_group":{"basic":0},"readers":[` + reader + `]}`,
		"a group markup below zero":               `{"markup":1.1,"markup_by_group":{"basic":-1.5},"readers":[` + reader + `]}`,
		"a group markup beyond a finite number":   `{"markup":1.1,"markup_by_group":{"basic":1e400},"readers":[` + reader + `]}`,
		"one group markup of zero beside a sound": `{"markup_by_group":{"basic":1.5,"plus":0},"readers":[` + reader + `]}`,
		"empty group markups and no markup":       `{"markup_by_group":{},"readers":[` + reader + `]}`,
		"a markup of zero beside group markups":   `{"markup":0,"markup_by_group":{"basic":1.5},"readers":[` + reader + `]}`,
		"group markups and no readers":            `{"markup_by_group":{"basic":1.5}}`,

		"event types that are a string":  `{"markup":1.1,"forward_event_types":"response.vendor.request","readers":[` + reader + `]}`,
		"event types that are an object": `{"markup":1.1,"forward_event_types":{"response.vendor.request":true},"readers":[` + reader + `]}`,
		"event types that are null":      `{"markup":1.1,"forward_event_types":null,"readers":[` + reader + `]}`,
		"an event type that is a number": `{"markup":1.1,"forward_event_types":["response.vendor.request",7],"readers":[` + reader + `]}`,
		"an event type that is null":     `{"markup":1.1,"forward_event_types":[null],"readers":[` + reader + `]}`,
		"an event type that is a list":   `{"markup":1.1,"forward_event_types":[["response.vendor.request"]],"readers":[` + reader + `]}`,
		"an empty event type":            `{"markup":1.1,"forward_event_types":["response.vendor.request",""],"readers":[` + reader + `]}`,
		"a blank event type":             `{"markup":1.1,"forward_event_types":[" "],"readers":[` + reader + `]}`,
	}
	for name, setting := range malformed {
		t.Run(name, func(t *testing.T) {
			settings := `{"upstream_cost_billing":` + setting + `,"response_drop_fields":["billing"]}`
			channel := &model.Channel{Type: constant.ChannelTypeOpenAI, OtherSettings: settings}
			err := channel.ValidateSettings()
			require.Error(t, err, "the channel must not be saved")
			if strings.Contains(setting, "forward_event_types") {
				// The refusal names the member and says what it takes.
				assert.Contains(t, err.Error(), "upstream_cost_billing.forward_event_types")
				assert.Contains(t, err.Error(), "a list of non-empty strings")
			}
			assert.Equal(t, []string{"billing"}, channel.GetOtherSettings().ResponseDropFields, "the channel's other settings still load")

			outcome := relayUpstreamCostRequest(t, db, upstreamCostRequest{
				upstream: chatUpstream, client: types.RelayFormatOpenAI, settings: settings,
				answer: upstreamCostUsable(chatUpstream, false),
			})
			assert.Equal(t, upstreamCostTableQuota, outcome.log.Quota)
			assert.Nil(t, outcome.record, "a setting that is off records nothing")
		})
	}

	for name, settings := range map[string]string{
		"none":               `{}`,
		"null":               `{"upstream_cost_billing":null}`,
		"markup and readers": upstreamCostSetting,
		"with the cap":       upstreamCostCappedSetting,
		"a number, a boolean and a string as requirements": `{"upstream_cost_billing":{"markup":0.5,"cap":false,"readers":[{"path":"a.b","require":{"a.n":1,"a.ok":true,"a.s":"x"}}]}}`,
		"group markups alone":                              `{"upstream_cost_billing":{"markup_by_group":{"basic":1.5,"Basic":1.6},"readers":[` + reader + `]}}`,
		"a markup and group markups":                       `{"upstream_cost_billing":{"markup":1.1,"markup_by_group":{"basic":1.5},"cap":true,"readers":[` + reader + `]}}`,
		"a markup and empty group markups":                 `{"upstream_cost_billing":{"markup":1.1,"markup_by_group":{},"readers":[` + reader + `]}}`,
		"no event types":                                   `{"upstream_cost_billing":{"markup":1.1,"forward_event_types":[],"readers":[` + reader + `]}}`,
		"event types":                                      `{"upstream_cost_billing":{"markup":1.1,"forward_event_types":["response.vendor.request","vendor_note"],"readers":[` + reader + `]}}`,
	} {
		t.Run("accepted: "+name, func(t *testing.T) {
			channel := &model.Channel{Type: constant.ChannelTypeOpenAI, OtherSettings: settings}
			require.NoError(t, channel.ValidateSettings())
			// The settings a channel writes back are the ones it read.
			read := channel.GetOtherSettings()
			channel.SetOtherSettings(read)
			require.NoError(t, channel.ValidateSettings(), channel.OtherSettings)
			assert.Equal(t, read, channel.GetOtherSettings())
		})
	}
}

// Without a usable cost the request is charged the table charge, and the
// administrator's row says which reason applied.
func TestUpstreamCostBillingFallsBackToTheTableCharge(t *testing.T) {
	db := upstreamCostDB(t)
	cases := []struct {
		name     string
		upstream upstreamCostUpstream
		stream   bool
		extra    string
		reason   string
	}{
		{name: "no cost in the answer", upstream: chatUpstream, reason: "no_reader_matched"},
		{name: "no cost in the stream", upstream: messagesUpstream, stream: true, reason: "no_reader_matched"},
		{name: "status is not settled", upstream: chatUpstream, extra: upstreamCostBillingMember("pending", "USD", upstreamCostReported), reason: "requirement_failed"},
		{name: "currency is not USD", upstream: messagesUpstream, extra: upstreamCostBillingMember("settled", "EUR", upstreamCostReported), reason: "requirement_failed"},
		{name: "a required member is missing", upstream: messagesUpstream, stream: true, extra: `"billing":{"billed_cost_usd":"0.000157","currency":"USD"}`, reason: "requirement_failed"},
		{name: "phase is not final", upstream: chatUpstream, stream: true, extra: upstreamCostReceipt("partial", "settled", "USD", upstreamCostReported), reason: "requirement_failed"},
		{name: "a cost of zero", upstream: chatUpstream, extra: upstreamCostBillingMember("settled", "USD", `"0"`), reason: "value_not_positive"},
		{name: "a cost below zero", upstream: messagesUpstream, extra: upstreamCostBillingMember("settled", "USD", `"-1"`), reason: "value_not_positive"},
		{name: "a number below zero", upstream: chatUpstream, extra: upstreamCostBillingMember("settled", "USD", `-0.5`), reason: "value_not_positive"},
		{name: "a cost that is no number", upstream: chatUpstream, extra: upstreamCostBillingMember("settled", "USD", `"abc"`), reason: "value_unparsable"},
		{name: "an empty cost", upstream: messagesUpstream, stream: true, extra: upstreamCostBillingMember("settled", "USD", `""`), reason: "value_unparsable"},
		{name: "a cost of NaN", upstream: chatUpstream, stream: true, extra: upstreamCostReceipt("final", "settled", "USD", `"NaN"`), reason: "value_unparsable"},
		{name: "a cost of infinity", upstream: chatUpstream, extra: upstreamCostBillingMember("settled", "USD", `"Inf"`), reason: "value_unparsable"},
		{name: "a cost beyond a finite number", upstream: chatUpstream, extra: upstreamCostBillingMember("settled", "USD", `"1e400"`), reason: "value_unparsable"},
		{name: "a number beyond a finite number", upstream: messagesUpstream, extra: upstreamCostBillingMember("settled", "USD", `1e400`), reason: "value_unparsable"},
		{name: "a cost of null", upstream: messagesUpstream, extra: upstreamCostBillingMember("settled", "USD", `null`), reason: "value_unparsable"},
		{name: "an object in place of the cost", upstream: chatUpstream, extra: upstreamCostBillingMember("settled", "USD", `{"usd":"0.000157"}`), reason: "value_unparsable"},
		{name: "a boolean in place of the cost", upstream: chatUpstream, extra: upstreamCostBillingMember("settled", "USD", `true`), reason: "value_unparsable"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			outcome := relayUpstreamCostRequest(t, db, upstreamCostRequest{
				upstream: tc.upstream, client: types.RelayFormatOpenAI, stream: tc.stream, settings: upstreamCostSetting,
				answer: upstreamCostAnswer(tc.upstream, tc.stream, tc.extra),
			})
			assert.Equal(t, upstreamCostTableQuota, outcome.log.Quota)
			assert.Equal(t, upstreamCostTableQuota, outcome.spent)
			assert.Equal(t, map[string]any{"reason": tc.reason}, outcome.record)
			assert.NotContains(t, outcome.client, "receipt", "a receipt that does not count is still kept from the client")
		})
	}

	t.Run("a stream cut before its cost", func(t *testing.T) {
		for _, upstream := range []upstreamCostUpstream{chatUpstream, messagesUpstream} {
			whole := upstreamCostUsable(upstream, true)
			cut, _, found := strings.Cut(whole, "data: "+upstreamCostReceipt("final", "settled", "USD", upstreamCostReported))
			if upstream == messagesUpstream {
				cut, _, found = strings.Cut(whole, `data: {"type":"message_delta"`)
			}
			require.True(t, found)
			outcome := relayUpstreamCostRequest(t, db, upstreamCostRequest{
				upstream: upstream, client: types.RelayFormatOpenAI, stream: true, settings: upstreamCostSetting, answer: cut,
			})
			assert.Positive(t, outcome.log.Quota)
			assert.Equal(t, outcome.log.PromptTokens+outcome.log.CompletionTokens, outcome.log.Quota, "the table charge of the tokens counted")
			assert.Equal(t, map[string]any{"reason": "no_reader_matched"}, outcome.record)
		}
	})

	t.Run("the cap holds a marked-up cost above the table charge", func(t *testing.T) {
		// 0.01 USD at a markup of 1.1 is 5500 quota, above the table's 1500.
		for _, route := range upstreamCostRoutes {
			extra := upstreamCostBillingMember("settled", "USD", `"0.01"`)
			if route.upstream == chatUpstream && route.stream {
				extra = upstreamCostReceipt("final", "settled", "USD", `"0.01"`)
			}
			outcome := relayUpstreamCostRequest(t, db, upstreamCostRequest{
				upstream: route.upstream, client: route.client, stream: route.stream, settings: upstreamCostCappedSetting,
				answer: upstreamCostAnswer(route.upstream, route.stream, extra),
			})
			assert.Equal(t, upstreamCostTableQuota, outcome.log.Quota, route.name)
			assert.Equal(t, upstreamCostTableQuota, outcome.spent, route.name)
			assert.Equal(t, map[string]any{"cost_usd": "0.01", "markup": 1.1, "capped": true}, outcome.record, route.name)
			assert.NotEqual(t, "tiered_expr", outcome.other["billing_mode"], "the row keeps the table's breakdown, which is what was charged")
		}
	})
}

// A usable cost is charged as cost x markup x the quota of one US dollar on
// every route, with nothing of the table multiplied in, and the upstream's
// receipt never reaches the client.
func TestUpstreamCostBillingChargesTheReportedCost(t *testing.T) {
	db := upstreamCostDB(t)
	messagesEvents := []string{"message_start", "content_block_start", "content_block_delta", "content_block_stop", "message_delta", "message_stop", "ping"}

	for _, route := range upstreamCostRoutes {
		t.Run(route.name, func(t *testing.T) {
			outcome := relayUpstreamCostRequest(t, db, upstreamCostRequest{
				upstream: route.upstream, client: route.client, stream: route.stream, settings: upstreamCostSetting,
				answer: upstreamCostUsable(route.upstream, route.stream),
			})
			assert.Equal(t, upstreamCostCharged, outcome.log.Quota)
			assert.Equal(t, upstreamCostCharged, outcome.spent)
			assert.Equal(t, upstreamCostCharged, outcome.keySpent)
			assert.Equal(t, map[string]any{"cost_usd": "0.000157", "markup": 1.1, "capped": false}, outcome.record)
			assert.Equal(t, 1000, outcome.log.PromptTokens)
			assert.Equal(t, 500, outcome.log.CompletionTokens)

			for _, kept := range []string{"receipt", "vendor", "api_key_id", "11111111-1111-4111-8111-111111111111"} {
				assert.NotContains(t, outcome.client, kept)
			}
			assert.Contains(t, outcome.client, "hello")
			events, data := sseEvents(outcome.client)
			switch {
			case route.stream && route.client == types.RelayFormatOpenAI:
				require.NotEmpty(t, data)
				assert.Equal(t, "[DONE]", data[len(data)-1])
				assert.Equal(t, 1, strings.Count(outcome.client, "[DONE]"))
				assert.True(t, strings.HasSuffix(outcome.client, "data: [DONE]\n\n"))
				assert.Empty(t, events)
			case route.stream:
				require.NotEmpty(t, events)
				assert.Equal(t, "message_start", events[0])
				assert.Equal(t, []string{"message_delta", "message_stop"}, events[len(events)-2:])
				assert.Equal(t, 1, strings.Count(outcome.client, "event: message_stop"))
				assert.Subset(t, messagesEvents, events)
				assert.NotContains(t, outcome.client, "[DONE]")
			}
			// The setting removes nothing else: a Messages answer forwarded
			// as it came keeps the member the cost was read from.
			if route.upstream == messagesUpstream && route.client == types.RelayFormatClaude {
				assert.Contains(t, outcome.client, `"billed_cost_usd":"0.000157"`)
			}
		})
	}

	t.Run("response_drop_fields still removes the member the cost was read from", func(t *testing.T) {
		settings := strings.Replace(upstreamCostSetting, `{"upstream_cost_billing"`, `{"response_drop_fields":["billing"],"upstream_cost_billing"`, 1)
		for _, stream := range []bool{false, true} {
			outcome := relayUpstreamCostRequest(t, db, upstreamCostRequest{
				upstream: messagesUpstream, client: types.RelayFormatClaude, stream: stream, settings: settings,
				answer: upstreamCostUsable(messagesUpstream, stream),
			})
			assert.Equal(t, upstreamCostCharged, outcome.log.Quota)
			assert.NotContains(t, outcome.client, "billing")
			assert.NotContains(t, outcome.client, "billed_cost_usd")
			assert.Contains(t, outcome.client, "hello there")
		}
	})

	t.Run("a number in place of the string, and the rounding", func(t *testing.T) {
		for cost, quota := range map[string]int{
			`0.000157`:     86, // 86.35
			`"0.000003"`:   2,  // 1.65
			`"0.000001"`:   1,  // 0.55
			`"0.0000001"`:  1,  // 0.055 rounds to 0 and is charged 1
			`1e-7`:         1,
			`"0.01"`:       5500,
			`2`:            1_100_000,
			`"1.5e-4"`:     83, // 82.5 rounds away from zero
			`"0.00015699"`: 86, // 86.3445
		} {
			outcome := relayUpstreamCostRequest(t, db, upstreamCostRequest{
				upstream: chatUpstream, client: types.RelayFormatOpenAI, settings: upstreamCostSetting,
				answer: upstreamCostAnswer(chatUpstream, false, upstreamCostBillingMember("settled", "USD", cost)),
			})
			assert.Equal(t, quota, outcome.log.Quota, cost)
			assert.Equal(t, quota, outcome.spent, cost)
		}
	})

	t.Run("two groups with different ratios are charged the same", func(t *testing.T) {
		for _, groupRatio := range []float64{0.5, 3} {
			outcome := relayUpstreamCostRequest(t, db, upstreamCostRequest{
				upstream: messagesUpstream, client: types.RelayFormatClaude, stream: true, settings: upstreamCostSetting,
				groupRatio: groupRatio, answer: upstreamCostUsable(messagesUpstream, true),
			})
			assert.Equal(t, upstreamCostCharged, outcome.log.Quota)
			assert.Equal(t, upstreamCostCharged, outcome.spent)
		}
	})

	t.Run("the cap leaves a marked-up cost below the table charge", func(t *testing.T) {
		outcome := relayUpstreamCostRequest(t, db, upstreamCostRequest{
			upstream: chatUpstream, client: types.RelayFormatOpenAI, stream: true, settings: upstreamCostCappedSetting,
			answer: upstreamCostUsable(chatUpstream, true),
		})
		assert.Equal(t, upstreamCostCharged, outcome.log.Quota)
		assert.Equal(t, map[string]any{"cost_usd": "0.000157", "markup": 1.1, "capped": false}, outcome.record)
	})

	t.Run("a subscription and a balance settle the same charge", func(t *testing.T) {
		for _, stream := range []bool{false, true} {
			request := upstreamCostRequest{
				upstream: chatUpstream, client: types.RelayFormatOpenAI, stream: stream, settings: upstreamCostSetting,
				answer: upstreamCostUsable(chatUpstream, stream),
			}
			balance := relayUpstreamCostRequest(t, db, request)
			request.subscription = true
			plan := relayUpstreamCostRequest(t, db, request)
			assert.Equal(t, upstreamCostCharged, balance.log.Quota)
			assert.Equal(t, upstreamCostCharged, balance.spent)
			assert.Equal(t, upstreamCostCharged, plan.log.Quota)
			assert.Equal(t, int64(upstreamCostCharged), plan.planUsed)
			assert.Zero(t, plan.spent, "a subscription-funded request leaves the balance alone")
			assert.Equal(t, balance.keySpent, plan.keySpent)
			assert.Equal(t, "subscription", plan.other["billing_source"])
		}
	})

	t.Run("only the channel that answered counts", func(t *testing.T) {
		// The first channel's answer carries a cost and is then refused for
		// having no finish reason and no usage.
		failed := &upstreamCostRequest{
			upstream: chatUpstream,
			settings: strings.Replace(upstreamCostSetting, `{"upstream_cost_billing"`, `{"interrupted_answer":"error","upstream_cost_billing"`, 1),
			answer:   `{"id":"c0","object":"chat.completion","model":"m","choices":[{"index":0,"message":{"role":"assistant","content":"hel"}}],` + upstreamCostBillingMember("settled", "USD", `"0.5"`) + `}`,
		}
		answered := relayUpstreamCostRequest(t, db, upstreamCostRequest{
			upstream: chatUpstream, client: types.RelayFormatOpenAI, settings: upstreamCostSetting,
			answer: upstreamCostUsable(chatUpstream, false), firstAttempt: failed,
		})
		assert.Equal(t, upstreamCostCharged, answered.log.Quota)
		assert.Equal(t, "0.000157", answered.record["cost_usd"])

		withoutCost := relayUpstreamCostRequest(t, db, upstreamCostRequest{
			upstream: chatUpstream, client: types.RelayFormatOpenAI, settings: upstreamCostSetting,
			answer: upstreamCostAnswer(chatUpstream, false, ""), firstAttempt: failed,
		})
		assert.Equal(t, upstreamCostTableQuota, withoutCost.log.Quota)
		assert.Equal(t, map[string]any{"reason": "no_reader_matched"}, withoutCost.record)

		settingOff := relayUpstreamCostRequest(t, db, upstreamCostRequest{
			upstream: chatUpstream, client: types.RelayFormatOpenAI, settings: `{}`,
			answer: upstreamCostUsable(chatUpstream, false), firstAttempt: failed,
		})
		assert.Equal(t, upstreamCostTableQuota, settingOff.log.Quota)
		assert.Nil(t, settingOff.record)
	})

	t.Run("the log row for an administrator and for the caller", func(t *testing.T) {
		outcome := relayUpstreamCostRequest(t, db, upstreamCostRequest{
			upstream: messagesUpstream, client: types.RelayFormatClaude, settings: upstreamCostSetting,
			groupRatio: 3, answer: upstreamCostUsable(messagesUpstream, false),
		})
		// The stored row is what an administrator is sent.
		assert.Equal(t, map[string]any{"cost_usd": "0.000157", "markup": 1.1, "capped": false}, outcome.record)

		logs, _, err := model.GetUserLogs(outcome.userID, model.LogFilter{}, 0, 10)
		require.NoError(t, err)
		require.Len(t, logs, 1)
		assert.Equal(t, upstreamCostCharged, logs[0].Quota)
		for _, withheld := range []string{"admin_info", "upstream_cost", "cost_usd", "0.000157", "markup", "capped"} {
			assert.NotContains(t, logs[0].Other, withheld)
		}
		var seen map[string]any
		require.NoError(t, common.UnmarshalJsonStr(logs[0].Other, &seen))
		// The caller's row reads as one priced by an expression he is not
		// shown: a dynamic price with no tier, and no ratio that was applied.
		assert.Equal(t, "tiered_expr", seen["billing_mode"])
		assert.NotContains(t, seen, "expr_b64")
		assert.NotContains(t, seen, "matched_tier")
		assert.Equal(t, float64(0), seen["model_ratio"])
		assert.Equal(t, float64(0), seen["completion_ratio"])
		assert.Equal(t, float64(1), seen["group_ratio"])
		assert.Equal(t, float64(-1), seen["user_group_ratio"])
	})
}

// With the setting off the same upstream bytes are relayed and charged as
// before: the table charge, no record, and every line forwarded.
func TestUpstreamCostBillingOffChangesNothing(t *testing.T) {
	db := upstreamCostDB(t)
	for _, route := range upstreamCostRoutes {
		t.Run(route.name, func(t *testing.T) {
			answer := upstreamCostUsable(route.upstream, route.stream)
			outcome := relayUpstreamCostRequest(t, db, upstreamCostRequest{
				upstream: route.upstream, client: route.client, stream: route.stream, settings: `{}`, answer: answer,
			})
			assert.Equal(t, upstreamCostTableQuota, outcome.log.Quota)
			assert.Equal(t, upstreamCostTableQuota, outcome.spent)
			assert.Equal(t, upstreamCostTableQuota, outcome.keySpent)
			assert.Nil(t, outcome.record)
			assert.NotContains(t, outcome.log.Other, "upstream_cost")
			assert.NotEqual(t, "tiered_expr", outcome.other["billing_mode"])
			assert.Equal(t, float64(1), outcome.other["model_ratio"])

			passthrough := route.upstream == chatUpstream && route.client == types.RelayFormatOpenAI ||
				route.upstream == messagesUpstream && route.client == types.RelayFormatClaude
			switch {
			case passthrough && !route.stream:
				assert.Equal(t, answer, outcome.client)
			case passthrough && route.upstream == chatUpstream:
				// Every line but the usage chunk the client did not ask for.
				lines := []string{upstreamCostChatStreamLines[0], upstreamCostChatStreamLines[1], upstreamCostReceipt("final", "settled", "USD", upstreamCostReported), "[DONE]"}
				assert.Equal(t, "data: "+strings.Join(lines, "\n\ndata: ")+"\n\n", outcome.client)
			case passthrough:
				_, sent := sseEvents(answer)
				_, received := sseEvents(outcome.client)
				assert.Equal(t, sent, received)
			}
		})
	}
}

// A channel that serves several groups charges each the reported cost at the
// markup markup_by_group gives its group, else at markup. A group with
// neither is charged the table charge.
func TestUpstreamCostBillingMarkupByGroup(t *testing.T) {
	db := upstreamCostDB(t)
	oldRatios := ratio_setting.GroupRatio2JSONString()
	require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"default":1,"basic":2,"plus":3}`))
	t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(oldRatios)) })

	const (
		// 0.000157 USD is 78.5 quota: 117.75 at 1.5 and 109.9 at 1.4.
		basicCharged = 118
		plusCharged  = 110
		// The table charge carries each group's ratio.
		basicTable = 2 * upstreamCostTableQuota
		plusTable  = 3 * upstreamCostTableQuota

		byGroup        = `{"upstream_cost_billing":{"markup_by_group":{"basic":1.5,"plus":1.4},` + upstreamCostReaders + `}}`
		byGroupCapped  = `{"upstream_cost_billing":{"cap":true,"markup_by_group":{"basic":1.5,"plus":1.4},` + upstreamCostReaders + `}}`
		basicOnly      = `{"upstream_cost_billing":{"markup_by_group":{"basic":1.5},` + upstreamCostReaders + `}}`
		basicAndMarkup = `{"upstream_cost_billing":{"markup":1.1,"markup_by_group":{"basic":1.5},` + upstreamCostReaders + `}}`
	)
	costRecord := func(cost string, markup float64, capped bool) map[string]any {
		return map[string]any{"cost_usd": cost, "markup": markup, "capped": capped}
	}

	t.Run("a group with no markup is charged the table charge", func(t *testing.T) {
		for _, route := range upstreamCostRoutes {
			outcome := relayUpstreamCostRequest(t, db, upstreamCostRequest{
				upstream: route.upstream, client: route.client, stream: route.stream, settings: basicOnly,
				group: "plus", answer: upstreamCostUsable(route.upstream, route.stream),
			})
			assert.Equal(t, "plus", outcome.log.Group, route.name)
			assert.Equal(t, plusTable, outcome.log.Quota, route.name)
			assert.Equal(t, plusTable, outcome.spent, route.name)
			assert.Equal(t, map[string]any{"reason": "group_not_named"}, outcome.record, route.name)
			assert.NotEqual(t, "tiered_expr", outcome.other["billing_mode"], "the row keeps the table's breakdown, which is what was charged")
			// The receipt is kept from the client whatever the group.
			for _, kept := range []string{"receipt", "vendor", "api_key_id"} {
				assert.NotContains(t, outcome.client, kept, route.name)
			}
			assert.Contains(t, outcome.client, "hello", route.name)
			if route.stream && route.client == types.RelayFormatOpenAI {
				assert.Equal(t, 1, strings.Count(outcome.client, "[DONE]"), route.name)
				assert.True(t, strings.HasSuffix(outcome.client, "data: [DONE]\n\n"), route.name)
			}
		}

		logs, _, err := model.GetUserLogs(relayUpstreamCostRequest(t, db, upstreamCostRequest{
			upstream: chatUpstream, client: types.RelayFormatOpenAI, settings: basicOnly,
			group: "plus", answer: upstreamCostUsable(chatUpstream, false),
		}).userID, model.LogFilter{}, 0, 10)
		require.NoError(t, err)
		require.Len(t, logs, 1)
		assert.NotContains(t, logs[0].Other, "group_not_named", "the reason is the administrator's")
	})

	t.Run("two groups pay the same cost at their own markups", func(t *testing.T) {
		for _, route := range upstreamCostRoutes {
			request := upstreamCostRequest{
				upstream: route.upstream, client: route.client, stream: route.stream, settings: byGroup,
				group: "basic", answer: upstreamCostUsable(route.upstream, route.stream),
			}
			basic := relayUpstreamCostRequest(t, db, request)
			request.group = "plus"
			plus := relayUpstreamCostRequest(t, db, request)

			assert.Equal(t, "basic", basic.log.Group, route.name)
			assert.Equal(t, basicCharged, basic.log.Quota, route.name)
			assert.Equal(t, basicCharged, basic.spent, route.name)
			assert.Equal(t, costRecord("0.000157", 1.5, false), basic.record, route.name)
			assert.Equal(t, "plus", plus.log.Group, route.name)
			assert.Equal(t, plusCharged, plus.log.Quota, route.name)
			assert.Equal(t, plusCharged, plus.spent, route.name)
			assert.Equal(t, costRecord("0.000157", 1.4, false), plus.record, route.name)
			assert.NotContains(t, basic.client, "receipt", route.name)
		}
	})

	t.Run("a group the setting does not name takes its markup", func(t *testing.T) {
		request := upstreamCostRequest{
			upstream: messagesUpstream, client: types.RelayFormatClaude, stream: true, settings: basicAndMarkup,
			group: "plus", answer: upstreamCostUsable(messagesUpstream, true),
		}
		unnamed := relayUpstreamCostRequest(t, db, request)
		assert.Equal(t, upstreamCostCharged, unnamed.log.Quota)
		assert.Equal(t, costRecord("0.000157", 1.1, false), unnamed.record)

		request.group = "basic"
		named := relayUpstreamCostRequest(t, db, request)
		assert.Equal(t, basicCharged, named.log.Quota)
		assert.Equal(t, costRecord("0.000157", 1.5, false), named.record)

		// A name is compared as it is written.
		request.group = "Basic"
		otherCase := relayUpstreamCostRequest(t, db, request)
		assert.Equal(t, upstreamCostCharged, otherCase.log.Quota)
		assert.Equal(t, costRecord("0.000157", 1.1, false), otherCase.record)
	})

	t.Run("the cap is the table charge of the request's own group", func(t *testing.T) {
		charge := func(group, cost string, stream bool) upstreamCostOutcome {
			return relayUpstreamCostRequest(t, db, upstreamCostRequest{
				upstream: messagesUpstream, client: types.RelayFormatClaude, stream: stream, settings: byGroupCapped,
				group: group, answer: upstreamCostAnswer(messagesUpstream, stream, upstreamCostBillingMember("settled", "USD", cost)),
			})
		}
		for _, stream := range []bool{false, true} {
			// 0.005 USD is 3750 quota at 1.5, above the 3000 of the basic
			// group's table, and 3500 at 1.4, below the 4500 of the plus
			// group's.
			basic := charge("basic", `"0.005"`, stream)
			assert.Equal(t, basicTable, basic.log.Quota)
			assert.Equal(t, basicTable, basic.spent)
			assert.Equal(t, costRecord("0.005", 1.5, true), basic.record)
			assert.NotEqual(t, "tiered_expr", basic.other["billing_mode"])
			plus := charge("plus", `"0.005"`, stream)
			assert.Equal(t, 3500, plus.log.Quota)
			assert.Equal(t, 3500, plus.spent)
			assert.Equal(t, costRecord("0.005", 1.4, false), plus.record)

			// 0.01 USD is above both tables: each group's cap is its own.
			assert.Equal(t, basicTable, charge("basic", `"0.01"`, stream).log.Quota)
			dear := charge("plus", `"0.01"`, stream)
			assert.Equal(t, plusTable, dear.log.Quota)
			assert.Equal(t, costRecord("0.01", 1.4, true), dear.record)

			// Below the table, the marked-up cost.
			cheap := charge("basic", upstreamCostReported, stream)
			assert.Equal(t, basicCharged, cheap.log.Quota)
			assert.Equal(t, costRecord("0.000157", 1.5, false), cheap.record)
		}
	})

	t.Run("a key answered in the second group it tried pays that group's markup", func(t *testing.T) {
		// The first group's channel answers with a cost and is then refused
		// for having no finish reason and no usage.
		failed := &upstreamCostRequest{
			upstream: chatUpstream, group: "basic",
			settings: strings.Replace(byGroup, `{"upstream_cost_billing"`, `{"interrupted_answer":"error","upstream_cost_billing"`, 1),
			answer:   `{"id":"c0","object":"chat.completion","model":"m","choices":[{"index":0,"message":{"role":"assistant","content":"hel"}}],` + upstreamCostBillingMember("settled", "USD", `"0.5"`) + `}`,
		}
		for _, stream := range []bool{false, true} {
			answered := relayUpstreamCostRequest(t, db, upstreamCostRequest{
				upstream: chatUpstream, client: types.RelayFormatOpenAI, stream: stream, settings: byGroup,
				group: "plus", answer: upstreamCostUsable(chatUpstream, stream), firstAttempt: failed,
			})
			assert.Equal(t, "plus", answered.log.Group)
			assert.Equal(t, plusCharged, answered.log.Quota)
			assert.Equal(t, plusCharged, answered.spent)
			assert.Equal(t, costRecord("0.000157", 1.4, false), answered.record)
		}

		unnamed := relayUpstreamCostRequest(t, db, upstreamCostRequest{
			upstream: chatUpstream, client: types.RelayFormatOpenAI, settings: basicOnly,
			group: "plus", answer: upstreamCostUsable(chatUpstream, false), firstAttempt: failed,
		})
		assert.Equal(t, plusTable, unnamed.log.Quota)
		assert.Equal(t, map[string]any{"reason": "group_not_named"}, unnamed.record)
	})

	t.Run("a subscription and a balance settle the same charge", func(t *testing.T) {
		for _, stream := range []bool{false, true} {
			request := upstreamCostRequest{
				upstream: chatUpstream, client: types.RelayFormatOpenAI, stream: stream, settings: byGroup,
				group: "basic", answer: upstreamCostUsable(chatUpstream, stream),
			}
			balance := relayUpstreamCostRequest(t, db, request)
			request.subscription = true
			plan := relayUpstreamCostRequest(t, db, request)
			assert.Equal(t, basicCharged, balance.log.Quota)
			assert.Equal(t, basicCharged, balance.spent)
			assert.Equal(t, basicCharged, plan.log.Quota)
			assert.Equal(t, int64(basicCharged), plan.planUsed)
			assert.Zero(t, plan.spent, "a subscription-funded request leaves the balance alone")
			assert.Equal(t, balance.keySpent, plan.keySpent)
		}
	})

	t.Run("the log row for an administrator and for the caller", func(t *testing.T) {
		outcome := relayUpstreamCostRequest(t, db, upstreamCostRequest{
			upstream: chatUpstream, client: types.RelayFormatOpenAI, stream: true, settings: byGroup,
			group: "basic", answer: upstreamCostUsable(chatUpstream, true),
		})
		// The stored row is what an administrator is sent.
		assert.Equal(t, costRecord("0.000157", 1.5, false), outcome.record)

		logs, _, err := model.GetUserLogs(outcome.userID, model.LogFilter{}, 0, 10)
		require.NoError(t, err)
		require.Len(t, logs, 1)
		assert.Equal(t, basicCharged, logs[0].Quota)
		for _, withheld := range []string{"admin_info", "upstream_cost", "cost_usd", "0.000157", "markup", "capped"} {
			assert.NotContains(t, logs[0].Other, withheld)
		}
		var seen map[string]any
		require.NoError(t, common.UnmarshalJsonStr(logs[0].Other, &seen))
		assert.Equal(t, "tiered_expr", seen["billing_mode"])
		assert.Equal(t, float64(1), seen["group_ratio"])
	})
}

// A Responses-format answer forwarded as it came states its cost in a member
// of the buffered body or of a stream event. The readers are run on the
// upstream's bytes, so a channel may read a member and keep it from the
// client, and the charge is what the other two formats settle.
func TestUpstreamCostBillingOnResponsesAnswers(t *testing.T) {
	db := upstreamCostDB(t)
	oldRatios := ratio_setting.GroupRatio2JSONString()
	require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"default":1,"basic":2,"plus":3}`))
	t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(oldRatios)) })

	const (
		// 0.000157 USD is 78.5 quota: 117.75 at 1.5 and 109.9 at 1.4.
		basicCharged = 118
		plusCharged  = 110
		// The table charge carries each group's ratio.
		basicTable = 2 * upstreamCostTableQuota
		plusTable  = 3 * upstreamCostTableQuota

		// One reader for the buffered body and one for a stream's last event.
		readers = `"readers":[` +
			`{"path":"billing.billed_cost_usd","require":{"object":"response","billing.status":"settled","billing.currency":"USD"}},` +
			`{"path":"response.billing.billed_cost_usd","require":{"type":"response.completed","response.billing.status":"settled","response.billing.currency":"USD"}}]`
		byGroup       = `{"upstream_cost_billing":{"markup_by_group":{"basic":1.5,"plus":1.4},` + readers + `}}`
		byGroupCapped = `{"upstream_cost_billing":{"cap":true,"markup_by_group":{"basic":1.5,"plus":1.4},` + readers + `}}`
		readAndRemove = `{"response_drop_fields":["billing","response.billing"],"upstream_cost_billing":{"cap":true,"markup_by_group":{"basic":1.5,"plus":1.4},` + readers + `}}`
	)
	costRecord := func(cost string, markup float64, capped bool) map[string]any {
		return map[string]any{"cost_usd": cost, "markup": markup, "capped": capped}
	}
	relay := func(t *testing.T, stream bool, settings, group, answer string) upstreamCostOutcome {
		t.Helper()
		return relayUpstreamCostRequest(t, db, upstreamCostRequest{
			upstream: responsesUpstream, client: types.RelayFormatOpenAIResponses, stream: stream,
			settings: settings, group: group, answer: answer,
		})
	}
	shapes := []struct {
		name   string
		stream bool
	}{{name: "buffered"}, {name: "streamed", stream: true}}

	t.Run("without a usable cost the table charge stays", func(t *testing.T) {
		for _, shape := range shapes {
			off := relay(t, shape.stream, `{}`, "basic", upstreamCostUsable(responsesUpstream, shape.stream))
			assert.Equal(t, basicTable, off.log.Quota, shape.name)
			assert.Nil(t, off.record, shape.name)
			assert.Contains(t, off.client, `"billed_cost_usd":"0.000157"`, "with the setting off the answer is sent as it came")

			noMember := relay(t, shape.stream, byGroup, "basic", upstreamCostAnswer(responsesUpstream, shape.stream, ""))
			assert.Equal(t, basicTable, noMember.log.Quota, shape.name)
			assert.Equal(t, basicTable, noMember.spent, shape.name)
			assert.Equal(t, map[string]any{"reason": "no_reader_matched"}, noMember.record, shape.name)

			pending := relay(t, shape.stream, byGroup, "basic", upstreamCostAnswer(responsesUpstream, shape.stream, upstreamCostBillingMember("pending", "USD", upstreamCostReported)))
			assert.Equal(t, basicTable, pending.log.Quota, shape.name)
			assert.Equal(t, map[string]any{"reason": "requirement_failed"}, pending.record, shape.name)

			unnamed := relay(t, shape.stream, byGroup, "default", upstreamCostUsable(responsesUpstream, shape.stream))
			assert.Equal(t, upstreamCostTableQuota, unnamed.log.Quota, shape.name)
			assert.Equal(t, map[string]any{"reason": "group_not_named"}, unnamed.record, shape.name)
		}
	})

	t.Run("two groups are charged the cost at their own markup", func(t *testing.T) {
		for _, shape := range shapes {
			basic := relay(t, shape.stream, byGroup, "basic", upstreamCostUsable(responsesUpstream, shape.stream))
			assert.Equal(t, "basic", basic.log.Group, shape.name)
			assert.Equal(t, basicCharged, basic.log.Quota, shape.name)
			assert.Equal(t, basicCharged, basic.spent, shape.name)
			assert.Equal(t, basicCharged, basic.keySpent, shape.name)
			assert.Equal(t, costRecord("0.000157", 1.5, false), basic.record, shape.name)
			assert.Equal(t, 1000, basic.log.PromptTokens, shape.name)
			assert.Equal(t, 500, basic.log.CompletionTokens, shape.name)

			plus := relay(t, shape.stream, byGroup, "plus", upstreamCostUsable(responsesUpstream, shape.stream))
			assert.Equal(t, "plus", plus.log.Group, shape.name)
			assert.Equal(t, plusCharged, plus.log.Quota, shape.name)
			assert.Equal(t, plusCharged, plus.spent, shape.name)
			assert.Equal(t, costRecord("0.000157", 1.4, false), plus.record, shape.name)

			// The event or body a reader matched is one of the format: it
			// is sent like any other, as it came.
			assert.Contains(t, basic.client, `"billed_cost_usd":"0.000157"`, shape.name)
			if shape.stream {
				events, data := sseEvents(basic.client)
				assert.Equal(t, []string{"response.created", "response.output_text.delta", "response.completed"}, events)
				assert.Len(t, data, 3)
			} else {
				assert.Equal(t, upstreamCostUsable(responsesUpstream, false), basic.client)
			}
		}
	})

	t.Run("the cap leaves the table charge when the marked-up cost is above it", func(t *testing.T) {
		for _, shape := range shapes {
			below := relay(t, shape.stream, byGroupCapped, "basic", upstreamCostUsable(responsesUpstream, shape.stream))
			assert.Equal(t, basicCharged, below.log.Quota, shape.name)
			assert.Equal(t, costRecord("0.000157", 1.5, false), below.record, shape.name)

			// 0.01 USD at 1.5 is 7500, above the group's table charge of 3000.
			costly := upstreamCostAnswer(responsesUpstream, shape.stream, upstreamCostBillingMember("settled", "USD", `"0.01"`))
			above := relay(t, shape.stream, byGroupCapped, "basic", costly)
			assert.Equal(t, basicTable, above.log.Quota, shape.name)
			assert.Equal(t, basicTable, above.spent, shape.name)
			assert.Equal(t, costRecord("0.01", 1.5, true), above.record, shape.name)

			uncapped := relay(t, shape.stream, byGroup, "basic", costly)
			assert.Equal(t, 7500, uncapped.log.Quota, shape.name)
			assert.Equal(t, costRecord("0.01", 1.5, false), uncapped.record, shape.name)
		}
	})

	t.Run("a reader that requires the event's type matches that event alone", func(t *testing.T) {
		// The first event's response states another cost in the same member.
		answer := strings.Replace(upstreamCostUsable(responsesUpstream, true), `"status":"in_progress","model":"m"`,
			`"status":"in_progress","model":"m",`+upstreamCostBillingMember("settled", "USD", `"0.5"`), 1)
		require.Contains(t, answer, `"billed_cost_usd":"0.5"`)

		last := relay(t, true, byGroup, "basic", answer)
		assert.Equal(t, basicCharged, last.log.Quota)
		assert.Equal(t, costRecord("0.000157", 1.5, false), last.record)

		// 0.5 USD at 1.5 is 375000: the later event's cost is not read.
		first := relay(t, true, strings.Replace(byGroup, `"type":"response.completed"`, `"type":"response.created"`, 1), "basic", answer)
		assert.Equal(t, 375000, first.log.Quota)
		assert.Equal(t, costRecord("0.5", 1.5, false), first.record)
	})

	t.Run("a stream that is cut or fails before the last event is charged the table charge", func(t *testing.T) {
		lines := strings.Split(upstreamCostUsable(responsesUpstream, true), "\n\n")
		for name, answer := range map[string]string{
			"cut":    strings.Join(lines[:2], "\n\n") + "\n\n",
			"failed": strings.Join(lines[:2], "\n\n") + "\n\n" + `data: {"type":"response.failed","response":{"id":"resp_1","object":"response","status":"failed","model":"m","error":{"code":"server_error","message":"failed"},"usage":{"input_tokens":1000,"output_tokens":200,"total_tokens":1200}}}` + "\n\n",
		} {
			require.NotContains(t, answer, "billed_cost_usd", name)
			off := relay(t, true, `{}`, "basic", answer)
			require.Positive(t, off.log.Quota, name)
			on := relay(t, true, byGroup, "basic", answer)
			assert.Equal(t, off.log.Quota, on.log.Quota, name)
			assert.Equal(t, off.log.Quota, on.spent, name)
			assert.Equal(t, map[string]any{"reason": "no_reader_matched"}, on.record, name)
			assert.Equal(t, off.client, on.client, name)
		}
	})

	t.Run("a channel that reads a member and removes it charges by the cost and sends none of it", func(t *testing.T) {
		for _, shape := range shapes {
			for group, charged := range map[string]int{"basic": basicCharged, "plus": plusCharged} {
				outcome := relay(t, shape.stream, readAndRemove, group, upstreamCostUsable(responsesUpstream, shape.stream))
				assert.Equal(t, charged, outcome.log.Quota, shape.name)
				assert.Equal(t, charged, outcome.spent, shape.name)
				assert.Equal(t, "0.000157", outcome.record["cost_usd"], shape.name)
				assert.Equal(t, false, outcome.record["capped"], shape.name)
				for _, removed := range []string{"billing", "billed_cost_usd", "0.000157", "effective_discount_percent"} {
					assert.NotContains(t, outcome.client, removed, shape.name)
				}
				// Nothing else is taken from the answer.
				if !shape.stream {
					assert.Equal(t, upstreamCostAnswer(responsesUpstream, false, ""), outcome.client)
					continue
				}
				_, want := sseEvents(upstreamCostAnswer(responsesUpstream, true, ""))
				events, got := sseEvents(outcome.client)
				assert.Equal(t, want[:len(want)-1], got, "every event but the upstream's [DONE]")
				assert.Equal(t, []string{"response.created", "response.output_text.delta", "response.completed"}, events)
			}
		}
	})

	t.Run("a subscription and a balance settle the same charge", func(t *testing.T) {
		for _, shape := range shapes {
			request := upstreamCostRequest{
				upstream: responsesUpstream, client: types.RelayFormatOpenAIResponses, stream: shape.stream, settings: readAndRemove,
				group: "basic", answer: upstreamCostUsable(responsesUpstream, shape.stream),
			}
			balance := relayUpstreamCostRequest(t, db, request)
			request.subscription = true
			plan := relayUpstreamCostRequest(t, db, request)
			assert.Equal(t, basicCharged, balance.log.Quota, shape.name)
			assert.Equal(t, basicCharged, balance.spent, shape.name)
			assert.Equal(t, basicCharged, plan.log.Quota, shape.name)
			assert.Equal(t, int64(basicCharged), plan.planUsed, shape.name)
			assert.Zero(t, plan.spent, "a subscription-funded request leaves the balance alone")
			assert.Equal(t, balance.keySpent, plan.keySpent, shape.name)
			assert.Equal(t, "subscription", plan.other["billing_source"], shape.name)
		}
	})

	t.Run("the log row for an administrator and for the caller", func(t *testing.T) {
		for _, shape := range shapes {
			outcome := relay(t, shape.stream, readAndRemove, "basic", upstreamCostUsable(responsesUpstream, shape.stream))
			// The stored row is what an administrator is sent.
			assert.Equal(t, costRecord("0.000157", 1.5, false), outcome.record, shape.name)

			logs, _, err := model.GetUserLogs(outcome.userID, model.LogFilter{}, 0, 10)
			require.NoError(t, err)
			require.Len(t, logs, 1)
			assert.Equal(t, basicCharged, logs[0].Quota, shape.name)
			for _, withheld := range []string{"admin_info", "upstream_cost", "cost_usd", "0.000157", "markup", "capped"} {
				assert.NotContains(t, logs[0].Other, withheld, shape.name)
				assert.NotContains(t, outcome.client, withheld, shape.name)
			}
			var seen map[string]any
			require.NoError(t, common.UnmarshalJsonStr(logs[0].Other, &seen))
			assert.Equal(t, "tiered_expr", seen["billing_mode"], shape.name)
			assert.Equal(t, float64(1), seen["group_ratio"], shape.name)
		}
	})
}

// While a channel charges by the upstream's cost, a data line of a Chat
// Completions stream that is no line of that format reaches no client and no
// conversion: the cost readers read it and nothing else does. The answer and
// the charge are those of the same stream without it.
func TestUpstreamCostForeignLinesOfAChatStream(t *testing.T) {
	db := upstreamCostDB(t)
	chunks := upstreamCostChatStreamLines
	receipt := upstreamCostReceipt("final", "settled", "USD", upstreamCostReported)
	relay := func(t *testing.T, client types.RelayFormat, settings string, answer string) upstreamCostOutcome {
		t.Helper()
		return relayUpstreamCostRequest(t, db, upstreamCostRequest{upstream: chatUpstream, client: client, stream: true, settings: settings, answer: answer})
	}

	t.Run("a Chat Completions client receives the upstream's first line without the setting and not with it", func(t *testing.T) {
		answer := upstreamCostStream(true, upstreamCostWith(chunks, upstreamCostForeignLine, 0)...)
		off := relay(t, types.RelayFormatOpenAI, `{}`, answer)
		_, data := sseEvents(off.client)
		require.NotEmpty(t, data)
		assert.Equal(t, upstreamCostForeignLine, data[0], "a channel without the setting forwards every line")
		assert.Equal(t, upstreamCostTableQuota, off.log.Quota)
		assert.Nil(t, off.record)

		on := relay(t, types.RelayFormatOpenAI, upstreamCostSetting, answer)
		_, data = sseEvents(on.client)
		require.NotEmpty(t, data)
		assert.Equal(t, chunks[0], data[0], "the client's first data line is the stream's first chunk")
		assertNoForeignLine(t, on.client)
	})

	placements := []struct {
		name    string
		lines   []string
		receipt bool
	}{
		{name: "first", lines: upstreamCostWith(chunks, upstreamCostForeignLine, 0)},
		{name: "in the middle", lines: upstreamCostWith(chunks, upstreamCostForeignLine, 1)},
		{name: "last before the end marker", lines: upstreamCostWith(chunks, upstreamCostForeignLine, len(chunks))},
		{name: "twice", lines: upstreamCostWith(chunks, upstreamCostForeignLine, 0, 2)},
		{name: "first, with the receipt that carries the cost last", lines: append(upstreamCostWith(chunks, upstreamCostForeignLine, 0), receipt), receipt: true},
	}
	for _, client := range upstreamCostClients {
		t.Run(client.name, func(t *testing.T) {
			// The same stream without a line of the upstream's own.
			plain := relay(t, client.format, upstreamCostSetting, upstreamCostStream(true, chunks...))
			require.Equal(t, upstreamCostTableQuota, plain.log.Quota)
			require.Equal(t, map[string]any{"reason": "no_reader_matched"}, plain.record)
			require.Contains(t, plain.client, "hello")
			require.Contains(t, plain.client, " there")
			if client.format == types.RelayFormatOpenAI {
				require.True(t, strings.HasSuffix(plain.client, "data: [DONE]\n\n"))
			}

			for _, placement := range placements {
				outcome := relay(t, client.format, upstreamCostSetting, upstreamCostStream(true, placement.lines...))
				// Every chunk in order, the text whole, the closing events
				// and the end marker of the client's format.
				assert.Equal(t, plain.sent(), outcome.sent(), placement.name)
				assertNoForeignLine(t, outcome.client, placement.name)
				assert.Equal(t, plain.log.PromptTokens, outcome.log.PromptTokens, placement.name)
				assert.Equal(t, plain.log.CompletionTokens, outcome.log.CompletionTokens, placement.name)
				if !placement.receipt {
					assert.Equal(t, upstreamCostTableQuota, outcome.log.Quota, placement.name)
					assert.Equal(t, upstreamCostTableQuota, outcome.spent, placement.name)
					assert.Equal(t, plain.record, outcome.record, placement.name)
					continue
				}
				assert.Equal(t, upstreamCostCharged, outcome.log.Quota, placement.name)
				assert.Equal(t, upstreamCostCharged, outcome.spent, placement.name)
				assert.Equal(t, map[string]any{"cost_usd": "0.000157", "markup": 1.1, "capped": false}, outcome.record, placement.name)

				// The caller's own log row holds none of it either, and
				// none of the administrator's.
				logs, _, err := model.GetUserLogs(outcome.userID, model.LogFilter{}, 0, 10)
				require.NoError(t, err)
				require.Len(t, logs, 1)
				assertNoForeignLine(t, logs[0].Other, placement.name)
				for _, withheld := range []string{"admin_info", "upstream_cost", "cost_usd", "0.000157", "markup", "capped"} {
					assert.NotContains(t, logs[0].Other, withheld, placement.name)
					assert.NotContains(t, outcome.client, withheld, placement.name)
				}
			}
		})
	}

	t.Run("a data line that is no JSON object is forwarded without the setting and withheld with it", func(t *testing.T) {
		plain := relay(t, types.RelayFormatOpenAI, upstreamCostSetting, upstreamCostStream(true, chunks...))
		for _, line := range []string{`"keepalive"`, `["keepalive"]`, `7`, `null`, `keepalive`} {
			answer := upstreamCostStream(true, upstreamCostWith(chunks, line, 1)...)
			off := relay(t, types.RelayFormatOpenAI, `{}`, answer)
			_, data := sseEvents(off.client)
			assert.Contains(t, data, line)
			on := relay(t, types.RelayFormatOpenAI, upstreamCostSetting, answer)
			assert.Equal(t, plain.sent(), on.sent(), line)
			assert.Equal(t, plain.log.Quota, on.log.Quota, line)
		}
	})

	t.Run("an error line of the upstream is handed on as without the setting", func(t *testing.T) {
		const failed = `{"error":{"message":"the model is overloaded","type":"server_error","code":"overloaded"}}`
		answer := upstreamCostStream(true, chunks[0], failed)
		for _, client := range upstreamCostClients {
			request := upstreamCostRequest{upstream: chatUpstream, client: client.format, stream: true, settings: `{}`, answer: answer, mayFail: true}
			off := relayUpstreamCostRequest(t, db, request)
			request.settings = upstreamCostSetting
			on := relayUpstreamCostRequest(t, db, request)
			assert.Equal(t, off.sent(), on.sent(), client.name)
			assert.Equal(t, off.failure, on.failure, client.name)
			assert.Equal(t, off.log.Quota, on.log.Quota, client.name)
			if client.format == types.RelayFormatOpenAI {
				assert.Contains(t, on.client, `{"error":{"message":"the model is overloaded"`)
			}
		}
	})

	t.Run("a stream cut after a foreign first line is charged the table charge", func(t *testing.T) {
		for _, client := range upstreamCostClients {
			request := upstreamCostRequest{upstream: chatUpstream, client: client.format, stream: true, settings: upstreamCostSetting, mayFail: true}
			request.answer = upstreamCostStream(false, chunks[0])
			plain := relayUpstreamCostRequest(t, db, request)
			request.answer = upstreamCostStream(false, upstreamCostForeignLine, chunks[0])
			cut := relayUpstreamCostRequest(t, db, request)
			assert.Equal(t, plain.sent(), cut.sent(), client.name)
			assertNoForeignLine(t, cut.client, client.name)
			assert.Equal(t, plain.failure, cut.failure, client.name)
			assert.Equal(t, plain.log.Quota, cut.log.Quota, client.name)
			assert.Equal(t, plain.spent, cut.spent, client.name)
			assert.Equal(t, plain.record, cut.record, client.name)
			if plain.failure == "" {
				assert.Positive(t, cut.log.Quota, client.name)
				assert.Equal(t, map[string]any{"reason": "no_reader_matched"}, cut.record, client.name)
			}

			// Cut before any line of the format: the stream is one without
			// an event.
			request.answer = ""
			none := relayUpstreamCostRequest(t, db, request)
			request.answer = upstreamCostStream(false, upstreamCostForeignLine)
			only := relayUpstreamCostRequest(t, db, request)
			assert.Equal(t, none.sent(), only.sent(), client.name)
			assertNoForeignLine(t, only.client, client.name)
			assert.Equal(t, none.failure, only.failure, client.name)
			assert.Equal(t, none.log.Quota, only.log.Quota, client.name)
			assert.Equal(t, none.record, only.record, client.name)
		}
	})
}

// The same on a Messages stream: an event whose type is none of the format's
// is read by the cost readers alone, and every event of the format arrives
// as it does without the setting.
func TestUpstreamCostForeignEventsOfAMessagesStream(t *testing.T) {
	db := upstreamCostDB(t)
	// Every event type of the format but the error, which ends a stream.
	events := upstreamCostWith(upstreamCostLines(messagesUpstream, upstreamCostBillingMember("settled", "USD", upstreamCostReported)), `{"type":"ping"}`, 1)
	relay := func(t *testing.T, client types.RelayFormat, settings string, lines ...string) upstreamCostOutcome {
		t.Helper()
		return relayUpstreamCostRequest(t, db, upstreamCostRequest{upstream: messagesUpstream, client: client, stream: true, settings: settings, answer: upstreamCostStream(false, lines...)})
	}

	t.Run("every event type of the format arrives, and an unknown one without the setting alone", func(t *testing.T) {
		mixed := upstreamCostWith(events, upstreamCostForeignLine, 0)
		off := relay(t, types.RelayFormatClaude, `{}`, mixed...)
		names, data := sseEvents(off.client)
		assert.Equal(t, mixed, data, "a channel without the setting forwards every event")
		assert.Equal(t, upstreamCostTableQuota, off.log.Quota)

		on := relay(t, types.RelayFormatClaude, upstreamCostSetting, mixed...)
		names, data = sseEvents(on.client)
		assert.Equal(t, events, data)
		assert.Equal(t, []string{"message_start", "ping", "content_block_start", "content_block_delta", "content_block_stop", "message_delta", "message_stop"}, names)
		assert.Equal(t, upstreamCostCharged, on.log.Quota)
	})

	for _, client := range upstreamCostClients {
		t.Run(client.name, func(t *testing.T) {
			plain := relay(t, client.format, upstreamCostSetting, events...)
			require.Contains(t, plain.client, "hello there")
			assert.Equal(t, upstreamCostCharged, plain.log.Quota, "the cost is read from the event that states it")
			for name, at := range map[string][]int{"first": {0}, "in the middle": {3}, "last": {len(events)}, "twice": {0, len(events) - 1}} {
				outcome := relay(t, client.format, upstreamCostSetting, upstreamCostWith(events, upstreamCostForeignLine, at...)...)
				assert.Equal(t, plain.sent(), outcome.sent(), name)
				assertNoForeignLine(t, outcome.client, name)
				assert.Equal(t, upstreamCostCharged, outcome.log.Quota, name)
				assert.Equal(t, upstreamCostCharged, outcome.spent, name)
				assert.Equal(t, map[string]any{"cost_usd": "0.000157", "markup": 1.1, "capped": false}, outcome.record, name)
				assert.Equal(t, 1000, outcome.log.PromptTokens, name)
				assert.Equal(t, 500, outcome.log.CompletionTokens, name)
			}
		})
	}

	t.Run("an error event of the upstream is handed on as without the setting", func(t *testing.T) {
		const failed = `{"type":"error","error":{"type":"overloaded_error","message":"the model is overloaded"}}`
		// An error line that names no type is the upstream's error too.
		const untyped = `{"error":{"type":"overloaded_error","message":"the model is overloaded"}}`
		for _, lines := range [][]string{{failed}, {events[0], failed}, append(events[:4:4], failed), {events[0], untyped}} {
			for _, client := range upstreamCostClients {
				request := upstreamCostRequest{upstream: messagesUpstream, client: client.format, stream: true, settings: `{}`, answer: upstreamCostStream(false, lines...), mayFail: true}
				off := relayUpstreamCostRequest(t, db, request)
				request.settings = upstreamCostSetting
				on := relayUpstreamCostRequest(t, db, request)
				assert.Equal(t, off.sent(), on.sent(), client.name)
				assert.Equal(t, off.failure, on.failure, client.name)
				assert.Equal(t, off.log.Quota, on.log.Quota, client.name)
				assert.Contains(t, on.client+on.failure, "overloaded", client.name)
			}
		}
	})
}

// The same on a Responses stream, where an administrator may name event
// types the gateway's list does not hold: those are forwarded like an event
// of the format.
func TestUpstreamCostForeignEventsOfAResponsesStream(t *testing.T) {
	db := upstreamCostDB(t)
	const (
		reader  = `"readers":[{"path":"response.billing.billed_cost_usd","require":{"type":"response.completed","response.billing.status":"settled","response.billing.currency":"USD"}}]`
		setting = `{"upstream_cost_billing":{"markup":1.1,` + reader + `}}`
	)
	events := upstreamCostLines(responsesUpstream, upstreamCostBillingMember("settled", "USD", upstreamCostReported))
	require.Len(t, events, 3)
	// The receipt states another cost, in a member no reader names.
	receipt := upstreamCostReceipt("final", "settled", "USD", `"0.5"`)
	// The upstream's own lines open and close the stream, or stand in it.
	around := append(upstreamCostWith(events, upstreamCostForeignLine, 0), receipt)
	within := []string{events[0], upstreamCostForeignLine, events[1], receipt, events[2]}
	names := []string{"response.created", "response.output_text.delta", "response.completed"}
	relay := func(t *testing.T, client types.RelayFormat, settings string, lines ...string) upstreamCostOutcome {
		t.Helper()
		return relayUpstreamCostRequest(t, db, upstreamCostRequest{upstream: responsesUpstream, client: client, stream: true, settings: settings, answer: upstreamCostStream(true, lines...)})
	}
	costRecord := map[string]any{"cost_usd": "0.000157", "markup": 1.1, "capped": false}

	t.Run("without the setting every event is forwarded", func(t *testing.T) {
		off := relay(t, types.RelayFormatOpenAIResponses, `{}`, within...)
		_, data := sseEvents(off.client)
		assert.Equal(t, within, data)
		assert.Equal(t, upstreamCostTableQuota, off.log.Quota)
		assert.Nil(t, off.record)

		off = relay(t, types.RelayFormatOpenAIResponses, `{}`, around...)
		_, data = sseEvents(off.client)
		// The stream is read up to the event that completes the response.
		assert.Equal(t, around[:4], data)
	})

	t.Run("a Responses client receives every event of the format in order and no other", func(t *testing.T) {
		for name, lines := range map[string][]string{"first and last": around, "in the middle": within} {
			outcome := relay(t, types.RelayFormatOpenAIResponses, setting, lines...)
			sent, data := sseEvents(outcome.client)
			assert.Equal(t, events, data, name)
			assert.Equal(t, names, sent, name)
			assertNoForeignLine(t, outcome.client, name)
			// Usage and cost are read from the last event.
			assert.Equal(t, upstreamCostCharged, outcome.log.Quota, name)
			assert.Equal(t, upstreamCostCharged, outcome.spent, name)
			assert.Equal(t, costRecord, outcome.record, name)
			assert.Equal(t, 1000, outcome.log.PromptTokens, name)
			assert.Equal(t, 500, outcome.log.CompletionTokens, name)
		}
	})

	t.Run("an event type the channel names is forwarded without the members the channel removes", func(t *testing.T) {
		listed := `{"response_drop_fields":["vendor.api_key_id","response.billing"],"upstream_cost_billing":{"markup":1.1,"forward_event_types":["response.vendor.request"],` + reader + `}}`
		outcome := relay(t, types.RelayFormatOpenAIResponses, listed, within...)
		sent, data := sseEvents(outcome.client)
		clean := upstreamCostLines(responsesUpstream, "")
		assert.Equal(t, []string{
			clean[0],
			strings.Replace(upstreamCostForeignLine, `"api_key_id":"22222222-2222-4222-8222-222222222222",`, "", 1),
			clean[1], clean[2],
		}, data, "the receipt, which the channel does not name, stays withheld")
		assert.Equal(t, []string{"response.created", "response.vendor.request", "response.output_text.delta", "response.completed"}, sent)
		assert.Equal(t, upstreamCostCharged, outcome.log.Quota)
		assert.Equal(t, costRecord, outcome.record)

		// An empty list is no list.
		empty := strings.Replace(setting, `"markup":1.1,`, `"markup":1.1,"forward_event_types":[],`, 1)
		none := relay(t, types.RelayFormatOpenAIResponses, empty, within...)
		_, data = sseEvents(none.client)
		assert.Equal(t, events, data)
		assert.Equal(t, upstreamCostCharged, none.log.Quota)
	})

	t.Run("a client of another format receives the answer of the same stream without them", func(t *testing.T) {
		for _, client := range upstreamCostClients[:3] {
			for _, gathered := range []bool{false, true} {
				if gathered && client.format != types.RelayFormatOpenAI {
					continue
				}
				request := upstreamCostRequest{upstream: responsesUpstream, client: client.format, stream: true, gathered: gathered, settings: setting}
				request.answer = upstreamCostStream(true, events...)
				plain := relayUpstreamCostRequest(t, db, request)
				require.Contains(t, plain.client, "hello there", client.name)
				assert.Equal(t, upstreamCostCharged, plain.log.Quota, client.name)
				for _, lines := range [][]string{around, within} {
					request.answer = upstreamCostStream(true, lines...)
					outcome := relayUpstreamCostRequest(t, db, request)
					assert.Equal(t, plain.sent(), outcome.sent(), client.name)
					assertNoForeignLine(t, outcome.client, client.name)
					assert.Equal(t, upstreamCostCharged, outcome.log.Quota, client.name)
					assert.Equal(t, costRecord, outcome.record, client.name)
					assert.Equal(t, 1000, outcome.log.PromptTokens, client.name)
					assert.Equal(t, 500, outcome.log.CompletionTokens, client.name)
				}
			}
		}
	})

	t.Run("a stream cut after a foreign first line is charged the table charge", func(t *testing.T) {
		for _, client := range upstreamCostClients {
			request := upstreamCostRequest{upstream: responsesUpstream, client: client.format, stream: true, settings: setting, mayFail: true}
			request.answer = upstreamCostStream(false, events[:2]...)
			plain := relayUpstreamCostRequest(t, db, request)
			request.answer = upstreamCostStream(false, upstreamCostWith(events[:2], upstreamCostForeignLine, 0)...)
			cut := relayUpstreamCostRequest(t, db, request)
			assert.Equal(t, plain.sent(), cut.sent(), client.name)
			assertNoForeignLine(t, cut.client, client.name)
			assert.Equal(t, plain.failure, cut.failure, client.name)
			assert.Equal(t, plain.log.Quota, cut.log.Quota, client.name)
			assert.Equal(t, plain.record, cut.record, client.name)
			if plain.failure == "" {
				assert.Positive(t, cut.log.Quota, client.name)
				assert.Equal(t, map[string]any{"reason": "no_reader_matched"}, cut.record, client.name)
			}
		}
	})
}

// An administrator can tell what a channel's upstream_cost_billing kept from
// a client: the administrator's half of the consume row counts the withheld
// lines of the request by event type, and holds nothing else of them.
func TestUpstreamCostWithheldLinesAreCountedForTheAdministrator(t *testing.T) {
	db := upstreamCostDB(t)
	const (
		reader  = `"readers":[{"path":"response.billing.billed_cost_usd","require":{"type":"response.completed","response.billing.status":"settled","response.billing.currency":"USD"}}]`
		setting = `{"upstream_cost_billing":{"markup":1.1,` + reader + `}}`
	)
	receipt := upstreamCostReceipt("final", "settled", "USD", upstreamCostReported)
	chat := upstreamCostChatStreamLines
	messages := upstreamCostLines(messagesUpstream, upstreamCostBillingMember("settled", "USD", upstreamCostReported))
	responses := upstreamCostLines(responsesUpstream, upstreamCostBillingMember("settled", "USD", upstreamCostReported))
	relay := func(t *testing.T, upstream upstreamCostUpstream, client types.RelayFormat, settings string, lines ...string) upstreamCostOutcome {
		t.Helper()
		return relayUpstreamCostRequest(t, db, upstreamCostRequest{upstream: upstream, client: client, stream: true, settings: settings,
			answer: upstreamCostStream(upstream != messagesUpstream, lines...)})
	}
	// Lines of the upstream's own beside a Chat Completions stream: two that
	// name a type, one object that names none, and three that are no object.
	mixed := append(upstreamCostWith(upstreamCostWith(upstreamCostWith(upstreamCostWith(chat,
		upstreamCostForeignLine, 0), `{"note":"keepalive"}`, 1), `"keepalive"`, 2), `["keepalive"]`, 3), `keepalive`, receipt)

	t.Run("a channel without the setting, and a stream that held only its format, have no count", func(t *testing.T) {
		off := relay(t, chatUpstream, types.RelayFormatOpenAI, `{}`, mixed...)
		_, data := sseEvents(off.client)
		for _, line := range []string{upstreamCostForeignLine, `{"note":"keepalive"}`, `"keepalive"`, `["keepalive"]`, `keepalive`, receipt} {
			assert.Contains(t, data, line, "a channel without the setting forwards every line")
		}
		assert.NotContains(t, off.log.Other, "withheld")

		for upstream, lines := range map[upstreamCostUpstream][]string{chatUpstream: chat, messagesUpstream: messages, responsesUpstream: responses} {
			plain := relay(t, upstream, types.RelayFormatOpenAI, upstreamCostSetting, lines...)
			require.NotNil(t, plain.record)
			assert.NotContains(t, plain.log.Other, "withheld")
		}
	})

	t.Run("the lines kept from a Chat Completions stream are counted by type, untyped or no object", func(t *testing.T) {
		for _, client := range upstreamCostClients {
			outcome := relay(t, chatUpstream, client.format, upstreamCostSetting, mixed...)
			assert.Equal(t, map[string]any{
				"response.vendor.request": 1.0, "response.vendor.receipt": 1.0, "(untyped)": 1.0, "(not an object)": 3.0,
			}, outcome.withheld, client.name)
			assert.Equal(t, upstreamCostCharged, outcome.log.Quota, client.name)
			assert.Equal(t, map[string]any{"cost_usd": "0.000157", "markup": 1.1, "capped": false}, outcome.record, client.name)
			assertNoForeignLine(t, outcome.client, client.name)
			assert.NotContains(t, outcome.client, "withheld", client.name)

			// Nothing of the lines but their types is in the row.
			for _, content := range []string{"receipt_version", "api_key_id", "requested_model", "keepalive",
				"11111111-1111-4111-8111-111111111111", "22222222-2222-4222-8222-222222222222"} {
				assert.NotContains(t, outcome.log.Other, content, client.name)
			}

			// The caller's own row has no count.
			logs, _, err := model.GetUserLogs(outcome.userID, model.LogFilter{}, 0, 10)
			require.NoError(t, err)
			require.Len(t, logs, 1)
			assert.NotContains(t, logs[0].Other, "withheld", client.name)
			assert.NotContains(t, logs[0].Other, "vendor", client.name)
			assert.NotContains(t, logs[0].Other, "(untyped)", client.name)
		}
	})

	t.Run("the events kept from a Messages stream are counted", func(t *testing.T) {
		for _, client := range upstreamCostClients {
			outcome := relay(t, messagesUpstream, client.format, upstreamCostSetting, upstreamCostWith(messages, upstreamCostForeignLine, 0, 3)...)
			assert.Equal(t, map[string]any{"response.vendor.request": 2.0}, outcome.withheld, client.name)
			assert.Equal(t, upstreamCostCharged, outcome.log.Quota, client.name)
		}
	})

	t.Run("the events kept from a Responses stream are counted, streamed or gathered", func(t *testing.T) {
		within := []string{responses[0], upstreamCostForeignLine, responses[1], receipt, responses[2]}
		for _, client := range upstreamCostClients {
			outcome := relay(t, responsesUpstream, client.format, setting, within...)
			assert.Equal(t, map[string]any{"response.vendor.request": 1.0, "response.vendor.receipt": 1.0}, outcome.withheld, client.name)
			assert.Equal(t, upstreamCostCharged, outcome.log.Quota, client.name)
		}
		gathered := relayUpstreamCostRequest(t, db, upstreamCostRequest{upstream: responsesUpstream, client: types.RelayFormatOpenAI, stream: true, gathered: true,
			settings: setting, answer: upstreamCostStream(true, within...)})
		assert.Equal(t, map[string]any{"response.vendor.request": 1.0, "response.vendor.receipt": 1.0}, gathered.withheld)

		// An event type the channel names is forwarded, so it is not counted.
		listed := strings.Replace(setting, `"markup":1.1,`, `"markup":1.1,"forward_event_types":["response.vendor.request"],`, 1)
		forwarded := relay(t, responsesUpstream, types.RelayFormatOpenAIResponses, listed, within...)
		assert.Equal(t, map[string]any{"response.vendor.receipt": 1.0}, forwarded.withheld)
	})

	t.Run("the count is bounded: sixteen types, names of sixty-four characters, the rest under one key", func(t *testing.T) {
		lines := []string{responses[0], responses[1]}
		// The first type is seventy characters of two bytes each, and is
		// withheld three times.
		long := fmt.Sprintf(`{"type":%q}`, strings.Repeat("é", 70))
		lines = append(lines, long, long, long)
		want := map[string]any{strings.Repeat("é", 64): 3.0}
		// Twenty more types: fifteen are named, five are the rest.
		for i := range 20 {
			lines = append(lines, fmt.Sprintf(`{"type":"response.vendor.t%02d","text":"kept out of the row"}`, i))
			if i < 15 {
				want[fmt.Sprintf("response.vendor.t%02d", i)] = 1.0
			}
		}
		want["(other)"] = 5.0
		// A named type is still counted under its name after that, and so
		// are the lines that name none.
		lines = append(lines, `{"type":"response.vendor.t00"}`, `{"type":7}`, `{"type":""}`, `{"other":true}`, `7`, `null`)
		want["response.vendor.t00"] = 2.0
		want["(untyped)"] = 3.0
		want["(not an object)"] = 2.0
		lines = append(lines, responses[2])

		outcome := relay(t, responsesUpstream, types.RelayFormatOpenAIResponses, setting, lines...)
		assert.Equal(t, want, outcome.withheld)
		assert.Len(t, outcome.withheld, 19)
		assert.NotContains(t, outcome.log.Other, "kept out of the row")
		assert.NotContains(t, outcome.log.Other, strings.Repeat("é", 65))
		_, data := sseEvents(outcome.client)
		assert.Equal(t, responses, data)
		assert.Equal(t, upstreamCostCharged, outcome.log.Quota)
	})

	t.Run("the lines of a failed attempt on another channel are not counted", func(t *testing.T) {
		// The first channel's stream is refused after a line of its own.
		failed := &upstreamCostRequest{upstream: messagesUpstream, client: types.RelayFormatClaude, stream: true, settings: upstreamCostSetting,
			answer: upstreamCostStream(false, upstreamCostForeignLine, `{"type":"error","error":{"type":"overloaded_error","message":"the model is overloaded"}}`)}
		outcome := relayUpstreamCostRequest(t, db, upstreamCostRequest{upstream: messagesUpstream, client: types.RelayFormatClaude, stream: true,
			settings: upstreamCostSetting, answer: upstreamCostStream(false, messages...), firstAttempt: failed})
		assert.Equal(t, upstreamCostCharged, outcome.log.Quota)
		assert.NotContains(t, outcome.log.Other, "withheld")
	})
}

// A channel's upstream_cost_billing with table_share is for an upstream that
// reports no cost and sells at a stated share of the table's prices. The
// setting carries readers or table_share, never both and never neither, and
// a share is a finite number above 0.
func TestUpstreamCostTableShareSettingShape(t *testing.T) {
	db := upstreamCostDB(t)
	const (
		reader  = `{"path":"billing.billed_cost_usd"}`
		both    = "upstream_cost_billing takes readers or table_share, not both"
		neither = "upstream_cost_billing needs readers or table_share"
		stream  = "upstream_cost_billing.forward_event_types needs readers: table_share reads no stream"
		number  = "upstream_cost_billing.table_share must be a finite number above 0"
	)
	refused := map[string]struct{ setting, message string }{
		"a share beside readers":              {`{"markup":1.1,"table_share":0.25,"readers":[` + reader + `]}`, both},
		"a share beside an empty reader list": {`{"markup":1.1,"table_share":0.25,"readers":[]}`, both},
		"neither a share nor readers":         {`{"markup":1.1}`, neither},
		"group markups and neither":           {`{"markup_by_group":{"basic":1.2},"cap":true}`, neither},
		"a share beside event types":          {`{"markup":1.1,"table_share":0.25,"forward_event_types":["response.vendor.request"]}`, stream},
		"a share beside no event types":       {`{"markup":1.1,"table_share":0.25,"forward_event_types":[]}`, stream},
		"a share of zero":                     {`{"markup":1.1,"table_share":0}`, number},
		"a share below zero":                  {`{"markup":1.1,"table_share":-0.25}`, number},
		"a share beyond a finite number":      {`{"markup":1.1,"table_share":1e400}`, number},
		"a share that is a string":            {`{"markup":1.1,"table_share":"0.25"}`, number},
		"a share that is a boolean":           {`{"markup":1.1,"table_share":true}`, number},
		"a share that is null":                {`{"markup":1.1,"table_share":null}`, number},
		"a share that is a list":              {`{"markup":1.1,"table_share":[0.25]}`, number},
		"a share that is an object":           {`{"markup":1.1,"table_share":{"share":0.25}}`, number},
		"a share without a markup":            {`{"table_share":0.25}`, "upstream_cost_billing.markup must be a finite number above 0"},
	}
	for name, malformed := range refused {
		t.Run(name, func(t *testing.T) {
			settings := `{"upstream_cost_billing":` + malformed.setting + `,"response_drop_fields":["billing"]}`
			channel := &model.Channel{Type: constant.ChannelTypeOpenAI, OtherSettings: settings}
			err := channel.ValidateSettings()
			require.Error(t, err, "the channel must not be saved")
			assert.Contains(t, err.Error(), malformed.message)
			assert.Equal(t, []string{"billing"}, channel.GetOtherSettings().ResponseDropFields, "the channel's other settings still load")

			// Where a request is charged the setting is off: the table
			// charge, and no record that claims a cost.
			outcome := relayUpstreamCostRequest(t, db, upstreamCostRequest{
				upstream: chatUpstream, client: types.RelayFormatOpenAI, settings: settings,
				answer: upstreamCostUsable(chatUpstream, false),
			})
			assert.Equal(t, upstreamCostTableQuota, outcome.log.Quota)
			assert.Nil(t, outcome.record, "a setting that is off records nothing")
		})
	}

	for name, setting := range map[string]string{
		"a share and a markup":             `{"table_share":0.25,"markup":1.1}`,
		"a share, group markups and a cap": `{"table_share":0.25,"markup_by_group":{"basic":1.2},"cap":true}`,
		"a share above one":                `{"table_share":1.5,"markup":1,"markup_by_group":{"basic":1.2}}`,
	} {
		t.Run("accepted: "+name, func(t *testing.T) {
			channel := &model.Channel{Type: constant.ChannelTypeOpenAI, OtherSettings: `{"upstream_cost_billing":` + setting + `}`}
			require.NoError(t, channel.ValidateSettings())
			// The settings a channel writes back are the ones it read, and
			// they gain no member that would make them carry both.
			read := channel.GetOtherSettings()
			require.NotNil(t, read.ChargesUpstreamCost(), "the setting is in force")
			channel.SetOtherSettings(read)
			assert.NotContains(t, channel.OtherSettings, "readers")
			require.NoError(t, channel.ValidateSettings(), channel.OtherSettings)
			assert.Equal(t, read, channel.GetOtherSettings())
		})
	}
}

// With table_share the request's cost is the table charge it would have at a
// group ratio of 1, times the share; the charge is that cost times the
// markup of the request's group, in place of the table charge.
func TestUpstreamCostTableShareCharges(t *testing.T) {
	db := upstreamCostDB(t)
	oldRatios := ratio_setting.GroupRatio2JSONString()
	require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"default":1,"basic":2,"plus":3,"free":0}`))
	t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(oldRatios)) })

	const (
		// The upstream sells at a quarter of the table's prices. The group
		// "basic" pays that cost plus a fifth; no other group is named.
		setting = `{"upstream_cost_billing":{"table_share":0.25,"markup_by_group":{"basic":1.2},"cap":true}}`
		// 1000 input and 500 output tokens at these prices are 500,000 quota
		// at a group ratio of 1: one US dollar.
		tableAtOne   = 500_000
		basicTable   = 2 * tableAtOne
		plusTable    = 3 * tableAtOne
		basicCharged = 150_000
	)
	dear := func(price *hosttypes.PriceData) { price.ModelRatio, price.CompletionRatio = 250, 2 }
	derived := func(cost string, share, markup float64, capped bool) map[string]any {
		return map[string]any{"cost_usd": cost, "markup": markup, "capped": capped, "cost_from": "table", "table_share": share}
	}

	t.Run("a named group is charged the share of the table charge at a ratio of 1, times its markup", func(t *testing.T) {
		for _, route := range upstreamCostRoutes {
			request := upstreamCostRequest{
				upstream: route.upstream, client: route.client, stream: route.stream, price: dear,
				group: "basic", answer: upstreamCostAnswer(route.upstream, route.stream, ""),
			}
			request.settings = `{}`
			table := relayUpstreamCostRequest(t, db, request)
			require.Equal(t, basicTable, table.log.Quota, route.name)

			request.settings = setting
			outcome := relayUpstreamCostRequest(t, db, request)
			assert.Equal(t, "basic", outcome.log.Group, route.name)
			assert.Equal(t, basicCharged, outcome.log.Quota, route.name)
			assert.Equal(t, basicCharged, outcome.spent, route.name)
			assert.Equal(t, basicCharged, outcome.keySpent, route.name)
			assert.Equal(t, derived("0.25", 0.25, 1.2, false), outcome.record, route.name)
			// The row is recorded at a group ratio of 1, as a reported cost is.
			assert.Equal(t, 1.0, outcome.other["group_ratio"], route.name)
			assert.Equal(t, 1000, outcome.log.PromptTokens, route.name)
			assert.Equal(t, 500, outcome.log.CompletionTokens, route.name)
			// The client is sent what a channel without the setting sends.
			assert.Equal(t, table.sent(), outcome.sent(), route.name)
		}
	})

	t.Run("a caller who is no administrator reads no part of the record", func(t *testing.T) {
		outcome := relayUpstreamCostRequest(t, db, upstreamCostRequest{
			upstream: chatUpstream, client: types.RelayFormatOpenAI, settings: setting, price: dear,
			group: "basic", answer: upstreamCostAnswer(chatUpstream, false, ""),
		})
		require.Equal(t, derived("0.25", 0.25, 1.2, false), outcome.record)
		logs, _, err := model.GetUserLogs(outcome.userID, model.LogFilter{}, 0, 10)
		require.NoError(t, err)
		require.Len(t, logs, 1)
		for _, withheld := range []string{"admin_info", "upstream_cost", "cost_usd", "cost_from", "table_share", "markup", "capped"} {
			assert.NotContains(t, logs[0].Other, withheld)
			assert.NotContains(t, outcome.client, withheld)
		}
	})

	t.Run("a group the setting does not name is charged the table charge", func(t *testing.T) {
		outcome := relayUpstreamCostRequest(t, db, upstreamCostRequest{
			upstream: chatUpstream, client: types.RelayFormatOpenAI, settings: setting, price: dear,
			group: "plus", answer: upstreamCostAnswer(chatUpstream, false, ""),
		})
		assert.Equal(t, "plus", outcome.log.Group)
		assert.Equal(t, plusTable, outcome.log.Quota)
		assert.Equal(t, plusTable, outcome.spent)
		assert.Equal(t, map[string]any{"reason": "group_not_named"}, outcome.record)
		assert.Equal(t, 3.0, outcome.other["group_ratio"], "the row keeps the table's breakdown, which is what was charged")
	})

	t.Run("a share times a markup above the group's ratio is capped, or charged without the cap", func(t *testing.T) {
		// 0.9 of one dollar at a markup of 2.5 is 1,125,000, above the
		// table charge of 1,000,000.
		request := upstreamCostRequest{
			upstream: chatUpstream, client: types.RelayFormatOpenAI, price: dear,
			group: "basic", answer: upstreamCostAnswer(chatUpstream, false, ""),
		}
		request.settings = `{"upstream_cost_billing":{"table_share":0.9,"markup_by_group":{"basic":2.5},"cap":true}}`
		capped := relayUpstreamCostRequest(t, db, request)
		assert.Equal(t, basicTable, capped.log.Quota)
		assert.Equal(t, basicTable, capped.spent)
		assert.Equal(t, derived("0.9", 0.9, 2.5, true), capped.record)
		assert.Equal(t, 2.0, capped.other["group_ratio"])

		request.settings = `{"upstream_cost_billing":{"table_share":0.9,"markup_by_group":{"basic":2.5}}}`
		uncapped := relayUpstreamCostRequest(t, db, request)
		assert.Equal(t, 1_125_000, uncapped.log.Quota)
		assert.Equal(t, 1_125_000, uncapped.spent)
		assert.Equal(t, derived("0.9", 0.9, 2.5, false), uncapped.record)
	})

	t.Run("the share is taken of the whole table charge, however the table charges", func(t *testing.T) {
		cached := `"usage":{"input_tokens":1000,"output_tokens":500,"cache_read_input_tokens":200,"cache_creation_input_tokens":100}`
		long := strings.Replace(upstreamCostAnswer(chatUpstream, false, ""), `"prompt_tokens":1000`, `"prompt_tokens":3000`, 1)
		require.Contains(t, long, `"prompt_tokens":3000`)
		tiers := `len <= 2000 ? tier("short", p * 2 + c * 8) : tier("long", p * 4 + c * 16)`
		ways := []struct {
			name    string
			request upstreamCostRequest
			// atOne is the table charge at a group ratio of 1.
			atOne int
		}{
			{name: "ratios with cached and cache creation tokens", atOne: 1645, request: upstreamCostRequest{
				upstream: messagesUpstream, client: types.RelayFormatClaude,
				answer: strings.Replace(upstreamCostAnswer(messagesUpstream, false, ""), `"usage":{"input_tokens":1000,"output_tokens":500}`, cached, 1),
				price:  func(price *hosttypes.PriceData) { price.CacheCreationRatio = 1.25 },
			}},
			{name: "a fixed price for the call", atOne: 10_000, request: upstreamCostRequest{
				upstream: chatUpstream, client: types.RelayFormatOpenAI, answer: upstreamCostAnswer(chatUpstream, false, ""),
				price: func(price *hosttypes.PriceData) { price.UsePrice, price.ModelPrice = true, 0.02 },
			}},
			{name: "a billing expression, in its first tier", atOne: 3000, request: upstreamCostRequest{
				upstream: chatUpstream, client: types.RelayFormatOpenAI, answer: upstreamCostAnswer(chatUpstream, false, ""), expression: tiers,
			}},
			{name: "a billing expression, in its second tier", atOne: 10_000, request: upstreamCostRequest{
				upstream: chatUpstream, client: types.RelayFormatOpenAI, answer: long, expression: tiers,
			}},
			{name: "a billing expression with a fixed price", atOne: 5000, request: upstreamCostRequest{
				upstream: chatUpstream, client: types.RelayFormatOpenAI, answer: upstreamCostAnswer(chatUpstream, false, ""),
				expression: `tier("request", fixed(0.01))`,
			}},
		}
		for _, way := range ways {
			request := way.request
			require.Contains(t, request.answer, "hello there", way.name)
			// What the table charges this request at a group ratio of 1,
			// and in the group.
			request.settings, request.group = `{}`, "default"
			atOne := relayUpstreamCostRequest(t, db, request)
			require.Equal(t, way.atOne, atOne.log.Quota, way.name)
			request.group = "basic"
			table := relayUpstreamCostRequest(t, db, request)
			require.Equal(t, 2*way.atOne, table.log.Quota, way.name)

			request.settings = setting
			outcome := relayUpstreamCostRequest(t, db, request)
			// A quarter of the table charge at a ratio of 1, plus a fifth.
			assert.InDelta(t, float64(way.atOne)*0.3, outcome.log.Quota, 1, way.name)
			assert.Equal(t, outcome.log.Quota, outcome.spent, way.name)
			require.NotNil(t, outcome.record, way.name)
			assert.Equal(t, "table", outcome.record["cost_from"], way.name)
			assert.Equal(t, 0.25, outcome.record["table_share"], way.name)
			assert.Equal(t, false, outcome.record["capped"], way.name)
			cost, ok := outcome.record["cost_usd"].(string)
			require.True(t, ok, way.name)
			assert.Equal(t, fmt.Sprint(float64(way.atOne)*0.25/common.QuotaPerUnit), cost, way.name)
		}
	})

	t.Run("a request the table charges nothing stays at nothing", func(t *testing.T) {
		free := map[string]upstreamCostRequest{
			"a free model":                  {group: "basic", price: func(price *hosttypes.PriceData) { price.ModelRatio = 0 }},
			"a free group":                  {group: "free", price: dear},
			"a request the gateway exempts": {group: "basic", price: dear, exempt: "not billed"},
		}
		for name, request := range free {
			request.upstream, request.client = chatUpstream, types.RelayFormatOpenAI
			request.answer = upstreamCostAnswer(chatUpstream, false, "")
			request.settings = `{"upstream_cost_billing":{"table_share":0.25,"markup":1.1,"markup_by_group":{"basic":1.2,"free":1.2}}}`
			outcome := relayUpstreamCostRequest(t, db, request)
			assert.Zero(t, outcome.log.Quota, name)
			assert.Zero(t, outcome.spent, name)
			assert.Equal(t, map[string]any{"reason": "table_charge_zero"}, outcome.record, name)
		}
	})

	t.Run("a tiny request is charged one quota unit", func(t *testing.T) {
		// The table charge is 1 at a group ratio of 1 and 2 in the group;
		// a quarter of 1 at a markup of 1.2 rounds to nothing.
		outcome := relayUpstreamCostRequest(t, db, upstreamCostRequest{
			upstream: chatUpstream, client: types.RelayFormatOpenAI, settings: setting, group: "basic",
			answer: upstreamCostAnswer(chatUpstream, false, ""),
			price:  func(price *hosttypes.PriceData) { price.ModelRatio = 0.0005 },
		})
		assert.Equal(t, 1, outcome.log.Quota)
		assert.Equal(t, 1, outcome.spent)
		assert.Equal(t, derived("0.0000005", 0.25, 1.2, false), outcome.record)
	})

	t.Run("a table charge that cannot be told at a ratio of 1 stays", func(t *testing.T) {
		// The expression fails where the request is settled, and the
		// reservation is what the table charges.
		request := upstreamCostRequest{
			upstream: chatUpstream, client: types.RelayFormatOpenAI, group: "basic",
			answer: upstreamCostAnswer(chatUpstream, false, ""), expression: `tier("base", p * param("rate"))`,
		}
		request.settings = `{}`
		table := relayUpstreamCostRequest(t, db, request)
		require.Equal(t, upstreamCostReservation, table.log.Quota)

		request.settings = setting
		outcome := relayUpstreamCostRequest(t, db, request)
		assert.Equal(t, upstreamCostReservation, outcome.log.Quota)
		assert.Equal(t, upstreamCostReservation, outcome.spent)
		assert.Equal(t, map[string]any{"reason": "table_charge_unknown"}, outcome.record)
	})
}

// A setting with table_share reads no line of an answer and keeps none from
// the client: the channel's stream is forwarded as on a channel without the
// setting, whatever lines the upstream puts in it.
func TestUpstreamCostTableShareLeavesTheStreamAlone(t *testing.T) {
	db := upstreamCostDB(t)
	const setting = `{"upstream_cost_billing":{"table_share":0.25,"markup":1.2}}`
	// 1500 at a group ratio of 1, a quarter of it, plus a fifth.
	const charged = 450
	receipt := upstreamCostReceipt("final", "settled", "USD", upstreamCostReported)
	chat := upstreamCostChatStreamLines
	messages := upstreamCostLines(messagesUpstream, upstreamCostBillingMember("settled", "USD", upstreamCostReported))
	responses := upstreamCostLines(responsesUpstream, upstreamCostBillingMember("settled", "USD", upstreamCostReported))
	streams := []struct {
		name     string
		upstream upstreamCostUpstream
		lines    []string
	}{
		{name: "a Chat Completions stream", upstream: chatUpstream,
			lines: append(upstreamCostWith(upstreamCostWith(chat, upstreamCostForeignLine, 0), `{"note":"keepalive"}`, 1), receipt)},
		{name: "a Messages stream", upstream: messagesUpstream, lines: upstreamCostWith(messages, upstreamCostForeignLine, 0, 3)},
		{name: "a Responses stream", upstream: responsesUpstream, lines: []string{responses[0], upstreamCostForeignLine, responses[1], receipt, responses[2]}},
	}
	for _, stream := range streams {
		for _, client := range upstreamCostClients {
			name := stream.name + " for " + client.name
			request := upstreamCostRequest{upstream: stream.upstream, client: client.format, stream: true,
				answer: upstreamCostStream(stream.upstream != messagesUpstream, stream.lines...)}
			request.settings = `{}`
			off := relayUpstreamCostRequest(t, db, request)
			require.Equal(t, upstreamCostTableQuota, off.log.Quota, name)
			request.settings = setting
			on := relayUpstreamCostRequest(t, db, request)

			assert.Equal(t, off.sent(), on.sent(), name)
			if client.format == stream.upstream.format() {
				// A client of the stream's own format is sent the
				// upstream's own lines, as without the setting.
				assert.Contains(t, on.client, "22222222-2222-4222-8222-222222222222", name)
			}
			// No line is read for a cost, and none is counted as withheld.
			assert.Equal(t, charged, on.log.Quota, name)
			assert.Equal(t, map[string]any{"cost_usd": "0.00075", "markup": 1.2, "capped": false, "cost_from": "table", "table_share": 0.25}, on.record, name)
			assert.Nil(t, on.withheld, name)
		}
	}

	// A Responses stream gathered into one answer.
	request := upstreamCostRequest{upstream: responsesUpstream, client: types.RelayFormatOpenAI, stream: true, gathered: true,
		answer: upstreamCostStream(true, streams[2].lines...)}
	request.settings = `{}`
	off := relayUpstreamCostRequest(t, db, request)
	request.settings = setting
	on := relayUpstreamCostRequest(t, db, request)
	assert.Equal(t, off.sent(), on.sent())
	assert.Equal(t, charged, on.log.Quota)
	assert.Nil(t, on.withheld)
}

// format is the client format that takes the upstream's stream as it comes.
func (upstream upstreamCostUpstream) format() types.RelayFormat {
	switch upstream {
	case messagesUpstream:
		return types.RelayFormatClaude
	case responsesUpstream:
		return types.RelayFormatOpenAIResponses
	default:
		return types.RelayFormatOpenAI
	}
}
