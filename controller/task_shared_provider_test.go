package controller

import (
	"bytes"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	pluginruntime "github.com/QuantumNous/new-api/pkg/jsplugin"
	kitdto "github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/billing_setting"
	"github.com/QuantumNous/new-api/setting/config"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
	"gorm.io/gorm"
)

const (
	sharedSync     = "openai-sync-video"
	sharedCloud    = "vertex-ai"
	sharedVeo      = "veo-3.1-generate-preview"
	sharedProject  = "cloud-project-77"
	sharedRegion   = "us-central1"
	sharedToken    = "ya29.stand-in"
	sharedSeconds  = 8
	sharedSyncRate = detachRate
	// The second provider is dearer after the synchronous one and cheaper
	// after the cloud one.
	sharedCloudRate = 0.05
)

// sharedUpstreamNames are the words by which an answer would name the provider
// that serves the shared model.
var sharedUpstreamNames = []string{sharedCloud, sharedSync, sharedVeo, detachUpstreamModel, "upstream_model_name", sharedProject, sharedRegion, "operations", "127.0.0.1", "google"}

// cloudRequest is a request as it left the gateway: the address it was meant
// for and the credential it carried.
type cloudRequest struct{ scheme, host, path, credential, body string }

// cloudStandIn stands in for every host outside this machine: the vendor's
// token endpoint, its regional and global hosts, and any host a test leads the
// plugin to. No test here reaches a real host.
type cloudStandIn struct {
	*httptest.Server
	mu        sync.Mutex
	requests  []cloudRequest
	token     string      // the token endpoint's answer
	reply     detachReply // the answer to a submission
	operation string      // the answer to a query
}

func operationName(id string) string {
	return "projects/" + sharedProject + "/locations/" + sharedRegion + "/publishers/google/models/" + sharedVeo + "/operations/" + id
}

func newCloudStandIn(t *testing.T) *cloudStandIn {
	t.Helper()
	cloud := &cloudStandIn{
		token:     `{"access_token":"` + sharedToken + `","expires_in":3600}`,
		reply:     detachReply{status: http.StatusOK, body: `{"name":"` + operationName("op-5512") + `"}`},
		operation: `{"name":"` + operationName("op-5512") + `"}`,
	}
	cloud.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		seen := cloudRequest{scheme: r.Header.Get("X-Stand-In-Scheme"), host: r.Host, path: r.URL.Path, credential: r.Header.Get("Authorization"), body: string(body)}
		cloud.mu.Lock()
		token, reply, operation := cloud.token, cloud.reply, cloud.operation
		if seen.path != "/oauth2/v4/token" {
			cloud.requests = append(cloud.requests, seen)
		}
		cloud.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		switch {
		case seen.path == "/oauth2/v4/token":
			if !strings.Contains(token, "access_token") {
				w.WriteHeader(http.StatusBadRequest)
			}
			_, _ = io.WriteString(w, token)
		case strings.HasSuffix(seen.path, ":predictLongRunning"):
			if reply.cut {
				panic(http.ErrAbortHandler)
			}
			w.WriteHeader(reply.status)
			_, _ = io.WriteString(w, reply.body)
		default:
			_, _ = io.WriteString(w, operation)
		}
	}))
	client := service.GetHttpClient()
	transport := client.Transport
	target, err := url.Parse(cloud.URL)
	require.NoError(t, err)
	client.Transport = cloudTransport{transport, target.Host}
	t.Cleanup(func() {
		client.Transport = transport
		cloud.Close()
	})
	return cloud
}

// cloudTransport takes a request for a host outside this machine to the
// stand-in, which records the address it was meant for.
type cloudTransport struct {
	http.RoundTripper
	standIn string
}

func (c cloudTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	if request.URL.Hostname() != "127.0.0.1" {
		scheme, host := request.URL.Scheme, request.URL.Host
		request = request.Clone(request.Context())
		request.Header.Set("X-Stand-In-Scheme", scheme)
		request.Host, request.URL.Scheme, request.URL.Host = host, "http", c.standIn
	}
	return c.RoundTripper.RoundTrip(request)
}

// unreachableHosts fails a submission to the cloud as a name no resolver knows.
type unreachableHosts struct{ http.RoundTripper }

func (u unreachableHosts) RoundTrip(request *http.Request) (*http.Response, error) {
	if strings.HasSuffix(request.URL.Path, ":predictLongRunning") {
		return nil, &net.OpError{Op: "dial", Net: "tcp", Err: &net.DNSError{Err: "no such host", Name: request.URL.Host, IsNotFound: true}}
	}
	return u.RoundTripper.RoundTrip(request)
}

func (c *cloudStandIn) set(change func(*cloudStandIn)) {
	c.mu.Lock()
	defer c.mu.Unlock()
	change(c)
}

// sent returns the recorded requests whose path ends in suffix.
func (c *cloudStandIn) sent(suffix string) []cloudRequest {
	c.mu.Lock()
	defer c.mu.Unlock()
	var sent []cloudRequest
	for _, request := range c.requests {
		if strings.HasSuffix(request.path, suffix) {
			sent = append(sent, request)
		}
	}
	return sent
}

func (c *cloudStandIn) submissions() int { return len(c.sent(":predictLongRunning")) }

// cloudKey is a service account of the stand-in's project; account names it.
func cloudKey(t *testing.T, account string) string {
	t.Helper()
	key, err := common.Marshal(map[string]string{
		"type": "service_account", "project_id": sharedProject, "private_key_id": "key-1", "private_key": cloudPrivateKey(),
		"client_email": account + "@" + sharedProject + ".iam.example", "client_id": "1",
	})
	require.NoError(t, err)
	return string(key)
}

var cloudPrivateKey = sync.OnceValue(func() string {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		panic(err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		panic(err)
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}))
})

// sharedGateway is one customer's gateway in front of two providers of one
// added model, each on a channel of its own plugin.
type sharedGateway struct {
	*detachGateway
	cloud        *cloudStandIn
	syncChannel  *model.Channel
	cloudChannel *model.Channel
}

func shareAddedModel(keys ...string) {
	added := make(map[string][]string, len(keys))
	for _, key := range keys {
		added[key] = []string{detachVideoModel}
	}
	pluginruntime.DefaultRegistry.SetAddedModels(added)
}

// setupSharedDatabase prices the model for each of the two plugins and adds it
// to both.
func setupSharedDatabase(t *testing.T) *gorm.DB {
	t.Helper()
	db := setupDetachDatabase(t)
	prices, err := common.Marshal(map[string]string{
		sharedSync + "::" + detachVideoModel:  fmt.Sprintf(`tier("sync", u("seconds") * %v)`, sharedSyncRate),
		sharedCloud + "::" + detachVideoModel: fmt.Sprintf(`tier("cloud", u("seconds") * %v)`, sharedCloudRate),
	})
	require.NoError(t, err)
	require.NoError(t, config.GlobalConfig.LoadFromDB(map[string]string{billing_setting.PluginBillingExprOption: string(prices)}))
	shareAddedModel(sharedSync, sharedCloud)
	return db
}

func newSharedGateway(t *testing.T, db *gorm.DB, funding, first string, unit time.Duration) *sharedGateway {
	t.Helper()
	gateway := &sharedGateway{detachGateway: newDetachGateway(t, db, funding, unit, false), cloud: newCloudStandIn(t)}
	require.NoError(t, db.Where("channel_id = ?", gateway.channels[1].Id).Delete(&model.Ability{}).Error)
	gateway.syncChannel = &gateway.channels[0]
	priority, region, mapping := int64(5), sharedRegion, fmt.Sprintf(`{"%s":"%s"}`, detachVideoModel, sharedVeo)
	if first == sharedCloud {
		priority = 15
	}
	gateway.cloudChannel = &model.Channel{
		Name: gateway.syncChannel.Name + "-cloud", Type: constant.ChannelTypeVertexAi, Key: cloudKey(t, "svc"), BaseURL: &gateway.cloud.URL, Other: region,
		Status: common.ChannelStatusEnabled, Models: detachVideoModel, Group: "default", Priority: &priority, ModelMapping: &mapping,
	}
	gateway.cloudChannel.SetOtherSettings(kitdto.ChannelOtherSettings{DisableTaskPollingSleep: true})
	require.NoError(t, db.Create(gateway.cloudChannel).Error)
	require.NoError(t, gateway.cloudChannel.AddAbilities(nil))
	return gateway
}

