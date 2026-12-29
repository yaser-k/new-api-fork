package common

import (
	"bufio"
	"crypto/rand"
	"crypto/rsa"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"fmt"
	"go/parser"
	"go/token"
	"io"
	"io/fs"
	"math/big"
	"mime"
	"mime/multipart"
	"mime/quotedprintable"
	"net"
	"net/mail"
	"net/smtp"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type fakeSMTPServer struct {
	listener          net.Listener
	host              string
	port              int
	cert              tls.Certificate
	advertiseSTARTTLS bool
	authMechanisms    []string
	messages          chan string
	authCommands      chan string
	startTLSCommands  chan string
}

func newFakeSMTPServer(t *testing.T) *fakeSMTPServer {
	return newFakeSMTPServerWithSTARTTLSAdvertisement(t, true)
}

func newFakeSMTPServerWithSTARTTLSAdvertisement(t *testing.T, advertiseSTARTTLS bool) *fakeSMTPServer {
	t.Helper()

	cert, err := newTestTLSCertificate()
	require.NoError(t, err)

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)

	host, portText, err := net.SplitHostPort(listener.Addr().String())
	require.NoError(t, err)
	port, err := strconv.Atoi(portText)
	require.NoError(t, err)

	server := &fakeSMTPServer{
		listener:          listener,
		host:              host,
		port:              port,
		cert:              cert,
		advertiseSTARTTLS: advertiseSTARTTLS,
		authMechanisms:    []string{"PLAIN", "LOGIN"},
		messages:          make(chan string, 1),
		authCommands:      make(chan string, 1),
		startTLSCommands:  make(chan string, 1),
	}
	go server.serve()
	return server
}

func newFakeImplicitTLSSMTPServer(t *testing.T) *fakeSMTPServer {
	t.Helper()

	cert, err := newTestTLSCertificate()
	require.NoError(t, err)

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)

	host, portText, err := net.SplitHostPort(listener.Addr().String())
	require.NoError(t, err)
	port, err := strconv.Atoi(portText)
	require.NoError(t, err)

	server := &fakeSMTPServer{
		listener:          tls.NewListener(listener, &tls.Config{Certificates: []tls.Certificate{cert}}),
		host:              host,
		port:              port,
		cert:              cert,
		advertiseSTARTTLS: false,
		authMechanisms:    []string{"PLAIN", "LOGIN"},
		messages:          make(chan string, 1),
		authCommands:      make(chan string, 1),
		startTLSCommands:  make(chan string, 1),
	}
	go server.serve()
	return server
}

func (s *fakeSMTPServer) close() {
	_ = s.listener.Close()
}

