package relay

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"testing"
	"testing/iotest"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/billingexpr"
	pluginruntime "github.com/QuantumNous/new-api/pkg/jsplugin"
	builtinplugins "github.com/QuantumNous/new-api/plugins"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/helper"
	kitdto "github.com/QuantumNous/new-api/relaykit/dto"
	kittypes "github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/billing_setting"
	"github.com/QuantumNous/new-api/setting/config"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func setupRelayChannelDB(t *testing.T) *gorm.DB {
	t.Helper()
	previousDB := model.DB
	previousType := common.MainDatabaseType()
	previousCache := common.MemoryCacheEnabled
	database, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := database.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	require.NoError(t, database.AutoMigrate(&model.Channel{}))
	model.DB = database
	common.SetMainDatabaseType(common.DatabaseTypeSQLite)
	common.MemoryCacheEnabled = false
	t.Cleanup(func() {
		model.DB = previousDB
		common.SetMainDatabaseType(previousType)
		common.MemoryCacheEnabled = previousCache
		require.NoError(t, sqlDB.Close())
	})
	return database
}

func TestRealtimeFetchAppliesChannelHeaderOverrides(t *testing.T) {
	database := setupRelayChannelDB(t)
	service.InitHttpClient()
	requests := make(chan *http.Request, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests <- r.Clone(r.Context())
		_, _ = w.Write([]byte(`{"name":"operations/task-1","done":false}`))
	}))
	t.Cleanup(server.Close)
	headerOverride := `{"X-API-Key":"{api_key}"}`
	channel := &model.Channel{
		Name: "realtime-header-override", Type: constant.ChannelTypeGemini,
		Key: "channel-key", BaseURL: &server.URL, HeaderOverride: &headerOverride,
	}
	require.NoError(t, database.Create(channel).Error)
	task := &model.Task{
		TaskID: "public-task", ChannelId: channel.Id,
		Status: model.TaskStatusInProgress, Progress: "50%",
		PrivateData: model.TaskPrivateData{
			Key: "saved-key", UpstreamTaskID: base64.RawURLEncoding.EncodeToString([]byte("operations/task-1")),
		},
	}

	tryRealtimeFetch(task, true)

	require.Len(t, requests, 1)
	request := <-requests
	assert.Equal(t, "/v1beta/operations/task-1", request.URL.Path)
	assert.Equal(t, "saved-key", request.Header.Get("X-API-Key"))
	assert.Equal(t, "saved-key", request.Header.Get("X-Goog-Api-Key"))
}

func TestRealtimeFetchRefundsTaskItFindsFailed(t *testing.T) {
	database := setupRelayChannelDB(t)
	require.NoError(t, database.AutoMigrate(&model.Task{}, &model.User{}, &model.Log{}))
	previousLogDB := model.LOG_DB
	previousFactory := service.GetTaskAdaptorFunc
	previousRedis := common.RedisEnabled
	model.LOG_DB = database
	common.RedisEnabled = false
	service.GetTaskAdaptorFunc = func(platform constant.TaskPlatform) service.TaskPollingAdaptor {
		if adaptor := GetTaskAdaptor(platform); adaptor != nil {
			return adaptor
		}
		return nil
	}
	t.Cleanup(func() {
		model.LOG_DB = previousLogDB
		service.GetTaskAdaptorFunc = previousFactory
		common.RedisEnabled = previousRedis
	})
	service.InitHttpClient()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"name":"operations/task-1","done":true,"error":{"code":3,"message":"blocked by safety"}}`))
	}))
	t.Cleanup(server.Close)
	channel := &model.Channel{Name: "realtime-refund", Type: constant.ChannelTypeGemini, Key: "channel-key", BaseURL: &server.URL}
	require.NoError(t, database.Create(channel).Error)
	require.NoError(t, database.Create(&model.User{Id: 7, Username: "realtime-owner", Quota: 100}).Error)
	task := &model.Task{
		TaskID: "public-task", Platform: constant.TaskPlatform(strconv.Itoa(constant.ChannelTypeGemini)),
		UserId: 7, ChannelId: channel.Id, Quota: 1000,
		Status: model.TaskStatusInProgress, Progress: "50%",
		PrivateData: model.TaskPrivateData{
			Key: "channel-key", UpstreamTaskID: base64.RawURLEncoding.EncodeToString([]byte("operations/task-1")),
		},
	}
	require.NoError(t, database.Create(task).Error)

	tryRealtimeFetch(task, true)

	var stored model.Task
	require.NoError(t, database.First(&stored, task.ID).Error)
	assert.Equal(t, model.TaskStatus(model.TaskStatusFailure), stored.Status)
	assert.Equal(t, "blocked by safety", stored.FailReason)
	assert.Zero(t, stored.Quota, "the failed task is refunded")
	var user model.User
	require.NoError(t, database.First(&user, 7).Error)
	assert.Equal(t, 1100, user.Quota)
}

func TestApplyChannelPinPreservesOriginTasksAndRetryMode(t *testing.T) {
	database := setupRelayChannelDB(t)
	channel := &model.Channel{Name: "origin-channel", Key: "sk-test", Status: common.ChannelStatusEnabled, Type: constant.ChannelTypeDoubaoVideo}
	require.NoError(t, database.Create(channel).Error)
	originTask := &model.Task{
		TaskID: "task-lock", ChannelId: channel.Id, Action: "text_to_video", Status: model.TaskStatusSuccess,
		PrivateData: model.TaskPrivateData{UpstreamTaskID: "upstream-task-lock"},
		Data:        []byte(`{"id":"upstream-task-lock"}`),
	}

	for _, tc := range []struct {
		name     string
		tokenPin bool
		apply    func(*gin.Context, *relaycommon.RelayInfo) *dto.TaskError
	}{
		{name: "origin affinity", apply: ApplyOriginTaskAffinity},
		{name: "same channel retry", apply: ApplyChannelPin},
		{name: "token pin suppresses channel lock", tokenPin: true, apply: ApplyChannelPin},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			common.SetContextKey(c, constant.ContextKeyOriginTasks, []*model.Task{originTask})
			constraints := service.GetChannelConstraints(c)
			constraints.AddPin(dto.ChannelPin{ChannelId: channel.Id, Source: dto.PinSourceOriginTask, Rank: dto.PinRankOriginTask, RetryMode: dto.PinRetrySameChannel})
			if tc.tokenPin {
				constraints.AddPin(dto.ChannelPin{ChannelId: channel.Id, Source: dto.PinSourceToken, Rank: dto.PinRankToken, RetryMode: dto.PinRetrySingleAttempt})
			}
			info := &relaycommon.RelayInfo{TaskRelayInfo: &relaycommon.TaskRelayInfo{}}
			require.Nil(t, tc.apply(c, info))
			if tc.tokenPin {
				assert.Nil(t, info.LockedChannel)
			} else {
				locked, ok := info.LockedChannel.(*model.Channel)
				require.True(t, ok)
				require.NotNil(t, locked)
				assert.Equal(t, channel.Id, locked.Id)
			}
			require.Len(t, info.OriginTasks, 1)
			assert.Equal(t, "task-lock", info.OriginTasks[0].TaskID)
			assert.Equal(t, "upstream-task-lock", info.OriginTasks[0].UpstreamTaskID)
			assert.Equal(t, "text_to_video", info.OriginTasks[0].Action)
			assert.Equal(t, string(model.TaskStatusSuccess), info.OriginTasks[0].Status)
			assert.Equal(t, []byte(originTask.Data), info.OriginTasks[0].Data)
		})
	}
}

func TestTaskModel2DtoNormalizesLegacyAction(t *testing.T) {
	task := &model.Task{Action: "firstTailGenerate"}

	dtoTask := TaskModel2Dto(task)

	assert.Equal(t, constant.TaskActionFirstTailToVideo, dtoTask.Action)
	assert.Equal(t, "firstTailGenerate", task.Action)
}

const mappingOrderSubmitPlugin = `
export const meta = {apiVersion:1,key:"maporder",name:"Map Order",version:"1.0.0",author:{name:"Test"},models:["declared-model"],fetchMode:"per_task"};
export function buildSubmitRequest(ctx) {
  return {url: ctx.baseUrl+"/submit", method:"POST", body:{upstreamModel: ctx.upstreamModel, model: ctx.model}, action:"text_to_video"};
}
export function parseSubmitResponse(){return {taskId:"1"};}
export function buildQueryRequest(){return {url:"https://provider.example"};}
export function parseTaskResult(){return {status:"SUCCESS"};}
`

const mappingOrderRewritePlugin = `
export const meta = {apiVersion:1,key:"maporder-rw",name:"Map Order RW",version:"1.0.0",author:{name:"Test"},models:["declared-model"],fetchMode:"per_task"};
export function buildSubmitRequest(ctx) {
  return {url: ctx.baseUrl+"/submit", method:"POST", body:{upstreamModel: ctx.upstreamModel}, rewriteModel:"rewritten"};
}
export function parseSubmitResponse(){return {taskId:"1"};}
export function buildQueryRequest(){return {url:"https://provider.example"};}
export function parseTaskResult(){return {status:"SUCCESS"};}
`

func pinMappingOrderPlugin(t *testing.T, c *gin.Context, source string) {
	t.Helper()
	plugin, err := pluginruntime.NewRegistry().Register(source, pluginruntime.Options{})
	require.NoError(t, err)
	c.Set(pluginruntime.ContextKeyPinnedPlugin, pluginruntime.PinnedPlugin{Plugin: plugin})
}

func newTaskSubmitContext(t *testing.T, originalModel, mapping string) (*gin.Context, *relaycommon.RelayInfo) {
	t.Helper()
	require.NoError(t, i18n.Init())
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/videos", nil)
	common.SetContextKey(c, constant.ContextKeyOriginalModel, originalModel)
	common.SetContextKey(c, constant.ContextKeyChannelBaseUrl, "https://provider.example")
	if mapping != "" {
		c.Set("model_mapping", mapping)
	}
	c.Set("task_request", map[string]any{"prompt": "p"})
	return c, &relaycommon.RelayInfo{TaskRelayInfo: &relaycommon.TaskRelayInfo{}}
}

func TestRelayTaskSubmitMapsBeforeValidateWhenOriginSet(t *testing.T) {
	const mapping = `{"alias-model":"mid-model","mid-model":"declared-model"}`

	c, info := newTaskSubmitContext(t, "alias-model", mapping)
	pinMappingOrderPlugin(t, c, mappingOrderSubmitPlugin)
	info.OriginModelName = "alias-model"

	_, taskErr := RelayTaskSubmit(c, info)
	require.NotNil(t, taskErr)
	assert.Equal(t, "model_price_error", taskErr.Code)
	assert.Equal(t, "alias-model", info.OriginModelName)
	assert.Equal(t, "declared-model", info.UpstreamModelName)
	assert.True(t, info.IsModelMapped)
}

func TestRelayTaskSubmitDeclaredNameWithoutMappingIsUnchanged(t *testing.T) {
	c, info := newTaskSubmitContext(t, "declared-model", "")
	pinMappingOrderPlugin(t, c, mappingOrderSubmitPlugin)
	info.OriginModelName = "declared-model"

	_, taskErr := RelayTaskSubmit(c, info)
	require.NotNil(t, taskErr)
	assert.Equal(t, "model_price_error", taskErr.Code)
	assert.Equal(t, "declared-model", info.OriginModelName)
	assert.Equal(t, "declared-model", info.UpstreamModelName)
	assert.False(t, info.IsModelMapped)
}

func TestRelayTaskSubmitDoesNotApplyMappingTwice(t *testing.T) {
	c, info := newTaskSubmitContext(t, "alias-model", `{"alias-model":"declared-model"}`)
	pinMappingOrderPlugin(t, c, mappingOrderRewritePlugin)
	info.OriginModelName = "alias-model"

	_, taskErr := RelayTaskSubmit(c, info)
	require.NotNil(t, taskErr)
	assert.Equal(t, "model_price_error", taskErr.Code)
	assert.Equal(t, "rewritten", info.UpstreamModelName, "late mapping would overwrite rewriteModel with the chain tail")
	assert.Equal(t, "alias-model", info.OriginModelName)
}

func TestRelayTaskSubmitEmptyOriginKeepsLateMapping(t *testing.T) {
	plugin, err := pluginruntime.NewRegistry().Register(mappingOrderSubmitPlugin, pluginruntime.Options{})
	require.NoError(t, err)
	synthesized := service.CoverTaskActionToModelName(constant.TaskPlatform(plugin.Meta.Key), "text_to_video")
	c, info := newTaskSubmitContext(t, "pre-validate-upstream",
		`{"pre-validate-upstream":"should-not-apply-early","`+synthesized+`":"legacy-tail"}`)
	c.Set(pluginruntime.ContextKeyPinnedPlugin, pluginruntime.PinnedPlugin{Plugin: plugin})
	info.OriginModelName = ""

	_, taskErr := RelayTaskSubmit(c, info)
	require.NotNil(t, taskErr)
	assert.Equal(t, "model_price_error", taskErr.Code)
	assert.Equal(t, synthesized, info.OriginModelName)
	assert.Equal(t, "legacy-tail", info.UpstreamModelName)
	assert.True(t, info.IsModelMapped)
}

const billingFallbackPlugin = `
export const meta = {apiVersion:1,key:"bill-fallback",name:"Bill Fallback",version:"1.0.0",author:{name:"Test"},models:["declared-model"],fetchMode:"per_task"};
export function buildSubmitRequest(ctx) {
  return {url: ctx.baseUrl+"/submit", method:"POST", body:{upstreamModel: ctx.upstreamModel, model: ctx.model}, action:"text_to_video"};
}
export function parseSubmitResponse(){return {taskId:"1"};}
export function buildQueryRequest(){return {url:"https://provider.example"};}
export function parseTaskResult(){return {status:"SUCCESS"};}
`

func saveBillingConfig(t *testing.T) {
	t.Helper()
	saved := map[string]string{}
	require.NoError(t, config.GlobalConfig.SaveToDB(func(key, value string) error {
		saved[key] = value
		return nil
	}))
	t.Cleanup(func() {
		require.NoError(t, config.GlobalConfig.LoadFromDB(saved))
	})
}

func TestRelayTaskSubmitAliasBillingIdentityAndExprFallback(t *testing.T) {
	const mapping = `{"alias-model":"declared-model"}`
	const aliasExpr = `tier("alias", 2)`
	const tailExpr = `tier("tail", 3)`
	const legacyExpr = `tier("legacy", u("old_units") * 2)`

	tests := []struct {
		name       string
		modes      map[string]string
		exprs      map[string]string
		wantTiered bool
		wantExpr   string
		source     string
	}{
		{
			name:       "alias own tiered wins",
			modes:      map[string]string{"alias-model": "tiered_expr", "declared-model": "tiered_expr"},
			exprs:      map[string]string{"alias-model": aliasExpr, "declared-model": tailExpr},
			wantTiered: true,
			wantExpr:   aliasExpr,
		},
		{
			name:       "fallback uses tail expr",
			modes:      map[string]string{"declared-model": "tiered_expr"},
			exprs:      map[string]string{"declared-model": tailExpr},
			wantTiered: true,
			wantExpr:   tailExpr,
		},
		{
			name:       "stored expression keeps running after schema narrows",
			modes:      map[string]string{"declared-model": "tiered_expr"},
			exprs:      map[string]string{"declared-model": legacyExpr},
			wantTiered: true,
			wantExpr:   legacyExpr,
			source: strings.Replace(billingFallbackPlugin, `fetchMode:"per_task"`, `fetchMode:"per_task", usageSchema:{old_units:{type:"number",unit:"count"}}, usageProfiles:[{models:["declared-model"],schema:{seconds:{type:"number",unit:"second"}}}]`, 1) + `
