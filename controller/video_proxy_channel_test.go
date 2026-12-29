package controller

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	relaychannel "github.com/QuantumNous/new-api/relay/channel"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/system_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func setupPrivateChannelMediaTest(t *testing.T) *model.Task {
	t.Helper()
	task := setupGenericTaskTest(t)
	previousFetch := *system_setting.GetFetchSetting()
	previousCache := common.MemoryCacheEnabled
	common.MemoryCacheEnabled = false
	*system_setting.GetFetchSetting() = system_setting.FetchSetting{
		EnableSSRFProtection: true, ApplyIPFilterForDomain: true,
		AllowedPorts: []string{"443"},
	}
	service.InitHttpClient()
	t.Cleanup(func() {
		common.MemoryCacheEnabled = previousCache
		*system_setting.GetFetchSetting() = previousFetch
		service.InitHttpClient()
	})
	task.Platform = constant.TaskPlatform("google")
	task.PrivateData.Execution = &model.TaskExecutionSnapshot{TaskPlugin: &model.TaskPluginSnapshot{
		Key: "google", Name: "Google Veo (Gemini API)", Version: "1.2.0", APIVersion: 1,
	}}
	return task
}

func TestPrivateChannelMediaDownloadEndpoints(t *testing.T) {
	for _, endpoint := range []string{"video", "artifact"} {
		for _, method := range []string{http.MethodGet, http.MethodHead} {
			t.Run(endpoint+"/"+method, func(t *testing.T) {
				task := setupPrivateChannelMediaTest(t)
				var requests atomic.Int32
				upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					requests.Add(1)
					assert.Equal(t, method, r.Method)
					assert.Equal(t, "provider-key", r.Header.Get("x-goog-api-key"))
					assert.Equal(t, "bytes=0-3", r.Header.Get("Range"))
					assert.Equal(t, `"video-etag"`, r.Header.Get("If-Range"))
					assert.Empty(t, r.Header.Get("Authorization"), "the caller's token must stay at the gateway")
					if r.URL.Path == "/start" {
						http.Redirect(w, r, "/video", http.StatusTemporaryRedirect)
						return
					}
					w.Header().Set("Content-Type", "video/mp4")
					w.Header().Set("Content-Length", "4")
					w.Header().Set("Content-Range", "bytes 0-3/10")
					w.WriteHeader(http.StatusPartialContent)
					if r.Method != http.MethodHead {
						_, _ = w.Write([]byte("data"))
					}
				}))
				defer upstream.Close()
				require.NoError(t, model.DB.Model(&model.Channel{}).Where("id = ?", task.ChannelId).Updates(map[string]any{
					"type": constant.ChannelTypeGemini, "base_url": upstream.URL, "key": "provider-key",
				}).Error)
				task.SetData(map[string]any{"response": map[string]any{
					"generateVideoResponse": map[string]any{
						"generatedSamples": []any{map[string]any{"video": map[string]any{"uri": upstream.URL + "/start"}}},
					},
				}})
				require.NoError(t, model.DB.Save(task).Error)
				recorder := httptest.NewRecorder()
				c, _ := gin.CreateTestContext(recorder)
				c.Set("id", task.UserId)
				c.Set("token_id", 1)
				path := "/v1/videos/" + task.TaskID + "/content"
				handler := VideoProxy
				c.Params = gin.Params{{Key: "task_id", Value: task.TaskID}}
				if endpoint == "artifact" {
					path = "/v1/tasks/" + task.TaskID + "/artifacts/video/content"
					handler = TaskArtifactContent
					c.Params = gin.Params{{Key: "key", Value: task.TaskID}, {Key: "artifact_key", Value: "video"}}
				}
				c.Request = httptest.NewRequest(method, path, nil)
				c.Request.Header.Set("Authorization", "Bearer caller-token")
				c.Request.Header.Set("Range", "bytes=0-3")
				c.Request.Header.Set("If-Range", `"video-etag"`)
				handler(c)

				assert.Equal(t, http.StatusPartialContent, recorder.Code, recorder.Body.String())
				assert.Equal(t, int32(2), requests.Load(), "same-origin redirects must work without relaxing global SSRF settings")
				assert.Equal(t, "video/mp4", recorder.Header().Get("Content-Type"))
				assert.Equal(t, "4", recorder.Header().Get("Content-Length"))
				assert.Equal(t, "bytes 0-3/10", recorder.Header().Get("Content-Range"))
				assert.Equal(t, "private, no-store", recorder.Header().Get("Cache-Control"))
				if method == http.MethodHead {
					assert.Empty(t, recorder.Body.String())
				} else {
					assert.Equal(t, "data", recorder.Body.String())
				}
				assert.False(t, system_setting.GetFetchSetting().AllowPrivateIp)
			})
		}
	}
}

