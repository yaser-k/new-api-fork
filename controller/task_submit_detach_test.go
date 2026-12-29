package controller

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	pluginruntime "github.com/QuantumNous/new-api/pkg/jsplugin"
	perfmetrics "github.com/QuantumNous/new-api/pkg/perf_metrics"
	"github.com/QuantumNous/new-api/relay"
	kitdto "github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
	"gorm.io/gorm"
)

const (
	detachVideoModel    = "detach-video"
	detachUpstreamModel = "vendor/upstream-video-9"
	detachMockModel     = "detach-mock-video"
	detachRate          = 0.02
	detachReserved      = 5
	detachLink          = "https://objects.upstream.example/a.mp4?Signature=cut"
	detachInlineVideo   = "AAAAIGZ0eXBpc29tAAACAGlzb21pc28yYXZjMW1wNDE="

	// detachWindow leaves an upstream that answers at once well inside the
	// window; detachAtOnce ends the window after 50 ms and the submission
	// after 4.5 s; detachShortLimit ends it after 0.9 s.
	detachWindow     = time.Second
	detachAtOnce     = 5 * time.Millisecond
	detachShortLimit = time.Millisecond
)

// detachMockPlugin is a second plugin whose submission is the generation: it
// serves a native route, takes a file and can fail in its own hook.
const detachMockPlugin = `
export const meta = {apiVersion: 1, key: "detach-mock", name: "Detach mock", version: "1.0.0", author: {name: "Test"},
  models: ["detach-mock-video"], fetchMode: "per_task", submitIdempotent: false, submitDetach: {afterSeconds: 10, timeoutSeconds: 900},
  usageSchema: {seconds: {type: "number", unit: "second"}},
  routes: [{method: "POST", path: "/detach-mock/submit", type: "submit", decode: "create", render: "show"}],
  protocols: ["openai_video"]};
export const native = {
  create(ctx) { return {kind: "submit", model: ctx.body.value.model, requestBody: ctx.body.value}; },
  show(ctx, task) { return {id: task.task_id, state: task.status}; },
};
export function buildSubmitRequest(ctx) {
  const url = ctx.baseUrl + "/v1/videos/generations", headers = {Authorization: "Bearer " + ctx.apiKey};
  if (!ctx.files.length) return {url: url, method: "POST", headers: headers, body: {model: ctx.upstreamModel}};
  return {url: url, method: "POST", headers: headers, bodyType: "multipart", parts: [{name: "model", value: ctx.upstreamModel}, {name: "input", fileRef: ctx.files[0].ref}]};
}
export function parseSubmitResponse(ctx, resp) {
  if (resp.body.throws) throw new Error("no video in " + ctx.baseUrl + " for " + ctx.apiKey);
  if (resp.body.pending) return {taskId: "job-1", taskData: {pending: true}, state: {step: 1}};
  return {taskId: "job-1", taskData: {seconds: 5}, immediate: {status: "SUCCESS"}};
}
export function extractUsage() { return {seconds: 5}; }
export function extractUsageOnComplete(task, result, data) { return {seconds: (data || {}).seconds || 5}; }
export function buildQueryRequest(ctx) { return {url: ctx.baseUrl + "/query/" + ctx.taskId}; }
export function parseTaskResult(ctx, body) { return {status: body.status}; }
export function listArtifacts() { return []; }
export function buildContentRequest() { throw new Error("artifact_not_found"); }
export const protocols = {openai_video: {
  decodeRequest(ctx) { return {kind: "submit", model: ctx.model, requestBody: {model: ctx.model}}; },
  render(ctx, task) { return {id: task.task_id, status: task.status}; },
}};`

// detachReply is what the stand-in upstream does with a request it holds.
type detachReply struct {
	status int
	header map[string]string
	body   string
	cut    bool // close the connection, after the body when there is one
}

type detachRequest struct {
	key   string
	read  func() string // the request body, read when asked
	left  <-chan struct{}
	reply chan detachReply
}

// detachUpstream holds every generation until the test answers it by hand.
type detachUpstream struct {
	*httptest.Server
	generations atomic.Int32
	queries     atomic.Int32
	requests    chan *detachRequest
	stopped     chan struct{}
}