// answer gives every request reply, and returns the bodies it answered.
func (u *detachUpstream) answer(reply detachReply) <-chan string {
	bodies := make(chan string, cap(u.requests))
	go func() {
		for {
			select {
			case request := <-u.requests:
				bodies <- request.read()
				request.reply <- reply
			case <-u.stopped:
				return
			}
		}
	}()
	return bodies
}

// submit posts a video request with the given further members.
func (g *sharedGateway) submit(t *testing.T, members string) detachAnswer {
	t.Helper()
	body := fmt.Sprintf(`{"model":%q,"prompt":"a red kite","seconds":%d%s}`, detachVideoModel, sharedSeconds, members)
	return awaitDetachAnswer(t, g.send(t.Context(), "/v1/videos", "application/json", []byte(body)))
}

func (g *sharedGateway) untouched() detachBalance {
	return detachBalance{Wallet: g.initial, Token: g.initial}
}

// paid is the balance after one submission charged at rate.
func (g *sharedGateway) paid(rate float64) detachBalance {
	quota := sharedQuota(rate)
	balance := detachBalance{Wallet: g.initial - quota, Token: g.initial - quota, TokenUsed: quota, Used: quota, Requests: 1, Logs: [][2]int{{model.LogTypeConsume, quota}}}
	if g.subscription != nil {
		balance.Wallet, balance.Subscription = g.initial, quota
	}
	return balance
}

func (g *sharedGateway) refunded(rate float64) detachBalance {
	quota := sharedQuota(rate)
	return detachBalance{Wallet: g.initial, Token: g.initial, Requests: 1, Logs: [][2]int{{model.LogTypeConsume, quota}, {model.LogTypeRefund, quota}}}
}

func sharedQuota(rate float64) int {
	return common.QuotaRound(sharedSeconds * rate * common.QuotaPerUnit)
}

// content downloads a finished task's video as its owner does.
func (g *sharedGateway) content(t *testing.T, taskID string) *httptest.ResponseRecorder {
	t.Helper()
	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(http.MethodGet, "/v1/videos/"+taskID+"/content", nil)
	ctx.Params = gin.Params{{Key: "task_id", Value: taskID}}
	ctx.Set("id", g.user.Id)
	VideoProxy(ctx)
	return recorder
}

// taskList is a task list of the console, asked for by an administrator.
func (g *sharedGateway) taskList(t *testing.T, handler gin.HandlerFunc, query string) string {
	t.Helper()
	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(http.MethodGet, "/api/task/self?"+query, nil)
	ctx.Set("id", g.user.Id)
	ctx.Set("role", common.RoleAdminUser)
	handler(ctx)
	require.Equal(t, http.StatusOK, recorder.Code)
	return recorder.Body.String()
}

// skipSubscriptionRefund: see TestStructuredTaskRetryDatabase.
func skipSubscriptionRefund(t *testing.T, funding string) {
	t.Helper()
	if funding == "subscription" && common.UsingMainDatabase(common.DatabaseTypeSQLite) {
		t.Skip("subscription refund requires multi-connection DB (verified on MySQL and PostgreSQL)")
	}
}

// Whatever the first provider of a shared added model answers, the second one
// is asked only when the first certainly did no billable work, and the
// customer pays the provider that answered, at its own price, or nobody.
func TestSharedAddedModelMovesOnOnlyBeforeBillableWork(t *testing.T) {
	db := setupSharedDatabase(t)
	refusal := func(status int) detachReply {
		return detachReply{status: status, body: fmt.Sprintf(`{"error":{"code":%d,"message":"no video for status %d"}}`, status, status)}
	}
	for _, funding := range detachFundings {
		for _, first := range []string{sharedSync, sharedCloud} {
			for _, tc := range []struct {
				name     string
				reply    detachReply
				closed   bool // nothing listens at the first provider's address
				movesOn  bool
				status   int
				message  string
				requests int
				keeps    string // the provider that answers with a failed task instead
			}{
				{name: "400", reply: refusal(400), status: 400, message: "no video for status 400", requests: 1},
				{name: "502", reply: refusal(502), status: 502, message: "no video for status 502", requests: 1},
				{name: "cut after the request was read", reply: detachReply{cut: true}, status: 500, requests: 1},
				{name: "unreadable answer", reply: detachReply{status: 200, body: `<html>no video</html>`}, status: 502, requests: 1, keeps: sharedSync},
				{name: "refused connection", closed: true, movesOn: true},
				{name: "401", reply: refusal(401), movesOn: true, requests: 1},
				{name: "402", reply: refusal(402), movesOn: true, requests: 1},
				{name: "403", reply: refusal(403), movesOn: true, requests: 1},
				{name: "404", reply: refusal(404), movesOn: true, requests: 1},
				{name: "429", reply: refusal(429), movesOn: true, requests: 1},
				{name: "500", reply: refusal(500), movesOn: true, requests: 1},
				{name: "503", reply: refusal(503), movesOn: true, requests: 1},
			} {
				t.Run(fmt.Sprintf("%s/%s first/%s", funding, first, tc.name), func(t *testing.T) {
					if !tc.movesOn {
						skipSubscriptionRefund(t, funding)
					}
					gateway := newSharedGateway(t, db, funding, first, detachWindow)
					channel, second, rate := gateway.syncChannel, sharedCloud, sharedCloudRate
					if first == sharedSync {
						gateway.upstream.answer(tc.reply)
					} else {
						gateway.upstream.answer(detachVideo(sharedSeconds))
						gateway.cloud.set(func(cloud *cloudStandIn) { cloud.reply = tc.reply })
						channel, second, rate = gateway.cloudChannel, sharedSync, sharedSyncRate
					}
					if tc.closed {
						closed := httptest.NewServer(http.NotFoundHandler())
						closed.Close()
						require.NoError(t, db.Model(channel).Update("base_url", closed.URL).Error)
					}

					answer := gateway.submit(t, "")

					requests := map[string]int{sharedSync: int(gateway.upstream.generations.Load()), sharedCloud: gateway.cloud.submissions()}
					want := map[string]int{first: tc.requests, second: 0}
					if tc.movesOn {
						want[second] = 1
					}
					assert.Equal(t, want, requests, "requests each provider got")
					if first == tc.keeps {
						require.Equal(t, http.StatusOK, answer.status, answer.body)
						assert.Equal(t, "failed", gjson.Get(answer.body, "status").Str, answer.body)
						unpaid := gateway.untouched()
						unpaid.Requests, unpaid.Logs = 1, [][2]int{{model.LogTypeConsume, 0}}
						gateway.awaitBalance(t, unpaid)
						return
					}
					if !tc.movesOn {
						assert.Equal(t, tc.status, answer.status, answer.body)
						assert.Contains(t, gjson.Get(answer.body, "message").Str, tc.message, answer.body)
						assert.NotContains(t, answer.body, "127.0.0.1")
						assert.Empty(t, gateway.tasks(t))
						gateway.awaitBalance(t, gateway.untouched())
						return
					}
					require.Equal(t, http.StatusOK, answer.status, answer.body)
					task := gateway.task(t)
					assert.Equal(t, constant.TaskPlatform(second), task.Platform, "the provider that answered")
					gateway.awaitBalance(t, gateway.paid(rate))
				})
			}
		}
	}
}

