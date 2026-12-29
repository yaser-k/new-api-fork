package service

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"

	"github.com/google/uuid"
)

// A phone code is posted to the address an administrator sets
// (PhoneVerificationSendURL), which delivers it to the number. The request is
// a fixed contract that a separate program receives:
//
//	POST <address>
//	Content-Type: application/json
//	X-Phone-Code-Timestamp: <Unix seconds, decimal>
//	X-Phone-Code-Signature: sha256=<lowercase hex HMAC-SHA256>
//
// The body is one JSON object: request_id (a new random UUID per send),
// purpose (register or login), phone (the stored form: +, country code and
// national number), phone_national (the number as PhoneNumberFormat.Display
// writes it), code (the digits) and language (the requester's interface
// language tag). The signature is keyed with PhoneVerificationSendSecret over
// the timestamp, a full stop and the exact body bytes. A 2xx answer is a send;
// any other answer, a timeout of 5 seconds, or no address or secret set is a
// failure. Redirects are not followed, and the request goes straight to the
// address without a proxy: the address is the administrator's own, usually
// on the same host or network, so the guard for addresses users supply does
// not apply.

const (
	PhoneCodeTimestampHeader = "X-Phone-Code-Timestamp"
	PhoneCodeSignatureHeader = "X-Phone-Code-Signature"
	phoneCodeSendTimeout     = 5 * time.Second
)

// PhoneCodeMessage is the body posted for each code.
type PhoneCodeMessage struct {
	RequestID     string `json:"request_id"`
	Purpose       string `json:"purpose"`
	Phone         string `json:"phone"`
	PhoneNational string `json:"phone_national"`
	Code          string `json:"code"`
	Language      string `json:"language"`
}

// PhoneCodeClient is who asks for a code: the client address the limits count
// and the interface language the requester states; HeaderLanguage, the first
// language of the request's Accept-Language, is used when it states none.
type PhoneCodeClient struct {
	Address        string
	Language       string
	HeaderLanguage string
}

// PhoneCodeSent answers a code that was sent.
type PhoneCodeSent struct {
	ResendAfter int `json:"resend_after"`
	ExpiresIn   int `json:"expires_in"`
	CodeLength  int `json:"code_length"`
}

var phoneCodeHTTPClient = &http.Client{
	Timeout: phoneCodeSendTimeout,
	CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	},
	Transport: &http.Transport{
		Proxy:                 nil,
		DialContext:           (&net.Dialer{Timeout: phoneCodeSendTimeout}).DialContext,
		TLSHandshakeTimeout:   phoneCodeSendTimeout,
		ResponseHeaderTimeout: phoneCodeSendTimeout,
		MaxIdleConns:          4,
		IdleConnTimeout:       30 * time.Second,
	},
}

var phoneCodeLanguageTag = regexp.MustCompile(`^[A-Za-z]{2,8}(-[A-Za-z0-9]{1,8}){0,3}$`)

// PhoneCodeLanguage returns the first of the given languages that is a
// language tag, in the form the web console's codes have in BCP 47 (zhCN is
// zh-CN), or en.
func PhoneCodeLanguage(candidates ...string) string {
	for _, candidate := range candidates {
		candidate = strings.TrimSpace(candidate)
		switch strings.ToLower(candidate) {
		case "zhcn":
			return "zh-CN"
		case "zhtw":
			return "zh-TW"
		}
		if phoneCodeLanguageTag.MatchString(candidate) {
			return candidate
		}
	}
	return "en"
}

