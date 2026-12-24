package relay

import (
	"cmp"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/MoeForge/moego/ojson"
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/billingexpr"
	"github.com/QuantumNous/new-api/relay/channel/openai"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/relaykit/dto"
	kitreasoning "github.com/QuantumNous/new-api/relaykit/relayconvert/reasoning"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/billing_setting"
	"github.com/QuantumNous/new-api/setting/config"
	"github.com/QuantumNous/new-api/setting/model_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/QuantumNous/new-api/setting/system_setting"
	hosttypes "github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type imageReservation struct {
	held, limit int
}

func (s *imageReservation) Reserve(quota int) error {
	if quota > s.limit {
		return errors.New("insufficient image quota")
	}
	s.held = max(s.held, quota)
	return nil
}
func (s *imageReservation) GetPreConsumedQuota() int { return s.held }
func (*imageReservation) Settle(int) error           { return nil }
func (*imageReservation) Refund(*gin.Context)        {}
func (*imageReservation) NeedsRefund() bool          { return false }

func (s *imageReservation) ReserveBeforeSubmit(quota int) error { return s.Reserve(quota) }

// settlingImageReservation records the quota a request settles to.
type settlingImageReservation struct {
	imageReservation
	settled *int
}

func (s *settlingImageReservation) Settle(quota int) error {
	s.settled = &quota
	return nil
}

func setImageModelPrices(t *testing.T, prices string) {
	t.Helper()
	previous := ratio_setting.ModelPrice2JSONString()
	require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(prices))
	t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(previous)) })
}

// newImageHelperRequest prepares an OpenAI-channel image request whose pricing
// step already reserved priceAtReserve, as PrepareRequestBilling does.
func newImageHelperRequest(t *testing.T, body, upstreamURL string, other dto.ChannelOtherSettings, priceAtReserve float64, billing relaycommon.BillingSettler) (*gin.Context, *httptest.ResponseRecorder, *relaycommon.RelayInfo) {
	t.Helper()
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/images/generations", strings.NewReader(body))
	c.Request.Header.Set("Content-Type", "application/json")
	common.SetContextKey(c, constant.ContextKeyChannelType, constant.ChannelTypeOpenAI)
	common.SetContextKey(c, constant.ContextKeyChannelBaseUrl, upstreamURL)
	common.SetContextKey(c, constant.ContextKeyChannelOtherSetting, other)
	request, err := helper.GetAndValidOpenAIImageRequest(c, relayconstant.RelayModeImagesGenerations)
	require.NoError(t, err)
	info := &relaycommon.RelayInfo{Request: request, OriginModelName: request.Model, RelayMode: relayconstant.RelayModeImagesGenerations,
		RequestURLPath: c.Request.URL.Path, Billing: billing,
		PriceData: hosttypes.PriceData{UsePrice: true, ModelPrice: priceAtReserve, GroupRatioInfo: hosttypes.GroupRatioInfo{GroupRatio: 1}},
	}
	return c, recorder, info
}

