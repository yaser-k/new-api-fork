package i18n

import (
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
)

// The web console saves its own language codes (zhCN, zhTW, fa, fr, ...) in
// the user setting; backend messages must follow them, and languages without a
// backend locale fall back to English.
func TestLanguageFromUserSetting(t *testing.T) {
	require.NoError(t, Init())
	for _, tc := range []struct {
		saved string
		want  string
	}{
		{"zhCN", LangZhCN},
		{"zhTW", LangZhTW},
		{"zh-HK", LangZhTW},
		{"zh_TW", LangZhTW},
		{"zh_HK", LangZhTW},
		{"zh-Hant-TW", LangZhTW},
		{"zh", LangZhCN},
		{"en", LangEn},
		{"fa", LangFa},
		{"fa-IR", LangFa},
		{"fa_IR", LangFa},
		{"fr", LangEn},
		{"ja", LangEn},
	} {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest("GET", "/v1/chat/completions", nil)
		c.Set(string(constant.ContextKeyUserSetting), dto.UserSetting{Language: tc.saved})
		assert.Equal(t, tc.want, StatedLang(c), tc.saved)
	}
}

// TokenAuth puts the user's settings into the request. A user who saved no
// language must not be loaded again, which would cost a cache or database read
// on every relay request; a request without loaded settings still loads them.
func TestStatedLangLoadsTheUserOnlyWithoutLoadedSettings(t *testing.T) {
	previous := userLangLoaderFunc
	t.Cleanup(func() { userLangLoaderFunc = previous })
	loads := 0
	SetUserLangLoader(func(int) string {
		loads++
		return "zhTW"
	})

	relay, _ := gin.CreateTestContext(httptest.NewRecorder())
	relay.Request = httptest.NewRequest("POST", "/v1/chat/completions", nil)
	relay.Set("id", 7)
	relay.Set(string(constant.ContextKeyUserSetting), dto.UserSetting{})
	assert.Equal(t, "", StatedLang(relay))
	assert.Zero(t, loads)

	dashboard, _ := gin.CreateTestContext(httptest.NewRecorder())
	dashboard.Request = httptest.NewRequest("GET", "/api/user/self", nil)
	dashboard.Set("id", 7)
	assert.Equal(t, LangZhTW, StatedLang(dashboard))
	assert.Equal(t, 1, loads)
}

// A saved language or an Accept-Language header selects the language of a
// backend message. A reader who states neither gets DEFAULT_LANGUAGE, which is
// English when unset.
func TestBackendMessageLanguage(t *testing.T) {
	require.NoError(t, Init())
	t.Cleanup(func() { common.DefaultLanguage = "" })
	quota := map[string]any{"Remaining": "$0.10"}
	const english = "Insufficient user quota, remaining quota: $0.10"
	const chinese = "用户额度不足, 剩余额度: $0.10"
	// The amount is isolated (FSI ... PDI) so it keeps its order in right-to-left text.
	const persian = "سهمیۀ کاربر کافی نیست؛ سهمیۀ باقی‌مانده: \u2068$0.10\u2069"
	for _, tc := range []struct {
		name            string
		defaultLanguage string
		saved           string
		acceptLanguage  string
		want            string
	}{
		{"nothing stated", "", "", "", english},
		{"no preference header", "", "", "*", english},
		{"nothing stated with a Chinese default", "zh-CN", "", "", chinese},
		{"nothing stated with an English default", "en", "", "", english},
		{"header wins over the default", "zh-CN", "", "en-US,en;q=0.9", english},
		{"header in a language without a locale", "zh-CN", "", "fr-FR", english},
		{"saved language wins over the header", "", "zhTW", "en-US", "使用者額度不足，剩餘額度：$0.10"},
		{"saved language", "zh-CN", "en", "", english},
		{"saved Persian", "", "fa", "en-US", persian},
		{"Persian header", "", "", "fa-IR,fa;q=0.9,en;q=0.8", persian},
		{"nothing stated with a Persian default", "fa", "", "", persian},
		{"header wins over a Persian default", "fa", "", "en-US", english},
	} {
		t.Run(tc.name, func(t *testing.T) {
			common.DefaultLanguage = tc.defaultLanguage
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest("POST", "/v1/chat/completions", nil)
			if tc.acceptLanguage != "" {
				c.Request.Header.Set("Accept-Language", tc.acceptLanguage)
			}
			if tc.saved != "" {
				c.Set(string(constant.ContextKeyUserSetting), dto.UserSetting{Language: tc.saved})
			}
			assert.Equal(t, tc.want, T(c, MsgQuotaUserInsufficient, quota))
		})
	}
}

