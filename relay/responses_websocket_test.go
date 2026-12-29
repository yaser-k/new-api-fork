package relay

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	appdto "github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/model"
	relaychannel "github.com/QuantumNous/new-api/relay/channel"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/config"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/perf_metrics_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"

	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
	"gorm.io/gorm"
)

// normalizeResponsesWSTestMessage runs the read-loop envelope parse followed by
// request normalization, exactly as the session does for one response.create.
func normalizeResponsesWSTestMessage(message []byte) (responsesWSCreateRequest, string, error) {
	envelope, streamID, err := parseResponsesWSEnvelope(message)
	if err != nil {
		return responsesWSCreateRequest{StreamID: streamID}, envelope.EventID, err
	}
	create, err := normalizeResponsesWSCreateEvent(message, envelope, streamID)
	return create, envelope.EventID, err
}

func TestNormalizeResponsesWSMaxOutputTokens(t *testing.T) {
	for _, tc := range []struct {
		value string
		valid bool
	}{
		{value: "0", valid: true},
		{value: "1073741823", valid: true},
		{value: "1073741824"},
		{value: "18446744073686646784"},
		{value: "-1"},
	} {
		for _, wrapped := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/wrapped=%t", tc.value, wrapped), func(t *testing.T) {
				fields := `"model":"gpt-5.1","input":"hi","max_output_tokens":` + tc.value
				payload := `{"type":"response.create",` + fields + `}`
				if wrapped {
					payload = `{"type":"response.create","response":{` + fields + `}}`
				}
				create, _, err := normalizeResponsesWSTestMessage([]byte(payload))
				if !tc.valid {
					require.Error(t, err)
					assert.Equal(t, http.StatusBadRequest, newResponsesWSInvalidRequestError(err).StatusCode)
					return
				}
				require.NoError(t, err)
				require.NotNil(t, create.Request.MaxOutputTokens)
				assert.Equal(t, tc.value, fmt.Sprint(*create.Request.MaxOutputTokens))
			})
		}
	}
}

func TestSelectResponsesWSChannelHonorsPinsAndFilters(t *testing.T) {
	require.NoError(t, i18n.Init())
	database := setupRelayChannelDB(t)
	enabled := &model.Channel{Name: "enabled", Key: "sk-test", Status: common.ChannelStatusEnabled, Type: constant.ChannelTypeOpenAI}
	enabled.SetSetting(dto.ChannelSettings{ResponsesWebSocketEnabled: true})
	wsDisabled := &model.Channel{Name: "ws-disabled", Key: "sk-test", Status: common.ChannelStatusEnabled, Type: constant.ChannelTypeOpenAI}
	disabled := &model.Channel{Name: "disabled", Key: "sk-test", Status: common.ChannelStatusManuallyDisabled, Type: constant.ChannelTypeOpenAI}
	filtered := &model.Channel{Name: "filtered", Key: "sk-test", Status: common.ChannelStatusEnabled, Type: constant.ChannelTypeAdvancedCustom}
	for _, channel := range []*model.Channel{enabled, disabled, filtered, wsDisabled} {
		require.NoError(t, database.Create(channel).Error)
	}
	for _, tc := range []struct {
		name      string
		channelID int
		status    int
	}{
		{name: "token pin overrides origin pin", channelID: enabled.Id},
		{name: "disabled pin rejects", channelID: disabled.Id, status: http.StatusForbidden},
		{name: "pin cannot bypass websocket switch", channelID: wsDisabled.Id, status: http.StatusBadRequest},
		{name: "pin cannot bypass path filter", channelID: filtered.Id, status: http.StatusBadRequest},
		{name: "missing pin rejects", channelID: 99999, status: http.StatusBadRequest},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodGet, "/v1/responses", nil)
			constraints := service.GetChannelConstraints(c)
			constraints.AddPin(appdto.ChannelPin{ChannelId: disabled.Id, Source: appdto.PinSourceOriginTask, Rank: appdto.PinRankOriginTask, RetryMode: appdto.PinRetrySameChannel})
			constraints.AddPin(appdto.ChannelPin{ChannelId: tc.channelID, Source: appdto.PinSourceToken, Rank: appdto.PinRankToken, RetryMode: appdto.PinRetrySingleAttempt})
			constraints.AddFilter(appdto.ChannelFilter{Kind: appdto.FilterRequestPath, RequestPath: c.Request.URL.Path})
			channel, apiErr := selectResponsesWSChannel(c, "gpt-5.1", &service.RetryParam{Ctx: c, ModelName: "gpt-5.1", TokenGroup: "default"})
			if tc.status != 0 {
				require.NotNil(t, apiErr)
				assert.Equal(t, tc.status, apiErr.StatusCode)
				assert.Nil(t, channel)
				assert.False(t, service.ShouldRetryRelayError(c, apiErr, 2))
				return
			}
			require.Nil(t, apiErr)
			require.NotNil(t, channel)
			assert.Equal(t, enabled.Id, channel.Id)
			assert.Equal(t, enabled.Id, common.GetContextKeyInt(c, constant.ContextKeyChannelId))
			assert.False(t, service.ShouldRetryRelayError(c, types.NewErrorWithStatusCode(errors.New("upstream failed"), types.ErrorCodeDoRequestFailed, 503), 2))
		})
	}
}

// The WebSocket relay must admit the same model names as the HTTP distributor
// when a token restricts models (reasoning suffixes and @modifiers included).
func TestCheckResponsesWSModelAccessMatchesHTTPTokenLimits(t *testing.T) {
	for _, tc := range []struct {
		model  string
		status int
	}{
		{model: "gpt-5.1"},
		{model: "gpt-5.1-high"},
		{model: "gpt-5.1@thinking:on"},
		{model: "gpt-4o", status: http.StatusForbidden},
	} {
		t.Run(tc.model, func(t *testing.T) {
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodGet, "/v1/responses", nil)
			common.SetContextKey(c, constant.ContextKeyTokenModelLimitEnabled, true)
			common.SetContextKey(c, constant.ContextKeyTokenModelLimit, map[string]bool{"gpt-5.1": true})
			apiErr := checkResponsesWSModelAccess(c, tc.model)
			if tc.status == 0 {
				assert.Nil(t, apiErr)
				return
			}
			require.NotNil(t, apiErr)
			assert.Equal(t, tc.status, apiErr.StatusCode)
			assert.False(t, service.ShouldRetryRelayError(c, apiErr, 2))
		})
	}
}

