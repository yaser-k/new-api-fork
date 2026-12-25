package openai

import (
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/relay/channel/openrouter"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/tokenkit"

	"github.com/MoeForge/moego/ojson"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
)

func sendStreamData(c *gin.Context, info *relaycommon.RelayInfo, data string, forceFormat bool, thinkToContent bool) error {
	if data == "" {
		return nil
	}

	if !forceFormat && !thinkToContent {
		return helper.StringData(c, data)
	}

	var lastStreamResponse dto.ChatCompletionsStreamResponse
	if err := common.UnmarshalJsonStr(data, &lastStreamResponse); err != nil {
		return err
	}

	if !thinkToContent {
		return helper.ObjectData(c, lastStreamResponse)
	}

	hasThinkingContent := false
	hasContent := false
	var thinkingContent strings.Builder
	for _, choice := range lastStreamResponse.Choices {
		if len(choice.Delta.GetReasoningContent()) > 0 {
			hasThinkingContent = true
			thinkingContent.WriteString(choice.Delta.GetReasoningContent())
		}
		if len(choice.Delta.GetContentString()) > 0 {
			hasContent = true
		}
	}

	// Handle think to content conversion
	if info.ThinkingContentInfo.IsFirstThinkingContent {
		if hasThinkingContent {
			response := lastStreamResponse.Copy()
			for i := range response.Choices {
				// send `think` tag with thinking content
				response.Choices[i].Delta.SetContentString("<think>\n" + thinkingContent.String())
				response.Choices[i].Delta.ReasoningContent = nil
				response.Choices[i].Delta.Reasoning = nil
			}
			info.ThinkingContentInfo.IsFirstThinkingContent = false
			info.ThinkingContentInfo.HasSentThinkingContent = true
			return helper.ObjectData(c, response)
		}
	}

	if lastStreamResponse.Choices == nil || len(lastStreamResponse.Choices) == 0 {
		return helper.ObjectData(c, lastStreamResponse)
	}

	// Process each choice
	for i, choice := range lastStreamResponse.Choices {
		// Handle transition from thinking to content
		// only send `</think>` tag when previous thinking content has been sent
		if hasContent && !info.ThinkingContentInfo.SendLastThinkingContent && info.ThinkingContentInfo.HasSentThinkingContent {
			response := lastStreamResponse.Copy()
			for j := range response.Choices {
				response.Choices[j].Delta.SetContentString("\n</think>\n")
				response.Choices[j].Delta.ReasoningContent = nil
				response.Choices[j].Delta.Reasoning = nil
			}
			info.ThinkingContentInfo.SendLastThinkingContent = true
			helper.ObjectData(c, response)
		}

		// Convert reasoning content to regular content if any
		if len(choice.Delta.GetReasoningContent()) > 0 {
			lastStreamResponse.Choices[i].Delta.SetContentString(choice.Delta.GetReasoningContent())
			lastStreamResponse.Choices[i].Delta.ReasoningContent = nil
			lastStreamResponse.Choices[i].Delta.Reasoning = nil
		} else if !hasThinkingContent && !hasContent {
			// flush thinking content
			lastStreamResponse.Choices[i].Delta.ReasoningContent = nil
			lastStreamResponse.Choices[i].Delta.Reasoning = nil
		}
	}

	return helper.ObjectData(c, lastStreamResponse)
}

