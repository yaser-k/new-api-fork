package openai

import (
	"fmt"
	"io"
	"net/http"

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

func OaiResponsesHandler(c *gin.Context, info *relaycommon.RelayInfo, resp *http.Response) (*dto.Usage, *types.NewAPIError) {
	defer service.CloseResponseBodyGracefully(resp)

	// read response body
	var responsesResponse dto.OpenAIResponsesResponse
	responseBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, types.NewOpenAIError(err, types.ErrorCodeReadResponseBodyFailed, http.StatusInternalServerError)
	}
	err = common.Unmarshal(responseBody, &responsesResponse)
	if err != nil {
		return nil, types.NewOpenAIError(err, types.ErrorCodeBadResponseBody, http.StatusInternalServerError)
	}
	if oaiError := responsesResponse.GetOpenAIError(); oaiError != nil && oaiError.Type != "" {
		return nil, types.WithOpenAIError(*oaiError, resp.StatusCode)
	}

	info.ObserveUpstreamCost(string(responseBody))
	info.ObserveResponseModel(responsesResponse.Model)
	responseBody = rewriteSGLangResponsesCreatedAt(info, responseBody, "created_at", responsesResponse.CreatedAt)

	// The client's copy loses the tool call text tail of a message that a
	// function call follows, and the channel's response_drop_fields; usage,
	// the upstream's cost and vendor tool counts read the upstream's body. A
	// text that cannot be rewritten leaves the body as it came.
	clientBody := responseBody
	if tails := responsesToolCallTextTails(info); len(tails) > 0 {
		edited, rewritten := responseBody, true
		output := responsesResponse.Output
		for i := 0; rewritten && i+1 < len(output); i++ {
			if output[i].Type != "message" || output[i+1].Type != dto.BuildInCallFunctionCall {
				continue
			}
			for j, part := range output[i].Content {
				if part.Type != "output_text" {
					continue
				}
				text, ok := stripToolCallTextTail(part.Text, tails)
				if !ok {
					continue
				}
				if edited, rewritten = replaceJSONText(edited, fmt.Sprintf("output.%d.content.%d.text", i, j), part.Text, text); !rewritten {
					break
				}
			}
		}
		if rewritten {
			clientBody = edited
		}
	}
	clientBody = info.DropResponseFieldsFromBody(clientBody)

	// 写入新的 response body
	service.IOCopyBytesGracefully(c, resp, clientBody)

	// compute usage
	usage := &dto.Usage{}
	service.ApplyResponsesUsage(usage, responsesResponse.Usage)
	// Count actual tool invocations from Output (not tool declarations).
	for _, output := range responsesResponse.Output {
		switch output.Type {
		case dto.BuildInCallWebSearchCall:
			info.CountBillableToolCall(dto.BuildInCallWebSearchCall, "")
		case dto.BuildInCallFileSearchCall:
			info.CountBillableToolCall(dto.BuildInCallFileSearchCall, "")
		case dto.BuildInCallFunctionCall:
			info.CountBillableToolCall(dto.BuildInCallFunctionCall, output.Name)
		}
	}
	info.ApplyVendorToolUsage(responseBody)

	imageCounter := &relaycommon.ImageGenerationCallCounter{}
	for i := range responsesResponse.Output {
		imageCounter.Observe(&responsesResponse.Output[i], &i)
	}
	imageCounter.Commit(info)

	return usage, nil
}

func OaiResponsesStreamHandler(c *gin.Context, info *relaycommon.RelayInfo, resp *http.Response) (*dto.Usage, *types.NewAPIError) {
	if resp == nil || resp.Body == nil {
		logger.LogError(c, common.LogText("invalid response or response body"))
		return nil, types.NewError(fmt.Errorf("invalid response"), types.ErrorCodeBadResponse)
	}

	defer service.CloseResponseBodyGracefully(resp)

	accumulator := service.NewResponsesUsageAccumulator(info)
	var channelFailure *types.NewAPIError
	tailFilter := newResponsesToolCallTailFilter(responsesToolCallTextTails(info))
	// send writes one event to the client without the channel's
	// response_drop_fields. Usage, the upstream's cost, the outcome and the
	// tail filter have read the event as the upstream wrote it.
	send := func(eventType string, data string) error {
		return helper.ResponseChunkData(c, dto.ResponsesStreamResponse{Type: eventType}, info.DropResponseFields(data))
	}

	helper.StreamScannerHandler(c, resp, info, func(data string, sr *helper.StreamResult) {

		// 检查当前数据是否包含 completed 状态和 usage 信息
		var streamResponse dto.ResponsesStreamResponse
		if err := common.UnmarshalJsonStr(data, &streamResponse); err != nil {
			logger.LogError(c, common.LogText("failed to unmarshal stream response: %s", err.Error()))
			sr.Error(err)
			return
		}
		// The cost readers see every event as the upstream wrote it. An
		// event of the upstream's own does not come here: the scanner has
		// the readers read it and keeps it.
		info.ObserveUpstreamCost(data)
		if streamResponse.Response != nil {
			data = string(rewriteSGLangResponsesCreatedAt(info, []byte(data), "response.created_at", streamResponse.Response.CreatedAt))
		}
		accumulator.Observe(&streamResponse, common.StringToByteSlice(data))
		if channelFailure == nil {
			channelFailure = service.ResponsesChannelFailure(&streamResponse)
		}
		if tailFilter == nil {
			if err := send(streamResponse.Type, data); err != nil {
				sr.Stop(err)
				return
			}
		} else {
			for _, event := range tailFilter.Events(&streamResponse, data) {
				if err := send(event.Type, event.Data); err != nil {
					sr.Stop(err)
					return
				}
			}
		}
		if (streamResponse.Type == "response.completed" || streamResponse.Type == "response.done") &&
			streamResponse.Response != nil && info.StreamStatus.ResponseOutcome() == string(relaycommon.ResponseOutcomeCompleted) {
			sr.Done()
		}
	}, helper.WithUpstreamStreamFormat(relaycommon.UpstreamStreamResponses))

	// Events still held when the upstream ended, failed or was cut go out
	// with the tail they came with.
	if tailFilter != nil {
		for _, event := range tailFilter.Release() {
			if err := send(event.Type, event.Data); err != nil {
				break
			}
		}
	}

	common.SetContextKey(c, constant.ContextKeyResponseStreamStatus, info.StreamStatus)
	info.StreamStatus.RequireTerminal()
	info.ChannelStreamFailure = nil
	if info.StreamStatus.ResponseFailed() {
		info.ChannelStreamFailure = channelFailure
	}
	return accumulator.Finish(), nil
}

// responsesToolCallTextTails returns the channel's tool_call_text_tail_strip
// literals for the upstream model of a Responses request.
func responsesToolCallTextTails(info *relaycommon.RelayInfo) []string {
	if !info.HasChannelMeta() {
		return nil
	}
	return info.ChannelOtherSettings.ToolCallTextTails(info.UpstreamModelName)
}

func rewriteSGLangResponsesCreatedAt(info *relaycommon.RelayInfo, payload []byte, path string, createdAt dto.IntValue) []byte {
	if info.GetChannelType() != constant.ChannelTypeSGLang {
		return payload
	}
	if !ojson.GetBytes(payload, path).Exists() {
		return payload
	}
	patched, err := ojson.SetBytes(payload, path, int(createdAt))
	if err != nil {
		return payload
	}
	return patched
}