func (s *fakeSMTPServer) serve() {
	conn, err := s.listener.Accept()
	if err != nil {
		return
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))

	rw := bufio.NewReadWriter(bufio.NewReader(conn), bufio.NewWriter(conn))
	if err := writeSMTPLine(rw, "220 fake.smtp.local ESMTP"); err != nil {
		return
	}

	encrypted := false
	for {
		line, err := rw.ReadString('\n')
		if err != nil {
			return
		}
		command := strings.TrimRight(line, "\r\n")
		upperCommand := strings.ToUpper(command)

		switch {
		case strings.HasPrefix(upperCommand, "EHLO"):
			if err := writeSMTPLine(rw, "250-fake.smtp.local"); err != nil {
				return
			}
			if !encrypted && s.advertiseSTARTTLS {
				if err := writeSMTPLine(rw, "250-STARTTLS"); err != nil {
					return
				}
			}
			if len(s.authMechanisms) > 0 {
				if err := writeSMTPLine(rw, "250 AUTH "+strings.Join(s.authMechanisms, " ")); err != nil {
					return
				}
			} else if err := writeSMTPLine(rw, "250 8BITMIME"); err != nil {
				return
			}
		case upperCommand == "STARTTLS":
			if encrypted || !s.advertiseSTARTTLS {
				if err := writeSMTPLine(rw, "502 5.5.1 STARTTLS not supported"); err != nil {
					return
				}
				continue
			}
			select {
			case s.startTLSCommands <- command:
			default:
			}
			if err := writeSMTPLine(rw, "220 2.0.0 Ready to start TLS"); err != nil {
				return
			}
			tlsConn := tls.Server(conn, &tls.Config{Certificates: []tls.Certificate{s.cert}})
			if err := tlsConn.Handshake(); err != nil {
				return
			}
			conn = tlsConn
			rw = bufio.NewReadWriter(bufio.NewReader(conn), bufio.NewWriter(conn))
			encrypted = true
		case strings.HasPrefix(upperCommand, "AUTH"):
			select {
			case s.authCommands <- command:
			default:
			}
			if err := writeSMTPLine(rw, "235 2.7.0 Authentication successful"); err != nil {
				return
			}
		case strings.HasPrefix(upperCommand, "MAIL FROM:"):
			if err := writeSMTPLine(rw, "250 2.1.0 Sender OK"); err != nil {
				return
			}
		case strings.HasPrefix(upperCommand, "RCPT TO:"):
			if err := writeSMTPLine(rw, "250 2.1.5 Recipient OK"); err != nil {
				return
			}
		case upperCommand == "DATA":
			if err := writeSMTPLine(rw, "354 End data with <CR><LF>.<CR><LF>"); err != nil {
				return
			}
			var data strings.Builder
			for {
				dataLine, err := rw.ReadString('\n')
				if err != nil {
					return
				}
				if strings.TrimRight(dataLine, "\r\n") == "." {
					break
				}
				// Undo the sender's dot-stuffing, as a mail server does.
				data.WriteString(strings.TrimPrefix(dataLine, "."))
			}
			s.messages <- data.String()
			if err := writeSMTPLine(rw, "250 2.0.0 Queued"); err != nil {
				return
			}
		case upperCommand == "QUIT":
			_ = writeSMTPLine(rw, "221 2.0.0 Bye")
			return
		default:
			if err := writeSMTPLine(rw, "502 5.5.1 Command not implemented"); err != nil {
				return
			}
		}
	}
}

func writeSMTPLine(rw *bufio.ReadWriter, line string) error {
	_, err := rw.WriteString(line + "\r\n")
	if err != nil {
		return err
	}
	return rw.Flush()
}

func newTestTLSCertificate() (tls.Certificate, error) {
	privateKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return tls.Certificate{}, err
	}

	template := x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject: pkix.Name{
			CommonName: "aixinexchange01.aixin-chip.com",
		},
		NotBefore:   time.Now().Add(-time.Hour),
		NotAfter:    time.Now().Add(time.Hour),
		KeyUsage:    x509.KeyUsageKeyEncipherment | x509.KeyUsageDigitalSignature,
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		DNSNames:    []string{"aixinexchange01", "aixinexchange01.aixin-chip.com"},
	}

	derBytes, err := x509.CreateCertificate(rand.Reader, &template, &template, &privateKey.PublicKey, privateKey)
	if err != nil {
		return tls.Certificate{}, err
	}

	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: derBytes})
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(privateKey)})
	return tls.X509KeyPair(certPEM, keyPEM)
}

func withSMTPSettings(t *testing.T) {
	t.Helper()
	originalSMTPServer := SMTPServer
	originalSMTPPort := SMTPPort
	originalSMTPSSLEnabled := SMTPSSLEnabled
	originalSMTPStartTLSEnabled := SMTPStartTLSEnabled
	originalSMTPInsecureSkipVerify := SMTPInsecureSkipVerify
	originalSMTPForceAuthLogin := SMTPForceAuthLogin
	originalSMTPAccount := SMTPAccount
	originalSMTPFrom := SMTPFrom
	originalSMTPToken := SMTPToken
	originalSystemName := SystemName

	t.Cleanup(func() {
		SMTPServer = originalSMTPServer
		SMTPPort = originalSMTPPort
		SMTPSSLEnabled = originalSMTPSSLEnabled
		SMTPStartTLSEnabled = originalSMTPStartTLSEnabled
		SMTPInsecureSkipVerify = originalSMTPInsecureSkipVerify
		SMTPForceAuthLogin = originalSMTPForceAuthLogin
		SMTPAccount = originalSMTPAccount
		SMTPFrom = originalSMTPFrom
		SMTPToken = originalSMTPToken
		SystemName = originalSystemName
	})
}