export function extractUsage(){return {old_units:2};}
`,
		},
		{
			name:       "neither tiered uses ordinary pricing",
			wantTiered: false,
		},
	}
	for _, testCase := range tests {
		t.Run(testCase.name, func(t *testing.T) {
			saveBillingConfig(t)
			if len(testCase.modes) > 0 {
				modeJSON, marshalErr := common.Marshal(testCase.modes)
				require.NoError(t, marshalErr)
				exprJSON, marshalErr := common.Marshal(testCase.exprs)
				require.NoError(t, marshalErr)
				require.NoError(t, config.GlobalConfig.LoadFromDB(map[string]string{
					"billing_setting.billing_mode": string(modeJSON),
					"billing_setting.billing_expr": string(exprJSON),
				}))
				if testCase.wantExpr == aliasExpr {
					require.Equal(t, billing_setting.BillingModeTieredExpr, billing_setting.GetBillingMode("alias-model"))
				} else {
					require.Equal(t, billing_setting.BillingModeRatio, billing_setting.GetBillingMode("alias-model"))
					require.Equal(t, billing_setting.BillingModeTieredExpr, billing_setting.GetBillingMode("declared-model"))
				}
			}

			c, info := newTaskSubmitContext(t, "alias-model", mapping)
			c.Set("group", "default")
			info.UserGroup = "default"
			info.UsingGroup = "default"
			source := testCase.source
			if source == "" {
				source = billingFallbackPlugin
			}
			pinMappingOrderPlugin(t, c, source)
			info.OriginModelName = "alias-model"

			_, taskErr := RelayTaskSubmit(c, info)
			require.NotNil(t, taskErr)
			assert.Equal(t, "alias-model", info.OriginModelName)
			assert.Equal(t, "declared-model", info.UpstreamModelName)
			assert.True(t, info.IsModelMapped)

			task := model.InitTask(constant.TaskPlatform("bill-fallback"), info)
			assert.Equal(t, "alias-model", task.Properties.OriginModelName)
			assert.Equal(t, "declared-model", task.Properties.UpstreamModelName)

			if testCase.wantTiered {
				require.NotNil(t, info.TieredBillingSnapshot, "submission error: %+v", taskErr)
				assert.Equal(t, "alias-model", info.TieredBillingSnapshot.ModelName)
				assert.Equal(t, testCase.wantExpr, info.TieredBillingSnapshot.ExprString)
				assert.Equal(t, billingexpr.ExprHashString(testCase.wantExpr), info.TieredBillingSnapshot.ExprHash)
				assert.NotEqual(t, "model_price_error", taskErr.Code)
				if testCase.wantExpr == legacyExpr {
					assert.Equal(t, 4*common.QuotaPerUnit, info.TieredBillingSnapshot.EstimatedQuotaBeforeGroup)
				}
			} else {
				assert.Nil(t, info.TieredBillingSnapshot)
				assert.Equal(t, "model_price_error", taskErr.Code)
			}
		})
	}
}

func TestSharedTaskBillingExpressionSelectionAndFrozenSettlement(t *testing.T) {
	const baseExpr = `tier("base", u("seconds") * 2)`
	const alphaExpr = `tier("alpha", u("seconds") * 3)`
	const betaExpr = `tier("beta", u("credits") * 5)`
	const aliasExpr = `tier("alias", u("credits") * 7)`
	for _, tc := range []struct {
		name, plugin, model, mapping, modelExpr, mode, wantExpr string
		variants                                                map[string]string
		wantPriceError, profiled                                bool
	}{
		{name: "executing plugin override", plugin: "billing-beta", model: "declared-model", modelExpr: baseExpr, mode: "tiered_expr", variants: map[string]string{"billing-alpha::declared-model": alphaExpr, "billing-beta::declared-model": betaExpr}, wantExpr: betaExpr},
		{name: "override ignores model mode", plugin: "billing-beta", model: "declared-model", modelExpr: baseExpr, mode: "ratio", variants: map[string]string{"billing-beta::declared-model": betaExpr}, wantExpr: betaExpr},
		{name: "model expression fallback", plugin: "billing-alpha", model: "declared-model", modelExpr: baseExpr, mode: "tiered_expr", wantExpr: baseExpr},
		{name: "alias override precedes mapped override", plugin: "billing-beta", model: "alias-model", mapping: `{"alias-model":"declared-model"}`, modelExpr: baseExpr, mode: "tiered_expr", variants: map[string]string{"billing-beta::declared-model": betaExpr, "billing-beta::alias-model": aliasExpr}, wantExpr: aliasExpr},
		{name: "mapped override precedes model fallback", plugin: "billing-beta", model: "alias-model", mapping: `{"alias-model":"declared-model"}`, modelExpr: baseExpr, mode: "tiered_expr", variants: map[string]string{"billing-beta::declared-model": betaExpr}, wantExpr: betaExpr},
		{name: "unconfigured plugin cannot use another schema", plugin: "billing-beta", model: "declared-model", modelExpr: baseExpr, mode: "tiered_expr", wantPriceError: true},
		{name: "missing usage in skipped branch remains incompatible", plugin: "billing-beta", model: "declared-model", modelExpr: `true ? tier("free", 0) : tier("missing", u("seconds"))`, mode: "tiered_expr", wantPriceError: true},
		{name: "fixed pricing is still rejected", plugin: "billing-beta", model: "declared-model", variants: map[string]string{"billing-beta::declared-model": `tier("fixed", fixed(1))`}, wantPriceError: true},
		{name: "endpoint mapping keeps the declared profile", plugin: "billing-beta", model: "declared-model", mapping: `{"declared-model":"ep-endpoint"}`, modelExpr: baseExpr, mode: "tiered_expr", variants: map[string]string{"billing-beta::declared-model": betaExpr}, wantExpr: betaExpr, profiled: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			saveBillingConfig(t)
			registry := pluginruntime.NewRegistry()
			for _, spec := range []struct{ key, field, unit string }{{"billing-alpha", "seconds", "second"}, {"billing-beta", "credits", "credit"}} {
				source := strings.ReplaceAll(billingFallbackPlugin, "bill-fallback", spec.key)
				schema := `usageSchema:{` + spec.field + `:{type:"number",unit:"` + spec.unit + `"}}`
				if tc.profiled && spec.key == "billing-beta" {
					// The endpoint ID is undeclared, so only the declared model's profile carries this schema.
					schema = `usageSchema:{seconds:{type:"number",unit:"second"}},usageProfiles:[{models:["declared-model"],schema:{` + spec.field + `:{type:"number",unit:"` + spec.unit + `"}}}]`
				}
				source = strings.Replace(source, `fetchMode:"per_task"`, `fetchMode:"per_task",`+schema, 1)
				source += `export function extractUsage(){return {` + spec.field + `:2};}`
				_, err := registry.Register(source, pluginruntime.Options{})
				require.NoError(t, err)
			}
			variants := tc.variants
			if variants == nil {
				variants = map[string]string{}
			}
			rawVariants, err := common.Marshal(variants)
			require.NoError(t, err)
			modes, err := common.Marshal(map[string]string{"declared-model": tc.mode})
			require.NoError(t, err)
			expressions, err := common.Marshal(map[string]string{"declared-model": tc.modelExpr})
			require.NoError(t, err)
			require.NoError(t, config.GlobalConfig.LoadFromDB(map[string]string{
				billing_setting.PluginBillingExprOption: string(rawVariants), "billing_setting.billing_mode": string(modes), "billing_setting.billing_expr": string(expressions),
			}))
			c, info := newTaskSubmitContext(t, tc.model, tc.mapping)
			c.Set("group", "default")
			c.Set("task_plugin_key", tc.plugin)
			info.UserGroup = "default"
			info.UsingGroup = "default"
			info.OriginModelName = tc.model
			plugin, ok := registry.Generation().Get(tc.plugin)
			require.True(t, ok)
			c.Set(pluginruntime.ContextKeyPinnedPlugin, pluginruntime.PinnedPlugin{Generation: registry.Generation(), Plugin: plugin})
			_, taskErr := RelayTaskSubmit(c, info)
			require.NotNil(t, taskErr) // This fixture stops at reservation, before upstream submission.
			if tc.wantPriceError {
				assert.Equal(t, "model_price_error", taskErr.Code)
				assert.Nil(t, info.TieredBillingSnapshot)
				return
			}
			require.NotNil(t, info.TieredBillingSnapshot, "submission error: %+v", taskErr)
			assert.Equal(t, tc.wantExpr, info.TieredBillingSnapshot.ExprString)
			assert.NotEqual(t, "model_price_error", taskErr.Code)
			require.NoError(t, config.GlobalConfig.LoadFromDB(map[string]string{billing_setting.PluginBillingExprOption: `{}`, "billing_setting.billing_expr": `{}`}))
			field := "seconds"
			if tc.plugin == "billing-beta" {
				field = "credits"
			}
			result, usage, err := service.EvaluateTaskCompletionUsage(info.TieredBillingSnapshot, map[string]any{field: float64(4)}, 0)
			require.NoError(t, err)
			assert.Equal(t, float64(4), usage[field])
			assert.Equal(t, float64(2), info.TieredBillingSnapshot.UsageFacts[field])
			assert.Equal(t, 2*info.TieredBillingSnapshot.EstimatedQuotaAfterGroup, result.ActualQuotaAfterGroup)
			assert.Equal(t, tc.wantExpr, info.TieredBillingSnapshot.ExprString)
		})
	}
}

func TestSharedEndpointBillingKeepsOrdinaryAndPluginPricesSeparate(t *testing.T) {
	require.NoError(t, i18n.Init())
	const taskExpr = `tier("images", u("image_count") * 0.05)`
	const ordinaryExpr = `tier("images", fixed(0.04)) * image_count`
	savedPrices := ratio_setting.ModelPrice2JSONString()
	t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(savedPrices)) })
	for _, tc := range []struct {
		name, expression, override          string
		ordinaryQuota, taskQuota, taskFinal int
		wantError                           string
		alias, shared, legacy               bool
	}{
		{name: "task usage price is rejected by ordinary relay", expression: taskExpr, taskQuota: 50000, taskFinal: 75000, wantError: "task usage expression"},
		{name: "enum fallback cannot silently bill zero", expression: `u("output_image_type") == "2k" ? tier("2k", u("image_count") * 0.08) : tier("1k", 0.04)`, taskQuota: 20000, taskFinal: 20000, wantError: "task usage expression"},
		{name: "unselected usage branch is rejected", expression: `true ? tier("flat", 0.04) : tier("images", u("image_count"))`, taskQuota: 20000, taskFinal: 20000, wantError: "task usage expression"},
		{name: "dynamic usage key is rejected", expression: `tier("images", u(u("unit")) * 0.05)`, taskQuota: 50000, taskFinal: 75000, wantError: "task usage expression"},
		{name: "plain task USD price is ambiguous", expression: `tier("flat", 0.04)`, taskQuota: 20000, taskFinal: 20000, wantError: "shares its billing expression"},
		{name: "alias retains task USD price", expression: `tier("flat", 0.04)`, taskQuota: 20000, taskFinal: 20000, wantError: "shares its billing expression", alias: true},
		{name: "per image relay and plugin overrides", expression: ordinaryExpr, override: taskExpr, ordinaryQuota: 40000, taskQuota: 50000, taskFinal: 75000},
		{name: "mapped plugin override", expression: ordinaryExpr, override: taskExpr, ordinaryQuota: 40000, taskQuota: 50000, taskFinal: 75000, alias: true},
		{name: "token relay and plugin overrides", expression: `tier("tokens", p * 2)`, override: taskExpr, ordinaryQuota: 1000, taskQuota: 50000, taskFinal: 75000},
		{name: "ordinary constant has ordinary units with plugin override", expression: `tier("flat", 80000)`, override: taskExpr, ordinaryQuota: 40000, taskQuota: 50000, taskFinal: 75000},
		{name: "another plugin still inherits task USD units", expression: `tier("flat", 0.04)`, override: taskExpr, taskQuota: 50000, taskFinal: 75000, wantError: "shares its billing expression", shared: true},
		{name: "legacy per image pricing stays shared", ordinaryQuota: 40000, taskQuota: 40000, legacy: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			saveBillingConfig(t)
			name, mapping, mappedModel := "declared-model", "", ""
			if tc.alias {
				name, mapping, mappedModel = "alias-model", `{"alias-model":"declared-model"}`, "declared-model"
			}
			mode := billing_setting.BillingModeTieredExpr
			if tc.legacy {
				mode = billing_setting.BillingModeRatio
			}
			variants := map[string]string{}
			if tc.override != "" {
				variants["bill-fallback::declared-model"] = tc.override
			}
			modes, err := common.Marshal(map[string]string{name: mode})
			require.NoError(t, err)
			expressions, err := common.Marshal(map[string]string{name: tc.expression})
			require.NoError(t, err)
			overrides, err := common.Marshal(variants)
			require.NoError(t, err)
			require.NoError(t, config.GlobalConfig.LoadFromDB(map[string]string{
				"billing_setting.billing_mode": string(modes), "billing_setting.billing_expr": string(expressions),
				billing_setting.PluginBillingExprOption: string(overrides), "group_ratio_setting.group_ratio": `{"default":1}`,
			}))
			prices, err := common.Marshal(map[string]float64{name: 0.04})
			require.NoError(t, err)
			require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(string(prices)))
			registry := pluginruntime.NewRegistry()
			source := strings.Replace(billingFallbackPlugin, `fetchMode:"per_task"`, `fetchMode:"per_task",usageSchema:{image_count:{type:"number",unit:"count",description:"Image generation unit price"},output_image_type:{enum:["1k","2k"]},unit:{enum:["image_count"]}}`, 1)
			source += `export function extractUsage(){return {image_count:2,output_image_type:"1k",unit:"image_count"};}`
			plugin, err := registry.Register(source, pluginruntime.Options{})
			require.NoError(t, err)
			candidates := []pluginruntime.ProtocolBinding{{Plugin: plugin}}
			if tc.shared {
				other, err := registry.Register(strings.ReplaceAll(source, "bill-fallback", "other-images"), pluginruntime.Options{})
				require.NoError(t, err)
				candidates = append(candidates, pluginruntime.ProtocolBinding{Plugin: other})
			}
			ordinaryContext, _ := gin.CreateTestContext(httptest.NewRecorder())
			ordinaryContext.Request = httptest.NewRequest(http.MethodPost, "/v1/images/generations", nil)
			ordinaryContext.Request.Header.Set("Accept-Language", "en")
			ordinaryContext.Set(pluginruntime.ContextKeyRelayEndpoint, pluginruntime.PinnedEndpoint{Generation: registry.Generation(), Model: name, MappedModel: mappedModel, Candidates: candidates})
			ordinary := &relaycommon.RelayInfo{
				OriginModelName: name, UserGroup: "default", UsingGroup: "default", RelayFormat: kittypes.RelayFormatOpenAIImage,
				Request: &kitdto.ImageRequest{Model: name, N: common.GetPointer(uint(2))}, BillingRequestInput: &billingexpr.RequestInput{},
			}
			ordinaryPrice, err := helper.ModelPriceHelper(ordinaryContext, ordinary, 1000, &kittypes.TokenCountMeta{})
			if tc.wantError != "" {
				require.ErrorContains(t, err, tc.wantError)
				assert.Nil(t, ordinary.TieredBillingSnapshot)
				assert.Nil(t, ordinary.Billing, "pricing must fail before reservation")
			} else {
				require.NoError(t, err)
				assert.Equal(t, tc.ordinaryQuota, ordinaryPrice.QuotaToPreConsume)
			}

			pluginContext, task := newTaskSubmitContext(t, name, mapping)
			pluginContext.Set("group", "default")
			pluginContext.Set(pluginruntime.ContextKeyPinnedPlugin, pluginruntime.PinnedPlugin{Generation: registry.Generation(), Plugin: plugin})
			task.OriginModelName, task.UserGroup, task.UsingGroup = name, "default", "default"
			_, taskErr := RelayTaskSubmit(pluginContext, task)
			require.NotNil(t, taskErr) // This fixture stops at reservation, before upstream submission.
			assert.NotEqual(t, "model_price_error", taskErr.Code)
			assert.Equal(t, tc.taskQuota, task.PriceData.Quota)
			if tc.legacy {
				assert.Nil(t, task.TieredBillingSnapshot)
				assert.Nil(t, ordinary.TieredBillingSnapshot)
				return
			}
			require.NotNil(t, task.TieredBillingSnapshot)
			assert.True(t, task.TieredBillingSnapshot.TaskUsageBilling)
			// Updating live prices must not change either in-flight meter.
			require.NoError(t, config.GlobalConfig.LoadFromDB(map[string]string{
				"billing_setting.billing_expr": `{}`, billing_setting.PluginBillingExprOption: `{}`,
			}))
			settlement, _, err := service.EvaluateTaskCompletionUsage(task.TieredBillingSnapshot, map[string]any{"image_count": float64(3)}, 0)
			require.NoError(t, err)
			assert.Equal(t, tc.taskFinal, settlement.ActualQuotaAfterGroup)
			if tc.wantError != "" {
				return
			}
			require.NotNil(t, ordinary.TieredBillingSnapshot)
			assert.False(t, ordinary.TieredBillingSnapshot.TaskUsageBilling)
			settlement, err = billingexpr.ComputeTieredQuotaWithRequest(ordinary.TieredBillingSnapshot, billingexpr.TokenParams{P: 1000, Len: 1000}, *ordinary.BillingRequestInput)
			require.NoError(t, err)
			assert.Equal(t, tc.ordinaryQuota, settlement.ActualQuotaAfterGroup)
		})
	}
}

// One plugin serves a model on chat paths and as a task. The model-level price
// prices both only when it is per call or reads usage facts; otherwise tasks
// need the plugin's own price. Chat request quantities (token counts, bare
// image_count) never price a task, for any model.
func TestRelayTaskSubmitPricesModelsAPluginAlsoRelays(t *testing.T) {
	require.NoError(t, i18n.Init())
	const chatRoute = `[{incoming_path:"/v1/chat/completions",upstream_path:"/v1/chat/completions"}]`
	const tokenExpr = `tier("tokens", p * 2 + c * 8)`
	const usageExpr = `tier("seconds", u("seconds") * 0.3)`
	const notConfigured = "Model declared-model has no task price for plugin bill-fallback"
	savedPrices, savedRatios := ratio_setting.ModelPrice2JSONString(), ratio_setting.ModelRatio2JSONString()
	t.Cleanup(func() {
		require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(savedPrices))
		require.NoError(t, ratio_setting.UpdateModelRatioByJSONString(savedRatios))
	})
	for _, tc := range []struct {
		name, relay, price, ratio, expr, override string
		// The chat side is checked when chatQuota or chatErr is set.
		chatQuota         int
		chatErr           string
		taskErr, taskExpr string
		taskQuota         int
	}{
		{name: "per-call price prices chat and tasks", relay: chatRoute, price: "0.04", chatQuota: 20000, taskQuota: 40000},
		{name: "token ratio alone leaves tasks unpriced", relay: chatRoute, ratio: "10", chatQuota: 10000, taskErr: notConfigured},
		{name: "token expression is the chat price", relay: chatRoute, expr: tokenExpr, chatQuota: 1000, taskErr: notConfigured},
		{name: "constant expression is the chat price", relay: chatRoute, expr: `tier("flat", 0.04)`, taskErr: notConfigured},
		{name: "usage expression prices tasks only", relay: chatRoute, expr: usageExpr, chatErr: "task usage expression", taskExpr: usageExpr, taskQuota: 300000},
		{name: "plugin price splits a chat price", relay: chatRoute, expr: tokenExpr, override: usageExpr, chatQuota: 1000, taskExpr: usageExpr, taskQuota: 300000},
		{name: "plugin price splits a token ratio", relay: chatRoute, ratio: "10", override: usageExpr, taskExpr: usageExpr, taskQuota: 300000},
		{name: "plugin price reading token counts is rejected", expr: usageExpr, override: `tier("tokens", p * 2 + u("seconds"))`, taskErr: notConfigured},
		{name: "task model token expression no longer bills zero", expr: tokenExpr, taskErr: notConfigured},
		// image_count is the chat request's image count: a task would read 1.
		{name: "task model image count expression no longer bills one image", expr: `tier("images", image_count * 0.04)`, taskErr: notConfigured},
		{name: "plugin price reading image count is rejected", expr: usageExpr, override: `tier("images", image_count * 0.04 + u("seconds"))`, taskErr: notConfigured},
		{name: "task model token ratio keeps the legacy per-call price", ratio: "10", taskQuota: 5000000},
		{name: "task model constant expression is a task price", expr: `tier("flat", 0.04)`, taskExpr: `tier("flat", 0.04)`, taskQuota: 20000},
		{name: "model list route does not relay the model", relay: `[{incoming_path:"/v1/models",upstream_path:"/v1/models"}]`, ratio: "10", taskQuota: 5000000},
		{name: "route for other models does not relay this one", relay: `[{incoming_path:"/v1/chat/completions",upstream_path:"/v1/chat/completions",models:["other-model"]}]`, expr: `tier("flat", 0.04)`, taskExpr: `tier("flat", 0.04)`, taskQuota: 20000},
	} {
		t.Run(tc.name, func(t *testing.T) {
			saveBillingConfig(t)
			modes, expressions, overrides := map[string]string{}, map[string]string{}, map[string]string{}
			if tc.expr != "" {
				modes["declared-model"], expressions["declared-model"] = billing_setting.BillingModeTieredExpr, tc.expr
			}
			if tc.override != "" {
				overrides["bill-fallback::declared-model"] = tc.override
			}
			options := map[string]string{"group_ratio_setting.group_ratio": `{"default":1}`}
			for key, value := range map[string]map[string]string{"billing_setting.billing_mode": modes, "billing_setting.billing_expr": expressions, billing_setting.PluginBillingExprOption: overrides} {
				encoded, err := common.Marshal(value)
				require.NoError(t, err)
				options[key] = string(encoded)
			}
			require.NoError(t, config.GlobalConfig.LoadFromDB(options))
			prices, ratios := `{}`, `{}`
			if tc.price != "" {
				prices = `{"declared-model":` + tc.price + `}`
			}
			if tc.ratio != "" {
				ratios = `{"declared-model":` + tc.ratio + `}`
			}
			require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(prices))
			require.NoError(t, ratio_setting.UpdateModelRatioByJSONString(ratios))
			meta := `fetchMode:"per_task",usageSchema:{seconds:{type:"number",unit:"second"}}`
			if tc.relay != "" {
				meta += `,relay:` + tc.relay
			}
			source := strings.Replace(billingFallbackPlugin, `fetchMode:"per_task"`, meta, 1) + `export function extractUsage(){return {seconds:2};}`
			registry := pluginruntime.NewRegistry()
			plugin, err := registry.Register(source, pluginruntime.Options{})
			require.NoError(t, err)

			if tc.chatQuota != 0 || tc.chatErr != "" {
				chatContext, _ := gin.CreateTestContext(httptest.NewRecorder())
				chatContext.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
				chatContext.Request.Header.Set("Accept-Language", "en")
				chat := &relaycommon.RelayInfo{
					OriginModelName: "declared-model", UserGroup: "default", UsingGroup: "default", RelayFormat: kittypes.RelayFormatOpenAI,
					Request: &kitdto.GeneralOpenAIRequest{Model: "declared-model"}, BillingRequestInput: &billingexpr.RequestInput{},
				}
				chatPrice, err := helper.ModelPriceHelper(chatContext, chat, 1000, &kittypes.TokenCountMeta{})
				if tc.chatErr != "" {
					require.ErrorContains(t, err, tc.chatErr)
				} else {
					require.NoError(t, err)
					assert.Equal(t, tc.chatQuota, chatPrice.QuotaToPreConsume)
				}
			}

			c, info := newTaskSubmitContext(t, "declared-model", "")
			c.Request.Header.Set("Accept-Language", "en")
			c.Set("group", "default")
			c.Set(pluginruntime.ContextKeyPinnedPlugin, pluginruntime.PinnedPlugin{Generation: registry.Generation(), Plugin: plugin})
			info.OriginModelName, info.UserGroup, info.UsingGroup = "declared-model", "default", "default"
			_, taskErr := RelayTaskSubmit(c, info)
			require.NotNil(t, taskErr) // This fixture stops at reservation, before upstream submission.
			if tc.taskErr != "" {
				assert.Equal(t, "model_price_error", taskErr.Code)
				assert.Equal(t, http.StatusBadRequest, taskErr.StatusCode)
				assert.Equal(t, "The price of model declared-model is not configured", taskErr.Message)
				assert.ErrorContains(t, taskErr.Error, tc.taskErr)
				assert.Nil(t, info.TieredBillingSnapshot)
				return
			}
			assert.NotEqual(t, "model_price_error", taskErr.Code, "submission error: %+v", taskErr)
			assert.Equal(t, tc.taskQuota, info.PriceData.Quota)
			if tc.taskExpr == "" {
				assert.Nil(t, info.TieredBillingSnapshot)
				return
			}
			require.NotNil(t, info.TieredBillingSnapshot)
			assert.Equal(t, tc.taskExpr, info.TieredBillingSnapshot.ExprString)
		})
	}
}

// Issue #7478: task APIs answer 201 Created or 202 Accepted on submission.
// Every 2xx must reach parseSubmitResponse; only other statuses are upstream
// failures that keep the upstream status and body.
func TestRelayTaskSubmitAcceptsAnySuccessfulUpstreamStatus(t *testing.T) {
	service.InitHttpClient()
	const source = `
