package router

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/controller"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/model"
	"github.com/alicebob/miniredis/v2"
	altchalib "github.com/altcha-org/altcha-lib-go/v2"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/go-redis/redis/v8"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

const (
	altchaMessage  = "The automatic check against bots did not finish. Try again; if it happens again, reload the page."
	altchaRefusal  = `{"success":false,"message":"` + altchaMessage + `","message_key":"` + altchaMessage + `","code":"altcha_required"}`
	altchaPassword = "altcha-test-password"
	// What the sign-in route says to a wrong name or password, and what it
	// adds when the next try needs an answer.
	altchaWrong     = `{"success":false,"message":"Username or password is incorrect, or user has been banned","message_key":"Username or password is incorrect, or user has been banned"}`
	altchaWrongNext = `{"success":false,"message":"Username or password is incorrect, or user has been banned","message_key":"Username or password is incorrect, or user has been banned","data":{"altcha_required":true}}`
	// The register handler's answer to an empty body: the request got past
	// every check in front of the handler.
	altchaPassed = `{"success":false,"message":"Invalid parameters","message_key":"Invalid parameters"}`
)

var altchaStores = []string{"memory", "redis"}

var altchaDefaults = map[string]string{
	"AltchaCheckEnabled": "false", "AltchaLoginCheckEnabled": "false", "AltchaLoginFailures": "3", "AltchaLoginAddressFailures": "10", "AltchaMaxCounter": "60",
}

type altchaLog struct {
	mu   sync.Mutex
	text bytes.Buffer
}

func (l *altchaLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.text.Write(p)
}

// take returns the lines about the check written since the last call.
func (l *altchaLog) take() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	var lines []string
	for line := range strings.SplitSeq(l.text.String(), "\n") {
		if _, text, found := strings.Cut(line, "ALTCHA"); found {
			lines = append(lines, strings.TrimSpace("ALTCHA"+text))
		}
	}
	l.text.Reset()
	return lines
}

type altchaSite struct {
	engine *gin.Engine
	redis  *miniredis.Miniredis // nil without Redis
	log    *altchaLog
	mu     sync.Mutex
	sent   []string // receivers of mailed and texted codes
}

type altchaReply struct {
	Status  int
	Header  http.Header
	Body    string
	Success bool
	Message string
	Code    string
}

var altchaVisitors atomic.Int64

// newAltchaAddress is a client address no other request of the run used, so
// the memory of one case does not reach another.
func newAltchaAddress() string {
	n := altchaVisitors.Add(1)
	return fmt.Sprintf("10.%d.%d.%d", (n>>16)&255, (n>>8)&255, n&255)
}

