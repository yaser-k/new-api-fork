package controller

import (
	"net/http"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/config"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A user's own data carries the display names the operator gave the user's
// group, the ones the pricing page and the plan cards use, so the profile can
// name the group instead of showing its key. A group without names carries
// none.
func TestSelfDataNamesTheUsersGroup(t *testing.T) {
	user, identity := setupSecurityEnrollmentTest(t)
	originalGeneral := *operation_setting.GetGeneralSetting()
	t.Cleanup(func() { *operation_setting.GetGeneralSetting() = originalGeneral })
	require.NoError(t, config.UpdateConfigFromMap(config.GlobalConfig.Get("general_setting"), map[string]string{
		"pricing_group_labels": `{"partner":{"en":"Partner","fr":"Partenaire"}}`,
	}))

	for _, test := range []struct {
		group string
		want  map[string]string
	}{
		{group: "partner", want: map[string]string{"en": "Partner", "fr": "Partenaire"}},
		{group: "internal", want: nil},
	} {
		t.Run(test.group, func(t *testing.T) {
			require.NoError(t, model.DB.Model(&model.User{}).Where("id = ?", user.Id).Update("group", test.group).Error)

			response := securityEnrollmentRequest(http.MethodGet, "/api/user/self", "", "", identity, GetSelf)

			var result securityEnrollmentResponse
			require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
			require.True(t, result.Success, response.Body.String())
			var data struct {
				Group       string            `json:"group"`
				GroupLabels map[string]string `json:"group_labels"`
			}
			require.NoError(t, common.Unmarshal(result.Data, &data))
			assert.Equal(t, test.group, data.Group)
			assert.Equal(t, test.want, data.GroupLabels)
			if test.want == nil {
				assert.NotContains(t, string(result.Data), `"group_labels"`, "a group without names leaves the field out")
			}
		})
	}
}
