package controller

import (
	"context"
	"errors"
	"fmt"
	"html"
	"math"
	"net/http"
	"net/url"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/oauth"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/console_setting"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/system_setting"

	"github.com/gin-gonic/gin"
	"golang.org/x/sync/semaphore"
)

func TestStatus(c *gin.Context) {
	err := model.PingDB()
	if err != nil {
		writeAccountStatusError(c, http.StatusServiceUnavailable, "Database connection failed")
		return
	}
	// 获取HTTP统计信息
	httpStats := middleware.GetStats()
	c.JSON(http.StatusOK, gin.H{
		"success":    true,
		"message":    "Server is running",
		"http_stats": httpStats,
	})
	return
}

func GetStatus(c *gin.Context) {

	cs := console_setting.GetConsoleSetting()
	passkeySetting := system_setting.PasskeySettingsSnapshot()
	common.OptionMapRWMutex.RLock()
	defer common.OptionMapRWMutex.RUnlock()

	legalSetting := system_setting.GetLegalSettings()

	data := gin.H{
		"version":                     common.Version,
		"start_time":                  common.StartTime,
		"email_verification":          common.EmailVerificationEnabled,
		"register_phone_required":     common.RegisterPhoneRequiredEnabled,
		"github_oauth":                common.GitHubOAuthEnabled,
		"github_client_id":            common.GitHubClientId,
		"discord_oauth":               system_setting.GetDiscordSettings().Enabled,
		"discord_client_id":           system_setting.GetDiscordSettings().ClientId,
		"linuxdo_oauth":               common.LinuxDOOAuthEnabled,
		"linuxdo_client_id":           common.LinuxDOClientId,
		"linuxdo_minimum_trust_level": common.LinuxDOMinimumTrustLevel,
		"telegram_oauth":              common.TelegramOAuthEnabled,
		"telegram_oauth_configured":   oauth.TelegramConfigurationError() == nil,
		"telegram_bot_name":           common.TelegramBotName,
		"theme":                       "default",
		"system_name":                 common.SystemName,
		"logo":                        common.Logo,
		"footer_html":                 common.Footer,
		"wechat_qrcode":               common.WeChatAccountQRCodeImageURL,
		"wechat_login":                common.WeChatAuthEnabled,
		"server_address":              system_setting.ServerAddress,
		"turnstile_check":             common.TurnstileCheckEnabled,
		"turnstile_site_key":          common.TurnstileSiteKey,
		"altcha_check":                common.AltchaCheckEnabled,
		"altcha_login_check":          common.AltchaLoginCheckEnabled,
		"docs_link":                   operation_setting.GetGeneralSetting().DocsLink,
		"quota_per_unit":              common.QuotaPerUnit,
		// 兼容旧前端：保留 display_in_currency，同时提供新的 quota_display_type
		"display_in_currency":           operation_setting.IsCurrencyDisplay(),
		"quota_display_type":            operation_setting.GetQuotaDisplayType(),
		"custom_currency_symbol":        operation_setting.GetGeneralSetting().CustomCurrencySymbol,
		"custom_currency_exchange_rate": operation_setting.GetGeneralSetting().CustomCurrencyExchangeRate,
		"interface_languages":           operation_setting.GetInterfaceSetting().Languages,
		"default_interface_language":    operation_setting.GetInterfaceSetting().DefaultLanguage,
		"custom_currency_symbols":       operation_setting.GetInterfaceSetting().CurrencySymbols,
		"keep_header_ltr":               operation_setting.GetInterfaceSetting().KeepHeaderLTR,
		"interface_text_overrides":      operation_setting.GetInterfaceSetting().TextOverrides,
		"payment_currency_names":        operation_setting.GetInterfaceSetting().PaymentCurrencyNames,
		"plan_price_by_topup_price":     operation_setting.GetInterfaceSetting().PlanPriceByTopupPrice,
		"payment_tax_percent":           operation_setting.GetInterfaceSetting().PaymentTaxPercent,
		"buyer_name_required":           operation_setting.GetPaymentSetting().BuyerNameRequired,
		"epay_same_window":              operation_setting.GetPaymentSetting().EpaySameWindow,
		"verified_email_required":       operation_setting.GetPaymentSetting().VerifiedEmailRequired,
		"verified_phone_required":       operation_setting.GetPaymentSetting().VerifiedPhoneRequired,
		"subscription_plan_tabs":        operation_setting.GetPaymentSetting().SubscriptionPlanTabs,
		"purchase_help_link":            operation_setting.GetInterfaceSetting().PurchaseHelpLink,
		"purchase_notice_link":          operation_setting.GetInterfaceSetting().PurchaseNoticeLink,
		"pricing_currency_views":        operation_setting.GetInterfaceSetting().PricingCurrencyViews,
		"quota_usd_view":                operation_setting.GetInterfaceSetting().QuotaUsdView,
		"enable_batch_update":           common.BatchUpdateEnabled,
		"enable_drawing":                common.DrawingEnabled,
		"enable_task":                   common.TaskEnabled,
		"enable_data_export":            common.DataExportEnabled,
		"data_export_default_time":      common.DataExportDefaultTime,
		"default_collapse_sidebar":      common.DefaultCollapseSidebar,
		"mj_notify_enabled":             setting.MjNotifyEnabled,
		"chats":                         setting.Chats,
		"demo_site_enabled":             operation_setting.DemoSiteEnabled,
		"self_use_mode_enabled":         operation_setting.SelfUseModeEnabled,
		"register_enabled":              common.RegisterEnabled,
		"invitation_register_enabled":   common.InvitationRegisterEnabled,
		"password_login_enabled":        common.PasswordLoginEnabled,
		"password_register_enabled":     common.PasswordRegisterEnabled,
		"default_use_auto_group":        setting.DefaultUseAutoGroup,

		"password_login_encryption_enabled": common.PasswordLoginEncryptionEnabled,

		"usd_exchange_rate": operation_setting.USDExchangeRate,
		"price":             operation_setting.Price,
		"stripe_unit_price": setting.StripeUnitPrice,

		// 面板启用开关
		"api_info_enabled":      cs.ApiInfoEnabled,
		"uptime_kuma_enabled":   cs.UptimeKumaEnabled,
		"announcements_enabled": cs.AnnouncementsEnabled,
		"faq_enabled":           cs.FAQEnabled,

		// 模块管理配置
		"HeaderNavModules":    common.OptionMap["HeaderNavModules"],
		"SidebarModulesAdmin": common.OptionMap["SidebarModulesAdmin"],

		"oidc_enabled":                system_setting.GetOIDCSettings().Enabled,
		"oidc_client_id":              system_setting.GetOIDCSettings().ClientId,
		"oidc_authorization_endpoint": system_setting.GetOIDCSettings().AuthorizationEndpoint,
		"oidc_display_name":           system_setting.GetOIDCSettings().GetEffectiveDisplayName(),
		"passkey_login":               passkeySetting.Enabled,
		"passkey_display_name":        passkeySetting.RPDisplayName,
		"passkey_rp_id":               passkeySetting.EffectiveRPID(),
		"passkey_rp_ids":              passkeySetting.RelyingPartyIDs(),
		"passkey_allow_insecure":      passkeySetting.AllowInsecureOrigin,
		"passkey_user_verification":   passkeySetting.UserVerification,
		"passkey_attachment":          passkeySetting.AttachmentPreference,
		"setup":                       constant.Setup,
		"user_agreement_enabled":      legalSetting.UserAgreement != "",
		"privacy_policy_enabled":      legalSetting.PrivacyPolicy != "",
		"checkin_enabled":             operation_setting.GetCheckinSetting().Enabled,
		"log_export_enabled":          operation_setting.GetLogSetting().UserExportEnabled,
		"log_max_range_days":          operation_setting.GetLogSetting().MaxRangeDays,
		"quota_remind_enabled":        common.QuotaRemindEnabled,
		"quota_remind_threshold":      common.QuotaRemindThreshold,
	}

	// 根据启用状态注入可选内容
	if common.RegisterPhoneHint != "" {
		data["register_phone_hint"] = common.RegisterPhoneHint
	}
	if common.RegisterPhonePlaceholder != "" {
		data["register_phone_placeholder"] = common.RegisterPhonePlaceholder
	}
	// With the switch off the answer is as before. The send address and the
	// secret never appear here.
	if common.PhoneVerificationEnabled {
		data["phone_verification"] = true
		data["register_phone_verification"] = common.RegisterPhoneRequiredEnabled
		data["phone_code_length"] = common.PhoneVerificationCodeLength
		data["phone_code_resend_seconds"] = common.PhoneVerificationResendSeconds
	}
	if cs.ApiInfoEnabled {
		data["api_info"] = console_setting.GetApiInfo()
	}
	if cs.AnnouncementsEnabled {
		data["announcements"] = console_setting.GetAnnouncements()
	}
	if cs.FAQEnabled {
		data["faq"] = console_setting.GetFAQ()
	}

	// Add enabled custom OAuth providers
	customProviders := oauth.GetEnabledCustomProviders()
	if len(customProviders) > 0 {
		type CustomOAuthInfo struct {
			Id                    int    `json:"id"`
			Name                  string `json:"name"`
			Slug                  string `json:"slug"`
			Icon                  string `json:"icon"`
			ClientId              string `json:"client_id"`
			AuthorizationEndpoint string `json:"authorization_endpoint"`
			Scopes                string `json:"scopes"`
		}
		providersInfo := make([]CustomOAuthInfo, 0, len(customProviders))
		for _, p := range customProviders {
			config := p.GetConfig()
			providersInfo = append(providersInfo, CustomOAuthInfo{
				Id:                    config.Id,
				Name:                  config.Name,
				Slug:                  config.Slug,
				Icon:                  config.Icon,
				ClientId:              config.ClientId,
				AuthorizationEndpoint: config.AuthorizationEndpoint,
				Scopes:                config.Scopes,
			})
		}
		data["custom_oauth_providers"] = providersInfo
	}

	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data":    data,
	})
	return
}