export const meta = {apiVersion:1,key:"status-echo",name:"Status Echo",version:"1.0.0",author:{name:"Test"},models:["declared-model"],fetchMode:"per_task"};
export function buildSubmitRequest(ctx) { return {url: ctx.baseUrl+"/submit", method:"POST", body:{model: ctx.model}, action:"text_to_video"}; }
export function parseSubmitResponse(ctx, response) { return {taskId: response.body.id, taskData: {status: response.statusCode}}; }
export function buildQueryRequest(ctx) { return {url: ctx.baseUrl+"/query"}; }
export function parseTaskResult() { return {status:"SUCCESS"}; }
`
	for _, tc := range []struct {
		status   int
		wantCode string
	}{
		{status: http.StatusOK},
		{status: http.StatusCreated},
		{status: http.StatusAccepted},
		{status: http.StatusBadRequest, wantCode: "fail_to_fetch_task"},
		{status: http.StatusBadGateway, wantCode: "fail_to_fetch_task"},
	} {
		t.Run(strconv.Itoa(tc.status), func(t *testing.T) {
			saveBillingConfig(t)
			require.NoError(t, config.GlobalConfig.LoadFromDB(map[string]string{
				"billing_setting.billing_mode": `{"declared-model":"tiered_expr"}`,
				"billing_setting.billing_expr": `{"declared-model":"tier(\"flat\", 3)"}`,
			}))
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(`{"id":"job-42","message":"upstream body"}`))
			}))
			defer server.Close()

			c, info := newTaskSubmitContext(t, "declared-model", "")
			common.SetContextKey(c, constant.ContextKeyChannelBaseUrl, server.URL)
			c.Set("group", "default")
			info.UserGroup, info.UsingGroup = "default", "default"
			info.OriginModelName = "declared-model"
			// An existing reservation stands in for the wallet so the fixture reaches the upstream call.
			info.Billing = &imageReservation{limit: 1 << 30}
			pinMappingOrderPlugin(t, c, source)

			result, taskErr := RelayTaskSubmit(c, info)
			if tc.wantCode != "" {
				require.NotNil(t, taskErr)
				assert.Equal(t, tc.wantCode, taskErr.Code)
				assert.Equal(t, tc.status, taskErr.StatusCode)
				assert.Contains(t, taskErr.Message, "upstream body")
				assert.Nil(t, taskErr.Upstream)
				assert.Nil(t, result)
				return
			}
			require.Nil(t, taskErr, "submission error: %+v", taskErr)
			require.NotNil(t, result)
			assert.Equal(t, "job-42", result.UpstreamTaskID)
			assert.JSONEq(t, `{"status":`+strconv.Itoa(tc.status)+`}`, string(result.TaskData))
		})
	}
}

func TestStructuredTaskUpstreamError(t *testing.T) {
	const date = "Sun, 06 Nov 1994 08:49:37 GMT"
	for _, tc := range []struct {
		name   string
		status int
		body   string
		header []string
		code   any
		retry  string
	}{
		{"integer", 400, `{"code": 2101 ,"message":"private"}`, []string{"005"}, int32(2101), "5"},
		{"negative integer", 422, `{"code":-1}`, nil, int32(-1), ""},
		{"zero", 422, `{"error":{"code":0}}`, []string{date}, int32(0), date},
		{"public name", 400, `{"error":{"code":"invalid_value"}}`, []string{"0"}, "invalid_value", "0"},
		{"private name", 400, `{"code":"credential123"}`, []string{"-1"}, nil, ""},
		{"fraction", 400, `{"code":1.00000000000000001}`, []string{"+3"}, nil, ""},
		{"overflow", 422, `{"code":2147483648}`, []string{"4294967296"}, nil, ""},
		{"exact key", 400, `{"Code":7}`, []string{"1", "2"}, nil, ""},
		{"invalid", 400, `{"code":1} trailing`, []string{"secret"}, nil, ""},
		{"object", 400, `{"code":{"secret":"private"}}`, nil, nil, ""},
		{"null", 400, `{"code":null}`, nil, nil, ""},
		{"auth", 401, `{"code":1}`, nil, nil, ""},
		{"forbidden", 403, `{"code":2}`, nil, nil, ""},
		{"server", 503, `{"code":3}`, []string{"5"}, nil, "5"},
		{"oversize", 400, `{"code":7}` + strings.Repeat(" ", pluginruntime.MaxRejectedBodyBytes), []string{"2"}, nil, "2"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := strings.NewReader(tc.body)
			resp := &http.Response{StatusCode: tc.status, Header: http.Header{"Retry-After": tc.header}, Body: io.NopCloser(body)}
			got := structuredTaskUpstreamError(resp)
			assert.Equal(t, &dto.TaskUpstreamError{Status: tc.status, Code: tc.code, RetryAfter: tc.retry}, got)
			assert.LessOrEqual(t, len(tc.body)-body.Len(), pluginruntime.MaxRejectedBodyBytes+1)
		})
	}
	broken := io.MultiReader(strings.NewReader(`{"code":7}`), iotest.ErrReader(io.ErrUnexpectedEOF))
	got := structuredTaskUpstreamError(&http.Response{StatusCode: 400, Body: io.NopCloser(broken)})
	assert.Equal(t, &dto.TaskUpstreamError{Status: 400}, got)
	assert.Equal(t, &dto.TaskUpstreamError{Status: 400}, structuredTaskUpstreamError(&http.Response{StatusCode: 400}))
	assert.Nil(t, structuredTaskUpstreamError(nil))
}

// A retry prices the plugin it lands on from scratch and holds that price
// before the upstream sees the request. Plugin A fails upstream on the first
// attempt; the retry runs on plugin B, pinned the way
// SetupContextForSelectedChannel pins another candidate plugin's channel.
func TestRelayTaskSubmitRetryRepricesAndReservesBeforeUpstream(t *testing.T) {
	service.InitHttpClient()
	const source = `