// Both providers refuse: the customer reads the last answer and pays nothing.
// A balance that covers the first provider's price and not the dearer second's
// sends the second nothing.
func TestSharedAddedModelGivesEverythingBack(t *testing.T) {
	db := setupSharedDatabase(t)
	busy := detachReply{status: http.StatusServiceUnavailable, body: `{"error":{"message":"busy"}}`}
	for _, funding := range detachFundings {
		t.Run(funding+"/both refuse", func(t *testing.T) {
			skipSubscriptionRefund(t, funding)
			gateway := newSharedGateway(t, db, funding, sharedSync, detachWindow)
			gateway.upstream.answer(busy)
			gateway.cloud.set(func(cloud *cloudStandIn) { cloud.reply = busy })
			answer := gateway.submit(t, "")
			assert.Equal(t, http.StatusServiceUnavailable, answer.status, answer.body)
			assert.EqualValues(t, 1, gateway.upstream.generations.Load())
			assert.Equal(t, 1, gateway.cloud.submissions())
			assert.Empty(t, gateway.tasks(t))
			gateway.awaitBalance(t, gateway.untouched())
		})
		t.Run(funding+"/a balance below the dearer second", func(t *testing.T) {
			skipSubscriptionRefund(t, funding)
			gateway := newSharedGateway(t, db, funding, sharedSync, detachWindow)
			gateway.upstream.answer(busy)
			short := (sharedQuota(sharedSyncRate) + sharedQuota(sharedCloudRate)) / 2
			if funding == "subscription" {
				require.NoError(t, db.Model(gateway.subscription).Update("amount_total", short).Error)
			} else {
				require.NoError(t, db.Model(&gateway.user).Update("quota", short).Error)
			}
			answer := gateway.submit(t, "")
			assert.Equal(t, http.StatusForbidden, answer.status, answer.body)
			assert.EqualValues(t, 1, gateway.upstream.generations.Load())
			assert.Zero(t, gateway.cloud.submissions(), "a price the balance does not cover is never asked for")
			assert.Empty(t, gateway.tasks(t))
			want := gateway.untouched()
			if funding == "wallet" {
				want.Wallet = short
			}
			gateway.awaitBalance(t, want)
		})
	}
}

// A provider that accepted the job keeps it: a job that fails later is
// refunded once, in full, and the other provider is never asked.
func TestSharedAddedModelKeepsAnAcceptedJob(t *testing.T) {
	db := setupSharedDatabase(t)
	for _, funding := range detachFundings {
		t.Run(funding+"/the cloud job fails", func(t *testing.T) {
			gateway := newSharedGateway(t, db, funding, sharedCloud, detachWindow)
			answer := gateway.submit(t, "")
			require.Equal(t, http.StatusOK, answer.status, answer.body)
			gateway.awaitBalance(t, gateway.paid(sharedCloudRate))
			gateway.cloud.set(func(cloud *cloudStandIn) {
				cloud.operation = `{"name":"` + operationName("op-5512") + `","done":true,"error":{"code":13,"message":"could not write https://storage.googleapis.com/bucket-9/a.mp4"}}`
			})
			for range 3 {
				service.RunTaskPollingOnce(t.Context(), nil)
			}
			failed := gateway.task(t)
			assert.Equal(t, model.TaskStatus(model.TaskStatusFailure), failed.Status)
			gateway.awaitBalance(t, gateway.refunded(sharedCloudRate))
			assert.Zero(t, gateway.upstream.generations.Load())
			assert.Equal(t, 1, gateway.cloud.submissions())
			assert.NotContains(t, gateway.get(t, "/v1/videos/"+failed.TaskID), "bucket-9", "a failure reason names no upstream address")
		})
		t.Run(funding+"/refused after the window", func(t *testing.T) {
			gateway := newSharedGateway(t, db, funding, sharedSync, detachAtOnce)
			answers := gateway.send(t.Context(), "/v1/videos", "application/json", fmt.Appendf(nil, `{"model":%q,"prompt":"a red kite","seconds":%d}`, detachVideoModel, sharedSeconds))
			request := gateway.upstream.next(t)
			answer := awaitDetachAnswer(t, answers)
			require.Equal(t, http.StatusOK, answer.status, answer.body)
			assert.Equal(t, "queued", gjson.Get(answer.body, "status").Str, answer.body)
			request.reply <- detachReply{status: http.StatusServiceUnavailable, body: `{"error":{"message":"busy"}}`}
			gateway.awaitStatus(t, model.TaskStatusFailure)
			gateway.awaitBalance(t, gateway.refunded(sharedSyncRate))
			service.RunTaskPollingOnce(t.Context(), nil)
			gateway.awaitBalance(t, gateway.refunded(sharedSyncRate))
			assert.Zero(t, gateway.cloud.submissions())
			assert.EqualValues(t, 1, gateway.upstream.generations.Load())
		})
		t.Run(funding+"/the second provider outlives its window", func(t *testing.T) {
			gateway := newSharedGateway(t, db, funding, sharedCloud, detachAtOnce)
			gateway.cloud.set(func(cloud *cloudStandIn) {
				cloud.reply = detachReply{status: http.StatusTooManyRequests, body: `{"error":{"message":"quota"}}`}
			})
			answers := gateway.send(t.Context(), "/v1/videos", "application/json", fmt.Appendf(nil, `{"model":%q,"prompt":"a red kite","seconds":%d}`, detachVideoModel, sharedSeconds))
			request := gateway.upstream.next(t)
			answer := awaitDetachAnswer(t, answers)
			require.Equal(t, http.StatusOK, answer.status, answer.body)
			gateway.awaitBalance(t, gateway.paid(sharedSyncRate))
			request.reply <- detachVideo(sharedSeconds)
			assert.Equal(t, constant.TaskPlatform(sharedSync), gateway.awaitStatus(t, model.TaskStatusSuccess).Platform)
			gateway.awaitBalance(t, gateway.paid(sharedSyncRate))
			assert.Equal(t, 1, gateway.cloud.submissions())
		})
	}
}

// A model taken away from one of its plugins goes on for the tasks that plugin
// accepted: they are polled, settled and delivered, while new requests go to
// the plugin that is left.
func TestSharedAddedModelTakenFromAPluginFinishesItsTasks(t *testing.T) {
	db := setupSharedDatabase(t)
	for _, funding := range detachFundings {
		t.Run(funding, func(t *testing.T) {
			shareAddedModel(sharedSync, sharedCloud)
			gateway := newSharedGateway(t, db, funding, sharedCloud, detachWindow)
			gateway.upstream.answer(detachVideo(sharedSeconds))
			answer := gateway.submit(t, "")
			require.Equal(t, http.StatusOK, answer.status, answer.body)
			require.Equal(t, constant.TaskPlatform(sharedCloud), gateway.task(t).Platform)

			shareAddedModel(sharedSync)
			gateway.cloud.set(func(cloud *cloudStandIn) {
				cloud.operation = `{"name":"` + operationName("op-5512") + `","done":true,"response":{"videos":[{"bytesBase64Encoded":"` + detachInlineVideo + `","mimeType":"video/mp4"}]}}`
			})
			service.RunTaskPollingOnce(t.Context(), nil)
			finished := gateway.awaitStatus(t, model.TaskStatusSuccess)
			gateway.awaitBalance(t, gateway.paid(sharedCloudRate))
			download := gateway.content(t, finished.TaskID)
			assert.Equal(t, http.StatusOK, download.Code, download.Body.String())
			assert.Contains(t, download.Body.String(), "ftypisom")

			require.NoError(t, db.Where("channel_id = ?", gateway.cloudChannel.Id).Delete(&model.Ability{}).Error)
			answer = gateway.submit(t, "")
			require.Equal(t, http.StatusOK, answer.status, answer.body)
			assert.EqualValues(t, 1, gateway.upstream.generations.Load())
			assert.Equal(t, 1, gateway.cloud.submissions())
		})
	}
}