func GetNotice(c *gin.Context) {
	common.OptionMapRWMutex.RLock()
	notice := common.OptionMap["Notice"]
	common.OptionMapRWMutex.RUnlock()
	serveRevalidatedJSON(c, notice)
}

func GetAbout(c *gin.Context) {
	common.OptionMapRWMutex.RLock()
	about := common.OptionMap["About"]
	common.OptionMapRWMutex.RUnlock()
	serveRevalidatedJSON(c, about)
}

func GetUserAgreement(c *gin.Context) {
	serveRevalidatedJSON(c, system_setting.GetLegalSettings().UserAgreement)
}

func GetPrivacyPolicy(c *gin.Context) {
	serveRevalidatedJSON(c, system_setting.GetLegalSettings().PrivacyPolicy)
}

func GetMidjourney(c *gin.Context) {
	common.OptionMapRWMutex.RLock()
	defer common.OptionMapRWMutex.RUnlock()
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data":    common.OptionMap["Midjourney"],
	})
	return
}

func GetHomePageContent(c *gin.Context) {
	common.OptionMapRWMutex.RLock()
	homePageContent := common.OptionMap["HomePageContent"]
	common.OptionMapRWMutex.RUnlock()
	serveRevalidatedJSON(c, homePageContent)
}

// Limit anonymous email work independently of the per-IP request limits.
const maxAccountEmails = 32