export const meta = {apiVersion:1,key:"KEY",name:"KEY",version:"1.0.0",author:{name:"Test"},models:["declared-model"],fetchMode:"per_task",usageSchema:{seconds:{type:"number",unit:"second",description:"Video generation unit price"}}};
export function buildSubmitRequest(ctx) { return {url: ctx.baseUrl+"/submit", method:"POST", body:{model: ctx.model}, action:"text_to_video"}; }
export function parseSubmitResponse(ctx, response) { return {taskId: response.body.id}; }
export function buildQueryRequest(ctx) { return {url: ctx.baseUrl+"/query"}; }
export function parseTaskResult() { return {status:"SUCCESS"}; }
export function extractUsage() { return {seconds:2}; }
`
	pricier := map[string]string{"retry-a::declared-model": `tier("a", u("seconds") * 0.05)`, "retry-b::declared-model": `tier("b", u("seconds") * 0.4)`}
	for _, tc := range []struct {
		name, perCallPrice, wantCode string
		expressions                  map[string]string
		wallet, wantQuota            int
		wantSubmitted                []string
	}{
		{name: "per-call plugin drops the previous expression", expressions: map[string]string{"retry-a::declared-model": `tier("a", u("seconds") * 0.02)`}, perCallPrice: `{"declared-model":0.04}`, wallet: 1 << 30, wantQuota: 40000, wantSubmitted: []string{"a", "b"}},
		{name: "pricier plugin is held before submission", expressions: pricier, perCallPrice: `{}`, wallet: 1 << 30, wantQuota: 400000, wantSubmitted: []string{"a", "b"}},
		{name: "unaffordable plugin is never submitted", expressions: pricier, perCallPrice: `{}`, wallet: 100000, wantCode: "insufficient_user_quota", wantSubmitted: []string{"a"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			saveBillingConfig(t)
			savedPrices := ratio_setting.ModelPrice2JSONString()
			t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(savedPrices)) })
			require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(tc.perCallPrice))
			expressions, err := common.Marshal(tc.expressions)
			require.NoError(t, err)
			require.NoError(t, config.GlobalConfig.LoadFromDB(map[string]string{
				billing_setting.PluginBillingExprOption: string(expressions),
				"billing_setting.billing_mode":          `{}`,
				"billing_setting.billing_expr":          `{}`,
				"group_ratio_setting.group_ratio":       `{"default":1}`,
			}))
			registry := pluginruntime.NewRegistry()
			for _, key := range []string{"retry-a", "retry-b"} {
				_, err := registry.Register(strings.ReplaceAll(source, "KEY", key), pluginruntime.Options{})
				require.NoError(t, err)
			}
			// The fake stands in for the session the first attempt created; its
			// limit is the most the wallet can hold.
			billing := &imageReservation{limit: tc.wallet}
			var submitted []string
			var heldAtSubmit []int
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				attempt, _, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/"), "/")
				submitted = append(submitted, attempt)
				heldAtSubmit = append(heldAtSubmit, billing.held)
				w.Header().Set("Content-Type", "application/json")
				if attempt == "a" {
					w.WriteHeader(http.StatusInternalServerError)
				}
				_, _ = w.Write([]byte(`{"id":"job-` + attempt + `"}`))
			}))
			defer server.Close()

			c, info := newTaskSubmitContext(t, "declared-model", "")
			c.Set("group", "default")
			info.UserGroup, info.UsingGroup, info.OriginModelName = "default", "default", "declared-model"
			info.Billing = billing
			var result *TaskSubmitResult
			var taskErr *dto.TaskError
			for _, attempt := range []string{"a", "b"} {
				plugin, ok := registry.Generation().Get("retry-" + attempt)
				require.True(t, ok)
				c.Set(pluginruntime.ContextKeyPinnedPlugin, pluginruntime.PinnedPlugin{Generation: registry.Generation(), Plugin: plugin})
				c.Set("task_plugin_key", plugin.Meta.Key)
				common.SetContextKey(c, constant.ContextKeyChannelBaseUrl, server.URL+"/"+attempt)
				result, taskErr = RelayTaskSubmit(c, info)
				if attempt == "a" {
					require.NotNil(t, taskErr)
					require.Equal(t, http.StatusInternalServerError, taskErr.StatusCode, "the first attempt fails upstream and is retried")
				}
			}

			require.Equal(t, tc.wantSubmitted, submitted)
			if tc.wantCode != "" {
				require.NotNil(t, taskErr)
				assert.Equal(t, tc.wantCode, taskErr.Code)
				assert.Equal(t, http.StatusForbidden, taskErr.StatusCode)
				return
			}
			require.Nil(t, taskErr, "submission error: %+v", taskErr)
			assert.Equal(t, tc.wantQuota, result.Quota)
			assert.Equal(t, tc.wantQuota, heldAtSubmit[1], "plugin B must not see the request before its price is held")
			if tc.perCallPrice != `{}` {
				assert.Nil(t, info.TieredBillingSnapshot, "a per-call plugin must not settle with the previous plugin's expression")
				return
			}
			require.NotNil(t, info.TieredBillingSnapshot)
			assert.Equal(t, tc.expressions["retry-b::declared-model"], info.TieredBillingSnapshot.ExprString)
		})
	}
}

// TestRelayTaskSubmitSynchronousVideoBillsTheAnswersSeconds submits through
// the openai-sync-video plugin, on a Task Plugin channel whose Models setting
// lists the model's price keys, to an upstream that answers with the finished
// video, priced per second by resolution, and settles on the answer's
// duration_seconds, fraction included.
func TestRelayTaskSubmitSynchronousVideoBillsTheAnswersSeconds(t *testing.T) {
	database := setupRelayChannelDB(t)
	service.InitHttpClient()
	source, err := os.ReadFile("../plugins/tasks/openai-sync-video/plugin.js")
	require.NoError(t, err)
	const videoModel = "example-video-model"
	rates := func(r480, r720, r1080 string) string {
		return `u("resolution") == "480P" ? tier("480P", u("seconds") * ` + r480 + `) : u("resolution") == "720P" ? tier("720P", u("seconds") * ` + r720 + `) : tier("1080P", u("seconds") * ` + r1080 + `)`
	}
	for _, tc := range []struct {
		name, expression, resolution, answer string
		wantSeconds                          float64
		wantQuota                            int
		wantCode                             string
	}{
		{
			name: "whole seconds", expression: rates("0.0425", "0.085", "0.17"), resolution: "480P",
			answer:      `{"id":"6a1f3c9e2b7d4e8f0a5c6b1d","status":"completed","videos":[{"url":"https://objects.upstream.example/a.mp4?Expires=1761566400&Signature=cut","duration_seconds":2}],"usage":{},"request_id":"0f1e","billing":{"billed_cost_usd":"0.085000"}}`,
			wantSeconds: 2, wantQuota: 42500, // 2 s x 0.0425 USD = 0.085 USD
		},
		{
			name: "fractional seconds as a string", expression: rates("0.017", "0.0255", "0.119"), resolution: "480P",
			answer:      `{"id":"video_3f9a","status":"completed","videos":[{"url":"https://api.upstream.example/v1/videos/artifacts/opaque","duration_seconds":"2.041666666666666667"}],"usage":{},"request_id":"1a2b","billing":{"billed_cost_usd":"0.034708"}}`,
			wantSeconds: 2.041666666666667, wantQuota: 17354, // 2.0417 s x 0.017 USD = 0.034708 USD
		},
		{name: "resolution without a rate", expression: rates("0.0425", "0.085", "0.17"), resolution: "4K", wantCode: "plugin_request_invalid"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			saveBillingConfig(t)
			expressions, err := common.Marshal(map[string]string{"openai-sync-video::" + videoModel: tc.expression})
			require.NoError(t, err)
			require.NoError(t, config.GlobalConfig.LoadFromDB(map[string]string{
				billing_setting.PluginBillingExprOption: string(expressions),
				"billing_setting.billing_mode":          `{}`,
				"billing_setting.billing_expr":          `{}`,
				"group_ratio_setting.group_ratio":       `{"default":1}`,
			}))
			var submitted []map[string]any
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var body map[string]any
				_ = common.DecodeJson(r.Body, &body)
				body["path"] = r.URL.Path
				submitted = append(submitted, body)
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(tc.answer))
			}))
			defer server.Close()

			channel := &model.Channel{Type: constant.ChannelTypeTaskPlugin, Name: "sync-video", Key: "sk-channel", BaseURL: &server.URL, Status: common.ChannelStatusEnabled, Models: videoModel, Group: "default"}
			channel.SetSetting(kitdto.ChannelSettings{TaskPluginKey: "openai-sync-video"})
			channel.SetOtherSettings(kitdto.ChannelOtherSettings{PluginConfig: []byte(`{"models":{"example-video-model":{"keys":["480P","720P","1080P"]}}}`)})
			require.NoError(t, database.Create(channel).Error)

			c, info := newTaskSubmitContext(t, videoModel, "")
			common.SetContextKey(c, constant.ContextKeyChannelBaseUrl, server.URL)
			common.SetContextKey(c, constant.ContextKeyChannelId, channel.Id)
			common.SetContextKey(c, constant.ContextKeyChannelType, constant.ChannelTypeTaskPlugin)
			common.SetContextKey(c, constant.ContextKeyChannelKey, "sk-channel")
			c.Set("group", "default")
			c.Set("task_request", map[string]any{"model": videoModel, "prompt": "a red kite over the dunes", "resolution": tc.resolution, "duration": 2})
			info.UserGroup, info.UsingGroup, info.OriginModelName = "default", "default", videoModel
			info.Billing = &imageReservation{limit: 1 << 30}
			pinMappingOrderPlugin(t, c, string(source))

			result, taskErr := RelayTaskSubmit(c, info)
			if tc.wantCode != "" {
				require.NotNil(t, taskErr)
				assert.Equal(t, tc.wantCode, taskErr.Code)
				assert.Equal(t, http.StatusBadRequest, taskErr.StatusCode)
				assert.Contains(t, taskErr.Message, "has no price for resolution 4K")
				assert.Empty(t, submitted, "a resolution without a rate never reaches the upstream")
				return
			}
			require.Nil(t, taskErr, "submission error: %+v", taskErr)
			require.Len(t, submitted, 1)
			assert.Equal(t, map[string]any{"path": "/v1/videos/generations", "model": videoModel, "prompt": "a red kite over the dunes", "resolution": "480P", "duration": float64(2)}, submitted[0])
			require.NotNil(t, result.Immediate)
			assert.Equal(t, model.TaskStatusSuccess, result.Immediate.Status)
			assert.InDelta(t, tc.wantSeconds, result.Immediate.UsageFacts["seconds"], 1e-12)
			assert.Equal(t, tc.wantQuota, result.Quota)
			assert.NotContains(t, string(result.TaskData), "upstream.example")
			assert.Contains(t, string(result.PluginState), "upstream.example")
		})
	}
}

// TestRelayTaskSubmitAfterSendIsNotRetriedForNonIdempotentPlugins covers a
// plugin whose submission is billable work as soon as the upstream receives
// it (submitIdempotent: false). Once the request was sent, a failed attempt
// is not retried on another channel, so the same video is not generated, and
// billed upstream, twice. A failure before sending and a 4xx answer stay
// retryable, and a plugin without the declaration keeps today's retries.
func TestRelayTaskSubmitAfterSendIsNotRetriedForNonIdempotentPlugins(t *testing.T) {
	service.InitHttpClient()
	const source = `