// A customer cannot tell which provider served a task: neither the plugin, nor
// the upstream's model, account or region is in the customer's task list.
// Administrators see them as before.
func TestSharedAddedModelIsNotNamedInTheCustomersTaskList(t *testing.T) {
	db := setupSharedDatabase(t)
	gateway := newSharedGateway(t, db, "wallet", sharedCloud, detachWindow)
	gateway.upstream.answer(detachVideo(sharedSeconds))
	require.Equal(t, http.StatusOK, gateway.submit(t, "").status)
	gateway.cloud.set(func(cloud *cloudStandIn) {
		cloud.reply = detachReply{status: http.StatusServiceUnavailable, body: `{"error":{"message":"busy"}}`}
	})
	require.Equal(t, http.StatusOK, gateway.submit(t, "").status)
	require.NoError(t, db.Create(&model.Task{TaskID: "task_old_song", UserId: gateway.user.Id, Platform: constant.TaskPlatformSuno, Action: "MUSIC", Status: model.TaskStatusSuccess}).Error)

	own := gateway.taskList(t, GetUserTask, "")
	require.Len(t, gjson.Get(own, "data.items").Array(), 3, own)
	for _, name := range sharedUpstreamNames {
		assert.NotContains(t, own, name)
	}
	assert.Equal(t, `["suno","task","task"]`, gjson.Get(own, "data.items.#.platform").Raw)
	assert.Equal(t, detachVideoModel, gjson.Get(own, "data.items.1.properties.origin_model_name").Str)
	for query, count := range map[string]int{"platform=": 3, "platform=suno": 1, "platform=task": 2, "platform=" + sharedCloud: 0, "platform=" + sharedSync: 0, "platform=other": 0} {
		body := gateway.taskList(t, GetUserTask, query)
		assert.Len(t, gjson.Get(body, "data.items").Array(), count, "a filter tells nothing the list does not: %s", query)
		assert.EqualValues(t, count, gjson.Get(body, "data.total").Int(), query)
	}

	all := gateway.taskList(t, GetAllTask, "")
	assert.Equal(t, `["suno","openai-sync-video","vertex-ai"]`, gjson.Get(all, "data.items.#.platform").Raw)
	assert.Contains(t, all, sharedVeo)
	assert.Len(t, gjson.Get(gateway.taskList(t, GetAllTask, "platform="+sharedCloud), "data.items").Array(), 1)
}

// The older fetch gives the row as the customer's task list does: in no state
// of the task or of its channel does it name the provider. While the cloud can
// be asked, the fetch answers with the job's present state, as before.
func TestSharedAddedModelIsNotNamedByTheOlderFetch(t *testing.T) {
	db := setupSharedDatabase(t)
	for _, provider := range []string{sharedSync, sharedCloud} {
		for _, status := range []string{"running", "finished", "failed"} {
			for _, state := range []string{"enabled", "disabled", "unreachable", "deleted"} {
				t.Run(fmt.Sprintf("%s/%s/channel %s", provider, status, state), func(t *testing.T) {
					unit := detachWindow
					if provider == sharedSync && status == "running" {
						unit = detachAtOnce
					}
					// The stand-in gives every job one name: only one may be polled.
					require.NoError(t, db.Where("1 = 1").Delete(&model.Task{}).Error)
					gateway := newSharedGateway(t, db, "wallet", provider, unit)
					channel, reply, result := gateway.syncChannel, detachVideo(sharedSeconds), `"response":{"videos":[{"bytesBase64Encoded":"`+detachInlineVideo+`","mimeType":"video/mp4"}]}`
					if provider == sharedCloud {
						channel = gateway.cloudChannel
					}
					if status == "failed" {
						reply, result = detachReply{status: http.StatusOK, body: `<html>no video</html>`}, `"error":{"code":13,"message":"no video today"}`
					}
					if status != "running" {
						gateway.upstream.answer(reply)
						gateway.cloud.set(func(cloud *cloudStandIn) {
							cloud.operation = `{"name":"` + operationName("op-5512") + `","done":true,` + result + `}`
						})
					}
					answer := gateway.submit(t, "")
					require.Equal(t, http.StatusOK, answer.status, answer.body)
					if status != "running" {
						service.RunTaskPollingOnce(t.Context(), nil)
					}
					switch state {
					case "disabled":
						require.NoError(t, db.Model(channel).Update("status", common.ChannelStatusManuallyDisabled).Error)
					case "unreachable":
						closed := httptest.NewServer(http.NotFoundHandler())
						closed.Close()
						require.NoError(t, db.Model(channel).Update("base_url", closed.URL).Error)
					case "deleted":
						require.NoError(t, db.Delete(channel).Error)
					}
					task := gateway.task(t)
					require.Equal(t, constant.TaskPlatform(provider), task.Platform)
					assert.Equal(t, status == "finished", task.Status == model.TaskStatusSuccess, task.Status)
					assert.Equal(t, status == "failed", task.Status == model.TaskStatusFailure, task.Status)

					body := gateway.get(t, "/v1/video/generations/"+task.TaskID)

					require.Equal(t, "success", gjson.Get(body, "code").Str, body)
					for _, name := range sharedUpstreamNames {
						assert.NotContains(t, body, name)
					}
					var fetched map[string]any
					require.NoError(t, common.UnmarshalJsonStr(gjson.Get(body, "data").Raw, &fetched))
					assert.Equal(t, task.TaskID, fetched["task_id"])
					if provider == sharedCloud && (state == "enabled" || state == "disabled") {
						assert.ElementsMatch(t, []string{"error", "format", "metadata", "status", "task_id", "url"}, slices.Collect(maps.Keys(fetched)))
						return
					}
					assert.Equal(t, "task", fetched["platform"])
					assert.Zero(t, fetched["channel_id"])
					assert.Nil(t, fetched["data"])
					assert.Equal(t, map[string]any{"input": "", "origin_model_name": detachVideoModel}, fetched["properties"])
					assert.Equal(t, status == "finished", fetched["result_url"] != nil, body)
					// The list leaves out a finished task's link: the console asks for
					// the artifacts instead.
					delete(fetched, "result_url")
					var listed map[string]any
					require.NoError(t, common.UnmarshalJsonStr(gjson.Get(gateway.taskList(t, GetUserTask, ""), "data.items.0").Raw, &listed))
					assert.Equal(t, listed, fetched)
				})
			}
		}
	}
}

