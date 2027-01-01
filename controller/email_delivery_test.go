package controller

import (
	"errors"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/mail"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/setting/system_setting"
	"github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/go-redis/redis/v8"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

type emailHTTPTransport func(*http.Request) (*http.Response, error)

func (transport emailHTTPTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	return transport(request)
}

// resetAccountMailLimits empties the mail limits per recipient address, now
// and when the test ends, so a test's first mail to an address is the
// address's first.
func resetAccountMailLimits(t *testing.T) {
	t.Helper()
	model.ResetPhoneCodesForTest(nil)
	t.Cleanup(func() { model.ResetPhoneCodesForTest(nil) })
}

func configureEmailDelivery(t *testing.T, options map[string]string) {
	t.Helper()
	resetAccountMailLimits(t)
	common.OptionMapRWMutex.Lock()
	original := common.OptionMap
	common.OptionMap = options
	common.OptionMapRWMutex.Unlock()
	originalTransport := http.DefaultTransport
	originalFrom, originalAccount, originalServer := common.SMTPFrom, common.SMTPAccount, common.SMTPServer
	common.SMTPFrom, common.SMTPAccount, common.SMTPServer = "", "", ""
	t.Cleanup(func() {
		common.OptionMapRWMutex.Lock()
		common.OptionMap = original
		common.OptionMapRWMutex.Unlock()
		http.DefaultTransport = originalTransport
		common.SMTPFrom, common.SMTPAccount, common.SMTPServer = originalFrom, originalAccount, originalServer
	})
}

func TestResendDeliversThroughSelectedProvider(t *testing.T) {
	configureEmailDelivery(t, map[string]string{"EmailProvider": "resend", "ResendApiKey": "test-key", "ResendFrom": "New API <sender@example.com>"})
	calls := 0
	http.DefaultTransport = emailHTTPTransport(func(request *http.Request) (*http.Response, error) {
		calls++
		assert.Equal(t, "https://api.resend.com/emails", request.URL.String())
		assert.Equal(t, http.MethodPost, request.Method)
		assert.Equal(t, "Bearer test-key", request.Header.Get("Authorization"))
		assert.Equal(t, "application/json", request.Header.Get("Content-Type"))
		_, hasDeadline := request.Context().Deadline()
		assert.True(t, hasDeadline, "email delivery must have a bounded wait")
		var body struct {
			From    string   `json:"from"`
			To      []string `json:"to"`
			Subject string   `json:"subject"`
			HTML    string   `json:"html"`
		}
		require.NoError(t, common.DecodeJson(request.Body, &body))
		assert.Equal(t, `"New API" <sender@example.com>`, body.From)
		assert.Equal(t, []string{"one@example.com", "two@example.com"}, body.To)
		assert.Equal(t, "验证码", body.Subject)
		assert.Equal(t, "<p>123456</p>", body.HTML)
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"id":"email-test-id"}`)), Header: make(http.Header)}, nil
	})
	require.NoError(t, common.SendEmail("验证码", "one@example.com; two@example.com", "<p>123456</p>"))
	assert.Equal(t, 1, calls, "no SMTP configuration is needed and no duplicate request is made")
}

// The verification code only registers an account. The mail's first line names
// the site by the host of the server address, or by the system name when none
// is set, in every backend language; the mail is wrapped in the language and
// direction of the request. The code stands whole on a line of its own, in the
// HTML and in the plain text, and a line after its validity says that no one
// will ask for it.
func TestEmailVerificationNamesTheSiteToRegisterAt(t *testing.T) {
	require.NoError(t, i18n.Init())
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&model.User{}))
	previousDB, previousRedis, previousAddress := model.DB, common.RedisEnabled, system_setting.ServerAddress
	previousName, previousLanguage, previousMinutes := common.SystemName, common.DefaultLanguage, common.VerificationValidMinutes
	register, password, verification := common.RegisterEnabled, common.PasswordRegisterEnabled, common.EmailVerificationEnabled
	model.DB, common.RedisEnabled = db, false
	common.SystemName, common.DefaultLanguage, common.VerificationValidMinutes = "New <API>", "", 10
	common.RegisterEnabled, common.PasswordRegisterEnabled, common.EmailVerificationEnabled = true, true, true
	t.Cleanup(func() {
		model.DB, common.RedisEnabled, system_setting.ServerAddress = previousDB, previousRedis, previousAddress
		common.SystemName, common.DefaultLanguage, common.VerificationValidMinutes = previousName, previousLanguage, previousMinutes
		common.RegisterEnabled, common.PasswordRegisterEnabled, common.EmailVerificationEnabled = register, password, verification
		common.DeleteKey("new@example.com", common.EmailVerificationPurpose)
	})
	configureEmailDelivery(t, map[string]string{"EmailProvider": "resend", "ResendApiKey": "test-key", "ResendFrom": "sender@example.com"})
	sent, sentText := "", ""
	http.DefaultTransport = emailHTTPTransport(func(request *http.Request) (*http.Response, error) {
		var body struct {
			HTML string `json:"html"`
			Text string `json:"text"`
		}
		require.NoError(t, common.DecodeJson(request.Body, &body))
		sent, sentText = body.HTML, body.Text
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"id":"email-test-id"}`)), Header: make(http.Header)}, nil
	})
	send := func(acceptLanguage string) string {
		sent = ""
		// Each mail is read as the address's first.
		resetAccountMailLimits(t)
		response := httptest.NewRecorder()
		context, _ := gin.CreateTestContext(response)
		context.Request = httptest.NewRequest(http.MethodGet, "/api/verification?email=new@example.com", nil)
		context.Request.Header.Set("Accept-Language", acceptLanguage)
		SendEmailVerification(context)
		require.Contains(t, response.Body.String(), `"success":true`)
		// The mail is written and sent off the request path.
		require.NoError(t, WaitForAccountEmails(t.Context()))
		return sent
	}

	const ltr = ` dir="ltr" style="direction:ltr;text-align:left"`
	code := regexp.MustCompile(regexp.QuoteMeta(strings.TrimSuffix(i18n.EmailCode(""), "</strong></div>")) + `([0-9a-f]{6})</strong></div>`)
	system_setting.ServerAddress = "https://example.org"
	sentHTML := send("en-US")
	assert.Regexp(t, "^"+regexp.QuoteMeta(`<div lang="en"`+ltr+`>`+
		`<p`+ltr+`>Hello, you are verifying your email address to register at <span dir="ltr">example.org</span>.</p>`+
		`<p`+ltr+`>Your verification code</p>`)+
		code.String()+
		regexp.QuoteMeta(`<p`+ltr+`>The verification code is valid for 10 minutes. If you did not request it, please ignore this email.</p>`+
			`<p`+ltr+`>No one from New &lt;API&gt; will ever ask you for this code. Do not share it with anyone.</p></div>`)+"$",
		sentHTML)
	match := code.FindStringSubmatch(sentHTML)
	require.Len(t, match, 2)
	assert.Equal(t, "Hello, you are verifying your email address to register at example.org.\n\n"+
		"Your verification code\n\n"+
		match[1]+"\n\n"+
		"The verification code is valid for 10 minutes. If you did not request it, please ignore this email.\n\n"+
		"No one from New <API> will ever ask you for this code. Do not share it with anyone.",
		sentText)
	// U+200C joins ثبت‌نام, کرده‌اید, هیچ‌کس and نمی‌خواهد.
	const rtl = ` dir="rtl" style="direction:rtl;text-align:right"`
	sentHTML = send("fa-IR")
	assert.Regexp(t, "^"+regexp.QuoteMeta(`<div lang="fa"`+rtl+`>`+
		`<p`+rtl+`>سلام، شما در حال تأیید نشانی ایمیل خود برای ثبت‌نام در <span dir="ltr">example.org</span> هستید.</p>`+
		`<p`+rtl+`>کد تأیید شما</p>`)+
		code.String()+
		regexp.QuoteMeta(`<p`+rtl+`>این کد تأیید تا 10 دقیقه معتبر است. اگر آن را درخواست نکرده‌اید، این ایمیل را نادیده بگیرید.</p>`+
			`<p`+rtl+`>هیچ‌کس از طرف New &lt;API&gt; این کد را از شما نمی‌خواهد؛ آن را به کسی ندهید.</p></div>`)+"$",
		sentHTML)
	match = code.FindStringSubmatch(sentHTML)
	require.Len(t, match, 2)
	assert.Equal(t, "سلام، شما در حال تأیید نشانی ایمیل خود برای ثبت‌نام در example.org هستید.\n\n"+
		"کد تأیید شما\n\n"+
		match[1]+"\n\n"+
		"این کد تأیید تا 10 دقیقه معتبر است. اگر آن را درخواست نکرده‌اید، این ایمیل را نادیده بگیرید.\n\n"+
		"هیچ‌کس از طرف New <API> این کد را از شما نمی‌خواهد؛ آن را به کسی ندهید.",
		sentText)

	for _, tc := range []struct{ address, site string }{
		{"https://example.org", `<span dir="ltr">example.org</span>`},
		{"http://localhost:3000/", `<span dir="ltr">localhost:3000</span>`},
		{"", "New &lt;API&gt;"},
	} {
		system_setting.ServerAddress = tc.address
		for _, lang := range i18n.SupportedLanguages() {
			assert.Contains(t, send(lang), tc.site, "server address %q, %s", tc.address, lang)
		}
	}
}

