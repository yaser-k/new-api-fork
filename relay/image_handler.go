package relay

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/relay/channel/openai"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/relay/requestplugin"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/billing_setting"
	"github.com/QuantumNous/new-api/setting/model_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"

	"github.com/MoeForge/moego/ojson"
	"github.com/gin-gonic/gin"
)

// outboundImageCounter is an image adaptor whose upstream body carries the
// image count in a member other than n. OutboundImageCount reads the count
// from that body, nil when the member is absent.
type outboundImageCounter interface {
	OutboundImageCount(body []byte) (*uint, error)
}

func ImageHelper(c *gin.Context, info *relaycommon.RelayInfo) (newAPIError *types.NewAPIError) {
	info.InitChannelMeta(c)
	info.BillingImageCount = nil
	info.ImageRequestCount = 0

	imageReq, ok := info.Request.(*dto.ImageRequest)
	if !ok {
		return types.NewErrorWithStatusCode(fmt.Errorf("invalid request type, expected dto.ImageRequest, got %T", info.Request), types.ErrorCodeInvalidRequest, http.StatusBadRequest, types.ErrOptionWithSkipRetry())
	}

	request, err := common.DeepCopy(imageReq)
	if err != nil {
		return types.NewError(fmt.Errorf("failed to copy request to ImageRequest: %w", err), types.ErrorCodeInvalidRequest, types.ErrOptionWithSkipRetry())
	}

	err = helper.ModelMappedHelper(c, info, request)
	if err != nil {
		return types.NewError(err, types.ErrorCodeChannelModelMappedError, types.ErrOptionWithSkipRetry())
	}

	adaptor := GetAdaptor(info.ApiType)
	if adaptor == nil {
		return types.NewError(fmt.Errorf("invalid api type: %d", info.ApiType), types.ErrorCodeInvalidApiType, types.ErrOptionWithSkipRetry())
	}
	adaptor.Init(info)
	imageCount, err := request.ImageCount(false)
	if err != nil {
		return types.NewErrorWithStatusCode(err, types.ErrorCodeInvalidRequest, http.StatusBadRequest, types.ErrOptionWithSkipRetry())
	}

	var requestBody io.Reader
	var jsonData []byte
	var outbound struct {
		N *uint `json:"n"`
	}
	validateQuantity := false

	if model_setting.GetGlobalSettings().PassThroughRequestEnabled || info.ChannelSetting.PassThroughBodyEnabled {
		storage, err := common.GetBodyStorage(c)
		if err != nil {
			return types.NewErrorWithStatusCode(err, types.ErrorCodeReadRequestBodyFailed, http.StatusBadRequest, types.ErrOptionWithSkipRetry())
		}
		if newAPIError = requestplugin.PassThrough(c, info, storage); newAPIError != nil {
			return newAPIError
		}
		if !strings.Contains(c.Request.Header.Get("Content-Type"), "multipart/form-data") {
			counter, countsOwnMember := adaptor.(outboundImageCounter)
			switch {
			case countsOwnMember:
				// The adaptor sends the count in its own member, which only
				// it can read, so it reads the whole body.
				var raw []byte
				raw, err = storage.Bytes()
				if err == nil {
					err = common.Unmarshal(raw, &outbound)
				}
				if err == nil {
					outbound.N, err = counter.OutboundImageCount(raw)
				}
			case storage.IsDisk():
				reader, readErr := storage.NewReader()
				if readErr != nil {
					return types.NewErrorWithStatusCode(readErr, types.ErrorCodeReadRequestBodyFailed, http.StatusBadRequest, types.ErrOptionWithSkipRetry())
				}
				err = common.DecodeJsonBody(reader, &outbound)
				_ = reader.Close()
			default:
				var raw []byte
				raw, err = storage.Bytes()
				if err == nil {
					err = common.Unmarshal(raw, &outbound)
				}
			}
			if err != nil {
				return types.NewErrorWithStatusCode(fmt.Errorf("invalid image billing parameters: %w", err), types.ErrorCodeInvalidRequest, http.StatusBadRequest, types.ErrOptionWithSkipRetry())
			}
			validateQuantity = true
			if common.DebugEnabled {
				if raw, readErr := storage.Bytes(); readErr == nil {
					logger.LogDebug(c, "image request body: %s", raw)
				}
			}
		}
		requestBody = common.NewReplayableBodyReader(storage)
	} else {
		convertedRequest, err := adaptor.ConvertImageRequest(c, info, *request)
		if err != nil {
			// An adaptor that already classified its rejection (status code
			// and retry policy) keeps that classification instead of being
			// downgraded to a retryable conversion failure.
			var apiErr *types.NewAPIError
			if errors.As(err, &apiErr) {
				return apiErr
			}
			return newConvertRequestFailedError(c, info, err)
		}
		relaycommon.AppendRequestConversionFromRequest(info, convertedRequest)

		switch convertedRequest.(type) {
		case *bytes.Buffer:
			if newAPIError = requestplugin.PassThrough(c, info, nil); newAPIError != nil {
				return newAPIError
			}
			requestBody = convertedRequest.(io.Reader)
		default:
			jsonData, err = common.Marshal(convertedRequest)
			if err != nil {
				return types.NewError(err, types.ErrorCodeConvertRequestFailed, types.ErrOptionWithSkipRetry())
			}

			if jsonData, newAPIError = requestplugin.Outbound(c, info, jsonData); newAPIError != nil {
				return newAPIError
			}
			// apply param override
			if len(info.ParamOverride) > 0 {
				jsonData, err = relaycommon.ApplyParamOverrideWithRelayInfo(jsonData, info)
				if err != nil {
					return newAPIErrorFromParamOverride(err)
				}
			}
			if newAPIError = requestplugin.Egress(c, info, jsonData); newAPIError != nil {
				return newAPIError
			}

		}
	}
	if jsonData != nil {
		// This is a different trust boundary from ingress: channel overrides
		// and request plugins can change the quantity actually submitted, in
		// n or in the member the adaptor sends it in.
		err := common.Unmarshal(jsonData, &outbound)
		if counter, ok := adaptor.(outboundImageCounter); ok && err == nil {
			outbound.N, err = counter.OutboundImageCount(jsonData)
		}
		if err != nil {
			return types.NewErrorWithStatusCode(fmt.Errorf("invalid image billing parameters: %w", err), types.ErrorCodeInvalidRequest, http.StatusBadRequest, types.ErrOptionWithSkipRetry())
		}
		validateQuantity = true
	}
	if validateQuantity {
		// Validate the count in the body sent upstream, including channel overrides.
		quantityRequest := dto.ImageRequest{N: outbound.N}
		if quantityRequest.N == nil {
			quantityRequest.N = common.GetPointer(uint(imageCount))
		}
		imageCount, err = quantityRequest.ImageCount(false)
		if err != nil {
			return types.NewErrorWithStatusCode(err, types.ErrorCodeInvalidRequest, http.StatusBadRequest, types.ErrOptionWithSkipRetry())
		}
	}
	if jsonData != nil {
		logger.LogDebug(c, "image request body: %s", jsonData)
		body, closer, err := relaycommon.NewOutboundJSONBody(jsonData)
		if err != nil {
			return types.NewError(err, types.ErrorCodeConvertRequestFailed, types.ErrOptionWithSkipRetry())
		}
		defer closer.Close()
		requestBody = body
	}
	// Price what is actually sent upstream: channel overrides and
	// pass-through bodies can change it. A body without a field keeps the
	// client's value.
	selection := imagePriceSelection{
		Size:       request.Size,
		Quality:    request.Quality,
		Style:      ojson.ParseBytes(request.Style).String(),
		InputImage: info.RelayMode == relayconstant.RelayModeImagesEdits || imageInputPresent(ojson.ParseBytes(request.Image)) || imageInputPresent(ojson.ParseBytes(request.Images)),
	}
	if jsonData != nil {
		for field, target := range map[string]*string{"size": &selection.Size, "quality": &selection.Quality, "style": &selection.Style} {
			if value := ojson.GetBytes(jsonData, field); value.Exists() {
				*target = value.String()
			}
		}
		selection.InputImage = selection.InputImage || imageInputPresent(ojson.GetBytes(jsonData, "image")) || imageInputPresent(ojson.GetBytes(jsonData, "images"))
	}
	// Key parts selected by a member the administrator names read that
	// member from the body sent upstream: the converted JSON, the form of a
	// multipart request, or the client's own JSON passed through.
	priceModel, _, _ := strings.Cut(info.GetBillingModelName(), imagePriceKeySeparator)
	selectors := billing_setting.GetImagePriceMembers(priceModel)
	if len(selectors) > 0 {
		selection.Members = make(map[string]string, len(selectors))
		requestJSON, _ := common.Marshal(request)
		for _, selector := range selectors {
			member := selector.Member
			var value ojson.Result
			switch {
			case jsonData != nil:
				value = ojson.GetBytes(jsonData, member)
			case c.Request.PostForm.Has(member):
				selection.Members[member] = c.Request.PostForm.Get(member)
				continue
			case request.Extra[member] != nil:
				value = ojson.ParseBytes(request.Extra[member])
			default:
				value = ojson.GetBytes(requestJSON, member)
			}
			if value.Exists() && value.Type != ojson.Null {
				selection.Members[member] = value.String()
			}
		}
	}
	// A model that prices its edits route apart (<model>#EDITS) has an
	// input image billed there; a generations request carrying one would be
	// billed the generations price for what the upstream may bill as an edit.
	if info.RelayMode != relayconstant.RelayModeImagesEdits && selection.InputImage &&
		helper.HasPriceOrRatioEntry(info.GetBillingModelName()+imagePriceKeySeparator+helper.ImageEditsPriceKey) {
		return types.NewErrorWithStatusCode(fmt.Errorf("model %s prices image edits apart from generations; send a request with an input image to /v1/images/edits", info.GetBillingModelName()), types.ErrorCodeModelPriceError, http.StatusBadRequest, types.ErrOptionWithSkipRetry())
	}
	price, keyed, priceErr := resolveImageKeyPrice(info.GetBillingModelName(), info.PriceData.UsePrice, selection, selectors)
	if priceErr != nil {
		return types.NewErrorWithStatusCode(priceErr, types.ErrorCodeModelPriceError, http.StatusBadRequest, types.ErrOptionWithSkipRetry())
	}
	if keyed {
		info.PriceData.ModelPrice = price
	}
	if billingErr := service.PrepareImageBillingForRequest(c, info, imageCount); billingErr != nil {
		return billingErr
	}

	statusCodeMappingStr := c.GetString("status_code_mapping")

	resp, err := adaptor.DoRequest(c, info, requestBody)
	if err != nil {
		return types.NewOpenAIError(err, types.ErrorCodeDoRequestFailed, http.StatusInternalServerError)
	}
	var httpResp *http.Response
	if resp != nil {
		httpResp = resp.(*http.Response)
		info.IsStream = info.IsStream || strings.HasPrefix(httpResp.Header.Get("Content-Type"), "text/event-stream")
		if httpResp.StatusCode != http.StatusOK {
			if httpResp.StatusCode == http.StatusCreated && info.ApiType == constant.APITypeReplicate {
				// replicate channel returns 201 Created when using Prefer: wait, treat it as success.
				httpResp.StatusCode = http.StatusOK
			} else {
				newAPIError = service.RelayErrorHandler(c.Request.Context(), httpResp, false)
				// reset status code 重置状态码
				service.ResetStatusCode(newAPIError, statusCodeMappingStr)
				return newAPIError
			}
		}
	}

	usage, newAPIError := adaptor.DoResponse(c, httpResp, info)
	if newAPIError != nil {
		// reset status code 重置状态码
		service.ResetStatusCode(newAPIError, statusCodeMappingStr)
		// The upstream completed and billed an image the gateway could not
		// deliver: the client gets the error, and the request still settles
		// as the upstream billed it.
		if billed, ok := usage.(*dto.Usage); !ok || billed == nil || !errors.Is(newAPIError, openai.ErrGeneratedImageUndelivered) {
			return newAPIError
		}
	}

	// The log content shows the settled count: the count the handler derived
	// from the upstream response when it did, otherwise the reserved quantity.
	imageN := info.RequestedImageCount()
	if info.BillingImageCount != nil {
		imageN = *info.BillingImageCount
	} else if count, ok := info.PriceData.OtherRatios()["n"]; ok && info.PriceData.UsePrice && count >= 1 && count <= dto.MaxImageN {
		imageN = common.QuotaRound(count)
	}

	if usage.(*dto.Usage).TotalTokens == 0 {
		usage.(*dto.Usage).TotalTokens = 1
	}
	if usage.(*dto.Usage).PromptTokens == 0 {
		usage.(*dto.Usage).PromptTokens = 1
	}

	quality := request.Quality
	if quality == "" {
		quality = "standard"
	}

	var logContent []*common.Message

	if len(request.Size) > 0 {
		logContent = append(logContent, common.NewMessage("Size {{size}}", map[string]any{"size": request.Size}))
	}
	if len(quality) > 0 {
		logContent = append(logContent, common.NewMessage("Quality {{quality}}", map[string]any{"quality": quality}))
	}
	if imageN > 0 {
		logContent = append(logContent, common.NewMessage("Image count {{count}}", map[string]any{"count": imageN}))
	}

	service.PostTextConsumeQuota(c, info, usage.(*dto.Usage), logContent)
	return newAPIError
}

