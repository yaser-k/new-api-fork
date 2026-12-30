package controller_test

import (
	"net/http"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const usernameHoldsAtMessage = "Username cannot contain @"

// createNamedAccount stores an account as one made before the user name rule
// could be: with any name, and with password when it is not empty.
func createNamedAccount(t *testing.T, username, email, password string) int {
	t.Helper()
	hash := ""
	if password != "" {
		var err error
		hash, err = common.Password2Hash(password)
		require.NoError(t, err)
	}
	user := &model.User{Username: username, Email: email, Password: hash, DisplayName: "stored", Role: common.RoleCommonUser, Status: common.UserStatusEnabled, Group: "default", AffCode: username, AuthVersion: 1}
	require.NoError(t, model.DB.Create(user).Error)
	require.NoError(t, model.PublishUserAuthCache(user.Id))
	return user.Id
}

// signedInName signs in with name and password and returns the user name of
// the account the session belongs to, or "" when the sign-in is refused.
func signedInName(t *testing.T, fixture *phoneFixture, name, password string) string {
	t.Helper()
	login := fixture.request(t, http.MethodPost, "/api/user/login", "", map[string]any{"username": name, "password": password})
	if !login.Success {
		return ""
	}
	token, _ := login.Data["access_token"].(string)
	require.NotEmpty(t, token)
	self := fixture.request(t, http.MethodGet, "/api/user/self", token, nil)
	require.True(t, self.Success, self.Message)
	username, _ := self.Data["username"].(string)
	return username
}

// A typed name that holds "@" is an email address first and a user name only
// when no account has that address; a name without "@" is a user name.
func TestSignInReadsATypedNameWithAtAsAnEmailAddressFirst(t *testing.T) {
	fixture := setupPhoneTest(t)
	const address, ownerPassword, otherPassword = "ali@example.com", "Owner-password-1", "Other-password-1"
	createNamedAccount(t, "owner", address, ownerPassword)
	require.Equal(t, "owner", signedInName(t, fixture, address, ownerPassword), "control: the address signs its account in")

	// An account stored before the rule has the same text as its user name.
	createNamedAccount(t, address, "", otherPassword)

	assert.Equal(t, "owner", signedInName(t, fixture, address, ownerPassword), "the address still signs in the account that has it")
	assert.Equal(t, "owner", signedInName(t, fixture, "Ali@Example.COM", ownerPassword), "in any letter case")
	assert.Empty(t, signedInName(t, fixture, address, otherPassword), "the name is not tried while an account has the address")
	assert.Equal(t, "owner", signedInName(t, fixture, "owner", ownerPassword), "a name without @ is looked up as a user name")

	// Two accounts with one address: the address identifies none, and the user
	// name is not tried either.
	createNamedAccount(t, "twin", address, ownerPassword)
	assert.Empty(t, signedInName(t, fixture, address, ownerPassword))
	assert.Empty(t, signedInName(t, fixture, address, otherPassword))
}

func TestUserNameWithAtIsRefusedWhereverANameIsSet(t *testing.T) {
	fixture := setupPhoneTest(t)
	const taken = "ali@example.com"
	token, id := createPhoneTestSession(t, "renamer", common.RoleCommonUser)
	createNamedAccount(t, "owner", taken, "Owner-password-1")
	storedName := func() string {
		var name string
		require.NoError(t, model.DB.Table("users").Where("id = ?", id).Select("username").Scan(&name).Error)
		return name
	}

	cases := []struct {
		name          string
		method, path  string
		bearer        string
		body          map[string]any
		createsNoUser string
	}{
		{"sign-up", http.MethodPost, "/api/user/register", "", map[string]any{"username": taken, "password": phoneTestPassword}, taken},
		{"sign-up with a name no account has as address", http.MethodPost, "/api/user/register", "", map[string]any{"username": "new@example.net", "password": phoneTestPassword}, "new@example.net"},
		{"administrator's create", http.MethodPost, "/api/user/", fixture.adminToken, map[string]any{"username": taken, "password": phoneTestPassword, "display_name": "made", "role": common.RoleCommonUser}, taken},
		{"administrator's edit", http.MethodPut, "/api/user/", fixture.adminToken, map[string]any{"id": id, "username": taken, "display_name": "renamer", "group": "default"}, ""},
		{"own rename", http.MethodPut, "/api/user/self", token, map[string]any{"username": taken, "display_name": "renamer"}, ""},
		{"own rename with a new password", http.MethodPut, "/api/user/self", token, map[string]any{"username": taken, "password": "Another-password-1", "original_password": phoneTestPassword}, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			result := fixture.request(t, tc.method, tc.path, tc.bearer, tc.body)
			assert.False(t, result.Success)
			assert.Equal(t, usernameHoldsAtMessage, result.Message)
			assert.Equal(t, usernameHoldsAtMessage, result.MessageKey, "the web console translates the refusal by its key")
			assert.Equal(t, "renamer", storedName())
			if tc.createsNoUser != "" {
				assert.Zero(t, countUsersNamed(t, tc.createsNoUser))
			}
		})
	}
	assert.Equal(t, "owner", signedInName(t, fixture, taken, "Owner-password-1"), "the address signs its account in after the refusals")

	t.Run("first administrator", func(t *testing.T) {
		previous := constant.Setup
		constant.Setup = false
		t.Cleanup(func() { constant.Setup = previous })
		result := fixture.request(t, http.MethodPost, "/api/setup", "", map[string]any{"username": "a@b.io", "password": phoneTestPassword, "confirmPassword": phoneTestPassword})
		assert.False(t, result.Success)
		assert.Equal(t, usernameHoldsAtMessage, result.Message)
		assert.Zero(t, countUsersNamed(t, "a@b.io"))
	})
}