func newDetachUpstream() *detachUpstream {
	upstream := &detachUpstream{requests: make(chan *detachRequest, 64), stopped: make(chan struct{})}
	upstream.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/videos/generations" {
			upstream.queries.Add(1)
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"status":"SUCCESS"}`)
			return
		}
		upstream.generations.Add(1)
		request := &detachRequest{key: r.Header.Get("Authorization"), left: r.Context().Done(), reply: make(chan detachReply, 1)}
		request.read = sync.OnceValue(func() string {
			body, _ := io.ReadAll(r.Body)
			return string(body)
		})
		if r.ContentLength < 1<<20 {
			request.read()
		}
		upstream.requests <- request
		select {
		case reply := <-request.reply:
			request.read()
			if reply.cut && reply.status == 0 {
				panic(http.ErrAbortHandler)
			}
			w.Header().Set("Content-Type", "application/json")
			for name, value := range reply.header {
				w.Header().Set(name, value)
			}
			w.WriteHeader(reply.status)
			_, _ = io.WriteString(w, reply.body)
			if reply.cut {
				_ = http.NewResponseController(w).Flush()
				panic(http.ErrAbortHandler)
			}
		case <-r.Context().Done():
		case <-upstream.stopped:
		}
	}))
	return upstream
}

func (u *detachUpstream) next(t *testing.T) *detachRequest {
	t.Helper()
	select {
	case request := <-u.requests:
		return request
	case <-time.After(10 * time.Second):
		require.FailNow(t, "the upstream received no generation request")
		return nil
	}
}

// panicTransport answers as the upstream does with a body that panics when it
// is read, like a fault in the gateway's own reading of a reply.
type panicTransport struct{ http.RoundTripper }

type panicBody struct{ io.ReadCloser }

func (panicBody) Read([]byte) (int, error) { panic("reading the reply failed") }

func (p panicTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	response, err := p.RoundTripper.RoundTrip(request)
	if err == nil {
		response.Body = panicBody{response.Body}
	}
	return response, err
}

func panicOnReplies(t *testing.T) {
	client := service.GetHttpClient()
	transport := client.Transport
	client.Transport = panicTransport{transport}
	t.Cleanup(func() { client.Transport = transport })
}

// detachBalance is everything a submission moves. Logs are the consume and
// refund rows, oldest first, as {type, quota}.
type detachBalance struct {
	Wallet, Subscription, Token, TokenUsed, Used, Requests int
	Logs                                                   [][2]int
}

// detachGateway is the gateway's own submission chain in front of one
// customer and two channels of the stand-in upstream.
type detachGateway struct {
	db           *gorm.DB
	server       *httptest.Server
	upstream     *detachUpstream
	user         model.User
	token        model.Token
	subscription *model.UserSubscription
	channels     [2]model.Channel
	initial      int
}

var detachCustomers atomic.Int32

// setupDetachDatabase prepares what the customers of one test share.
func setupDetachDatabase(t *testing.T) *gorm.DB {
	t.Helper()
	db := setupTaskBillingDatabase(t)
	require.NoError(t, db.AutoMigrate(&model.Ability{}, &model.PerfMetric{}))
	t.Cleanup(func() { require.NoError(t, db.Migrator().DropTable(&model.Ability{}, &model.PerfMetric{})) })
	// A node that is not the master only takes the dialect's column names.
	t.Setenv("LOG_SQL_DSN", "")
	previousMaster := common.IsMasterNode
	common.IsMasterNode = false
	require.NoError(t, model.InitLogDB())
	common.IsMasterNode = previousMaster
	gin.SetMode(gin.TestMode)
	require.NoError(t, i18n.Init())
	service.InitHttpClient()

	previousRetries, previousDisable, previousErrorLog := common.RetryTimes, common.AutomaticDisableChannelEnabled, constant.ErrorLogEnabled
	previousTimeout, previousLimit := constant.TaskTimeoutMinutes, constant.TaskQueryLimit
	previousAdaptor, previousReport, previousUnit := service.GetTaskAdaptorFunc, service.ReportTaskFunc, relay.TaskSubmitDetachUnit
	common.RetryTimes, common.AutomaticDisableChannelEnabled, constant.ErrorLogEnabled = 1, false, false
	constant.TaskTimeoutMinutes, constant.TaskQueryLimit = 4320, 1000
	service.GetTaskAdaptorFunc = func(platform constant.TaskPlatform) service.TaskPollingAdaptor {
		if adaptor := relay.GetTaskAdaptor(platform); adaptor != nil {
			return adaptor
		}
		return nil
	}
	service.ReportTaskFunc = nil
	price := fmt.Sprintf(`tier("video", u("seconds") * %v)`, detachRate)
	withTieredBillingConfig(t, map[string]string{detachVideoModel: "tiered_expr", detachMockModel: "tiered_expr"}, map[string]string{detachVideoModel: price, detachMockModel: price})
	pluginruntime.DefaultRegistry.SetAddedModels(map[string][]string{"openai-sync-video": {detachVideoModel}})
	t.Cleanup(func() {
		common.RetryTimes, common.AutomaticDisableChannelEnabled, constant.ErrorLogEnabled = previousRetries, previousDisable, previousErrorLog
		constant.TaskTimeoutMinutes, constant.TaskQueryLimit = previousTimeout, previousLimit
		service.GetTaskAdaptorFunc, service.ReportTaskFunc, relay.TaskSubmitDetachUnit = previousAdaptor, previousReport, previousUnit
		pluginruntime.DefaultRegistry.SetAddedModels(nil)
	})
	return db
}

func registerDetachMock(t *testing.T) {
	t.Helper()
	_, err := pluginruntime.DefaultRegistry.Register(detachMockPlugin, pluginruntime.Options{})
	require.NoError(t, err)
	t.Cleanup(func() { _ = pluginruntime.DefaultRegistry.Unregister("detach-mock") })
}

// newDetachGateway adds a customer who pays from funding ("wallet" or
// "subscription") and two channels only this customer's requests select.
func newDetachGateway(t *testing.T, db *gorm.DB, funding string, unit time.Duration, lookup bool) *detachGateway {
	t.Helper()
	relay.TaskSubmitDetachUnit = unit
	number := detachCustomers.Add(1)
	gateway := &detachGateway{db: db, upstream: newDetachUpstream(), initial: int(20 * common.QuotaPerUnit)}
	gateway.user = model.User{
		Username: fmt.Sprintf("detach_user_%d", number), AffCode: fmt.Sprintf("detach_%d", number), Quota: gateway.initial,
		Status: common.UserStatusEnabled, Role: common.RoleCommonUser, Group: "default",
	}
	gateway.user.SetSetting(kitdto.UserSetting{BillingPreference: funding + "_only"})
	require.NoError(t, db.Create(&gateway.user).Error)
	gateway.token = model.Token{
		UserId: gateway.user.Id, Key: fmt.Sprintf("detachtoken%037d", number), Name: "detach", Status: common.TokenStatusEnabled,
		ExpiredTime: -1, RemainQuota: gateway.initial, Group: "default",
	}
	require.NoError(t, db.Create(&gateway.token).Error)
	if funding == "subscription" {
		plan := model.SubscriptionPlan{
			Title: fmt.Sprintf("Detach-%d", number), DurationUnit: model.SubscriptionDurationDay, DurationValue: 1,
			TotalAmount: int64(gateway.initial), QuotaResetPeriod: model.SubscriptionResetNever, AllowWalletOverflow: common.GetPointer(false), Enabled: true,
		}
		require.NoError(t, db.Create(&plan).Error)
		now := model.GetDBTimestamp()
		gateway.subscription = &model.UserSubscription{UserId: gateway.user.Id, PlanId: plan.Id, AmountTotal: int64(gateway.initial), StartTime: now, EndTime: now + 3600, Status: "active"}
		require.NoError(t, db.Create(gateway.subscription).Error)
	}

	require.NoError(t, db.Where("1 = 1").Delete(&model.Ability{}).Error)
	pluginConfig := map[string]any{"models": map[string]any{detachVideoModel: map[string]any{"keys": []any{"DEFAULT"}}}}
	if lookup {
		pluginConfig["file_lookup_path"], pluginConfig["request_id_header"] = "/v1/generations/{request_id}", "X-Upstream-Request"
	}
	encodedConfig, err := common.Marshal(pluginConfig)
	require.NoError(t, err)
	mapping := fmt.Sprintf(`{"%s":"%s"}`, detachVideoModel, detachUpstreamModel)
	for i := range gateway.channels {
		channel := &gateway.channels[i]
		*channel = model.Channel{
			Name: fmt.Sprintf("detach-%d-%d", number, i), Type: constant.ChannelTypeTaskPlugin, Key: fmt.Sprintf("sk-channel-secret-%d", i), BaseURL: &gateway.upstream.URL,
			Status: common.ChannelStatusEnabled, Models: detachVideoModel, Group: "default", Priority: common.GetPointer(int64(10 - i)), ModelMapping: &mapping,
		}
		channel.SetSetting(kitdto.ChannelSettings{TaskPluginKey: "openai-sync-video"})
		channel.SetOtherSettings(kitdto.ChannelOtherSettings{PluginConfig: encodedConfig})
		require.NoError(t, db.Create(channel).Error)
		require.NoError(t, channel.AddAbilities(nil))
	}
	mock := &model.Channel{
		Name: fmt.Sprintf("detach-mock-%d", number), Type: constant.ChannelTypeTaskPlugin, Key: "sk-channel-secret-mock", BaseURL: &gateway.upstream.URL,
		Status: common.ChannelStatusEnabled, Models: detachMockModel, Group: "default",
	}
	mock.SetSetting(kitdto.ChannelSettings{TaskPluginKey: "detach-mock"})
	mock.SetOtherSettings(kitdto.ChannelOtherSettings{DisableTaskPollingSleep: true})
	require.NoError(t, db.Create(mock).Error)
	require.NoError(t, mock.AddAbilities(nil))

	router := gin.New()
	chain := []gin.HandlerFunc{middleware.TokenAuth(), middleware.RouteTaskPluginEndpoint(), middleware.PrepareTaskPluginEndpoint(), middleware.Distribute()}
	endpoint := func(c *gin.Context) { RelayTaskPluginEndpoint(c, RelayTask) }
	router.POST("/v1/videos", append(chain, endpoint)...)
	router.POST("/v1/responses", append(chain, endpoint)...)
	router.POST("/detach-mock/submit", middleware.TokenAuth(), func(c *gin.Context) {
		generation := pluginruntime.DefaultRegistry.Generation()
		if binding, found := generation.LookupDeclaredRoute(http.MethodPost, "/detach-mock/submit"); assert.True(t, found) {
			c.Set(pluginruntime.ContextKeyPinnedRoute, pluginruntime.PinnedRoute{Generation: generation, Plugin: binding.Plugin, Route: binding.Route})
		}
	}, middleware.PrepareTaskPluginRoute(), middleware.Distribute(), RelayTask)
	router.GET("/v1/videos/:task_id", middleware.TokenAuth(), middleware.Distribute(), RelayTaskFetch)
	router.GET("/v1/video/generations/:task_id", middleware.TokenAuth(), middleware.Distribute(), RelayTaskFetch)
	router.GET("/v1/responses/:response_id", middleware.TokenAuth(), RetrieveTaskPluginResponse)
	gateway.server = httptest.NewServer(router)
	t.Cleanup(func() {
		// A failed test leaves submissions behind: cut them, so that none
		// outlives the test's database.
		close(gateway.upstream.stopped)
		gateway.upstream.Close()
		gateway.server.Close()
		service.ShutdownTaskSubmissions(context.Background())
	})
	return gateway
}

type detachAnswer struct {
	status int
	body   string
	err    error
}

// send posts a client request in the background; the answer arrives on the
// returned channel.
func (g *detachGateway) send(ctx context.Context, path, contentType string, body []byte) <-chan detachAnswer {
	answers := make(chan detachAnswer, 1)
	go func() {
		request, err := http.NewRequestWithContext(ctx, http.MethodPost, g.server.URL+path, bytes.NewReader(body))
		if err != nil {
			answers <- detachAnswer{err: err}
			return
		}
		request.Header.Set("Content-Type", contentType)
		request.Header.Set("Authorization", "Bearer sk-"+g.token.Key)
		response, err := http.DefaultClient.Do(request)
		if err != nil {
			answers <- detachAnswer{err: err}
			return
		}
		defer response.Body.Close()
		text, err := io.ReadAll(response.Body)
		answers <- detachAnswer{status: response.StatusCode, body: string(text), err: err}
	}()
	return answers
}

func (g *detachGateway) sendVideo(ctx context.Context) <-chan detachAnswer {
	return g.send(ctx, "/v1/videos", "application/json", []byte(`{"model":"`+detachVideoModel+`","prompt":"a red kite","seconds":5}`))
}

func (g *detachGateway) sendMock(ctx context.Context) <-chan detachAnswer {
	return g.send(ctx, "/v1/videos", "application/json", []byte(`{"model":"`+detachMockModel+`","prompt":"a red kite"}`))
}

func (g *detachGateway) get(t *testing.T, path string) string {
	t.Helper()
	request, err := http.NewRequestWithContext(t.Context(), http.MethodGet, g.server.URL+path, nil)
	require.NoError(t, err)
	request.Header.Set("Authorization", "Bearer sk-"+g.token.Key)
	response, err := http.DefaultClient.Do(request)
	require.NoError(t, err)
	defer response.Body.Close()
	body, err := io.ReadAll(response.Body)
	require.NoError(t, err)
	return string(body)
}

func awaitDetachAnswer(t *testing.T, answers <-chan detachAnswer) detachAnswer {
	t.Helper()
	select {
	case answer := <-answers:
		require.NoError(t, answer.err)
		return answer
	case <-time.After(10 * time.Second):
		require.FailNow(t, "the client is still waiting for the upstream")
		return detachAnswer{}
	}
}

// detach submits a video, waits until the client was answered while the
// upstream still works, and returns the held request and the task's row.
func (g *detachGateway) detach(t *testing.T) (*detachRequest, model.Task) {
	t.Helper()
	answers := g.sendVideo(t.Context())
	request := g.upstream.next(t)
	answer := awaitDetachAnswer(t, answers)
	require.Equal(t, http.StatusOK, answer.status, answer.body)
	task := g.task(t)
	assert.Equal(t, task.TaskID, gjson.Get(answer.body, "id").Str, answer.body)
	assert.Equal(t, "video", gjson.Get(answer.body, "object").Str)
	assert.Contains(t, []string{"queued", "in_progress"}, gjson.Get(answer.body, "status").Str, "the client reads a task under way")
	return request, task
}

func (g *detachGateway) tasks(t *testing.T) []model.Task {
	t.Helper()
	var tasks []model.Task
	require.NoError(t, g.db.Where("user_id = ?", g.user.Id).Order("id").Find(&tasks).Error)
	return tasks
}

func (g *detachGateway) task(t *testing.T) model.Task {
	t.Helper()
	tasks := g.tasks(t)
	require.Len(t, tasks, 1)
	return tasks[0]
}

// row is every stored column of the customer's only task as text.
func (g *detachGateway) row(t *testing.T) string {
	t.Helper()
	columns := map[string]any{}
	require.NoError(t, g.db.Model(&model.Task{}).Where("user_id = ?", g.user.Id).Take(&columns).Error)
	encoded, err := common.Marshal(columns)
	require.NoError(t, err)
	task := g.task(t)
	private, err := common.Marshal(task.PrivateData)
	require.NoError(t, err)
	return string(encoded) + string(private) + string(task.Data)
}

func (g *detachGateway) awaitStatus(t *testing.T, status model.TaskStatus) model.Task {
	t.Helper()
	require.EventuallyWithT(t, func(collect *assert.CollectT) {
		tasks := g.tasks(t)
		if assert.Len(collect, tasks, 1) {
			assert.Equal(collect, status, tasks[0].Status)
		}
	}, 5*time.Second, 10*time.Millisecond)
	return g.task(t)
}

func (g *detachGateway) balance(t *testing.T) detachBalance {
	t.Helper()
	var user model.User
	var token model.Token
	require.NoError(t, g.db.First(&user, g.user.Id).Error)
	require.NoError(t, g.db.First(&token, g.token.Id).Error)
	balance := detachBalance{Wallet: user.Quota, Token: token.RemainQuota, TokenUsed: token.UsedQuota, Used: user.UsedQuota, Requests: user.RequestCount}
	if g.subscription != nil {
		var subscription model.UserSubscription
		require.NoError(t, g.db.First(&subscription, g.subscription.Id).Error)
		balance.Subscription = int(subscription.AmountUsed)
	}
	var logs []model.Log
	require.NoError(t, g.db.Where("user_id = ? AND type IN ?", g.user.Id, []int{model.LogTypeConsume, model.LogTypeRefund}).Order("id").Find(&logs).Error)
	for _, entry := range logs {
		balance.Logs = append(balance.Logs, [2]int{entry.Type, entry.Quota})
	}
	return balance
}

// charged is the balance of a customer who paid for one submission of
// seconds, 0 for a refunded one.
func (g *detachGateway) charged(seconds float64, logs ...[2]int) detachBalance {
	quota := detachQuota(seconds)
	balance := detachBalance{Wallet: g.initial - quota, Token: g.initial - quota, TokenUsed: quota, Used: quota, Requests: 1, Logs: logs}
	if g.subscription != nil {
		balance.Wallet, balance.Subscription = g.initial, quota
	}
	return balance
}

func (g *detachGateway) awaitBalance(t *testing.T, want detachBalance) {
	t.Helper()
	require.EventuallyWithT(t, func(collect *assert.CollectT) {
		assert.Equal(collect, want, g.balance(t))
	}, 3*time.Second, 10*time.Millisecond)
}

func detachQuota(seconds float64) int {
	return common.QuotaRound(seconds * detachRate * common.QuotaPerUnit)
}

// setDeadline moves the time after which nobody can be working on the row.
func (g *detachGateway) setDeadline(t *testing.T, id int64, deadline time.Time) {
	t.Helper()
	var task model.Task
	require.NoError(t, g.db.First(&task, id).Error)
	encoded, err := common.Marshal(task.PrivateData)
	require.NoError(t, err)
	var private map[string]any
	require.NoError(t, common.Unmarshal(encoded, &private))
	private["submit_deadline"] = deadline.Unix()
	encoded, err = common.Marshal(private)
	require.NoError(t, err)
	require.NoError(t, g.db.Model(&model.Task{}).Where("id = ?", id).Update("private_data", string(encoded)).Error)
}

func detachVideo(seconds any) detachReply {
	video := map[string]any{"url": detachLink}
	if seconds != nil {
		video["duration_seconds"] = seconds
	}
	body, _ := common.Marshal(map[string]any{"id": "job-1", "status": "completed", "request_id": "req-1", "videos": []any{video}, "usage": map[string]any{}})
	return detachReply{status: http.StatusOK, body: string(body)}
}

var detachFundings = []string{"wallet", "subscription"}

// Inside the window a submission ends as it always did: the refusal's own
// text, the retry after a 503, the finished video, the refund.
func TestTaskSubmitDetachKeepsAnswersInsideTheWindow(t *testing.T) {
	db := setupDetachDatabase(t)
	for _, funding := range detachFundings {
		for _, tc := range []struct {
			name       string
			replies    []detachReply
			status     int
			answer     string // a member of the answer, and its value
			value      string
			seconds    float64
			taskStatus model.TaskStatus
		}{
			{"refused", []detachReply{{status: 400, body: `{"error":{"message":"prompt is not allowed"}}`}}, 400, "message", "prompt is not allowed", 0, ""},
			{"refused by both channels", []detachReply{{status: 503, body: `{"error":{"message":"busy"}}`}, {status: 503, body: `{"error":{"message":"busy"}}`}}, 503, "", "", 0, ""},
			{"no finished video", []detachReply{{status: 200, body: `{"id":"job-1","status":"completed","videos":[]}`}}, 200, "status", "failed", 0, model.TaskStatusFailure},
			{"finished", []detachReply{detachVideo(3)}, 200, "status", "completed", 3, model.TaskStatusSuccess},
			{"finished by the second channel after a 503", []detachReply{{status: 503, body: `{"error":{"message":"busy"}}`}, detachVideo(8)}, 200, "status", "completed", 8, model.TaskStatusSuccess},
		} {
			t.Run(funding+"/"+tc.name, func(t *testing.T) {
				if funding == "subscription" && tc.taskStatus == "" && common.UsingMainDatabase(common.DatabaseTypeSQLite) {
					// See TestStructuredTaskRetryDatabase.
					t.Skip("subscription refund requires multi-connection DB (verified on MySQL and PostgreSQL)")
				}
				gateway := newDetachGateway(t, db, funding, detachWindow, false)
				answers := gateway.sendVideo(t.Context())
				var keys []string
				for _, reply := range tc.replies {
					request := gateway.upstream.next(t)
					keys = append(keys, request.key)
					assert.JSONEq(t, `{"model":"`+detachUpstreamModel+`","prompt":"a red kite","duration":5}`, request.read())
					request.reply <- reply
				}
				answer := awaitDetachAnswer(t, answers)
				assert.Equal(t, tc.status, answer.status, answer.body)
				if tc.answer != "" {
					assert.Contains(t, gjson.Get(answer.body, tc.answer).Str, tc.value, answer.body)
				}
				assert.EqualValues(t, len(tc.replies), gateway.upstream.generations.Load())
				if len(keys) == 2 {
					assert.NotEqual(t, keys[0], keys[1], "the retry goes to the other channel")
				}
				if tc.taskStatus == "" {
					gateway.awaitBalance(t, detachBalance{Wallet: gateway.initial, Token: gateway.initial})
					assert.Empty(t, gateway.tasks(t), "a refused submission stores no task")
					return
				}
				gateway.awaitBalance(t, gateway.charged(tc.seconds, [2]int{model.LogTypeConsume, detachQuota(tc.seconds)}))
				task := gateway.task(t)
				assert.Equal(t, tc.taskStatus, task.Status)
				assert.NotContains(t, gateway.row(t), "submit_deadline")
			})
		}
	}
}

// The client of a refused submission reads one sentence. Everything else an
// answer decides and records is as it was: the status, the code, the retry on
// the second channel, the text of a 429 and the whole answer in the
// administrator's part of the log rows.
func TestTaskSubmitDetachAnswersARefusalWithASentence(t *testing.T) {
	db := setupDetachDatabase(t)
	constant.ErrorLogEnabled = true
	refusal := func(status int) (detachReply, string) {
		body := fmt.Sprintf(`{"error":{"type":"api_error","message":"No route completed request %d."},"route":"internal-7"}`, status)
		return detachReply{status: status, body: body}, body
	}
	logged := func(t *testing.T, gateway *detachGateway) []string {
		t.Helper()
		var texts []string
		require.NoError(t, db.Model(&model.Log{}).Where("user_id = ? AND type = ?", gateway.user.Id, model.LogTypeError).Order("id").Pluck("other", &texts).Error)
		for i, other := range texts {
			texts[i] = gjson.Get(other, "admin_info.reject_reason").Str
		}
		return texts
	}
	for _, tc := range []struct {
		status, attempts int
		message          string
	}{
		{http.StatusBadRequest, 1, "No route completed request 400."},
		{http.StatusPaymentRequired, 2, "No route completed request 402."},
		{http.StatusTooManyRequests, 2, ""},
		{http.StatusServiceUnavailable, 2, "No route completed request 503."},
	} {
		t.Run(strconv.Itoa(tc.status), func(t *testing.T) {
			gateway := newDetachGateway(t, db, "wallet", detachWindow, false)
			reply, body := refusal(tc.status)
			answers := gateway.sendVideo(t.Context())
			for range tc.attempts {
				gateway.upstream.next(t).reply <- reply
			}
			answer := awaitDetachAnswer(t, answers)
			assert.Equal(t, tc.status, answer.status, answer.body)
			want := tc.message
			if tc.status == http.StatusTooManyRequests {
				want = i18n.Translate("en", i18n.MsgRelayGroupUpstreamSaturated)
			}
			assert.JSONEq(t, fmt.Sprintf(`{"code":"fail_to_fetch_task","message":%q,"data":null}`, want), answer.body)
			assert.EqualValues(t, tc.attempts, gateway.upstream.generations.Load())
			rows := logged(t, gateway)
			require.Len(t, rows, tc.attempts)
			for _, row := range rows {
				assert.Contains(t, row, body)
			}
			gateway.awaitBalance(t, detachBalance{Wallet: gateway.initial, Token: gateway.initial})
		})
	}
	t.Run("accepted by the second channel", func(t *testing.T) {
		gateway := newDetachGateway(t, db, "wallet", detachWindow, false)
		reply, body := refusal(http.StatusServiceUnavailable)
		answers := gateway.sendVideo(t.Context())
		first := gateway.upstream.next(t)
		first.reply <- reply
		second := gateway.upstream.next(t)
		second.reply <- detachVideo(5)
		answer := awaitDetachAnswer(t, answers)
		assert.Equal(t, http.StatusOK, answer.status, answer.body)
		assert.Equal(t, "completed", gjson.Get(answer.body, "status").Str, answer.body)
		assert.NotEqual(t, first.key, second.key)
		rows := logged(t, gateway)
		require.Len(t, rows, 1)
		assert.Contains(t, rows[0], body)
		gateway.awaitBalance(t, gateway.charged(5, [2]int{model.LogTypeConsume, detachQuota(5)}))
	})
}

// A submission that ends without a stored task costs nothing, and nobody goes
// on working for it.
func TestTaskSubmitDetachWithoutATaskCostsNothing(t *testing.T) {
	db := setupDetachDatabase(t)
	t.Run("a panic inside the window", func(t *testing.T) {
		panicOnReplies(t)
		gateway := newDetachGateway(t, db, "wallet", detachWindow, false)
		answers := gateway.sendVideo(t.Context())
		gateway.upstream.next(t).reply <- detachVideo(5)
		require.Error(t, (<-answers).err, "the panic reaches the handler, as before")
		gateway.awaitBalance(t, detachBalance{Wallet: gateway.initial, Token: gateway.initial})
		assert.Empty(t, gateway.tasks(t))
	})
	t.Run("a task that cannot be stored", func(t *testing.T) {
		require.NoError(t, db.Callback().Create().Before("gorm:create").Register("detach_task_failure", func(tx *gorm.DB) {
			if strings.HasSuffix(tx.Statement.Table, "tasks") {
				_ = tx.AddError(errors.New("disk is full"))
			}
		}))
		t.Cleanup(func() { require.NoError(t, db.Callback().Create().Remove("detach_task_failure")) })
		gateway := newDetachGateway(t, db, "wallet", detachAtOnce, false)
		answers := gateway.sendVideo(t.Context())
		request := gateway.upstream.next(t)
		answer := awaitDetachAnswer(t, answers)
		assert.Equal(t, http.StatusInternalServerError, answer.status, answer.body)
		select {
		case <-request.left:
		case <-time.After(2 * time.Second):
			assert.Fail(t, "the upstream still works for nobody")
		}
		gateway.awaitBalance(t, detachBalance{Wallet: gateway.initial, Token: gateway.initial})
		assert.Empty(t, gateway.tasks(t))
	})
}

// After the window the client reads the task while the upstream works on; the
// row holds what a polled task's row holds, and the answer finishes it.
func TestTaskSubmitDetachFinishesTheTaskAfterTheClientWasAnswered(t *testing.T) {
	db := setupDetachDatabase(t)
	reserved := [2]int{model.LogTypeConsume, detachQuota(detachReserved)}
	for _, funding := range detachFundings {
		for _, tc := range []struct {
			name    string
			seconds any
			billed  float64
			logs    [][2]int
		}{
			{"shorter than reserved", 3, 3, [][2]int{reserved, {model.LogTypeRefund, detachQuota(2)}}},
			{"as reserved", 5, 5, [][2]int{reserved}},
			{"longer than reserved", 8, 8, [][2]int{reserved, {model.LogTypeConsume, detachQuota(3)}}},
			{"without a length", nil, 5, [][2]int{reserved}},
		} {
			t.Run(funding+"/"+tc.name, func(t *testing.T) {
				gateway := newDetachGateway(t, db, funding, detachAtOnce, false)
				started := time.Now().Unix()
				request, task := gateway.detach(t)

				assert.Contains(t, []model.TaskStatus{model.TaskStatusNotStart, model.TaskStatusSubmitted, model.TaskStatusQueued, model.TaskStatusInProgress}, task.Status)
				assert.Equal(t, gateway.user.Id, task.UserId)
				assert.Equal(t, "default", task.Group)
				assert.Equal(t, gateway.channels[0].Id, task.ChannelId)
				assert.Equal(t, constant.TaskPlatform("openai-sync-video"), task.Platform)
				assert.Equal(t, "text_to_video", task.Action)
				assert.Equal(t, detachQuota(detachReserved), task.Quota)
				assert.Equal(t, detachVideoModel, task.Properties.OriginModelName)
				private := task.PrivateData
				assert.Equal(t, gateway.token.Id, private.TokenId)
				assert.Equal(t, funding, private.BillingSource)
				require.NotNil(t, private.Execution)
				require.NotNil(t, private.Execution.TaskPlugin)
				assert.Equal(t, "openai-sync-video", private.Execution.TaskPlugin.Key)
				require.NotNil(t, private.BillingContext)
				require.NotNil(t, private.BillingContext.TieredSnapshot)
				assert.Greater(t, gjson.Get(mustMarshalString(t, private), "submit_deadline").Int(), started, "the row says until when somebody may be working on it")
				gateway.awaitBalance(t, gateway.charged(detachReserved, reserved))
				polled := gateway.get(t, "/v1/videos/"+task.TaskID)
				assert.Contains(t, []string{"queued", "in_progress"}, gjson.Get(polled, "status").Str, polled)

				request.reply <- detachVideo(tc.seconds)
				gateway.awaitStatus(t, model.TaskStatusSuccess)
				service.ShutdownTaskSubmissions(t.Context())
				gateway.awaitBalance(t, gateway.charged(tc.billed, tc.logs...))
				finished := gateway.task(t)
				assert.Equal(t, "100%", finished.Progress)
				assert.Positive(t, finished.FinishTime)
				assert.Equal(t, detachQuota(tc.billed), finished.Quota)
				assert.Equal(t, "job-1", finished.PrivateData.UpstreamTaskID)
				assert.JSONEq(t, `{"video_url":"`+detachLink+`"}`, string(finished.PrivateData.PluginState))
				assert.Contains(t, finished.PrivateData.ResultURL, finished.TaskID)
				assert.Equal(t, tc.billed, gjson.GetBytes(finished.Data, "seconds").Float())
				assert.NotContains(t, gateway.row(t), "submit_deadline")
				polled = gateway.get(t, "/v1/videos/"+task.TaskID)
				assert.Equal(t, "completed", gjson.Get(polled, "status").Str, polled)
				assert.EqualValues(t, 1, gateway.upstream.generations.Load())
			})
		}
	}
}

func mustMarshalString(t *testing.T, value any) string {
	t.Helper()
	encoded, err := common.Marshal(value)
	require.NoError(t, err)
	return string(encoded)
}

// Any failure after the client was answered fails the task with a full
// refund, is not sent to another channel, and tells the client nothing about
// the upstream.
func TestTaskSubmitDetachFailsAndRefundsTheTask(t *testing.T) {
	db := setupDetachDatabase(t)
	secrets := `job-1 of ` + detachUpstreamModel + ` failed for req-1 with sk-channel-secret-0 at https://objects.upstream.example/in.png`
	reserved := [2]int{model.LogTypeConsume, detachQuota(detachReserved)}
	for _, funding := range detachFundings {
		for _, tc := range []struct {
			name   string
			mock   bool
			unit   time.Duration
			reply  *detachReply
			reason string
		}{
			{"refused with 400", false, detachAtOnce, &detachReply{status: 400, body: `{"error":{"message":"` + secrets + `"}}`}, "Upstream request failed"},
			{"refused with 503", false, detachAtOnce, &detachReply{status: 503, body: `{"error":{"message":"` + secrets + `"}}`}, "Upstream request failed"},
			{"connection cut", false, detachAtOnce, &detachReply{cut: true}, "Upstream request failed"},
			{"a body that breaks off", false, detachAtOnce, &detachReply{status: 200, body: `{"id":"job-1","videos":[`, cut: true}, "Upstream request failed"},
			{"unreadable body", false, detachAtOnce, &detachReply{status: 200, body: `{"id":"job-1","videos":[`}, "the upstream returned no finished video"},
			{"the upstream's own failure", false, detachAtOnce, &detachReply{status: 200, body: `{"id":"job-1","request_id":"req-1","status":"failed","error":{"message":"` + secrets + `"}}`}, ""},
			{"hook error", true, detachAtOnce, &detachReply{status: 200, body: `{"throws":true}`}, "Upstream request failed"},
			{"panic", false, detachAtOnce, &detachReply{status: 200, body: `{}`}, "Upstream request failed"},
			{"time limit", false, detachShortLimit, nil, "Task timed out"},
		} {
			t.Run(funding+"/"+tc.name, func(t *testing.T) {
				gateway := newDetachGateway(t, db, funding, tc.unit, false)
				answers := gateway.sendVideo
				if tc.mock {
					registerDetachMock(t)
					answers = gateway.sendMock
				}
				if tc.name == "panic" {
					panicOnReplies(t)
				}
				pending := answers(t.Context())
				request := gateway.upstream.next(t)
				answer := awaitDetachAnswer(t, pending)
				require.Equal(t, http.StatusOK, answer.status, answer.body)
				if tc.reply != nil {
					request.reply <- *tc.reply
				}
				gateway.awaitStatus(t, model.TaskStatusFailure)
				service.ShutdownTaskSubmissions(t.Context())
				want := gateway.charged(0, reserved, [2]int{model.LogTypeRefund, detachQuota(detachReserved)})
				gateway.awaitBalance(t, want)
				failed := gateway.task(t)
				assert.Equal(t, "100%", failed.Progress)
				assert.Positive(t, failed.FinishTime)
				assert.Zero(t, failed.Quota)
				if tc.reason != "" {
					assert.Equal(t, tc.reason, failed.FailReason)
				}
				assert.NotEmpty(t, failed.FailReason)
				polled := gateway.get(t, "/v1/videos/"+failed.TaskID)
				for _, secret := range []string{"upstream.example", "127.0.0.1", "https://", "job-1", "req-1", "sk-channel", detachUpstreamModel} {
					assert.NotContains(t, failed.FailReason, secret)
					assert.NotContains(t, polled, secret)
				}
				assert.Contains(t, polled, "failed")
				assert.EqualValues(t, 1, gateway.upstream.generations.Load(), "a submission is never sent again once its client was answered")
			})
		}
	}
}

