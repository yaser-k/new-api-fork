package middleware

import (
	"net/http"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/operation_setting"

	"github.com/gin-gonic/gin"
)

// VerifiedContactsRequired refuses to start a payment for an account without
// the verified email address or phone number the site asks a buyer for. It
// runs after the user is authenticated. The refusal has the code
// verified_contacts_required and lists what is missing.
func VerifiedContactsRequired() gin.HandlerFunc {
	return func(c *gin.Context) {
		payment := operation_setting.GetPaymentSetting()
		if !payment.VerifiedEmailRequired && !payment.VerifiedPhoneRequired {
			c.Next()
			return
		}
		contacts, err := model.GetUserContacts(c.GetInt("id"))
		if err != nil {
			common.SysError(common.LogText("reading the contacts of user %d failed: %s", c.GetInt("id"), err.Error()))
			common.ApiErrorT(c, "Database error, please contact the administrator")
			c.Abort()
			return
		}
		missing := make([]string, 0, 2)
		if payment.VerifiedEmailRequired && !contacts.EmailVerified() {
			missing = append(missing, "email")
		}
		if payment.VerifiedPhoneRequired && !contacts.PhoneVerified() {
			missing = append(missing, "phone")
		}
		if len(missing) == 0 {
			c.Next()
			return
		}
		message := common.NewMessage("Verify your email address and phone number before paying")
		if len(missing) == 1 {
			message = common.NewMessage("Verify your phone number before paying")
			if missing[0] == "email" {
				message = common.NewMessage("Verify your email address before paying")
			}
		}
		common.ApiErrorStatus(c, http.StatusOK, message, gin.H{"code": "verified_contacts_required", "missing": missing})
		c.Abort()
	}
}