func TestSelectResponsesWSChannelAcceptsNativeResponsesChannelTypes(t *testing.T) {
	require.NoError(t, i18n.Init())
	database := setupRelayChannelDB(t)
	nativeRoute := &dto.AdvancedCustomConfig{Routes: []dto.AdvancedCustomRoute{{IncomingPath: "/v1/responses", UpstreamPath: "/v1/responses"}}}
	noneRoute := &dto.AdvancedCustomConfig{Routes: []dto.AdvancedCustomRoute{{IncomingPath: "/v1/responses", UpstreamPath: "/v1/responses", Converter: "none"}}}
	convertedRoute := &dto.AdvancedCustomConfig{Routes: []dto.AdvancedCustomRoute{{IncomingPath: "/v1/responses", UpstreamPath: "/v1/chat/completions", Converter: "openai_responses_to_openai_chat_completions"}}}
	chatRoute := &dto.AdvancedCustomConfig{Routes: []dto.AdvancedCustomRoute{{IncomingPath: "/v1/chat/completions", UpstreamPath: "/v1/chat/completions"}}}
	for _, tc := range []struct {
		name        string
		channelType int
		advanced    *dto.AdvancedCustomConfig
		rejectedBy  appdto.ChannelFilterKind
	}{
		{name: "azure", channelType: constant.ChannelTypeAzure},
		{name: "new api", channelType: constant.ChannelTypeNewAPI},
		{name: "sub2api", channelType: constant.ChannelTypeSub2API},
		{name: "advanced custom native responses route", channelType: constant.ChannelTypeAdvancedCustom, advanced: nativeRoute},
		{name: "advanced custom explicit none converter", channelType: constant.ChannelTypeAdvancedCustom, advanced: noneRoute},
		{name: "advanced custom converter route", channelType: constant.ChannelTypeAdvancedCustom, advanced: convertedRoute, rejectedBy: appdto.FilterResponsesWebSocket},
		{name: "advanced custom without responses route", channelType: constant.ChannelTypeAdvancedCustom, advanced: chatRoute, rejectedBy: appdto.FilterRequestPath},
		{name: "anthropic", channelType: constant.ChannelTypeAnthropic, rejectedBy: appdto.FilterResponsesWebSocket},
	} {
		t.Run(tc.name, func(t *testing.T) {
			channel := &model.Channel{Name: tc.name, Key: "sk-test", Status: common.ChannelStatusEnabled, Type: tc.channelType}
			channel.SetSetting(dto.ChannelSettings{ResponsesWebSocketEnabled: true})
			channel.SetOtherSettings(dto.ChannelOtherSettings{AdvancedCustom: tc.advanced})
			require.NoError(t, database.Create(channel).Error)
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodGet, "/v1/responses", nil)
			constraints := service.GetChannelConstraints(c)
			constraints.AddPin(appdto.ChannelPin{ChannelId: channel.Id, Source: appdto.PinSourceToken, Rank: appdto.PinRankToken, RetryMode: appdto.PinRetrySingleAttempt})
			constraints.AddFilter(appdto.ChannelFilter{Kind: appdto.FilterRequestPath, RequestPath: c.Request.URL.Path})
			selected, apiErr := selectResponsesWSChannel(c, "ws-model", &service.RetryParam{Ctx: c, ModelName: "ws-model", TokenGroup: "default"})
			if tc.rejectedBy != "" {
				require.NotNil(t, apiErr)
				assert.Nil(t, selected)
				assert.Equal(t, http.StatusBadRequest, apiErr.StatusCode)
				assert.Equal(t, types.ErrorCode(tc.rejectedBy), apiErr.GetErrorCode())
				return
			}
			require.Nil(t, apiErr)
			require.NotNil(t, selected)
			assert.Equal(t, channel.Id, selected.Id)
		})
	}
}

func TestResponsesWSAzureDialUsesAzureResponsesURLAndAPIKey(t *testing.T) {
	for _, tc := range []struct {
		name           string
		host           string
		responsesVer   string
		wantPath       string
		wantAPIVersion string
		channelAPIVer  string
	}{
		{name: "openai v1 default preview", wantPath: "/openai/v1/responses", wantAPIVersion: "preview"},
		{name: "channel responses version", responsesVer: "2025-04-01-preview", wantPath: "/openai/v1/responses", wantAPIVersion: "2025-04-01-preview"},
		{name: "cognitiveservices uses channel api version", host: "cognitiveservices.azure.com", channelAPIVer: "2025-03-01-preview", wantPath: "/openai/responses", wantAPIVersion: "2025-03-01-preview"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			handshake := make(chan *http.Request, 1)
			upgrader := websocket.Upgrader{}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				handshake <- r
				conn, err := upgrader.Upgrade(w, r, nil)
				if err != nil {
					return
				}
				_ = conn.Close()
			}))
			defer server.Close()

			// The host check only inspects the base URL text, so a path segment
			// is enough to select the cognitiveservices URL form.
			baseURL := server.URL
			if tc.host != "" {
				baseURL += "/" + tc.host
			}
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodGet, "/v1/responses", nil)
			info := &relaycommon.RelayInfo{
				RelayMode:      relayconstant.RelayModeResponses,
				RequestURLPath: "/v1/responses",
				ChannelMeta: &relaycommon.ChannelMeta{
					ChannelType:          constant.ChannelTypeAzure,
					ChannelBaseUrl:       baseURL,
					ApiType:              constant.APITypeOpenAI,
					ApiVersion:           tc.channelAPIVer,
					ApiKey:               "azure-key",
					UpstreamModelName:    "gpt-test",
					ChannelOtherSettings: dto.ChannelOtherSettings{AzureResponsesVersion: tc.responsesVer},
				},
			}
			adaptor := GetAdaptor(info.ApiType)
			adaptor.Init(info)
			target, err := relaychannel.DoWssRequest(adaptor, c, info, nil)
			require.NoError(t, err)
			_ = target.Close()

			r := <-handshake
			assert.Equal(t, strings.TrimPrefix(baseURL, server.URL)+tc.wantPath, r.URL.Path)
			assert.Equal(t, tc.wantAPIVersion, r.URL.Query().Get("api-version"))
			assert.Equal(t, "azure-key", r.Header.Get("api-key"))
			assert.Empty(t, r.Header.Get("Authorization"))
		})
	}
}

func TestRestoreConnectionContextRejectsChangedAdvancedCustomRoute(t *testing.T) {
	database := setupRelayChannelDB(t)
	baseURL := "http://upstream.example"
	channel := &model.Channel{Name: "advanced", Key: "sk-test", Status: common.ChannelStatusEnabled, Type: constant.ChannelTypeAdvancedCustom, BaseURL: &baseURL}
	channel.SetSetting(dto.ChannelSettings{ResponsesWebSocketEnabled: true})
	channel.SetOtherSettings(dto.ChannelOtherSettings{AdvancedCustom: &dto.AdvancedCustomConfig{Routes: []dto.AdvancedCustomRoute{{IncomingPath: "/v1/responses", UpstreamPath: "/v1/responses"}}}})
	require.NoError(t, database.Create(channel).Error)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodGet, "/v1/responses", nil)
	service.GetChannelConstraints(c).AddPin(appdto.ChannelPin{ChannelId: channel.Id, Source: appdto.PinSourceToken, Rank: appdto.PinRankToken, RetryMode: appdto.PinRetrySingleAttempt})
	route, ok := channel.GetOtherSettings().AdvancedCustom.MatchPathForModel("/v1/responses", "ws-model")
	require.True(t, ok)
	session := &responsesWSSession{lockedChannelID: channel.Id, lockedModel: "ws-model", lockedKey: "sk-test", lockedRoute: route,
		lockedContext: map[constant.ContextKey]any{constant.ContextKeyChannelBaseUrl: channel.GetBaseURL(), constant.ContextKeyChannelHeaderOverride: channel.GetHeaderOverride()}}
	require.Nil(t, session.restoreConnectionContext(c, "ws-model"))

	// Request-level edits (model list, explicit none converter) keep the connection.
	channel.SetOtherSettings(dto.ChannelOtherSettings{AdvancedCustom: &dto.AdvancedCustomConfig{Routes: []dto.AdvancedCustomRoute{{IncomingPath: "/v1/responses", UpstreamPath: "/v1/responses", Converter: "none", Models: []string{"ws-model", "other-model"}}}}})
	require.NoError(t, database.Model(channel).Update("settings", channel.OtherSettings).Error)
	require.Nil(t, session.restoreConnectionContext(c, "ws-model"))

	channel.SetOtherSettings(dto.ChannelOtherSettings{AdvancedCustom: &dto.AdvancedCustomConfig{Routes: []dto.AdvancedCustomRoute{{IncomingPath: "/v1/responses", UpstreamPath: "/v2/responses"}}}})
	require.NoError(t, database.Model(channel).Update("settings", channel.OtherSettings).Error)
	apiErr := session.restoreConnectionContext(c, "ws-model")
	require.NotNil(t, apiErr)
	assert.Equal(t, http.StatusForbidden, apiErr.StatusCode)
	assert.ErrorContains(t, apiErr, "upstream route changed")
}