// imagePriceKeySeparator joins a model's billing name and an image price key
// in the per-call price table. A key is a set of parts joined by "+", in any
// order, each part the request value it stands for in upper case:
// "image-model#1024X1024" prices that model's 1024x1024 images,
// "image-model#LOW" its low quality ones and "image-model#2048X2048+LOW" the
// two together. A request is priced by the key whose parts are exactly what
// it selects, and by the model's own per-call price when it selects none.
//
// Each part is selected by one request member:
//   - a size, in pixels (1024X1024), as a tier (0.5K, 1K, 2K, 4K) or in
//     megapixels (2MP), by size;
//   - a quality (LOW, MEDIUM, HIGH, STANDARD, HD) by quality;
//   - a part billing_setting.ImagePriceMembersOption lists for the model by
//     the member and value it names there, e.g. FAST by "speed=fast";
//   - any other part, such as VECTOR_ILLUSTRATION, by style.
//
// FAST, whose member the gateway does not know, must be listed: until it is,
// every request for the model is refused. OVER_<N>PX is no part of a key but
// a surcharge of its own row, added to the price of every image of more than
// N pixels; a request whose size does not tell whether it has, such as a
// tier, auto or none, is refused.
//
// A model whose edits are priced apart bills its edits route by
// "image-model#EDITS" (helper.ImageEditsPriceKey), and that route's keys
// follow it: "image-model#EDITS#1024X1024".
const imagePriceKeySeparator = "#"