// A plugin that refuses a request before anything was sent leaves it to the
// other candidates, inside the retry budget. When all refused, the client reads
// each plugin's own reason once and no plugin's name; a failure of the channel
// is a sentence without details, whose text the server log keeps.
func TestSharedAddedModelMovesOnFromAPluginRefusal(t *testing.T) {
	db := setupSharedDatabase(t)
	size := `,"size":"1280x720"`
	const sizeRefusal, valuesRefusal, unexplained = "field size is not supported by this upstream", "resolution and metadata.resolution have different values", "The request could not be prepared"
	t.Run("the other plugin serves it", func(t *testing.T) {
		for _, funding := range detachFundings {
			gateway := newSharedGateway(t, db, funding, sharedSync, detachWindow)
			answer := gateway.submit(t, size)
			require.Equal(t, http.StatusOK, answer.status, answer.body)
			assert.Zero(t, gateway.upstream.generations.Load())
			require.Equal(t, 1, gateway.cloud.submissions())
			assert.Equal(t, "720p", gjson.Get(gateway.cloud.sent(":predictLongRunning")[0].body, "parameters.resolution").Str)
			assert.Equal(t, constant.TaskPlatform(sharedCloud), gateway.task(t).Platform)
			gateway.awaitBalance(t, gateway.paid(sharedCloudRate))
		}
	})
	t.Run("the other plugin's best channel serves it", func(t *testing.T) {
		gateway := newSharedGateway(t, db, "wallet", sharedSync, detachWindow)
		lower := *gateway.cloudChannel
		lower.Id, lower.Name, lower.Priority = 0, "lower-cloud", common.GetPointer(int64(-5))
		require.NoError(t, db.Create(&lower).Error)
		require.NoError(t, lower.AddAbilities(nil))
		answer := gateway.submit(t, size)
		require.Equal(t, http.StatusOK, answer.status, answer.body)
		assert.Equal(t, gateway.cloudChannel.Id, gateway.task(t).ChannelId)
	})
	t.Run("a failed token exchange", func(t *testing.T) {
		gateway := newSharedGateway(t, db, "wallet", sharedCloud, detachWindow)
		gateway.upstream.answer(detachVideo(sharedSeconds))
		gateway.cloud.set(func(cloud *cloudStandIn) { cloud.token = `{"error":"invalid_grant"}` })
		require.NoError(t, db.Model(gateway.cloudChannel).Update("key", cloudKey(t, "revoked")).Error)
		answer := gateway.submit(t, "")
		require.Equal(t, http.StatusOK, answer.status, answer.body)
		assert.Zero(t, gateway.cloud.submissions())
		gateway.awaitBalance(t, gateway.paid(sharedSyncRate))
	})
	t.Run("nobody after a failed token exchange", func(t *testing.T) {
		gateway := newSharedGateway(t, db, "wallet", sharedCloud, detachWindow)
		gateway.cloud.set(func(cloud *cloudStandIn) { cloud.token = `{"error":"invalid_grant"}` })
		require.NoError(t, db.Model(gateway.cloudChannel).Update("key", cloudKey(t, "revoked-too")).Error)
		var logs bytes.Buffer
		common.LogWriterMu.Lock()
		previous := gin.DefaultErrorWriter
		gin.DefaultErrorWriter = &logs
		common.LogWriterMu.Unlock()
		answer := gateway.submit(t, size)
		common.LogWriterMu.Lock()
		gin.DefaultErrorWriter = previous
		common.LogWriterMu.Unlock()
		assert.Equal(t, http.StatusBadRequest, answer.status, answer.body)
		assert.Equal(t, "plugin_request_invalid", gjson.Get(answer.body, "code").Str, answer.body)
		assert.Equal(t, unexplained+"; "+sizeRefusal, gjson.Get(answer.body, "message").Str)
		for plugin, text := range map[string]string{sharedCloud: "access token", sharedSync: sizeRefusal} {
			loaded, _ := pluginruntime.DefaultRegistry.Generation().Get(plugin)
			assert.Contains(t, logs.String(), "plugin "+plugin+"@"+loaded.Meta.Version+" hook buildSubmitRequest failed: Error: ")
			assert.Contains(t, logs.String(), text)
		}
		gateway.awaitBalance(t, gateway.untouched())
	})
	t.Run("both refuse", func(t *testing.T) {
		for _, first := range []string{sharedSync, sharedCloud} {
			gateway := newSharedGateway(t, db, "wallet", first, detachWindow)
			answer := gateway.submit(t, size+`,"resolution":"1080p","metadata":{"resolution":"720p"}`)
			assert.Equal(t, http.StatusBadRequest, answer.status, answer.body)
			assert.Equal(t, "field metadata is not supported by this upstream; "+valuesRefusal, gjson.Get(answer.body, "message").Str)
			assert.Zero(t, gateway.upstream.generations.Load())
			assert.Zero(t, gateway.cloud.submissions())
			assert.Empty(t, gateway.tasks(t))
			gateway.awaitBalance(t, gateway.untouched())
		}
	})
	t.Run("the other provider was busy", func(t *testing.T) {
		gateway := newSharedGateway(t, db, "wallet", sharedCloud, detachWindow)
		gateway.cloud.set(func(cloud *cloudStandIn) { cloud.reply = detachReply{status: http.StatusTooManyRequests, body: `{}`} })
		answer := gateway.submit(t, size)
		assert.Equal(t, http.StatusBadRequest, answer.status, answer.body)
		assert.Equal(t, sizeRefusal, gjson.Get(answer.body, "message").Str)
		assert.Equal(t, 1, gateway.cloud.submissions())
		assert.Zero(t, gateway.upstream.generations.Load())
		gateway.awaitBalance(t, gateway.untouched())
	})
	t.Run("one refuses in its decoder", func(t *testing.T) {
		gateway := newSharedGateway(t, db, "wallet", sharedSync, detachWindow)
		answer := gateway.submit(t, `,"duration":8,"resolution":"1080p","metadata":{"resolution":"720p"}`)
		assert.Equal(t, http.StatusBadRequest, answer.status, answer.body)
		assert.Equal(t, "send duration or seconds, not both; "+valuesRefusal, gjson.Get(answer.body, "message").Str)
		assert.Zero(t, gateway.upstream.generations.Load())
		assert.Zero(t, gateway.cloud.submissions())
		gateway.awaitBalance(t, gateway.untouched())
	})
	for _, tc := range []struct {
		name  string
		setup func(*testing.T, *sharedGateway)
	}{
		{"one plugin serves the model", func(t *testing.T, _ *sharedGateway) {
			shareAddedModel(sharedSync)
			t.Cleanup(func() { shareAddedModel(sharedSync, sharedCloud) })
		}},
		{"no channel of the other plugin", func(t *testing.T, gateway *sharedGateway) {
			require.NoError(t, db.Where("channel_id = ?", gateway.cloudChannel.Id).Delete(&model.Ability{}).Error)
		}},
		{"no retry budget", func(t *testing.T, _ *sharedGateway) {
			common.RetryTimes = 0
			t.Cleanup(func() { common.RetryTimes = 1 })
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			gateway := newSharedGateway(t, db, "wallet", sharedSync, detachWindow)
			tc.setup(t, gateway)
			answer := gateway.submit(t, size)
			assert.Equal(t, http.StatusBadRequest, answer.status, answer.body)
			assert.Equal(t, "plugin_request_invalid", gjson.Get(answer.body, "code").Str, answer.body)
			assert.Equal(t, sizeRefusal, gjson.Get(answer.body, "message").Str)
			assert.Zero(t, gateway.cloud.submissions())
			gateway.awaitBalance(t, gateway.untouched())
		})
	}
}