// The refusal is for a new value: an account that already has "@" in its user
// name signs in by it and saves with it, by itself and by an administrator.
func TestAccountWithAtInItsUserNameKeepsSigningInAndSaving(t *testing.T) {
	fixture := setupPhoneTest(t)
	const name = "old@example.net"
	id := createNamedAccount(t, name, name, phoneTestPassword)
	displayName := func() string {
		var stored string
		require.NoError(t, model.DB.Table("users").Where("id = ?", id).Select("display_name").Scan(&stored).Error)
		return stored
	}

	login := fixture.request(t, http.MethodPost, "/api/user/login", "", map[string]any{"username": name, "password": phoneTestPassword})
	require.True(t, login.Success, login.Message)
	token, _ := login.Data["access_token"].(string)

	own := fixture.request(t, http.MethodPut, "/api/user/self", token, map[string]any{"username": name, "display_name": "by owner"})
	require.True(t, own.Success, own.Message)
	assert.Equal(t, "by owner", displayName())

	managed := fixture.request(t, http.MethodPut, "/api/user/", fixture.adminToken, map[string]any{"id": id, "username": name, "display_name": "by admin", "group": "default"})
	require.True(t, managed.Success, managed.Message)
	assert.Equal(t, "by admin", displayName())
	assert.EqualValues(t, 1, countUsersNamed(t, name))

	// Without an address of its own it signs in by the name while no account
	// has that text as address.
	require.NoError(t, model.DB.Table("users").Where("id = ?", id).Update("email", "").Error)
	assert.Equal(t, name, signedInName(t, fixture, name, phoneTestPassword))

	// Another name with "@" is a new value and is refused.
	renamed := fixture.request(t, http.MethodPut, "/api/user/self", token, map[string]any{"username": "other@example.net", "display_name": "by owner"})
	assert.False(t, renamed.Success)
	assert.Equal(t, usernameHoldsAtMessage, renamed.Message)
	assert.EqualValues(t, 1, countUsersNamed(t, name))
}

// A sign-up counts each wrong mailed code, and the fifth voids the code: the
// right code is then refused as an invalid one, with the same answer.
func TestSignUpRefusesTheMailedCodeAfterFiveWrongOnes(t *testing.T) {
	fixture := setupPhoneTest(t)
	setPhoneOptions(t, map[string]string{"EmailVerificationEnabled": "true"})
	const email, code, invalidMessage = "guessed@example.com", "a1b2c3", "Verification code is incorrect or has expired"
	t.Cleanup(func() { common.DeleteKey(email, common.EmailVerificationPurpose) })
	signUp := func(typed string) phoneResponse {
		return fixture.register(t, "guessed", map[string]any{"email": email, "verification_code": typed})
	}

	common.RegisterVerificationCodeWithKey(email, code, common.EmailVerificationPurpose)
	for range 5 {
		assertPhoneCodeRefusal(t, signUp("000000"), invalidMessage)
	}
	assertPhoneCodeRefusal(t, signUp(code), invalidMessage, "the code is void")
	assert.Zero(t, countUsersNamed(t, "guessed"))

	// Four wrong codes leave the next code usable.
	common.RegisterVerificationCodeWithKey(email, code, common.EmailVerificationPurpose)
	for range 4 {
		assertPhoneCodeRefusal(t, signUp("000000"), invalidMessage)
	}
	result := signUp(code)
	require.True(t, result.Success, result.Message)
}