// An administrator, or a script, sets the mail frame through the option API and
// reads it back. The next mail is placed in it, and an empty value sends the
// body as it is again.
func TestEmailFrameOptionIsSavedReadBackAndUsed(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&model.Option{}))
	previousDB, previousRedis, previousName := model.DB, common.RedisEnabled, common.SystemName
	model.DB, common.RedisEnabled, common.SystemName = db, false, "New API"
	t.Cleanup(func() { model.DB, common.RedisEnabled, common.SystemName = previousDB, previousRedis, previousName })
	configureEmailDelivery(t, map[string]string{"EmailProvider": "resend", "ResendApiKey": "test-key", "ResendFrom": "sender@example.com", common.EmailFrameOption: ""})
	sent := ""
	http.DefaultTransport = emailHTTPTransport(func(request *http.Request) (*http.Response, error) {
		var body struct {
			HTML string `json:"html"`
		}
		require.NoError(t, common.DecodeJson(request.Body, &body))
		sent = body.HTML
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"id":"email-test-id"}`)), Header: make(http.Header)}, nil
	})
	save := func(value string) string {
		body, err := common.Marshal(OptionUpdateRequest{Key: common.EmailFrameOption, Value: value})
		require.NoError(t, err)
		response := httptest.NewRecorder()
		context, _ := gin.CreateTestContext(response)
		context.Request = httptest.NewRequest(http.MethodPut, "/api/option/", strings.NewReader(string(body)))
		UpdateOption(context)
		return response.Body.String()
	}
	const frame = `{"*":"<div style=\"text-align:{{align}}\">{{system_name}}</div>{{body}}","fa":"<div dir=\"rtl\">{{body}}</div>"}`
	body := i18n.EmailBody("en", "Hello.")

	assert.Contains(t, save(frame), `"success":true`)
	response := httptest.NewRecorder()
	context, _ := gin.CreateTestContext(response)
	context.Request = httptest.NewRequest(http.MethodGet, "/api/option/", nil)
	GetOptions(context)
	var options struct {
		Data []model.Option `json:"data"`
	}
	require.NoError(t, common.DecodeJson(response.Body, &options))
	assert.Contains(t, options.Data, model.Option{Key: common.EmailFrameOption, Value: frame})
	require.NoError(t, common.SendEmail("Hello", "one@example.com", body))
	assert.Equal(t, `<div style="text-align:left">New API</div>`+string(body), sent)

	assert.Contains(t, save(""), `"success":true`)
	require.NoError(t, common.SendEmail("Hello", "one@example.com", body))
	assert.Equal(t, string(body), sent)
}

// A mail frame that breaks a rule is refused when saved, with a message that
// names the rule, and the saved frame stays as it was.
func TestEmailFrameOptionRefusesEachBrokenRule(t *testing.T) {
	const shape = "The mail frame must be a JSON object that maps language tags, or * for every other language, to HTML"
	for _, tc := range []struct {
		name, value, key, message string
	}{
		{"HTML that is not JSON", `<p>{{body}}</p>`, shape, shape},
		{"a JSON array", `["{{body}}"]`, shape, shape},
		{"null", `null`, shape, shape},
		{"a frame that is not text", `{"*":1}`, shape, shape},
		{"a key that is not a language tag", `{"default":"{{body}}"}`,
			"The mail frame key {{key}} is not a language tag or *", "The mail frame key default is not a language tag or *"},
		{"a language named twice", `{"fa":"{{body}}","FA":"{{body}}"}`,
			"The mail frame names the language {{lang}} more than once", "The mail frame names the language fa more than once"},
		{"no body placeholder", `{"*":"<p>{{system_name}}</p>"}`,
			"The mail frame for {{key}} has no {{placeholder}} placeholder for the mail body", "The mail frame for * has no {{body}} placeholder for the mail body"},
		{"the body placeholder twice", `{"fa":"{{body}}<hr>{{body}}"}`,
			"The mail frame for {{key}} has the {{placeholder}} placeholder more than once", "The mail frame for fa has the {{body}} placeholder more than once"},
		{"a value past the size bound", `{"*":"{{body}}` + strings.Repeat("x", common.EmailFrameMaxBytes) + `"}`,
			"The mail frame must be at most {{max}} bytes", "The mail frame must be at most 32768 bytes"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const saved = `{"*":"{{body}}"}`
			configureEmailDelivery(t, map[string]string{common.EmailFrameOption: saved})
			body, err := common.Marshal(OptionUpdateRequest{Key: common.EmailFrameOption, Value: tc.value})
			require.NoError(t, err)
			response := httptest.NewRecorder()
			context, _ := gin.CreateTestContext(response)
			context.Request = httptest.NewRequest(http.MethodPut, "/api/option/", strings.NewReader(string(body)))
			require.NotPanics(t, func() { UpdateOption(context) }, "a refused frame must fail before accessing storage")
			var result struct {
				Success    bool   `json:"success"`
				Message    string `json:"message"`
				MessageKey string `json:"message_key"`
			}
			require.NoError(t, common.DecodeJson(response.Body, &result))
			assert.False(t, result.Success)
			assert.Equal(t, tc.key, result.MessageKey)
			assert.Equal(t, tc.message, result.Message)
			assert.Equal(t, saved, common.OptionMap[common.EmailFrameOption])
		})
	}
}

func TestResendFailuresDoNotRetryFallbackOrExposeSensitiveContent(t *testing.T) {
	for _, status := range []int{302, 400, 401, 403, 429, 500} {
		t.Run(strconv.Itoa(status), func(t *testing.T) {
			configureEmailDelivery(t, map[string]string{"EmailProvider": "resend", "ResendApiKey": "test-key", "ResendFrom": "sender@example.com"})
			calls := 0
			http.DefaultTransport = emailHTTPTransport(func(request *http.Request) (*http.Response, error) {
				calls++
				return &http.Response{StatusCode: status, Header: http.Header{"Location": []string{"https://untrusted.example/emails"}}, Body: io.NopCloser(strings.NewReader(`{"message":"test-key 123456 reset-token"}`))}, nil
			})
			err := common.SendEmail("verification", "one@example.com", "123456 reset-token")
			require.EqualError(t, err, "Resend email delivery failed (HTTP "+strconv.Itoa(status)+")")
			assert.Equal(t, 1, calls, "do not retry or follow redirects")
		})
	}
}

func TestResendRejectsIncompleteOrInvalidConfigurationBeforeSending(t *testing.T) {
	tests := []struct{ name, key, from, receiver string }{
		{"missing key", "", "sender@example.com", "one@example.com"},
		{"header injection", "key\r\nInjected: value", "sender@example.com", "one@example.com"},
		{"missing sender", "test-key", "", "one@example.com"},
		{"invalid sender", "test-key", "bad-address", "one@example.com"},
		{"invalid recipient", "test-key", "sender@example.com", "bad-address"},
		{"empty recipient", "test-key", "sender@example.com", ""},
		{"too many recipients", "test-key", "sender@example.com", strings.Repeat("one@example.com;", 50) + "two@example.com"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			configureEmailDelivery(t, map[string]string{"EmailProvider": "resend", "ResendApiKey": test.key, "ResendFrom": test.from})
			http.DefaultTransport = emailHTTPTransport(func(*http.Request) (*http.Response, error) {
				t.Fatal("invalid settings must not make a request")
				return nil, errors.New("unexpected request")
			})
			err := common.SendEmail("verification", test.receiver, "123456")
			require.Error(t, err)
			assert.NotContains(t, err.Error(), "123456")
			assert.NotContains(t, err.Error(), "test-key")
		})
	}
}

func TestResendRejectsMalformedSuccessAndSanitizesTransportErrors(t *testing.T) {
	for _, body := range []string{`{}`, `not json`, `{"id":false}`, `{"id":""}`} {
		t.Run(body, func(t *testing.T) {
			configureEmailDelivery(t, map[string]string{"EmailProvider": "resend", "ResendApiKey": "test-key", "ResendFrom": "sender@example.com"})
			http.DefaultTransport = emailHTTPTransport(func(*http.Request) (*http.Response, error) {
				return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body)), Header: make(http.Header)}, nil
			})
			require.EqualError(t, common.SendEmail("verification", "one@example.com", "123456"), "Invalid Resend delivery response")
		})
	}
	configureEmailDelivery(t, map[string]string{"EmailProvider": "resend", "ResendApiKey": "test-key", "ResendFrom": "sender@example.com"})
	http.DefaultTransport = emailHTTPTransport(func(*http.Request) (*http.Response, error) { return nil, errors.New("test-key 123456 reset-token") })
	require.EqualError(t, common.SendEmail("verification", "one@example.com", "123456"), "Resend request failed")
}

func TestSMTPAndLegacyConfigurationNeverUseResend(t *testing.T) {
	for _, provider := range []string{"", "smtp", "invalid"} {
		t.Run("provider="+provider, func(t *testing.T) {
			configureEmailDelivery(t, map[string]string{"EmailProvider": provider, "ResendApiKey": "test-key", "ResendFrom": "sender@example.com"})
			http.DefaultTransport = emailHTTPTransport(func(*http.Request) (*http.Response, error) {
				t.Fatal("SMTP and unknown providers must not invoke Resend")
				return nil, errors.New("unexpected request")
			})
			require.Error(t, common.SendEmail("verification", "one@example.com", "123456"))
		})
	}
}

func TestEmailOptionsNeverReturnResendCredentials(t *testing.T) {
	configureEmailDelivery(t, map[string]string{"EmailProvider": "resend", "ResendApiKey": "private-email-credential", "ResendFrom": "sender@example.com"})
	response := httptest.NewRecorder()
	context, _ := gin.CreateTestContext(response)
	context.Request = httptest.NewRequest(http.MethodGet, "/api/option/", nil)
	GetOptions(context)
	require.Equal(t, http.StatusOK, response.Code)
	assert.NotContains(t, response.Body.String(), "private-email-credential")
	assert.NotContains(t, response.Body.String(), "ResendApiKey")
	assert.Contains(t, response.Body.String(), "ResendFrom")
	assert.Contains(t, response.Body.String(), `"key":"ResendKeyConfigured","value":"true"`)
}

func TestEmailProviderOptionRejectsInvalidValues(t *testing.T) {
	for _, provider := range []string{"", "both", "SMTP", "smtp,resend"} {
		t.Run(provider, func(t *testing.T) {
			configureEmailDelivery(t, map[string]string{"EmailProvider": "smtp"})
			body, err := common.Marshal(OptionUpdateRequest{Key: "EmailProvider", Value: provider})
			require.NoError(t, err)
			response := httptest.NewRecorder()
			context, _ := gin.CreateTestContext(response)
			context.Request = httptest.NewRequest(http.MethodPut, "/api/option/", strings.NewReader(string(body)))
			UpdateOption(context)
			assert.Contains(t, response.Body.String(), `"success":false`)
			assert.Contains(t, response.Body.String(), `"message_key":"Email sending method must be SMTP or Resend"`)
			assert.Equal(t, "smtp", common.OptionMap["EmailProvider"])
		})
	}
}

func TestEmailProviderCannotActivateIncompleteResend(t *testing.T) {
	for name, settings := range map[string]map[string]string{
		"missing key":    {"ResendFrom": "sender@example.com"},
		"missing sender": {"ResendApiKey": "test-key"},
		"invalid sender": {"ResendApiKey": "test-key", "ResendFrom": "invalid"},
		"invalid key":    {"ResendApiKey": "key\r\nInjected: value", "ResendFrom": "sender@example.com"},
	} {
		t.Run(name, func(t *testing.T) {
			settings["EmailProvider"] = "smtp"
			configureEmailDelivery(t, settings)
			response := httptest.NewRecorder()
			context, _ := gin.CreateTestContext(response)
			context.Request = httptest.NewRequest(http.MethodPut, "/api/option/", strings.NewReader(`{"key":"EmailProvider","value":"resend"}`))
			require.NotPanics(t, func() { UpdateOption(context) }, "invalid activation must fail before accessing storage")
			assert.Contains(t, response.Body.String(), `"success":false`)
			assert.Contains(t, response.Body.String(), `"message_key":"Resend `)
			assert.Equal(t, "smtp", common.OptionMap["EmailProvider"])
			assert.NotContains(t, response.Body.String(), "test-key")
		})
	}
}