// A key missing from a locale, or a template that does not parse, reaches
// clients as the raw key.
func TestLocalesRenderEveryKey(t *testing.T) {
	require.NoError(t, Init())
	keysFile, err := parser.ParseFile(token.NewFileSet(), "keys.go", nil, parser.SkipObjectResolution)
	require.NoError(t, err)
	var declared []string
	ast.Inspect(keysFile, func(node ast.Node) bool {
		if spec, ok := node.(*ast.ValueSpec); ok {
			for _, value := range spec.Values {
				if literal, ok := value.(*ast.BasicLit); ok {
					key, err := strconv.Unquote(literal.Value)
					require.NoError(t, err)
					declared = append(declared, key)
				}
			}
		}
		return true
	})
	slices.Sort(declared)

	keysByLang := make(map[string][]string)
	for _, lang := range SupportedLanguages() {
		data, err := localeFS.ReadFile("locales/" + lang + ".yaml")
		require.NoError(t, err)
		var messages map[string]string
		require.NoError(t, yaml.Unmarshal(data, &messages))
		for key := range messages {
			keysByLang[lang] = append(keysByLang[lang], key)
		}
		slices.Sort(keysByLang[lang])
	}
	for _, lang := range SupportedLanguages() {
		assert.Equal(t, declared, keysByLang[lang], lang)
		for _, key := range keysByLang[lang] {
			text := Translate(lang, key, map[string]any{})
			assert.NotEqual(t, key, text, "%s %s", lang, key)
			assert.False(t, strings.Contains(text, "{{"), "%s %s: %s", lang, key, text)
		}
	}
}

// A mail names the language its text is written in, and the wrapper and every
// paragraph carry that language's direction: a right-to-left language reads
// right to left and a left-to-right one keeps its layout. A language without a
// backend locale is written, and laid out, in English.
func TestEmailBodyCarriesLanguageAndDirection(t *testing.T) {
	require.NoError(t, Init())
	previous := common.DefaultLanguage
	t.Cleanup(func() { common.DefaultLanguage = previous })
	common.DefaultLanguage = ""
	const ltr = ` dir="ltr" style="direction:ltr;text-align:left"`
	const rtl = ` dir="rtl" style="direction:rtl;text-align:right"`

	assert.Equal(t, common.EmailBody(`<div lang="en"`+ltr+`><p`+ltr+`>Hello.</p><p`+ltr+`>Bye.</p></div>`), EmailBody("en-US", "Hello.", "Bye."))
	assert.Equal(t, common.EmailBody(`<div lang="fa"`+rtl+`><p`+rtl+`>سلام.</p><p`+rtl+`>خداحافظ.</p></div>`), emailBodyIn("fa", []string{"سلام.", "خداحافظ."}))

	for _, tc := range []struct {
		defaultLanguage string
		lang            string
		want            string
	}{
		{"", "fr", `<div lang="en"` + ltr + `>`},
		{"", "zhTW", `<div lang="zh-TW"` + ltr + `>`},
		{"", "", `<div lang="en"` + ltr + `>`},
		{"zh-CN", "", `<div lang="zh-CN"` + ltr + `>`},
	} {
		common.DefaultLanguage = tc.defaultLanguage
		assert.True(t, strings.HasPrefix(string(EmailBody(tc.lang, "x")), tc.want), "%q with default %q", tc.lang, tc.defaultLanguage)
	}

	// The direction comes from the script a language tag names or implies.
	for lang, direction := range map[string]string{
		"ar-EG": rtl, "he": rtl, "ur": rtl, "ckb": rtl, "az-Arab": rtl, "dv": rtl,
		"ku": ltr, "az": ltr, "zh-CN": ltr, "ja": ltr,
	} {
		assert.Equal(t, common.EmailBody(`<div lang="`+lang+`"`+direction+`></div>`), emailBodyIn(lang, nil), lang)
	}
}

// A code, a link or a host name stays whole and left to right inside a mail of
// either direction: escaped, and with no added character to be copied with it.
func TestEmailLTRKeepsLeftToRightTextWhole(t *testing.T) {
	assert.Equal(t, `<span dir="ltr">https://example.org/user/reset?email=a@example.org&amp;token=3fa9</span>`,
		EmailLTR("https://example.org/user/reset?email=a@example.org&token=3fa9"))
	assert.Equal(t, `<span dir="ltr">&lt;b&gt;3fa9c1</span>`, EmailLTR("<b>3fa9c1"))
}