func TestResponsesWSChannelRoutingRequiresExplicitOptIn(t *testing.T) {
	require.NoError(t, i18n.Init())
	database := setupRelayChannelDB(t)
	require.NoError(t, database.AutoMigrate(&model.Ability{}))
	legacy := &model.Channel{Name: "legacy-http", Key: "sk-test", Type: constant.ChannelTypeOpenAI, Status: common.ChannelStatusEnabled, Group: "default", Models: "ws-model", Priority: common.GetPointer(int64(10))}
	enabled := &model.Channel{Name: "websocket", Key: "sk-test", Type: constant.ChannelTypeCodex, Status: common.ChannelStatusEnabled, Group: "default", Models: "ws-model", Priority: common.GetPointer(int64(0))}
	unsupported := &model.Channel{Name: "unsupported", Key: "sk-test", Type: constant.ChannelTypeAnthropic, Status: common.ChannelStatusEnabled, Group: "default", Models: "ws-model", Priority: common.GetPointer(int64(5))}
	enabled.SetSetting(dto.ChannelSettings{ResponsesWebSocketEnabled: true})
	unsupported.SetSetting(dto.ChannelSettings{ResponsesWebSocketEnabled: true})
	for _, channel := range []*model.Channel{legacy, enabled, unsupported} {
		require.NoError(t, database.Create(channel).Error)
		require.NoError(t, database.Create(&model.Ability{ChannelId: channel.Id, Model: "ws-model", Group: "default", Enabled: true, Priority: channel.Priority}).Error)
	}
	previousCache := common.MemoryCacheEnabled
	t.Cleanup(func() {
		defer func() { common.MemoryCacheEnabled = previousCache }()
		ids := []int{legacy.Id, enabled.Id, unsupported.Id}
		require.NoError(t, database.Where("channel_id IN ?", ids).Delete(&model.Ability{}).Error)
		require.NoError(t, database.Where("id IN ?", ids).Delete(&model.Channel{}).Error)
		model.InitChannelCache()
	})
	common.MemoryCacheEnabled = true
	model.InitChannelCache()
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodGet, "/v1/responses", nil)
	params := &service.RetryParam{Ctx: c, ModelName: "ws-model", TokenGroup: "default"}
	channel, apiErr := selectResponsesWSChannel(c, "ws-model", params)
	require.Nil(t, apiErr)
	require.NotNil(t, channel)
	assert.Equal(t, enabled.Id, channel.Id)
	httpChannel, err := model.GetRandomSatisfiedChannel("default", "ws-model", 0, nil)
	require.NoError(t, err)
	require.NotNil(t, httpChannel)
	assert.Equal(t, legacy.Id, httpChannel.Id)

	// Disabling the saved setting takes effect for the next create on an existing session.
	enabled.SetSetting(dto.ChannelSettings{ResponsesWebSocketEnabled: false})
	require.NoError(t, database.Model(enabled).Update("setting", enabled.Setting).Error)
	model.InitChannelCache()
	session := &responsesWSSession{lockedChannelID: enabled.Id, lockedModel: "ws-model"}
	apiErr = session.restoreConnectionContext(c, "ws-model")
	require.NotNil(t, apiErr)
	assert.Equal(t, http.StatusForbidden, apiErr.StatusCode)
	channel, apiErr = selectResponsesWSChannel(c, "ws-model", params)
	require.NotNil(t, apiErr)
	assert.Nil(t, channel)
}

// Session affinity follows the HTTP distributor: a strict binding to an
// unusable channel fails the request, a prefer binding falls back, and an
// unusable binding is dropped from the cache either way.
func TestSelectResponsesWSChannelHonorsStrictSessionBinding(t *testing.T) {
	require.NoError(t, i18n.Init())
	database := setupRelayChannelDB(t)
	require.NoError(t, database.AutoMigrate(&model.Ability{}))
	bound := &model.Channel{Name: "bound", Key: "sk-test", Type: constant.ChannelTypeOpenAI, Status: common.ChannelStatusAutoDisabled, Group: "default", Models: "ws-model", Priority: common.GetPointer(int64(10))}
	fallback := &model.Channel{Name: "fallback", Key: "sk-test", Type: constant.ChannelTypeOpenAI, Status: common.ChannelStatusEnabled, Group: "default", Models: "ws-model", Priority: common.GetPointer(int64(0))}
	for _, channel := range []*model.Channel{bound, fallback} {
		channel.SetSetting(dto.ChannelSettings{ResponsesWebSocketEnabled: true})
		require.NoError(t, database.Create(channel).Error)
		require.NoError(t, database.Create(&model.Ability{ChannelId: channel.Id, Model: "ws-model", Group: "default", Enabled: channel.Status == common.ChannelStatusEnabled, Priority: channel.Priority}).Error)
	}
	previousCache := common.MemoryCacheEnabled
	t.Cleanup(func() {
		defer func() { common.MemoryCacheEnabled = previousCache }()
		ids := []int{bound.Id, fallback.Id}
		require.NoError(t, database.Where("channel_id IN ?", ids).Delete(&model.Ability{}).Error)
		require.NoError(t, database.Where("id IN ?", ids).Delete(&model.Channel{}).Error)
		model.InitChannelCache()
	})
	common.MemoryCacheEnabled = true
	model.InitChannelCache()
	affinity := operation_setting.GetChannelAffinitySetting()
	previousAffinity := *affinity
	t.Cleanup(func() { *affinity = previousAffinity })
	snapshot, err := model.BuildRequestPolicy(map[string]string{
		"channel_affinity_setting.enabled":      "true",
		"channel_affinity_setting.session_mode": "strict",
		"channel_affinity_setting.rules":        `[{"name":"session","model_regex":[".*"],"key_sources":[{"type":"request_header","key":"X-Session"}],"session_mode":"inherit"}]`,
	})
	require.NoError(t, err)
	*affinity = snapshot.Affinity
	newSessionContext := func() *gin.Context {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest(http.MethodGet, "/v1/responses", nil)
		c.Request.Header.Set("X-Session", t.Name())
		return c
	}
	seed := newSessionContext()
	_, found := service.GetPreferredChannelByAffinity(seed, "ws-model", "default")
	require.False(t, found)
	seed.Set("channel_id", bound.Id)
	service.RecordChannelAffinity(seed, bound.Id)
	t.Cleanup(func() { service.ClearCurrentChannelAffinityCache(seed) })

	strict := newSessionContext()
	channel, apiErr := selectResponsesWSChannel(strict, "ws-model", &service.RetryParam{Ctx: strict, ModelName: "ws-model", TokenGroup: "default", Retry: common.GetPointer(0)})
	require.NotNil(t, apiErr)
	assert.Nil(t, channel)
	assert.Equal(t, http.StatusServiceUnavailable, apiErr.StatusCode)
	assert.False(t, service.ShouldRetryRelayError(strict, apiErr, 2))
	_, found = service.GetPreferredChannelByAffinity(seed, "ws-model", "default")
	assert.False(t, found, "an unusable binding is cleared unless keep_on_channel_disabled is set")

	affinity.SessionMode = "prefer"
	service.RecordChannelAffinity(seed, bound.Id)
	prefer := newSessionContext()
	channel, apiErr = selectResponsesWSChannel(prefer, "ws-model", &service.RetryParam{Ctx: prefer, ModelName: "ws-model", TokenGroup: "default", Retry: common.GetPointer(0)})
	require.Nil(t, apiErr)
	require.NotNil(t, channel)
	assert.Equal(t, fallback.Id, channel.Id)
}

func TestNormalizeResponsesWSCreateEventWrapper(t *testing.T) {
	message := []byte(`{
		"type": "response.create",
		"event_id": "evt_1",
		"generate": false,
		"response": {
			"model": "gpt-5.3-codex-spark",
			"input": "hi",
			"store": false,
			"stream": true,
			"stream_options": {"include_usage": true}
		}
	}`)

	create, eventID, err := normalizeResponsesWSTestMessage(message)
	if err != nil {
		t.Fatalf("normalizeResponsesWSTestMessage() error = %v", err)
	}
	req := create.Request
	if eventID != "evt_1" {
		t.Fatalf("eventID = %q, want evt_1", eventID)
	}
	if req.Model != "gpt-5.3-codex-spark" {
		t.Fatalf("model = %q", req.Model)
	}
	if strings.TrimSpace(string(create.Generate)) != "false" {
		t.Fatalf("generate = %s, want false", create.Generate)
	}
	if req.Stream != nil {
		t.Fatalf("stream = %v, want nil", req.Stream)
	}
	if req.StreamOptions != nil {
		t.Fatalf("stream_options = %#v, want nil", req.StreamOptions)
	}
	if strings.TrimSpace(string(req.Store)) != "false" {
		t.Fatalf("store = %s, want false", req.Store)
	}
}

