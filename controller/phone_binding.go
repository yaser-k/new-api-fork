package controller

import (
	"net/http"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

type phoneBindRequest struct {
	// Phone is read only for an account that holds no number.
	Phone     string `json:"phone"`
	FlowToken string `json:"flow_token"`
	Code      string `json:"code"`
	// Language is the interface language of the page.
	Language string `json:"language"`
}

// PhoneBindStart sends a code that proves the signed-in user's phone number.
// The number the account holds takes the code alone; an account without one
// names a number and gives a security proof to add it. A number the account
// holds is never replaced: an administrator does that.
func PhoneBindStart(c *gin.Context) {
	identity, ok := middleware.GetStepUpIdentity(c)
	if !ok {
		writeSecurityOperationError(c, service.ErrAuthTokenInvalid)
		return
	}
	succeeded := false
	defer func() {
		recordUserSecurityAudit(c, identity.UserID, "user.binding_start", map[string]any{"provider": "phone", "success": succeeded})
	}()
	var request phoneBindRequest
	if err := common.DecodeJson(c.Request.Body, &request); err != nil {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	phone, adds, err := service.PhoneBindingTarget(identity, request.Phone)
	if err != nil {
		writePhoneCodeError(c, err)
		return
	}
	var authorization *model.AuthFlowAuthorization
	if adds {
		operation, err := service.PhoneBindingOperation(phone)
		if err != nil {
			writeSecurityOperationError(c, err)
			return
		}
		if authorization = middleware.RequireSecurityProof(c, operation); authorization == nil {
			return
		}
	}
	data, err := service.StartPhoneBinding(c.Request.Context(), identity, authorization, phone, phoneCodeClient(c, request.Language))
	if err != nil {
		writePhoneCodeError(c, err)
		return
	}
	succeeded = true
	common.ApiSuccess(c, data)
}

// PhoneBindResend sends another code once the wait after the last has passed.
func PhoneBindResend(c *gin.Context) {
	identity, ok := middleware.GetStepUpIdentity(c)
	if !ok {
		writeSecurityOperationError(c, service.ErrAuthTokenInvalid)
		return
	}
	var request phoneBindRequest
	if err := common.DecodeJson(c.Request.Body, &request); err != nil || request.FlowToken == "" {
		writeSecurityOperationError(c, model.ErrAuthFlowInvalid)
		return
	}
	sent, err := service.ResendPhoneBinding(c.Request.Context(), identity, request.FlowToken, phoneCodeClient(c, request.Language))
	if err != nil {
		writePhoneCodeError(c, err)
		return
	}
	common.ApiSuccess(c, sent)
}

// PhoneBind takes the code and proves the number on the account.
func PhoneBind(c *gin.Context) {
	identity, ok := middleware.GetStepUpIdentity(c)
	if !ok {
		writeSecurityOperationError(c, service.ErrAuthTokenInvalid)
		return
	}
	succeeded, notificationFailed := false, false
	defer func() {
		recordUserSecurityAudit(c, identity.UserID, "user.binding_bind", map[string]any{"provider": "phone", "success": succeeded, "notification_failed": notificationFailed})
	}()
	var request phoneBindRequest
	if err := common.DecodeJson(c.Request.Body, &request); err != nil || request.FlowToken == "" {
		writeSecurityOperationError(c, model.ErrAuthFlowInvalid)
		return
	}
	i18n.StatePageLang(c, request.Language)
	added, err := service.FinishPhoneBinding(c.Request.Context(), identity, request.FlowToken, request.Code)
	if err != nil {
		writePhoneCodeError(c, err)
		return
	}
	succeeded = true
	if added {
		contacts, err := model.GetUserContacts(identity.UserID)
		notificationFailed = err != nil ||
			service.NotifyAccountSecurityChange(service.AccountMailLanguage(c, identity.UserID), contacts.Email, i18n.MsgSecurityEventPhoneAdded) != nil
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "message": "", "data": gin.H{"notification_warning": notificationFailed}})
}
