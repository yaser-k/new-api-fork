package openai

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/logger"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"

	"github.com/MoeForge/moego/ojson"
	"github.com/gin-gonic/gin"
)

// OpenaiImageHandler handles non-streaming OpenAI image responses
// (generations/edits), returning the parsed usage for billing.
func OpenaiImageHandler(c *gin.Context, info *relaycommon.RelayInfo, resp *http.Response) (*dto.Usage, *types.NewAPIError) {
	defer service.CloseResponseBodyGracefully(resp)

	responseBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, types.NewOpenAIError(err, types.ErrorCodeReadResponseBodyFailed, http.StatusInternalServerError)
	}

	var usageResp dto.SimpleResponse
	err = common.Unmarshal(responseBody, &usageResp)
	if err != nil {
		return nil, types.NewOpenAIError(err, types.ErrorCodeBadResponseBody, http.StatusInternalServerError)
	}

	if oaiError := usageResp.GetOpenAIError(); oaiError != nil && oaiError.Type != "" {
		return nil, types.WithOpenAIError(*oaiError, resp.StatusCode)
	}

	info.UpdateImageCount(openaiImageResponseCount(responseBody))
	normalizeOpenAIUsage(&usageResp.Usage)
	applyUsagePostProcessing(info, &usageResp.Usage, responseBody)
	attributeOpenAIImageOutputTokens(info, &usageResp.Usage)

	if !openaiImageAnswerRebuilt(info) {
		// 写入新的 response body
		service.IOCopyBytesGracefully(c, resp, responseBody)
		return &usageResp.Usage, nil
	}
	rebuilt, rebuildErr := rebuildOpenAIImageResponse(c, responseBody)
	if rebuildErr != nil {
		return &usageResp.Usage, rebuildErr
	}
	// The rebuilt answer carries no upstream header: only its own type and
	// length. The upstream request id is still recorded for the logs.
	service.ShouldCopyUpstreamHeader(c, common.RequestIdKey, resp.Header.Values(common.RequestIdKey))
	c.Writer.Header().Set("Content-Type", "application/json")
	service.IOCopyBytesGracefully(c, nil, rebuilt)
	return &usageResp.Usage, nil
}

// ErrGeneratedImageUndelivered marks an image answer that the upstream
// completed, and billed, but that the gateway could not hand to the client.
// A handler returns it together with the answer's usage so that the request
// is settled as the upstream billed it while the client receives an error.
var ErrGeneratedImageUndelivered = errors.New("the upstream generated the image, but the gateway could not fetch it")

// openaiImageAnswerRebuilt reports whether an image answer reaches the client
// rebuilt from the OpenAI Images fields alone, with every image as b64_json,
// so that fields, headers and image links of the upstream's own never do:
// answers of OpenAI channels are; answers of every other channel type are
// forwarded as they came.
func openaiImageAnswerRebuilt(info *relaycommon.RelayInfo) bool {
	return info.HasChannelMeta() && info.ChannelType == constant.ChannelTypeOpenAI
}