var accountEmailSlots = semaphore.NewWeighted(maxAccountEmails)

// WaitForAccountEmails drains accepted work after HTTP shutdown, before the DB closes.
func WaitForAccountEmails(ctx context.Context) error {
	if err := accountEmailSlots.Acquire(ctx, maxAccountEmails); err != nil {
		return err
	}
	accountEmailSlots.Release(maxAccountEmails)
	return nil
}

// Keep both the account lookup and provider latency out of the HTTP response.
// Never pass a pooled Gin context or the original request to the worker.
func dispatchAccountEmail(c *gin.Context, email string, deliver func(email, lang, requestID string)) {
	// The mail is written in the interface language the page sends, before
	// the browser's; a reset mail still prefers the account's saved language.
	i18n.StatePageLang(c, c.Query("language"))
	lang, requestID := i18n.StatedLang(c), c.GetString(common.RequestIdKey)
	if !accountEmailSlots.TryAcquire(1) {
		common.ApiErrorStatus(c, http.StatusServiceUnavailable, common.NewMessage("Please try again later."))
		return
	}
	go func() {
		defer accountEmailSlots.Release(1)
		defer func() {
			if recover() != nil {
				common.SysError(common.LogText("Account email worker panicked (request %s)", requestID))
			}
		}()
		deliver(email, lang, requestID)
	}()
	c.JSON(http.StatusOK, gin.H{"success": true, "message": ""})
}

func SendEmailVerification(c *gin.Context) {
	requireEmail, err := passwordRegistrationPolicy()
	if err != nil {
		common.ApiError(c, err)
		return
	}
	if !requireEmail {
		common.ApiErrorT(c, "Email verification for registration is disabled")
		return
	}
	email, err := service.ValidateAccountEmail(c.Query("email"))
	if err != nil {
		writeSecurityOperationError(c, err)
		return
	}
	dispatchAccountEmail(c, email, deliverRegistrationEmail)
}