func TestSendEmailUsesExplicitStartTLSWithInsecureCertificate(t *testing.T) {
	server := newFakeSMTPServer(t)
	defer server.close()
	withSMTPSettings(t)

	SMTPServer = server.host
	SMTPPort = server.port
	SMTPSSLEnabled = false
	SMTPStartTLSEnabled = true
	SMTPInsecureSkipVerify = true
	SMTPForceAuthLogin = false
	SMTPAccount = "sender@example.com"
	SMTPFrom = "sender@example.com"
	SMTPToken = "secret"
	SystemName = "New API"

	err := SendEmail("Verification", "receiver@example.com", "<p>123456</p>")
	require.NoError(t, err)

	select {
	case message := <-server.messages:
		require.Contains(t, message, "Subject: =?UTF-8?B?")
		require.Contains(t, message, "<p>123456</p>")
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for SMTP DATA")
	}
}

func TestSendEmailExplicitStartTLSRequiresServerSupport(t *testing.T) {
	server := newFakeSMTPServerWithSTARTTLSAdvertisement(t, false)
	defer server.close()
	withSMTPSettings(t)

	SMTPServer = server.host
	SMTPPort = server.port
	SMTPSSLEnabled = false
	SMTPStartTLSEnabled = true
	SMTPInsecureSkipVerify = true
	SMTPForceAuthLogin = false
	SMTPAccount = "sender@example.com"
	SMTPFrom = "sender@example.com"
	SMTPToken = "secret"
	SystemName = "New API"

	err := SendEmail("Verification", "receiver@example.com", "<p>123456</p>")
	require.Error(t, err)
	require.Contains(t, err.Error(), "STARTTLS")
}

func TestSendEmailDoesNotAutoUpgradeWhenStartTLSDisabled(t *testing.T) {
	server := newFakeSMTPServerWithSTARTTLSAdvertisement(t, true)
	defer server.close()
	withSMTPSettings(t)

	SMTPServer = server.host
	SMTPPort = server.port
	SMTPSSLEnabled = false
	SMTPStartTLSEnabled = false
	SMTPInsecureSkipVerify = false
	SMTPForceAuthLogin = false
	SMTPAccount = "sender@example.com"
	SMTPFrom = "sender@example.com"
	SMTPToken = "secret"
	SystemName = "New API"

	err := SendEmail("Verification", "receiver@example.com", "<p>123456</p>")
	require.NoError(t, err)

	select {
	case command := <-server.startTLSCommands:
		t.Fatalf("unexpected SMTP STARTTLS command: %s", command)
	default:
	}

	select {
	case message := <-server.messages:
		require.Contains(t, message, "<p>123456</p>")
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for SMTP DATA")
	}
}

func TestSMTPPlainAuthRejectsRemotePlaintextConnection(t *testing.T) {
	server := newFakeSMTPServerWithSTARTTLSAdvertisement(t, false)
	defer server.close()
	withSMTPSettings(t)

	SMTPServer = "smtp.example.com"
	SMTPPort = server.port
	SMTPSSLEnabled = false
	SMTPStartTLSEnabled = false
	SMTPInsecureSkipVerify = false
	SMTPForceAuthLogin = false
	SMTPAccount = "sender@example.com"
	SMTPFrom = "sender@example.com"
	SMTPToken = "secret"

	conn, err := net.Dial("tcp", net.JoinHostPort(server.host, strconv.Itoa(server.port)))
	require.NoError(t, err)
	client, err := smtp.NewClient(conn, SMTPServer)
	require.NoError(t, err)

	err = client.Auth(AutoSMTPAuth(SMTPAccount, SMTPToken))
	require.Error(t, err)
	require.Contains(t, err.Error(), "unencrypted connection")

	select {
	case command := <-server.authCommands:
		t.Fatalf("unexpected SMTP auth command: %s", command)
	default:
	}
}

func TestNewSMTPClientHonorsExplicitStartTLSWhenPortIs465(t *testing.T) {
	server := newFakeSMTPServer(t)
	defer server.close()
	withSMTPSettings(t)

	SMTPServer = server.host
	SMTPPort = 465
	SMTPSSLEnabled = false
	SMTPStartTLSEnabled = true
	SMTPInsecureSkipVerify = true

	client, err := smtpSettingsSnapshot().newClient(fmt.Sprintf("%s:%d", server.host, server.port))
	require.NoError(t, err)
	defer client.Close()

	select {
	case command := <-server.startTLSCommands:
		require.Equal(t, "STARTTLS", command)
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for SMTP STARTTLS")
	}
}