func TestPrivateChannelMediaDoesNotTrustOtherURLs(t *testing.T) {
	for _, name := range []string{"credentialless", "legacy", "other-channel", "other-scheme", "userinfo", "fragment"} {
		t.Run(name, func(t *testing.T) {
			task := setupPrivateChannelMediaTest(t)
			var requests atomic.Int32
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests.Add(1)
			}))
			defer upstream.Close()
			baseURL := upstream.URL
			descriptor := &relaychannel.TaskContentRequest{URL: upstream.URL + "/video", Method: http.MethodGet}
			switch name {
			case "credentialless":
				descriptor.Credentialless = true
			case "legacy":
				task.PrivateData.Execution = nil
			case "other-channel":
				baseURL = "http://127.0.0.1:1"
			case "other-scheme":
				baseURL = strings.Replace(baseURL, "http:", "https:", 1)
			case "userinfo":
				descriptor.URL = strings.Replace(descriptor.URL, "http://", "http://user:password@", 1)
			case "fragment":
				descriptor.URL += "#fragment"
			}
			require.NoError(t, model.DB.Model(&model.Channel{}).Where("id = ?", task.ChannelId).Update("base_url", baseURL).Error)
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodGet, "/content", nil)
			err := proxyTaskMedia(c, task, descriptor)
			var proxyErr *taskMediaProxyError
			require.ErrorAs(t, err, &proxyErr)
			assert.Equal(t, "artifact_request_rejected", proxyErr.code)
			assert.Zero(t, requests.Load())
		})
	}
}

func TestPrivateChannelMediaRejectsCrossOriginRedirect(t *testing.T) {
	task := setupPrivateChannelMediaTest(t)
	// Even a globally permitted destination must not inherit the channel's trust.
	system_setting.GetFetchSetting().AllowPrivateIp = true
	system_setting.GetFetchSetting().AllowedPorts = []string{"1-65535"}
	var destinationRequests, sourceRequests atomic.Int32
	destination := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		destinationRequests.Add(1)
	}))
	defer destination.Close()
	source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sourceRequests.Add(1)
		http.Redirect(w, r, destination.URL, http.StatusFound)
	}))
	defer source.Close()
	require.NoError(t, model.DB.Model(&model.Channel{}).Where("id = ?", task.ChannelId).Update("base_url", source.URL).Error)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodGet, "/content", nil)
	err := proxyTaskMedia(c, task, &relaychannel.TaskContentRequest{
		URL: source.URL, Method: http.MethodGet, Headers: map[string]string{"Authorization": "Bearer provider-key"},
	})
	var proxyErr *taskMediaProxyError
	require.ErrorAs(t, err, &proxyErr)
	assert.Equal(t, "artifact_request_rejected", proxyErr.code)
	assert.Equal(t, int32(1), sourceRequests.Load())
	assert.Zero(t, destinationRequests.Load(), "no request or credentials may reach the redirect target")
}

func TestPrivateChannelMediaUsesChannelProxy(t *testing.T) {
	task := setupPrivateChannelMediaTest(t)
	var requests atomic.Int32
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		assert.Equal(t, "http://private-upstream.invalid:8080/video", r.URL.String())
		assert.Equal(t, "Bearer provider-key", r.Header.Get("Authorization"))
		_, _ = w.Write([]byte("data"))
	}))
	defer proxy.Close()
	channel, err := model.CacheGetChannel(task.ChannelId)
	require.NoError(t, err)
	channel.SetSetting(dto.ChannelSettings{Proxy: proxy.URL})
	require.NoError(t, model.DB.Model(channel).Updates(map[string]any{
		"base_url": "http://private-upstream.invalid:8080", "setting": channel.Setting,
	}).Error)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodGet, "/content", nil)
	require.NoError(t, proxyTaskMedia(c, task, &relaychannel.TaskContentRequest{
		URL: "http://private-upstream.invalid:8080/video", Headers: map[string]string{"Authorization": "Bearer provider-key"},
	}))
	assert.Equal(t, http.StatusOK, recorder.Code)
	assert.Equal(t, "data", recorder.Body.String())
	assert.Equal(t, int32(1), requests.Load())
}