// A code is a block of its own, placed as it is between the paragraphs of a
// mail of either direction: centred, left to right, large, bold and monospace,
// its characters spaced by letter-spacing, its background set with a text
// colour, and holding no character but the escaped code, marked strong.
func TestEmailCodeIsABlockOfItsOwn(t *testing.T) {
	const block = `<div dir="ltr" style="direction:ltr;text-align:center;margin:16px 0;padding:12px 16px;` +
		`background-color:#f3f4f6;color:#111827;font-family:ui-monospace,SFMono-Regular,Menlo,Consolas,'Liberation Mono','Courier New',monospace;` +
		`font-size:28px;font-weight:bold;line-height:1.4;letter-spacing:6px">`
	assert.Equal(t, block+`<strong>3fa9c1</strong></div>`, EmailCode("3fa9c1"))
	assert.Equal(t, block+`<strong>&lt;b&gt;3fa9</strong></div>`, EmailCode("<b>3fa9"))

	const rtl = ` dir="rtl" style="direction:rtl;text-align:right"`
	assert.Equal(t, common.EmailBody(`<div lang="fa"`+rtl+`><p`+rtl+`>کد تأیید</p>`+block+`<strong>3fa9c1</strong></div><p`+rtl+`>خداحافظ.</p></div>`),
		emailBodyIn("fa", []string{"کد تأیید", EmailCode("3fa9c1"), "خداحافظ."}))
}

// Web console responses carry the English source text as message_key plus its
// params, and the web console translates them. The backend sends the same body
// whatever language the request asks for.
func TestWebConsoleMessageResponse(t *testing.T) {
	require.NoError(t, Init())
	for _, tc := range []struct {
		name string
		err  error
		want string
	}{
		{
			name: "params",
			err:  common.NewMessage("Channel {{name}} (#{{id}}) does not exist", map[string]any{"name": "{{id}}", "id": 7}),
			want: `{"success":false,"message":"Channel {{id}} (#7) does not exist","message_key":"Channel {{name}} (#{{id}}) does not exist","message_params":{"id":7,"name":"{{id}}"}}`,
		},
		{
			name: "no params",
			err:  common.NewMessage("Invalid parameters"),
			want: `{"success":false,"message":"Invalid parameters","message_key":"Invalid parameters"}`,
		},
		{
			name: "plain error",
			err:  errors.New("record not found"),
			want: `{"success":false,"message":"record not found"}`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			recorder := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(recorder)
			c.Request = httptest.NewRequest("GET", "/api/channel/7", nil)
			c.Request.Header.Set("Accept-Language", "zh-CN")
			common.ApiError(c, tc.err)
			assert.JSONEq(t, tc.want, recorder.Body.String())
		})
	}
}

// Server log lines are English. DEFAULT_LANGUAGE=zh-CN prints the Chinese text of
// the lines that have one in common/log_text.zh-CN.json; Persian has none.
func TestServerLogLanguage(t *testing.T) {
	t.Cleanup(func() { common.SetLogLanguage("") })
	const line = "channel #%d has %d unfinished tasks"
	assert.Equal(t, "channel #7 has 2 unfinished tasks", common.LogText(line, 7, 2))
	common.SetLogLanguage("zh-CN")
	assert.Equal(t, "渠道 #7 未完成的任务有: 2", common.LogText(line, 7, 2))
	assert.Equal(t, "a line without a Chinese text: x", common.LogText("a line without a Chinese text: %s", "x"))
	assert.Equal(t, "任务进度轮询开始", common.LogText("task progress polling started"))
	common.SetLogLanguage("en")
	assert.Equal(t, "channel #7 has 2 unfinished tasks", common.LogText(line, 7, 2))
	common.SetLogLanguage("fa")
	assert.Equal(t, "channel #7 has 2 unfinished tasks", common.LogText(line, 7, 2))
}

// An operator replaces the text of a shipped message in one language. The
// replacement is written like the shipped text, with the same fields; other
// languages and other messages keep their shipped text, and an empty value
// brings every shipped text back.
func TestTextOverridesReplaceShippedMessages(t *testing.T) {
	require.NoError(t, Init())
	t.Cleanup(func() { LoadTextOverridesFromJSONString("") })
	data := map[string]any{"Prompt": "Low", "Quota": "12"}
	shippedEn := Translate(LangEn, MsgNotifyQuotaLowBark, data)
	shippedFa := Translate(LangFa, MsgNotifyQuotaLowBark, data)
	shippedTitle := Translate(LangEn, MsgNotifyQuotaLowTitle)

	value := `{"en": {"notify.quota_low_bark": "{{.Prompt}}: {{.Quota}} left. Buy more soon", "auth.user_banned": "Account closed"}}`
	require.NoError(t, ValidateTextOverridesJSON(value))
	LoadTextOverridesFromJSONString(value)

	assert.Equal(t, "Low: 12 left. Buy more soon", Translate(LangEn, MsgNotifyQuotaLowBark, data))
	assert.Equal(t, "Account closed", Translate(LangEn, MsgAuthUserBanned))
	assert.Equal(t, shippedFa, Translate(LangFa, MsgNotifyQuotaLowBark, data))
	assert.Equal(t, shippedTitle, Translate(LangEn, MsgNotifyQuotaLowTitle))
	// A reader who stated a regional form of the language gets the same text.
	assert.Equal(t, "Account closed", Translate("en-GB", MsgAuthUserBanned))
	// A caller that gives no value for a field of the replacement gets the
	// shipped text, never a half-written one.
	assert.NotContains(t, Translate(LangEn, MsgNotifyQuotaLowBark), "Buy more soon")

	LoadTextOverridesFromJSONString("{}")
	assert.Equal(t, shippedEn, Translate(LangEn, MsgNotifyQuotaLowBark, data))
	assert.NotEqual(t, "Account closed", Translate(LangEn, MsgAuthUserBanned))
}