// SendPhoneCode makes a code for phone, posts it for purpose under the wait
// and the limits (model.ReservePhoneCode), and keeps it in slot once the
// sender accepted it. A code that is not made or not accepted keeps no code
// (the previous one in slot stays) and gives back the wait and every count its
// reservation took (model.ReleasePhoneCode); a failed send writes one log line
// without the number or the code, and answers model.ErrPhoneCodeSendFailed. A
// code the sender accepted keeps its counts, also when it cannot be kept.
func SendPhoneCode(ctx context.Context, purpose string, slot string, phone string, client PhoneCodeClient) (*PhoneCodeSent, error) {
	address, secret := common.PhoneVerificationSendURL, common.PhoneVerificationSendSecret
	if address == "" || secret == "" {
		common.SysError(common.LogText("phone code for %s not sent: no send address or secret is set", purpose))
		return nil, model.ErrPhoneCodeSendFailed
	}
	reservation, err := model.ReservePhoneCode(ctx, phone, client.Address)
	if err != nil {
		return nil, err
	}
	code, err := model.NewPhoneCode()
	if err != nil {
		model.ReleasePhoneCode(ctx, reservation, false)
		common.SysError(common.LogText("phone code for %s not made: %s", purpose, err.Error()))
		return nil, model.ErrPhoneCodeUnavailable
	}
	message := PhoneCodeMessage{
		RequestID:     uuid.New().String(),
		Purpose:       purpose,
		Phone:         phone,
		PhoneNational: model.CurrentPhoneNumberFormat().Display(phone),
		Code:          code,
		Language:      PhoneCodeLanguage(client.Language, client.HeaderLanguage),
	}
	if err := postPhoneCode(ctx, address, secret, message); err != nil {
		model.ReleasePhoneCode(ctx, reservation, false)
		common.SysError(common.LogText("phone code for %s not sent (request %s): %s", purpose, message.RequestID, err.Error()))
		return nil, model.ErrPhoneCodeSendFailed
	}
	if err := model.StorePhoneCode(ctx, slot, phone, code); err != nil {
		// The code went out but cannot be checked, so another may be sent at
		// once; the send keeps its counts.
		model.ReleasePhoneCode(ctx, reservation, true)
		return nil, err
	}
	return &PhoneCodeSent{
		ResendAfter: common.PhoneVerificationResendSeconds,
		ExpiresIn:   common.PhoneVerificationCodeValidMinutes * 60,
		CodeLength:  common.PhoneVerificationCodeLength,
	}, nil
}

// SignPhoneCode is the signature header value for a body sent at timestamp.
func SignPhoneCode(secret string, timestamp string, body []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(timestamp))
	mac.Write([]byte("."))
	mac.Write(body)
	return "sha256=" + hex.EncodeToString(mac.Sum(nil))
}

// postPhoneCode returns an error whose text names neither the number, the code
// nor the send address.
func postPhoneCode(ctx context.Context, address string, secret string, message PhoneCodeMessage) error {
	body, err := common.Marshal(message)
	if err != nil {
		return fmt.Errorf("encode the request: %w", err)
	}
	ctx, cancel := context.WithTimeout(ctx, phoneCodeSendTimeout)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, address, bytes.NewReader(body))
	if err != nil {
		return errors.New("the send address is not a valid URL")
	}
	timestamp := strconv.FormatInt(time.Now().Unix(), 10)
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set(PhoneCodeTimestampHeader, timestamp)
	request.Header.Set(PhoneCodeSignatureHeader, SignPhoneCode(secret, timestamp, body))
	response, err := phoneCodeHTTPClient.Do(request)
	if err != nil {
		var urlErr *url.Error
		var dnsErr *net.DNSError
		var opErr *net.OpError
		switch {
		case errors.As(err, &urlErr) && urlErr.Timeout():
			return errors.New("the request timed out")
		case errors.As(err, &dnsErr):
			return errors.New("the send host could not be resolved")
		case errors.As(err, &opErr):
			return fmt.Errorf("the request failed at %s", opErr.Op)
		}
		return errors.New("the request failed")
	}
	defer response.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, 64<<10))
	if response.StatusCode < 200 || response.StatusCode > 299 {
		return fmt.Errorf("the sender answered %d", response.StatusCode)
	}
	return nil
}