export const meta = {apiVersion:1,key:"sync-submit",name:"Sync Submit",version:"1.0.0",author:{name:"Test"},models:["declared-model"],fetchMode:"per_task"DECLARATION};
export function buildSubmitRequest(ctx) { return {url: ctx.baseUrl+"/submit", method:"POST", body:{model: ctx.model}, action:"text_to_video"}; }
export function parseSubmitResponse(ctx, response) { if (response.body && response.body.fail) throw new Error("unreadable answer"); if (response.body && response.body.empty) return {}; return {taskId: "job", immediate: {status: "SUCCESS"}}; }
export function buildQueryRequest(ctx) { return {url: ctx.baseUrl+"/query"}; }
export function parseTaskResult() { return {status:"SUCCESS"}; }
`
	closed := httptest.NewServer(http.NotFoundHandler())
	closed.Close()
	for _, tc := range []struct {
		name        string
		upstream    http.HandlerFunc
		refused     bool
		wantCode    string
		wantMessage string
		wantNoRetry bool
	}{
		{name: "connection dropped after the request was sent", wantCode: "do_request_failed", wantNoRetry: true, upstream: func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.ReadAll(r.Body)
			conn, _, err := w.(http.Hijacker).Hijack()
			if err == nil {
				_ = conn.Close()
			}
		}},
		{name: "connection refused before anything was sent", refused: true, wantCode: "do_request_failed"},
		{name: "body cut off after the headers", wantCode: "read_response_body_failed", wantMessage: "The answer to the request could not be read", wantNoRetry: true, upstream: func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Content-Length", "1000")
			_, _ = w.Write([]byte(`{"id":`))
		}},
		{name: "answer the plugin cannot parse", wantCode: "plugin_submit_response_failed", wantMessage: "The answer to the request could not be read", wantNoRetry: true, upstream: func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"fail":true}`))
		}},
		{name: "answer the plugin finds no task in", wantCode: "plugin_submit_response_invalid", wantMessage: "The answer to the request could not be read", wantNoRetry: true, upstream: func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"empty":true}`))
		}},
		{name: "5xx answer", wantCode: "fail_to_fetch_task", wantNoRetry: true, upstream: func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusServiceUnavailable)
		}},
		{name: "4xx answer refuses the request", wantCode: "fail_to_fetch_task", upstream: func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusTooManyRequests)
		}},
	} {
		for _, declared := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s/declared=%t", tc.name, declared), func(t *testing.T) {
				saveBillingConfig(t)
				require.NoError(t, config.GlobalConfig.LoadFromDB(map[string]string{
					"billing_setting.billing_mode": `{"declared-model":"tiered_expr"}`,
					"billing_setting.billing_expr": `{"declared-model":"tier(\"flat\", 3)"}`,
				}))
				baseURL := closed.URL
				if !tc.refused {
					server := httptest.NewServer(tc.upstream)
					defer server.Close()
					baseURL = server.URL
				}
				declaration := ""
				if declared {
					declaration = ",submitIdempotent:false"
				}
				c, info := newTaskSubmitContext(t, "declared-model", "")
				common.SetContextKey(c, constant.ContextKeyChannelBaseUrl, baseURL)
				c.Set("group", "default")
				info.UserGroup, info.UsingGroup, info.OriginModelName = "default", "default", "declared-model"
				info.Billing = &imageReservation{limit: 1 << 30}
				pinMappingOrderPlugin(t, c, strings.Replace(source, "DECLARATION", declaration, 1))

				result, taskErr := RelayTaskSubmit(c, info)

				require.Nil(t, result)
				require.NotNil(t, taskErr)
				assert.Equal(t, tc.wantCode, taskErr.Code)
				assert.Equal(t, declared && tc.wantNoRetry, taskErr.NoRetry)
				if tc.wantMessage != "" {
					assert.Equal(t, tc.wantMessage, taskErr.Message)
					assert.NotEqual(t, tc.wantMessage, taskErr.Error.Error(), "the cause stays for the logs and the retry")
				}
			})
		}
	}
}

// An upstream that refuses a submission with a server error before doing any
// work, as an OpenAI-compatible upstream answers 500 "Unexpected proxy error."
// and 503 "No route ... Retry the request.", lets a plugin list those
// statuses in submitRetryStatuses: the attempt keeps the usual 5xx retry
// decision although the plugin's submissions are not idempotent. Any other
// server error stays final, and no answer carries the upstream's address.
func TestRelayTaskSubmitRetriesListedServerErrorsOfNonIdempotentPlugins(t *testing.T) {
	service.InitHttpClient()
	const source = `