func OaiStreamHandler(c *gin.Context, info *relaycommon.RelayInfo, resp *http.Response) (*dto.Usage, *types.NewAPIError) {
	if resp == nil || resp.Body == nil {
		logger.LogError(c, common.LogText("invalid response or response body"))
		return nil, types.NewOpenAIError(fmt.Errorf("invalid response"), types.ErrorCodeBadResponse, http.StatusInternalServerError)
	}

	defer service.CloseResponseBodyGracefully(resp)

	model := info.UpstreamModelName
	var responseId string
	var createAt int64 = 0
	var systemFingerprint string
	var containStreamUsage bool
	var responseTextBuilder strings.Builder
	var toolCount int
	var usage = &dto.Usage{}
	var lastStreamData string
	var secondLastStreamData string // 保留倒数第二个stream data；部分兼容网关把完整usage放在倒数第二个事件
	seenStreamToolCalls := make(map[string]struct{})
	var streamFunctionCallNames []string
	// sawOutput records an output frame whatever the client's format: the
	// text collector above reads chat completions requests only, so it stays
	// empty for a Claude- or Gemini-format client.
	var sawOutput bool

	// OpenAI format forwards every frame the moment it is read. The one
	// exception is a usage-only chunk (usage present, choices empty) when the
	// client's own stream_options did not ask for usage: the gateway requested
	// that chunk itself (ForceStreamOption), so it is billed but not delivered.
	// Frames that carry choices are always delivered, including a terminal
	// finish_reason/tool_calls frame with piggybacked usage. Claude/Gemini
	// conversions keep the lag-by-one path because HandleFinalResponse needs
	// the unsent terminal frame for their closing events.
	directForward := info.RelayFormat == types.RelayFormatOpenAI
	// pendingFrame is the frame the Claude/Gemini conversions hand on one
	// behind. It is lastStreamData unless the channel's tool call text tail
	// filter changed or added frames; billing reads lastStreamData.
	var pendingFrame string
	tailFilter := newToolCallTailFilter(info.ChannelOtherSettings.ToolCallTextTails(info.UpstreamModelName))
	// forward writes one frame to a client of the upstream's own format. A
	// frame that goes out as the upstream wrote it loses the channel's
	// response_drop_fields; one the gateway rebuilds holds only what the
	// gateway knows. Billing has read the frame before.
	forward := func(frame string) error {
		if !info.ChannelSetting.ForceFormat && !info.ChannelSetting.ThinkingToContent {
			frame = info.DropResponseFields(frame)
		}
		return HandleStreamFormat(c, info, frame, info.ChannelSetting.ForceFormat, info.ChannelSetting.ThinkingToContent)
	}

	if info.RelayFormat == types.RelayFormatClaude {
		// Frames are converted one behind, so every frame converted in the
		// loop has a successor; HandleFinalResponse clears this for the last.
		info.EnsureClaudeConvertInfo().MoreFramesPending = true
	}

	helper.StreamScannerHandler(c, resp, info, func(data string, sr *helper.StreamResult) {
		// A line that one of the channel's cost readers matched and that is
		// no chat completion chunk is the upstream's own receipt: it is read
		// and never forwarded.
		if info.ObserveUpstreamCost(data) && !gjson.Get(data, "choices").Exists() && !gjson.Get(data, "usage").Exists() {
			return
		}
		// An upstream error frame is handed on; it keeps connection details
		// out as the release's error responses do.
		if strings.Contains(data, `"error"`) {
			data = common.PublicErrorFieldsJSON(data)
		}
		frames := []string{data}
		if tailFilter != nil {
			frames = tailFilter.Frames(data)
		}
		if !directForward {
			for _, frame := range frames {
				if pendingFrame != "" {
					if err := HandleStreamFormat(c, info, pendingFrame, info.ChannelSetting.ForceFormat, info.ChannelSetting.ThinkingToContent); err != nil {
						common.SysLog(common.LogText("error handling stream format: %s", err.Error()))
						sr.Error(err)
					}
				}
				pendingFrame = frame
			}
		}
		if lastStreamData != "" {
			secondLastStreamData = lastStreamData
		}

		lastStreamData = data
		if !sawOutput {
			sawOutput = hasOpenAIStreamOutput(data)
		}
		observeStreamChoices(info, data, seenStreamToolCalls, &streamFunctionCallNames)
		if err := processTokenData(info, data, &responseTextBuilder, &toolCount); err != nil {
			logger.LogError(c, common.LogText("error processing stream token data: %s", err.Error()))
			sr.Error(err)
		}
		if !directForward {
			return
		}
		for _, frame := range frames {
			if !info.ShouldIncludeUsage {
				var chunk dto.ChatCompletionsStreamResponse
				if err := common.UnmarshalJsonStr(frame, &chunk); err == nil && chunk.Usage != nil && len(chunk.Choices) == 0 {
					continue
				}
			}
			if err := forward(frame); err != nil {
				common.SysLog(common.LogText("error handling stream format: %s", err.Error()))
				sr.Error(err)
				return
			}
		}
	}, helper.WithFirstResponsePredicate(hasOpenAIStreamOutput))

	// Text still held when the upstream ended, failed or was cut goes out
	// before the closing frames.
	if tailFilter != nil {
		for _, frame := range tailFilter.Release("") {
			if directForward {
				if err := forward(frame); err != nil {
					common.SysLog(common.LogText("error handling stream format: %s", err.Error()))
				}
				continue
			}
			if pendingFrame != "" {
				if err := HandleStreamFormat(c, info, pendingFrame, info.ChannelSetting.ForceFormat, info.ChannelSetting.ThinkingToContent); err != nil {
					common.SysLog(common.LogText("error handling stream format: %s", err.Error()))
				}
			}
			pendingFrame = frame
		}
	}

	info.StreamStatus.RequireTerminal()

	// 处理最后的响应
	if err := handleLastResponse(lastStreamData, &responseId, &createAt, &systemFingerprint, &model, &usage,
		&containStreamUsage); err != nil {
		logger.LogError(c, common.LogText("error handling last response: %s, lastStreamData: [%s]", err.Error(), lastStreamData))
	}

	// 部分兼容网关把完整的累计usage附在倒数第二个事件上，随后发送一个空的最后事件。
	// 仅当最后一个事件没有有效usage时，回退到倒数第二个事件的完整快照。
	usageFrame := lastStreamData
	if !containStreamUsage && secondLastStreamData != "" {
		var streamResp struct {
			Usage *dto.Usage `json:"usage"`
		}
		err := common.Unmarshal([]byte(secondLastStreamData), &streamResp)
		if err == nil && streamResp.Usage != nil &&
			streamResp.Usage.PromptTokens > 0 &&
			(streamResp.Usage.CompletionTokens > 0 || streamResp.Usage.TotalTokens > 0) {
			usage = dto.MergeUsageNonZero(usage, streamResp.Usage)
			containStreamUsage = true
			usageFrame = secondLastStreamData

			if common.DebugEnabled {
				logger.LogDebug(c, "usage extracted from second last SSE: PromptTokens=%d, CompletionTokens=%d, TotalTokens=%d, InputTokens=%d, OutputTokens=%d",
					usage.PromptTokens, usage.CompletionTokens, usage.TotalTokens,
					usage.InputTokens, usage.OutputTokens)
			}
		}
	}

	// An upstream that closes the body after only role or usage frames generated
	// nothing: no text, reasoning or tool call delta, no finish_reason and no
	// completion tokens. Fail the attempt so the controller can retry it instead
	// of billing the prompt. A stream that delivered output and then hit EOF
	// without [DONE] is still a success, and a stream without any data frame is
	// not failed here: it bills nothing below, or the channel's no-output
	// switch fails it.
	if lastStreamData != "" && info.StreamStatus.EndReason == relaycommon.StreamEndReasonEOF &&
		info.StreamStatus.ResponseOutcome() == string(relaycommon.ResponseOutcomeUnknown) &&
		!sawOutput && responseTextBuilder.Len() == 0 && toolCount == 0 && usage.CompletionTokens == 0 {
		return nil, types.NewOpenAIError(fmt.Errorf("upstream stream ended without generating any output"), types.ErrorCodeEmptyResponse, http.StatusInternalServerError)
	}

	// Without any upstream data frame nothing was generated, so the usage stays zero.
	if !containStreamUsage && lastStreamData != "" {
		usage = service.ResponseText2Usage(c, responseTextBuilder.String(), info.UpstreamModelName, info.GetEstimatePromptTokens())
		usage.CompletionTokens += toolCount * 7
	}

	applyUsagePostProcessing(info, usage, common.StringToByteSlice(usageFrame))

	interrupted := helper.UpstreamStreamInterrupted(c, info)
	// A channel whose interrupted_answer is "error" bills nothing, tool calls
	// included, for an answer the upstream cut after it began. A stream
	// without a single event stays with the no-output switch.
	notCharged := interrupted && info.ChannelOtherSettings.FailsInterruptedAnswers() && !info.StreamStatus.EndedWithoutEvent()

	if !notCharged {
		for _, name := range streamFunctionCallNames {
			info.CountBillableToolCall(dto.BuildInCallFunctionCall, name)
		}
	}

	if interrupted {
		// Deliver the frame a Claude-format client still waits for. Keeping
		// MoreFramesPending set stops the converter from ending the message.
		if info.RelayFormat == types.RelayFormatClaude && pendingFrame != "" {
			if err := HandleStreamFormat(c, info, pendingFrame, info.ChannelSetting.ForceFormat, info.ChannelSetting.ThinkingToContent); err != nil {
				common.SysLog(common.LogText("error handling stream format: %s", err.Error()))
			}
		}
		helper.SendStreamInterrupted(c, info)
		if notCharged {
			// The log row's stream status carries the reason next to the
			// interruption.
			info.StreamStatus.RecordError(interruptedAnswerNotCharged)
			return &dto.Usage{}, nil
		}
		return usage, nil
	}

	HandleFinalResponse(c, info, pendingFrame, responseId, createAt, model, systemFingerprint, usage, containStreamUsage)

	return usage, nil
}