// A client that leaves ends its wait, not the generation the upstream bills.
func TestTaskSubmitDetachSurvivesTheClient(t *testing.T) {
	db := setupDetachDatabase(t)
	reserved := [2]int{model.LogTypeConsume, detachQuota(detachReserved)}
	for _, funding := range detachFundings {
		for _, tc := range []struct {
			name   string
			reply  detachReply
			status model.TaskStatus
			billed float64
			logs   [][2]int
		}{
			{"then the upstream refuses", detachReply{status: 503, body: `{}`}, model.TaskStatusFailure, 0, [][2]int{reserved, {model.LogTypeRefund, detachQuota(detachReserved)}}},
			{"then the video arrives", detachVideo(3), model.TaskStatusSuccess, 3, [][2]int{reserved, {model.LogTypeRefund, detachQuota(2)}}},
		} {
			t.Run(funding+"/leaves inside the window, "+tc.name, func(t *testing.T) {
				gateway := newDetachGateway(t, db, funding, detachWindow, false)
				ctx, leave := context.WithCancel(t.Context())
				answers := gateway.sendVideo(ctx)
				request := gateway.upstream.next(t)
				leave()
				require.Error(t, (<-answers).err)
				gateway.awaitBalance(t, gateway.charged(detachReserved, reserved))
				require.Len(t, gateway.tasks(t), 1, "the row is stored although nobody waits for the answer")
				select {
				case <-request.left:
					require.FailNow(t, "the upstream request was cancelled with the client")
				default:
				}
				request.reply <- tc.reply
				gateway.awaitStatus(t, tc.status)
				gateway.awaitBalance(t, gateway.charged(tc.billed, tc.logs...))
				assert.EqualValues(t, 1, gateway.upstream.generations.Load())
			})
		}
	}
}