func TestResendSettingsChangesKeepActiveDeliveryWorking(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&model.Option{}))
	previousDB, previousRedis := model.DB, common.RedisEnabled
	model.DB, common.RedisEnabled = db, false
	t.Cleanup(func() { model.DB, common.RedisEnabled = previousDB, previousRedis })

	tests := []struct {
		name, provider, key, value string
		saved                      bool
	}{
		{"active sender the parser rejects", "resend", "ResendFrom", "notify..team@example.com", false},
		{"active key cleared", "resend", "ResendApiKey", " ", false},
		{"active sender renamed", "resend", "ResendFrom", `"New API" <notify@example.com>`, true},
		{"inactive sender saved before its key", "smtp", "ResendFrom", "notify@example.com", true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			settings := map[string]string{"EmailProvider": test.provider, "ResendApiKey": "test-key", "ResendFrom": "sender@example.com"}
			if test.provider == "smtp" {
				settings["ResendApiKey"] = ""
			}
			configureEmailDelivery(t, settings)
			before := settings[test.key]
			body, err := common.Marshal(OptionUpdateRequest{Key: test.key, Value: test.value})
			require.NoError(t, err)
			response := httptest.NewRecorder()
			context, _ := gin.CreateTestContext(response)
			context.Request = httptest.NewRequest(http.MethodPut, "/api/option/", strings.NewReader(string(body)))
			UpdateOption(context)
			if test.saved {
				assert.Contains(t, response.Body.String(), `"success":true`)
				assert.Equal(t, test.value, common.OptionMap[test.key])
				return
			}
			assert.Contains(t, response.Body.String(), `"message_key":"Resend `)
			assert.Equal(t, before, common.OptionMap[test.key])
		})
	}
}