export const meta = {apiVersion:1,key:"sync-submit",name:"Sync Submit",version:"1.0.0",author:{name:"Test"},models:["declared-model"],fetchMode:"per_task",submitIdempotent:false,submitRetryStatuses:[500,503]};
export function buildSubmitRequest(ctx) { return {url: ctx.baseUrl+"/submit", method:"POST", body:{model: ctx.model}, action:"text_to_video"}; }
export function parseSubmitResponse(ctx, response) { return {taskId: "job", immediate: {status: "SUCCESS"}}; }
export function buildQueryRequest(ctx) { return {url: ctx.baseUrl+"/query"}; }
export function parseTaskResult() { return {status:"SUCCESS"}; }
`
	for _, tc := range []struct {
		status      int
		body        string
		wantNoRetry bool
	}{
		{status: http.StatusInternalServerError, body: `{"error":{"message":"Unexpected proxy error.","type":"api_error","param":null,"code":"server_error"}}`},
		{status: http.StatusServiceUnavailable, body: `{"error":{"type":"api_error","message":"No route for declared-model completed this request. Every route we tried failed or was unavailable; this is not a rate limit or an account limit. Retry the request."}}`},
		{status: http.StatusBadGateway, body: `{"error":{"message":"bad gateway"}}`, wantNoRetry: true},
	} {
		t.Run(strconv.Itoa(tc.status), func(t *testing.T) {
			saveBillingConfig(t)
			require.NoError(t, config.GlobalConfig.LoadFromDB(map[string]string{
				"billing_setting.billing_mode": `{"declared-model":"tiered_expr"}`,
				"billing_setting.billing_expr": `{"declared-model":"tier(\"flat\", 3)"}`,
			}))
			calls := 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls++
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(tc.status)
				_, _ = io.WriteString(w, tc.body)
			}))
			defer server.Close()
			c, info := newTaskSubmitContext(t, "declared-model", "")
			common.SetContextKey(c, constant.ContextKeyChannelBaseUrl, server.URL)
			c.Set("group", "default")
			info.UserGroup, info.UsingGroup, info.OriginModelName = "default", "default", "declared-model"
			info.Billing = &imageReservation{limit: 1 << 30}
			pinMappingOrderPlugin(t, c, source)

			result, taskErr := RelayTaskSubmit(c, info)

			require.Nil(t, result)
			require.NotNil(t, taskErr)
			assert.Equal(t, 1, calls)
			assert.Equal(t, "fail_to_fetch_task", taskErr.Code)
			assert.Equal(t, tc.status, taskErr.StatusCode)
			assert.Equal(t, tc.wantNoRetry, taskErr.NoRetry)
			assert.NotContains(t, taskErr.Message, strings.TrimPrefix(server.URL, "http://"))
		})
	}
}

// A refusal reaches the client as the sentence the upstream wrote, or as one
// that names the status alone. What the gateway decides and logs goes on
// reading the whole answer.
func TestRelayTaskSubmitAnswersARefusalWithASentence(t *testing.T) {
	service.InitHttpClient()
	const source = `