// The poller leaves a running submission alone and ends one nobody can be
// working on any more, once.
func TestTaskSubmitDetachAndThePoller(t *testing.T) {
	db := setupDetachDatabase(t)
	reserved := [2]int{model.LogTypeConsume, detachQuota(detachReserved)}
	refunded := [2]int{model.LogTypeRefund, detachQuota(detachReserved)}
	for _, funding := range detachFundings {
		t.Run(funding+"/a running submission", func(t *testing.T) {
			gateway := newDetachGateway(t, db, funding, detachAtOnce, false)
			request, task := gateway.detach(t)
			gateway.awaitBalance(t, gateway.charged(detachReserved, reserved))
			// Not even a task timeout shorter than the submission ends it.
			previousTimeout := constant.TaskTimeoutMinutes
			constant.TaskTimeoutMinutes = 1
			defer func() { constant.TaskTimeoutMinutes = previousTimeout }()
			require.NoError(t, db.Model(&model.Task{}).Where("id = ?", task.ID).Update("submit_time", time.Now().Unix()-600).Error)
			before := gateway.row(t)
			for range 25 {
				service.RunTaskPollingOnce(t.Context(), nil)
			}
			waiting := task
			require.NoError(t, pollTaskPluginImageTask(t.Context(), &waiting))
			assert.Equal(t, task.Status, waiting.Status)
			assert.Equal(t, before, gateway.row(t))
			assert.Zero(t, gateway.upstream.queries.Load())
			gateway.awaitBalance(t, gateway.charged(detachReserved, reserved))
			request.reply <- detachVideo(5)
			gateway.awaitStatus(t, model.TaskStatusSuccess)
			require.NoError(t, pollTaskPluginImageTask(t.Context(), &waiting))
			assert.Equal(t, model.TaskStatus(model.TaskStatusSuccess), waiting.Status, "a client waiting for an image reads the finished row")
		})

		t.Run(funding+"/a row whose process died", func(t *testing.T) {
			gateway := newDetachGateway(t, db, funding, detachAtOnce, false)
			request, task := gateway.detach(t)
			request.reply <- detachVideo(5)
			gateway.awaitStatus(t, model.TaskStatusSuccess)
			// The row as the process left it, with no goroutine behind it.
			require.NoError(t, db.Select("*").Save(&task).Error)
			gateway.setDeadline(t, task.ID, time.Now().Add(time.Minute))
			before := gateway.row(t)
			service.RunTaskPollingOnce(t.Context(), nil)
			assert.Equal(t, before, gateway.row(t), "somebody may still be working on it")
			gateway.awaitBalance(t, gateway.charged(detachReserved, reserved))
			gateway.setDeadline(t, task.ID, time.Now().Add(-time.Second))
			for range 3 {
				service.RunTaskPollingOnce(t.Context(), nil)
			}
			failed := gateway.task(t)
			assert.Equal(t, model.TaskStatus(model.TaskStatusFailure), failed.Status)
			assert.Equal(t, "Task timed out", failed.FailReason)
			gateway.awaitBalance(t, gateway.charged(0, reserved, refunded))
			assert.Zero(t, gateway.upstream.queries.Load())
		})

		t.Run(funding+"/the pass ends the row before the answer", func(t *testing.T) {
			gateway := newDetachGateway(t, db, funding, detachAtOnce, false)
			request, task := gateway.detach(t)
			gateway.awaitBalance(t, gateway.charged(detachReserved, reserved))
			gateway.setDeadline(t, task.ID, time.Now().Add(-time.Second))
			service.RunTaskPollingOnce(t.Context(), nil)
			require.Equal(t, model.TaskStatus(model.TaskStatusFailure), gateway.task(t).Status)
			before := gateway.row(t)
			request.reply <- detachVideo(8)
			service.ShutdownTaskSubmissions(t.Context())
			assert.Equal(t, before, gateway.row(t), "a late answer changes nothing")
			gateway.awaitBalance(t, gateway.charged(0, reserved, refunded))
		})

		t.Run(funding+"/the answer ends the row before the pass", func(t *testing.T) {
			gateway := newDetachGateway(t, db, funding, detachAtOnce, false)
			request, task := gateway.detach(t)
			stale := task
			request.reply <- detachVideo(8)
			gateway.awaitStatus(t, model.TaskStatusSuccess)
			settled := gateway.charged(8, reserved, [2]int{model.LogTypeConsume, detachQuota(3)})
			gateway.awaitBalance(t, settled)
			service.RunTaskPollingOnce(t.Context(), nil)
			// A pass that read the row before the answer loses the same way.
			stale.Status = model.TaskStatusFailure
			won, err := stale.UpdateWithStatus(task.Status)
			require.NoError(t, err)
			assert.False(t, won)
			assert.Equal(t, model.TaskStatus(model.TaskStatusSuccess), gateway.task(t).Status)
			gateway.awaitBalance(t, settled)
		})

		t.Run(funding+"/both at once", func(t *testing.T) {
			for range 5 {
				gateway := newDetachGateway(t, db, funding, detachAtOnce, false)
				request, task := gateway.detach(t)
				gateway.awaitBalance(t, gateway.charged(detachReserved, reserved))
				gateway.setDeadline(t, task.ID, time.Now().Add(-time.Second))
				var pass sync.WaitGroup
				pass.Go(func() { service.RunTaskPollingOnce(t.Context(), nil) })
				request.reply <- detachVideo(8)
				pass.Wait()
				service.ShutdownTaskSubmissions(t.Context())
				if gateway.task(t).Status == model.TaskStatusSuccess {
					gateway.awaitBalance(t, gateway.charged(8, reserved, [2]int{model.LogTypeConsume, detachQuota(3)}))
				} else {
					gateway.awaitBalance(t, gateway.charged(0, reserved, refunded))
				}
			}
		})
	}
}