func TestImageRequestKeyedPricesSelectTheRequestedSizeAndQuality(t *testing.T) {
	service.InitHttpClient()
	setImageModelPrices(t, `{
		"keyed-image":0.02,"keyed-image#1024X1024":0.0254,"keyed-image#2048X2048":0.05,"keyed-image#2048X2048+LOW":0.04,"keyed-image#LOW":0.01,"keyed-image#HIGH":0.03,
		"styled-image":0.02,"styled-image#1024X1024":0.0254,"styled-image#VECTOR_ILLUSTRATION":0.06,
		"unpriced-keyed#1024X1024":0.0254,
		"flat-image":0.03,
		"edit-keyed":0.02,"edit-keyed#1024X1024":0.0254,"edit-keyed#EDITS":0.05,"edit-keyed#EDITS#1024X1024":0.06,
		"edits-only":0.04,
		"tier-image":0.02,"tier-image#0.5K":0.01,"tier-image#1K":0.02,"tier-image#2K":0.04,
		"fast-image":0.03,"fast-image#1K":0.03,"fast-image#1K+FAST":0.02,"fast-image#FAST+2K":0.035,
		"fast-unmapped":0.03,"fast-unmapped#1K":0.03,"fast-unmapped#1K+FAST":0.02,
		"big-image":0.02,"big-image#OVER_2610000PX":0.01,
		"big-sized":0.02,"big-sized#2048X2048":0.04,"big-sized#OVER_2610000PX":0.01}`)
	saved := map[string]string{}
	require.NoError(t, config.GlobalConfig.SaveToDB(func(key, value string) error {
		saved[key] = value
		return nil
	}))
	t.Cleanup(func() { require.NoError(t, config.GlobalConfig.LoadFromDB(saved)) })
	require.NoError(t, config.GlobalConfig.LoadFromDB(map[string]string{
		billing_setting.ImagePriceMembersOption: `{"fast-image":{"FAST":"speed=fast"}}`,
	}))
	setSpeed := map[string]any{"operations": []any{map[string]any{"path": "speed", "mode": "set", "value": "fast"}}}
	deleteSize := map[string]any{"operations": []any{map[string]any{"path": "size", "mode": "delete"}}}
	for _, tc := range []struct {
		name, body  string
		override    map[string]any
		ratioBilled bool
		// edits sends the request on the edits route, billed by the
		// model's EDITS row when it has one, as ModelPriceHelper does.
		edits bool
		// passThrough forwards the client's body as it came.
		passThrough bool
		wantPrice   float64
		wantError   string
	}{
		{name: "size key", body: `{"model":"keyed-image","prompt":"p","size":"1024x1024"}`, wantPrice: 0.0254},
		{name: "size and quality key", body: `{"model":"keyed-image","prompt":"p","size":"2048x2048","quality":"low"}`, wantPrice: 0.04},
		{name: "quality key", body: `{"model":"keyed-image","prompt":"p","quality":"low"}`, wantPrice: 0.01},
		{name: "no key named pays the model's own price", body: `{"model":"keyed-image","prompt":"p"}`, wantPrice: 0.02},
		{name: "size without a price is refused", body: `{"model":"keyed-image","prompt":"p","size":"4096x4096"}`, wantError: "has no image price for 4096X4096"},
		{name: "separate size and quality prices are refused", body: `{"model":"keyed-image","prompt":"p","size":"1024x1024","quality":"low"}`, wantError: "prices image 1024X1024 and LOW separately; set a price for 1024X1024+LOW"},
		{name: "a priced size with a quality without a rate is refused", body: `{"model":"keyed-image","prompt":"p","size":"1024x1024","quality":"medium"}`, wantError: "has no image price for 1024X1024+MEDIUM"},
		{name: "a quality without a rate is refused", body: `{"model":"keyed-image","prompt":"p","quality":"medium"}`, wantError: "has no image price for MEDIUM"},
		{name: "a style the model does not price is ignored", body: `{"model":"keyed-image","prompt":"p","size":"1024x1024","style":"vivid"}`, wantPrice: 0.0254},
		{name: "a size the body lacks keeps the client's", body: `{"model":"keyed-image","prompt":"p","size":"1024x1024"}`, override: deleteSize, wantPrice: 0.0254},
		{name: "a style key is selected by style", body: `{"model":"styled-image","prompt":"p","style":"vector_illustration"}`, wantPrice: 0.06},
		{name: "a style priced apart from the size it is asked with is refused", body: `{"model":"styled-image","prompt":"p","size":"1024x1024","style":"vector_illustration"}`, wantError: "prices image 1024X1024 and VECTOR_ILLUSTRATION separately"},
		{name: "a style the model does not price is refused on a model that prices styles", body: `{"model":"styled-image","prompt":"p","style":"anime"}`, wantError: "has no image price for ANIME"},
		{name: "an input image leaves a model with style keys priced by its size", body: `{"model":"styled-image","prompt":"p","size":"1024x1024","image":"https://example.com/reference.png"}`, wantPrice: 0.0254},
		{name: "a model with style keys still prices its size", body: `{"model":"styled-image","prompt":"p","size":"1024x1024"}`, wantPrice: 0.0254},
		{name: "a 0.5K tier", body: `{"model":"tier-image","prompt":"p","size":"0.5k"}`, wantPrice: 0.01},
		{name: "a 2K tier", body: `{"model":"tier-image","prompt":"p","size":"2K"}`, wantPrice: 0.04},
		{name: "FAST is not selected without its member", body: `{"model":"fast-image","prompt":"p","size":"1k"}`, wantPrice: 0.03},
		{name: "FAST is selected by the member the channel's override sends", body: `{"model":"fast-image","prompt":"p","size":"1k"}`, override: setSpeed, wantPrice: 0.02},
		{name: "FAST is selected by the member a passed-through body sends", body: `{"model":"fast-image","prompt":"p","size":"2k","speed":"FAST"}`, passThrough: true, wantPrice: 0.035},
		{name: "FAST with a size it has no price for is refused", body: `{"model":"fast-image","prompt":"p","size":"0.5k"}`, override: setSpeed, wantError: "has no image price for 0.5K+FAST"},
		{name: "FAST without a configured member refuses the model", body: `{"model":"fast-unmapped","prompt":"p","size":"1k"}`, wantError: "has image prices for FAST, which no request member is configured to select"},
		{name: "OVER_2610000PX is added above its pixels", body: `{"model":"big-image","prompt":"p","size":"2048x2048"}`, wantPrice: 0.03},
		{name: "OVER_2610000PX is not added at or below its pixels", body: `{"model":"big-image","prompt":"p","size":"1024x1024"}`, wantPrice: 0.02},
		{name: "OVER_2610000PX on megapixels above it", body: `{"model":"big-image","prompt":"p","size":"4mp"}`, wantPrice: 0.03},
		{name: "OVER_2610000PX adds to a keyed size", body: `{"model":"big-sized","prompt":"p","size":"2048x2048"}`, wantPrice: 0.05},
		{name: "OVER_2610000PX with a tier is refused", body: `{"model":"big-image","prompt":"p","size":"2k"}`, wantError: "adds OVER_2610000PX to images of more than 2610000 pixels"},
		{name: "OVER_2610000PX without a size is refused", body: `{"model":"big-image","prompt":"p"}`, wantError: "adds OVER_2610000PX"},
		{name: "OVER_2610000PX on megapixels either side of it is refused", body: `{"model":"big-image","prompt":"p","size":"2.5MP"}`, wantError: "adds OVER_2610000PX"},
		{name: "keyed prices without a price of the model's own are refused", body: `{"model":"unpriced-keyed","prompt":"p","size":"1024x1024"}`, ratioBilled: true, wantError: "has keyed image prices but no per-call price of its own"},
		{name: "a model without keyed prices is priced as today", body: `{"model":"flat-image","prompt":"p","size":"4096x4096"}`, wantPrice: 0.03},
		{name: "edits rows do not price generations", body: `{"model":"edit-keyed","prompt":"p","size":"1024x1024"}`, wantPrice: 0.0254},
		{name: "the edits route pays the edits price", body: `{"model":"edit-keyed","prompt":"p","image":"https://example.com/in.png"}`, edits: true, wantPrice: 0.05},
		{name: "the edits route selects among the edits keys", body: `{"model":"edit-keyed","prompt":"p","size":"1024x1024","image":"https://example.com/in.png"}`, edits: true, wantPrice: 0.06},
		{name: "an edits-only model pays its per-image price on the edits route", body: `{"model":"edits-only","prompt":"p","image":"https://example.com/in.png"}`, edits: true, wantPrice: 0.04},
		{name: "an input image on generations for a model that prices edits apart is refused", body: `{"model":"edit-keyed","prompt":"p","size":"1024x1024","image":"https://example.com/in.png"}`, wantError: "prices image edits apart from generations"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			received := make(chan []byte, 1)
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				body, _ := io.ReadAll(r.Body)
				received <- body
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusBadGateway)
				_, _ = io.WriteString(w, `{"error":{"message":"fixture upstream failure","type":"upstream_error"}}`)
			}))
			t.Cleanup(upstream.Close)
			billingModel := ojson.Get(tc.body, "model").String()
			if _, priced := ratio_setting.GetModelPrice(billingModel+"#EDITS", false); tc.edits && priced {
				billingModel += "#EDITS"
			}
			ownPrice, _ := ratio_setting.GetModelPrice(billingModel, false)
			c, _, info := newImageHelperRequest(t, tc.body, upstream.URL, dto.ChannelOtherSettings{}, ownPrice, &imageReservation{held: 10000, limit: 500000})
			info.BillingModelName = billingModel
			if tc.edits {
				info.RelayMode = relayconstant.RelayModeImagesEdits
			}
			if tc.passThrough {
				common.SetContextKey(c, constant.ContextKeyChannelSetting, dto.ChannelSettings{PassThroughBodyEnabled: true})
			}
			if tc.override != nil {
				common.SetContextKey(c, constant.ContextKeyChannelParamOverride, tc.override)
			}
			if tc.ratioBilled {
				info.PriceData.UsePrice = false
			}

			apiErr := ImageHelper(c, info)

			require.NotNil(t, apiErr)
			if tc.wantError != "" {
				assert.Equal(t, http.StatusBadRequest, apiErr.StatusCode)
				assert.Equal(t, types.ErrorCodeModelPriceError, apiErr.GetErrorCode())
				assert.Contains(t, apiErr.Error(), tc.wantError)
				assert.True(t, types.IsSkipRetryError(apiErr))
				assert.Empty(t, received, "a request without a price never reaches the upstream")
				return
			}
			require.Len(t, received, 1)
			sent := <-received
			if operations, overridden := tc.override["operations"].([]any); overridden {
				switch operations[0].(map[string]any)["path"] {
				case "size":
					assert.False(t, ojson.GetBytes(sent, "size").Exists(), "the override removed the size from the body")
				case "speed":
					assert.Equal(t, "fast", ojson.GetBytes(sent, "speed").String(), "the override sent the member that selects FAST")
				}
			}
			assert.InDelta(t, tc.wantPrice, info.PriceData.ModelPrice, 1e-12)
			assert.InDelta(t, common.QuotaFromFloat(tc.wantPrice*common.QuotaPerUnit), info.PriceData.QuotaToPreConsume, 1)
		})
	}
}

