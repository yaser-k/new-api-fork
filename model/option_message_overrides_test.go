package model

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The option that replaces server messages is checked when it is saved and
// takes effect when it is loaded, as on start and on every sync of options.
func TestMessageTextOverridesOptionIsValidatedAndLoaded(t *testing.T) {
	require.NoError(t, i18n.Init())
	common.OptionMapRWMutex.Lock()
	if common.OptionMap == nil {
		common.OptionMap = map[string]string{}
	}
	common.OptionMapRWMutex.Unlock()
	t.Cleanup(func() {
		require.NoError(t, updateOptionMap(i18n.TextOverridesOptionKey, "{}"))
	})
	shipped := i18n.Translate(i18n.LangEn, i18n.MsgAuthUserBanned)

	err := validateOptionValue(i18n.TextOverridesOptionKey, `{"en": {"auth.user_baned": "Account closed"}}`)
	require.Error(t, err)
	assert.Contains(t, err.Error(), `"auth.user_baned"`)

	value := `{"en": {"auth.user_banned": "Account closed"}}`
	require.NoError(t, validateOptionValue(i18n.TextOverridesOptionKey, value))
	require.NoError(t, updateOptionMap(i18n.TextOverridesOptionKey, value))

	assert.Equal(t, "Account closed", i18n.Translate(i18n.LangEn, i18n.MsgAuthUserBanned))
	common.OptionMapRWMutex.RLock()
	assert.Equal(t, value, common.OptionMap[i18n.TextOverridesOptionKey])
	common.OptionMapRWMutex.RUnlock()

	require.NoError(t, updateOptionMap(i18n.TextOverridesOptionKey, "{}"))
	assert.Equal(t, shipped, i18n.Translate(i18n.LangEn, i18n.MsgAuthUserBanned))
}