func TestPrivateChannelMediaUsesChannelTLSSettings(t *testing.T) {
	for _, skipVerify := range []bool{false, true} {
		t.Run(map[bool]string{false: "verify", true: "channel-opt-out"}[skipVerify], func(t *testing.T) {
			task := setupPrivateChannelMediaTest(t)
			var requests atomic.Int32
			upstream := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests.Add(1)
				_, _ = w.Write([]byte("data"))
			}))
			defer upstream.Close()
			channel, err := model.CacheGetChannel(task.ChannelId)
			require.NoError(t, err)
			channel.SetSetting(dto.ChannelSettings{TLSInsecureSkipVerify: skipVerify})
			require.NoError(t, model.DB.Model(channel).Updates(map[string]any{
				"base_url": upstream.URL, "setting": channel.Setting,
			}).Error)
			recorder := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(recorder)
			c.Request = httptest.NewRequest(http.MethodGet, "/content", nil)
			err = proxyTaskMedia(c, task, &relaychannel.TaskContentRequest{URL: upstream.URL + "/video"})
			if !skipVerify {
				var proxyErr *taskMediaProxyError
				require.ErrorAs(t, err, &proxyErr)
				assert.Equal(t, "artifact_upstream_error", proxyErr.code)
				assert.Zero(t, requests.Load(), "private upstream trust must not disable certificate validation")
				return
			}
			require.NoError(t, err)
			assert.Equal(t, http.StatusOK, recorder.Code)
			assert.Equal(t, "data", recorder.Body.String())
			assert.Equal(t, int32(1), requests.Load())
		})
	}
}

func TestTaskMediaChannelOriginComparison(t *testing.T) {
	for _, tc := range []struct {
		base, target string
		allowed      bool
	}{
		{"https://provider.example/v1", "https://PROVIDER.example:443/video", true},
		{"http://provider.example/v1", "http://provider.example:80/video", true},
		{"http://[::1]:80", "http://[::1]/video", true},
		{"http://[::1]:8080", "http://[::1]:8080/video", true},
		{"https://provider.example", "http://provider.example/video", false},
		{"http://provider.example:8080", "http://provider.example:8081/video", false},
		{"http://provider.example", "http://provider.example.evil.test/video", false},
	} {
		t.Run(tc.target, func(t *testing.T) {
			base, err := url.Parse(tc.base)
			require.NoError(t, err)
			target, err := url.Parse(tc.target)
			require.NoError(t, err)
			assert.Equal(t, tc.allowed, sameTaskMediaOrigin(base, target))
		})
	}
}