func TestNewSMTPClientKeepsImplicitTLSForLegacyPort465(t *testing.T) {
	server := newFakeImplicitTLSSMTPServer(t)
	defer server.close()
	withSMTPSettings(t)

	SMTPServer = server.host
	SMTPPort = 465
	SMTPSSLEnabled = false
	SMTPStartTLSEnabled = false
	SMTPInsecureSkipVerify = true

	client, err := smtpSettingsSnapshot().newClient(fmt.Sprintf("%s:%d", server.host, server.port))
	require.NoError(t, err)
	defer client.Close()
}

func TestSendEmailSkipsAuthWhenCredentialsAreEmpty(t *testing.T) {
	server := newFakeSMTPServerWithSTARTTLSAdvertisement(t, false)
	defer server.close()
	withSMTPSettings(t)

	SMTPServer = server.host
	SMTPPort = server.port
	SMTPSSLEnabled = false
	SMTPStartTLSEnabled = false
	SMTPInsecureSkipVerify = false
	SMTPForceAuthLogin = false
	SMTPAccount = ""
	SMTPFrom = "sender@example.com"
	SMTPToken = ""
	SystemName = "New API"

	err := SendEmail("Verification", "receiver@example.com", "<p>123456</p>")
	require.NoError(t, err)

	select {
	case command := <-server.authCommands:
		t.Fatalf("unexpected SMTP auth command: %s", command)
	default:
	}

	select {
	case message := <-server.messages:
		require.Contains(t, message, "<p>123456</p>")
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for SMTP DATA")
	}
}

func TestSendEmailSkipsAuthWhenCredentialsAreIncomplete(t *testing.T) {
	server := newFakeSMTPServerWithSTARTTLSAdvertisement(t, false)
	defer server.close()
	withSMTPSettings(t)

	SMTPServer = server.host
	SMTPPort = server.port
	SMTPSSLEnabled = false
	SMTPStartTLSEnabled = false
	SMTPInsecureSkipVerify = false
	SMTPForceAuthLogin = false
	SMTPAccount = "sender@example.com"
	SMTPFrom = ""
	SMTPToken = ""
	SystemName = "New API"

	err := SendEmail("Verification", "receiver@example.com", "<p>123456</p>")
	require.NoError(t, err)
	require.Empty(t, SMTPFrom, "concurrent deliveries must not write the fallback sender to global settings")

	select {
	case command := <-server.authCommands:
		t.Fatalf("unexpected SMTP auth command: %s", command)
	default:
	}

	select {
	case message := <-server.messages:
		require.Contains(t, message, "<p>123456</p>")
		require.Contains(t, message, "From: New API <sender@example.com>")
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for SMTP DATA")
	}
}

func TestSendEmailUsesNTLMWhenServerOnlySupportsNTLM(t *testing.T) {
	server := newFakeSMTPServer(t)
	server.authMechanisms = []string{"NTLM"}
	defer server.close()
	withSMTPSettings(t)

	SMTPServer = server.host
	SMTPPort = server.port
	SMTPSSLEnabled = false
	SMTPStartTLSEnabled = true
	SMTPInsecureSkipVerify = true
	SMTPForceAuthLogin = false
	SMTPAccount = "no-reply"
	SMTPFrom = "no-reply@example.com"
	SMTPToken = "secret"
	SystemName = "New API"

	err := SendEmail("Verification", "receiver@example.com", "<p>123456</p>")
	require.NoError(t, err)

	select {
	case command := <-server.authCommands:
		require.True(t, strings.HasPrefix(command, "AUTH NTLM "), "unexpected auth command: %s", command)
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for SMTP AUTH")
	}
}