// What a customer reads of a failed submission is one sentence: the answer's,
// on whichever route it was sent, is also the text of the row in the own usage
// log. The failure itself, with everything the provider and the plugin said, is
// on that row for administrators, and still decides about the channel.
func TestSharedAddedModelFailureReadsTheSameInTheCustomersLog(t *testing.T) {
	db := setupSharedDatabase(t)
	registerDetachMock(t)
	// The log lists name the tables they read, which the shared database prefixes.
	require.NoError(t, db.Table("channels").AutoMigrate(&model.Channel{}))
	t.Cleanup(func() { require.NoError(t, db.Migrator().DropTable("channels")) })
	logDB, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	connection, err := logDB.DB()
	require.NoError(t, err)
	connection.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = connection.Close() })
	require.NoError(t, logDB.AutoMigrate(&model.Log{}))
	model.LOG_DB = logDB
	common.SetDatabaseTypes(common.MainDatabaseType(), common.DatabaseTypeSQLite)
	constant.ErrorLogEnabled = true
	const refusal, unreadable = "the prompt was refused", "The answer to the request could not be read"
	const unpriced, noChannel = "The price of model " + detachVideoModel + " is not configured", "No available channel for model " + detachVideoModel + " under group default (retry)"
	const marker = "internal-case-8841"
	saturated := i18n.Translate("en", i18n.MsgRelayGroupUpstreamSaturated)
	refused := func(status int) detachReply {
		return detachReply{status: status, body: `{"error":{"message":"` + refusal + `","details":[{"case":"` + marker + `"}]}}`}
	}
	withPrices := func(options map[string]string) func(*testing.T, *sharedGateway) {
		return func(t *testing.T, _ *sharedGateway) {
			saved := map[string]string{}
			require.NoError(t, config.GlobalConfig.SaveToDB(func(key, value string) error {
				if _, changed := options[key]; changed {
					saved[key] = value
				}
				return nil
			}))
			t.Cleanup(func() { require.NoError(t, config.GlobalConfig.LoadFromDB(saved)) })
			require.NoError(t, config.GlobalConfig.LoadFromDB(options))
		}
	}
	lastChannelGone := func(t *testing.T, gateway *sharedGateway) {
		require.NoError(t, db.Where("channel_id = ?", gateway.cloudChannel.Id).Delete(&model.Ability{}).Error)
		go func() {
			select {
			case request := <-gateway.upstream.requests:
				assert.NoError(t, db.Where("1 = 1").Delete(&model.Ability{}).Error)
				request.reply <- refused(http.StatusServiceUnavailable)
			case <-gateway.upstream.stopped:
			}
		}()
	}
	for _, tc := range []struct {
		name        string
		sync, cloud detachReply
		setup       func(*testing.T, *sharedGateway)
		path, body  string
		retries     int
		status      int
		code        string
		sentence    string   // "" when the submission succeeds
		attempts    []string // the plugin of every failed attempt; the first one is asked first
		detail      string   // what the last one's row and the server log keep
	}{
		{name: "400", sync: refused(400), retries: 1, status: 400, code: "fail_to_fetch_task", sentence: refusal, attempts: []string{sharedSync}, detail: marker},
		{name: "400", cloud: refused(400), retries: 1, status: 400, code: "fail_to_fetch_task", sentence: refusal, attempts: []string{sharedCloud}, detail: marker},
		{name: "401", sync: refused(401), status: 401, code: "fail_to_fetch_task", sentence: refusal, attempts: []string{sharedSync}, detail: marker},
		{name: "401", cloud: refused(401), status: 401, code: "fail_to_fetch_task", sentence: refusal, attempts: []string{sharedCloud}, detail: marker},
		{name: "429", cloud: refused(429), status: 429, code: "fail_to_fetch_task", sentence: saturated, attempts: []string{sharedCloud}, detail: marker},
		{name: "503", sync: refused(503), cloud: refused(503), retries: 1, status: 503, code: "fail_to_fetch_task", sentence: refusal, attempts: []string{sharedSync, sharedCloud}, detail: marker},
		{name: "503", sync: refused(503), cloud: refused(503), retries: 1, status: 503, code: "fail_to_fetch_task", sentence: refusal, attempts: []string{sharedCloud, sharedSync}, detail: marker},
		{name: "503, then an answer", sync: refused(503), retries: 1, status: 200, attempts: []string{sharedSync}, detail: marker},
		{name: "503, then an answer", sync: detachVideo(sharedSeconds), cloud: refused(503), retries: 1, status: 200, attempts: []string{sharedCloud}, detail: marker},
		{name: "503, then no channel", setup: lastChannelGone, retries: 1, status: 500, code: "get_channel_failed", sentence: noChannel, attempts: []string{sharedSync}, detail: marker},
		{name: "a page instead of an operation", cloud: detachReply{status: 200, body: "<html>" + marker + "</html>"}, retries: 1, status: 502, code: "plugin_submit_response_failed", sentence: unreadable, attempts: []string{sharedCloud}, detail: " hook parseSubmitResponse failed: Error: missing operation name"},
		{name: "an answer cut off", sync: detachReply{status: 200, body: `{"id":"` + marker, cut: true}, retries: 1, status: 502, code: "read_response_body_failed", sentence: unreadable, attempts: []string{sharedSync}, detail: "unexpected EOF"},
		{name: "no price expression", setup: withPrices(map[string]string{billing_setting.PluginBillingExprOption: "{}", "billing_setting.billing_expr": "{}"}), status: 400, code: "model_price_error", sentence: unpriced, attempts: []string{sharedSync}, detail: "plugin " + sharedSync},
		{name: "no price", setup: withPrices(map[string]string{billing_setting.PluginBillingExprOption: "{}", "billing_setting.billing_expr": "{}", "billing_setting.billing_mode": "{}"}), status: 400, code: "model_price_error", sentence: unpriced, attempts: []string{sharedCloud}, detail: "plugin " + sharedCloud},
		{name: "through the Responses API", sync: refused(503), path: "/v1/responses", body: fmt.Sprintf(`{"model":%q,"input":"a red kite","seconds":%d}`, detachVideoModel, sharedSeconds), status: 503, code: "task_protocol_error", sentence: "Task protocol request failed", attempts: []string{sharedSync}, detail: marker},
		{name: "on a plugin's own path", sync: refused(503), path: "/detach-mock/submit", body: `{"model":"` + detachMockModel + `"}`, status: 503, code: "server_error", sentence: "Task request failed", attempts: []string{"detach-mock"}, detail: marker},
	} {
		t.Run(tc.name+"/"+tc.attempts[0], func(t *testing.T) {
			common.RetryTimes = tc.retries
			t.Cleanup(func() { common.RetryTimes = 1 })
			gateway := newSharedGateway(t, db, "wallet", tc.attempts[0], detachWindow)
			if tc.setup != nil {
				tc.setup(t, gateway)
			}
			if tc.sync.status != 0 {
				gateway.upstream.answer(tc.sync)
			}
			if tc.cloud.status != 0 {
				gateway.cloud.set(func(cloud *cloudStandIn) { cloud.reply = tc.cloud })
			}
			path, body := tc.path, tc.body
			if path == "" {
				path, body = "/v1/videos", fmt.Sprintf(`{"model":%q,"prompt":"a red kite","seconds":%d}`, detachVideoModel, sharedSeconds)
			}
			var logs bytes.Buffer
			common.LogWriterMu.Lock()
			previous := gin.DefaultErrorWriter
			gin.DefaultErrorWriter = &logs
			common.LogWriterMu.Unlock()
			answer := awaitDetachAnswer(t, gateway.send(t.Context(), path, "application/json", []byte(body)))
			common.LogWriterMu.Lock()
			gin.DefaultErrorWriter = previous
			common.LogWriterMu.Unlock()

			require.Equal(t, tc.status, answer.status, answer.body)
			failure := gjson.Parse(answer.body)
			if envelope := failure.Get("error"); envelope.IsObject() {
				failure = envelope
			}
			assert.Equal(t, tc.code, failure.Get("code").Str, answer.body)
			sentence, _, _ := strings.Cut(failure.Get("message").Str, " (request id: ")
			assert.Equal(t, tc.sentence, sentence)

			errorRows := func(handler gin.HandlerFunc, role int) []gjson.Result {
				recorder := httptest.NewRecorder()
				ctx, _ := gin.CreateTestContext(recorder)
				ctx.Request = httptest.NewRequest(http.MethodGet, "/api/log/?username="+gateway.user.Username, nil)
				ctx.Set("id", gateway.user.Id)
				ctx.Set("token_id", gateway.token.Id)
				ctx.Set("role", role)
				handler(ctx)
				listed := gjson.Get(recorder.Body.String(), "data")
				require.True(t, gjson.Get(recorder.Body.String(), "success").Bool(), recorder.Body.String())
				if items := listed.Get("items"); items.Exists() {
					listed = items
				}
				rows := listed.Get(fmt.Sprintf("#(type==%d)#", model.LogTypeError)).Array()
				slices.Reverse(rows)
				return rows
			}
			for route, handler := range map[string]gin.HandlerFunc{"/api/log/self": GetUserLogs, "/api/log/token": GetLogByKey} {
				rows := errorRows(handler, common.RoleCommonUser)
				if tc.sentence == "" {
					assert.Empty(t, rows, route)
					continue
				}
				if !assert.Len(t, rows, 1, route) {
					continue
				}
				assert.Equal(t, fmt.Sprintf("status_code=%d, %s", answer.status, sentence), rows[0].Get("content").Str, route)
				for _, private := range append([]string{marker, "hook ", "admin_info"}, sharedUpstreamNames...) {
					assert.NotContains(t, rows[0].Raw, private, route)
				}
			}
			rows := errorRows(GetAllLogs, common.RoleAdminUser)
			require.Len(t, rows, len(tc.attempts))
			for i, plugin := range tc.attempts {
				admin := gjson.Get(rows[i].Get("other").Str, "admin_info")
				last := i == len(tc.attempts)-1
				assert.Equal(t, plugin, admin.Get("task_plugin.key").Str)
				assert.Equal(t, !last || tc.sentence == "", admin.Get("retried").Bool())
				if last && tc.sentence != "" {
					assert.Equal(t, fmt.Sprintf("status_code=%d, %s", answer.status, sentence), rows[i].Get("content").Str)
				} else {
					assert.Equal(t, "status_code=503, "+refusal, rows[i].Get("content").Str)
				}
				assert.Contains(t, admin.Get("reject_reason").Str, tc.detail)
				assert.Contains(t, logs.String(), tc.detail)
			}
			if tc.sentence == unreadable {
				loaded, _ := pluginruntime.DefaultRegistry.Generation().Get(tc.attempts[0])
				assert.Contains(t, logs.String(), fmt.Sprintf("event=parse_submit_failed plugin=%q version=%q hook=parseSubmitResponse", tc.attempts[0], loaded.Meta.Version))
			}
		})
	}

	t.Run("the whole failure decides about the channel", func(t *testing.T) {
		previousKeywords := operation_setting.AutomaticDisableKeywords
		common.AutomaticDisableChannelEnabled, operation_setting.AutomaticDisableKeywords = true, []string{marker}
		t.Cleanup(func() {
			common.AutomaticDisableChannelEnabled, operation_setting.AutomaticDisableKeywords = false, previousKeywords
		})
		for _, first := range []string{sharedSync, sharedCloud} {
			for _, status := range []int{http.StatusUnauthorized, http.StatusBadRequest} {
				gateway := newSharedGateway(t, db, "wallet", first, detachWindow)
				failing := gateway.syncChannel
				if first == sharedCloud {
					failing = gateway.cloudChannel
				}
				require.NoError(t, db.Model(failing).Update("auto_ban", 1).Error)
				gateway.upstream.answer(refused(status))
				gateway.cloud.set(func(cloud *cloudStandIn) { cloud.reply = refused(status) })
				require.Equal(t, status, gateway.submit(t, "").status)
				require.Eventually(t, func() bool {
					var channel model.Channel
					return db.First(&channel, failing.Id).Error == nil && channel.Status == common.ChannelStatusAutoDisabled
				}, 3*time.Second, 10*time.Millisecond, "%s after %d", first, status)
			}
		}
	})
}