// A stopping process waits for the submissions that end in time and refunds
// the others before it exits.
func TestTaskSubmitDetachShutdown(t *testing.T) {
	db := setupDetachDatabase(t)
	reserved := [2]int{model.LogTypeConsume, detachQuota(detachReserved)}
	for _, funding := range detachFundings {
		t.Run(funding, func(t *testing.T) {
			finishing := newDetachGateway(t, db, funding, detachAtOnce, false)
			finishingRequest, _ := finishing.detach(t)
			stuck := newDetachGateway(t, db, funding, detachAtOnce, false)
			stuckRequest, _ := stuck.detach(t)

			ctx, cancel := context.WithTimeout(t.Context(), 700*time.Millisecond)
			defer cancel()
			stopped := make(chan struct{})
			go func() {
				defer close(stopped)
				service.ShutdownTaskSubmissions(ctx)
			}()
			finishingRequest.reply <- detachVideo(3)
			finishing.awaitStatus(t, model.TaskStatusSuccess)
			select {
			case <-stopped:
				require.FailNow(t, "the process stopped before the window's end with a submission running")
			default:
			}
			<-stopped
			require.Error(t, ctx.Err())
			failed := stuck.task(t)
			assert.Equal(t, model.TaskStatus(model.TaskStatusFailure), failed.Status)
			assert.Equal(t, "Generation was interrupted", failed.FailReason)
			select {
			case <-stuckRequest.left:
			case <-time.After(2 * time.Second):
				assert.Fail(t, "the upstream request outlived the shutdown")
			}
			assert.Equal(t, finishing.charged(3, reserved, [2]int{model.LogTypeRefund, detachQuota(2)}), finishing.balance(t), "settled before the shutdown returned")
			assert.Equal(t, stuck.charged(0, reserved, [2]int{model.LogTypeRefund, detachQuota(detachReserved)}), stuck.balance(t), "refunded before the shutdown returned")
		})
	}
}