func deliverRegistrationEmail(email, lang, requestID string) {
	count, err := model.CountUsersByEmail(email)
	if err != nil {
		common.SysError(common.LogText("Registration email lookup failed (request %s)", requestID))
		return
	}
	if count > 0 {
		return
	}
	// Registration may have closed while the lookup was in flight.
	if requireEmail, err := passwordRegistrationPolicy(); err != nil || !requireEmail {
		return
	}
	// One address gets one mail in the resend wait and a few in a day. A
	// request over that is answered like any other and sends nothing.
	reservation := model.ReserveAccountMail(context.Background(), common.EmailVerificationPurpose, email)
	if reservation == nil {
		common.SysLog(common.LogText("Registration email not sent: the address has had its mails for now (request %s)", requestID))
		return
	}
	common.OptionMapRWMutex.RLock()
	systemName, serverAddress := common.SystemName, system_setting.ServerAddress
	common.OptionMapRWMutex.RUnlock()
	// A code that can still be entered is mailed again as it is, with the
	// time it has left, so a new request does not void the code its owner is
	// typing in.
	code, validFor, fresh := common.IssueVerificationCodeWithKey(email, common.GenerateVerificationCode(6), common.EmailVerificationPurpose)
	// The code only registers an account; the greeting names the site by the
	// host of the server address, else by the system name.
	site := html.EscapeString(systemName)
	if address, err := url.Parse(serverAddress); err == nil && address.Host != "" {
		site = i18n.EmailLTR(address.Host)
	}
	subject := i18n.Translate(lang, i18n.MsgEmailVerificationSubject, map[string]any{"SystemName": systemName})
	content := i18n.EmailBody(lang,
		i18n.Translate(lang, i18n.MsgEmailVerificationGreeting, map[string]any{"Site": site}),
		i18n.Translate(lang, i18n.MsgEmailVerificationCode),
		i18n.EmailCode(code),
		i18n.Translate(lang, i18n.MsgEmailVerificationValidity, map[string]any{"Minutes": int(math.Ceil(validFor.Minutes()))}),
		i18n.Translate(lang, i18n.MsgEmailVerificationSecurity, map[string]any{"SystemName": html.EscapeString(systemName)}))
	if err := common.SendEmail(subject, email, content); err != nil {
		// The mail does not count, and a code nobody received is not kept. A
		// code mailed before this one stays.
		if fresh {
			common.WithdrawCodeWithKey(email, code, common.EmailVerificationPurpose)
		}
		model.ReleaseAccountMail(context.Background(), reservation)
		common.SysError(common.LogText("Registration email delivery failed (request %s, error %T)", requestID, err))
	}
}