// TestImageRequestSettlesAnImageTheGatewayCouldNotFetch covers a per-image
// answer whose only link stopped answering: the client receives an error and
// the request settles the image the upstream billed instead of refunding it.
func TestImageRequestSettlesAnImageTheGatewayCouldNotFetch(t *testing.T) {
	database := setupRelayChannelDB(t)
	require.NoError(t, database.AutoMigrate(&model.User{}, &model.Token{}, &model.Log{}))
	previousLogDB, previousRedis := model.LOG_DB, common.RedisEnabled
	model.LOG_DB, common.RedisEnabled = database, false
	fetchSetting := system_setting.GetFetchSetting()
	previousFetchSetting := *fetchSetting
	fetchSetting.AllowPrivateIp = true
	fetchSetting.AllowedPorts = []string{"1-65535"}
	t.Cleanup(func() {
		model.LOG_DB, common.RedisEnabled = previousLogDB, previousRedis
		*fetchSetting = previousFetchSetting
	})
	service.InitHttpClient()
	setImageModelPrices(t, `{"per-image":0.0254}`)
	objectStore := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
	}))
	t.Cleanup(objectStore.Close)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"created":1761480000,"data":[{"url":"`+objectStore.URL+`/object/a.png?Expires=1&Signature=cut"}],"id":"0b9d","request_id":"7c2f","billing":{"status":"settled","billed_cost_usd":"0.025400","currency":"USD"}}`)
	}))
	t.Cleanup(upstream.Close)
	reservation := &settlingImageReservation{imageReservation: imageReservation{held: 12700, limit: 500000}}
	c, recorder, info := newImageHelperRequest(t, `{"model":"per-image","prompt":"p","size":"1024x1024"}`, upstream.URL,
		dto.ChannelOtherSettings{}, 0.0254, reservation)

	apiErr := ImageHelper(c, info)

	require.NotNil(t, apiErr)
	assert.True(t, errors.Is(apiErr, openai.ErrGeneratedImageUndelivered))
	assert.Equal(t, http.StatusBadGateway, apiErr.StatusCode)
	assert.True(t, types.IsSkipRetryError(apiErr))
	assert.NotContains(t, apiErr.Error(), objectStore.URL)
	assert.Empty(t, recorder.Body.String())
	require.NotNil(t, reservation.settled, "the billed image settles instead of being refunded")
	assert.Equal(t, common.QuotaFromFloat(0.0254*common.QuotaPerUnit), *reservation.settled)
}

// TestImageRequestSettlesTokensAndImagesFromOneAnswer settles the answers of
// 2026-12-09 by billing expressions: a model priced per token and per image
// at once bills both from one answer, and a per-token model with rates per
// size tier bills the rates of the size the request names. The client
// receives the images without the upstream's billing record.
func TestImageRequestSettlesTokensAndImagesFromOneAnswer(t *testing.T) {
	database := setupRelayChannelDB(t)
	require.NoError(t, database.AutoMigrate(&model.User{}, &model.Token{}, &model.Log{}))
	previousLogDB, previousRedis := model.LOG_DB, common.RedisEnabled
	model.LOG_DB, common.RedisEnabled = database, false
	t.Cleanup(func() { model.LOG_DB, common.RedisEnabled = previousLogDB, previousRedis })
	service.InitHttpClient()
	saved := map[string]string{}
	require.NoError(t, config.GlobalConfig.SaveToDB(func(key, value string) error {
		saved[key] = value
		return nil
	}))
	t.Cleanup(func() { require.NoError(t, config.GlobalConfig.LoadFromDB(saved)) })
	// Token prices are $/1M; $0.01 per image is image_count * 10000.
	const mixed = `tier("base", p * 5 + img_o * 40 + image_count * 10000)`
	const perTier = `lower(param("size") ?? "") == "2k" ? tier("2k", p * 5 + img_o * 80) : lower(param("size") ?? "") == "4k" ? tier("4k", p * 5 + img_o * 160) : tier("1k", p * 5 + img_o * 40)`
	modes, expressions := map[string]string{"mixed-image": "tiered_expr", "tier-tokens": "tiered_expr"}, map[string]string{"mixed-image": mixed, "tier-tokens": perTier}
	modesJSON, err := common.Marshal(modes)
	require.NoError(t, err)
	expressionsJSON, err := common.Marshal(expressions)
	require.NoError(t, err)
	require.NoError(t, config.GlobalConfig.LoadFromDB(map[string]string{
		"billing_setting.billing_mode": string(modesJSON),
		"billing_setting.billing_expr": string(expressionsJSON),
	}))
	// The per-token answer measured on 2026-12-09, and the same with two images.
	const oneImage = `{"created":1765238400,"background":"opaque","data":[{"b64_json":"iVBORw0KGgoAAAANSUhEUgAABAAAAAQALXBuZw=="}],"output_format":"png","quality":"low","safety_identifier":null,"size":"1024x1024","usage":{"input_tokens":19,"input_tokens_details":{"image_tokens":0,"text_tokens":19},"output_tokens":196,"output_tokens_details":{"image_tokens":196,"text_tokens":0},"total_tokens":215},"request_id":"8091a2b3-c4d5-4e6f-a071-8c9d0e1f2a3b","billing":{"status":"settled","currency":"USD"}}`
	twoImages := strings.Replace(oneImage, `[{"b64_json":"iVBORw0KGgoAAAANSUhEUgAABAAAAAQALXBuZw=="}]`, `[{"b64_json":"iVBORw0KGgoAAAANSUhEUgAABAAAAAQALXBuZw=="},{"b64_json":"iVBORw0KGgoAAAANSUhEUgAABAAAAAQALXBuZw=="}]`, 1)

	for _, tc := range []struct {
		name, body, answer string
		wantCost           float64
		wantTier           string
	}{
		{name: "mixed: tokens and one image", body: `{"model":"mixed-image","prompt":"p","quality":"low"}`, answer: oneImage, wantCost: 19*5 + 196*40 + 10000, wantTier: "base"},
		{name: "mixed: tokens and two images", body: `{"model":"mixed-image","prompt":"p","quality":"low","n":2}`, answer: twoImages, wantCost: 19*5 + 196*40 + 2*10000, wantTier: "base"},
		{name: "per tier: 2K", body: `{"model":"tier-tokens","prompt":"p","size":"2K"}`, answer: oneImage, wantCost: 19*5 + 196*80, wantTier: "2k"},
		{name: "per tier: 1k", body: `{"model":"tier-tokens","prompt":"p","size":"1k"}`, answer: oneImage, wantCost: 19*5 + 196*40, wantTier: "1k"},
		{name: "per tier: the default size pays the default tier", body: `{"model":"tier-tokens","prompt":"p"}`, answer: oneImage, wantCost: 19*5 + 196*40, wantTier: "1k"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, tc.answer)
			}))
			t.Cleanup(upstream.Close)
			reservation := &settlingImageReservation{imageReservation: imageReservation{limit: 500000}}
			c, recorder, info := newImageHelperRequest(t, tc.body, upstream.URL, dto.ChannelOtherSettings{}, 0, reservation)
			request := info.Request.(*dto.ImageRequest)
			priceData, err := helper.ModelPriceHelper(c, info, 0, request.GetTokenCountMeta())
			require.NoError(t, err)
			info.PriceData = priceData
			require.NoError(t, reservation.Reserve(priceData.QuotaToPreConsume))

			apiErr := ImageHelper(c, info)

			require.Nil(t, apiErr)
			require.NotNil(t, reservation.settled)
			assert.Equal(t, billingexpr.QuotaRound(tc.wantCost/1e6*common.QuotaPerUnit), *reservation.settled)
			_, trace, err := billingexpr.RunExprWithRequest(expressions[request.Model], service.BuildTieredTokenParams(&dto.Usage{
				PromptTokens: 19, CompletionTokens: 196, CompletionTokenDetails: dto.OutputTokenDetails{ImageTokens: 196},
			}, false, billingexpr.UsedVars(expressions[request.Model])), billingexpr.RequestInput{Body: []byte(tc.body), ImageCount: info.BillingImageCount})
			require.NoError(t, err)
			assert.Equal(t, tc.wantTier, trace.MatchedTier)
			assert.NotContains(t, recorder.Body.String(), "billing")
			assert.NotContains(t, recorder.Body.String(), "request_id")
		})
	}
}

func TestImageRequestReservesFinalQuantityBeforeUpstream(t *testing.T) {
	service.InitHttpClient()
	previous := common.GetDiskCacheConfig()
	common.SetDiskCacheConfig(common.DiskCacheConfig{Enabled: true, ThresholdMB: 0, MaxSizeMB: 16, Path: t.TempDir()})
	t.Cleanup(func() { common.SetDiskCacheConfig(previous) })
	for _, tc := range []struct {
		name, body, storedBody                        string
		tiered, passThrough, insufficient, retryReset bool
		// deleted makes the channel override delete the count member.
		deleted       bool
		override      any
		count, status int
		// channelType, model and member are the channel's, the model the
		// request names and the upstream member that carries the count;
		// OpenAI, gpt-image-2 and n when empty.
		channelType   int
		model, member string
	}{
		{name: "top-level count", body: `{"model":"gpt-image-2","n":2,"parameters":{}}`, count: 2},
		{name: "vendor count from the client body", body: `{"model":"flux","prompt":"cat","batch_size":4}`, count: 4,
			channelType: constant.ChannelTypeSiliconFlow, model: "flux", member: "batch_size"},
		{name: "vendor count channel override", body: `{"model":"flux","prompt":"cat","n":1}`, override: 3, count: 3,
			channelType: constant.ChannelTypeSiliconFlow, model: "flux", member: "batch_size"},
		{name: "nested vendor count channel override", body: `{"model":"imagen-4.0-generate-001","prompt":"cat","n":1}`, override: 3, count: 3,
			channelType: constant.ChannelTypeGemini, model: "imagen-4.0-generate-001", member: "parameters.sampleCount"},
		{name: "vendor default when the count member is deleted", body: `{"model":"imagen-4.0-generate-001","prompt":"cat","n":1}`, deleted: true, count: 4,
			channelType: constant.ChannelTypeGemini, model: "imagen-4.0-generate-001", member: "parameters.sampleCount"},
		{name: "vendor count in a nested client member", body: `{"model":"flux","prompt":"cat","input":{"num_outputs":3}}`, count: 3,
			channelType: constant.ChannelTypeReplicate, model: "flux", member: "input.num_outputs"},
		{name: "oversized vendor count rejected", body: `{"model":"flux","prompt":"cat","batch_size":129}`, status: http.StatusBadRequest,
			channelType: constant.ChannelTypeSiliconFlow, model: "flux", member: "batch_size"},
		{name: "legacy channel quantity override", body: `{"model":"gpt-image-2","n":1}`, override: 4, count: 4},
		{name: "expression channel quantity override", body: `{"model":"gpt-image-2","n":1}`, override: 4, count: 4, tiered: true},
		{name: "pass-through quantity", body: `{"model":"gpt-image-2","n":2,"parameters":{}}`, count: 2, passThrough: true},
		{name: "large pass-through file", body: `{"model":"gpt-image-2","image":"` + strings.Repeat("A", 1<<20) + `","n":2}`, count: 2, passThrough: true},
		{name: "pass-through duplicate quantity uses last value", body: `{"model":"gpt-image-2","n":1,"n":2}`, count: 2, passThrough: true},
		{name: "pass-through zero quantity", body: `{"model":"gpt-image-2","n":0}`, count: 1, passThrough: true},
		{name: "pass-through file quantity revalidated", body: `{"model":"gpt-image-2","n":1}`, storedBody: `{"model":"gpt-image-2","n":129}`, passThrough: true, status: http.StatusBadRequest},
		{name: "pass-through vendor count", body: `{"model":"flux","prompt":"cat","batch_size":3}`, count: 3, passThrough: true,
			channelType: constant.ChannelTypeSiliconFlow, model: "flux", member: "batch_size"},
		{name: "pass-through file vendor count revalidated", body: `{"model":"flux","prompt":"cat","batch_size":1}`, storedBody: `{"model":"flux","prompt":"cat","batch_size":129}`, passThrough: true, status: http.StatusBadRequest,
			channelType: constant.ChannelTypeSiliconFlow, model: "flux", member: "batch_size"},
		{name: "oversized override rejected", body: `{"model":"gpt-image-2","n":1}`, override: 129, status: http.StatusBadRequest},
		{name: "insufficient reservation blocks upstream", body: `{"model":"gpt-image-2","n":1}`, override: 4, count: 4, insufficient: true, status: http.StatusForbidden},
		{name: "retry drops the previous attempt's quantity", body: `{"model":"gpt-image-2","n":1}`, count: 1, retryReset: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			received := make(chan []byte, 1)
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				body, err := io.ReadAll(r.Body)
				if err == nil {
					received <- body
				}
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusBadGateway)
				_, _ = io.WriteString(w, `{"error":{"message":"fixture upstream failure","type":"upstream_error"}}`)
			}))
			t.Cleanup(upstream.Close)
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			t.Cleanup(func() { common.CleanupBodyStorage(c) })
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/images/generations", strings.NewReader(tc.body))
			c.Request.Header.Set("Content-Type", "application/json")
			channelType, model, member := cmp.Or(tc.channelType, constant.ChannelTypeOpenAI), cmp.Or(tc.model, "gpt-image-2"), cmp.Or(tc.member, "n")
			common.SetContextKey(c, constant.ContextKeyChannelType, channelType)
			common.SetContextKey(c, constant.ContextKeyChannelBaseUrl, upstream.URL)
			common.SetContextKey(c, constant.ContextKeyChannelKey, "fixture-key")
			common.SetContextKey(c, constant.ContextKeyOriginalModel, model)
			common.SetContextKey(c, constant.ContextKeyChannelSetting, dto.ChannelSettings{PassThroughBodyEnabled: tc.passThrough})
			if tc.override != nil {
				common.SetContextKey(c, constant.ContextKeyChannelParamOverride, map[string]any{"operations": []any{map[string]any{"path": member, "mode": "set", "value": tc.override}}})
			}
			if tc.deleted {
				common.SetContextKey(c, constant.ContextKeyChannelParamOverride, map[string]any{"operations": []any{map[string]any{"path": member, "mode": "delete"}}})
			}
			request, err := helper.GetAndValidOpenAIImageRequest(c, relayconstant.RelayModeImagesGenerations)
			require.NoError(t, err)
			if tc.storedBody != "" {
				common.CleanupBodyStorage(c)
				storage, err := common.CreateBodyStorage([]byte(tc.storedBody))
				require.NoError(t, err)
				c.Set(common.KeyBodyStorage, storage)
			}
			reservation := &imageReservation{held: 20000, limit: 500000}
			if tc.insufficient {
				reservation.limit = reservation.held
			}
			info := &relaycommon.RelayInfo{Request: request, OriginModelName: model, RelayMode: relayconstant.RelayModeImagesGenerations,
				RequestURLPath: c.Request.URL.Path, Billing: reservation,
				PriceData: hosttypes.PriceData{UsePrice: true, ModelPrice: 0.04, GroupRatioInfo: hosttypes.GroupRatioInfo{GroupRatio: 1}},
			}
			if tc.tiered {
				expr := `tier("image", fixed(0.04)) * image_count`
				info.TieredBillingSnapshot = &billingexpr.BillingSnapshot{BillingMode: "tiered_expr", ExprString: expr, ExprHash: billingexpr.ExprHashString(expr), GroupRatio: 1, QuotaPerUnit: common.QuotaPerUnit, EstimatedImageCount: common.GetPointer(1)}
				info.BillingRequestInput = &billingexpr.RequestInput{Body: []byte(tc.body), ImageCount: common.GetPointer(1)}
				info.PriceData.UsePrice = false
			}
			if tc.retryReset {
				reservation.held = 80000
				info.PriceData.AddOtherRatio("n", 4)
				info.BillingImageCount = common.GetPointer(3)
			}
			apiErr := ImageHelper(c, info)
			require.NotNil(t, apiErr)
			if tc.status != 0 {
				assert.Equal(t, tc.status, apiErr.StatusCode)
				assert.Empty(t, received, "no upstream submission before quantity validation and reservation")
				return
			}
			assert.Equal(t, http.StatusBadGateway, apiErr.StatusCode)
			require.Len(t, received, 1)
			body := <-received
			switch {
			case tc.deleted:
				assert.False(t, ojson.GetBytes(body, member).Exists(), string(body))
			case tc.passThrough:
				assert.Equal(t, tc.body, string(body))
			default:
				assert.Equal(t, int64(tc.count), ojson.GetBytes(body, member).Int())
			}
			assert.Equal(t, tc.count*20000, info.PriceData.QuotaToPreConsume)
			assert.GreaterOrEqual(t, reservation.held, info.PriceData.QuotaToPreConsume)
			assert.Nil(t, info.BillingImageCount)
			if tc.tiered {
				assert.Equal(t, tc.body, string(info.BillingRequestInput.Body))
				assert.Equal(t, 1, *info.BillingRequestInput.ImageCount)
			}
		})
	}
}

func TestOptInSafeToolLossRejectedAsBadRequestWithAdminDiagnostics(t *testing.T) {
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)

	info := &relaycommon.RelayInfo{
		OriginModelName: "gpt-4o",
		ChannelMeta: &relaycommon.ChannelMeta{
			UpstreamModelName: "gpt-4o",
			ChannelOtherSettings: dto.ChannelOtherSettings{
				ToolLossPolicy: string(types.ConversionLossPolicySafe),
			},
		},
	}

	tools, err := common.Marshal([]map[string]any{{"codeExecution": map[string]any{}}})
	require.NoError(t, err)
	req := &dto.GeminiChatRequest{
		Contents: []dto.GeminiChatContent{
			{Role: "user", Parts: []dto.GeminiPart{{Text: "run this"}}},
		},
		Tools: tools,
	}

	result, convErr := service.ConvertRequest(c, info, types.RelayFormatOpenAI, req)
	require.Error(t, convErr)
	var loss *types.ConversionLossError
	require.ErrorAs(t, convErr, &loss)
	require.NotEmpty(t, loss.Diagnostics)
	require.NotNil(t, result)

	apiErr := newConvertRequestFailedError(c, info, convErr)
	require.NotNil(t, apiErr)
	assert.Equal(t, http.StatusBadRequest, apiErr.StatusCode)
	assert.Equal(t, types.ErrorCodeConvertRequestFailed, apiErr.GetErrorCode())
	assert.True(t, types.IsSkipRetryError(apiErr))

	diagnostics := info.ConversionDiagnostics()
	require.NotEmpty(t, diagnostics)
	assert.True(t, hasHostDiagnosticCode(diagnostics, "unsupported_hosted_tool"))

	other := service.GenerateTextOtherInfo(c, info, 1, 1, 1, 0, 0, 0, 1)
	adminInfo, ok := other.Snapshot()["admin_info"].(map[string]any)
	require.True(t, ok)
	require.Contains(t, adminInfo, "conversion_diagnostics")
}

func TestUnknownModelModifierIsBadRequestWithoutRetry(t *testing.T) {
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)

	info := &relaycommon.RelayInfo{
		OriginModelName: "m@thinkin:on",
		ChannelMeta: &relaycommon.ChannelMeta{
			UpstreamModelName: "m@thinkin:on",
		},
	}
	err := helper.ApplyReasoningModelSuffix(c, info)
	require.Error(t, err)
	require.True(t, kitreasoning.IsClientError(err))
	assert.Contains(t, err.Error(), `unsupported model modifier "thinkin"`)
	assert.Contains(t, err.Error(), "re:")

	apiErr := newConvertRequestFailedError(c, info, err)
	require.NotNil(t, apiErr)
	assert.Equal(t, http.StatusBadRequest, apiErr.StatusCode)
	assert.Equal(t, types.ErrorCodeConvertRequestFailed, apiErr.GetErrorCode())
	assert.True(t, types.IsSkipRetryError(apiErr))
}

func hasHostDiagnosticCode(diagnostics []types.ConversionDiagnostic, code string) bool {
	for _, diagnostic := range diagnostics {
		if diagnostic.Code == code {
			return true
		}
	}
	return false
}

func TestGeminiThinkingControlsConvertBestEffort(t *testing.T) {
	gin.SetMode(gin.TestMode)
	settings := model_setting.GetGeminiSettings()
	originalAdapter := settings.ThinkingAdapterEnabled
	t.Cleanup(func() { settings.ThinkingAdapterEnabled = originalAdapter })

	t.Run("openai thinking_budget on gemini 3 becomes thinkingLevel", func(t *testing.T) {
		settings.ThinkingAdapterEnabled = false
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
		req := &dto.GeneralOpenAIRequest{
			Model:     "gemini-3.1-pro-preview-thinking",
			Messages:  []dto.Message{{Role: "user", Content: "hello"}},
			ExtraBody: []byte(`{"google":{"thinking_config":{"thinking_budget":8192}}}`),
		}
		info := &relaycommon.RelayInfo{
			RelayFormat:     types.RelayFormatOpenAI,
			OriginModelName: "gemini-3.1-pro-preview-thinking",
			Request:         req,
			ChannelMeta:     &relaycommon.ChannelMeta{UpstreamModelName: "gemini-3.1-pro-preview"},
		}
		require.NoError(t, helper.ApplyReasoningModelSuffix(c, info, req))

		result, err := service.ConvertRequest(c, info, types.RelayFormatGemini, req)
		require.NoError(t, err)
		converted, ok := result.Value.(*dto.GeminiChatRequest)
		require.True(t, ok)
		require.NotNil(t, converted.GenerationConfig.ThinkingConfig)
		assert.Equal(t, "medium", converted.GenerationConfig.ThinkingConfig.ThinkingLevel)
		assert.Nil(t, converted.GenerationConfig.ThinkingConfig.ThinkingBudget)
		assert.True(t, hasHostDiagnosticCode(info.ConversionDiagnostics(), "gemini_budget_to_level"))
	})

	t.Run("thinking alias with native thinking_level keeps the level", func(t *testing.T) {
		settings.ThinkingAdapterEnabled = true
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
		req := &dto.GeneralOpenAIRequest{
			Model:     "gemini-3.1-pro-preview-thinking",
			Messages:  []dto.Message{{Role: "user", Content: "hello"}},
			ExtraBody: []byte(`{"google":{"thinking_config":{"thinking_level":"low"}}}`),
		}
		info := &relaycommon.RelayInfo{
			RelayFormat:     types.RelayFormatOpenAI,
			OriginModelName: "gemini-3.1-pro-preview-thinking",
			Request:         req,
			ChannelMeta:     &relaycommon.ChannelMeta{UpstreamModelName: "gemini-3.1-pro-preview-thinking"},
		}
		require.NoError(t, helper.ApplyReasoningModelSuffix(c, info, req))
		assert.Equal(t, "gemini-3.1-pro-preview", info.UpstreamModelName)

		result, err := service.ConvertRequest(c, info, types.RelayFormatGemini, req)
		require.NoError(t, err)
		converted, ok := result.Value.(*dto.GeminiChatRequest)
		require.True(t, ok)
		require.NotNil(t, converted.GenerationConfig.ThinkingConfig)
		assert.Equal(t, "low", converted.GenerationConfig.ThinkingConfig.ThinkingLevel)
		assert.Nil(t, converted.GenerationConfig.ThinkingConfig.ThinkingBudget)
	})

	t.Run("gemini thinkingBudget converts to openai reasoning_effort", func(t *testing.T) {
		settings.ThinkingAdapterEnabled = false
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest(http.MethodPost, "/v1beta/models/gemini-3.1-pro-preview:generateContent", nil)
		budget := 8192
		req := &dto.GeminiChatRequest{
			Contents: []dto.GeminiChatContent{{Role: "user", Parts: []dto.GeminiPart{{Text: "hello"}}}},
			GenerationConfig: dto.GeminiChatGenerationConfig{
				ThinkingConfig: &dto.GeminiThinkingConfig{ThinkingBudget: &budget},
			},
		}
		info := &relaycommon.RelayInfo{
			RelayFormat:     types.RelayFormatGemini,
			OriginModelName: "gemini-3.1-pro-preview",
			Request:         req,
			ChannelMeta:     &relaycommon.ChannelMeta{UpstreamModelName: "gpt-5"},
		}

		result, err := service.ConvertRequest(c, info, types.RelayFormatOpenAI, req)
		require.NoError(t, err)
		converted, ok := result.Value.(*dto.GeneralOpenAIRequest)
		require.True(t, ok)
		assert.Equal(t, "medium", converted.ReasoningEffort)
		assert.True(t, hasHostDiagnosticCode(info.ConversionDiagnostics(), "gemini_budget_to_level"))
	})
}

// An Ali image model the alibaba task plugin does not claim is rejected by the
// adaptor with a classified 400 that skips retries. ImageHelper must surface
// that classification unchanged instead of wrapping it into a retryable
// conversion failure that other channels would then be asked to serve.
func TestImageHelperKeepsAdaptorClassifiedConvertError(t *testing.T) {
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/images/generations", strings.NewReader(`{"model":"wanx-style-repaint-v1","prompt":"a cat"}`))
	c.Request.Header.Set("Content-Type", "application/json")
	common.SetContextKey(c, constant.ContextKeyChannelType, constant.ChannelTypeAli)
	common.SetContextKey(c, constant.ContextKeyChannelBaseUrl, "https://dashscope.invalid")
	request, err := helper.GetAndValidOpenAIImageRequest(c, relayconstant.RelayModeImagesGenerations)
	require.NoError(t, err)
	info := &relaycommon.RelayInfo{Request: request, OriginModelName: "wanx-style-repaint-v1", RelayMode: relayconstant.RelayModeImagesGenerations,
		RequestURLPath: c.Request.URL.Path, Billing: &imageReservation{limit: 500000},
		PriceData: hosttypes.PriceData{UsePrice: true, ModelPrice: 0.04, GroupRatioInfo: hosttypes.GroupRatioInfo{GroupRatio: 1}},
	}

	apiErr := ImageHelper(c, info)

	require.NotNil(t, apiErr)
	assert.Equal(t, http.StatusBadRequest, apiErr.StatusCode)
	assert.Equal(t, types.ErrorCodeInvalidRequest, apiErr.GetErrorCode())
	assert.True(t, types.IsSkipRetryError(apiErr), "other channels must not be asked to serve the same name")
	assert.Contains(t, apiErr.Error(), "not served by the alibaba task plugin")
}

// Image request failures the gateway raises before contacting the upstream are
// request errors: a conversion the adaptor rejects, and a channel override
// condition that meets a request value of another type. Neither may be retried
// on other channels nor count as a channel error that could disable the
// channel.
func TestImageHelperLocalFailuresAreRequestErrors(t *testing.T) {
	for _, tc := range []struct {
		name        string
		channelType int
		override    map[string]any
		code        types.ErrorCode
		status      int
	}{
		{name: "adaptor conversion failure", channelType: constant.ChannelTypeAnthropic, code: types.ErrorCodeConvertRequestFailed, status: http.StatusInternalServerError},
		{
			name:        "override condition meets a request value of another type",
			channelType: constant.ChannelTypeOpenAI,
			override: map[string]any{"operations": []any{map[string]any{
				"path": "size", "mode": "set", "value": "1024x1024",
				"conditions": []any{map[string]any{"path": "quality", "mode": "gt", "value": 1}},
			}}},
			code:   types.ErrorCodeInvalidRequest,
			status: http.StatusBadRequest,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/images/generations", strings.NewReader(`{"model":"gpt-image-2","prompt":"a cat","quality":"high"}`))
			c.Request.Header.Set("Content-Type", "application/json")
			common.SetContextKey(c, constant.ContextKeyChannelType, tc.channelType)
			common.SetContextKey(c, constant.ContextKeyChannelBaseUrl, "https://upstream.invalid")
			common.SetContextKey(c, constant.ContextKeyChannelKey, "fixture-key")
			common.SetContextKey(c, constant.ContextKeyOriginalModel, "gpt-image-2")
			if tc.override != nil {
				common.SetContextKey(c, constant.ContextKeyChannelParamOverride, tc.override)
			}
			request, err := helper.GetAndValidOpenAIImageRequest(c, relayconstant.RelayModeImagesGenerations)
			require.NoError(t, err)
			info := &relaycommon.RelayInfo{Request: request, OriginModelName: "gpt-image-2", RelayMode: relayconstant.RelayModeImagesGenerations,
				RequestURLPath: c.Request.URL.Path, Billing: &imageReservation{limit: 500000},
				PriceData: hosttypes.PriceData{UsePrice: true, ModelPrice: 0.04, GroupRatioInfo: hosttypes.GroupRatioInfo{GroupRatio: 1}},
			}

			apiErr := ImageHelper(c, info)

			require.NotNil(t, apiErr)
			assert.Equal(t, tc.code, apiErr.GetErrorCode())
			assert.Equal(t, tc.status, apiErr.StatusCode)
			assert.False(t, types.IsChannelError(apiErr))
			assert.True(t, types.IsSkipRetryError(apiErr), "the same request fails the same way on every channel")
			assert.Equal(t, "local", service.RelayErrorSource(apiErr))
		})
	}
}

// A request the channel's adaptor cannot serve at all is the client's mistake:
// 400 naming the model and the operation, never the adaptor. A conversion that
// fails for any other reason stays a 500. Neither is retried on another channel
// or disables the channel.
func TestRequestAnAdaptorCannotServeIsBadRequest(t *testing.T) {
	gin.SetMode(gin.TestMode)
	service.InitHttpClient()
	disableEnabled := common.AutomaticDisableChannelEnabled
	common.AutomaticDisableChannelEnabled = true
	t.Cleanup(func() { common.AutomaticDisableChannelEnabled = disableEnabled })

	for _, tc := range []struct {
		name, path, model string
		channelType       int
		relayMode         int
		request           dto.Request
		relay             func(*gin.Context, *relaycommon.RelayInfo) *types.NewAPIError
		status            int
		code              types.ErrorCode
		message           string
	}{
		{name: "embeddings to the Claude adaptor", path: "/v1/embeddings", model: "claude-haiku-4-5", channelType: constant.ChannelTypeAnthropic, relayMode: relayconstant.RelayModeEmbeddings,
			request: &dto.EmbeddingRequest{Model: "claude-haiku-4-5", Input: "hello"}, relay: EmbeddingHelper,
			status: http.StatusBadRequest, code: types.ErrorCodeInvalidRequest, message: "model claude-haiku-4-5 does not support /v1/embeddings"},
		{name: "audio speech to the Claude adaptor", path: "/v1/audio/speech", model: "claude-haiku-4-5", channelType: constant.ChannelTypeAnthropic, relayMode: relayconstant.RelayModeAudioSpeech,
			request: &dto.AudioRequest{Model: "claude-haiku-4-5", Input: "hello", Voice: "alloy"}, relay: AudioHelper,
			status: http.StatusBadRequest, code: types.ErrorCodeInvalidRequest, message: "model claude-haiku-4-5 does not support /v1/audio/speech"},
		{name: "rerank to the Coze adaptor", path: "/v1/rerank", model: "coze-bot", channelType: constant.ChannelTypeCoze, relayMode: relayconstant.RelayModeRerank,
			request: &dto.RerankRequest{Model: "coze-bot", Query: "q", Documents: []any{"d"}}, relay: RerankHelper,
			status: http.StatusBadRequest, code: types.ErrorCodeInvalidRequest, message: "model coze-bot does not support /v1/rerank"},
		{name: "Claude messages to the Coze adaptor", path: "/v1/messages", model: "coze-bot", channelType: constant.ChannelTypeCoze,
			request: &dto.ClaudeRequest{Model: "coze-bot", Messages: []dto.ClaudeMessage{{Role: "user", Content: "hello"}}}, relay: ClaudeHelper,
			status: http.StatusBadRequest, code: types.ErrorCodeInvalidRequest, message: "model coze-bot does not support /v1/messages"},
		{name: "Gemini generateContent to the DeepSeek adaptor", path: "/v1beta/models/deepseek-chat:generateContent", model: "deepseek-chat", channelType: constant.ChannelTypeDeepSeek, relayMode: relayconstant.RelayModeGemini,
			request: &dto.GeminiChatRequest{Contents: []dto.GeminiChatContent{{Role: "user", Parts: []dto.GeminiPart{{Text: "hello"}}}}}, relay: GeminiHelper,
			status: http.StatusBadRequest, code: types.ErrorCodeInvalidRequest, message: "model deepseek-chat does not support /v1beta/models/deepseek-chat:generateContent"},
		{name: "chat completions to the MokaAI adaptor", path: "/v1/chat/completions", model: "m3e-base", channelType: constant.ChannelTypeMokaAI, relayMode: relayconstant.RelayModeChatCompletions,
			request: &dto.GeneralOpenAIRequest{Model: "m3e-base", Messages: []dto.Message{{Role: "user", Content: "hello"}}}, relay: TextHelper,
			status: http.StatusBadRequest, code: types.ErrorCodeInvalidRequest, message: "model m3e-base does not support /v1/chat/completions"},
		{name: "responses to the Mistral adaptor", path: "/v1/responses", model: "mistral-large-latest", channelType: constant.ChannelTypeMistral, relayMode: relayconstant.RelayModeResponses,
			request: &dto.OpenAIResponsesRequest{Model: "mistral-large-latest", Input: []byte(`"hello"`)}, relay: ResponsesHelper,
			status: http.StatusBadRequest, code: types.ErrorCodeInvalidRequest, message: "model mistral-large-latest does not support /v1/responses"},
		{name: "conversion failing for another reason keeps its 500", path: "/v1/embeddings", model: "gemini-embedding-001", channelType: constant.ChannelTypeGemini, relayMode: relayconstant.RelayModeEmbeddings,
			request: &dto.EmbeddingRequest{Model: "gemini-embedding-001"}, relay: EmbeddingHelper,
			status: http.StatusInternalServerError, code: types.ErrorCodeConvertRequestFailed, message: "input is required"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodPost, tc.path, nil)
			common.SetContextKey(c, constant.ContextKeyChannelType, tc.channelType)
			common.SetContextKey(c, constant.ContextKeyChannelBaseUrl, "https://upstream.invalid")
			common.SetContextKey(c, constant.ContextKeyOriginalModel, tc.model)
			info := &relaycommon.RelayInfo{Request: tc.request, OriginModelName: tc.model, RelayMode: tc.relayMode, RequestURLPath: tc.path}

			apiErr := tc.relay(c, info)

			require.NotNil(t, apiErr)
			assert.Equal(t, tc.status, apiErr.StatusCode)
			assert.Equal(t, tc.code, apiErr.GetErrorCode())
			assert.Equal(t, tc.message, apiErr.Error())
			assert.True(t, types.IsSkipRetryError(apiErr))
			assert.Equal(t, "non_retryable_error", service.DecideRelayRetry(c, apiErr, 3).Reason)
			assert.False(t, service.ShouldDisableChannel(apiErr))
		})
	}
}