// A video the upstream keeps in its own store is served through a link the
// plugin asks for at each download. The channel's key goes to the lookup and
// never to the link's host, and a failed lookup names no upstream address.
func TestStoredVideoContentThroughTheLookup(t *testing.T) {
	type reply struct {
		status int
		body   string
	}
	const found = `{"files":[{"index":0,"type":"image","url":"%[1]s/cover.png"},{"index":1,"type":"video","url":"%[1]s/fresh.mp4?Signature=fresh"}]}`
	for _, tc := range []struct {
		name   string
		state  string // %s is the file host
		lookup *reply // nil closes the connection without an answer
		path   string // of the file served, empty when none is
		status int
		code   string
	}{
		{"unknown request", `{"request_id":"req-1"}`, &reply{404, `{"error":"no route"}`}, "", http.StatusGone, "artifact_gone"},
		{"expired request", `{"request_id":"req-1"}`, &reply{410, `{"error":"expired"}`}, "", http.StatusGone, "artifact_gone"},
		{"lookup error", `{"request_id":"req-1"}`, &reply{500, `oops`}, "", http.StatusBadGateway, "artifact_upstream_error"},
		{"no files", `{"request_id":"req-1"}`, &reply{200, `{"files":[]}`}, "", http.StatusBadGateway, "artifact_upstream_error"},
		{"no video among the files", `{"request_id":"req-1"}`, &reply{200, `{"files":[{"type":"image","url":"https://files.upstream.example/a.png"}]}`}, "", http.StatusBadGateway, "artifact_upstream_error"},
		{"no answer", `{"request_id":"req-1"}`, nil, "", http.StatusBadGateway, "artifact_upstream_error"},
		{"unknown request with a kept link", `{"request_id":"req-1","video_url":"%s/kept.mp4"}`, &reply{404, `{}`}, "/kept.mp4", 0, ""},
		{"lookup error with a kept link", `{"request_id":"req-1","video_url":"%s/kept.mp4"}`, &reply{500, `oops`}, "/kept.mp4", 0, ""},
		{"no files with a kept link", `{"request_id":"req-1","video_url":"%s/kept.mp4"}`, &reply{200, `{"files":[]}`}, "/kept.mp4", 0, ""},
		{"no answer with a kept link", `{"request_id":"req-1","video_url":"%s/kept.mp4"}`, nil, "/kept.mp4", 0, ""},
		{"a fresh link", `{"request_id":"req-1"}`, &reply{200, found}, "/fresh.mp4", 0, ""},
		{"a fresh link before the kept one", `{"request_id":"req-1","video_url":"%s/kept.mp4"}`, &reply{200, found}, "/fresh.mp4", 0, ""},
		{"a task stored with a link alone", `{"video_url":"%s/kept.mp4"}`, &reply{200, found}, "/kept.mp4", 0, ""},
	} {
		for _, endpoint := range []string{"video", "artifact"} {
			for _, method := range []string{http.MethodGet, http.MethodHead} {
				t.Run(tc.name+"/"+endpoint+"/"+method, func(t *testing.T) {
					task := setupGenericTaskTest(t)
					allowPrivateTaskMediaTest(t)
					previousCache := common.MemoryCacheEnabled
					common.MemoryCacheEnabled = false
					t.Cleanup(func() { common.MemoryCacheEnabled = previousCache })
					var served atomic.Int32
					files := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
						served.Add(1)
						assert.Equal(t, tc.path, r.URL.Path)
						assert.Empty(t, r.Header.Get("Authorization"), "the link's host gets no credential")
						assert.Equal(t, "bytes=0-3", r.Header.Get("Range"))
						w.Header().Set("Content-Type", "video/mp4")
						w.Header().Set("Content-Length", "4")
						w.Header().Set("Content-Range", "bytes 0-3/10")
						w.WriteHeader(http.StatusPartialContent)
						if r.Method != http.MethodHead {
							_, _ = w.Write([]byte("data"))
						}
					}))
					defer files.Close()
					var lookups atomic.Int32
					upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
						lookups.Add(1)
						assert.Equal(t, http.MethodGet, r.Method)
						assert.Equal(t, "/v1/generations/req-1", r.URL.Path)
						assert.Equal(t, "Bearer provider-key", r.Header.Get("Authorization"))
						if tc.lookup == nil {
							panic(http.ErrAbortHandler)
						}
						w.Header().Set("Content-Type", "application/json")
						w.WriteHeader(tc.lookup.status)
						_, _ = w.Write([]byte(strings.ReplaceAll(tc.lookup.body, "%[1]s", files.URL)))
					}))
					defer upstream.Close()
					ch := model.Channel{Id: 1}
					ch.SetSetting(dto.ChannelSettings{TaskPluginKey: "openai-sync-video"})
					ch.SetOtherSettings(dto.ChannelOtherSettings{PluginConfig: []byte(`{"file_lookup_path":"/v1/generations/{request_id}"}`)})
					require.NoError(t, model.DB.Model(&model.Channel{}).Where("id = ?", task.ChannelId).Updates(map[string]any{
						"type": constant.ChannelTypeTaskPlugin, "base_url": upstream.URL, "key": "provider-key", "setting": ch.Setting, "settings": ch.OtherSettings,
					}).Error)
					task.Platform = "openai-sync-video"
					task.PrivateData.PluginState = []byte(strings.ReplaceAll(tc.state, "%s", files.URL))
					task.PrivateData.ResultURL = "https://gateway.example/v1/videos/" + task.TaskID + "/content"
					task.PrivateData.Execution = &model.TaskExecutionSnapshot{TaskPlugin: &model.TaskPluginSnapshot{Key: "openai-sync-video", Name: "Synchronous video", Version: "2.0.0", APIVersion: 1}}
					require.NoError(t, model.DB.Save(task).Error)

					recorder := httptest.NewRecorder()
					c, _ := gin.CreateTestContext(recorder)
					c.Set("id", task.UserId)
					c.Set("token_id", 1)
					path, handler := "/v1/videos/"+task.TaskID+"/content", VideoProxy
					c.Params = gin.Params{{Key: "task_id", Value: task.TaskID}}
					if endpoint == "artifact" {
						path, handler = "/v1/tasks/"+task.TaskID+"/artifacts/video/content", TaskArtifactContent
						c.Params = gin.Params{{Key: "key", Value: task.TaskID}, {Key: "artifact_key", Value: "video"}}
					}
					c.Request = httptest.NewRequest(method, path, nil)
					c.Request.Header.Set("Range", "bytes=0-3")
					handler(c)

					if strings.Contains(tc.state, "request_id") {
						assert.EqualValues(t, 1, lookups.Load())
					} else {
						assert.Zero(t, lookups.Load())
					}
					if tc.path == "" {
						assert.Zero(t, served.Load())
						assert.Equal(t, tc.status, recorder.Code, recorder.Body.String())
						assert.Contains(t, recorder.Body.String(), tc.code)
						assert.NotContains(t, recorder.Body.String(), "127.0.0.1")
						assert.NotContains(t, recorder.Body.String(), "upstream.example")
						return
					}
					assert.EqualValues(t, 1, served.Load())
					assert.Equal(t, http.StatusPartialContent, recorder.Code, recorder.Body.String())
					assert.Equal(t, "video/mp4", recorder.Header().Get("Content-Type"))
					assert.Equal(t, "bytes 0-3/10", recorder.Header().Get("Content-Range"))
					if method == http.MethodHead {
						assert.Empty(t, recorder.Body.String())
					} else {
						assert.Equal(t, "data", recorder.Body.String())
					}
				})
			}
		}
	}
}