func TestSendEmailUsesNTLMForMicrosoftAccountWhenServerOnlySupportsNTLM(t *testing.T) {
	server := newFakeSMTPServer(t)
	server.authMechanisms = []string{"NTLM"}
	defer server.close()
	withSMTPSettings(t)

	SMTPServer = server.host
	SMTPPort = server.port
	SMTPSSLEnabled = false
	SMTPStartTLSEnabled = true
	SMTPInsecureSkipVerify = true
	SMTPForceAuthLogin = false
	SMTPAccount = "no-reply@contoso.onmicrosoft.com"
	SMTPFrom = "no-reply@contoso.onmicrosoft.com"
	SMTPToken = "secret"
	SystemName = "New API"

	err := SendEmail("Verification", "receiver@example.com", "<p>123456</p>")
	require.NoError(t, err)

	select {
	case command := <-server.authCommands:
		require.True(t, strings.HasPrefix(command, "AUTH NTLM "), "unexpected auth command: %s", command)
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for SMTP AUTH")
	}
}

func TestSendEmailExplicitStartTLSRejectsUntrustedCertificateByDefault(t *testing.T) {
	server := newFakeSMTPServer(t)
	defer server.close()
	withSMTPSettings(t)

	SMTPServer = server.host
	SMTPPort = server.port
	SMTPSSLEnabled = false
	SMTPStartTLSEnabled = true
	SMTPInsecureSkipVerify = false
	SMTPForceAuthLogin = false
	SMTPAccount = "sender@example.com"
	SMTPFrom = "sender@example.com"
	SMTPToken = "secret"
	SystemName = "New API"

	err := SendEmail("Verification", "receiver@example.com", "<p>123456</p>")
	require.Error(t, err)
	require.Contains(t, fmt.Sprint(err), "certificate")
}

// withEmailOptions replaces the saved options SendEmail reads for one test.
func withEmailOptions(t *testing.T, options map[string]string) {
	t.Helper()
	OptionMapRWMutex.Lock()
	original := OptionMap
	OptionMap = options
	OptionMapRWMutex.Unlock()
	t.Cleanup(func() {
		OptionMapRWMutex.Lock()
		OptionMap = original
		OptionMapRWMutex.Unlock()
	})
}

const (
	testLTR = ` dir="ltr" style="direction:ltr;text-align:left"`
	testRTL = ` dir="rtl" style="direction:rtl;text-align:right"`
)

// A mail is placed in the frame of its language tag, else of its base
// language, else of "*", else in none. Without a frame its HTML is the body,
// byte for byte, and an option that sets no frame is the same as none.
func TestEmailFrameIsChosenByTheMailLanguage(t *testing.T) {
	body := func(lang, block string) EmailBody {
		return EmailBody(`<div lang="` + lang + `"` + block + `><p` + block + `>Hello.</p></div>`)
	}
	const frames = `{"*":"any[{{body}}]","fa":"fa[{{body}}]","zh":"zh[{{body}}]","ZH-tw":"zh-TW[{{body}}]"}`
	for _, tc := range []struct {
		name   string
		option string
		body   EmailBody
		frame  string
	}{
		{"the tag", frames, body("zh-TW", testLTR), "zh-TW"},
		{"the tag, right to left", frames, body("fa", testRTL), "fa"},
		{"the base language", frames, body("zh-CN", testLTR), "zh"},
		{"the default", frames, body("en", testLTR), "any"},
		{"a body that names no language", frames, "<p>123456</p>", "any"},
		{"no default", `{"fa":"fa[{{body}}]"}`, body("en", testLTR), ""},
		{"no frame", `{}`, body("fa", testRTL), ""},
		{"an empty option", "", body("fa", testRTL), ""},
		{"a blank option", " \n", body("en", testLTR), ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			want := string(tc.body)
			if tc.frame != "" {
				want = tc.frame + "[" + want + "]"
			}
			assert.Equal(t, want, renderEmail(tc.body, tc.option, "https://example.org").html)
		})
	}
}