func TestNormalizeResponsesWSCreateEventFlat(t *testing.T) {
	message := []byte(`{
		"type": "response.create",
		"event_id": "evt_2",
		"model": "gpt-5.3-codex-spark",
		"input": "hi",
		"generate": false,
		"stream": true,
		"background": true,
		"stream_options": {"include_usage": true}
	}`)

	create, eventID, err := normalizeResponsesWSTestMessage(message)
	if err != nil {
		t.Fatalf("normalizeResponsesWSTestMessage() error = %v", err)
	}
	req := create.Request
	if eventID != "evt_2" {
		t.Fatalf("eventID = %q, want evt_2", eventID)
	}
	if req.Model != "gpt-5.3-codex-spark" {
		t.Fatalf("model = %q", req.Model)
	}
	if strings.TrimSpace(string(create.Generate)) != "false" {
		t.Fatalf("generate = %s, want false", create.Generate)
	}
	if req.Stream != nil {
		t.Fatalf("stream = %v, want nil", req.Stream)
	}
	if req.StreamOptions != nil {
		t.Fatalf("stream_options = %#v, want nil", req.StreamOptions)
	}
}

// The HTTP body and the upstream event keep the client's member order and
// number spelling; only the WebSocket members change.
func TestResponsesWSCreateEventKeepsClientBytes(t *testing.T) {
	message := []byte(`{"type":"response.create","model":"m","text":{"format":{"type":"json_schema","name":"r","schema":{"properties":{"b":{},"a":{}}}}},"temperature":1.0,"stream":true,"generate":false}`)

	create, _, err := normalizeResponsesWSTestMessage(message)
	require.NoError(t, err)
	assert.Equal(t, `{"model":"m","text":{"format":{"type":"json_schema","name":"r","schema":{"properties":{"b":{},"a":{}}}}},"temperature":1.0}`, string(create.Body))

	event, err := buildResponsesWSCreateEvent(create.Body, create.Generate, "s1")
	require.NoError(t, err)
	assert.Equal(t, `{"model":"m","text":{"format":{"type":"json_schema","name":"r","schema":{"properties":{"b":{},"a":{}}}}},"temperature":1.0,"type":"response.create","stream_id":"s1","generate":false}`, string(event))

	_, _, err = normalizeResponsesWSTestMessage([]byte(`{"type":"response.create","response":["m"]}`))
	assert.Error(t, err)
}

func TestBuildResponsesWSCreateEventIsFlat(t *testing.T) {
	payload := []byte(`{
		"model": "gpt-5.3-codex-spark",
		"input": "hi",
		"store": false,
		"event_id": "evt_upstream",
		"stream": true,
		"background": true,
		"stream_options": {"include_usage": true}
	}`)

	got, err := buildResponsesWSCreateEvent(payload, common.RawMessage(`false`), "")
	if err != nil {
		t.Fatalf("buildResponsesWSCreateEvent() error = %v", err)
	}
	var data map[string]any
	if err := common.Unmarshal(got, &data); err != nil {
		t.Fatalf("unmarshal result: %v", err)
	}
	if data["type"] != responsesWSEventTypeResponseCreate {
		t.Fatalf("type = %#v", data["type"])
	}
	if data["model"] != "gpt-5.3-codex-spark" || data["input"] != "hi" || data["store"] != false {
		t.Fatalf("unexpected flat event fields: %s", got)
	}
	if data["generate"] != false {
		t.Fatalf("generate = %#v, want false", data["generate"])
	}
	for _, key := range []string{"response", "event_id", "stream", "background", "stream_options"} {
		if _, ok := data[key]; ok {
			t.Fatalf("field %q should not be present in upstream event: %s", key, got)
		}
	}
}

func TestHTTPResponsesRequestOmitsWebSocketMetadata(t *testing.T) {
	var req dto.OpenAIResponsesRequest
	require.NoError(t, common.Unmarshal([]byte(`{"model":"gpt-5.3-codex-spark","input":"hi","generate":false,"stream_id":"planner"}`), &req))
	got, err := common.Marshal(req)
	require.NoError(t, err)
	var data map[string]any
	require.NoError(t, common.Unmarshal(got, &data))
	assert.NotContains(t, data, "stream_id")
	assert.NotContains(t, data, "generate")
}

func TestBuildResponsesWSErrorPayloadIncludesStatus(t *testing.T) {
	payload, err := buildResponsesWSErrorPayload("evt_err", "", types.NewErrorWithStatusCode(
		errors.New("model is required"),
		types.ErrorCodeInvalidRequest,
		http.StatusBadRequest,
		types.ErrOptionWithSkipRetry(),
	))
	if err != nil {
		t.Fatalf("buildResponsesWSErrorPayload() error = %v", err)
	}
	var data struct {
		Type    string             `json:"type"`
		Status  int                `json:"status"`
		EventID string             `json:"event_id"`
		Error   *types.OpenAIError `json:"error"`
	}
	if err := common.Unmarshal(payload, &data); err != nil {
		t.Fatalf("unmarshal result: %v", err)
	}
	if data.Type != "error" || data.Status != http.StatusBadRequest || data.EventID != "evt_err" {
		t.Fatalf("unexpected error event: %s", payload)
	}
	if data.Error == nil || data.Error.Code != string(types.ErrorCodeInvalidRequest) {
		t.Fatalf("unexpected error body: %#v", data.Error)
	}
}

func TestResponsesWSInvalidRequestErrorUsesBadRequestStatus(t *testing.T) {
	payload, err := buildResponsesWSErrorPayload("", "", newResponsesWSInvalidRequestError(errors.New("bad event")))
	if err != nil {
		t.Fatalf("buildResponsesWSErrorPayload() error = %v", err)
	}
	var data struct {
		Status int `json:"status"`
	}
	if err := common.Unmarshal(payload, &data); err != nil {
		t.Fatalf("unmarshal result: %v", err)
	}
	if data.Status != http.StatusBadRequest {
		t.Fatalf("status = %d, want %d", data.Status, http.StatusBadRequest)
	}
}

func newTestResponsesWSTarget(t *testing.T) (*websocket.Conn, func()) {
	t.Helper()
	target, _, cleanup := newTestWebSocketPair(t)
	return target, cleanup
}

func newTestWebSocketPair(t *testing.T) (*websocket.Conn, *websocket.Conn, func()) {
	t.Helper()
	upgrader := websocket.Upgrader{}
	serverConnCh := make(chan *websocket.Conn, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			t.Errorf("upgrade websocket: %v", err)
			return
		}
		serverConnCh <- conn
	}))

	targetURL := "ws" + strings.TrimPrefix(server.URL, "http")
	target, _, err := websocket.DefaultDialer.Dial(targetURL, nil)
	if err != nil {
		server.Close()
		t.Fatalf("dial websocket: %v", err)
	}
	serverConn := <-serverConnCh
	cleanup := func() {
		_ = target.Close()
		_ = serverConn.Close()
		server.Close()
	}
	return target, serverConn, cleanup
}

func TestResponsesWSMessageSizeLimit(t *testing.T) {
	previous := constant.MaxRequestBodyMB
	constant.MaxRequestBodyMB = 1
	t.Cleanup(func() { constant.MaxRequestBodyMB = previous })
	client, server, cleanup := newTestWebSocketPair(t)
	defer cleanup()
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodGet, "/v1/responses", nil)
	var admitted atomic.Bool
	done := make(chan struct{})
	go func() {
		defer close(done)
		ResponsesWebSocketHelper(c, server, func(*http.Request, string, func(*gin.Context) *types.NewAPIError) *types.NewAPIError {
			admitted.Store(true)
			return nil
		})
	}()
	_ = client.WriteMessage(websocket.TextMessage, []byte(strings.Repeat("x", (1<<20)+1)))
	require.NoError(t, client.SetReadDeadline(time.Now().Add(5*time.Second)))
	_, _, err := client.ReadMessage()
	assert.True(t, websocket.IsCloseError(err, websocket.CloseMessageTooBig), "oversized message must be rejected before admission: %v", err)
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("websocket request did not exit after oversized message")
	}
	assert.False(t, admitted.Load())
}