func TestEmailKeyStatusIsDerivedAndReadOnly(t *testing.T) {
	configureEmailDelivery(t, map[string]string{"EmailProvider": "smtp", "ResendKeyConfigured": "true"})
	response := httptest.NewRecorder()
	context, _ := gin.CreateTestContext(response)
	context.Request = httptest.NewRequest(http.MethodGet, "/api/option/", nil)
	GetOptions(context)
	assert.Contains(t, response.Body.String(), `"key":"ResendKeyConfigured","value":"false"`)
	assert.NotContains(t, response.Body.String(), `"value":"true"`)

	response = httptest.NewRecorder()
	context, _ = gin.CreateTestContext(response)
	context.Request = httptest.NewRequest(http.MethodPut, "/api/option/", strings.NewReader(`{"key":"ResendKeyConfigured","value":true}`))
	UpdateOption(context)
	assert.Contains(t, response.Body.String(), `"success":false`)
	assert.Contains(t, response.Body.String(), "read-only")
}

func TestPublicEmailResponsesDoNotWaitForDelivery(t *testing.T) {
	db := setupManageUserTestDB(t)
	const signup, reset = "new@example.org", "existing@example.org"
	require.NoError(t, db.Create(&model.User{Username: "existing", Email: reset, Status: common.UserStatusEnabled}).Error)
	register, password := common.RegisterEnabled, common.PasswordRegisterEnabled
	verification, login := common.EmailVerificationEnabled, common.PasswordLoginEnabled
	common.RegisterEnabled, common.PasswordRegisterEnabled = true, true
	common.EmailVerificationEnabled, common.PasswordLoginEnabled = true, true
	t.Cleanup(func() {
		common.RegisterEnabled, common.PasswordRegisterEnabled = register, password
		common.EmailVerificationEnabled, common.PasswordLoginEnabled = verification, login
		common.DeleteKey(signup, common.EmailVerificationPurpose)
		common.DeleteKey(reset, common.PasswordResetPurpose)
	})
	configureEmailDelivery(t, map[string]string{"EmailProvider": "resend", "ResendApiKey": "test-key", "ResendFrom": "sender@example.org"})
	engine := gin.New()
	engine.GET("/api/verification", SendEmailVerification)
	engine.GET("/api/reset_password", SendPasswordResetEmail)
	for _, path := range []string{"/api/verification?email=" + signup, "/api/reset_password?email=" + reset} {
		t.Run(path, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				release := make(chan struct{})
				defer close(release)
				var delivering bool
				http.DefaultTransport = emailHTTPTransport(func(req *http.Request) (*http.Response, error) {
					delivering = true
					<-release
					return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{"id":"sent"}`))}, nil
				})
				var result *httptest.ResponseRecorder
				go func() {
					rec := httptest.NewRecorder()
					engine.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
					result = rec
				}()
				synctest.Wait()
				require.True(t, delivering)
				require.NotNil(t, result, "the handler must return while the provider is still blocked")
				assert.Equal(t, http.StatusOK, result.Code)
				assert.JSONEq(t, `{"success":true,"message":""}`, result.Body.String())
			})
		})
	}
}

func TestRegistrationEmailRequiresSuccessfulLookupAndSingleUseCode(t *testing.T) {
	db := setupManageUserTestDB(t)
	const email = "signup@example.org"
	register, password, verification := common.RegisterEnabled, common.PasswordRegisterEnabled, common.EmailVerificationEnabled
	common.RegisterEnabled, common.PasswordRegisterEnabled, common.EmailVerificationEnabled = true, true, true
	t.Cleanup(func() {
		common.RegisterEnabled, common.PasswordRegisterEnabled, common.EmailVerificationEnabled = register, password, verification
		common.DeleteKey(email, common.EmailVerificationPurpose)
	})
	configureEmailDelivery(t, map[string]string{"EmailProvider": "resend", "ResendApiKey": "test-key", "ResendFrom": "sender@example.org"})
	var code string
	codePattern := regexp.MustCompile(`<strong>([0-9a-f]{6})</strong>`)
	failDelivery := true
	http.DefaultTransport = emailHTTPTransport(func(req *http.Request) (*http.Response, error) {
		var mail struct{ HTML string }
		if err := common.DecodeJson(req.Body, &mail); err != nil {
			return nil, err
		}
		match := codePattern.FindStringSubmatch(mail.HTML)
		if len(match) != 2 {
			return nil, errors.New("missing verification code")
		}
		code = match[1]
		if failDelivery {
			return nil, errors.New("delivery unavailable")
		}
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{"id":"test-email"}`))}, nil
	})
	engine := gin.New()
	engine.GET("/api/verification", SendEmailVerification)
	engine.POST("/api/user/register", Register)
	const path = "/api/verification?email=" + email
	const accepted = `{"success":true,"message":""}`

	model.DB = db.Session(&gorm.Session{})
	model.DB.AddError(errors.New("lookup unavailable"))
	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
	require.NoError(t, WaitForAccountEmails(t.Context()))
	model.DB = db
	assert.JSONEq(t, accepted, rec.Body.String())
	assert.Empty(t, code, "lookup failures must not trigger delivery")

	rec = httptest.NewRecorder()
	engine.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
	require.NoError(t, WaitForAccountEmails(t.Context()))
	require.NotEmpty(t, code)
	assert.JSONEq(t, accepted, rec.Body.String())
	assert.False(t, common.VerifyCodeWithKey(email, code, common.EmailVerificationPurpose))

	failDelivery = false
	rec = httptest.NewRecorder()
	engine.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
	require.NoError(t, WaitForAccountEmails(t.Context()))
	require.JSONEq(t, accepted, rec.Body.String())
	available := rec
	body, err := common.Marshal(model.User{Username: "signup", Password: "Test-password-123", Email: email, VerificationCode: code})
	require.NoError(t, err)
	rec = httptest.NewRecorder()
	engine.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/user/register", strings.NewReader(string(body))))
	require.Contains(t, rec.Body.String(), `"success":true`)
	rec = httptest.NewRecorder()
	engine.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/user/register", strings.NewReader(string(body))))
	assert.Contains(t, rec.Body.String(), `"message_key":"Verification code is incorrect or has expired"`)

	// The same request after registration must look identical, without issuing a new code.
	code = ""
	common.RegisterVerificationCodeWithKey(email, "previous", common.EmailVerificationPurpose)
	rec = httptest.NewRecorder()
	engine.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/verification?email=Signup@Example.ORG", nil))
	require.NoError(t, WaitForAccountEmails(t.Context()))
	assert.Equal(t, available.Code, rec.Code)
	assert.Equal(t, available.Header(), rec.Header())
	assert.Equal(t, available.Body.String(), rec.Body.String())
	assert.Empty(t, code)
	assert.True(t, common.VerifyCodeWithKey(email, "previous", common.EmailVerificationPurpose))
}