// newAltchaSite starts the routers on a fresh database, with options saved
// the way the settings page saves them.
func newAltchaSite(t *testing.T, store string) *altchaSite {
	t.Helper()
	require.NoError(t, i18n.Init())
	gin.SetMode(gin.TestMode)
	site := &altchaSite{log: &altchaLog{}}

	previousDB, previousLogDB := model.DB, model.LOG_DB
	previousMain, previousLog := common.MainDatabaseType(), common.LogDatabaseType()
	previousRedis, previousClient, previousMaster := common.RedisEnabled, common.RDB, common.IsMasterNode
	previousSQLitePath, previousOptions := common.SQLitePath, common.OptionMap
	previousCritical, previousCriticalNum := common.CriticalRateLimitEnable, common.CriticalRateLimitNum
	previousGlobal, previousDefaultToken := common.GlobalApiRateLimitEnable, constant.GenerateDefaultToken
	previousTransport := http.DefaultTransport
	previousWriter, previousErrorWriter := gin.DefaultWriter, gin.DefaultErrorWriter
	t.Cleanup(func() {
		if connection, err := model.DB.DB(); err == nil {
			_ = connection.Close()
		}
		model.DB, model.LOG_DB = previousDB, previousLogDB
		common.SetDatabaseTypes(previousMain, previousLog)
		common.RedisEnabled, common.RDB, common.IsMasterNode = previousRedis, previousClient, previousMaster
		common.SQLitePath, common.OptionMap = previousSQLitePath, previousOptions
		common.CriticalRateLimitEnable, common.CriticalRateLimitNum = previousCritical, previousCriticalNum
		common.GlobalApiRateLimitEnable, constant.GenerateDefaultToken = previousGlobal, previousDefaultToken
		http.DefaultTransport = previousTransport
		gin.DefaultWriter, gin.DefaultErrorWriter = previousWriter, previousErrorWriter
	})

	t.Setenv("LOG_SQL_DSN", "")
	t.Setenv("SQL_DSN", "")
	common.SQLitePath = t.TempDir() + "/altcha.db?_pragma=busy_timeout(30000)&_pragma=journal_mode(WAL)&_txlock=immediate"
	common.IsMasterNode, common.RedisEnabled = true, false
	common.CriticalRateLimitEnable, common.GlobalApiRateLimitEnable = false, false
	constant.GenerateDefaultToken = false
	require.NoError(t, model.InitDB())
	require.NoError(t, model.InitLogDB())
	model.InitOptionMap()
	if store == "redis" {
		site.redis = miniredis.RunT(t)
		client := redis.NewClient(&redis.Options{Addr: site.redis.Addr(), MaxRetries: -1})
		t.Cleanup(func() { _ = client.Close() })
		common.RedisEnabled, common.RDB = true, client
	}
	gin.DefaultWriter, gin.DefaultErrorWriter = site.log, site.log

	model.ResetPhoneCodesForTest(nil)
	http.DefaultTransport = authEmailTransport(func(req *http.Request) (*http.Response, error) {
		if req.URL.Host != "api.resend.com" {
			return nil, fmt.Errorf("unexpected request to %s", req.URL.Host)
		}
		var mail struct{ To []string }
		if err := common.DecodeJson(req.Body, &mail); err != nil {
			return nil, err
		}
		site.deliver(mail.To...)
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{"id":"test-email"}`))}, nil
	})
	phoneSender := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, request *http.Request) {
		var text struct{ Phone string }
		_ = common.DecodeJson(request.Body, &text)
		site.deliver(text.Phone)
	}))
	t.Cleanup(phoneSender.Close)

	t.Cleanup(func() { site.save(t, altchaDefaults) })
	site.save(t, map[string]string{
		"RegisterEnabled": "true", "PasswordRegisterEnabled": "true", "PasswordLoginEnabled": "true",
		"ResendApiKey": "test-key", "ResendFrom": "sender@example.org",
	})
	site.save(t, map[string]string{"EmailProvider": "resend"})
	site.restore(t, map[string]string{
		"EmailVerificationEnabled": "true", "RegisterPhoneRequiredEnabled": "true", "PhoneVerificationEnabled": "true",
		"PhoneVerificationSendURL": phoneSender.URL, "PhoneVerificationSendSecret": "phone-test-secret",
	})
	site.start()
	return site
}

// withClock runs a case on a clock time.Sleep moves at once.
func (s *altchaSite) withClock(t *testing.T, run func(t *testing.T)) {
	t.Helper()
	synctest.Test(t, func(t *testing.T) {
		// What GORM keeps between queries cannot cross into another case's
		// clock, so each case has its own over the same connection.
		connection, err := model.DB.DB()
		require.NoError(t, err)
		database, logDatabase := model.DB, model.LOG_DB
		model.DB, err = gorm.Open(&sqlite.Dialector{Conn: connection}, &gorm.Config{})
		require.NoError(t, err)
		model.LOG_DB = model.DB
		defer func() { model.DB, model.LOG_DB = database, logDatabase }()
		run(t)
		synctest.Wait()
	})
}

func (s *altchaSite) start() {
	s.engine = gin.New()
	s.engine.Use(gin.RecoveryWithWriter(io.Discard))
	SetApiRouter(s.engine)
	SetRelayRouter(s.engine)
}

func (s *altchaSite) save(t *testing.T, options map[string]string) {
	t.Helper()
	for key, value := range options {
		require.NoError(t, model.UpdateOption(key, value), key)
	}
}

// restore saves options and puts the previous values back when the test ends.
func (s *altchaSite) restore(t *testing.T, options map[string]string) {
	t.Helper()
	previous := make(map[string]string, len(options))
	for key := range options {
		previous[key] = common.OptionMap[key]
	}
	t.Cleanup(func() { s.save(t, previous) })
	s.save(t, options)
}

func (s *altchaSite) deliver(receivers ...string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sent = append(s.sent, receivers...)
}

func (s *altchaSite) delivered(t *testing.T) []string {
	t.Helper()
	require.NoError(t, controller.WaitForAccountEmails(t.Context()))
	s.mu.Lock()
	defer s.mu.Unlock()
	sent := s.sent
	s.sent = nil
	return sent
}

// send makes one request from address; answer, when given, is the header the
// browser carries its answer in.
func (s *altchaSite) send(method, path, address string, body any, answer ...string) altchaReply {
	encoded, _ := common.Marshal(body)
	request := httptest.NewRequest(method, path, bytes.NewReader(encoded))
	request.RemoteAddr = address + ":4321"
	request.Header.Set("Content-Type", "application/json")
	for _, value := range answer {
		request.Header.Set("X-Altcha-Payload", value)
	}
	recorder := httptest.NewRecorder()
	s.engine.ServeHTTP(recorder, request)
	reply := altchaReply{Status: recorder.Code, Header: recorder.Header(), Body: recorder.Body.String()}
	var fields struct {
		Success bool
		Message string
		Code    any
	}
	if common.Unmarshal(recorder.Body.Bytes(), &fields) == nil {
		reply.Success, reply.Message = fields.Success, fields.Message
		reply.Code, _ = fields.Code.(string)
	}
	return reply
}

func (s *altchaSite) login(name, password, address string, answer ...string) altchaReply {
	return s.send(http.MethodPost, "/api/user/login", address, map[string]any{"username": name, "password": password}, answer...)
}

// puzzle asks for a puzzle, solves it and returns the answer as fields, so a
// case can change one of them before it is sent.
func (s *altchaSite) puzzle(t *testing.T) map[string]any {
	t.Helper()
	reply := s.send(http.MethodGet, "/api/altcha/challenge", newAltchaAddress(), nil)
	require.Equal(t, http.StatusOK, reply.Status, "GET /api/altcha/challenge")
	var challenge altchalib.Challenge
	require.NoError(t, common.UnmarshalJsonStr(reply.Body, &challenge))
	return solveAltcha(t, challenge)
}

func solveAltcha(t *testing.T, challenge altchalib.Challenge) map[string]any {
	t.Helper()
	solution, err := altchalib.SolveChallenge(altchalib.SolveChallengeOptions{Challenge: challenge, DeriveKey: altchalib.DeriveKeyPBKDF2()})
	require.NoError(t, err)
	require.NotNil(t, solution)
	encoded, err := common.Marshal(altchalib.Payload{Challenge: challenge, Solution: *solution})
	require.NoError(t, err)
	var fields map[string]any
	require.NoError(t, common.Unmarshal(encoded, &fields))
	return fields
}

func (s *altchaSite) answer(t *testing.T) string {
	t.Helper()
	return encodeAltcha(t, s.puzzle(t))
}

func encodeAltcha(t *testing.T, payload any) string {
	t.Helper()
	encoded, err := common.Marshal(payload)
	require.NoError(t, err)
	return base64.StdEncoding.EncodeToString(encoded)
}

func changedAltcha(t *testing.T, payload map[string]any, part, field string, value any) string {
	t.Helper()
	target := payload[part].(map[string]any)
	if part == "challenge" && field != "signature" {
		target = target["parameters"].(map[string]any)
	}
	require.NotEqual(t, value, target[field], field)
	if value == nil {
		delete(target, field)
	} else {
		target[field] = value
	}
	return encodeAltcha(t, payload)
}

func altchaLine(route, result string) string {
	return "ALTCHA check: route=" + route + " result=" + result
}

func TestAltchaAnswerIsCheckedOnce(t *testing.T) {
	const route = "/api/user/register"
	for _, store := range altchaStores {
		site := newAltchaSite(t, store)
		site.save(t, map[string]string{"AltchaCheckEnabled": "true", "AltchaMaxCounter": "10"})
		site.log.take()
		send := func(answer ...string) altchaReply {
			return site.send(http.MethodPost, route, newAltchaAddress(), map[string]any{}, answer...)
		}
		foreign := func(t *testing.T) string {
			counter, expires := 7, time.Now().Add(10*time.Minute)
			challenge, err := altchalib.CreateChallenge(altchalib.CreateChallengeOptions{
				Algorithm: "PBKDF2/SHA-256", Cost: 5000, KeyLength: 32, Counter: &counter, ExpiresAt: &expires,
				DeriveKey: altchalib.DeriveKeyPBKDF2(), HMACAlgorithm: altchalib.SHA512,
				HMACSignatureSecret: "another secret", HMACKeySignatureSecret: "another key secret",
			})
			require.NoError(t, err)
			return encodeAltcha(t, solveAltcha(t, challenge))
		}
		change := func(part, field string, value any) func(*testing.T) string {
			return func(t *testing.T) string { return changedAltcha(t, site.puzzle(t), part, field, value) }
		}
		text := func(value string) func(*testing.T) string {
			return func(*testing.T) string { return base64.StdEncoding.EncodeToString([]byte(value)) }
		}

		for _, tc := range []struct {
			name, result string
			answer       func(t *testing.T) string // nil sends no header
		}{
			{"none", "missing", nil},
			{"empty", "missing", func(*testing.T) string { return "" }},
			{"4097 characters", "malformed", func(t *testing.T) string {
				answer := site.answer(t)
				return answer + strings.Repeat("=", 4097-len(answer))
			}},
			{"not base64", "malformed", func(*testing.T) string { return "{not base64}" }},
			{"not JSON", "malformed", text("not JSON")},
			{"null", "malformed", text("null")},
			{"a list", "malformed", text("[1,2,3]")},
			{"an empty object", "malformed", text("{}")},
			{"deep nesting", "malformed", text(strings.Repeat(`[`, 1500) + strings.Repeat(`]`, 1500))},
			{"deep nesting in the data", "malformed", text(`{"challenge":{"parameters":{"data":` + strings.Repeat(`{"a":`, 400) + `1` + strings.Repeat(`}`, 400) + `}}}`)},
			{"another algorithm", "malformed", change("challenge", "algorithm", "SHA-256")},
			{"another cost", "malformed", change("challenge", "cost", 100000000)},
			{"another key length", "malformed", change("challenge", "keyLength", 100000000)},
			{"a counter below zero", "malformed", change("solution", "counter", -1)},
			{"a counter that is a word", "malformed", change("solution", "counter", "seven")},
			{"another salt", "signature", change("challenge", "salt", strings.Repeat("0", 32))},
			{"another nonce", "signature", change("challenge", "nonce", strings.Repeat("0", 32))},
			{"another expiry", "signature", change("challenge", "expiresAt", time.Now().Add(time.Hour).Unix())},
			{"no expiry", "signature", change("challenge", "expiresAt", nil)},
			{"no key signature", "signature", change("challenge", "keySignature", nil)},
			{"no signature", "signature", change("challenge", "signature", nil)},
			{"another key", "signature", change("solution", "derivedKey", strings.Repeat("0", 64))},
			{"a key that is not hex", "signature", change("solution", "derivedKey", "key")},
			{"another secret", "signature", foreign},
		} {
			t.Run(store+"/"+tc.name, func(t *testing.T) {
				var reply altchaReply
				if tc.answer == nil {
					reply = send()
				} else {
					reply = send(tc.answer(t))
				}
				assert.Equal(t, http.StatusOK, reply.Status)
				assert.JSONEq(t, altchaRefusal, reply.Body)
				assert.Equal(t, []string{altchaLine(route, tc.result)}, site.log.take())
			})
		}

		t.Run(store+"/expired", func(t *testing.T) {
			site.withClock(t, func(t *testing.T) {
				early, late := site.answer(t), site.answer(t)
				time.Sleep(10*time.Minute - time.Second)
				assert.JSONEq(t, altchaPassed, send(early).Body)
				time.Sleep(2 * time.Second)
				site.log.take()
				assert.JSONEq(t, altchaRefusal, send(late).Body)
				assert.JSONEq(t, altchaRefusal, send(early).Body)
				assert.Equal(t, []string{altchaLine(route, "expired"), altchaLine(route, "expired")}, site.log.take())
			})
		})

		t.Run(store+"/used twice in a row", func(t *testing.T) {
			payload := site.puzzle(t)
			answer := encodeAltcha(t, payload)
			assert.JSONEq(t, altchaPassed, send(answer).Body)
			assert.JSONEq(t, altchaRefusal, send(answer).Body)
			// The key is the proof; a rewritten answer to the same puzzle is
			// still the same answer.
			assert.JSONEq(t, altchaRefusal, send(changedAltcha(t, payload, "solution", "counter", 1)).Body)
			assert.JSONEq(t, altchaRefusal, send(changedAltcha(t, payload, "solution", "time", 1)).Body)
			key := payload["solution"].(map[string]any)["derivedKey"].(string)
			assert.JSONEq(t, altchaRefusal, send(changedAltcha(t, payload, "solution", "derivedKey", strings.ToUpper(key))).Body)
			lines := site.log.take()
			require.Len(t, lines, 5)
			assert.Regexp(t, `^`+altchaLine(route, "ok")+` solved_ms=\d+$`, lines[0])
			for _, line := range lines[1:] {
				assert.Equal(t, altchaLine(route, "used"), line)
			}
		})

		t.Run(store+"/used by many requests at once", func(t *testing.T) {
			answer := site.answer(t)
			replies := make([]altchaReply, 8)
			var requests sync.WaitGroup
			for i := range replies {
				requests.Go(func() { replies[i] = send(answer) })
			}
			requests.Wait()
			passed := 0
			for _, reply := range replies {
				if reply.Code == "" {
					passed++
					assert.JSONEq(t, altchaPassed, reply.Body)
				}
			}
			assert.Equal(t, 1, passed)
			site.log.take()
		})

		t.Run(store+"/the reported time stays inside its bounds", func(t *testing.T) {
			for reported, logged := range map[float64]string{-5: "0", 12.7: "13", 1e12: "600000"} {
				assert.JSONEq(t, altchaPassed, send(changedAltcha(t, site.puzzle(t), "solution", "time", reported)).Body)
				assert.Equal(t, []string{altchaLine(route, "ok") + " solved_ms=" + logged}, site.log.take())
			}
		})

		if site.redis != nil {
			t.Run(store+"/a request its client gave up uses the answer up", func(t *testing.T) {
				answer := site.answer(t)
				gone, cancel := context.WithCancel(t.Context())
				cancel()
				request := httptest.NewRequestWithContext(gone, http.MethodPost, route, strings.NewReader("{}"))
				request.Header.Set("X-Altcha-Payload", answer)
				site.engine.ServeHTTP(httptest.NewRecorder(), request)
				assert.JSONEq(t, altchaRefusal, send(answer).Body)
				site.log.take()
			})

			t.Run(store+"/Redis fails in the middle", func(t *testing.T) {
				answer := site.answer(t)
				site.redis.SetError("LOADING")
				t.Cleanup(func() { site.redis.SetError("") })
				for range 2 {
					assert.JSONEq(t, altchaPassed, send(answer).Body)
					lines := site.log.take()
					require.Len(t, lines, 2)
					assert.Contains(t, lines[0], "could not be remembered")
					assert.Contains(t, lines[1], altchaLine(route, "ok"))
				}
				assert.JSONEq(t, altchaPassed, send(site.answer(t)).Body, "a puzzle is still given out")
				assert.JSONEq(t, altchaRefusal, send().Body)
				site.log.take()
			})
		}
	}
}

func TestAltchaRoutesAskOnlyWhileTheOptionIsOn(t *testing.T) {
	for _, store := range altchaStores {
		site := newAltchaSite(t, store)
		site.save(t, map[string]string{"AltchaMaxCounter": "10"})
		for i := range 4 {
			require.NoError(t, model.DB.Create(&model.User{
				Username: fmt.Sprintf("holder%d", i), Email: fmt.Sprintf("holder%d@example.org", i), AffCode: fmt.Sprintf("holder%d", i), Status: common.UserStatusEnabled,
			}).Error)
		}
		for _, tc := range []struct {
			route    string
			request  func(address string, i int, answer ...string) altchaReply
			receiver func(i int) string
			accepted string
			// tooMany is the code limit's own answer, which a refused
			// request must not bring closer.
			tooMany int
		}{
			{
				route: "/api/verification",
				request: func(address string, i int, answer ...string) altchaReply {
					return site.send(http.MethodGet, fmt.Sprintf("/api/verification?email=new%d@example.org", i), address, nil, answer...)
				},
				receiver: func(i int) string { return fmt.Sprintf("new%d@example.org", i) },
				accepted: `{"message":"","success":true}`, tooMany: http.StatusTooManyRequests,
			},
			{
				route: "/api/verification/phone",
				request: func(address string, i int, answer ...string) altchaReply {
					return site.send(http.MethodPost, "/api/verification/phone", address, map[string]any{"phone": fmt.Sprintf("+44791112345%d", i)}, answer...)
				},
				receiver: func(i int) string { return fmt.Sprintf("+44791112345%d", i) },
				accepted: `{"data":{"resend_after":60,"expires_in":300,"code_length":6},"message":"","success":true}`, tooMany: http.StatusTooManyRequests,
			},
			{
				route: "/api/reset_password",
				request: func(address string, i int, answer ...string) altchaReply {
					return site.send(http.MethodGet, fmt.Sprintf("/api/reset_password?email=holder%d@example.org", i), address, nil, answer...)
				},
				receiver: func(i int) string { return fmt.Sprintf("holder%d@example.org", i) },
				accepted: `{"message":"","success":true}`, tooMany: http.StatusTooManyRequests,
			},
			{
				route: "/api/user/register",
				request: func(address string, i int, answer ...string) altchaReply {
					return site.send(http.MethodPost, "/api/user/register", address, map[string]any{}, answer...)
				},
				accepted: altchaPassed, tooMany: http.StatusOK,
			},
		} {
			t.Run(store+tc.route, func(t *testing.T) {
				expectSent := func(i int) {
					t.Helper()
					if tc.receiver == nil {
						assert.Empty(t, site.delivered(t))
						return
					}
					assert.Equal(t, []string{tc.receiver(i)}, site.delivered(t))
				}
				site.save(t, map[string]string{"AltchaCheckEnabled": "false", "AltchaLoginCheckEnabled": "true"})
				reply := tc.request(newAltchaAddress(), 0)
				assert.Equal(t, http.StatusOK, reply.Status)
				assert.JSONEq(t, tc.accepted, reply.Body)
				expectSent(0)
				site.log.take()

				site.save(t, map[string]string{"AltchaCheckEnabled": "true", "AltchaLoginCheckEnabled": "false"})
				address := newAltchaAddress()
				for range 3 {
					reply = tc.request(address, 1)
					assert.Equal(t, http.StatusOK, reply.Status)
					assert.JSONEq(t, altchaRefusal, reply.Body)
					assert.Equal(t, []string{altchaLine(tc.route, "missing")}, site.log.take())
				}
				assert.Empty(t, site.delivered(t))
				answer := site.answer(t)
				reply = tc.request(address, 1, answer)
				assert.JSONEq(t, tc.accepted, reply.Body)
				expectSent(1)
				assert.JSONEq(t, altchaRefusal, tc.request(address, 2, answer).Body, "an answer works once")
				assert.JSONEq(t, tc.accepted, tc.request(address, 2, site.answer(t)).Body)
				expectSent(2)
				assert.Equal(t, tc.tooMany, tc.request(address, 3, site.answer(t)).Status)
				site.delivered(t)

				unused := site.answer(t)
				site.save(t, map[string]string{"AltchaCheckEnabled": "false"})
				site.log.take()
				reply = tc.request(newAltchaAddress(), 3, unused)
				assert.NotEqual(t, "altcha_required", reply.Code, "switched off, the check ends at once")
				assert.Empty(t, site.log.take())
				site.delivered(t)
			})
		}
	}
}

// The routes with a limit per address keep it in front of the check, so a
// refusal does not open a way around it.
func TestAltchaStandsBehindTheRequestLimits(t *testing.T) {
	for _, store := range altchaStores {
		site := newAltchaSite(t, store)
		common.CriticalRateLimitEnable, common.CriticalRateLimitNum = true, 2
		site.start()
		site.save(t, map[string]string{"AltchaCheckEnabled": "true", "AltchaLoginCheckEnabled": "true", "AltchaLoginFailures": "0"})
		for _, request := range [][2]string{
			{http.MethodPost, "/api/user/register"}, {http.MethodPost, "/api/user/login"}, {http.MethodGet, "/api/reset_password?email=a@example.org"},
		} {
			address := newAltchaAddress()
			for range 2 {
				assert.JSONEq(t, altchaRefusal, site.send(request[0], request[1], address, map[string]any{}).Body, request[1])
			}
			assert.Equal(t, http.StatusTooManyRequests, site.send(request[0], request[1], address, map[string]any{}).Status, request[1])
		}
	}
}

func TestAltchaLeavesEveryOtherRouteAlone(t *testing.T) {
	checked := map[string]bool{
		"GET /api/verification": true, "POST /api/verification/phone": true, "GET /api/reset_password": true,
		"POST /api/user/register": true, "POST /api/user/login": true,
		// The new route, and the status that states the options.
		"GET /api/altcha/challenge": true, "GET /api/status": true,
	}
	unixTime := regexp.MustCompile(`\b1\d{9}\b`)
	ask := func(site *altchaSite) map[string]string {
		answers := map[string]string{}
		for _, route := range site.engine.Routes() {
			name := route.Method + " " + route.Path
			if checked[name] {
				continue
			}
			var path []string
			for part := range strings.SplitSeq(route.Path, "/") {
				if strings.HasPrefix(part, ":") || strings.HasPrefix(part, "*") {
					part = "1"
				}
				path = append(path, part)
			}
			reply := site.send(route.Method, strings.Join(path, "/"), newAltchaAddress(), map[string]any{})
			answers[name] = fmt.Sprint(reply.Status, " ", unixTime.ReplaceAllString(reply.Body, "now"))
		}
		return answers
	}
	off := ask(newAltchaSite(t, "memory"))
	site := newAltchaSite(t, "memory")
	site.save(t, map[string]string{"AltchaCheckEnabled": "true", "AltchaLoginCheckEnabled": "true", "AltchaLoginFailures": "0"})
	require.Equal(t, "altcha_required", site.login("anyone", "anything", newAltchaAddress()).Code, "the options are on")
	site.log.take()
	on := ask(site)
	assert.Empty(t, site.log.take(), "no other route is checked")
	assert.Equal(t, off, on)
	for _, name := range []string{
		"POST /api/user/login/2fa", "POST /api/user/login/verify", "POST /api/user/login/phone/resend", "POST /api/user/passkey/login/begin",
		"POST /api/user/login/passkey/begin", "GET /api/oauth/:provider", "POST /api/user/reset", "GET /api/invitation/check", "POST /api/user/checkin",
		"GET /api/user/self", "POST /v1/chat/completions",
	} {
		assert.Contains(t, on, name)
	}
}

func TestAltchaSignInIsAskedAfterFailedTries(t *testing.T) {
	for _, store := range altchaStores {
		site := newAltchaSite(t, store)
		hash, err := common.Password2Hash(altchaPassword)
		require.NoError(t, err)
		account := func(t *testing.T, status int) string {
			t.Helper()
			name := fmt.Sprintf("holder%d", altchaVisitors.Add(1))
			require.NoError(t, model.DB.Create(&model.User{Username: name, Password: hash, AffCode: name, Status: status, Group: "default", Role: common.RoleCommonUser}).Error)
			return name
		}
		fail := func(t *testing.T, name, address string, want string, answer ...string) {
			t.Helper()
			reply := site.login(name, "not the password", address, answer...)
			assert.Equal(t, http.StatusOK, reply.Status)
			assert.JSONEq(t, want, reply.Body)
		}
		signIn := func(t *testing.T, name, address string, answer ...string) {
			t.Helper()
			reply := site.login(name, altchaPassword, address, answer...)
			assert.True(t, reply.Success, reply.Body)
			assert.Contains(t, reply.Body, `"access_token"`)
		}
		refused := func(t *testing.T, name, address string, answer ...string) {
			t.Helper()
			reply := site.login(name, altchaPassword, address, answer...)
			assert.Equal(t, http.StatusOK, reply.Status)
			assert.JSONEq(t, altchaRefusal, reply.Body)
			assert.Empty(t, reply.Header.Values("Set-Cookie"))
		}
		later := func(duration time.Duration) {
			time.Sleep(duration)
			if site.redis != nil {
				site.redis.FastForward(duration)
			}
		}

		for _, tc := range []struct {
			name string
			run  func(t *testing.T)
		}{
			{"three failures, then the check", func(t *testing.T) {
				name, address := account(t, common.UserStatusEnabled), newAltchaAddress()
				fail(t, name, address, altchaWrong)
				fail(t, name, address, altchaWrong)
				fail(t, name, address, altchaWrongNext)
				site.log.take()
				refused(t, name, address)
				refused(t, name, newAltchaAddress())
				assert.Equal(t, []string{altchaLine("/api/user/login", "missing"), altchaLine("/api/user/login", "missing")}, site.log.take())
				answer := site.answer(t)
				fail(t, name, address, altchaWrongNext, answer)
				refused(t, name, address, answer)
				signIn(t, name, address, site.answer(t))
				signIn(t, name, address)
			}},
			{"by name from three addresses", func(t *testing.T) {
				name := account(t, common.UserStatusEnabled)
				fail(t, name, newAltchaAddress(), altchaWrong)
				fail(t, "  "+strings.ToUpper(name), newAltchaAddress(), altchaWrong)
				fail(t, name+" ", newAltchaAddress(), altchaWrongNext)
				address := newAltchaAddress()
				refused(t, name, address)
				signIn(t, account(t, common.UserStatusEnabled), address)
			}},
			{"three names from one address bring no check", func(t *testing.T) {
				address := newAltchaAddress()
				for range 3 {
					fail(t, account(t, common.UserStatusEnabled), address, altchaWrong)
				}
				signIn(t, account(t, common.UserStatusEnabled), address)
			}},
			{"by address with ten names", func(t *testing.T) {
				address, holder := newAltchaAddress(), account(t, common.UserStatusEnabled)
				for range 9 {
					fail(t, account(t, common.UserStatusEnabled), address, altchaWrong)
				}
				fail(t, account(t, common.UserStatusEnabled), address, altchaWrongNext)
				refused(t, holder, address)
				signIn(t, holder, address, site.answer(t))
				signIn(t, holder, newAltchaAddress())
				later(15 * time.Minute)
				signIn(t, holder, address)
			}},
			{"the number of an address acts at the next request", func(t *testing.T) {
				address, holder := newAltchaAddress(), account(t, common.UserStatusEnabled)
				site.save(t, map[string]string{"AltchaLoginAddressFailures": "1"})
				fail(t, account(t, common.UserStatusEnabled), address, altchaWrongNext)
				refused(t, holder, address)
				site.save(t, map[string]string{"AltchaLoginAddressFailures": "100"})
				signIn(t, holder, address)
				for i := range 98 {
					fail(t, fmt.Sprintf("%s-nobody%d", holder, i), address, altchaWrong)
				}
				fail(t, holder+"-nobody", address, altchaWrongNext)
				refused(t, holder, address)
			}},
			{"an unknown name behaves the same", func(t *testing.T) {
				name := account(t, common.UserStatusEnabled) + "-nobody"
				fail(t, name, newAltchaAddress(), altchaWrong)
				fail(t, name, newAltchaAddress(), altchaWrong)
				fail(t, name, newAltchaAddress(), altchaWrongNext)
				refused(t, name, newAltchaAddress())
			}},
			{"a banned account behaves the same", func(t *testing.T) {
				name := account(t, common.UserStatusDisabled)
				for i := range 3 {
					want := altchaWrong
					if i == 2 {
						want = altchaWrongNext
					}
					assert.JSONEq(t, want, site.login(name, altchaPassword, newAltchaAddress()).Body)
				}
				refused(t, name, newAltchaAddress())
			}},
			{"what is no failed try does not count", func(t *testing.T) {
				name, address := account(t, common.UserStatusEnabled), newAltchaAddress()
				fail(t, name, address, altchaWrong)
				fail(t, name, address, altchaWrong)
				for range 3 {
					assert.JSONEq(t, altchaPassed, site.login(name, "", address).Body)
					assert.JSONEq(t, altchaPassed, site.login("", altchaPassword, address).Body)
					assert.JSONEq(t, altchaPassed, site.login("  ", altchaPassword, address).Body)
				}
				common.PasswordLoginEncryptionEnabled = true
				for range 3 {
					undecipherable := map[string]any{"username": name, "password_encrypted": "x", "encryption_key_id": "gone"}
					assert.JSONEq(t, altchaWrong, site.send(http.MethodPost, "/api/user/login", address, undecipherable).Body)
				}
				common.PasswordLoginEncryptionEnabled = false
				broken := func(db *gorm.DB) { _ = db.AddError(errors.New("connection lost")) }
				require.NoError(t, model.DB.Callback().Query().Before("gorm:query").Register("altcha:broken", broken))
				for range 3 {
					assert.Contains(t, site.login(name, altchaPassword, address).Message, "Database error")
				}
				require.NoError(t, model.DB.Callback().Query().Remove("altcha:broken"))
				signIn(t, name, address)
			}},
			{"a right password clears the name", func(t *testing.T) {
				name := account(t, common.UserStatusEnabled)
				for range 3 {
					fail(t, name, newAltchaAddress(), altchaWrong)
					fail(t, name, newAltchaAddress(), altchaWrong)
					signIn(t, name, newAltchaAddress())
				}
			}},
			{"a right password does not clear the address", func(t *testing.T) {
				name, address := account(t, common.UserStatusEnabled), newAltchaAddress()
				fail(t, name, address, altchaWrong)
				fail(t, name, address, altchaWrong)
				signIn(t, name, address)
				for range 7 {
					fail(t, account(t, common.UserStatusEnabled), address, altchaWrong)
				}
				fail(t, account(t, common.UserStatusEnabled), address, altchaWrongNext)
				refused(t, name, address)
				signIn(t, name, newAltchaAddress())
			}},
			{"a failure counts for fifteen minutes", func(t *testing.T) {
				name := account(t, common.UserStatusEnabled)
				fail(t, name, newAltchaAddress(), altchaWrong)
				later(10 * time.Minute)
				fail(t, name, newAltchaAddress(), altchaWrong)
				fail(t, name, newAltchaAddress(), altchaWrongNext)
				later(5*time.Minute - time.Second)
				refused(t, name, newAltchaAddress())
				later(2 * time.Second)
				// Two are left, and refused requests added none.
				fail(t, name, newAltchaAddress(), altchaWrongNext)
				later(10 * time.Minute)
				fail(t, name, newAltchaAddress(), altchaWrong)
				later(15 * time.Minute)
				fail(t, name, newAltchaAddress(), altchaWrong)
				signIn(t, name, newAltchaAddress())
			}},
			{"the option switched off between two tries", func(t *testing.T) {
				name, address := account(t, common.UserStatusEnabled), newAltchaAddress()
				fail(t, name, address, altchaWrong)
				fail(t, name, address, altchaWrong)
				fail(t, name, address, altchaWrongNext)
				refused(t, name, address)
				site.save(t, map[string]string{"AltchaLoginCheckEnabled": "false"})
				fail(t, name, address, altchaWrong)
				signIn(t, name, address)
			}},
			{"zero failures ask on every sign-in", func(t *testing.T) {
				site.save(t, map[string]string{"AltchaLoginFailures": "0", "AltchaLoginAddressFailures": "100"})
				name, address := account(t, common.UserStatusEnabled), newAltchaAddress()
				refused(t, name, address)
				fail(t, name, address, altchaWrongNext, site.answer(t))
				signIn(t, name, address, site.answer(t))
				refused(t, name, address)
			}},
			{"Redis down asks nothing", func(t *testing.T) {
				if site.redis == nil {
					return
				}
				name, address := account(t, common.UserStatusEnabled), newAltchaAddress()
				fail(t, name, address, altchaWrong)
				fail(t, name, address, altchaWrong)
				fail(t, name, address, altchaWrongNext)
				refused(t, name, address)
				site.redis.SetError("LOADING")
				defer site.redis.SetError("")
				fail(t, name, address, altchaWrong)
				signIn(t, name, address)
			}},
		} {
			t.Run(store+"/"+tc.name, func(t *testing.T) {
				site.save(t, map[string]string{
					"AltchaLoginCheckEnabled": "true", "AltchaLoginFailures": "3", "AltchaLoginAddressFailures": "10", "AltchaMaxCounter": "10",
				})
				site.withClock(t, tc.run)
			})
		}
	}
}

func TestAltchaOptions(t *testing.T) {
	const path = "/api/altcha/challenge"
	for _, store := range altchaStores {
		t.Run(store, func(t *testing.T) {
			site := newAltchaSite(t, store)
			status := func() map[string]any {
				var reply struct{ Data map[string]any }
				require.NoError(t, common.UnmarshalJsonStr(site.send(http.MethodGet, "/api/status", newAltchaAddress(), nil).Body, &reply))
				maps.DeleteFunc(reply.Data, func(name string, _ any) bool { return !strings.Contains(strings.ToLower(name), "altcha") })
				return reply.Data
			}
			for key, value := range altchaDefaults {
				assert.Equal(t, value, common.OptionMap[key], key)
			}
			assert.Equal(t, map[string]any{"altcha_check": false, "altcha_login_check": false}, status())
			assert.Equal(t, http.StatusNotFound, site.send(http.MethodGet, path, newAltchaAddress(), nil).Status)

			for key, bounds := range map[string][2]int{
				"AltchaLoginFailures": {0, 100}, "AltchaLoginAddressFailures": {1, 100}, "AltchaMaxCounter": {10, 1000},
			} {
				for _, value := range []string{fmt.Sprint(bounds[0] - 1), fmt.Sprint(bounds[1] + 1), "-1", "", "x", "12.5"} {
					assert.EqualError(t, model.UpdateOption(key, value), fmt.Sprintf("%s must be a whole number from %d to %d", key, bounds[0], bounds[1]), value)
					assert.Error(t, model.UpdateOptionsBulk(map[string]string{key: value}), value)
				}
				assert.Equal(t, altchaDefaults[key], common.OptionMap[key], "a refused value is not kept")
				for _, value := range bounds {
					assert.NoError(t, model.UpdateOption(key, fmt.Sprint(value)))
				}
			}

			site.save(t, map[string]string{"AltchaLoginCheckEnabled": "true", "AltchaLoginAddressFailures": "1"})
			for _, value := range []string{"0", "101", "x"} {
				require.NoError(t, model.DB.Save(&model.Option{Key: "AltchaLoginAddressFailures", Value: value}).Error)
				model.InitOptionMap()
				assert.JSONEq(t, altchaWrongNext, site.login("nobody"+value, "anything", newAltchaAddress()).Body, "a stored value out of range leaves the one in use")
			}

			site.save(t, map[string]string{"AltchaMaxCounter": "11", "AltchaLoginCheckEnabled": "true"})
			assert.Equal(t, map[string]any{"altcha_check": false, "altcha_login_check": true}, status())
			assert.Equal(t, http.StatusOK, site.send(http.MethodGet, path, newAltchaAddress(), nil).Status)
			site.save(t, map[string]string{"AltchaCheckEnabled": "true", "AltchaLoginCheckEnabled": "false"})
			assert.Equal(t, map[string]any{"altcha_check": true, "altcha_login_check": false}, status())

			address, counters := newAltchaAddress(), map[int]bool{}
			for range 20 {
				reply := site.send(http.MethodGet, path, address, nil)
				require.Equal(t, http.StatusOK, reply.Status, reply.Body)
				assert.Contains(t, reply.Header.Get("Cache-Control"), "no-store")
				var challenge altchalib.Challenge
				require.NoError(t, common.UnmarshalJsonStr(reply.Body, &challenge))
				parameters := challenge.Parameters
				assert.Equal(t, "PBKDF2/SHA-256", parameters.Algorithm)
				assert.Equal(t, 5000, parameters.Cost)
				assert.Equal(t, 32, parameters.KeyLength)
				assert.InDelta(t, time.Now().Add(10*time.Minute).Unix(), parameters.ExpiresAt, 2)
				assert.Len(t, challenge.Signature, 128)
				assert.Len(t, parameters.KeySignature, 128)
				counters[int(solveAltcha(t, challenge)["solution"].(map[string]any)["counter"].(float64))] = true
			}
			for counter := range counters {
				assert.True(t, counter >= 6 && counter <= 11, counter)
			}
			assert.Greater(t, len(counters), 1, "the answer is drawn anew")

			site.save(t, map[string]string{"AltchaCheckEnabled": "false"})
			assert.Equal(t, http.StatusNotFound, site.send(http.MethodGet, path, newAltchaAddress(), nil).Status)
		})
	}
}

func TestAltchaPuzzleBudgetOfAnAddress(t *testing.T) {
	for _, store := range altchaStores {
		t.Run(store, func(t *testing.T) {
			site := newAltchaSite(t, store)
			site.save(t, map[string]string{"AltchaCheckEnabled": "true"})
			ask := func(address string) altchaReply {
				return site.send(http.MethodGet, "/api/altcha/challenge", address, nil)
			}
			address := newAltchaAddress()
			for i := range 300 {
				require.Equal(t, http.StatusOK, ask(address).Status, "request %d", i+1)
			}
			limited := ask(address)
			assert.Equal(t, http.StatusTooManyRequests, limited.Status)
			assert.NotEmpty(t, limited.Header.Get("Retry-After"))
			assert.Equal(t, http.StatusOK, ask(newAltchaAddress()).Status)
		})
	}
}