var (
	imageSizePriceKey      = regexp.MustCompile(`^(\d+X\d+|\d+(\.\d+)?K|\d+(\.\d+)?MP)$`)
	imageQualityPriceKeys  = []string{"LOW", "MEDIUM", "HIGH", "STANDARD", "HD"}
	imageSurchargePriceKey = regexp.MustCompile(`^OVER_(\d+)PX$`)
	// imageModifierPriceKeys are parts that are no style but are selected
	// by a member the gateway does not know.
	imageModifierPriceKeys = []string{"FAST"}
)

// imagePriceSelection is what an outbound image request selects among a
// model's keyed prices. Members holds the members configured key parts are
// selected by, as sent.
type imagePriceSelection struct {
	Size, Quality, Style string
	InputImage           bool
	Members              map[string]string
}

// imageInputPresent reports whether a request field carries an input image.
func imageInputPresent(value ojson.Result) bool {
	if !value.Exists() || value.Type == ojson.Null {
		return false
	}
	if value.IsArray() {
		return len(value.Array()) > 0
	}
	return value.String() != "" || value.IsObject()
}

// resolveImageKeyPrice returns the per-image price of a model that has keyed
// image prices (see imagePriceKeySeparator) for what the outbound request
// selects; keyed is false when the model has none, so its price applies as
// before. Keyed prices need a per-call price of the model's own. A kind of
// part the model prices and the request names must have a rate, alone or
// combined with the other parts the request selects; a kind the model does
// not price is ignored. The request is refused before the upstream is called
// when that rate is missing, when the model prices a part no request member
// is configured to select, and when a surcharge's size threshold cannot be
// told from the request's size.
func resolveImageKeyPrice(billingModel string, usePrice bool, selection imagePriceSelection, selectors map[string]billing_setting.ImagePriceMember) (price float64, keyed bool, err error) {
	prefix := billingModel + imagePriceKeySeparator
	rows := make(map[string]float64)
	surcharges := make(map[int64]float64)
	var pricesSize, pricesQuality, pricesStyle bool
	pricedSelectors := make(map[string]bool)
	var unselectable []string
	for name, rowPrice := range ratio_setting.GetModelPriceCopy() {
		key, found := strings.CutPrefix(name, prefix)
		// The edits route's rows (EDITS, EDITS#<KEY>) price another route.
		if !found || key == "" || key == helper.ImageEditsPriceKey || strings.HasPrefix(key, helper.ImageEditsPriceKey+imagePriceKeySeparator) {
			continue
		}
		if match := imageSurchargePriceKey.FindStringSubmatch(key); match != nil {
			if threshold, parseErr := strconv.ParseInt(match[1], 10, 64); parseErr == nil {
				surcharges[threshold] = rowPrice
				continue
			}
		}
		parts := strings.Split(key, "+")
		for _, part := range parts {
			_, configured := selectors[part]
			switch {
			case configured:
				pricedSelectors[part] = true
			case imageSizePriceKey.MatchString(part):
				pricesSize = true
			case slices.Contains(imageQualityPriceKeys, part):
				pricesQuality = true
			case slices.Contains(imageModifierPriceKeys, part):
				if !slices.Contains(unselectable, part) {
					unselectable = append(unselectable, part)
				}
			default:
				pricesStyle = true
			}
		}
		slices.Sort(parts)
		rows[strings.Join(parts, "+")] = rowPrice
	}
	if len(rows) == 0 && len(surcharges) == 0 {
		return 0, false, nil
	}
	own, hasOwn := ratio_setting.GetModelPrice(billingModel, false)
	if !usePrice || !hasOwn {
		return 0, true, fmt.Errorf("model %s has keyed image prices but no per-call price of its own; set a per-call price for %s, the price of a request that selects no key", billingModel, billingModel)
	}
	if len(unselectable) > 0 {
		slices.Sort(unselectable)
		return 0, true, fmt.Errorf("model %s has image prices for %s, which no request member is configured to select; name the member in %s", billingModel, strings.Join(unselectable, ", "), billing_setting.ImagePriceMembersOption)
	}

	var selected []string
	for _, kind := range []struct {
		priced bool
		value  string
	}{{pricesSize, selection.Size}, {pricesQuality, selection.Quality}, {pricesStyle, selection.Style}} {
		if value := strings.ToUpper(strings.TrimSpace(kind.value)); kind.priced && value != "" {
			selected = append(selected, value)
		}
	}
	configuredParts := slices.Sorted(maps.Keys(pricedSelectors))
	for _, part := range configuredParts {
		selector := selectors[part]
		if sent, found := selection.Members[selector.Member]; found && strings.EqualFold(strings.TrimSpace(sent), selector.Value) {
			selected = append(selected, part)
		}
	}
	price = own
	if len(selected) > 0 {
		key := slices.Sorted(slices.Values(selected))
		rowPrice, found := rows[strings.Join(key, "+")]
		if !found {
			separately := len(selected) > 1
			for _, part := range selected {
				if _, alone := rows[part]; !alone {
					separately = false
				}
			}
			if separately {
				return 0, true, fmt.Errorf("model %s prices image %s separately; set a price for %s", billingModel, strings.Join(selected, " and "), strings.Join(selected, "+"))
			}
			return 0, true, fmt.Errorf("model %s has no image price for %s", billingModel, strings.Join(selected, "+"))
		}
		price = rowPrice
	}

	if len(surcharges) > 0 {
		var fewest, most int64
		size := strings.ToUpper(strings.TrimSpace(selection.Size))
		// Sides of up to 2^32-1 pixels and up to a million megapixels keep
		// the products inside int64.
		if width, height, isPixels := strings.Cut(size, "X"); isPixels {
			w, wErr := strconv.ParseUint(width, 10, 32)
			h, hErr := strconv.ParseUint(height, 10, 32)
			if wErr == nil && hErr == nil {
				fewest, most = int64(w*h), int64(w*h)
			}
		} else if megapixels, isMegapixels := strings.CutSuffix(size, "MP"); isMegapixels {
			// A megapixel is a million pixels or 2^20 of them.
			if count, parseErr := strconv.ParseFloat(megapixels, 64); parseErr == nil && count > 0 && count <= 1e6 {
				fewest, most = int64(count*1e6), int64(count*(1<<20))
			}
		}
		for _, threshold := range slices.Sorted(maps.Keys(surcharges)) {
			switch {
			case fewest > threshold:
				price += surcharges[threshold]
			case most > 0 && most <= threshold:
			default:
				return 0, true, fmt.Errorf("model %s adds OVER_%dPX to images of more than %d pixels; name the size as WIDTHxHEIGHT so that the gateway can tell", billingModel, threshold, threshold)
			}
		}
	}
	return price, true, nil
}