// A video sent inline is served from the upstream's store: the file reaches
// neither the row nor the client's answer, whatever its size.
func TestTaskSubmitDetachNeverStoresAnInlineVideo(t *testing.T) {
	db := setupDetachDatabase(t)
	reserved := [2]int{model.LogTypeConsume, detachQuota(detachReserved)}
	large := strings.Repeat(detachInlineVideo[:40], (3<<20)/40)
	for _, tc := range []struct {
		name   string
		file   string
		lookup bool
		late   bool
	}{
		{"small, no lookup", detachInlineVideo, false, false},
		{"small, no lookup, late", detachInlineVideo, false, true},
		{"above the reply limit, no lookup", large, false, false},
		{"above the reply limit, no lookup, late", large, false, true},
		{"small", detachInlineVideo, true, false},
		{"small, late", detachInlineVideo, true, true},
		{"above the reply limit", large, true, false},
		{"above the reply limit, late", large, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			unit := detachWindow
			if tc.late {
				unit = detachAtOnce
			}
			gateway := newDetachGateway(t, db, "wallet", unit, tc.lookup)
			answers := gateway.sendVideo(t.Context())
			request := gateway.upstream.next(t)
			reply := detachReply{status: 200, header: map[string]string{"X-Upstream-Request": "req-header"}, body: `{"status":"succeeded","videos":[{"b64_video":"` + tc.file + `"}],"usage":{}}`}
			if !tc.late {
				request.reply <- reply
			}
			answer := awaitDetachAnswer(t, answers)
			require.Equal(t, http.StatusOK, answer.status, answer.body)
			if tc.late {
				request.reply <- reply
			}
			if tc.lookup {
				task := gateway.awaitStatus(t, model.TaskStatusSuccess)
				gateway.awaitBalance(t, gateway.charged(detachReserved, reserved))
				assert.JSONEq(t, `{"request_id":"req-header"}`, string(task.PrivateData.PluginState))
				assert.Equal(t, "req-header", task.PrivateData.UpstreamTaskID)
			} else {
				task := gateway.awaitStatus(t, model.TaskStatusFailure)
				want := gateway.charged(0, reserved, [2]int{model.LogTypeRefund, detachQuota(detachReserved)})
				if !tc.late {
					want = gateway.charged(0, [2]int{model.LogTypeConsume, 0})
				}
				gateway.awaitBalance(t, want)
				assert.Equal(t, "the generated video file could not be kept", task.FailReason)
			}
			for _, text := range []string{answer.body, gateway.row(t), gateway.get(t, "/v1/videos/"+gateway.task(t).TaskID)} {
				assert.NotContains(t, text, detachInlineVideo[:40])
			}
		})
	}
}

