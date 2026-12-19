package relay

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relay/channel/claude"
	"github.com/QuantumNous/new-api/relay/channel/openai"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	hosttypes "github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// A stream that ends before the upstream sent any event settles at zero and
// returns its pre-consumed hold, whoever ended it: the upstream, the stream
// timeout or a client that left first. The consume row is still written,
// with no tokens and no charge. On a channel that does not charge failures
// without output, the base's waiver takes a stream the upstream ended: the
// attempt fails with its 502 and the hold is refunded. A stream that
// delivered output without usage still settles at the local estimate.
func TestStreamAbortSettlement(t *testing.T) {
	require.NoError(t, i18n.Init())
	oldMode := gin.Mode()
	gin.SetMode(gin.TestMode)
	oldTimeout := constant.StreamingTimeout
	t.Cleanup(func() {
		gin.SetMode(oldMode)
		constant.StreamingTimeout = oldTimeout
	})

	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	require.NoError(t, db.AutoMigrate(&model.User{}, &model.Token{}, &model.Log{}))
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
		require.NoError(t, sqlDB.Close())
	})

	type streamHandler func(*gin.Context, *relaycommon.RelayInfo, *http.Response) (*dto.Usage, *types.NewAPIError)
	claudeStream := func(c *gin.Context, info *relaycommon.RelayInfo, resp *http.Response) (*dto.Usage, *types.NewAPIError) {
		return claude.ClaudeStreamHandler(c, resp, info)
	}
	const (
		startingQuota  = 1_000_000
		reservation    = 50_000
		estimatePrompt = 1_000
	)
	claudeOutput := strings.Join([]string{
		`data: {"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`,
		`data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"hello there"}}`,
	}, "\n")
	chatOutput := `data: {"id":"c1","object":"chat.completion.chunk","choices":[{"index":0,"delta":{"content":"hello there"}}]}`
	responsesOutput := strings.Join([]string{
		`data: {"type":"response.created","response":{"id":"resp_1","model":"m","created_at":1710000000}}`,
		`data: {"type":"response.output_text.delta","delta":"hello there"}`,
	}, "\n")

	handlers := []struct {
		name    string
		format  types.RelayFormat
		handler streamHandler
		output  string
	}{
		{name: "claude messages", format: types.RelayFormatClaude, handler: claudeStream, output: claudeOutput},
		{name: "claude to chat", format: types.RelayFormatOpenAI, handler: claudeStream, output: claudeOutput},
		{name: "chat", format: types.RelayFormatOpenAI, handler: openai.OaiStreamHandler, output: chatOutput},
		{name: "chat via responses", format: types.RelayFormatOpenAI, handler: openai.OaiResponsesToChatStreamHandler, output: responsesOutput},
	}
	type ending int
	const (
		upstreamClosed ending = iota
		streamTimedOut
		clientLeft
	)
	type settlement int
	const (
		billedNothing settlement = iota
		waivedWithAnError
		billedTheEstimate
	)
	scenarios := []struct {
		name     string
		ending   ending
		noCharge bool
		output   bool
		want     settlement
	}{
		{name: "upstream closed before any event", ending: upstreamClosed, want: billedNothing},
		{name: "stream timed out before any event", ending: streamTimedOut, want: billedNothing},
		{name: "client left before any event", ending: clientLeft, want: billedNothing},
		{name: "client left before any event on a no-charge channel", ending: clientLeft, noCharge: true, want: billedNothing},
		{name: "upstream closed before any event on a no-charge channel", ending: upstreamClosed, noCharge: true, want: waivedWithAnError},
		{name: "output without usage bills the estimate", ending: upstreamClosed, output: true, want: billedTheEstimate},
	}

	index := 0
	for _, h := range handlers {
		for _, sc := range scenarios {
			index++
			t.Run(h.name+"/"+sc.name, func(t *testing.T) {
				user := model.User{Username: fmt.Sprintf("stream_abort_%d", index), AffCode: fmt.Sprintf("stream-abort-%d", index), Quota: startingQuota, Status: common.UserStatusEnabled}
				require.NoError(t, db.Create(&user).Error)
				token := model.Token{UserId: user.Id, Key: fmt.Sprintf("stream-abort-%d", index), Name: "stream-abort", RemainQuota: startingQuota, Status: common.TokenStatusEnabled}
				require.NoError(t, db.Create(&token).Error)

				recorder := httptest.NewRecorder()
				c, _ := gin.CreateTestContext(recorder)
				c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
				constant.StreamingTimeout = 30
				var body io.ReadCloser
				switch {
				case sc.output:
					body = io.NopCloser(strings.NewReader(h.output))
				case sc.ending == upstreamClosed:
					body = io.NopCloser(strings.NewReader(""))
				default:
					// An upstream that keeps the connection open and sends nothing.
					reader, writer := io.Pipe()
					t.Cleanup(func() { _ = writer.Close() })
					body = reader
				}
				switch sc.ending {
				case streamTimedOut:
					constant.StreamingTimeout = 1
				case clientLeft:
					ctx, cancel := context.WithCancel(context.Background())
					cancel()
					c.Request = c.Request.WithContext(ctx)
				}
				info := &relaycommon.RelayInfo{
					UserId: user.Id, TokenId: token.Id, TokenKey: token.Key,
					OriginModelName: "stream-abort-model", UsingGroup: "default", UserGroup: "default",
					UserSetting:     dto.UserSetting{BillingPreference: "wallet_only"},
					ForcePreConsume: true, StartTime: time.Now(), IsStream: true, DisablePing: true,
					RelayFormat: h.format, RelayMode: relayconstant.RelayModeChatCompletions,
					ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: "stream-abort-model"},
					PriceData: hosttypes.PriceData{ModelRatio: 1, CompletionRatio: 1, CacheRatio: 0.1,
						GroupRatioInfo: hosttypes.GroupRatioInfo{GroupRatio: 1}},
				}
				info.ChannelSetting.NoChargeEmptyFailure = sc.noCharge
				info.SetEstimatePromptTokens(estimatePrompt)
				require.Nil(t, service.PreConsumeBilling(c, reservation, info))
				held, err := model.GetUserQuota(user.Id, true)
				require.NoError(t, err)
				require.Equal(t, startingQuota-reservation, held)

				// The relay handlers run the stream, then the base's waiver.
				resp := &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": []string{"text/event-stream"}}, Body: body}
				usage, apiErr := h.handler(c, info, resp)
				if apiErr == nil {
					apiErr = WaiveEmptyStreamFailure(c, info)
				}

				var consumeLogs int64
				if sc.want == waivedWithAnError {
					require.NotNil(t, apiErr)
					assert.Equal(t, http.StatusBadGateway, apiErr.StatusCode)
					assert.Equal(t, types.ErrorCodeEmptyResponse, apiErr.GetErrorCode())
					assert.Equal(t, recorder.Body.Len() > 0, types.IsSkipRetryError(apiErr),
						"another channel may answer unless the client's stream already ended")
					RefundFailedRequestBilling(c, info, apiErr)
					require.NoError(t, db.Model(&model.Log{}).Where("user_id = ? AND type = ?", user.Id, model.LogTypeConsume).Count(&consumeLogs).Error)
					assert.Zero(t, consumeLogs, "a waived attempt is not a consumed request")
					require.Eventually(t, func() bool {
						quota, err := model.GetUserQuota(user.Id, true)
						return err == nil && quota == startingQuota
					}, 2*time.Second, 10*time.Millisecond, "the pre-consumed hold must come back")
					return
				}
				require.Nil(t, apiErr)
				require.NotNil(t, usage)
				service.PostTextConsumeQuota(c, info, usage, nil)

				var log model.Log
				require.NoError(t, db.Where("user_id = ?", user.Id).Take(&log).Error)
				require.NoError(t, db.First(&user, user.Id).Error)
				require.NoError(t, db.First(&token, token.Id).Error)
				assert.Equal(t, model.LogTypeConsume, log.Type)
				if sc.want == billedNothing {
					assert.Zero(t, usage.TotalTokens)
					assert.Zero(t, log.PromptTokens)
					assert.Zero(t, log.CompletionTokens)
					assert.Zero(t, log.Quota)
					assert.Contains(t, log.Content, "Upstream returned no usage, so nothing was charged")
					assert.Equal(t, startingQuota, user.Quota, "the pre-consumed hold must come back")
					assert.Equal(t, startingQuota, token.RemainQuota)
					return
				}
				assert.Equal(t, estimatePrompt, log.PromptTokens)
				assert.Positive(t, log.CompletionTokens)
				assert.Equal(t, estimatePrompt+log.CompletionTokens, log.Quota)
				assert.Equal(t, startingQuota-log.Quota, user.Quota)
			})
		}
	}
}