// rebuildOpenAIImageResponse rebuilds an OpenAI Images answer from the OpenAI
// Images fields alone (created, data, background, output_format, quality,
// size, usage; per image revised_prompt and b64_json), leaving out the fields
// the upstream adds of its own. Every image is b64_json and the images keep
// the answer's order: images the upstream returned as a url are fetched in
// their place, except that an upstream that splits each image into a url
// entry and a b64_json entry, so that the b64_json entries alone make up the
// billed count (openaiImageResponseCount), keeps those and its urls are not
// fetched. A client that asked for url receives b64_json too: an image link
// is the upstream's own. An answer without output_format gets the one its
// images share (openaiImageFormat), which is where an upstream's per-image
// media_type ends up.
func rebuildOpenAIImageResponse(c *gin.Context, responseBody []byte) ([]byte, *types.NewAPIError) {
	billed := openaiImageResponseCount(responseBody)
	// The results share memory with responseBody, which stays unchanged
	// here, so multi-MB b64_json payloads are written without copying.
	type inlineImage struct {
		entry ojson.Result
		b64   string
	}
	entries := ojson.GetBytesNoCopy(responseBody, "data").Array()
	var b64Images int64
	for _, entry := range entries {
		if openaiImageDataHasField(entry, "b64_json") {
			b64Images++
		}
	}
	// url-only entries are the split duplicates of b64_json entries when
	// those already make up the billed count; otherwise each is an image of
	// its own and is fetched in its place.
	skipURLOnly := b64Images >= billed
	var images []inlineImage
	for _, entry := range entries {
		image := inlineImage{entry: entry}
		switch {
		case openaiImageDataHasField(entry, "b64_json"):
			image.b64 = entry.Get("b64_json").Raw
		case !openaiImageDataHasField(entry, "url") || skipURLOnly:
			continue
		default:
			encoded, err := fetchOpenAIImageBase64(c.Request.Context(), entry.Get("url").String())
			if err != nil {
				// The url is the upstream's own link: keep it out of the
				// client's error and of the log line.
				logger.LogError(c, common.LogText("inline image fetch failed: %s", common.MaskSensitiveInfo(err.Error())))
				return nil, types.NewErrorWithStatusCode(ErrGeneratedImageUndelivered, types.ErrorCodeBadResponse, http.StatusBadGateway, types.ErrOptionWithSkipRetry())
			}
			image.b64 = strconv.Quote(encoded)
		}
		images = append(images, image)
	}

	created := ojson.GetBytesNoCopy(responseBody, "created").Int()
	if created == 0 {
		created = time.Now().Unix()
	}
	var out bytes.Buffer
	out.WriteString(`{"created":`)
	out.WriteString(strconv.FormatInt(created, 10))
	out.WriteString(`,"data":[`)
	// sharedFormat is the format every image has, or empty.
	sharedFormat := ""
	for index, image := range images {
		format := openaiImageFormat(image.entry, image.b64)
		if index == 0 {
			sharedFormat = format
		} else {
			out.WriteByte(',')
			if format != sharedFormat {
				sharedFormat = ""
			}
		}
		out.WriteByte('{')
		if openaiImageDataHasField(image.entry, "revised_prompt") {
			out.WriteString(`"revised_prompt":`)
			out.WriteString(image.entry.Get("revised_prompt").Raw)
			out.WriteByte(',')
		}
		// b64_json goes last, after the small fields.
		out.WriteString(`"b64_json":`)
		out.WriteString(image.b64)
		out.WriteByte('}')
	}
	out.WriteByte(']')
	for _, field := range []string{"background", "output_format", "quality", "size", "usage"} {
		value := ojson.GetBytesNoCopy(responseBody, field)
		if !value.Exists() {
			if field == "output_format" && sharedFormat != "" {
				out.WriteString(`,"output_format":`)
				out.WriteString(strconv.Quote(sharedFormat))
			}
			continue
		}
		out.WriteString(`,"` + field + `":`)
		out.WriteString(value.Raw)
	}
	out.WriteByte('}')
	return out.Bytes(), nil
}