export const meta = {apiVersion:1,key:"sync-submit",name:"Sync Submit",version:"1.0.0",author:{name:"Test"},models:["declared-model"],fetchMode:"per_task",submitIdempotent:false,submitRetryStatuses:[503]};
export function buildSubmitRequest(ctx) { return {url: ctx.baseUrl+"/submit", method:"POST", body:{model: ctx.model}, action:"text_to_video"}; }
export function parseSubmitResponse(ctx, response) { return {taskId: "job", immediate: {status: "SUCCESS"}}; }
export function buildQueryRequest(ctx) { return {url: ctx.baseUrl+"/query"}; }
export function parseTaskResult() { return {status:"SUCCESS"}; }
`
	saveBillingConfig(t)
	require.NoError(t, config.GlobalConfig.LoadFromDB(map[string]string{
		"billing_setting.billing_mode": `{"declared-model":"tiered_expr"}`,
		"billing_setting.billing_expr": `{"declared-model":"tier(\"flat\", 3)"}`,
	}))
	const secret = "internal route 7"
	padding := strings.Repeat("x", 80<<10)
	for _, tc := range []struct {
		name, body string
		want       string // empty for the sentence with the status
	}{
		{name: "empty"},
		{name: "blank", body: " \n"},
		{name: "HTML", body: `<html><body>` + secret + `</body></html>`},
		{name: "array", body: `[{"message":"` + secret + `"}]`},
		{name: "text", body: `"` + secret + `"`},
		{name: "object without the members", body: `{"detail":"` + secret + `"}`},
		{name: "members that are no text", body: `{"error":{"message":{"text":"` + secret + `"}},"message":7}`},
		{name: "members without a text", body: `{"error":{"message":""},"message":" ","detail":"` + secret + `"}`},
		{name: "two objects", body: `{"message":"` + secret + `"} {"message":"second"}`},
		{name: "cut off", body: `{"error":{"message":"` + secret},
		{name: "more than 64 KB of HTML", body: `<html>` + secret + padding + `</html>`},
		{name: "error.message", body: `{"error":{"type":"api_error","message":"No route for x completed this request."},"message":"` + secret + `"}`, want: "No route for x completed this request."},
		{name: "message", body: `{"error":{"code":"` + secret + `"},"message":"The prompt is empty."}`, want: "The prompt is empty."},
		{name: "error", body: `{"error":"The model is overloaded.","message":null}`, want: "The model is overloaded."},
		{name: "more than 64 KB", body: `{"padding":"` + padding + `","error":{"message":"Too large."}}`, want: "Too large."},
		{name: "an upstream address", body: `{"error":{"message":"see UPSTREAM/v1/generations?key=sk-1"}}`, want: "see http://***.***.***.***"},
		{name: "an escaped upstream address", body: `{"error":{"message":"see http:\/\/HOST\/v1\/generations"}}`, want: "see http://***.***.***.***"},
	} {
		for _, status := range []int{http.StatusBadRequest, http.StatusPaymentRequired, http.StatusTooManyRequests, http.StatusServiceUnavailable, http.StatusBadGateway} {
			t.Run(fmt.Sprintf("%s/%d", tc.name, status), func(t *testing.T) {
				body := ""
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(status)
					_, _ = io.WriteString(w, body)
				}))
				defer server.Close()
				host := strings.TrimPrefix(server.URL, "http://")
				body = strings.NewReplacer("UPSTREAM", server.URL, "HOST", host).Replace(tc.body)
				c, info := newTaskSubmitContext(t, "declared-model", "")
				common.SetContextKey(c, constant.ContextKeyChannelBaseUrl, server.URL)
				c.Set("group", "default")
				info.UserGroup, info.UsingGroup, info.OriginModelName = "default", "default", "declared-model"
				info.Billing = &imageReservation{limit: 1 << 30}
				pinMappingOrderPlugin(t, c, source)

				result, taskErr := RelayTaskSubmit(c, info)

				require.Nil(t, result)
				require.NotNil(t, taskErr)
				if tc.want == "" {
					assert.Equal(t, fmt.Sprintf("The upstream refused the request with HTTP status %d", status), taskErr.Message)
				} else {
					assert.True(t, strings.HasPrefix(taskErr.Message, tc.want), taskErr.Message)
				}
				assert.NotContains(t, taskErr.Message, secret)
				assert.NotContains(t, taskErr.Message, host)
				assert.Equal(t, taskErr.Message, common.PublicErrorText(taskErr.Message), "the answer keeps the sentence")
				assert.Equal(t, "fail_to_fetch_task", taskErr.Code)
				assert.Equal(t, status, taskErr.StatusCode)
				assert.Equal(t, status == http.StatusBadGateway, taskErr.NoRetry)
				assert.False(t, taskErr.LocalError)
				assert.Nil(t, taskErr.Data)
				assert.EqualError(t, taskErr.Error, body, "logs, retries and channel decisions read the whole answer")
			})
		}
	}
}

// TestRelayTaskSubmitSyncVideoOfAnAddedModel runs the built-in
// openai-sync-video plugin for a model an administrator added, on Task Plugin
// channels whose Models setting lists its price keys. The upstream's answers
// of 2026-12-09: a 503 is retried on another channel and bills nothing, a
// request without the duration the model requires never reaches the
// upstream, and the finished video is billed on the seconds it reports at the
// 480P rate.
func TestRelayTaskSubmitSyncVideoOfAnAddedModel(t *testing.T) {
	database := setupRelayChannelDB(t)
	service.InitHttpClient()
	saveBillingConfig(t)
	const videoModel = "vendor-video-1"
	const rate480P = 0.017
	require.NoError(t, config.GlobalConfig.LoadFromDB(map[string]string{
		"billing_setting.billing_mode":    `{"vendor-video-1":"tiered_expr"}`,
		"billing_setting.billing_expr":    `{"vendor-video-1":"u(\"resolution\") == \"480P\" ? tier(\"480P\", u(\"seconds\") * 0.017) : tier(\"720P\", u(\"seconds\") * 0.034)"}`,
		"group_ratio_setting.group_ratio": `{"default":1}`,
	}))
	source, err := builtinplugins.Source("openai-sync-video")
	require.NoError(t, err)
	registry := pluginruntime.NewRegistry()
	_, err = registry.RegisterFactory(source, pluginruntime.Options{Key: "openai-sync-video"})
	require.NoError(t, err)
	registry.SetAddedModels(map[string][]string{"openai-sync-video": {videoModel}})
	plugin, found := registry.Generation().GetByModel(videoModel)
	require.True(t, found)

	submit := func(t *testing.T, status int, answer string, request map[string]any) (*TaskSubmitResult, *dto.TaskError, int, map[string]any) {
		t.Helper()
		calls := 0
		var sent map[string]any
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls++
			assert.Equal(t, "/v1/videos/generations", r.URL.Path)
			assert.NoError(t, common.DecodeJson(r.Body, &sent))
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(status)
			_, _ = io.WriteString(w, answer)
		}))
		t.Cleanup(server.Close)
		channel := &model.Channel{Type: constant.ChannelTypeTaskPlugin, Name: "sync-video", Key: "sk-channel", BaseURL: &server.URL, Status: common.ChannelStatusEnabled, Models: videoModel, Group: "default"}
		channel.SetSetting(kitdto.ChannelSettings{TaskPluginKey: "openai-sync-video"})
		channel.SetOtherSettings(kitdto.ChannelOtherSettings{PluginConfig: []byte(`{"models":{"vendor-video-1":{"keys":["480P","720P"],"duration_required":true}}}`)})
		require.NoError(t, database.Create(channel).Error)

		c, info := newTaskSubmitContext(t, videoModel, "")
		common.SetContextKey(c, constant.ContextKeyChannelBaseUrl, server.URL)
		common.SetContextKey(c, constant.ContextKeyChannelId, channel.Id)
		common.SetContextKey(c, constant.ContextKeyChannelType, constant.ChannelTypeTaskPlugin)
		common.SetContextKey(c, constant.ContextKeyChannelKey, "sk-channel")
		c.Set("group", "default")
		c.Set("task_plugin_key", "openai-sync-video")
		raw, err := common.Marshal(request)
		require.NoError(t, err)
		c.Set(pluginruntime.ContextKeyPinnedEndpoint, pluginruntime.PinnedEndpoint{Plugin: plugin, Model: videoModel, Protocol: "openai_video"})
		c.Set(pluginruntime.ContextKeyProtocolRequest, pluginruntime.ProtocolRequestContext{
			RouteRequestContext: pluginruntime.RouteRequestContext{Body: map[string]any{"kind": "json", "value": request}, BodyText: raw},
			Protocol:            "openai_video", Operation: "create", Model: videoModel,
		})
		info.UserGroup, info.UsingGroup, info.OriginModelName = "default", "default", videoModel
		info.Billing = &imageReservation{limit: 1 << 30}
		result, taskErr := RelayTaskSubmit(c, info)
		if taskErr == nil {
			assert.Equal(t, common.QuotaRound(2*rate480P*common.QuotaPerUnit), info.Billing.GetPreConsumedQuota(), "the requested seconds are reserved")
		}
		return result, taskErr, calls, sent
	}
	request := map[string]any{"model": videoModel, "prompt": "a red kite over the dunes", "resolution": "480P", "duration": 2}

	t.Run("a 503 is retried on another channel and bills nothing", func(t *testing.T) {
		result, taskErr, calls, sent := submit(t, http.StatusServiceUnavailable, `{"error":{"type":"api_error","message":"No route for vendor-video-1 completed this request. Every route we tried failed or was unavailable; this is not a rate limit or an account limit. Retry the request."}}`, request)
		require.Nil(t, result)
		require.NotNil(t, taskErr)
		assert.Equal(t, 1, calls)
		assert.Equal(t, map[string]any{"model": videoModel, "prompt": "a red kite over the dunes", "resolution": "480P", "duration": float64(2)}, sent, "the duration reaches the upstream")
		assert.Equal(t, http.StatusServiceUnavailable, taskErr.StatusCode)
		assert.False(t, taskErr.NoRetry, "the controller tries the next channel")
		assert.False(t, taskErr.LocalError)
		assert.NotContains(t, taskErr.Message, "127.0.0.1")
	})

	t.Run("a model that requires a duration is refused before the upstream", func(t *testing.T) {
		result, taskErr, calls, _ := submit(t, http.StatusBadRequest, `{"error":{"message":"An explicit video duration is required."}}`, map[string]any{"model": videoModel, "prompt": "p", "resolution": "480P"})
		require.Nil(t, result)
		require.NotNil(t, taskErr)
		assert.Zero(t, calls)
		assert.Equal(t, http.StatusBadRequest, taskErr.StatusCode)
		assert.Equal(t, "plugin_request_invalid", taskErr.Code)
		assert.Contains(t, taskErr.Message, "duration is required for model vendor-video-1")
	})

	t.Run("the finished video is billed on its reported seconds", func(t *testing.T) {
		result, taskErr, calls, _ := submit(t, http.StatusOK, `{"id":"video_3f9a0c2e5b8d1f4a7c6e9b2d0a3f5c8e1b4d7a0c9e2f5b8d1a4c7e0b3f6a9c2e","status":"completed","videos":[{"url":"https://api.upstream.example/v1/videos/artifacts/opaque-token","duration_seconds":"2.041666666666666667"}],"usage":{},"request_id":"1a2b3c4d-5e6f-4a7b-8c9d-0e1f2a3b4c5d","billing":{"billed_cost_usd":"0.034708"}}`, request)
		require.Nil(t, taskErr)
		require.NotNil(t, result)
		assert.Equal(t, 1, calls)
		assert.Equal(t, model.TaskStatus(model.TaskStatusSuccess), model.TaskStatus(result.Immediate.Status))
		assert.Equal(t, common.QuotaRound(2.041666666666666667*rate480P*common.QuotaPerUnit), result.Quota, "2.0417 seconds at the 480P rate")
		assert.NotContains(t, string(result.TaskData), "upstream.example", "task data carries no upstream link")
		assert.Contains(t, string(result.PluginState), "api.upstream.example", "the link stays in private plugin state")
	})
}