// A mail a signed-out visitor asks for is written in the interface language
// the page sends when the server writes it, else in the language the request
// states. A password reset mail follows the account's saved language first.
func TestVisitorMailsFollowThePageLanguage(t *testing.T) {
	require.NoError(t, i18n.Init())
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&model.User{}))
	previousDB, previousRedis := model.DB, common.RedisEnabled
	register, password := common.RegisterEnabled, common.PasswordRegisterEnabled
	verification, login := common.EmailVerificationEnabled, common.PasswordLoginEnabled
	model.DB, common.RedisEnabled = db, false
	common.RegisterEnabled, common.PasswordRegisterEnabled = true, true
	common.EmailVerificationEnabled, common.PasswordLoginEnabled = true, true
	t.Cleanup(func() {
		model.DB, common.RedisEnabled = previousDB, previousRedis
		common.RegisterEnabled, common.PasswordRegisterEnabled = register, password
		common.EmailVerificationEnabled, common.PasswordLoginEnabled = verification, login
		common.DeleteKey("visitor@example.com", common.EmailVerificationPurpose)
		common.DeleteKey("saved@example.com", common.PasswordResetPurpose)
		common.DeleteKey("unsaved@example.com", common.PasswordResetPurpose)
	})
	require.NoError(t, db.Create(&model.User{Username: "saved", Email: "saved@example.com", AffCode: "sav1", Status: common.UserStatusEnabled, Setting: `{"language":"fa"}`}).Error)
	require.NoError(t, db.Create(&model.User{Username: "unsaved", Email: "unsaved@example.com", AffCode: "uns1", Status: common.UserStatusEnabled}).Error)

	var subjects []string
	configureEmailDelivery(t, map[string]string{"EmailProvider": "resend", "ResendApiKey": "test-key", "ResendFrom": "sender@example.com"})
	http.DefaultTransport = emailHTTPTransport(func(request *http.Request) (*http.Response, error) {
		var body struct {
			Subject string `json:"subject"`
		}
		require.NoError(t, common.DecodeJson(request.Body, &body))
		subjects = append(subjects, body.Subject)
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{"id":"email-1"}`)), Header: make(http.Header)}, nil
	})

	systemName := map[string]any{"SystemName": common.SystemName}
	for _, tc := range []struct {
		name, path, page, stated, want string
		send                           gin.HandlerFunc
	}{
		{"email code in the page language", "/api/verification?email=visitor@example.com", "fa", "en-US", i18n.LangFa, SendEmailVerification},
		{"email code in a console code's language", "/api/verification?email=visitor@example.com", "zhCN", "fa-IR", i18n.LangZhCN, SendEmailVerification},
		{"email code without a page language", "/api/verification?email=visitor@example.com", "", "fa-IR", i18n.LangFa, SendEmailVerification},
		{"email code in a page language the server does not write", "/api/verification?email=visitor@example.com", "fr", "fa-IR", i18n.LangFa, SendEmailVerification},
		{"reset in the saved language over the page", "/api/reset_password?email=saved@example.com", "en", "zh-CN", i18n.LangFa, SendPasswordResetEmail},
		{"reset in the page language when none is saved", "/api/reset_password?email=unsaved@example.com", "zhTW", "fa-IR", i18n.LangZhTW, SendPasswordResetEmail},
		{"reset without a page language", "/api/reset_password?email=unsaved@example.com", "", "fa-IR", i18n.LangFa, SendPasswordResetEmail},
		{"reset in a page language the server does not write", "/api/reset_password?email=unsaved@example.com", "fr", "zh-CN", i18n.LangZhCN, SendPasswordResetEmail},
	} {
		t.Run(tc.name, func(t *testing.T) {
			subjects = nil
			resetAccountMailLimits(t)
			path := tc.path
			if tc.page != "" {
				path += "&language=" + url.QueryEscape(tc.page)
			}
			response := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(response)
			c.Request = httptest.NewRequest(http.MethodGet, path, nil)
			c.Request.Header.Set("Accept-Language", tc.stated)
			tc.send(c)
			require.Contains(t, response.Body.String(), `"success":true`)
			// The mail is written and sent off the request path.
			require.NoError(t, WaitForAccountEmails(t.Context()))
			require.Len(t, subjects, 1)
			key := i18n.MsgEmailVerificationSubject
			if strings.HasPrefix(tc.path, "/api/reset_password") {
				key = i18n.MsgEmailPasswordResetSubject
			}
			assert.Equal(t, i18n.Translate(tc.want, key, systemName), subjects[0])
		})
	}
}

func TestPasswordResetUsesStoredEmailAndSingleUseToken(t *testing.T) {
	require.NoError(t, i18n.Init())
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&model.User{}, &model.UserSession{}))
	previousDB, previousRedis, previousServerAddress, previousValidMinutes := model.DB, common.RedisEnabled, system_setting.ServerAddress, common.VerificationValidMinutes
	previousLogin := common.PasswordLoginEnabled
	common.PasswordLoginEnabled = true
	model.DB, common.RedisEnabled, system_setting.ServerAddress = db, false, "https://gateway.example"
	t.Cleanup(func() {
		model.DB = previousDB
		common.RedisEnabled = previousRedis
		system_setting.ServerAddress = previousServerAddress
		common.VerificationValidMinutes = previousValidMinutes
		common.PasswordLoginEnabled = previousLogin
		common.DeleteKey("victim+tag@example.com", common.PasswordResetPurpose)
		common.DeleteKey("victim+tag@exámple.com", common.PasswordResetPurpose)
	})

	originalHash, err := common.HashAccountPassword("OriginalPass123!")
	require.NoError(t, err)
	victim := model.User{
		Username:    "victim",
		Password:    originalHash,
		Email:       "Victim+Tag@Example.com",
		AffCode:     "vic1",
		Status:      common.UserStatusEnabled,
		AuthVersion: 1,
	}
	require.NoError(t, db.Create(&victim).Error)
	// Also ensure a look-alike email stored alongside does not confuse lookup.
	require.NoError(t, db.Create(&model.User{
		Username: "other",
		Password: originalHash,
		Email:    "victim+tag@exàmple.com",
		AffCode:  "oth1",
		Status:   common.UserStatusEnabled,
	}).Error)

	type deliveredEmail struct {
		To   []string
		HTML string
	}
	var delivered []deliveredEmail
	failDelivery := false
	var replacementCode string
	configureEmailDelivery(t, map[string]string{
		"EmailProvider": "resend",
		"ResendApiKey":  "test-key",
		"ResendFrom":    "sender@example.com",
	})
	// The mail limits per address read this clock.
	mailClock := time.Now()
	model.ResetPhoneCodesForTest(func() time.Time { return mailClock })
	http.DefaultTransport = emailHTTPTransport(func(request *http.Request) (*http.Response, error) {
		var body struct {
			To   []string `json:"to"`
			HTML string   `json:"html"`
		}
		if err := common.DecodeJson(request.Body, &body); err != nil {
			return nil, err
		}
		delivered = append(delivered, deliveredEmail{To: body.To, HTML: body.HTML})
		if failDelivery {
			if replacementCode != "" {
				common.RegisterVerificationCodeWithKey(model.NormalizeEmail(victim.Email), replacementCode, common.PasswordResetPurpose)
			}
			return &http.Response{StatusCode: http.StatusInternalServerError, Body: io.NopCloser(strings.NewReader(`{"message":"smtp down"}`)), Header: make(http.Header)}, nil
		}
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{"id":"email-1"}`)), Header: make(http.Header)}, nil
	})

	tokenRe := regexp.MustCompile(`https://gateway\.example/user/reset\?email=([^&'"<\s]+)&token=([0-9a-f]+)`)

	// 1. Accent look-alike address does not match victim and sends no mail.
	resp := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(resp)
	ctx.Request = httptest.NewRequest(http.MethodGet, "/api/reset_password?email="+url.QueryEscape("victim+tag@exámple.com"), nil)
	SendPasswordResetEmail(ctx)
	require.NoError(t, WaitForAccountEmails(t.Context()))
	require.Equal(t, http.StatusOK, resp.Code)
	assert.Contains(t, resp.Body.String(), `"success":true`)
	assert.Empty(t, delivered)

	// 2. Preserve the mailbox on file for delivery, but use the normalized key in the URL.
	resp = httptest.NewRecorder()
	ctx, _ = gin.CreateTestContext(resp)
	ctx.Request = httptest.NewRequest(http.MethodGet, "/api/reset_password?email="+url.QueryEscape("VICTIM+TAG@EXAMPLE.COM"), nil)
	SendPasswordResetEmail(ctx)
	require.NoError(t, WaitForAccountEmails(t.Context()))
	require.Equal(t, http.StatusOK, resp.Code)
	require.Len(t, delivered, 1)
	assert.Equal(t, []string{victim.Email}, delivered[0].To)
	matches := tokenRe.FindStringSubmatch(delivered[0].HTML)
	require.Len(t, matches, 3)
	assert.Equal(t, url.QueryEscape("victim+tag@example.com"), matches[1])
	token := matches[2]

	// Closing password login must also block redemption of a previously issued link.
	common.PasswordLoginEnabled = false
	resp = httptest.NewRecorder()
	ctx, _ = gin.CreateTestContext(resp)
	ctx.Request = httptest.NewRequest(http.MethodPost, "/api/user/reset", strings.NewReader(`{"email":"victim+tag@example.com","token":"`+token+`"}`))
	ResetPassword(ctx)
	require.Contains(t, resp.Body.String(), `"message_key":"Password login has been disabled by administrator"`)
	common.PasswordLoginEnabled = true

	// 3. Redeeming with look-alike email fails even with the real token.
	resp = httptest.NewRecorder()
	ctx, _ = gin.CreateTestContext(resp)
	ctx.Request = httptest.NewRequest(http.MethodPost, "/api/user/reset", strings.NewReader(`{"email":"victim+tag@exámple.com","token":"`+token+`"}`))
	ResetPassword(ctx)
	assert.Contains(t, resp.Body.String(), `"success":false`)

	// 4. Redeeming once with the real email resets the password and rotates auth version.
	resp = httptest.NewRecorder()
	ctx, _ = gin.CreateTestContext(resp)
	ctx.Request = httptest.NewRequest(http.MethodPost, "/api/user/reset", strings.NewReader(`{"email":"Victim+Tag@Example.com","token":"`+token+`"}`))
	ResetPassword(ctx)
	require.Equal(t, http.StatusOK, resp.Code)
	var resetResp struct {
		Success bool   `json:"success"`
		Data    string `json:"data"`
	}
	require.NoError(t, common.Unmarshal(resp.Body.Bytes(), &resetResp))
	require.True(t, resetResp.Success)
	require.NotEmpty(t, resetResp.Data)

	var updated model.User
	require.NoError(t, db.First(&updated, victim.Id).Error)
	assert.True(t, common.ValidatePasswordAndHash(resetResp.Data, updated.Password))
	assert.False(t, common.ValidatePasswordAndHash("OriginalPass123!", updated.Password))
	assert.Equal(t, int64(2), updated.AuthVersion)

	// 5. Replaying the same token is rejected.
	resp = httptest.NewRecorder()
	ctx, _ = gin.CreateTestContext(resp)
	ctx.Request = httptest.NewRequest(http.MethodPost, "/api/user/reset", strings.NewReader(`{"email":"victim+tag@example.com","token":"`+token+`"}`))
	ResetPassword(ctx)
	assert.Contains(t, resp.Body.String(), `"success":false`)

	// 6. Failed delivery revokes the generated token so no undelivered code remains active.
	// The wait after the mail of step 2 is over; a mail that was not delivered
	// starts none, so the request after it sends at once.
	mailClock = mailClock.Add(model.AccountMailResendWait + time.Second)
	failDelivery = true
	resp = httptest.NewRecorder()
	ctx, _ = gin.CreateTestContext(resp)
	ctx.Request = httptest.NewRequest(http.MethodGet, "/api/reset_password?email="+url.QueryEscape("victim+tag@example.com"), nil)
	SendPasswordResetEmail(ctx)
	require.NoError(t, WaitForAccountEmails(t.Context()))
	require.Len(t, delivered, 2)
	failedMatches := tokenRe.FindStringSubmatch(delivered[1].HTML)
	require.Len(t, failedMatches, 3)
	assert.False(t, common.VerifyCodeWithKey("victim+tag@example.com", failedMatches[2], common.PasswordResetPurpose))

	// A late delivery failure must not revoke the code issued by a newer request.
	replacementCode = common.GenerateVerificationCode(0)
	ctx, _ = gin.CreateTestContext(httptest.NewRecorder())
	ctx.Request = httptest.NewRequest(http.MethodGet, "/api/reset_password?email="+url.QueryEscape(victim.Email), nil)
	SendPasswordResetEmail(ctx)
	require.NoError(t, WaitForAccountEmails(t.Context()))
	require.Len(t, delivered, 3)
	assert.True(t, common.ConsumeCodeWithKey(model.NormalizeEmail(victim.Email), replacementCode, common.PasswordResetPurpose))

	// 7. Expired token is rejected and cleared.
	failDelivery = false
	common.VerificationValidMinutes = 0
	common.RegisterVerificationCodeWithKey("victim+tag@example.com", "expired-token-value", common.PasswordResetPurpose)
	resp = httptest.NewRecorder()
	ctx, _ = gin.CreateTestContext(resp)
	ctx.Request = httptest.NewRequest(http.MethodPost, "/api/user/reset", strings.NewReader(`{"email":"victim+tag@example.com","token":"expired-token-value"}`))
	ResetPassword(ctx)
	assert.Contains(t, resp.Body.String(), `"success":false`)
}