// SendPhoneVerification sends the registration code to a number, under the
// same registration switches as the sign-up it is for: the public switches,
// or an invitation that is still open. A number another account holds is
// refused with its own message, before a text is sent; the email code, by
// contrast, gives an address in use the same answer as a free one.
func SendPhoneVerification(c *gin.Context) {
	if !common.PhoneVerificationEnabled || !common.RegisterPhoneRequiredEnabled {
		common.ApiError(c, model.ErrPhoneVerificationDisabled)
		return
	}
	var request struct {
		Phone       string `json:"phone"`
		InviteToken string `json:"invite_token"`
		Language    string `json:"language"`
	}
	if err := common.DecodeJson(c.Request.Body, &request); err != nil {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	if request.InviteToken != "" {
		if openInvitation(c, request.InviteToken) == nil {
			return
		}
	} else if _, err := passwordRegistrationPolicy(); err != nil {
		common.ApiError(c, err)
		return
	}
	phone, err := model.CurrentPhoneNumberFormat().Normalize(request.Phone)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	if err := model.EnsurePhoneNumberAvailable(phone, 0); err != nil {
		if errors.Is(err, model.ErrPhoneNumberTaken) {
			common.ApiError(c, err)
			return
		}
		common.SysLog(common.LogText("phone number availability check failed: %v", err))
		common.ApiErrorT(c, "Database error, please contact the administrator")
		return
	}
	sent, err := service.SendPhoneCode(c.Request.Context(), model.PhoneCodePurposeRegister, model.PhoneCodePurposeRegister, phone, phoneCodeClient(c, request.Language))
	if err != nil {
		writePhoneCodeError(c, err)
		return
	}
	common.ApiSuccess(c, sent)
}

// phoneCodeClient is the requester of a phone code: its address and the
// interface language it states, with the browser's language as a fallback.
func phoneCodeClient(c *gin.Context, language string) service.PhoneCodeClient {
	header, _, _ := strings.Cut(c.GetHeader("Accept-Language"), ",")
	header, _, _ = strings.Cut(header, ";")
	return service.PhoneCodeClient{Address: c.ClientIP(), Language: language, HeaderLanguage: strings.TrimSpace(header)}
}

// writePhoneCodeError answers a refused phone code with its message.
func writePhoneCodeError(c *gin.Context, err error) {
	var wait *model.PhoneCodeWaitError
	var message *common.Message
	switch {
	case errors.As(err, &wait):
		common.ApiError(c, wait.Message())
	case errors.As(err, &message):
		common.ApiError(c, err)
	default:
		writeSecurityOperationError(c, err)
	}
}

func SendPasswordResetEmail(c *gin.Context) {
	if !requirePasswordLogin(c) {
		return
	}
	email := model.NormalizeEmail(c.Query("email"))
	if err := common.Validate.Var(email, "required,email"); err != nil {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	dispatchAccountEmail(c, email, deliverPasswordResetEmail)
}

func deliverPasswordResetEmail(email, lang, requestID string) {
	user, err := model.GetUniqueUserByEmail(email)
	if err != nil {
		if !errors.Is(err, model.ErrEmailNotFound) {
			common.SysError(common.LogText("Password reset email lookup failed (request %s)", requestID))
		}
		return
	}
	storedEmail := model.NormalizeEmail(user.Email)
	if storedEmail == "" || storedEmail != email {
		return
	}
	common.OptionMapRWMutex.RLock()
	enabled, serverAddress := common.PasswordLoginEnabled, system_setting.ServerAddress
	systemName := map[string]any{"SystemName": common.SystemName}
	common.OptionMapRWMutex.RUnlock()
	if !enabled {
		return
	}
	if preferred := user.GetSetting().Language; preferred != "" {
		lang = preferred
	}
	// As for the sign-up code: one mail in the resend wait, a few in a day,
	// and a link that still works is mailed again as it is.
	reservation := model.ReserveAccountMail(context.Background(), common.PasswordResetPurpose, storedEmail)
	if reservation == nil {
		common.SysLog(common.LogText("Password reset email not sent: the address has had its mails for now (request %s)", requestID))
		return
	}
	code, validFor, fresh := common.IssueVerificationCodeWithKey(storedEmail, common.GenerateVerificationCode(0), common.PasswordResetPurpose)
	link := fmt.Sprintf("%s/user/reset?email=%s&token=%s", serverAddress, url.QueryEscape(storedEmail), url.QueryEscape(code))
	subject := i18n.Translate(lang, i18n.MsgEmailPasswordResetSubject, systemName)
	content := i18n.EmailBody(lang,
		i18n.Translate(lang, i18n.MsgEmailPasswordResetGreeting, systemName),
		i18n.Translate(lang, i18n.MsgEmailPasswordResetLink, map[string]any{"Link": link}),
		i18n.Translate(lang, i18n.MsgEmailPasswordResetLinkFallback, map[string]any{"Link": i18n.EmailLTR(link)}),
		i18n.Translate(lang, i18n.MsgEmailPasswordResetValidity, map[string]any{"Minutes": int(math.Ceil(validFor.Minutes()))}))
	// Keep the mailbox spelling on file for delivery, including legacy mixed-case local parts.
	if err := common.SendEmail(subject, strings.TrimSpace(user.Email), content); err != nil {
		if fresh {
			common.WithdrawCodeWithKey(storedEmail, code, common.PasswordResetPurpose)
		}
		model.ReleaseAccountMail(context.Background(), reservation)
		common.SysError(common.LogText("Password reset email delivery failed (request %s, error %T)", requestID, err))
	}
}

type PasswordResetRequest struct {
	Email string `json:"email"`
	Token string `json:"token"`
}

func ResetPassword(c *gin.Context) {
	if !requirePasswordLogin(c) {
		return
	}
	var req PasswordResetRequest
	err := common.DecodeJson(c.Request.Body, &req)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	req.Email = model.NormalizeEmail(req.Email)
	if req.Email == "" || req.Token == "" {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	if !common.ConsumeCodeWithKey(req.Email, req.Token, common.PasswordResetPurpose) {
		common.ApiErrorT(c, "Password reset link is invalid or has expired")
		return
	}
	password := common.GenerateVerificationCode(12)
	err = model.ResetUserPasswordByEmail(req.Email, password)
	if err != nil {
		if errors.Is(err, model.ErrEmailNotFound) || errors.Is(err, model.ErrEmailAmbiguous) {
			common.ApiErrorT(c, "Password reset link is invalid or has expired")
			return
		}
		common.ApiError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data":    password,
	})
	return
}