// On a native path two plugins share, a refusal moves on in the same way: the
// next plugin reads the request again with its own decoder.
func TestSharedNativeRouteMovesOnFromAPluginRefusal(t *testing.T) {
	db := setupDetachDatabase(t)
	const refusing = `if ((ctx.requestBody.refuse || []).includes("KEY")) throw new Error("the prompt is too long");
  const url = `
	for _, key := range []string{"detach-mock", "detach-next"} {
		source := strings.NewReplacer(`key: "detach-mock"`, `key: "`+key+`"`, "const url = ", strings.ReplaceAll(refusing, "KEY", key),
			"requestBody: ctx.body.value};", `requestBody: Object.assign({decodedBy: "`+key+`"}, ctx.body.value)};`,
			"body: {model: ctx.upstreamModel}};", "body: {model: ctx.upstreamModel, decodedBy: ctx.requestBody.decodedBy}};",
			"extractUsage() { ", `extractUsage(ctx) { if ((ctx.requestBody.refuseUsage || []).includes("`+key+`")) throw new Error("no price for this"); if (ctx.requestBody.seconds) return {seconds: ctx.requestBody.seconds}; `).Replace(detachMockPlugin)
		_, err := pluginruntime.DefaultRegistry.Register(source, pluginruntime.Options{})
		require.NoError(t, err)
		t.Cleanup(func() { _ = pluginruntime.DefaultRegistry.Unregister(key) })
	}
	for _, tc := range []struct {
		name, refuse string
		served       string // the plugin whose request reached the upstream
		message      string
	}{
		{"neither refuses", `"refuse":[]`, "detach-mock", ""},
		{"the first refuses", `"refuse":["detach-mock"]`, "detach-next", ""},
		{"the first refuses to price it", `"refuseUsage":["detach-mock"]`, "detach-next", ""},
		{"both refuse", `"refuse":["detach-mock"],"refuseUsage":["detach-next"]`, "", "the prompt is too long; no price for this"},
		{"both refuse for one reason", `"refuse":["detach-mock","detach-next"]`, "", "the prompt is too long"},
		{"the host refuses the usage of both", `"seconds":1e9`, "", "The request could not be prepared"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			gateway := newDetachGateway(t, db, "wallet", detachWindow, false)
			next := &model.Channel{
				Name: "detach-next", Type: constant.ChannelTypeTaskPlugin, Key: "sk-channel-secret-next", BaseURL: &gateway.upstream.URL,
				Status: common.ChannelStatusEnabled, Models: detachMockModel, Group: "default", Priority: common.GetPointer(int64(-5)),
			}
			next.SetSetting(kitdto.ChannelSettings{TaskPluginKey: "detach-next"})
			require.NoError(t, db.Create(next).Error)
			require.NoError(t, next.AddAbilities(nil))
			router := gin.New()
			router.POST("/detach-mock/submit", middleware.TokenAuth(), func(c *gin.Context) {
				generation := pluginruntime.DefaultRegistry.Generation()
				if candidates := generation.LookupDeclaredRoutes(http.MethodPost, "/detach-mock/submit"); assert.Len(t, candidates, 2) {
					c.Set(pluginruntime.ContextKeyPinnedRoute, pluginruntime.PinnedRoute{Generation: generation, Plugin: candidates[0].Plugin, Route: candidates[0].Route, Candidates: candidates})
				}
			}, middleware.PrepareTaskPluginRoute(), middleware.Distribute(), RelayTask)
			gateway.server.Config.Handler = router
			bodies := gateway.upstream.answer(detachReply{status: http.StatusOK, body: `{"seconds":5}`})

			answer := awaitDetachAnswer(t, gateway.send(t.Context(), "/detach-mock/submit", "application/json", []byte(`{"model":"`+detachMockModel+`",`+tc.refuse+`}`)))

			if tc.served == "" {
				assert.Equal(t, http.StatusBadRequest, answer.status, answer.body)
				assert.Equal(t, tc.message, gjson.Get(answer.body, "message").Str)
				assert.Zero(t, gateway.upstream.generations.Load())
				assert.Empty(t, gateway.tasks(t))
				gateway.awaitBalance(t, detachBalance{Wallet: gateway.initial, Token: gateway.initial})
				return
			}
			require.Equal(t, http.StatusOK, answer.status, answer.body)
			require.EqualValues(t, 1, gateway.upstream.generations.Load())
			assert.JSONEq(t, `{"model":"`+detachMockModel+`","decodedBy":"`+tc.served+`"}`, <-bodies)
			assert.Equal(t, constant.TaskPlatform(tc.served), gateway.task(t).Platform)
			gateway.awaitBalance(t, gateway.charged(5, [2]int{model.LogTypeConsume, detachQuota(5)}))
		})
	}
}