func TestResponsesWSShutdownInterruptsBusyWriter(t *testing.T) {
	client, server, cleanupClient := newTestWebSocketPair(t)
	defer cleanupClient()
	target, peer, cleanupTarget := newTestWebSocketPair(t)
	defer cleanupTarget()
	ctx, cancel := context.WithCancel(context.Background())
	s := &responsesWSSession{ctx: ctx, cancel: cancel, client: server, target: target}
	// Blocked network writers own these locks. Shutdown must not wait for
	// them: its close frames are bounded control writes, and closing the
	// sockets is what interrupts those writers.
	s.clientWriteMu.Lock()
	defer s.clientWriteMu.Unlock()
	s.targetWriteMu.Lock()
	defer s.targetWriteMu.Unlock()
	done := make(chan struct{})
	go func() { s.shutdown(websocket.CloseInternalServerErr, "upstream connection closed"); close(done) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("shutdown waited for a network writer")
	}
	// A dropped socket would read as a synthetic 1006; 1011 is the frame.
	for _, conn := range []*websocket.Conn{client, peer} {
		require.NoError(t, conn.SetReadDeadline(time.Now().Add(time.Second)))
		_, _, err := conn.ReadMessage()
		assert.True(t, websocket.IsCloseError(err, websocket.CloseInternalServerErr), "want a 1011 close frame, got %v", err)
	}
	assert.Nil(t, s.getTarget())

	// An upstream dial that completes after shutdown is closed with a frame too.
	late, latePeer, cleanupLate := newTestWebSocketPair(t)
	defer cleanupLate()
	assert.False(t, s.setTarget(late))
	require.NoError(t, latePeer.SetReadDeadline(time.Now().Add(time.Second)))
	_, _, err := latePeer.ReadMessage()
	assert.True(t, websocket.IsCloseError(err, websocket.CloseNormalClosure), "want a 1000 close frame, got %v", err)
}

func TestResponsesWSPassthroughPreservesRawPricingParameters(t *testing.T) {
	create, _, err := normalizeResponsesWSTestMessage([]byte(`{"type":"response.create","generate":false,"response":{"model":"gpt-5.1","input":"hi","vendor":{"tier":"premium"},"stream":true}}`))
	require.NoError(t, err)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(string(create.Body)))
	c.Request.Header.Set("Content-Type", "application/json")
	common.SetContextKey(c, constant.ContextKeyOriginalModel, create.Request.Model)
	common.SetContextKey(c, constant.ContextKeyChannelType, constant.ChannelTypeOpenAI)
	common.SetContextKey(c, constant.ContextKeyChannelSetting, dto.ChannelSettings{PassThroughBodyEnabled: true})
	info := relaycommon.GenRelayInfoResponses(c, &create.Request)
	payload, apiErr := buildResponsesWSCreatePayload(c, info, create.Request, create.Generate, create.StreamID)
	require.Nil(t, apiErr)
	assert.JSONEq(t, `{"type":"response.create","generate":false,"model":"gpt-5.1","input":"hi","vendor":{"tier":"premium"}}`, string(payload))
	storage, err := common.GetBodyStorage(c)
	require.NoError(t, err)
	require.NoError(t, storage.Close())
}

func TestResponsesWSStreamIdentity(t *testing.T) {
	for _, tc := range []struct {
		name, fields, want string
		invalid            bool
	}{
		{name: "default", fields: `"model":"gpt-4o"`},
		{name: "named", fields: `"model":"gpt-4o","stream_id":"planner.A-1_2"`, want: "planner.A-1_2"},
		{name: "wrapped", fields: `"response":{"model":"gpt-4o","stream_id":"wrapped"}`, want: "wrapped"},
		{name: "top-level-wins", fields: `"stream_id":"outer","response":{"model":"gpt-4o","stream_id":"inner"}`, want: "outer"},
		{name: "maximum", fields: `"model":"gpt-4o","stream_id":"` + strings.Repeat("a", 256) + `"`, want: strings.Repeat("a", 256)},
		{name: "too-long", fields: `"stream_id":"` + strings.Repeat("a", 257) + `"`, invalid: true},
		{name: "empty", fields: `"stream_id":""`, invalid: true},
		{name: "null", fields: `"stream_id":null`, invalid: true},
		{name: "number", fields: `"stream_id":123`, invalid: true},
		{name: "unicode", fields: `"stream_id":"计划"`, invalid: true},
		{name: "spaces", fields: `"stream_id":"a b"`, invalid: true},
		{name: "invalid-top-level", fields: `"stream_id":"","response":{"stream_id":"inner"}`, invalid: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			create, eventID, err := normalizeResponsesWSTestMessage([]byte(`{"type":"response.create","event_id":"test",` + tc.fields + `}`))
			assert.Equal(t, "test", eventID)
			if tc.invalid {
				require.ErrorContains(t, err, "stream_id")
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.want, create.StreamID)
			assert.NotContains(t, string(create.Body), "stream_id")
			for _, passthrough := range []bool{false, true} {
				c, _ := gin.CreateTestContext(httptest.NewRecorder())
				c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(string(create.Body)))
				common.SetContextKey(c, constant.ContextKeyOriginalModel, create.Request.Model)
				common.SetContextKey(c, constant.ContextKeyChannelType, constant.ChannelTypeOpenAI)
				common.SetContextKey(c, constant.ContextKeyChannelSetting, dto.ChannelSettings{PassThroughBodyEnabled: passthrough})
				info := relaycommon.GenRelayInfoResponses(c, &create.Request)
				payload, apiErr := buildResponsesWSCreatePayload(c, info, create.Request, create.Generate, create.StreamID)
				require.Nil(t, apiErr)
				var event map[string]any
				require.NoError(t, common.Unmarshal(payload, &event))
				if tc.want == "" {
					assert.NotContains(t, event, "stream_id")
				} else {
					assert.Equal(t, tc.want, event["stream_id"])
				}
				if storage, err := common.GetBodyStorage(c); err == nil {
					require.NoError(t, storage.Close())
				}
			}
		})
	}
}

func TestResponsesWSErrorAttribution(t *testing.T) {
	for _, tc := range []struct {
		name, payload, control            string
		terminal, ambiguous, controlError bool
	}{
		{name: "active-server-failure", payload: `{"status":500,"error":{"type":"server_error"}}`, terminal: true},
		{name: "other-stream", payload: `{"stream_id":"other","status":500}`},
		{name: "previous-response", payload: `{"response_id":"previous","status":500}`},
		{name: "cancel-event-id", payload: `{"event_id":"cancel","status":500}`, control: `{"event_id":"cancel"}`, controlError: true},
		{name: "cancel-target", payload: `{"response_id":"missing","status":400}`, control: `{"response_id":"missing"}`, controlError: true},
		{name: "cancel-code", payload: `{"error":{"type":"invalid_request_error","code":"response_not_found"}}`, control: `{"response_id":"missing"}`, controlError: true},
		{name: "ambiguous-after-cancel", payload: `{"status":500}`, control: `{"response_id":"active"}`, terminal: true, ambiguous: true},
		{name: "explicit-generation-failure", payload: `{"response_id":"active","status":500}`, control: `{"response_id":"active"}`, terminal: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var event responsesWSErrorEvent
			require.NoError(t, common.Unmarshal([]byte(tc.payload), &event))
			terminal, ambiguous, controlError := responsesWSErrorEndsRequest(event, "planner", "active", []byte(tc.control))
			assert.Equal(t, tc.terminal, terminal)
			assert.Equal(t, tc.ambiguous, ambiguous)
			assert.Equal(t, tc.controlError, controlError)
		})
	}
}

// responsesWSExchange is one response.create on a new connection, answered by
// an upstream that reports its cost as the upstream of the cost tests does.
type responsesWSExchange struct {
	frames []string // the upstream's frames, in order
	// late are frames the upstream sends after the response ended, when no
	// request owns them. The client is read once more for them.
	late     []string
	cut      bool   // the upstream closes after its frames
	settings string // the channel's other settings, as saved
	group    string
}