// Every entry point answers as it does for a task under way.
func TestTaskSubmitDetachOnTheOtherEntryPoints(t *testing.T) {
	db := setupDetachDatabase(t)
	tick := constant.TaskPluginProtocolTickMilliseconds
	constant.TaskPluginProtocolTickMilliseconds = 20
	t.Cleanup(func() { constant.TaskPluginProtocolTickMilliseconds = tick })
	responses := func(gateway *detachGateway, background bool) <-chan detachAnswer {
		return gateway.send(t.Context(), "/v1/responses", "application/json", fmt.Appendf(nil, `{"model":"%s","input":"a red kite","seconds":5,"background":%t}`, detachVideoModel, background))
	}

	t.Run("Responses keeps observing the row", func(t *testing.T) {
		gateway := newDetachGateway(t, db, "wallet", detachAtOnce, false)
		answers := responses(gateway, false)
		request := gateway.upstream.next(t)
		require.Eventually(t, func() bool { return len(gateway.tasks(t)) == 1 }, 2*time.Second, 10*time.Millisecond, "the row is stored while the upstream works")
		request.reply <- detachVideo(5)
		answer := awaitDetachAnswer(t, answers)
		assert.Equal(t, http.StatusOK, answer.status, answer.body)
		assert.Equal(t, "completed", gjson.Get(answer.body, "status").Str, answer.body)
	})
	t.Run("Responses in the background", func(t *testing.T) {
		gateway := newDetachGateway(t, db, "wallet", detachAtOnce, false)
		answers := responses(gateway, true)
		request := gateway.upstream.next(t)
		answer := awaitDetachAnswer(t, answers)
		assert.Contains(t, []string{"queued", "in_progress"}, gjson.Get(answer.body, "status").Str, answer.body)
		path := "/v1/responses/" + gjson.Get(answer.body, "id").Str
		retrieved := gateway.get(t, path)
		assert.Contains(t, []string{"queued", "in_progress"}, gjson.Get(retrieved, "status").Str, retrieved)
		assert.True(t, gjson.Get(retrieved, "background").Bool(), retrieved)
		request.reply <- detachVideo(5)
		finished := gateway.awaitStatus(t, model.TaskStatusSuccess)
		assert.True(t, finished.PrivateData.ResponsesBackground)
		retrieved = gateway.get(t, path)
		assert.Equal(t, "completed", gjson.Get(retrieved, "status").Str, retrieved)
	})
	t.Run("native route", func(t *testing.T) {
		registerDetachMock(t)
		gateway := newDetachGateway(t, db, "wallet", detachAtOnce, false)
		answers := gateway.send(t.Context(), "/detach-mock/submit", "application/json", []byte(`{"model":"`+detachMockModel+`"}`))
		request := gateway.upstream.next(t)
		answer := awaitDetachAnswer(t, answers)
		task := gateway.task(t)
		assert.JSONEq(t, `{"id":"`+task.TaskID+`","state":"`+string(task.Status)+`"}`, answer.body)
		request.reply <- detachReply{status: 200, body: `{}`}
		gateway.awaitStatus(t, model.TaskStatusSuccess)
	})
	t.Run("an answer that names a job to poll", func(t *testing.T) {
		registerDetachMock(t)
		gateway := newDetachGateway(t, db, "wallet", detachAtOnce, false)
		answers := gateway.sendMock(t.Context())
		request := gateway.upstream.next(t)
		awaitDetachAnswer(t, answers)
		request.reply <- detachReply{status: 200, body: `{"pending":true}`}
		require.Eventually(t, func() bool { return gateway.task(t).PrivateData.UpstreamTaskID == "job-1" }, 2*time.Second, 10*time.Millisecond)
		service.RunTaskPollingOnce(t.Context(), nil)
		finished := gateway.awaitStatus(t, model.TaskStatusSuccess)
		assert.EqualValues(t, 1, gateway.upstream.queries.Load(), "the poller takes the task over")
		assert.JSONEq(t, `{"step":1}`, string(finished.PrivateData.PluginState))
	})
	t.Run("an uploaded file", func(t *testing.T) {
		registerDetachMock(t)
		gateway := newDetachGateway(t, db, "wallet", detachAtOnce, false)
		file := bytes.Repeat([]byte("0123456789abcdef"), 1<<19)
		var form bytes.Buffer
		writer := multipart.NewWriter(&form)
		require.NoError(t, writer.WriteField("model", detachMockModel))
		part, err := writer.CreateFormFile("input_reference", "a.bin")
		require.NoError(t, err)
		_, err = part.Write(file)
		require.NoError(t, err)
		require.NoError(t, writer.Close())
		answers := gateway.send(t.Context(), "/v1/videos", writer.FormDataContentType(), form.Bytes())
		request := gateway.upstream.next(t)
		awaitDetachAnswer(t, answers)
		assert.Contains(t, request.read(), string(file), "the upload outlives the client's request")
		request.reply <- detachReply{status: 200, body: `{}`}
		gateway.awaitStatus(t, model.TaskStatusSuccess)
	})
}

// detachMeasured is the number of requests the metrics hold for the model.
func detachMeasured(t *testing.T) int64 {
	t.Helper()
	result, err := perfmetrics.QuerySummaryAll(1, nil)
	require.NoError(t, err)
	for _, summary := range result.Models {
		if summary.ModelName == detachVideoModel {
			return summary.RequestCount
		}
	}
	return 0
}