// Every placeholder is replaced once, literally, and every value but the body
// is HTML-escaped. A placeholder inside a value, the body included, stays as it
// is, and anything else that looks like a placeholder stays as written.
func TestEmailFramePlaceholders(t *testing.T) {
	previousName := SystemName
	t.Cleanup(func() { SystemName = previousName })
	SystemName = `New <API> & "Co"`
	frame, err := Marshal(map[string]string{
		"*": `<div lang="{{lang}}" dir="{{dir}}" style="text-align:{{align}}">` +
			`<a href="{{server_address}}">{{system_name}}</a>{{body}}{{unknown}} {{ body }} {{Body}}</div>`,
	})
	require.NoError(t, err)
	body := `<div lang="fa"` + testRTL + `><p` + testRTL + `>{{lang}} {{system_name}} &lt;b&gt;</p></div>`

	assert.Equal(t, `<div lang="fa" dir="rtl" style="text-align:right">`+
		`<a href="https://example.org/?a=1&amp;b=&#34;2&#34;">New &lt;API&gt; &amp; &#34;Co&#34;</a>`+
		body+`{{unknown}} {{ body }} {{Body}}</div>`,
		renderEmail(EmailBody(body), string(frame), `https://example.org/?a=1&b="2"`).html)

	ltr := `<div lang="en"` + testLTR + `><p` + testLTR + `>Hello.</p></div>`
	assert.Equal(t, `<div lang="en" dir="ltr" style="text-align:left"><a href="">New &lt;API&gt; &amp; &#34;Co&#34;</a>`+
		ltr+`{{unknown}} {{ body }} {{Body}}</div>`,
		renderEmail(EmailBody(ltr), string(frame), "").html)
}

// A saved frame that cannot be used never stops a mail: the mail goes without
// a frame, with its plain text.
func TestEmailWithAnUnusableFrameGoesWithoutOne(t *testing.T) {
	body := EmailBody(`<div lang="en"` + testLTR + `><p` + testLTR + `>Hello.</p></div>`)
	for _, option := range []string{`{"*":"no body"}`, `{"*":"{{body}}{{body}}"}`, `not json`, `{"default":"{{body}}"}`, `{"*":"` + strings.Repeat("x", EmailFrameMaxBytes) + `{{body}}"}`} {
		parts := renderEmail(body, option, "")
		assert.Equal(t, string(body), parts.html, option)
		assert.Equal(t, "Hello.", parts.text, option)
	}
}

// The plain text is made from the body alone: tags removed, entities decoded,
// white space collapsed, each block on lines of its own with a blank line
// between blocks, a line break where the HTML has one, and a link as its text
// followed by its address (once when the text is the address).
func TestEmailPlainTextIsMadeFromTheBody(t *testing.T) {
	const frame = `{"*":"<p>Header</p>{{body}}<p>Footer</p>"}`
	body := `<div lang="fa"` + testRTL + `>` +
		`<p` + testRTL + `>سلام،  ثبت‌نام در <span dir="ltr">example.org</span> &amp; <strong>New &lt;API&gt;</strong>.</p>` +
		`<p` + testRTL + `>کد تأیید شما</p>` +
		`<div dir="ltr" style="text-align:center">3fa9c1</div>` +
		`<p` + testRTL + `>برای بازنشانی، <a href='https://example.org/user/reset?email=a@example.org&amp;token=3fa9'>اینجا</a> کلیک کنید.</p>` +
		`<p` + testRTL + `>پیوند زیر را کپی کنید:<br> ⁨<span dir="ltr">https://example.org/a</span>⁩</p>` +
		`<p` + testRTL + `>Top-up link: <a href='https://example.org/topup'>https://example.org/topup</a><br/></p>` +
		`<p` + testRTL + `> </p></div>`

	assert.Equal(t, "سلام، ثبت‌نام در example.org & New <API>.\n\n"+
		"کد تأیید شما\n\n"+
		"3fa9c1\n\n"+
		"برای بازنشانی، اینجا <https://example.org/user/reset?email=a@example.org&token=3fa9> کلیک کنید.\n\n"+
		"پیوند زیر را کپی کنید:\n⁨https://example.org/a⁩\n\n"+
		"Top-up link: https://example.org/topup",
		renderEmail(EmailBody(body), frame, "").text)
	assert.Equal(t, "123456", renderEmail("123456", frame, "").text)
}

