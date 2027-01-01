package service

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/operation_setting"
)

const (
	orderPaymentLookupTimeout   = 3 * time.Second
	orderPaymentLookupBodyLimit = 1 << 20
	orderPaymentSignatureHeader = "X-Signature"
)

// OrderPayment is what the payment provider has on record about the payment
// of one order. Provider and Result are texts by language code; the amounts
// are in the payment currency, as charged.
type OrderPayment struct {
	State      string            `json:"state"`
	Provider   map[string]string `json:"provider,omitempty"`
	Reference  string            `json:"reference,omitempty"`
	Card       string            `json:"card,omitempty"`
	PaidAt     int64             `json:"paid_at,omitempty"`
	Price      float64           `json:"price,omitempty"`
	Tax        float64           `json:"tax,omitempty"`
	Total      float64           `json:"total,omitempty"`
	TaxPercent float64           `json:"tax_percent,omitempty"`
	Result     map[string]string `json:"result,omitempty"`
	Code       string            `json:"code,omitempty"`
	ReceiptURL string            `json:"receipt_url,omitempty"`
	// ContinueURL is where the buyer can go on with a payment the provider
	// still holds.
	ContinueURL string `json:"continue_url,omitempty"`
}

const (
	OrderPaymentPaid       = "paid"
	OrderPaymentProcessing = "processing"
	OrderPaymentFailed     = "failed"
	OrderPaymentUnpaid     = "unpaid"
	OrderPaymentRefunded   = "refunded"
)

var orderPaymentStates = []string{OrderPaymentPaid, OrderPaymentProcessing, OrderPaymentFailed, OrderPaymentUnpaid, OrderPaymentRefunded}

// The lookup carries the merchant's signature to the one address the operator
// saved: it goes through no proxy and follows no redirect.
var orderPaymentClient = &http.Client{
	Timeout:   orderPaymentLookupTimeout,
	Transport: &http.Transport{IdleConnTimeout: 30 * time.Second},
	CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	},
}

// LookupOrderPayments asks the Epay provider at address what it has on record
// about the payments of orders, by order number. An order without a payment is
// left out, and so is anything the provider says about an order not asked for.
//
// The question is the JSON {"pid", "time", "orders"}, signed in X-Signature
// with the hex HMAC-SHA256 of the body under the Epay key.
func LookupOrderPayments(ctx context.Context, address string, orders []string) (map[string]OrderPayment, error) {
	if operation_setting.EpayKey == "" {
		return nil, errors.New("no Epay key is set")
	}
	body, err := common.Marshal(map[string]any{
		"pid":    operation_setting.EpayId,
		"time":   common.GetTimestamp(),
		"orders": orders,
	})
	if err != nil {
		return nil, err
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, address, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set(orderPaymentSignatureHeader, common.HmacSha256(string(body), operation_setting.EpayKey))
	response, err := orderPaymentClient.Do(request)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("status %d", response.StatusCode)
	}
	answerBody, err := io.ReadAll(io.LimitReader(response.Body, orderPaymentLookupBodyLimit))
	if err != nil {
		return nil, err
	}
	var answer struct {
		Orders map[string]OrderPayment `json:"orders"`
	}
	if err := common.Unmarshal(answerBody, &answer); err != nil {
		return nil, err
	}
	if answer.Orders == nil {
		return nil, errors.New("the answer names no orders")
	}
	payments := make(map[string]OrderPayment, len(orders))
	for _, order := range orders {
		payment, found := answer.Orders[order]
		if !found {
			continue
		}
		if !isWebAddress(payment.ReceiptURL) {
			payment.ReceiptURL = ""
		}
		if !isWebAddress(payment.ContinueURL) {
			payment.ContinueURL = ""
		}
		payments[order] = payment
	}
	return payments, nil
}

// IsKnownOrderPaymentState reports whether the order history can show state.
func IsKnownOrderPaymentState(state string) bool {
	return slices.Contains(orderPaymentStates, state)
}

func isWebAddress(value string) bool {
	address, err := url.Parse(value)
	return err == nil && (address.Scheme == "https" || address.Scheme == "http") && address.Host != ""
}