// responsesWSFrames is a whole response; member, when set, is a member of the
// response of the last event.
func responsesWSFrames(member string) []string {
	return []string{
		`{"type":"response.created","response":{"id":"resp_1","object":"response","created_at":1710000000,"status":"in_progress","model":"m","output":[]}}`,
		`{"type":"response.output_text.delta","item_id":"msg_1","output_index":0,"content_index":0,"delta":"hello there"}`,
		`{"type":"response.completed","response":` + upstreamCostAnswer(responsesUpstream, false, member) + `}`,
	}
}

// relayResponsesWSExchange runs the exchange through the WebSocket route, from
// the client's socket to the consume row, and returns the frames the client
// received with what was charged.
func relayResponsesWSExchange(t *testing.T, db *gorm.DB, exchange responsesWSExchange) ([]string, upstreamCostOutcome) {
	t.Helper()
	require.NoError(t, db.AutoMigrate(&model.Channel{}))
	upstreamCostSequence++
	name := fmt.Sprintf("responses-ws-%d", upstreamCostSequence)
	user := model.User{Username: name, AffCode: name, Quota: upstreamCostStartingQuota, Status: common.UserStatusEnabled}
	require.NoError(t, db.Create(&user).Error)
	token := model.Token{UserId: user.Id, Key: name, Name: name, RemainQuota: upstreamCostStartingQuota, Status: common.TokenStatusEnabled}
	require.NoError(t, db.Create(&token).Error)

	release := make(chan struct{})
	upgrader := websocket.Upgrader{}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		if _, _, err = conn.ReadMessage(); err != nil {
			return
		}
		frames := append(append([]string{}, exchange.frames...), exchange.late...)
		for _, frame := range frames {
			if conn.WriteMessage(websocket.TextMessage, []byte(frame)) != nil {
				return
			}
		}
		if !exchange.cut {
			<-release
		}
	}))
	t.Cleanup(func() {
		close(release)
		upstream.Close()
	})
	channel := &model.Channel{Name: name, Key: "sk-test", Status: common.ChannelStatusEnabled, Type: constant.ChannelTypeOpenAI,
		BaseURL: &upstream.URL, OtherSettings: exchange.settings}
	channel.SetSetting(dto.ChannelSettings{ResponsesWebSocketEnabled: true})
	require.NoError(t, db.Create(channel).Error)

	client, server, cleanup := newTestWebSocketPair(t)
	t.Cleanup(cleanup)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodGet, "/v1/responses", nil)
	c.Set(common.RequestIdKey, name)
	done := make(chan struct{})
	go func() {
		defer close(done)
		// The runner stands for the middleware: it names the caller, the group
		// the request is served in and, here, the channel.
		ResponsesWebSocketHelper(c, server, func(request *http.Request, requestID string, call func(*gin.Context) *types.NewAPIError) *types.NewAPIError {
			rc, _ := gin.CreateTestContext(httptest.NewRecorder())
			rc.Request = request
			rc.Set(common.RequestIdKey, requestID)
			common.SetContextKey(rc, constant.ContextKeyUserId, user.Id)
			common.SetContextKey(rc, constant.ContextKeyUserQuota, user.Quota)
			common.SetContextKey(rc, constant.ContextKeyUserGroup, "default")
			common.SetContextKey(rc, constant.ContextKeyUsingGroup, exchange.group)
			// With the low-balance reminder off, no work of the request is
			// left running once it settled.
			common.SetContextKey(rc, constant.ContextKeyUserSetting, dto.UserSetting{BillingPreference: "wallet_only", QuotaWarningEnabled: common.GetPointer(false)})
			common.SetContextKey(rc, constant.ContextKeyTokenId, token.Id)
			common.SetContextKey(rc, constant.ContextKeyTokenKey, token.Key)
			service.GetChannelConstraints(rc).AddPin(appdto.ChannelPin{ChannelId: channel.Id, Source: appdto.PinSourceToken, Rank: appdto.PinRankToken, RetryMode: appdto.PinRetrySingleAttempt})
			return call(rc)
		})
	}()

	require.NoError(t, client.WriteMessage(websocket.TextMessage, []byte(`{"type":"response.create","model":"m","input":"hi"}`)))
	require.NoError(t, client.SetReadDeadline(time.Now().Add(10*time.Second)))
	var received []string
	ended := false
	for {
		_, message, err := client.ReadMessage()
		if err != nil {
			require.True(t, exchange.cut, "the client's connection ended before the response did: %v", err)
			break
		}
		received = append(received, string(message))
		if ended {
			break
		}
		switch gjson.GetBytes(message, "type").String() {
		case "response.completed":
			ended = true
		case "error":
			// An error of another stream does not end this response.
			ended = !gjson.GetBytes(message, "stream_id").Exists()
		}
		if ended && len(exchange.late) == 0 {
			break
		}
	}
	_ = client.Close()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("the websocket route did not end with its client")
	}

	outcome := upstreamCostOutcome{client: strings.Join(received, "\n"), userID: user.Id}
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
	return received, outcome
}

