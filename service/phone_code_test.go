package service

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"syscall"
	"testing"

	"github.com/stretchr/testify/assert"
)

// The wait and the counts of a failed send are given back only when the code
// surely did not leave: the sender refused the request, or no connection to
// it was made. Every other failure may follow a code the sender took.
func TestPhoneCodeNotTakenIsOnlyARefusalOrNoConnection(t *testing.T) {
	post := func(cause error) error { return &url.Error{Op: "Post", URL: "http://sender.invalid/send", Err: cause} }
	dial := func(cause error) error { return post(&net.OpError{Op: "dial", Net: "tcp", Err: cause}) }
	cases := []struct {
		name     string
		status   int
		err      error
		notTaken bool
	}{
		{"the sender refuses the request", http.StatusBadRequest, nil, true},
		{"the sender refuses the signature", http.StatusUnauthorized, nil, true},
		{"the sender has no such path", http.StatusNotFound, nil, true},
		{"the sender refuses for now", http.StatusTooManyRequests, nil, true},
		{"the last refusing status", 499, nil, true},
		{"the sender fails", http.StatusInternalServerError, nil, false},
		{"what the sender passes the code to fails or times out", http.StatusBadGateway, nil, false},
		{"the sender is overloaded", http.StatusServiceUnavailable, nil, false},
		{"the sender's gateway times out", http.StatusGatewayTimeout, nil, false},
		{"a redirect, which is not followed", http.StatusFound, nil, false},
		{"an answer below 200", http.StatusSwitchingProtocols, nil, false},

		{"the connection is refused", 0, dial(syscall.ECONNREFUSED), true},
		{"there is no route to the host", 0, dial(syscall.EHOSTUNREACH), true},
		{"the host does not resolve", 0, dial(&net.DNSError{Err: "no such host", Name: "sender.invalid", IsNotFound: true}), true},
		{"the host does not resolve, outside a dial", 0, post(&net.DNSError{Err: "no such host", Name: "sender.invalid", IsNotFound: true}), true},
		{"the dial times out", 0, dial(context.DeadlineExceeded), true},
		{"the client goes during the dial", 0, dial(context.Canceled), true},
		{"the sender's certificate is refused", 0, post(&tls.CertificateVerificationError{Err: x509.UnknownAuthorityError{}}), true},

		{"the request times out", 0, post(context.DeadlineExceeded), false},
		{"the client goes while the sender works", 0, post(context.Canceled), false},
		{"the connection is reset while the answer is read", 0, post(&net.OpError{Op: "read", Net: "tcp", Err: syscall.ECONNRESET}), false},
		{"the connection breaks while the request is written", 0, post(&net.OpError{Op: "write", Net: "tcp", Err: syscall.EPIPE}), false},
		{"the sender closes the connection without an answer", 0, post(io.EOF), false},
		{"the answer is cut", 0, post(io.ErrUnexpectedEOF), false},
		{"any other failure", 0, post(errors.New("malformed HTTP response")), false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.notTaken, phoneCodeNotTaken(tc.status, tc.err))
		})
	}
}
