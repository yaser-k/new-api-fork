package service

import (
	"net/http"

	relaycommon "github.com/QuantumNous/new-api/relay/common"

	"github.com/gin-gonic/gin"
)

// answerModelInBody is the body IOCopyBytesGracefully writes for the answer
// src stands for: a successful answer under the name the client asked for
// when global.answer_requested_model_name is on, and an answer of any other
// status as it is.
func answerModelInBody(c *gin.Context, src *http.Response, data []byte) []byte {
	if src != nil && (src.StatusCode < http.StatusOK || src.StatusCode >= http.StatusMultipleChoices) {
		return data
	}
	return relaycommon.AnswerModelInBody(c, data)
}