// The plugin serves a channel without a base URL on the vendor's own hosts,
// the global one and the one of its region, for the submission, the poll and
// the download; a base URL is used as it is.
func TestVertexAIServesAChannelWithoutABaseURL(t *testing.T) {
	db := setupSharedDatabase(t)
	shareAddedModel(sharedCloud)
	const global, regional = "aiplatform.googleapis.com", "us-central1-aiplatform.googleapis.com"
	for _, tc := range []struct{ name, baseURL, region, host, location string }{
		{"no base URL, one region", "", sharedRegion, regional, sharedRegion},
		{"no base URL, global", "", "global", global, "global"},
		{"no base URL, no region", "", "", global, "global"},
		{"no base URL, a region per model", "", `{"default":"europe-west4","` + detachVideoModel + `":"us-central1"}`, regional, sharedRegion},
		{"no base URL, the map's default region", "", `{"default":"europe-west4"}`, "europe-west4-aiplatform.googleapis.com", "europe-west4"},
		{"the global host", "https://" + global, "global", global, "global"},
		{"a regional host", "https://" + regional, sharedRegion, regional, sharedRegion},
	} {
		t.Run(tc.name, func(t *testing.T) {
			gateway := newSharedGateway(t, db, "wallet", sharedCloud, detachWindow)
			require.NoError(t, db.Model(gateway.cloudChannel).Updates(map[string]any{"base_url": tc.baseURL, "other": tc.region}).Error)
			operation := strings.Replace(operationName("op-5512"), "/"+sharedRegion+"/", "/"+tc.location+"/", 1)
			gateway.cloud.set(func(cloud *cloudStandIn) {
				cloud.reply = detachReply{status: http.StatusOK, body: `{"name":"` + operation + `"}`}
				cloud.operation = `{"name":"` + operation + `","done":true,"response":{"videos":[{"bytesBase64Encoded":"` + detachInlineVideo + `","mimeType":"video/mp4"}]}}`
			})
			answer := gateway.submit(t, "")
			require.Equal(t, http.StatusOK, answer.status, answer.body)
			service.RunTaskPollingOnce(t.Context(), nil)
			finished := gateway.awaitStatus(t, model.TaskStatusSuccess)
			for _, status := range []int{common.ChannelStatusEnabled, common.ChannelStatusManuallyDisabled} {
				require.NoError(t, db.Model(gateway.cloudChannel).Update("status", status).Error)
				for range 2 {
					download := gateway.content(t, finished.TaskID)
					assert.Equal(t, http.StatusOK, download.Code, download.Body.String())
					assert.Contains(t, download.Body.String(), "ftypisom")
				}
			}
			assert.Equal(t, 1, gateway.cloud.submissions())
			sent := gateway.cloud.sent("")
			require.GreaterOrEqual(t, len(sent), 6, "a submission, a poll and four downloads")
			for _, request := range sent {
				assert.Equal(t, "https "+tc.host, request.scheme+" "+request.host, request.path)
				assert.Contains(t, request.path, "/locations/"+tc.location+"/")
				assert.Equal(t, "Bearer "+sharedToken, request.credential)
			}
			gateway.awaitBalance(t, gateway.paid(sharedCloudRate))
		})
	}

	t.Run("a gateway of the same kind", func(t *testing.T) {
		gateway := newSharedGateway(t, db, "wallet", sharedCloud, detachWindow)
		require.NoError(t, db.Model(gateway.cloudChannel).Update("base_url", "https://gateway.example/vertex").Error)
		require.Equal(t, http.StatusOK, gateway.submit(t, "").status)
		sent := gateway.cloud.sent(":predictLongRunning")
		require.Len(t, sent, 1)
		assert.Equal(t, "gateway.example", sent[0].host)
		assert.True(t, strings.HasPrefix(sent[0].path, "/vertex/v1/projects/"), sent[0].path)
	})

	t.Run("a host that cannot be reached is not named", func(t *testing.T) {
		gateway := newSharedGateway(t, db, "wallet", sharedCloud, detachWindow)
		require.NoError(t, db.Model(gateway.cloudChannel).Update("base_url", "").Error)
		require.NoError(t, db.Where("channel_id = ?", gateway.syncChannel.Id).Delete(&model.Ability{}).Error)
		service.GetHttpClient().Transport = unreachableHosts{service.GetHttpClient().Transport}
		answer := gateway.submit(t, "")
		assert.Equal(t, http.StatusInternalServerError, answer.status, answer.body)
		assert.Equal(t, "do_request_failed", gjson.Get(answer.body, "code").Str, answer.body)
		assert.NotContains(t, answer.body, "googleapis")
		var logs []model.Log
		require.NoError(t, db.Where("user_id = ?", gateway.user.Id).Find(&logs).Error)
		for _, entry := range logs {
			assert.NotContains(t, entry.Content, "googleapis")
		}
		gateway.awaitBalance(t, gateway.untouched())
	})

	// Each region field leads the address the plugin builds to another host.
	for name, region := range map[string]string{
		"another host":              "collector.example/",
		"a look-alike host":         "x-aiplatform.googleapis.com.example/",
		"a userinfo trick":          "aiplatform.googleapis.com@collector.example/",
		"a userinfo of the region":  "key@us-central1",
		"a query":                   "collector.example?",
		"a fragment":                "collector.example#",
		"a port":                    "collector.example:443/",
		"a region with a dot":       "us-central1.collector",
		"a region with upper case":  "US-CENTRAL1",
		"a region with an escape":   "us%2dcentral1",
		"a region that starts so -": "-us-central1",
	} {
		t.Run("refuses "+name, func(t *testing.T) {
			gateway := newSharedGateway(t, db, "wallet", sharedCloud, detachWindow)
			require.NoError(t, db.Model(gateway.cloudChannel).Updates(map[string]any{"base_url": "", "other": region}).Error)
			answer := gateway.submit(t, "")
			assert.Equal(t, http.StatusBadRequest, answer.status, answer.body)
			assert.Equal(t, "plugin_request_invalid", gjson.Get(answer.body, "code").Str, answer.body)
			assert.Empty(t, gateway.cloud.sent(""), "no request leaves the gateway, so no credential does")
			assert.Empty(t, gateway.tasks(t))
			gateway.awaitBalance(t, gateway.untouched())
		})
	}
}

// The pricing page labels a video price in the reader's language: its data
// carries each plugin's Persian texts, for customers beside the listed prices.
func TestAddedVideoModelPriceReadsInPersian(t *testing.T) {
	db := modelManagementDB(t, "sqlite", "")
	require.NoError(t, db.Create(&model.Ability{Model: detachVideoModel, Group: "default", ChannelId: 1, Enabled: true}).Error)
	t.Cleanup(func() { shareAddedModel(); model.InvalidatePricingCache() })
	for _, tc := range []struct {
		plugin, price string
		customer      []string
		labels        map[string]string
	}{
		{sharedSync, `u("tier") == "DRAFT" ? tier("draft", u("videos") * 0.3) : tier("base", u("seconds") * 0.1)`,
			[]string{"حالت ساخت", "پیش\u200cنویس", "قیمت هر ویدئو", "ویدئو", "قیمت ساخت ویدئو"},
			map[string]string{
				"seconds":                 "قیمت ساخت ویدئو",
				"videos":                  "قیمت هر ویدئو",
				"videos unit":             "ویدئو",
				"resolution":              "وضوح ویدئو",
				"resolution NONE":         "همۀ وضوح\u200cها",
				"tier":                    "حالت ساخت",
				"tier NONE":               "همۀ حالت\u200cها",
				"tier STD":                "استاندارد",
				"tier PRO":                "Pro",
				"tier DRAFT":              "پیش\u200cنویس",
				"modifier":                "گزینۀ ساخت",
				"modifier NONE":           "بدون گزینه",
				"modifier AUDIO":          "با صدا",
				"modifier VIDEO_INPUT":    "ورودی ویدئو",
				"modifier IMAGE_TO_VIDEO": "تصویر به ویدئو",
				"modifier TEXT_TO_VIDEO":  "متن به ویدئو",
				"modifier VOICE_CONTROL":  "کنترل صدا",
				"modifier JOB":            "کار",
			}},
		{sharedCloud, `u("generate_audio") == true ? tier("audio", u("seconds") * 0.4) : tier("muted", u("seconds") * 0.2)`,
			[]string{"ساخت صدا", "قیمت ساخت ویدئو", "قیمت ساخت ویدئو"},
			map[string]string{"seconds": "قیمت ساخت ویدئو", "resolution": "وضوح ویدئو", "generate_audio": "ساخت صدا"}},
	} {
		t.Run(tc.plugin, func(t *testing.T) {
			shareAddedModel(tc.plugin)
			withTieredBillingConfig(t, map[string]string{detachVideoModel: "tiered_expr"}, map[string]string{detachVideoModel: tc.price})
			model.InvalidatePricingCache()

			var texts []string
			read := func(text pluginruntime.LocalizedText) {
				if text != nil {
					texts = append(texts, text.Text("fa"))
				}
			}
			for _, row := range modelSquareData[[]model.GroupPricing](t, GetPricing, "/api/pricing", "default") {
				for _, tier := range row.GroupPrices["default"].TaskTiers {
					for _, condition := range tier.Conditions {
						read(condition.FieldLabel)
						read(condition.ValueLabel)
					}
					for _, price := range tier.UnitPrices {
						read(price.Label)
						read(price.UnitLabel)
					}
				}
			}
			assert.Equal(t, tc.customer, texts)

			labels := map[string]string{}
			admin := func(c *gin.Context) { c.Set("role", common.RoleAdminUser); GetPricing(c) }
			for field, schema := range pricingByModelName(modelSquareData[[]model.Pricing](t, admin, "/api/pricing", "default"))[detachVideoModel].BillingUsageSchema {
				labels[field] = schema.Description.Text("fa")
				if schema.UnitLabel != nil {
					labels[field+" unit"] = schema.UnitLabel.Text("fa")
				}
				for value, label := range schema.EnumLabels {
					// A resolution such as 720P is its own label in every language.
					if text := label.Text("fa"); text != value {
						labels[field+" "+value] = text
					}
				}
			}
			assert.Equal(t, tc.labels, labels)
		})
	}
}