// openaiImageFormat names the OpenAI output_format (png, jpeg or webp) of one
// image: by the leading bytes of its b64Raw, the JSON string of its Base64,
// and otherwise by the media_type an upstream may give the image. It is empty
// when neither says.
func openaiImageFormat(image ojson.Result, b64Raw string) string {
	// 16 Base64 characters decode to the 12 bytes a WebP header needs. A JSON
	// string may escape "/" as "\/", so the escapes are dropped first.
	prefix := strings.ReplaceAll(strings.TrimPrefix(b64Raw[:min(len(b64Raw), 40)], `"`), `\`, "")
	if len(prefix) >= 16 {
		if head, err := base64.StdEncoding.DecodeString(prefix[:16]); err == nil {
			switch {
			case bytes.HasPrefix(head, []byte("\x89PNG\r\n\x1a\n")):
				return "png"
			case bytes.HasPrefix(head, []byte{0xFF, 0xD8, 0xFF}):
				return "jpeg"
			case len(head) >= 12 && bytes.HasPrefix(head, []byte("RIFF")) && string(head[8:12]) == "WEBP":
				return "webp"
			}
		}
	}
	switch strings.ToLower(strings.TrimSpace(image.Get("media_type").String())) {
	case "image/png":
		return "png"
	case "image/jpeg", "image/jpg":
		return "jpeg"
	case "image/webp":
		return "webp"
	}
	return ""
}

// openaiImageFetchTimeout bounds one image download; a client that leaves
// ends it sooner.
const openaiImageFetchTimeout = 60 * time.Second

// fetchOpenAIImageBase64 returns one generated image Base64-encoded. A
// data:image URL is decoded. Any other link is downloaded over the
// SSRF-protected client without credentials, bounded by MAX_FILE_DOWNLOAD_MB,
// openaiImageFetchTimeout and the client's request. The content must be an
// image, by its bytes or by its Content-Type. The errors never carry the
// link, which is the upstream's own.
func fetchOpenAIImageBase64(ctx context.Context, imageURL string) (string, error) {
	limit := int64(constant.MaxFileDownloadMB) << 20
	if len(imageURL) > 5 && strings.EqualFold(imageURL[:5], "data:") {
		meta, payload, found := strings.Cut(imageURL[5:], ",")
		mediaType, isBase64 := strings.CutSuffix(strings.ToLower(meta), ";base64")
		if !found || !strings.HasPrefix(mediaType, "image/") {
			return "", errors.New("data URL is not an image")
		}
		var data []byte
		var err error
		if isBase64 {
			data, err = base64.StdEncoding.DecodeString(payload)
			if err != nil {
				data, err = base64.RawStdEncoding.DecodeString(strings.TrimRight(payload, "="))
			}
		} else {
			var text string
			text, err = url.PathUnescape(payload)
			data = []byte(text)
		}
		if err != nil {
			return "", errors.New("data URL does not decode")
		}
		if len(data) == 0 || int64(len(data)) > limit {
			return "", fmt.Errorf("data URL image is empty or exceeds %d MB", constant.MaxFileDownloadMB)
		}
		return base64.StdEncoding.EncodeToString(data), nil
	}
	if err := service.ValidateSSRFProtectedFetchURL(imageURL); err != nil {
		return "", fmt.Errorf("image link rejected: %w", err)
	}
	ctx, cancel := context.WithTimeout(ctx, openaiImageFetchTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, imageURL, nil)
	if err != nil {
		return "", errors.New("image link is not a valid URL")
	}
	resp, err := service.GetSSRFProtectedHTTPClient().Do(req)
	if err != nil {
		var urlErr *url.Error
		if errors.As(err, &urlErr) {
			err = urlErr.Err
		}
		return "", fmt.Errorf("image download failed: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("image download returned status %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		var urlErr *url.Error
		if errors.As(err, &urlErr) {
			err = urlErr.Err
		}
		return "", fmt.Errorf("read image download: %w", err)
	}
	if int64(len(data)) > limit {
		return "", fmt.Errorf("image download exceeds %d MB", constant.MaxFileDownloadMB)
	}
	if len(data) == 0 {
		return "", errors.New("image download is empty")
	}
	if !strings.HasPrefix(http.DetectContentType(data), "image/") &&
		!strings.HasPrefix(strings.ToLower(resp.Header.Get("Content-Type")), "image/") {
		return "", errors.New("image download is not an image")
	}
	return base64.StdEncoding.EncodeToString(data), nil
}

// attributeOpenAIImageOutputTokens counts the output tokens of an OpenAI
// Images answer from an OpenAI channel as image output when the upstream gives
// no output breakdown: the Images API reports the generated image as
// output_tokens, and an answer that also emits text says so in
// output_tokens_details. Billing expressions then price them with img_o; an
// expression without img_o keeps pricing them as c.
func attributeOpenAIImageOutputTokens(info *relaycommon.RelayInfo, usage *dto.Usage) {
	if usage == nil || !info.HasChannelMeta() || info.ChannelType != constant.ChannelTypeOpenAI {
		return
	}
	if usage.OutputTokensDetails != nil || usage.CompletionTokenDetails.ImageTokens != 0 || usage.OutputTokens <= 0 {
		return
	}
	usage.CompletionTokenDetails.ImageTokens = usage.OutputTokens
}

// openaiImageResponseCount counts billable images in an OpenAI-format image
// response body. An object-shaped data is one image when it carries url or
// b64_json. For arrays the count is the larger of the url-bearing and the
// b64_json-bearing entry counts: a standard response uses one response_format
// so this equals the entry count, an upstream that splits one image into a url
// entry and a b64_json entry bills once, and entries without any image payload
// bill nothing. A zero result leaves the requested quantity in place because
// UpdateImageCount ignores non-positive counts.
func openaiImageResponseCount(responseBody []byte) int64 {
	data := ojson.GetBytesNoCopy(responseBody, "data")
	if data.IsObject() {
		if openaiImageDataHasField(data, "url") || openaiImageDataHasField(data, "b64_json") {
			return 1
		}
		return 0
	}
	if !data.IsArray() {
		return 0
	}
	var urls, b64s int64
	data.ForEach(func(_, item ojson.Result) bool {
		if openaiImageDataHasField(item, "url") {
			urls++
		}
		if openaiImageDataHasField(item, "b64_json") {
			b64s++
		}
		return true
	})
	return max(urls, b64s)
}

// openaiImageDataHasField reports whether an image data entry carries a
// non-empty string value for field.
func openaiImageDataHasField(item ojson.Result, field string) bool {
	value := item.Get(field)
	return value.Type == ojson.String && value.Raw != `""`
}

// normalizeOpenAIUsage maps the OpenAI Images usage shape (input_tokens /
// output_tokens / input_tokens_details / output_tokens_details) onto the
// canonical prompt/completion fields. It is used only on the OpenAI image
// relay paths (generations/edits, streaming and non-streaming): the image
// API never returns prompt_tokens / completion_tokens, so the overwrite (=)
// semantics here are equivalent to the previous additive (+=) behavior while
// avoiding any future double-counting if both field sets are ever populated.
// Do not reuse this on chat/embedding paths without revisiting the overwrite
// semantics.
func normalizeOpenAIUsage(usage *dto.Usage) {
	if usage == nil {
		return
	}
	if usage.InputTokens != 0 {
		usage.PromptTokens = usage.InputTokens
	}
	if usage.OutputTokens != 0 {
		usage.CompletionTokens = usage.OutputTokens
	}
	if usage.InputTokensDetails != nil {
		usage.PromptTokensDetails = usage.InputTokensDetails.Clone()
	}
	if usage.OutputTokensDetails != nil {
		usage.CompletionTokenDetails = *usage.OutputTokensDetails
	}
	if usage.TotalTokens == 0 {
		usage.TotalTokens = usage.PromptTokens + usage.CompletionTokens
	}
}

func OpenaiImageStreamHandler(c *gin.Context, info *relaycommon.RelayInfo, resp *http.Response) (*dto.Usage, *types.NewAPIError) {
	if resp == nil || resp.Body == nil {
		logger.LogError(c, common.LogText("invalid image stream response"))
		return nil, types.NewOpenAIError(fmt.Errorf("invalid response"), types.ErrorCodeBadResponse, http.StatusInternalServerError)
	}

	contentType := strings.ToLower(resp.Header.Get("Content-Type"))
	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		return OpenaiImageHandler(c, info, resp)
	}
	if !strings.Contains(contentType, "text/event-stream") {
		return openaiImageJSONAsStreamHandler(c, info, resp)
	}
	// Reuse the shared streaming engine (helper.StreamScannerHandler) so the
	// image streaming path gets the same ping keepalive, streaming-timeout
	// watchdog, client-disconnect detection, panic recovery and goroutine
	// cleanup as every other relay stream. The scanner delivers only the
	// "data:" payload, so the SSE "event:" line is rebuilt from the JSON "type"
	// field (real OpenAI image events keep event == type).
	usage := &dto.Usage{}
	var lastStreamData []byte
	var completedImages int64
	var inlineErr *types.NewAPIError
	rebuildEvents := openaiImageAnswerRebuilt(info)

	helper.StreamScannerHandler(c, resp, info, func(data string, sr *helper.StreamResult) {
		raw := common.StringToByteSlice(data)
		lastStreamData = raw
		if isOpenAIImageStreamErrorEvent(raw) {
			// Record the error as a soft error; the scanner drives the final
			// EndReason. HasErrors() flags the failure for logging/handling.
			sr.Error(fmt.Errorf("%s", extractOpenAIImageStreamErrorMessage(raw)))
		}
		var chunk struct {
			Type  string    `json:"type"`
			Usage dto.Usage `json:"usage"`
		}
		if err := common.Unmarshal(raw, &chunk); err == nil {
			normalizeOpenAIUsage(&chunk.Usage)
			if service.ValidUsage(&chunk.Usage) {
				usage = &chunk.Usage
			}
			if chunk.Type == "image_generation.completed" || chunk.Type == "image_edit.completed" {
				completedImages++
			}
		}
		if rebuildEvents {
			rebuilt, err := rebuildOpenAIImageStreamEvent(c, raw)
			if err != nil {
				inlineErr = err
				sr.Stop(err)
				return
			}
			raw = rebuilt
		}
		if err := writeOpenaiImageStreamChunk(c, raw); err != nil {
			sr.Stop(err)
		}
	})

	// StreamScannerHandler consumes the upstream [DONE]; re-emit it so the
	// client still receives a terminal data: [DONE].
	if info.StreamStatus != nil && info.StreamStatus.EndReason == relaycommon.StreamEndReasonDone {
		helper.Done(c)
	}

	applyUsagePostProcessing(info, usage, lastStreamData)
	attributeOpenAIImageOutputTokens(info, usage)
	// Only trust completedImages when upstream finished the stream (done/eof).
	// On client-side aborts (client_gone, or handler_stop from a failed client
	// write) the counter undercounts what upstream actually generated and
	// charged, so keep the requested n — otherwise a client could pay for one
	// image by disconnecting right after the first completed event. The abort
	// guard only blocks lowering the charge: if completed events already
	// exceed the recorded n, bill the higher actual count regardless.
	if info.StreamStatus != nil {
		upstreamFinished := info.StreamStatus.EndReason == relaycommon.StreamEndReasonDone ||
			info.StreamStatus.EndReason == relaycommon.StreamEndReasonEOF
		if upstreamFinished || completedImages > int64(info.RequestedImageCount()) {
			info.UpdateImageCount(completedImages)
		}
	}
	if inlineErr != nil {
		return usage, inlineErr
	}
	return usage, nil
}

// openaiImageStreamEventFields are the OpenAI image stream event fields a
// rebuilt event keeps, in the order it writes them; the image comes last.
var openaiImageStreamEventFields = []string{"type", "created_at", "partial_image_index", "size", "quality", "background", "output_format", "usage", "error", "message"}

// rebuildOpenAIImageStreamEvent rebuilds a streamed image event from the
// OpenAI image stream fields alone, so fields the upstream adds of its own
// never reach the client. The image is the event's b64_json or url, or the
// first image of a data list an upstream nests in the event; an image sent
// only as a url is fetched into b64_json and no url is kept. An event without
// output_format gets its image's (openaiImageFormat).
func rebuildOpenAIImageStreamEvent(c *gin.Context, raw []byte) ([]byte, *types.NewAPIError) {
	event := ojson.Parse(string(raw))
	image := event
	if !openaiImageDataHasField(event, "b64_json") && !openaiImageDataHasField(event, "url") {
		for _, entry := range event.Get("data").Array() {
			if openaiImageDataHasField(entry, "b64_json") || openaiImageDataHasField(entry, "url") {
				image = entry
				break
			}
		}
	}
	b64 := ""
	switch {
	case openaiImageDataHasField(image, "b64_json"):
		b64 = image.Get("b64_json").Raw
	case openaiImageDataHasField(image, "url"):
		encoded, err := fetchOpenAIImageBase64(c.Request.Context(), image.Get("url").String())
		if err != nil {
			logger.LogError(c, common.LogText("inline image fetch failed: %s", common.MaskSensitiveInfo(err.Error())))
			return nil, types.NewErrorWithStatusCode(ErrGeneratedImageUndelivered, types.ErrorCodeBadResponse, http.StatusBadGateway, types.ErrOptionWithSkipRetry())
		}
		b64 = strconv.Quote(encoded)
	}
	var out bytes.Buffer
	out.WriteByte('{')
	write := func(name string, value string) {
		if out.Len() > 1 {
			out.WriteByte(',')
		}
		out.WriteString(strconv.Quote(name))
		out.WriteByte(':')
		out.WriteString(value)
	}
	for _, field := range openaiImageStreamEventFields {
		if value := event.Get(field); value.Exists() {
			write(field, value.Raw)
		} else if field == "output_format" && b64 != "" {
			if format := openaiImageFormat(image, b64); format != "" {
				write(field, strconv.Quote(format))
			}
		}
	}
	if openaiImageDataHasField(image, "revised_prompt") {
		write("revised_prompt", image.Get("revised_prompt").Raw)
	}
	if b64 != "" {
		write("b64_json", b64)
	}
	out.WriteByte('}')
	return out.Bytes(), nil
}

// writeOpenaiImageStreamChunk rebuilds the SSE frame for an image stream chunk:
// it emits an "event:" line derived from the JSON "type" field (when present)
// followed by the verbatim "data:" payload, mirroring helper.ResponseChunkData.
func writeOpenaiImageStreamChunk(c *gin.Context, data []byte) error {
	var payload struct {
		Type string `json:"type"`
	}
	_ = common.Unmarshal(data, &payload)
	if eventName := strings.TrimSpace(payload.Type); eventName != "" {
		return helper.ResponseChunkData(c, dto.ResponsesStreamResponse{Type: eventName}, string(data))
	}
	return helper.StringData(c, string(data))
}

// isOpenAIImageStreamErrorEvent detects upstream error chunks by JSON content
// only ("type" of error/upstream_error, or a non-empty "error" field). The SSE
// "event:" line is not available here: StreamScannerHandler delivers only the
// "data:" payload. A payload carrying just a "message" key is deliberately NOT
// treated as an error to avoid false positives.
func isOpenAIImageStreamErrorEvent(data []byte) bool {
	if !json.Valid(data) {
		return false
	}
	var payload struct {
		Type  string          `json:"type"`
		Error json.RawMessage `json:"error"`
	}
	if err := common.Unmarshal(data, &payload); err != nil {
		return false
	}
	payloadType := strings.ToLower(strings.TrimSpace(payload.Type))
	return payloadType == "error" || payloadType == "upstream_error" || len(payload.Error) > 0
}

func extractOpenAIImageStreamErrorMessage(data []byte) string {
	if len(data) == 0 || !json.Valid(data) {
		return "upstream image stream returned error event"
	}
	var payload struct {
		Message string          `json:"message"`
		Error   json.RawMessage `json:"error"`
	}
	if err := common.Unmarshal(data, &payload); err != nil {
		return "upstream image stream returned error event"
	}
	if msg := strings.TrimSpace(payload.Message); msg != "" {
		return msg
	}
	if len(payload.Error) > 0 {
		var nested struct {
			Message string `json:"message"`
		}
		if err := common.Unmarshal(payload.Error, &nested); err == nil {
			if msg := strings.TrimSpace(nested.Message); msg != "" {
				return msg
			}
		}
		if msg := strings.TrimSpace(common.JsonRawMessageToString(payload.Error)); msg != "" {
			return msg
		}
	}
	return "upstream image stream returned error event"
}

func openaiImageJSONAsStreamHandler(c *gin.Context, info *relaycommon.RelayInfo, resp *http.Response) (*dto.Usage, *types.NewAPIError) {
	defer service.CloseResponseBodyGracefully(resp)

	responseBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, types.NewOpenAIError(err, types.ErrorCodeReadResponseBodyFailed, http.StatusInternalServerError)
	}

	// Only decode usage/error. Do not Unmarshal data[] into dto.ImageResponse —
	// b64_json values are large and would be copied into Go strings then
	// re-marshaled for each SSE event.
	var usageResp dto.SimpleResponse
	if err := common.Unmarshal(responseBody, &usageResp); err != nil {
		return nil, types.NewOpenAIError(err, types.ErrorCodeBadResponseBody, http.StatusInternalServerError)
	}
	if oaiError := usageResp.GetOpenAIError(); oaiError != nil && oaiError.Type != "" {
		return nil, types.WithOpenAIError(*oaiError, resp.StatusCode)
	}
	normalizeOpenAIUsage(&usageResp.Usage)
	applyUsagePostProcessing(info, &usageResp.Usage, responseBody)
	attributeOpenAIImageOutputTokens(info, &usageResp.Usage)

	info.UpdateImageCount(openaiImageResponseCount(responseBody))
	// A rebuilt answer's events also carry the answer's image settings
	// (background, output_format, quality, size), as OpenAI's completed
	// events do.
	var answerSettings []string
	if openaiImageAnswerRebuilt(info) {
		rebuilt, rebuildErr := rebuildOpenAIImageResponse(c, responseBody)
		if rebuildErr != nil {
			return &usageResp.Usage, rebuildErr
		}
		responseBody = rebuilt
		answerSettings = []string{"background", "output_format", "quality", "size"}
	}

	helper.SetEventStreamHeaders(c)
	c.Status(http.StatusOK)

	created := ojson.GetBytes(responseBody, "created").Int()
	if created == 0 {
		created = time.Now().Unix()
	}
	if info != nil {
		info.SetFirstResponseTime()
	}

	validUsage := service.ValidUsage(&usageResp.Usage)
	var usageJSON []byte
	if validUsage {
		usageJSON, err = common.Marshal(usageResp.Usage)
		if err != nil {
			return nil, types.NewOpenAIError(err, types.ErrorCodeBadResponseBody, http.StatusInternalServerError)
		}
	}

	// ojson.Result.Array returns the element list for an array and a single
	// element for an object-shaped data. The results share memory with
	// responseBody, which stays unchanged here, so the fields are forwarded
	// without copying. Entries without url or b64_json carry no image and are
	// not forwarded.
	emitted := 0
	for _, image := range ojson.GetBytesNoCopy(responseBody, "data").Array() {
		if !openaiImageDataHasField(image, "url") && !openaiImageDataHasField(image, "b64_json") {
			continue
		}
		payload := ojson.NewDocString(`{"type":"image_generation.completed"}`)
		if err := payload.Set("created_at", created); err != nil {
			return nil, types.NewOpenAIError(err, types.ErrorCodeBadResponseBody, http.StatusInternalServerError)
		}
		for _, field := range answerSettings {
			if value := ojson.GetBytesNoCopy(responseBody, field); value.Exists() {
				if err := payload.SetRaw(field, value.Raw); err != nil {
					return nil, types.NewOpenAIError(err, types.ErrorCodeBadResponseBody, http.StatusInternalServerError)
				}
			}
		}
		if validUsage {
			if err := payload.SetRawBytes("usage", usageJSON); err != nil {
				return nil, types.NewOpenAIError(err, types.ErrorCodeBadResponseBody, http.StatusInternalServerError)
			}
		}
		// The event keeps its field order with b64_json last. The Doc writes
		// the event once, so the large blob is copied only into the output.
		for _, field := range []string{"url", "revised_prompt", "b64_json"} {
			value := image.Get(field)
			if value.Type != ojson.String || value.Raw == `""` {
				continue
			}
			if err := payload.SetRaw(field, value.Raw); err != nil {
				return nil, types.NewOpenAIError(err, types.ErrorCodeBadResponseBody, http.StatusInternalServerError)
			}
		}
		if writeErr := helper.ResponseChunkData(c, dto.ResponsesStreamResponse{Type: "image_generation.completed"}, payload.String()); writeErr != nil {
			if info != nil && info.StreamStatus != nil {
				info.StreamStatus.SetEndReason(relaycommon.StreamEndReasonClientGone, writeErr)
			}
			return &usageResp.Usage, nil
		}
		emitted++
	}
	if err := writeOpenaiImageStreamDone(c); err != nil {
		if info != nil && info.StreamStatus != nil {
			info.StreamStatus.SetEndReason(relaycommon.StreamEndReasonClientGone, err)
		}
		return &usageResp.Usage, nil
	}
	if info != nil {
		info.ReceivedResponseCount += emitted
		if info.StreamStatus == nil {
			info.StreamStatus = relaycommon.NewStreamStatus()
		}
		info.StreamStatus.SetEndReason(relaycommon.StreamEndReasonDone, nil)
	}
	return &usageResp.Usage, nil
}

func writeOpenaiImageStreamDone(c *gin.Context) error {
	return helper.StringData(c, "[DONE]")
}