// responsesWSPricedDB is the database of the cost tests with the prices the
// exchanges of these tests are charged at: model m at ratios of 1, group
// basic at 2 and plus at 3.
func responsesWSPricedDB(t *testing.T) *gorm.DB {
	t.Helper()
	db := upstreamCostDB(t)
	oldGroups, oldModels, oldCompletions := ratio_setting.GroupRatio2JSONString(), ratio_setting.ModelRatio2JSONString(), ratio_setting.CompletionRatio2JSONString()
	require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"default":1,"basic":2,"plus":3}`))
	require.NoError(t, ratio_setting.UpdateModelRatioByJSONString(`{"m":1}`))
	require.NoError(t, ratio_setting.UpdateCompletionRatioByJSONString(`{"m":1}`))
	// A performance sample is recorded in the background, past the end of
	// the request it measures.
	oldSampling := strconv.FormatBool(perf_metrics_setting.GetSetting().Enabled)
	require.NoError(t, config.GlobalConfig.LoadFromDB(map[string]string{"perf_metrics_setting.enabled": "false"}))
	t.Cleanup(func() {
		require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(oldGroups))
		require.NoError(t, ratio_setting.UpdateModelRatioByJSONString(oldModels))
		require.NoError(t, ratio_setting.UpdateCompletionRatioByJSONString(oldCompletions))
		require.NoError(t, config.GlobalConfig.LoadFromDB(map[string]string{"perf_metrics_setting.enabled": oldSampling}))
	})
	return db
}

// The WebSocket route sends the client the upstream's frames. A channel's
// response_drop_fields and upstream_cost_billing act on each of them as they
// do on the events of a stream: the cost is read first, then the named
// members are removed, and a frame that holds none of them is sent as it came.
func TestResponsesWSDropFieldsAndUpstreamCost(t *testing.T) {
	db := responsesWSPricedDB(t)

	const (
		// 0.000157 USD is 78.5 quota: 117.75 at 1.5 and 109.9 at 1.4.
		basicCharged = 118
		plusCharged  = 110
		basicTable   = 2 * upstreamCostTableQuota
		plusTable    = 3 * upstreamCostTableQuota

		reader        = `"readers":[{"path":"response.billing.billed_cost_usd","require":{"type":"response.completed","response.billing.status":"settled","response.billing.currency":"USD"}}]`
		byGroup       = `{"upstream_cost_billing":{"markup_by_group":{"basic":1.5,"plus":1.4},` + reader + `}}`
		byGroupCapped = `{"upstream_cost_billing":{"cap":true,"markup_by_group":{"basic":1.5,"plus":1.4},` + reader + `}}`
		readAndRemove = `{"response_drop_fields":["billing","response.billing"],"upstream_cost_billing":{"cap":true,"markup_by_group":{"basic":1.5,"plus":1.4},` + reader + `}}`
	)
	usable := upstreamCostBillingMember("settled", "USD", upstreamCostReported)
	costRecord := func(cost string, markup float64, capped bool) map[string]any {
		return map[string]any{"cost_usd": cost, "markup": markup, "capped": capped}
	}
	relay := func(t *testing.T, settings, group string, frames ...string) ([]string, upstreamCostOutcome) {
		t.Helper()
		return relayResponsesWSExchange(t, db, responsesWSExchange{frames: frames, settings: settings, group: group})
	}

	t.Run("a channel without either setting sends every frame as it came", func(t *testing.T) {
		frames := responsesWSFrames(usable)
		received, outcome := relay(t, `{}`, "basic", frames...)
		assert.Equal(t, frames, received)
		assert.Equal(t, basicTable, outcome.log.Quota)
		assert.Equal(t, basicTable, outcome.spent)
		assert.Nil(t, outcome.record)
	})

	t.Run("the named members are removed from the frame that holds them and from no other", func(t *testing.T) {
		frames := responsesWSFrames(usable + `,"vendor_id":"upstream-7"`)
		received, outcome := relay(t, `{"response_drop_fields":["response.billing"," response.vendor_id "]}`, "basic", frames...)
		require.Len(t, received, len(frames))
		assert.Equal(t, frames[:2], received[:2], "frames that hold no named member are sent as they came")
		assert.Equal(t, responsesWSFrames("")[2], received[2], "the last event loses the two members and nothing else")

		// What the gateway reads from the answer does not change.
		_, kept := relay(t, `{}`, "basic", frames...)
		assert.Equal(t, kept.log.Quota, outcome.log.Quota)
		assert.Equal(t, kept.log.PromptTokens, outcome.log.PromptTokens)
		assert.Equal(t, kept.log.CompletionTokens, outcome.log.CompletionTokens)
		assert.Equal(t, 1000, outcome.log.PromptTokens)
		assert.Equal(t, 500, outcome.log.CompletionTokens)
	})

	t.Run("a path no frame holds, a blank path and a path that cannot be removed change nothing", func(t *testing.T) {
		frames := responsesWSFrames(usable)
		received, _ := relay(t, `{"response_drop_fields":["billing","response.missing.member",""," ","response.bill*"]}`, "basic", frames...)
		assert.Equal(t, frames, received)
	})

	t.Run("a frame of another stream and a frame after the response lose the members too", func(t *testing.T) {
		other := `{"type":"response.output_text.delta","stream_id":"other","delta":"x","billing":{"billed_cost_usd":"0.5"}}`
		frames := responsesWSFrames(usable)
		frames = append(frames[:1:1], append([]string{other}, frames[1:]...)...)
		received, outcome := relayResponsesWSExchange(t, db, responsesWSExchange{
			frames: frames, late: frames[3:], group: "basic",
			settings: `{"response_drop_fields":["billing","response.billing"],"upstream_cost_billing":{"markup":1,"readers":[{"path":"billing.billed_cost_usd"}]}}`,
		})
		clean := responsesWSFrames("")
		assert.Equal(t, []string{
			clean[0],
			`{"type":"response.output_text.delta","stream_id":"other","delta":"x"}`,
			clean[1], clean[2], clean[2],
		}, received)
		assert.Equal(t, basicTable, outcome.log.Quota, "a frame of another stream is no cost of this request")
		assert.Equal(t, map[string]any{"reason": "no_reader_matched"}, outcome.record)
	})

	t.Run("two groups are charged the cost of the last event at their own markup", func(t *testing.T) {
		frames := responsesWSFrames(usable)
		received, basic := relay(t, byGroup, "basic", frames...)
		assert.Equal(t, frames, received, "reading the cost changes no frame")
		assert.Equal(t, "basic", basic.log.Group)
		assert.Equal(t, basicCharged, basic.log.Quota)
		assert.Equal(t, basicCharged, basic.spent)
		assert.Equal(t, basicCharged, basic.keySpent)
		assert.Equal(t, costRecord("0.000157", 1.5, false), basic.record)
		assert.Equal(t, 1000, basic.log.PromptTokens)
		assert.Equal(t, 500, basic.log.CompletionTokens)

		_, plus := relay(t, byGroup, "plus", frames...)
		assert.Equal(t, "plus", plus.log.Group)
		assert.Equal(t, plusCharged, plus.log.Quota)
		assert.Equal(t, plusCharged, plus.spent)
		assert.Equal(t, costRecord("0.000157", 1.4, false), plus.record)

		_, unnamed := relay(t, byGroup, "default", frames...)
		assert.Equal(t, upstreamCostTableQuota, unnamed.log.Quota)
		assert.Equal(t, map[string]any{"reason": "group_not_named"}, unnamed.record)

		_, pending := relay(t, byGroup, "basic", responsesWSFrames(upstreamCostBillingMember("pending", "USD", upstreamCostReported))...)
		assert.Equal(t, basicTable, pending.log.Quota)
		assert.Equal(t, map[string]any{"reason": "requirement_failed"}, pending.record)
	})

	t.Run("the cap holds the charge at the table charge and not below it", func(t *testing.T) {
		// 0.01 USD at 1.5 is 7500, above the 3000 of the table.
		dear := responsesWSFrames(upstreamCostBillingMember("settled", "USD", `"0.01"`))
		_, capped := relay(t, byGroupCapped, "basic", dear...)
		assert.Equal(t, basicTable, capped.log.Quota)
		assert.Equal(t, basicTable, capped.spent)
		assert.Equal(t, costRecord("0.01", 1.5, true), capped.record)

		_, uncapped := relay(t, byGroup, "basic", dear...)
		assert.Equal(t, 7500, uncapped.log.Quota)
		assert.Equal(t, costRecord("0.01", 1.5, false), uncapped.record)

		_, below := relay(t, byGroupCapped, "plus", responsesWSFrames(usable)...)
		assert.Equal(t, plusCharged, below.log.Quota)
		assert.Equal(t, costRecord("0.000157", 1.4, false), below.record)
	})

	t.Run("a reader that requires an event type reads that event alone", func(t *testing.T) {
		frames := responsesWSFrames(usable)
		frames[0] = `{"type":"response.created","response":{"id":"resp_1","object":"response","created_at":1710000000,"status":"in_progress","model":"m","output":[],"billing":{"billed_cost_usd":"0.5"}}}`
		const first = `{"upstream_cost_billing":{"markup":1.5,"readers":[{"path":"response.billing.billed_cost_usd","require":{"type":"response.created"}}]}}`
		_, created := relay(t, first, "basic", frames...)
		assert.Equal(t, 375000, created.log.Quota)
		assert.Equal(t, costRecord("0.5", 1.5, false), created.record)

		_, completed := relay(t, byGroup, "basic", frames...)
		assert.Equal(t, basicCharged, completed.log.Quota)
	})

	t.Run("a connection the upstream cuts before any event matched is charged as today", func(t *testing.T) {
		frames := responsesWSFrames(usable)[:2]
		received, off := relayResponsesWSExchange(t, db, responsesWSExchange{frames: frames, cut: true, settings: `{}`, group: "basic"})
		assert.Equal(t, frames, received)
		received, cut := relayResponsesWSExchange(t, db, responsesWSExchange{frames: frames, cut: true, settings: readAndRemove, group: "basic"})
		assert.Equal(t, frames, received)
		assert.Equal(t, off.log.Quota, cut.log.Quota)
		assert.Equal(t, off.spent, cut.spent)
		assert.Equal(t, map[string]any{"reason": "no_reader_matched"}, cut.record)
	})

	t.Run("one channel reads the cost and keeps it from the client", func(t *testing.T) {
		received, outcome := relay(t, readAndRemove, "basic", responsesWSFrames(usable)...)
		assert.Equal(t, responsesWSFrames(""), received)
		assert.NotContains(t, outcome.client, "billed_cost_usd")
		assert.Equal(t, basicCharged, outcome.log.Quota)
		assert.Equal(t, basicCharged, outcome.spent)
		assert.Equal(t, costRecord("0.000157", 1.5, false), outcome.record)
	})
}

// While a channel charges by the upstream's cost, a frame of the upstream
// that is no event of the Responses format, and none the route handles, is
// written to the client on no path of the route: the cost readers read one
// of the request's own stream, and nothing else does.
func TestResponsesWSForeignFrames(t *testing.T) {
	db := responsesWSPricedDB(t)
	const (
		// 0.000157 USD is 78.5 quota: 117.75 at 1.5.
		basicCharged = 118
		basicTable   = 2 * upstreamCostTableQuota

		lastEvent = `{"path":"response.billing.billed_cost_usd","require":{"type":"response.completed","response.billing.status":"settled","response.billing.currency":"USD"}}`
		ofReceipt = `{"path":"vendor.billing.billed_cost_usd","require":{"vendor.phase":"final","vendor.billing.status":"settled","vendor.billing.currency":"USD"}}`
		setting   = `{"upstream_cost_billing":{"markup_by_group":{"basic":1.5},"readers":[` + lastEvent + `,` + ofReceipt + `]}}`
	)
	usable := upstreamCostBillingMember("settled", "USD", upstreamCostReported)
	costRecord := map[string]any{"cost_usd": "0.000157", "markup": 1.5, "capped": false}
	// A receipt that states another cost: 0.5 USD at 1.5 is 375000.
	dearReceipt := upstreamCostReceipt("final", "settled", "USD", `"0.5"`)
	relay := func(t *testing.T, settings string, frames ...string) ([]string, upstreamCostOutcome) {
		t.Helper()
		return relayResponsesWSExchange(t, db, responsesWSExchange{frames: frames, settings: settings, group: "basic"})
	}

	t.Run("without the setting every frame is written as it came", func(t *testing.T) {
		events := responsesWSFrames(usable)
		frames := []string{upstreamCostForeignLine, events[0], `keepalive`, events[1], dearReceipt, events[2]}
		received, outcome := relay(t, `{}`, frames...)
		assert.Equal(t, frames, received)
		assert.Equal(t, basicTable, outcome.log.Quota)
		assert.Nil(t, outcome.record)
		assert.NotContains(t, outcome.log.Other, "withheld")
	})

	t.Run("a channel that takes its cost from the table writes every frame as it came", func(t *testing.T) {
		// 3000 in the group at a ratio of 2 is 1500 at a ratio of 1: a
		// quarter of it at a markup of 1.2 is 450.
		const tableShare = `{"upstream_cost_billing":{"table_share":0.25,"markup_by_group":{"basic":1.2}}}`
		events := responsesWSFrames(usable)
		frames := []string{upstreamCostForeignLine, events[0], `keepalive`, events[1], dearReceipt, events[2]}
		received, outcome := relay(t, tableShare, frames...)
		assert.Equal(t, frames, received)
		assert.Equal(t, 450, outcome.log.Quota)
		assert.Equal(t, 450, outcome.spent)
		assert.Equal(t, map[string]any{"cost_usd": "0.00075", "markup": 1.2, "capped": false, "cost_from": "table", "table_share": 0.25}, outcome.record)
		assert.Nil(t, outcome.withheld)
	})

	t.Run("the events of the request's own stream are written, and no other frame of it", func(t *testing.T) {
		events := responsesWSFrames(usable)
		// The cost is read from the last event alone.
		received, outcome := relay(t, strings.Replace(setting, `,`+ofReceipt, "", 1),
			upstreamCostForeignLine, events[0], `keepalive`, events[1], dearReceipt, events[2])
		assert.Equal(t, events, received)
		assertNoForeignLine(t, strings.ReplaceAll(outcome.client, usable, ""))
		assert.Equal(t, basicCharged, outcome.log.Quota)
		assert.Equal(t, basicCharged, outcome.spent)
		assert.Equal(t, costRecord, outcome.record)
		assert.Equal(t, 1000, outcome.log.PromptTokens)
		assert.Equal(t, 500, outcome.log.CompletionTokens)
		// The administrator's half of the row counts the frames kept back,
		// by type.
		assert.Equal(t, map[string]any{"response.vendor.request": 1.0, "response.vendor.receipt": 1.0, "(not an object)": 1.0}, outcome.withheld)

		// The caller's own log row holds none of it either.
		logs, _, err := model.GetUserLogs(outcome.userID, model.LogFilter{}, 0, 10)
		require.NoError(t, err)
		require.Len(t, logs, 1)
		assertNoForeignLine(t, logs[0].Other)
		for _, withheld := range []string{"admin_info", "upstream_cost", "cost_usd", "0.000157", "markup", "capped", "withheld"} {
			assert.NotContains(t, logs[0].Other, withheld)
		}
	})

	t.Run("a receipt of the request's own stream is read for its cost and not written", func(t *testing.T) {
		events := responsesWSFrames("")
		received, outcome := relay(t, setting, upstreamCostForeignLine, events[0], events[1],
			upstreamCostReceipt("final", "settled", "USD", upstreamCostReported), events[2])
		assert.Equal(t, events, received)
		assert.Equal(t, basicCharged, outcome.log.Quota)
		assert.Equal(t, costRecord, outcome.record)
	})

	t.Run("a foreign frame of another stream and one no request owns are neither written nor read", func(t *testing.T) {
		events := responsesWSFrames(usable)
		other := strings.Replace(dearReceipt, `{"type"`, `{"stream_id":"other","type"`, 1)
		require.Contains(t, other, `"stream_id":"other"`)
		received, outcome := relayResponsesWSExchange(t, db, responsesWSExchange{
			frames: []string{events[0], other, events[1], events[2]}, settings: setting, group: "basic",
			// The event that ended the response comes once more, after
			// frames of the upstream's own.
			late: []string{upstreamCostForeignLine, dearReceipt, events[2]},
		})
		assert.Equal(t, []string{events[0], events[1], events[2], events[2]}, received)
		assert.Equal(t, basicCharged, outcome.log.Quota, "the receipt of another stream is no cost of this request")
		assert.Equal(t, costRecord, outcome.record)
		// The frame kept back while the request ran is counted on it; the
		// ones no request owns are counted on none.
		assert.Equal(t, map[string]any{"response.vendor.receipt": 1.0}, outcome.withheld)
	})

	t.Run("an event type the channel names is written without the members the channel removes", func(t *testing.T) {
		listed := `{"response_drop_fields":["vendor.api_key_id","response.billing"],` +
			strings.Replace(setting, `{"upstream_cost_billing":{`, `"upstream_cost_billing":{"forward_event_types":["response.vendor.request"],`, 1)
		events := responsesWSFrames(usable)
		received, outcome := relay(t, listed, upstreamCostForeignLine, events[0], events[1], dearReceipt, events[2])
		assert.Equal(t, append([]string{
			strings.Replace(upstreamCostForeignLine, `"api_key_id":"22222222-2222-4222-8222-222222222222",`, "", 1),
		}, responsesWSFrames("")...), received, "the receipt, which the channel does not name, stays withheld")
		// Both carry a usable cost; the one read last is the request's.
		assert.Equal(t, basicCharged, outcome.log.Quota)
		assert.Equal(t, costRecord, outcome.record)
	})

	t.Run("an error that does not end the request is written as without the setting", func(t *testing.T) {
		events := responsesWSFrames(usable)
		frames := []string{events[0], `{"type":"error","stream_id":"other","status":429,"error":{"type":"rate_limit_error","message":"slow down"}}`, events[1], events[2]}
		received, _ := relay(t, `{}`, frames...)
		assert.Equal(t, frames, received)
		received, outcome := relay(t, setting, frames...)
		assert.Equal(t, frames, received)
		assert.Equal(t, basicCharged, outcome.log.Quota)
	})

	t.Run("a connection cut after a foreign first frame is charged the table charge", func(t *testing.T) {
		events := responsesWSFrames(usable)[:2]
		_, plain := relayResponsesWSExchange(t, db, responsesWSExchange{frames: events, cut: true, settings: setting, group: "basic"})
		require.Positive(t, plain.log.Quota)
		received, cut := relayResponsesWSExchange(t, db, responsesWSExchange{
			frames: append([]string{upstreamCostForeignLine}, events...), cut: true, settings: setting, group: "basic"})
		assert.Equal(t, events, received)
		assert.Equal(t, plain.log.Quota, cut.log.Quota)
		assert.Equal(t, plain.spent, cut.spent)
		assert.Equal(t, map[string]any{"reason": "no_reader_matched"}, cut.record)
	})
}