// The reset mail is written in the reader's language and direction, inside the
// administrator's frame for that language, with a plain-text part, and goes to
// the address on file, whatever case the request typed it in.
func TestPasswordResetMailIsWrittenInTheReadersDirection(t *testing.T) {
	require.NoError(t, i18n.Init())
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&model.User{}))
	previousDB, previousRedis, previousAddress := model.DB, common.RedisEnabled, system_setting.ServerAddress
	previousName, previousMinutes := common.SystemName, common.VerificationValidMinutes
	login := common.PasswordLoginEnabled
	model.DB, common.RedisEnabled, system_setting.ServerAddress = db, false, "https://gateway.example"
	common.SystemName, common.VerificationValidMinutes, common.PasswordLoginEnabled = "Gateway", 15, true
	t.Cleanup(func() {
		model.DB, common.RedisEnabled, system_setting.ServerAddress = previousDB, previousRedis, previousAddress
		common.SystemName, common.VerificationValidMinutes, common.PasswordLoginEnabled = previousName, previousMinutes, login
		common.DeleteKey("reader@example.com", common.PasswordResetPurpose)
	})
	reader := model.User{Username: "reader", Email: "Reader@Example.com", AffCode: "rdr1", Status: common.UserStatusEnabled}
	reader.SetSetting(dto.UserSetting{Language: "fa"})
	require.NoError(t, db.Create(&reader).Error)

	configureEmailDelivery(t, map[string]string{"EmailProvider": "resend", "ResendApiKey": "test-key", "ResendFrom": "sender@example.com",
		common.EmailFrameOption: `{"*":"<div class=\"frame\">{{body}}</div>","fa":"<div class=\"frame-fa\" dir=\"{{dir}}\">{{body}}</div>"}`})
	var to []string
	sent, text := "", ""
	http.DefaultTransport = emailHTTPTransport(func(request *http.Request) (*http.Response, error) {
		var body struct {
			To   []string `json:"to"`
			HTML string   `json:"html"`
			Text string   `json:"text"`
		}
		require.NoError(t, common.DecodeJson(request.Body, &body))
		to, sent, text = body.To, body.HTML, body.Text
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{"id":"email-1"}`)), Header: make(http.Header)}, nil
	})

	response := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(response)
	ctx.Request = httptest.NewRequest(http.MethodGet, "/api/reset_password?email="+url.QueryEscape("READER@example.com"), nil)
	ctx.Request.Header.Set("Accept-Language", "en")
	SendPasswordResetEmail(ctx)
	require.Contains(t, response.Body.String(), `"success":true`)
	require.NoError(t, WaitForAccountEmails(t.Context()))

	assert.Equal(t, []string{"Reader@Example.com"}, to, "the mail goes to the address on file")
	const rtl = ` dir="rtl" style="direction:rtl;text-align:right"`
	assert.True(t, strings.HasPrefix(sent, `<div class="frame-fa" dir="rtl"><div lang="fa"`+rtl+`>`), "the Persian frame holds the mail: %s", sent)
	assert.True(t, strings.HasSuffix(sent, `</div></div>`), sent)
	assert.Equal(t, 4, strings.Count(sent, `<p`+rtl+`>`), sent)
	link := regexp.MustCompile(`https://gateway\.example/user/reset\?email=reader%40example\.com&amp;token=[0-9a-f]+`)
	assert.Regexp(t, `<span dir="ltr">`+link.String()+`</span>`, sent, "the link written out stays whole in a right-to-left mail")
	assert.Regexp(t, `https://gateway\.example/user/reset\?email=reader%40example\.com&token=[0-9a-f]+`, text, "the plain-text part carries the link")
	assert.NotContains(t, text, "<span", "the plain-text part has no markup")
}

// smtpMailParts reads a message the fake SMTP server received: it must be
// multipart/alternative, and its parts are returned by content type in order,
// decoded.
func smtpMailParts(t *testing.T, raw string) (types []string, contents []string) {
	t.Helper()
	message, err := mail.ReadMessage(strings.NewReader(raw))
	require.NoError(t, err)
	mediaType, params, err := mime.ParseMediaType(message.Header.Get("Content-Type"))
	require.NoError(t, err)
	require.Equal(t, "multipart/alternative", mediaType)
	reader := multipart.NewReader(message.Body, params["boundary"])
	for part, err := reader.NextPart(); err == nil; part, err = reader.NextPart() {
		content, err := io.ReadAll(part)
		require.NoError(t, err)
		types = append(types, part.Header.Get("Content-Type"))
		contents = append(contents, string(content))
	}
	return types, contents
}

// The sign-up code and the reset link go out through the base's delivery path,
// off the request path, over SMTP: each is multipart/alternative with its plain
// text first, and its HTML is the administrator's frame for the reader's
// language around a body written in that language's direction.
func TestAccountMailsOverSMTPAreFramedDirectionalAndPlainText(t *testing.T) {
	db := setupManageUserTestDB(t)
	previousAddress, previousName, previousMinutes := system_setting.ServerAddress, common.SystemName, common.VerificationValidMinutes
	register, password, verification, login := common.RegisterEnabled, common.PasswordRegisterEnabled, common.EmailVerificationEnabled, common.PasswordLoginEnabled
	system_setting.ServerAddress, common.SystemName, common.VerificationValidMinutes = "https://gateway.example", "Gateway", 10
	common.RegisterEnabled, common.PasswordRegisterEnabled, common.EmailVerificationEnabled, common.PasswordLoginEnabled = true, true, true, true
	t.Cleanup(func() {
		system_setting.ServerAddress, common.SystemName, common.VerificationValidMinutes = previousAddress, previousName, previousMinutes
		common.RegisterEnabled, common.PasswordRegisterEnabled, common.EmailVerificationEnabled, common.PasswordLoginEnabled = register, password, verification, login
		common.DeleteKey("new@example.com", common.EmailVerificationPurpose)
		common.DeleteKey("reader@example.com", common.PasswordResetPurpose)
	})
	reader := model.User{Username: "reader", Email: "reader@example.com", AffCode: "rdr2", Status: common.UserStatusEnabled}
	reader.SetSetting(dto.UserSetting{Language: "en"})
	require.NoError(t, db.Create(&reader).Error)
	configureEmailDelivery(t, map[string]string{"EmailProvider": "smtp",
		common.EmailFrameOption: `{"*":"<div class=\"frame\" dir=\"{{dir}}\">{{body}}</div>","fa":"<div class=\"frame-fa\" dir=\"{{dir}}\">{{body}}</div>"}`})
	mailbox := newSecurityMailbox(t)
	engine := gin.New()
	engine.GET("/api/verification", SendEmailVerification)
	engine.GET("/api/reset_password", SendPasswordResetEmail)
	request := func(path, acceptLanguage string) {
		recorder := httptest.NewRecorder()
		httpRequest := httptest.NewRequest(http.MethodGet, path, nil)
		httpRequest.Header.Set("Accept-Language", acceptLanguage)
		engine.ServeHTTP(recorder, httpRequest)
		assert.JSONEq(t, `{"success":true,"message":""}`, recorder.Body.String())
		require.NoError(t, WaitForAccountEmails(t.Context()))
	}

	request("/api/verification?email=new@example.com", "fa-IR")
	mailbox.mutex.Lock()
	require.Len(t, mailbox.raw["new@example.com"], 1)
	raw := mailbox.raw["new@example.com"][0]
	mailbox.mutex.Unlock()
	types, contents := smtpMailParts(t, raw)
	require.Equal(t, []string{"text/plain; charset=UTF-8", "text/html; charset=UTF-8"}, types)
	const rtl = ` dir="rtl" style="direction:rtl;text-align:right"`
	html := contents[1]
	assert.True(t, strings.HasPrefix(html, `<div class="frame-fa" dir="rtl"><div lang="fa"`+rtl+`>`), html)
	code := regexp.MustCompile(`<strong>([0-9a-f]{6})</strong>`).FindStringSubmatch(html)
	require.Len(t, code, 2)
	assert.Regexp(t, `(?m)^`+code[1]+`\r?$`, contents[0], "the plain text has the code on a line of its own")
	assert.Contains(t, contents[0], "کد تأیید شما")
	assert.NotRegexp(t, `</?(a|p|div|span|strong)\b`, contents[0], "the plain-text part has no markup")

	request("/api/reset_password?email=reader@example.com", "fa-IR")
	mailbox.mutex.Lock()
	require.Len(t, mailbox.raw["reader@example.com"], 1)
	raw = mailbox.raw["reader@example.com"][0]
	mailbox.mutex.Unlock()
	types, contents = smtpMailParts(t, raw)
	require.Equal(t, []string{"text/plain; charset=UTF-8", "text/html; charset=UTF-8"}, types)
	const ltr = ` dir="ltr" style="direction:ltr;text-align:left"`
	html = contents[1]
	assert.True(t, strings.HasPrefix(html, `<div class="frame" dir="ltr"><div lang="en"`+ltr+`>`), "the reader's own language wins: %s", html)
	assert.Regexp(t, `<span dir="ltr">https://gateway\.example/user/reset\?email=reader%40example\.com&amp;token=[0-9a-f]+</span>`, html)
	assert.Regexp(t, `https://gateway\.example/user/reset\?email=reader%40example\.com&token=[0-9a-f]+`, contents[0])
	assert.NotRegexp(t, `</?(a|p|div|span|strong)\b`, contents[0], "the plain-text part has no markup")
}

// One address gets one mail of a kind in the resend wait and a few in a day.
// A request over that is answered like every other and sends nothing, a mail
// that was not delivered does not count, and while the code or the link can
// still be used a new mail carries the same one.
func TestAccountMailsAreLimitedPerAddressAndKeepTheirCode(t *testing.T) {
	for _, store := range []string{"memory", "redis"} {
		t.Run(store, func(t *testing.T) {
			db := setupManageUserTestDB(t)
			const visitor, member = "visitor@example.org", "member@example.org"
			require.NoError(t, db.Create(&model.User{Username: "member", Email: member, Status: common.UserStatusEnabled}).Error)
			register, password := common.RegisterEnabled, common.PasswordRegisterEnabled
			verification, login := common.EmailVerificationEnabled, common.PasswordLoginEnabled
			serverAddress := system_setting.ServerAddress
			common.RegisterEnabled, common.PasswordRegisterEnabled = true, true
			common.EmailVerificationEnabled, common.PasswordLoginEnabled = true, true
			system_setting.ServerAddress = "https://gateway.example"
			t.Cleanup(func() {
				common.RegisterEnabled, common.PasswordRegisterEnabled = register, password
				common.EmailVerificationEnabled, common.PasswordLoginEnabled = verification, login
				system_setting.ServerAddress = serverAddress
				common.DeleteKey(visitor, common.EmailVerificationPurpose)
				common.DeleteKey(member, common.PasswordResetPurpose)
			})
			configureEmailDelivery(t, map[string]string{"EmailProvider": "resend", "ResendApiKey": "test-key", "ResendFrom": "sender@example.org"})

			// The limits read this clock; the Redis store is moved with it.
			now := time.Now()
			model.ResetPhoneCodesForTest(func() time.Time { return now })
			var server *miniredis.Miniredis
			if store == "redis" {
				server = miniredis.RunT(t)
				client := redis.NewClient(&redis.Options{Addr: server.Addr()})
				previousClient := common.RDB
				common.RedisEnabled, common.RDB = true, client
				t.Cleanup(func() {
					_ = client.Close()
					common.RedisEnabled, common.RDB = false, previousClient
				})
			}
			advance := func(duration time.Duration) {
				now = now.Add(duration)
				if server != nil {
					server.FastForward(duration)
				}
			}
			afterTheWait := model.AccountMailResendWait + time.Second

			var mailed []string
			failDelivery := false
			secret := regexp.MustCompile(`<strong>([0-9a-f]{6})</strong>|[?&]token=([0-9a-f-]+)`)
			http.DefaultTransport = emailHTTPTransport(func(req *http.Request) (*http.Response, error) {
				var mail struct{ HTML string }
				if err := common.DecodeJson(req.Body, &mail); err != nil {
					return nil, err
				}
				match := secret.FindStringSubmatch(mail.HTML)
				if len(match) != 3 {
					return nil, errors.New("the mail holds no code and no link")
				}
				mailed = append(mailed, match[1]+match[2])
				if failDelivery {
					return nil, errors.New("delivery unavailable")
				}
				return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{"id":"sent"}`))}, nil
			})
			engine := gin.New()
			engine.GET("/api/verification", SendEmailVerification)
			engine.GET("/api/reset_password", SendPasswordResetEmail)
			ask := func(path string) *httptest.ResponseRecorder {
				rec := httptest.NewRecorder()
				engine.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
				require.NoError(t, WaitForAccountEmails(t.Context()))
				return rec
			}

			for _, kind := range []struct {
				name, path, noMailPath, address, purpose string
			}{
				// An address with an account gets no sign-up code, and one
				// without an account gets no reset link.
				{"sign-up code", "/api/verification?email=" + visitor, "/api/verification?email=" + member, visitor, common.EmailVerificationPurpose},
				{"reset link", "/api/reset_password?email=" + member, "/api/reset_password?email=" + visitor, member, common.PasswordResetPurpose},
			} {
				t.Run(kind.name, func(t *testing.T) {
					mailed = nil
					sameAnswer := func(want, got *httptest.ResponseRecorder) {
						t.Helper()
						assert.Equal(t, want.Code, got.Code)
						assert.Equal(t, want.Header(), got.Header())
						assert.Equal(t, want.Body.String(), got.Body.String())
					}
					usable := func(code string) bool {
						return common.VerifyCodeWithKey(kind.address, code, kind.purpose)
					}

					first := ask(kind.path)
					require.Len(t, mailed, 1)
					code := mailed[0]
					assert.JSONEq(t, `{"success":true,"message":""}`, first.Body.String())

					// Inside the wait nothing is sent and the code stays.
					sameAnswer(first, ask(kind.path))
					advance(model.AccountMailResendWait - time.Second)
					sameAnswer(first, ask(kind.path))
					sameAnswer(first, ask(kind.noMailPath))
					require.Len(t, mailed, 1)
					assert.True(t, usable(code), "the code of the first mail is still the one to enter")

					// After the wait the same code is mailed again.
					advance(2 * time.Second)
					sameAnswer(first, ask(kind.path))
					require.Len(t, mailed, 2)
					assert.Equal(t, code, mailed[1])
					assert.True(t, usable(code))

					// A mail that was not delivered starts no wait, is not
					// counted and leaves the code that was delivered before.
					advance(afterTheWait)
					failDelivery = true
					sameAnswer(first, ask(kind.path))
					failDelivery = false
					require.Len(t, mailed, 3)
					sameAnswer(first, ask(kind.path))
					require.Len(t, mailed, 4)
					assert.True(t, usable(code))

					// Three mails were delivered. The rest of the day's mails
					// go out, each after the wait, and then no more.
					for delivered := 3; delivered < model.AccountMailDailyLimit; delivered++ {
						advance(afterTheWait)
						ask(kind.path)
					}
					require.Len(t, mailed, model.AccountMailDailyLimit+1)
					advance(afterTheWait)
					sameAnswer(first, ask(kind.path))
					advance(time.Hour)
					sameAnswer(first, ask(kind.path))
					require.Len(t, mailed, model.AccountMailDailyLimit+1, "the address has had its mails of the day")
					for _, each := range mailed {
						assert.Equal(t, code, each)
					}

					// A day after the first of them the address gets mail again.
					advance(23 * time.Hour)
					sameAnswer(first, ask(kind.path))
					assert.Len(t, mailed, model.AccountMailDailyLimit+2)
				})
			}
		})
	}
}