// interruptedAnswerNotCharged says in the log row why a stream the upstream
// cut was billed nothing.
const interruptedAnswerNotCharged = "not charged: the channel's interrupted_answer setting does not bill an answer the upstream cut short"

// unfinishedWithoutUsage reports whether a buffered answer has choices, none
// of them with a finish reason, and no token count.
func unfinishedWithoutUsage(response *dto.OpenAITextResponse) bool {
	if len(response.Choices) == 0 || response.Usage.PromptTokens != 0 || response.Usage.CompletionTokens != 0 || response.Usage.TotalTokens != 0 {
		return false
	}
	for _, choice := range response.Choices {
		if choice.FinishReason != "" {
			return false
		}
	}
	return true
}

// observeStreamChoices collects billable function call names and records the
// finish reason facts used by health sampling from one parsed chunk.
func observeStreamChoices(info *relaycommon.RelayInfo, data string, seen map[string]struct{}, names *[]string) {
	var streamResponse dto.ChatCompletionsStreamResponse
	if err := common.UnmarshalJsonStr(data, &streamResponse); err != nil {
		return
	}
	for _, choice := range streamResponse.Choices {
		if choice.FinishReason != nil && *choice.FinishReason != "" {
			if *choice.FinishReason == constant.FinishReasonContentFilter {
				info.PerformanceBusinessRejection = true
			}
			info.StreamStatus.MarkCompleted()
		}
		for i, tc := range choice.Delta.ToolCalls {
			name := strings.TrimSpace(tc.Function.Name)
			if name == "" {
				continue
			}
			toolIdx := i
			if tc.Index != nil {
				toolIdx = *tc.Index
			}
			fallbackKey := fmt.Sprintf("index\x00%d\x00%d\x00%s", choice.Index, toolIdx, name)
			activeKey := fmt.Sprintf("active\x00%d\x00%d\x00%s", choice.Index, toolIdx, name)
			callID := strings.TrimSpace(tc.ID)
			if callID != "" {
				idKey := fmt.Sprintf("id\x00%d\x00%s", choice.Index, callID)
				if _, ok := seen[idKey]; ok {
					continue
				}
				seen[idKey] = struct{}{}
				seen[activeKey] = struct{}{}
				if _, delayedID := seen[fallbackKey]; delayedID {
					delete(seen, fallbackKey)
					continue
				}
			} else {
				if _, ok := seen[fallbackKey]; ok {
					continue
				}
				if _, ok := seen[activeKey]; ok {
					continue
				}
				seen[fallbackKey] = struct{}{}
				seen[activeKey] = struct{}{}
			}
			*names = append(*names, name)
		}
	}
}