// An SMTP mail is multipart/alternative: the plain text first, then the HTML in
// its frame, both UTF-8 and quoted-printable, behind a boundary that cannot
// occur in either part. No line passes 998 octets, however long the frame and
// a right-to-left body are, and the other headers are as before.
func TestSendEmailWritesPlainTextThenFramedHTML(t *testing.T) {
	server := newFakeSMTPServerWithSTARTTLSAdvertisement(t, false)
	defer server.close()
	withSMTPSettings(t)
	SMTPServer, SMTPPort, SMTPSSLEnabled, SMTPStartTLSEnabled = server.host, server.port, false, false
	SMTPAccount, SMTPFrom, SMTPToken, SystemName = "", "sender@example.org", "", "New API"
	faFrame := `<div style="text-align:{{align}}"><img src="https://example.org/logo.png" alt="{{system_name}}">` +
		strings.Repeat(`<span style="color:#555555">example.org</span> `, 120) + `</div>{{body}}<p>.` + strings.Repeat("=_", 600) + `</p>`
	frame, err := Marshal(map[string]string{"fa": faFrame})
	require.NoError(t, err)
	withEmailOptions(t, map[string]string{"EmailProvider": "smtp", EmailFrameOption: string(frame)})
	sentence := strings.Repeat("این یک جملهٔ بلند برای آزمودن طول خط‌های نامه است. ", 60)
	body := `<div lang="fa"` + testRTL + `><p` + testRTL + `>` + sentence + `</p><p` + testRTL + `>.` + sentence + `</p></div>`

	require.NoError(t, SendEmail("تأیید ایمیل", "receiver@example.org", EmailBody(body)))
	var raw string
	select {
	case raw = <-server.messages:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for SMTP DATA")
	}

	for line := range strings.SplitSeq(raw, "\r\n") {
		require.LessOrEqual(t, len(line), 998)
	}
	message, err := mail.ReadMessage(strings.NewReader(raw))
	require.NoError(t, err)
	assert.Equal(t, "receiver@example.org", message.Header.Get("To"))
	assert.Equal(t, "New API <sender@example.org>", message.Header.Get("From"))
	subject, err := new(mime.WordDecoder).DecodeHeader(message.Header.Get("Subject"))
	require.NoError(t, err)
	assert.Equal(t, "تأیید ایمیل", subject)
	assert.NotEmpty(t, message.Header.Get("Date"))
	assert.NotEmpty(t, message.Header.Get("Message-ID"))
	assert.Equal(t, "1.0", message.Header.Get("MIME-Version"))
	mediaType, params, err := mime.ParseMediaType(message.Header.Get("Content-Type"))
	require.NoError(t, err)
	assert.Equal(t, "multipart/alternative", mediaType)
	require.True(t, strings.HasPrefix(params["boundary"], "=_"), params["boundary"])
	assert.LessOrEqual(t, len("Content-Type: "+message.Header.Get("Content-Type")), 78)

	reader := multipart.NewReader(message.Body, params["boundary"])
	var parts []string
	for {
		part, err := reader.NextRawPart()
		if err == io.EOF {
			break
		}
		require.NoError(t, err)
		assert.Equal(t, "quoted-printable", part.Header.Get("Content-Transfer-Encoding"))
		content, err := io.ReadAll(quotedprintable.NewReader(part))
		require.NoError(t, err)
		parts = append(parts, part.Header.Get("Content-Type"), strings.ReplaceAll(string(content), "\r\n", "\n"))
	}
	assert.Equal(t, []string{
		"text/plain; charset=UTF-8", strings.TrimSpace(sentence) + "\n\n." + strings.TrimSpace(sentence),
		"text/html; charset=UTF-8", strings.NewReplacer("{{align}}", "right", "{{system_name}}", "New API", "{{body}}", body).Replace(faFrame),
	}, parts)
}

// Every mail leaves through SendEmail, which writes both parts and the frame:
// no package but this one speaks SMTP or calls the Resend API, so a new caller
// cannot send a mail that skips either.
func TestMailLeavesOnlyThroughSendEmail(t *testing.T) {
	root, err := filepath.Abs("..")
	require.NoError(t, err)
	var senders []string
	err = filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			if name := entry.Name(); path != root && (name == "web" || name == "node_modules" || strings.HasPrefix(name, ".")) {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") || filepath.Dir(path) == filepath.Join(root, "common") {
			return nil
		}
		source, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		file, err := parser.ParseFile(token.NewFileSet(), path, source, parser.ImportsOnly)
		if err != nil {
			return err
		}
		for _, spec := range file.Imports {
			if spec.Path.Value == `"net/smtp"` {
				senders = append(senders, path)
			}
		}
		if strings.Contains(string(source), "api.resend.com") {
			senders = append(senders, path)
		}
		return nil
	})
	require.NoError(t, err)
	assert.Empty(t, senders)
}