// The request plugins' report and the metrics see the final state once.
func TestTaskSubmitDetachReportsTheFinalStateOnce(t *testing.T) {
	db := setupDetachDatabase(t)
	var mu sync.Mutex
	var reported []string
	for _, tc := range []struct {
		reply  detachReply
		status model.TaskStatus
	}{
		{detachReply{cut: true}, model.TaskStatusFailure},
		{detachVideo(5), model.TaskStatusSuccess},
	} {
		t.Run(string(tc.status), func(t *testing.T) {
			gateway := newDetachGateway(t, db, "wallet", detachAtOnce, false)
			mu.Lock()
			reported = nil
			service.ReportTaskFunc = func(task *model.Task) {
				mu.Lock()
				defer mu.Unlock()
				reported = append(reported, string(task.Status))
			}
			mu.Unlock()
			measured := detachMeasured(t)
			request, task := gateway.detach(t)
			task.PrivateData.RequestPlugins = &model.TaskRequestPlugins{Instances: []string{"report"}, Format: "task"}
			require.NoError(t, db.Model(&task).Update("private_data", task.PrivateData).Error)
			mu.Lock()
			assert.Empty(t, reported, "a task under way is not reported")
			mu.Unlock()
			assert.Equal(t, measured, detachMeasured(t), "a task under way is not measured")
			request.reply <- tc.reply
			gateway.awaitStatus(t, tc.status)
			service.ShutdownTaskSubmissions(t.Context())
			service.RunTaskPollingOnce(t.Context(), nil)
			mu.Lock()
			assert.Equal(t, []string{string(tc.status)}, reported)
			mu.Unlock()
			assert.Equal(t, measured+1, detachMeasured(t))
		})
	}
}

// A size on a request for a video is its resolution: it costs, reserves and
// stores what the resolution does, and a size the model has no price for is
// answered before anything is reserved, stored or sent.
func TestTaskSubmitReadsASizeAsItsResolution(t *testing.T) {
	db := setupDetachDatabase(t)
	rates := map[string]float64{"480P": 0.02, "720P": 0.05, "1080P": 0.11}
	price := fmt.Sprintf(`u("resolution") == "480P" ? tier("480P", u("seconds") * %v) : u("resolution") == "720P" ? tier("720P", u("seconds") * %v) : tier("1080P", u("seconds") * %v)`, rates["480P"], rates["720P"], rates["1080P"])
	withTieredBillingConfig(t, map[string]string{detachVideoModel: "tiered_expr"}, map[string]string{detachVideoModel: price})
	newGateway := func(t *testing.T, funding string, unit time.Duration) *detachGateway {
		t.Helper()
		gateway := newDetachGateway(t, db, funding, unit, false)
		encoded, err := common.Marshal(map[string]any{"models": map[string]any{detachVideoModel: map[string]any{"keys": []any{"480P", "720P", "1080P"}, "duration_required": true}}})
		require.NoError(t, err)
		for i := range gateway.channels {
			gateway.channels[i].SetOtherSettings(kitdto.ChannelOtherSettings{PluginConfig: encoded})
			require.NoError(t, db.Model(&gateway.channels[i]).Update("settings", gateway.channels[i].OtherSettings).Error)
		}
		return gateway
	}
	// request is one submission as a client of the entry point writes it.
	request := func(t *testing.T, entry string, members map[string]any) (string, string, []byte) {
		t.Helper()
		prompt := "prompt"
		if entry == "responses" {
			prompt = "input"
		}
		body := map[string]any{"model": detachVideoModel, prompt: "a red kite", "seconds": 5}
		for name, value := range members {
			body[name] = value
		}
		if entry == "form" {
			var form bytes.Buffer
			writer := multipart.NewWriter(&form)
			for name, value := range body {
				require.NoError(t, writer.WriteField(name, fmt.Sprint(value)))
			}
			require.NoError(t, writer.Close())
			return "/v1/videos", writer.FormDataContentType(), form.Bytes()
		}
		encoded, err := common.Marshal(body)
		require.NoError(t, err)
		if entry == "responses" {
			return "/v1/responses", "application/json", encoded
		}
		return "/v1/videos", "application/json", encoded
	}

	// The Responses entry point has a sentence of its own for a refusal that
	// needs the channel's settings, for every member alike.
	const responsesRefusal = "Invalid task protocol request"
	for _, tc := range []struct {
		name, want, wantResponses string
		members                   map[string]any
	}{
		{"another form", "size must be one string of the form <width>x<height>, such as 1280x720", "", map[string]any{"size": "720p"}},
		{"an empty size", "size must be one string of the form <width>x<height>, such as 1280x720", "", map[string]any{"size": ""}},
		{"a size outside the list", "size 1024x1024 is not supported: this model takes 832x480, 848x480, 854x480, 1280x720, 1920x1080", responsesRefusal, map[string]any{"size": "1024x1024"}},
		{"a size without a price", "size 3840x2160 is not supported: this model takes 832x480, 848x480, 854x480, 1280x720, 1920x1080", responsesRefusal, map[string]any{"size": "3840x2160"}},
		{"a portrait size", "size 1080x1920 is not supported: this model takes landscape sizes: 832x480, 848x480, 854x480, 1280x720, 1920x1080", responsesRefusal, map[string]any{"size": "1080x1920"}},
		{"a cheaper resolution beside the size", "size 1920x1080 is 1080P, but resolution is 480P: send one of them, or the same resolution in both", "", map[string]any{"size": "1920x1080", "resolution": "480P"}},
	} {
		t.Run("refuses "+tc.name, func(t *testing.T) {
			gateway := newGateway(t, "wallet", detachWindow)
			for _, entry := range []string{"json", "form", "responses"} {
				path, contentType, body := request(t, entry, tc.members)
				answer := awaitDetachAnswer(t, gateway.send(t.Context(), path, contentType, body))
				assert.Equal(t, http.StatusBadRequest, answer.status, "%s: %s", entry, answer.body)
				message := cmp.Or(gjson.Get(answer.body, "message").Str, gjson.Get(answer.body, "error.message").Str)
				want := tc.want
				if entry == "responses" {
					want = cmp.Or(tc.wantResponses, tc.want)
				}
				assert.Equal(t, want, strings.TrimSuffix(message, " (request id: )"), "%s: %s", entry, answer.body)
			}
			assert.Zero(t, gateway.upstream.generations.Load(), "nothing was sent")
			assert.Empty(t, gateway.tasks(t), "no task was stored")
			assert.Equal(t, detachBalance{Wallet: gateway.initial, Token: gateway.initial}, gateway.balance(t), "nothing was reserved")
		})
	}

	// outcome is what a submission sent, moved and stored.
	type outcome struct {
		sent, data, model string
		reserved, balance detachBalance
		quota             int
	}
	submit := func(t *testing.T, funding, entry string, unit time.Duration, members map[string]any) outcome {
		t.Helper()
		gateway := newGateway(t, funding, unit)
		path, contentType, body := request(t, entry, members)
		answers := gateway.send(t.Context(), path, contentType, body)
		held := gateway.upstream.next(t)
		var result outcome
		if unit == detachAtOnce {
			answer := awaitDetachAnswer(t, answers)
			require.Equal(t, http.StatusOK, answer.status, answer.body)
			result.reserved = gateway.balance(t)
		}
		held.reply <- detachVideo(2.5)
		if unit != detachAtOnce {
			answer := awaitDetachAnswer(t, answers)
			require.Equal(t, http.StatusOK, answer.status, answer.body)
		}
		gateway.awaitStatus(t, model.TaskStatusSuccess)
		quota := common.QuotaRound(2.5 * rates["1080P"] * common.QuotaPerUnit)
		require.EventuallyWithT(t, func(collect *assert.CollectT) {
			assert.Equal(collect, quota, gateway.balance(t).TokenUsed, "the seconds of the video at the rate of 1080P")
		}, 3*time.Second, 10*time.Millisecond)
		task := gateway.task(t)
		result.sent, result.balance = held.read(), gateway.balance(t)
		result.quota, result.data, result.model = task.Quota, string(task.Data), task.Properties.OriginModelName
		return result
	}
	for _, tc := range []struct {
		name, funding, entry string
		unit                 time.Duration
	}{
		{"inside the window", "wallet", "json", detachWindow},
		{"after the client was answered", "wallet", "json", detachAtOnce},
		{"from a subscription", "subscription", "json", detachWindow},
		{"in a form", "wallet", "form", detachWindow},
		{"in a Responses request", "wallet", "responses", detachWindow},
	} {
		t.Run("1920x1080 "+tc.name, func(t *testing.T) {
			want := submit(t, tc.funding, tc.entry, tc.unit, map[string]any{"resolution": "1080P"})
			assert.JSONEq(t, `{"model":"`+detachUpstreamModel+`","prompt":"a red kite","resolution":"1080P","duration":5}`, want.sent)
			assert.Equal(t, "1080P", gjson.Get(want.data, "resolution").Str)
			assert.Equal(t, want, submit(t, tc.funding, tc.entry, tc.unit, map[string]any{"size": "1920x1080"}))
		})
	}
}