func OpenaiHandler(c *gin.Context, info *relaycommon.RelayInfo, resp *http.Response) (*dto.Usage, *types.NewAPIError) {
	defer service.CloseResponseBodyGracefully(resp)

	var simpleResponse dto.OpenAITextResponse
	responseBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, types.NewOpenAIError(err, types.ErrorCodeReadResponseBodyFailed, http.StatusInternalServerError)
	}
	logger.LogDebug(c, "upstream response body: %s", responseBody)
	// Unmarshal to simpleResponse
	if info.ChannelType == constant.ChannelTypeOpenRouter && info.ChannelOtherSettings.IsOpenRouterEnterprise() {
		// 尝试解析为 openrouter enterprise
		var enterpriseResponse openrouter.OpenRouterEnterpriseResponse
		err = common.Unmarshal(responseBody, &enterpriseResponse)
		if err != nil {
			return nil, types.NewOpenAIError(err, types.ErrorCodeBadResponseBody, http.StatusInternalServerError)
		}
		if enterpriseResponse.Success {
			responseBody = enterpriseResponse.Data
		} else {
			logger.LogError(c, common.LogText("openrouter enterprise response success=false, data: %s", enterpriseResponse.Data))
			return nil, types.NewOpenAIError(fmt.Errorf("openrouter response success=false"), types.ErrorCodeBadResponseBody, http.StatusInternalServerError)
		}
	}

	err = common.Unmarshal(responseBody, &simpleResponse)
	if err != nil {
		return nil, types.NewOpenAIError(err, types.ErrorCodeBadResponseBody, http.StatusInternalServerError)
	}

	if oaiError := simpleResponse.GetOpenAIError(); oaiError != nil && oaiError.Type != "" {
		return nil, types.WithOpenAIError(*oaiError, resp.StatusCode)
	}
	info.ObserveUpstreamCost(string(responseBody))

	// On a channel whose interrupted_answer is "error", an answer the
	// upstream stopped before any choice finished, without counting it, fails
	// before anything is written, so the reservation is refunded and another
	// channel can answer.
	if info.ChannelOtherSettings.FailsInterruptedAnswers() && unfinishedWithoutUsage(&simpleResponse) {
		return nil, types.WithOpenAIError(types.OpenAIError{
			Message: "the upstream ended the answer without a finish reason or usage",
			Type:    string(types.ErrorTypeUpstreamError),
			Code:    string(types.ErrorCodeBadResponse),
		}, http.StatusBadGateway)
	}

	info.ObserveResponseModel(simpleResponse.Model)
	for _, choice := range simpleResponse.Choices {
		if choice.FinishReason == constant.FinishReasonContentFilter {
			info.PerformanceBusinessRejection = true
			common.SetContextKey(c, constant.ContextKeyAdminRejectReason, "openai_finish_reason=content_filter")
			break
		}
	}

	for _, choice := range simpleResponse.Choices {
		for _, tc := range choice.Message.ParseToolCalls() {
			info.CountBillableToolCall(dto.BuildInCallFunctionCall, tc.Function.Name)
		}
	}
	info.ApplyVendorToolUsage(responseBody)

	forceFormat := false
	if info.ChannelSetting.ForceFormat {
		forceFormat = true
	}

	usageModified := false
	if simpleResponse.Usage.PromptTokens == 0 {
		completionTokens := simpleResponse.Usage.CompletionTokens
		if completionTokens == 0 {
			for _, choice := range simpleResponse.Choices {
				ctkm := tokenkit.Count(info.UpstreamModelName, choice.Message.StringContent()+choice.Message.GetReasoningContent())
				completionTokens += ctkm
			}
		}
		fallbackUsage := &dto.Usage{
			PromptTokens:     info.GetEstimatePromptTokens(),
			CompletionTokens: completionTokens,
			TotalTokens:      info.GetEstimatePromptTokens() + completionTokens,
		}
		simpleResponse.Usage = *fallbackUsage
		usageModified = true
	}

	applyUsagePostProcessing(info, &simpleResponse.Usage, responseBody)

	// After usage, which counts the upstream's text, and before any conversion.
	// A content that cannot be rewritten leaves the answer as it came.
	if tails := info.ChannelOtherSettings.ToolCallTextTails(info.UpstreamModelName); len(tails) > 0 {
		edited, rewritten := responseBody, true
		stripped := make(map[int]string)
		for i := range simpleResponse.Choices {
			message := &simpleResponse.Choices[i].Message
			text, isText := message.Content.(string)
			if !isText || len(message.ParseToolCalls()) == 0 {
				continue
			}
			content, ok := stripToolCallTextTail(text, tails)
			if !ok {
				continue
			}
			if edited, rewritten = replaceJSONText(edited, fmt.Sprintf("choices.%d.message.content", i), text, content); !rewritten {
				break
			}
			stripped[i] = content
		}
		if rewritten {
			responseBody = edited
			for i, content := range stripped {
				simpleResponse.Choices[i].Message.SetStringContent(content)
			}
		}
	}

	switch info.RelayFormat {
	case types.RelayFormatOpenAI:
		if usageModified {
			usageJSON, err := common.Marshal(simpleResponse.Usage)
			if err != nil {
				return nil, types.NewOpenAIError(err, types.ErrorCodeBadResponseBody, http.StatusInternalServerError)
			}
			responseBody, err = ojson.SetRawBytes(responseBody, "usage", usageJSON)
			if err != nil {
				return nil, types.NewOpenAIError(err, types.ErrorCodeBadResponseBody, http.StatusInternalServerError)
			}
		}
		if forceFormat {
			responseBody, err = common.Marshal(simpleResponse)
			if err != nil {
				return nil, types.NewError(err, types.ErrorCodeBadResponseBody)
			}
		} else {
			// The upstream's body goes out as it came, without the
			// channel's response_drop_fields.
			responseBody = info.DropResponseFieldsFromBody(responseBody)
		}
	case types.RelayFormatClaude:
		convertResult, err := service.ConvertResponse(c, info, types.RelayFormatClaude, &simpleResponse)
		if err != nil {
			return nil, types.NewError(err, types.ErrorCodeBadResponseBody)
		}
		claudeRespStr, err := common.Marshal(convertResult.Value)
		if err != nil {
			return nil, types.NewError(err, types.ErrorCodeBadResponseBody)
		}
		responseBody = claudeRespStr
	case types.RelayFormatGemini:
		convertResult, err := service.ConvertResponse(c, info, types.RelayFormatGemini, &simpleResponse)
		if err != nil {
			return nil, types.NewError(err, types.ErrorCodeBadResponseBody)
		}
		geminiRespStr, err := common.Marshal(convertResult.Value)
		if err != nil {
			return nil, types.NewError(err, types.ErrorCodeBadResponseBody)
		}
		responseBody = geminiRespStr
	}

	service.IOCopyBytesGracefully(c, resp, responseBody)

	return &simpleResponse.Usage, nil
}
