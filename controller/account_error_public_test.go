package controller_test

import (
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The release keeps connection details out of what a caller reads when a
// service it calls is down. The account paths added beside it answer the
// same way: the text-message sender of a phone code, and the mail of an
// invitation over Resend or SMTP.

const publicNetworkError = "Network connection failed or server not responding"

// closedLocalAddress returns the address of a local port nothing listens on.
func closedLocalAddress(t *testing.T) (address, host, port string) {
	t.Helper()
	server := httptest.NewServer(nil)
	server.Close()
	address = strings.TrimPrefix(server.URL, "http://")
	host, port, err := net.SplitHostPort(address)
	require.NoError(t, err)
	return address, host, port
}

func TestPhoneCodeSendFailureHidesTheSenderAddress(t *testing.T) {
	fixture := setupPhoneTest(t)
	usePhoneCodes(t, "memory", newPhoneCodeSender(t))
	address, host, port := closedLocalAddress(t)
	setPhoneOptions(t, map[string]string{"PhoneVerificationSendURL": "http://" + address + "/private-send-path"})

	request := httptest.NewRequest(http.MethodPost, "/api/verification/phone", strings.NewReader(`{"phone":"07911 300001"}`))
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("X-Forwarded-For", newPhoneCodeAddress())
	response := httptest.NewRecorder()
	fixture.engine.ServeHTTP(response, request)

	body := response.Body.String()
	assert.Contains(t, body, phoneCodeSendFailedMessage)
	assert.NotContains(t, body, host)
	assert.NotContains(t, body, port)
	assert.NotContains(t, body, "private-send-path")
}

func TestInvitationMailFailureHidesTheMailServerAddress(t *testing.T) {
	for _, provider := range []string{"resend", "smtp"} {
		t.Run(provider, func(t *testing.T) {
			fixture := setupInvitationTest(t)
			address, host, port := closedLocalAddress(t)
			// The release's public text for each delivery's transport failure.
			public := map[string]string{"smtp": publicNetworkError, "resend": "Resend request failed"}[provider]
			if provider == "smtp" {
				setInvitationOptions(t, map[string]string{"SMTPServer": host, "SMTPPort": port, "SMTPFrom": "sender@example.org", "EmailProvider": "smtp"})
			} else {
				// Resend's fixed API host is reached as the closed local port.
				http.DefaultTransport = invitationMailTransport(func(*http.Request) (*http.Response, error) {
					connection, err := net.Dial("tcp", address)
					if err == nil {
						_ = connection.Close()
					}
					require.Error(t, err)
					require.ErrorContains(t, err, address)
					return nil, err
				})
			}

			_, result, raw := fixture.request(t, http.MethodPost, "/api/user/invitation", fixture.adminToken, map[string]string{"email": "guest@example.com", "language": "en"})
			assert.False(t, result.Success, raw)
			assert.Contains(t, raw, public)
			assert.NotContains(t, raw, host)
			assert.NotContains(t, raw, port)
			assert.Empty(t, fixture.sentMails())
		})
	}
}