// A task retried onto another channel reserves and settles on the channel that
// executes it: the attempt on the first channel fails upstream and the retry
// completes immediately on the second.
func TestRelayTaskSubmitPricesTheExecutingChannel(t *testing.T) {
	service.InitHttpClient()
	const source = `
export const meta = {apiVersion:1,key:"channel-task",name:"Channel task",version:"1.0.0",author:{name:"Test"},models:["declared-model"],fetchMode:"per_task",usageSchema:{seconds:{type:"number",unit:"second",description:"Video generation unit price"}}};
export function buildSubmitRequest(ctx) { return {url: ctx.baseUrl+"/submit", method:"POST", body:{model: ctx.model}, action:"text_to_video"}; }
export function parseSubmitResponse(ctx, response) { return {taskId: response.body.id, taskData: response.body, immediate:{status:"SUCCESS"}}; }
export function extractUsageOnComplete(ctx, result, body) { return body.usage; }
export function buildQueryRequest(ctx) { return {url: ctx.baseUrl+"/query"}; }
export function parseTaskResult() { return {status:"SUCCESS"}; }
export function extractUsage() { return {seconds:2}; }
`
	const expression = `channel() == 3 ? tier("route_b", u("seconds") * 0.4) : tier("base", u("seconds") * 0.05)`
	for _, tc := range []struct {
		name                  string
		channels              []int
		wantReserve, wantPaid int
		wantTier              string
	}{
		// 2 seconds reserved and 4 seconds completed, at 500000 quota per USD.
		{name: "retry leaves the priced channel", channels: []int{3, 5}, wantReserve: 50000, wantPaid: 100000, wantTier: "base"},
		{name: "retry lands on the priced channel", channels: []int{5, 3}, wantReserve: 400000, wantPaid: 800000, wantTier: "route_b"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			database := setupRelayChannelDB(t)
			for _, id := range tc.channels {
				require.NoError(t, database.Create(&model.Channel{Id: id, Name: "channel-task", Status: common.ChannelStatusEnabled}).Error)
			}
			saveBillingConfig(t)
			require.NoError(t, config.GlobalConfig.LoadFromDB(map[string]string{
				billing_setting.PluginBillingExprOption: `{"channel-task::declared-model":` + strconv.Quote(expression) + `}`,
				"billing_setting.billing_mode":          `{}`,
				"billing_setting.billing_expr":          `{}`,
				"group_ratio_setting.group_ratio":       `{"default":1}`,
			}))
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				if strings.HasPrefix(r.URL.Path, "/first/") {
					w.WriteHeader(http.StatusInternalServerError)
				}
				_, _ = w.Write([]byte(`{"id":"job","usage":{"seconds":4}}`))
			}))
			defer server.Close()

			c, info := newTaskSubmitContext(t, "declared-model", "")
			c.Set("group", "default")
			info.UserGroup, info.UsingGroup, info.OriginModelName = "default", "default", "declared-model"
			info.Billing = &imageReservation{limit: 1 << 30}
			pinMappingOrderPlugin(t, c, source)
			var result *TaskSubmitResult
			var taskErr *dto.TaskError
			for attempt, channelID := range tc.channels {
				path := "/first"
				if attempt > 0 {
					path = "/second"
				}
				common.SetContextKey(c, constant.ContextKeyChannelId, channelID)
				common.SetContextKey(c, constant.ContextKeyChannelBaseUrl, server.URL+path)
				result, taskErr = RelayTaskSubmit(c, info)
			}

			require.Nil(t, taskErr, "submission error: %+v", taskErr)
			assert.Equal(t, tc.wantPaid, result.Quota)
			require.NotNil(t, info.TieredBillingSnapshot)
			assert.Equal(t, tc.wantReserve, info.TieredBillingSnapshot.EstimatedQuotaAfterGroup)
			assert.Equal(t, tc.wantTier, info.TieredBillingSnapshot.EstimatedTier)
		})
	}
}

func TestRelayTaskSubmitRunErrorOfPublicPriceModelNamesNoExpression(t *testing.T) {
	// Two seconds take the route b branch, which multiplies usage by a
	// request field a task does not have.
	const failing = `u("seconds") > 1 ? tier("route_b", u("seconds") * param("x")) : tier("base", u("seconds") * 0.4)`
	const priced = `tier("base", u("seconds") * 0.4)`
	const public = `tier("public", u("seconds") * 0.6)`
	source := strings.Replace(billingFallbackPlugin, `fetchMode:"per_task"`, `fetchMode:"per_task",usageSchema:{seconds:{type:"number",unit:"second"}}`, 1) +
		"export function extractUsage(){return {seconds:2};}\n"
	_, _, engineErr := billingexpr.RunExprWithRequest(failing, billingexpr.TokenParams{}, billingexpr.RequestInput{Usage: map[string]any{"seconds": float64(2)}})
	require.Error(t, engineErr)
	var serverLog bytes.Buffer
	common.LogWriterMu.Lock()
	previousWriter := gin.DefaultErrorWriter
	gin.DefaultErrorWriter = &serverLog
	common.LogWriterMu.Unlock()
	t.Cleanup(func() {
		common.LogWriterMu.Lock()
		gin.DefaultErrorWriter = previousWriter
		common.LogWriterMu.Unlock()
	})

	for _, tc := range []struct {
		name, model, mapping string
		modes, exprs, public map[string]string
		wantMessage          string // empty: the engine's message, unchanged
		wantQuota            int    // set when the expression succeeds
	}{
		{name: "a model with a public expression", model: "declared-model",
			modes: map[string]string{"declared-model": "tiered_expr"}, exprs: map[string]string{"declared-model": failing},
			public: map[string]string{"declared-model": public}, wantMessage: "model declared-model tiered expr run failed"},
		{name: "a model priced by the model it maps to", model: "alias-model", mapping: `{"alias-model":"declared-model"}`,
			modes: map[string]string{"declared-model": "tiered_expr"}, exprs: map[string]string{"declared-model": failing},
			public: map[string]string{"declared-model": public}, wantMessage: "model alias-model tiered expr run failed"},
		{name: "a model without a public expression", model: "declared-model",
			modes: map[string]string{"declared-model": "tiered_expr"}, exprs: map[string]string{"declared-model": failing}},
		{name: "a model with its own price that maps to one with a public expression", model: "alias-model", mapping: `{"alias-model":"declared-model"}`,
			modes: map[string]string{"alias-model": "tiered_expr", "declared-model": "tiered_expr"}, exprs: map[string]string{"alias-model": failing, "declared-model": priced},
			public: map[string]string{"declared-model": public}},
		{name: "a priced task of a model with a public expression", model: "declared-model",
			modes: map[string]string{"declared-model": "tiered_expr"}, exprs: map[string]string{"declared-model": priced},
			public: map[string]string{"declared-model": public}, wantQuota: 400_000},
		{name: "a priced task of a model without one", model: "declared-model",
			modes: map[string]string{"declared-model": "tiered_expr"}, exprs: map[string]string{"declared-model": priced}, wantQuota: 400_000},
	} {
		t.Run(tc.name, func(t *testing.T) {
			saveBillingConfig(t)
			settings := map[string]string{}
			for key, values := range map[string]map[string]string{
				"billing_setting.billing_mode": tc.modes, "billing_setting.billing_expr": tc.exprs, billing_setting.PublicExprOption: tc.public,
			} {
				if values == nil {
					values = map[string]string{}
				}
				encoded, err := common.Marshal(values)
				require.NoError(t, err)
				settings[key] = string(encoded)
			}
			require.NoError(t, config.GlobalConfig.LoadFromDB(settings))
			c, info := newTaskSubmitContext(t, tc.model, tc.mapping)
			c.Set("group", "default")
			info.UserGroup = "default"
			info.UsingGroup = "default"
			info.OriginModelName = tc.model
			pinMappingOrderPlugin(t, c, source)
			serverLog.Reset()

			_, taskErr := RelayTaskSubmit(c, info)
			require.NotNil(t, taskErr) // This fixture stops at reservation, before upstream submission.
			if tc.wantQuota != 0 {
				require.NotNil(t, info.TieredBillingSnapshot, "submission error: %+v", taskErr)
				assert.Equal(t, tc.wantQuota, info.TieredBillingSnapshot.EstimatedQuotaAfterGroup)
				assert.NotEqual(t, "model_price_error", taskErr.Code)
				return
			}
			assert.Equal(t, "model_price_error", taskErr.Code)
			assert.Equal(t, http.StatusBadRequest, taskErr.StatusCode)
			assert.Nil(t, info.TieredBillingSnapshot, "a failed evaluation reserves nothing")
			if tc.wantMessage == "" {
				assert.Equal(t, engineErr.Error(), taskErr.Message, "the client's message is the engine's, byte for byte")
				return
			}
			assert.Equal(t, tc.wantMessage, taskErr.Message)
			assert.Equal(t, tc.wantMessage, taskErr.Error.Error(), "report and retry paths see the same message")
			assert.Contains(t, serverLog.String(), `u("seconds") * param("x")`, "the server log keeps the full message")
		})
	}
}