func TestTextOverridesAreCheckedBeforeSaving(t *testing.T) {
	require.NoError(t, Init())
	entries := func(count int, text string) string {
		texts := make(map[string]string, count)
		for i := range count {
			texts["key "+strconv.Itoa(i)] = text
		}
		value, err := common.Marshal(map[string]map[string]string{LangEn: texts})
		require.NoError(t, err)
		return string(value)
	}
	longest := strings.Repeat("é", 2000)
	one := func(lang, key, text string) string {
		value, err := common.Marshal(map[string]map[string]string{lang: {key: text}})
		require.NoError(t, err)
		return string(value)
	}

	for _, tc := range []struct {
		name    string
		value   string
		wantErr string
	}{
		{name: "an empty value clears the setting", value: ""},
		{name: "an empty object clears the setting", value: "{}"},
		{name: "a text with the fields of the shipped message", value: one(LangFa, MsgNotifyQuotaLowEmail, "{{.Prompt}} {{.Quota}} <a href='{{.Link}}'>{{.Link}}</a>")},
		{name: "a text that leaves a field out", value: one(LangZhCN, MsgNotifyQuotaLowEmail, "{{.Prompt}}")},
		{name: "a text of 2000 characters", value: one(LangEn, MsgAuthUserBanned, longest)},
		{name: "a text of 2001 characters", value: one(LangEn, MsgAuthUserBanned, longest+"é"), wantErr: "2000"},
		{name: "a language the server does not write", value: one("fr", MsgAuthUserBanned, "Compte fermé"), wantErr: `"fr"`},
		{name: "a message the server does not ship", value: one(LangEn, "auth.user_baned", "Account closed"), wantErr: `"auth.user_baned"`},
		{name: "a field the shipped message does not have", value: one(LangEn, MsgNotifyQuotaLowBark, "{{.Prompt}} {{.Qouta}}"), wantErr: `"notify.quota_low_bark"`},
		{name: "a text that is not a valid template", value: one(LangEn, MsgNotifyQuotaLowBark, "{{.Prompt"), wantErr: `"notify.quota_low_bark"`},
		{name: "an empty text", value: one(LangEn, MsgAuthUserBanned, " "), wantErr: `"auth.user_banned"`},
		{name: "more texts than one language may replace", value: entries(201, "text"), wantErr: "200"},
		{name: "a value that is not an object of objects", value: `{"en":"text"}`, wantErr: "JSON object"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := ValidateTextOverridesJSON(tc.value)
			if tc.wantErr == "" {
				assert.NoError(t, err)
				return
			}
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.wantErr)
		})
	}
}

// A stored value is loaded as it is found. An entry that would not pass the
// check (written straight into the database, or shipped fields that changed in
// a later version) is left out, and the others still apply.
func TestTextOverridesLoadSkipsEntriesThatDoNotRender(t *testing.T) {
	require.NoError(t, Init())
	t.Cleanup(func() { LoadTextOverridesFromJSONString("") })

	LoadTextOverridesFromJSONString(`{"en": {"auth.user_banned": "Account closed", "notify.quota_low_bark": "{{.Nothing}}", "no.such.message": "x"}, "fr": {"auth.user_banned": "Compte fermé"}}`)

	assert.Equal(t, "Account closed", Translate(LangEn, MsgAuthUserBanned))
	assert.Contains(t, Translate(LangEn, MsgNotifyQuotaLowBark, map[string]any{"Prompt": "Low", "Quota": "12"}), "Low")
	assert.Equal(t, "no.such.message", Translate(LangEn, "no.such.message"))

	LoadTextOverridesFromJSONString(`not json`)
	assert.NotEqual(t, "Account closed", Translate(LangEn, MsgAuthUserBanned))
}
