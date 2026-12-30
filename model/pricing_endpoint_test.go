package model

import (
	"bytes"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func resetPricingEndpointTestTables(t *testing.T) {
	t.Helper()
	originalMemoryCacheEnabled := common.MemoryCacheEnabled
	common.MemoryCacheEnabled = true
	require.NoError(t, DB.AutoMigrate(&Channel{}, &Ability{}, &Model{}, &Vendor{}))
	for _, table := range []string{"abilities", "channels", "models", "vendors"} {
		require.NoError(t, DB.Exec("DELETE FROM "+table).Error)
	}
	InitChannelCache()
	InvalidatePricingCache()
	t.Cleanup(func() {
		for _, table := range []string{"abilities", "channels", "models", "vendors"} {
			require.NoError(t, DB.Exec("DELETE FROM "+table).Error)
		}
		InitChannelCache()
		InvalidatePricingCache()
		common.MemoryCacheEnabled = originalMemoryCacheEnabled
	})
}

func insertPricingEndpointChannel(t *testing.T, channelID int, channelType int, settings dto.ChannelOtherSettings) {
	t.Helper()
	channel := &Channel{
		Id:     channelID,
		Type:   channelType,
		Key:    fmt.Sprintf("key-%d", channelID),
		Status: common.ChannelStatusEnabled,
		Name:   fmt.Sprintf("channel-%d", channelID),
	}
	if settings.AdvancedCustom != nil {
		channel.SetOtherSettings(settings)
	}
	require.NoError(t, DB.Create(channel).Error)
}

func insertPricingEndpointAbility(t *testing.T, channelID int, modelName string) {
	t.Helper()
	require.NoError(t, DB.Create(&Ability{
		Group:     "default",
		Model:     modelName,
		ChannelId: channelID,
		Enabled:   true,
	}).Error)
}

func pricingEndpointAdvancedCustomConfig(routes ...dto.AdvancedCustomRoute) dto.ChannelOtherSettings {
	return dto.ChannelOtherSettings{
		AdvancedCustom: &dto.AdvancedCustomConfig{
			Routes: routes,
		},
	}
}

func pricingEndpointTypesByModel(t *testing.T) map[string][]constant.EndpointType {
	t.Helper()
	InitChannelCache()
	return pricingEndpointTypesFromPricing(GetPricing())
}

func pricingEndpointTypesFromPricing(pricings []Pricing) map[string][]constant.EndpointType {
	byModel := make(map[string][]constant.EndpointType)
	for _, pricing := range pricings {
		byModel[pricing.ModelName] = pricing.SupportedEndpointTypes
	}
	return byModel
}

func TestPricingAdvancedCustomUsesConfiguredEndpointTypes(t *testing.T) {
	resetPricingEndpointTestTables(t)

	insertPricingEndpointChannel(t, 101, constant.ChannelTypeAdvancedCustom, pricingEndpointAdvancedCustomConfig(
		dto.AdvancedCustomRoute{
			IncomingPath: "/v1/chat/completions",
			UpstreamPath: "/v1/chat/completions",
		},
		dto.AdvancedCustomRoute{
			IncomingPath: "/v1/responses",
			UpstreamPath: "/v1beta/models/{model}:generateContent",
			Converter:    "openai_responses_to_gemini_generate_content",
			Models:       []string{"re:^gemini-"},
		},
	))
	insertPricingEndpointAbility(t, 101, "gemini-2.5-flash")
	insertPricingEndpointAbility(t, 101, "gpt-4o")

	byModel := pricingEndpointTypesByModel(t)

	assert.Equal(t, []constant.EndpointType{
		constant.EndpointTypeOpenAI,
		constant.EndpointTypeOpenAIResponse,
	}, byModel["gemini-2.5-flash"])
	assert.Equal(t, []constant.EndpointType{
		constant.EndpointTypeOpenAI,
	}, byModel["gpt-4o"])
}

func TestPricingModelMetadataEndpointsMergeWithAdvancedCustomInference(t *testing.T) {
	resetPricingEndpointTestTables(t)

	insertPricingEndpointChannel(t, 103, constant.ChannelTypeAdvancedCustom, pricingEndpointAdvancedCustomConfig(
		dto.AdvancedCustomRoute{
			IncomingPath: "/v1/responses",
			UpstreamPath: "/v1beta/models/{model}:generateContent",
			Converter:    "openai_responses_to_gemini_generate_content",
			Models:       []string{"re:^gemini-"},
		},
	))
	insertPricingEndpointAbility(t, 103, "gemini-2.5-flash")
	require.NoError(t, DB.Create(&Model{
		ModelName: "gemini-2.5-flash",
		Endpoints: `{
			"openai": "/v1/chat/completions"
		}`,
		Status:   1,
		NameRule: NameRuleExact,
	}).Error)

	byModel := pricingEndpointTypesByModel(t)

	assert.Equal(t, []constant.EndpointType{
		constant.EndpointTypeOpenAIResponse,
		constant.EndpointTypeOpenAI,
	}, byModel["gemini-2.5-flash"])
}

func TestPricingModelMetadataEndpointsCanProvideEndpointWithoutChannelInference(t *testing.T) {
	resetPricingEndpointTestTables(t)

	insertPricingEndpointChannel(t, 104, constant.ChannelTypeAdvancedCustom, pricingEndpointAdvancedCustomConfig(
		dto.AdvancedCustomRoute{
			IncomingPath: "/v1/responses",
			UpstreamPath: "/v1beta/models/{model}:generateContent",
			Converter:    "openai_responses_to_gemini_generate_content",
			Models:       []string{"re:^gemini-"},
		},
	))
	insertPricingEndpointAbility(t, 104, "metadata-only-model")
	require.NoError(t, DB.Create(&Model{
		ModelName: "metadata-only-model",
		Endpoints: `{
			"openai": "/v1/chat/completions"
		}`,
		Status:   1,
		NameRule: NameRuleExact,
	}).Error)

	byModel := pricingEndpointTypesByModel(t)

	assert.Equal(t, []constant.EndpointType{constant.EndpointTypeOpenAI}, byModel["metadata-only-model"])
}

func TestPricingAdvancedCustomMissingConfigFallsBackToChannelType(t *testing.T) {
	resetPricingEndpointTestTables(t)

	insertPricingEndpointChannel(t, 102, constant.ChannelTypeAdvancedCustom, dto.ChannelOtherSettings{})
	insertPricingEndpointAbility(t, 102, "gpt-4o")

	byModel := pricingEndpointTypesByModel(t)

	assert.Equal(t, []constant.EndpointType{constant.EndpointTypeOpenAI}, byModel["gpt-4o"])
}

func TestPricingNativeChannelEndpointTypesUnchanged(t *testing.T) {
	resetPricingEndpointTestTables(t)

	insertPricingEndpointChannel(t, 201, constant.ChannelTypeOpenAI, dto.ChannelOtherSettings{})
	insertPricingEndpointChannel(t, 202, constant.ChannelTypeGemini, dto.ChannelOtherSettings{})
	insertPricingEndpointChannel(t, 203, constant.ChannelTypeAnthropic, dto.ChannelOtherSettings{})
	insertPricingEndpointAbility(t, 201, "gpt-4o")
	insertPricingEndpointAbility(t, 202, "gemini-2.5-flash")
	insertPricingEndpointAbility(t, 203, "claude-3-5-sonnet")

	byModel := pricingEndpointTypesByModel(t)

	assert.Equal(t, []constant.EndpointType{constant.EndpointTypeOpenAI}, byModel["gpt-4o"])
	assert.Equal(t, []constant.EndpointType{constant.EndpointTypeGemini, constant.EndpointTypeOpenAI}, byModel["gemini-2.5-flash"])
	assert.Equal(t, []constant.EndpointType{constant.EndpointTypeAnthropic, constant.EndpointTypeOpenAI}, byModel["claude-3-5-sonnet"])
}

func TestInitChannelCacheInvalidatesPricingCache(t *testing.T) {
	resetPricingEndpointTestTables(t)

	insertPricingEndpointChannel(t, 301, constant.ChannelTypeAdvancedCustom, pricingEndpointAdvancedCustomConfig(
		dto.AdvancedCustomRoute{
			IncomingPath: "/v1/chat/completions",
			UpstreamPath: "/v1/chat/completions",
		},
	))
	insertPricingEndpointAbility(t, 301, "gemini-3.5-flash")
	InitChannelCache()

	initial := pricingEndpointTypesByModel(t)
	require.Equal(t, []constant.EndpointType{constant.EndpointTypeOpenAI}, initial["gemini-3.5-flash"])

	var channel Channel
	require.NoError(t, DB.First(&channel, "id = ?", 301).Error)
	channel.SetOtherSettings(pricingEndpointAdvancedCustomConfig(
		dto.AdvancedCustomRoute{
			IncomingPath: "/v1/chat/completions",
			UpstreamPath: "/v1/chat/completions",
		},
		dto.AdvancedCustomRoute{
			IncomingPath: "/v1/responses",
			UpstreamPath: "/v1beta/models/{model}:generateContent",
			Converter:    "openai_responses_to_gemini_generate_content",
			Models:       []string{"re:^gemini-"},
		},
	))
	require.NoError(t, DB.Model(&Channel{}).Where("id = ?", 301).Update("settings", channel.OtherSettings).Error)
	InitChannelCache()

	updated := pricingEndpointTypesByModel(t)
	assert.Equal(t, []constant.EndpointType{
		constant.EndpointTypeOpenAI,
		constant.EndpointTypeOpenAIResponse,
	}, updated["gemini-3.5-flash"])
}

func TestInitChannelCacheInvalidatesStartupPricingBuiltBeforeChannelCache(t *testing.T) {
	resetPricingEndpointTestTables(t)

	insertPricingEndpointChannel(t, 302, constant.ChannelTypeAdvancedCustom, pricingEndpointAdvancedCustomConfig(
		dto.AdvancedCustomRoute{
			IncomingPath: "/v1/chat/completions",
			UpstreamPath: "/v1/chat/completions",
		},
		dto.AdvancedCustomRoute{
			IncomingPath: "/v1/responses",
			UpstreamPath: "/v1beta/models/{model}:generateContent",
			Converter:    "openai_responses_to_gemini_generate_content",
			Models:       []string{"re:^gemini-"},
		},
	))
	insertPricingEndpointAbility(t, 302, "gemini-3.5-flash")

	staleByModel := pricingEndpointTypesFromPricing(GetPricing())
	require.Equal(t, []constant.EndpointType{constant.EndpointTypeOpenAI}, staleByModel["gemini-3.5-flash"])

	InitChannelCache()

	rebuiltByModel := pricingEndpointTypesFromPricing(GetPricing())
	assert.Equal(t, []constant.EndpointType{
		constant.EndpointTypeOpenAI,
		constant.EndpointTypeOpenAIResponse,
	}, rebuiltByModel["gemini-3.5-flash"])
}

func TestCacheUpdateChannelSyncsAdvancedCustomConfig(t *testing.T) {
	resetPricingEndpointTestTables(t)

	channel := &Channel{
		Id:     401,
		Type:   constant.ChannelTypeAdvancedCustom,
		Key:    "key-401",
		Status: common.ChannelStatusEnabled,
		Name:   "channel-401",
	}
	channel.SetOtherSettings(pricingEndpointAdvancedCustomConfig(dto.AdvancedCustomRoute{
		IncomingPath: "/v1/responses",
		UpstreamPath: "/v1beta/models/{model}:generateContent",
		Converter:    "openai_responses_to_gemini_generate_content",
	}))
	CacheUpdateChannel(channel)

	require.NotNil(t, channel2advancedCustomConfig[401])
	assert.Equal(t, []constant.EndpointType{constant.EndpointTypeOpenAIResponse}, channel2advancedCustomConfig[401].SupportedEndpointTypesForModel("gemini-3.5-flash"))

	channel.SetOtherSettings(pricingEndpointAdvancedCustomConfig(dto.AdvancedCustomRoute{
		IncomingPath: "/v1/chat/completions",
		UpstreamPath: "/v1/chat/completions",
	}))
	CacheUpdateChannel(channel)

	require.NotNil(t, channel2advancedCustomConfig[401])
	assert.Equal(t, []constant.EndpointType{constant.EndpointTypeOpenAI}, channel2advancedCustomConfig[401].SupportedEndpointTypesForModel("gemini-3.5-flash"))

	channel.Type = constant.ChannelTypeOpenAI
	CacheUpdateChannel(channel)

	assert.Nil(t, channel2advancedCustomConfig[401])
}

// videoPluginSource serves its models on the video and the Responses protocol
// and shot-1 on the image protocol; nativePluginSource claims no protocol.
const videoPluginSource = `
export const meta = {apiVersion: 1, key: "%KEY%", name: "Video", version: "1.0.0", author: {name: "Test"},
  models: ["reel-1", "reel-2", "shot-1"], fetchMode: "per_task",
  protocols: [{name: "openai_responses", supports: ["sync"]}, {name: "openai_video", models: ["reel-1", "reel-2"]}, {name: "openai_image", models: ["shot-1"]}]};
export const protocols = {
  openai_responses: {decodeRequest: (ctx) => ({kind: "submit", model: ctx.model, requestBody: {}}), renderFinal: () => ({})},
  openai_video: {decodeRequest: (ctx) => ({kind: "submit", model: ctx.model, requestBody: {}}), render: () => ({})},
  openai_image: {decodeRequest: (ctx) => ({kind: "submit", model: ctx.model, requestBody: {}}), render: () => ({data: []})},
};
export function listArtifacts() { return []; }
export function buildContentRequest(ctx) { return {url: ctx.baseUrl + "/content"}; }
export function buildSubmitRequest(ctx) { return {url: ctx.baseUrl + "/submit"}; }
export function parseSubmitResponse() { return {taskId: "id"}; }
export function buildQueryRequest(ctx) { return {url: ctx.baseUrl + "/query"}; }
export function parseTaskResult() { return {status: "SUCCESS"}; }
`

const nativePluginSource = `
export const meta = {apiVersion: 1, key: "%KEY%", name: "Native", version: "1.0.0", author: {name: "Test"},
  models: ["native-1", "reel-2"], fetchMode: "per_task",
  routes: [{method: "POST", path: "/%KEY%/jobs", type: "submit", decode: "decode", render: "render"}]};
export const native = {decode: () => ({kind: "submit", model: "native-1", requestBody: {}}), render: () => ({})};
export function buildSubmitRequest(ctx) { return {url: ctx.baseUrl + "/submit"}; }
export function parseSubmitResponse() { return {taskId: "id"}; }
export function buildQueryRequest(ctx) { return {url: ctx.baseUrl + "/query"}; }
export function parseTaskResult() { return {status: "SUCCESS"}; }
`

func insertPricingPluginChannel(t *testing.T, channelID int, pluginKey, modelMapping string, models ...string) {
	t.Helper()
	setting := fmt.Sprintf(`{"task_plugin_key":%q}`, pluginKey)
	require.NoError(t, DB.Create(&Channel{
		Id: channelID, Type: constant.ChannelTypeTaskPlugin, Key: "k", Status: common.ChannelStatusEnabled,
		Name: pluginKey, Setting: &setting, Models: strings.Join(models, ","), ModelMapping: &modelMapping,
	}).Error)
	for _, modelName := range models {
		insertPricingEndpointAbility(t, channelID, modelName)
	}
}

func TestPricingListsWhatATaskPluginServes(t *testing.T) {
	resetPricingEndpointTestTables(t)
	registerModelTestPlugin(t, videoPluginSource, "endpoint-video")
	registerModelTestPlugin(t, nativePluginSource, "endpoint-native")
	insertPricingPluginChannel(t, 501, "endpoint-video", `{"reel-latest":"reel-1"}`, "reel-1", "reel-2", "reel-latest", "shot-1", "chat-1")
	insertPricingPluginChannel(t, 502, "endpoint-native", "", "native-1")
	rebuildTaskAliasView()
	t.Cleanup(rebuildTaskAliasView)

	for _, memoryCache := range []bool{true, false} {
		common.MemoryCacheEnabled = memoryCache
		InvalidatePricingCache()
		byModel := pricingEndpointTypesByModel(t)

		video := []constant.EndpointType{constant.EndpointTypeOpenAIVideo, constant.EndpointTypeOpenAIResponse}
		assert.Equal(t, video, byModel["reel-1"], "memory cache %v", memoryCache)
		assert.Equal(t, video, byModel["reel-latest"], "memory cache %v: an alias is served as the model it stands for", memoryCache)
		assert.Equal(t, []constant.EndpointType{constant.EndpointTypeImageGeneration, constant.EndpointTypeOpenAIResponse}, byModel["shot-1"], "memory cache %v", memoryCache)
		assert.Empty(t, byModel["native-1"], "memory cache %v: a plugin that claims no protocol accepts none of the listed requests", memoryCache)
		assert.Empty(t, byModel["chat-1"], "memory cache %v: a model the plugin does not know", memoryCache)
		assert.Equal(t, video, GetModelSupportEndpointTypes("reel-1"), "memory cache %v", memoryCache)
		assert.Equal(t, common.EndpointInfo{Path: "/v1/videos", Method: "POST"}, GetSupportedEndpointMap()["openai-video"], "memory cache %v", memoryCache)
		assert.NotContains(t, GetSupportedEndpointMap(), "openai", "memory cache %v", memoryCache)
	}
}

func TestPricingKeepsTheEndpointsOfEveryChannel(t *testing.T) {
	resetPricingEndpointTestTables(t)
	registerModelTestPlugin(t, videoPluginSource, "endpoint-video")
	registerModelTestPlugin(t, nativePluginSource, "endpoint-native")
	insertPricingEndpointChannel(t, 510, constant.ChannelTypeOpenAI, dto.ChannelOtherSettings{})
	insertPricingEndpointAbility(t, 510, "reel-1")
	insertPricingEndpointAbility(t, 510, "reel-3")
	insertPricingPluginChannel(t, 511, "endpoint-native", "", "reel-2")
	insertPricingPluginChannel(t, 512, "endpoint-video", "", "reel-1", "reel-2")

	byModel := pricingEndpointTypesByModel(t)

	assert.Equal(t, []constant.EndpointType{
		constant.EndpointTypeOpenAIVideo, constant.EndpointTypeOpenAI, constant.EndpointTypeOpenAIResponse,
	}, byModel["reel-1"], "the video request comes first whichever channel is read first")
	assert.Equal(t, []constant.EndpointType{constant.EndpointTypeOpenAIVideo, constant.EndpointTypeOpenAIResponse}, byModel["reel-2"],
		"each channel gives what its own plugin serves")
	assert.Equal(t, []constant.EndpointType{constant.EndpointTypeOpenAI}, byModel["reel-3"], "an ordinary channel is listed as before")
}

func insertPricingModelRow(t *testing.T, name string, rule int, endpoints string) {
	t.Helper()
	require.NoError(t, DB.Create(&Model{ModelName: name, NameRule: rule, Status: 1, Endpoints: endpoints}).Error)
}

func TestPricingModelRowTakesOffAnInferredEndpointType(t *testing.T) {
	resetPricingEndpointTestTables(t)
	insertPricingEndpointChannel(t, 601, constant.ChannelTypeOpenAI, dto.ChannelOtherSettings{})
	insertPricingEndpointChannel(t, 602, constant.ChannelTypeGemini, dto.ChannelOtherSettings{})
	for _, name := range []string{"vector-1", "picture-1", "alone-1", "foreign-1", "plain-1", "family-a", "family-b", "ordered-1"} {
		insertPricingEndpointAbility(t, 601, name)
	}
	insertPricingEndpointAbility(t, 602, "both-1")
	insertPricingEndpointAbility(t, 602, "half-1")
	insertPricingModelRow(t, "alone-1", NameRuleExact, `{"openai":null}`)
	insertPricingModelRow(t, "both-1", NameRuleExact, `{"gemini":null,"openai":null}`)
	insertPricingModelRow(t, "foreign-1", NameRuleExact, `{"anthropic":null}`)
	insertPricingModelRow(t, "vector-1", NameRuleExact, `{"openai":null,"embeddings":{"path":"/v1/embeddings","method":"POST"}}`)
	insertPricingModelRow(t, "picture-1", NameRuleExact, `{"image-generation":"/v1/images/generations","openai":null}`)
	insertPricingModelRow(t, "half-1", NameRuleExact, `{"openai":null}`)
	insertPricingModelRow(t, "family-", NameRulePrefix, `{"openai":null,"embeddings":"/v1/embeddings"}`)
	insertPricingModelRow(t, "ordered-1", NameRuleExact, `{"openai":null,"openai-video":"/v1/videos","openai-response":"/v1/responses","jina-rerank":"/v1/rerank","embeddings":"/v1/embeddings","anthropic":"/v1/messages"}`)

	byModel := pricingEndpointTypesByModel(t)

	assert.Equal(t, []constant.EndpointType{constant.EndpointTypeOpenAI}, byModel["alone-1"], "a list the row would leave empty stays as inferred")
	assert.Equal(t, []constant.EndpointType{constant.EndpointTypeGemini, constant.EndpointTypeOpenAI}, byModel["both-1"], "a list the row would leave empty stays as inferred")
	assert.Equal(t, []constant.EndpointType{constant.EndpointTypeOpenAI}, byModel["foreign-1"], "a type the model does not have")
	assert.Equal(t, []constant.EndpointType{constant.EndpointTypeOpenAI}, byModel["plain-1"], "another model keeps the type")
	assert.Equal(t, []constant.EndpointType{constant.EndpointTypeEmbeddings}, byModel["vector-1"])
	assert.Equal(t, []constant.EndpointType{constant.EndpointTypeImageGeneration}, byModel["picture-1"])
	assert.Equal(t, []constant.EndpointType{constant.EndpointTypeGemini}, byModel["half-1"])
	assert.Equal(t, []constant.EndpointType{constant.EndpointTypeEmbeddings}, byModel["family-a"])
	assert.Equal(t, []constant.EndpointType{constant.EndpointTypeEmbeddings}, byModel["family-b"])
	assert.Equal(t, []constant.EndpointType{
		constant.EndpointTypeOpenAIVideo, constant.EndpointTypeOpenAIResponse, constant.EndpointTypeJinaRerank,
		constant.EndpointTypeEmbeddings, constant.EndpointTypeAnthropic,
	}, byModel["ordered-1"], "the row's own types follow in the order it writes them")
	assert.Equal(t, common.EndpointInfo{Path: "/v1/chat/completions", Method: "POST"}, GetSupportedEndpointMap()["openai"])
}

func TestPricingModelRowPutsATypeWithAnExampleFirst(t *testing.T) {
	resetPricingEndpointTestTables(t)
	insertPricingEndpointChannel(t, 605, constant.ChannelTypeGemini, dto.ChannelOtherSettings{})
	cases := []struct {
		name, endpoints string
		want            []constant.EndpointType
	}{
		{"without-example", `{"image-generation":{"path":"/v1/images/generations","method":"POST"},"openai":null}`,
			[]constant.EndpointType{constant.EndpointTypeGemini, constant.EndpointTypeImageGeneration}},
		{"with-nothing-to-show", `{"image-generation":{"path":"/v1/images/generations","example":{"options":{"a":1}}},"embeddings":{"path":"/v1/embeddings","example":{}}}`,
			[]constant.EndpointType{constant.EndpointTypeGemini, constant.EndpointTypeOpenAI, constant.EndpointTypeImageGeneration, constant.EndpointTypeEmbeddings}},
		{"with-example", `{"image-generation":{"path":"/v1/images/generations","method":"POST","example":{"size":"1K"}},"openai":null}`,
			[]constant.EndpointType{constant.EndpointTypeImageGeneration, constant.EndpointTypeGemini}},
		{"with-two-examples", `{"jina-rerank":"/v1/rerank","image-generation":{"path":"/v1/images/generations","example":{"n":1}},"embeddings":{"path":"/v1/embeddings","example":{"dimensions":256}}}`,
			[]constant.EndpointType{constant.EndpointTypeImageGeneration, constant.EndpointTypeEmbeddings, constant.EndpointTypeGemini, constant.EndpointTypeOpenAI, constant.EndpointTypeJinaRerank}},
		{"with-inferred-type", `{"openai":{"path":"/v1/chat/completions","example":{"temperature":0}}}`,
			[]constant.EndpointType{constant.EndpointTypeOpenAI, constant.EndpointTypeGemini}},
	}
	for _, tc := range cases {
		insertPricingEndpointAbility(t, 605, tc.name)
		insertPricingModelRow(t, tc.name, NameRuleExact, tc.endpoints)
	}

	byModel := pricingEndpointTypesByModel(t)

	for _, tc := range cases {
		assert.Equal(t, tc.want, byModel[tc.name], tc.name)
		assert.Equal(t, tc.want, GetModelSupportEndpointTypes(tc.name), tc.name)
	}
}

func TestPricingModelRowCarriesAnEndpointExample(t *testing.T) {
	resetPricingEndpointTestTables(t)
	insertPricingEndpointChannel(t, 610, constant.ChannelTypeOpenAI, dto.ChannelOtherSettings{})
	video := func(example string) string {
		return `{"openai":null,"openai-video":{"path":"/v1/videos","method":"POST","example":` + example + `}}`
	}
	cases := []struct{ name, endpoints, want string }{
		{"video-ordered", video(`{"seconds":"8","resolution":"720P","n":1,"scale":0.10,"seed":12345678901234567890,"audio":false}`),
			`{"openai-video":{"seconds":"8","resolution":"720P","n":1,"scale":0.10,"seed":12345678901234567890,"audio":false}}`},
		{"video-text", video(`{"note":"it's \"8\" <b> ✓\n"}`), `{"openai-video":{"note":"it's \"8\" <b> ✓\n"}}`},
		{"video-nested", video(`{"seconds":"8","metadata":{"a":1},"tags":["x"],"none":null,"audio":true}`), `{"openai-video":{"seconds":"8","audio":true}}`},
		{"video-nine", video(`{"a":1,"b":2,"c":3,"d":4,"e":5,"f":6,"g":7,"h":8,"i":9}`), `{"openai-video":{"a":1,"b":2,"c":3,"d":4,"e":5,"f":6,"g":7,"h":8}}`},
		{"video-repeated", video(`{"seconds":"8","audio":true,"seconds":"4"}`), `{"openai-video":{"seconds":"4","audio":true}}`},
		{"video-list", video(`["seconds","8"]`), ""},
		{"video-word", video(`"seconds"`), ""},
		{"video-empty", video(`{}`), ""},
		{"video-only-nested", video(`{"metadata":{"a":1}}`), ""},
		{"video-none", `{"openai-video":{"path":"/v1/videos","method":"POST"}}`, ""},
		{"video-path", `{"openai-video":"/v1/videos"}`, ""},
		{"two-types", `{"openai":{"path":"/v1/chat/completions","example":{"temperature":0}},"openai-video":{"path":"/v1/videos","example":{"seconds":"4"}}}`,
			`{"openai":{"temperature":0},"openai-video":{"seconds":"4"}}`},
	}
	for _, tc := range cases {
		insertPricingEndpointAbility(t, 610, tc.name)
		insertPricingModelRow(t, tc.name, NameRuleExact, tc.endpoints)
	}
	var logs bytes.Buffer
	common.LogWriterMu.Lock()
	previousWriter := gin.DefaultWriter
	gin.DefaultWriter = &logs
	common.LogWriterMu.Unlock()
	t.Cleanup(func() {
		common.LogWriterMu.Lock()
		gin.DefaultWriter = previousWriter
		common.LogWriterMu.Unlock()
	})

	// Marshal compacts and escapes; reading both sides back would lose the
	// order of an example's members, which the page's sample keeps.
	canonical := func(value string) string {
		encoded, err := common.Marshal(common.RawMessage(value))
		require.NoError(t, err)
		return string(encoded)
	}
	examplesIn := func(row any) string {
		encoded, err := common.Marshal(row)
		require.NoError(t, err)
		return gjson.GetBytes(encoded, "endpoint_examples").Raw
	}
	for range 2 {
		InvalidatePricingCache()
		administrator, visitor := make(map[string]string), make(map[string]string)
		for _, row := range GetPricing() {
			administrator[row.ModelName] = examplesIn(row)
		}
		for _, row := range GroupPricingFor(GetPublicPricing(), map[string]float64{"default": 1}, nil, "", time.Unix(0, 0)) {
			visitor[row.ModelName] = examplesIn(row)
		}
		for _, tc := range cases {
			want := tc.want
			if want != "" {
				want = canonical(want)
			}
			assert.Equal(t, want, administrator[tc.name], tc.name)
			assert.Equal(t, want, visitor[tc.name], tc.name)
		}
	}
	for _, tc := range cases {
		expected := 0
		if slices.Contains([]string{"video-nested", "video-nine", "video-list", "video-word", "video-only-nested"}, tc.name) {
			expected = 1
		}
		assert.Equal(t, expected, strings.Count(logs.String(), `"`+tc.name+`"`), "%s: what is left out is logged once", tc.name)
	}
}

// A stored value with neither null nor example gives the bytes it gave before
// both had a meaning; the texts below were read from that code.
func TestPricingRowOfAnEarlierStoredValueIsUnchanged(t *testing.T) {
	resetPricingEndpointTestTables(t)
	insertPricingEndpointChannel(t, 620, constant.ChannelTypeOpenAI, dto.ChannelOtherSettings{})
	cases := map[string]struct{ endpoints, types string }{
		"stored-path":    {`{"jina-rerank":"/v1/rerank"}`, `["openai","jina-rerank"]`},
		"stored-object":  {`{"embeddings":{"path":"/v2/embed","method":"put","note":"x"}}`, `["openai","embeddings"]`},
		"stored-array":   {`["embeddings"]`, `["openai"]`},
		"stored-invalid": {`{"embeddings":`, `["openai"]`},
		"stored-scalar":  {`{"embeddings":true,"openai":"/v1/chat/completions"}`, `["openai"]`},
		"stored-empty":   {``, `["openai"]`},
	}
	for name, tc := range cases {
		insertPricingEndpointAbility(t, 620, name)
		insertPricingModelRow(t, name, NameRuleExact, tc.endpoints)
	}
	InitChannelCache()

	rows := GetPricing()
	require.Len(t, rows, len(cases))
	for _, row := range rows {
		types := cases[row.ModelName].types
		row.PricingVersion = "" // only the first row, in a random order, has one
		encoded, err := common.Marshal(row)
		require.NoError(t, err)
		assert.Equal(t, `{"model_name":"`+row.ModelName+`","quota_type":0,"model_ratio":37.5,"model_price":0,"owner_by":"","completion_ratio":1,"enable_groups":["default"],"supported_endpoint_types":`+types+`}`, string(encoded))
		visitor, err := common.Marshal(GroupPricingFor([]Pricing{row}, map[string]float64{"default": 1}, nil, "", time.Unix(0, 0))[0])
		require.NoError(t, err)
		assert.Equal(t, `{"model_name":"`+row.ModelName+`","quota_type":0,"owner_by":"","enable_groups":["default"],"supported_endpoint_types":`+types+`,"headline_group":"default","group_prices":{"default":{"input":75,"output":75}}}`, string(visitor))
	}
	endpoints, err := common.Marshal(GetSupportedEndpointMap())
	require.NoError(t, err)
	assert.Equal(t, `{"embeddings":{"path":"/v2/embed","method":"PUT"},"jina-rerank":{"path":"/v1/rerank","method":"POST"},"openai":{"path":"/v1/chat/completions","method":"POST"}}`, string(endpoints))
}

func TestDeclaredEndpointNamesLeaveOutARemovedType(t *testing.T) {
	names, err := declaredEndpointNames(`{"image-generation":null,"embeddings":"/v1/embeddings"}`)
	require.NoError(t, err)
	assert.Equal(t, []string{"embeddings"}, names, "a price conversion must not count images for a type the row takes off")
}

func TestPricingVendorsAreListedByNameThenID(t *testing.T) {
	resetPricingEndpointTestTables(t)

	// Stored out of order; two names differ only by case.
	stored := []Vendor{
		{Id: 7, Name: "delta"},
		{Id: 2, Name: "Echo"},
		{Id: 9, Name: "alpha"},
		{Id: 4, Name: "Charlie"},
		{Id: 5, Name: "bravo"},
		{Id: 3, Name: "Alpha"},
		{Id: 8, Name: "golf"},
		{Id: 6, Name: "Foxtrot"},
		{Id: 1, Name: "hotel"},
	}
	for i := range stored {
		require.NoError(t, DB.Create(&stored[i]).Error)
	}

	want := []string{"3 Alpha", "9 alpha", "5 bravo", "4 Charlie", "7 delta", "2 Echo", "6 Foxtrot", "8 golf", "1 hotel"}
	// Each rebuild of the price cache lists them the same way.
	for range 3 {
		InvalidatePricingCache()
		got := make([]string, 0, len(stored))
		for _, vendor := range GetVendors() {
			got = append(got, fmt.Sprintf("%d %s", vendor.ID, vendor.Name))
		}
		assert.Equal(t, want, got)
	}
}
