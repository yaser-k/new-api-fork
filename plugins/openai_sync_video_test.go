package plugins_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/pkg/billingexpr"
	"github.com/QuantumNous/new-api/pkg/jsplugin"
	builtinplugins "github.com/QuantumNous/new-api/plugins"
	"github.com/QuantumNous/new-api/setting/billing_setting"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const syncVideoKey = "openai-sync-video"

// The answers an OpenAI-compatible upstream gave to the same synchronous
// request, cut to their shape. The first links a signed object-store URL
// that expires after a day, the second a URL on the upstream's API host;
// both carry billing and request_id fields of the upstream's own. The second
// is also its answer of 2026-12-09 to
// {model, prompt, resolution: "480P", duration: 2}.
var syncVideoAnswers = []struct {
	name, body, url, wantTaskID string
	wantSeconds                 float64
}{
	{
		name:        "signed object-store link, whole seconds",
		body:        `{"id":"6a1f3c9e2b7d4e8f0a5c6b1d","status":"completed","videos":[{"url":"https://objects.upstream.example/videos/a.mp4?Expires=1761566400&Signature=cut","duration_seconds":2}],"usage":{},"request_id":"0f1e2d3c-4b5a-4968-8776-5a4b3c2d1e0f","billing":{"billed_cost_usd":"0.085000"}}`,
		url:         "https://objects.upstream.example/videos/a.mp4?Expires=1761566400&Signature=cut",
		wantTaskID:  "6a1f3c9e2b7d4e8f0a5c6b1d",
		wantSeconds: 2,
	},
	{
		name:        "link on the API host, fractional seconds as a string",
		body:        `{"id":"video_3f9a0c2e5b8d1f4a7c6e9b2d0a3f5c8e1b4d7a0c9e2f5b8d1a4c7e0b3f6a9c2e","status":"completed","videos":[{"url":"https://api.upstream.example/v1/videos/artifacts/opaque-token","duration_seconds":"2.041666666666666667"}],"usage":{},"request_id":"1a2b3c4d-5e6f-4a7b-8c9d-0e1f2a3b4c5d","billing":{"billed_cost_usd":"0.034708"}}`,
		url:         "https://api.upstream.example/v1/videos/artifacts/opaque-token",
		wantTaskID:  "video_3f9a0c2e5b8d1f4a7c6e9b2d0a3f5c8e1b4d7a0c9e2f5b8d1a4c7e0b3f6a9c2e",
		wantSeconds: 2.041666666666666667,
	},
}

// syncVideoModels is a channel's Models setting: the example model with a
// per-second rate per resolution.
var syncVideoModels = map[string]any{
	"upstream-video-model": map[string]any{"keys": []any{"480P", "720P", "1080P"}},
}

func loadSyncVideoPlugin(t *testing.T, source string) *jsplugin.LoadedPlugin {
	t.Helper()
	plugin, err := jsplugin.NewRegistry().RegisterFactory(source, jsplugin.Options{Key: syncVideoKey})
	require.NoError(t, err)
	return plugin
}

func syncVideoSource(t *testing.T) string {
	t.Helper()
	source, err := builtinplugins.Source(syncVideoKey)
	require.NoError(t, err)
	return source
}

// callJSON calls a plugin hook and returns its result as plain JSON values.
func callJSON(t *testing.T, plugin *jsplugin.LoadedPlugin, path []string, args ...any) (map[string]any, error) {
	t.Helper()
	var value any
	var err error
	if len(path) == 1 {
		value, err = plugin.Engine.Call(t.Context(), path[0], args...)
	} else {
		value, err = plugin.Engine.CallPath(t.Context(), path[0], path[1:], args...)
	}
	if err != nil {
		return nil, err
	}
	encoded, marshalErr := common.Marshal(value)
	require.NoError(t, marshalErr)
	var decoded map[string]any
	require.NoError(t, common.Unmarshal(encoded, &decoded))
	return decoded, nil
}

func decodeVideo(t *testing.T, plugin *jsplugin.LoadedPlugin, model string, body map[string]any) (map[string]any, error) {
	t.Helper()
	return callJSON(t, plugin, []string{"protocols", "openai_video", "decodeRequest"}, map[string]any{
		"model": model, "upstreamModel": model, "protocol": "openai_video", "operation": "create",
		"body": map[string]any{"kind": "json", "value": body},
	})
}

// syncVideoDriver is the context of the driver hooks on a channel whose
// Models setting is models.
func syncVideoDriver(model, upstreamModel string, requestBody, models map[string]any) map[string]any {
	return map[string]any{
		"requestBody": requestBody, "model": model, "upstreamModel": upstreamModel, "action": "text_to_video",
		"baseUrl": "https://api.upstream.example", "apiKey": "sk-channel", "authHeader": "Bearer sk-channel", "upstream": map[string]any{"kind": "vendor"},
		"config": map[string]any{"models": models},
	}
}

// planVideo decodes a request for model and returns what the driver hooks
// make of it on a channel whose Models setting is models: the upstream body
// and the usage facts.
func planVideo(t *testing.T, plugin *jsplugin.LoadedPlugin, model string, body, models map[string]any) (map[string]any, map[string]any, error) {
	t.Helper()
	decoded, err := decodeVideo(t, plugin, model, body)
	if err != nil {
		return nil, nil, err
	}
	driver := syncVideoDriver(model, model, decoded["requestBody"].(map[string]any), models)
	descriptor, err := callJSON(t, plugin, []string{"buildSubmitRequest"}, driver)
	if err != nil {
		return nil, nil, err
	}
	facts, err := callJSON(t, plugin, []string{"extractUsage"}, driver)
	require.NoError(t, err, "extractUsage accepts what buildSubmitRequest accepts")
	return descriptor["body"].(map[string]any), facts, nil
}

func videoFacts(seconds float64, resolution, tier, modifier string) map[string]any {
	return map[string]any{"seconds": seconds, "videos": float64(1), "resolution": resolution, "tier": tier, "modifier": modifier}
}

func TestOpenAISyncVideoResponsesProtocol(t *testing.T) {
	testVideoResponsesProtocol(t, videoResponsesTestCase{
		pluginKey: syncVideoKey,
		model:     "example-video-model",
		requestBody: map[string]any{
			"model":      "example-video-model",
			"input":      "waves at sunset",
			"resolution": "480p",
			"seconds":    2,
		},
		wantAction: "text_to_video",
		wantRequest: map[string]any{
			"model":      "example-video-model",
			"prompt":     "waves at sunset",
			"resolution": "480P",
			"duration":   float64(2),
		},
		wantUsageKeys:  []string{"modifier", "resolution", "seconds", "tier", "videos"},
		wantVendorName: syncVideoKey,
		driverConfig:   map[string]any{"models": map[string]any{"example-video-model": map[string]any{"keys": []any{"480P"}}}},
	})
}

// TestOpenAISyncVideoAppliesOnlyWhereSelected keeps OpenAI channels on sora:
// the plugin claims no channel type and runs on the Task Plugin channels and
// models an administrator binds it to.
func TestOpenAISyncVideoAppliesOnlyWhereSelected(t *testing.T) {
	generation := jsplugin.DefaultRegistry.Generation()
	require.NotNil(t, generation)
	plugin, found := generation.Get(syncVideoKey)
	require.True(t, found)
	assert.Empty(t, plugin.Meta.ChannelTypes)
	for _, channelType := range []int{1, 55} {
		var keys []string
		for _, owner := range generation.PluginsByChannelType(channelType) {
			keys = append(keys, owner.Meta.Key)
		}
		assert.Contains(t, keys, "sora", channelType)
		assert.NotContains(t, keys, syncVideoKey, channelType)
	}
	for _, model := range []string{"sora-2", "sora-2-pro"} {
		binding, claimed := generation.LookupEndpoint("POST", "/v1/videos", model)
		require.True(t, claimed)
		assert.Equal(t, "sora", binding.Plugin.Meta.Key)
	}
	binding, claimed := generation.LookupEndpoint("POST", "/v1/videos", "example-video-model")
	require.True(t, claimed)
	assert.Equal(t, syncVideoKey, binding.Plugin.Meta.Key)
	// Only this plugin's submission is never sent twice, and only the
	// answers its upstream gives before any work are retried; every other
	// built-in plugin keeps the usual retries.
	for _, builtIn := range generation.Plugins() {
		assert.Equal(t, builtIn.Meta.Key != syncVideoKey, builtIn.Meta.IdempotentSubmit(), builtIn.Meta.Key)
		if builtIn.Meta.Key != syncVideoKey {
			assert.Empty(t, builtIn.Meta.SubmitRetryStatuses, builtIn.Meta.Key)
		}
	}
	for status, retried := range map[int]bool{500: true, 503: true, 502: false, 504: false} {
		assert.Equal(t, retried, plugin.Meta.RetriesSubmitStatus(status), status)
	}
}

func TestOpenAISyncVideoSubmitsAndKeepsTheAnswerAsAFinishedTask(t *testing.T) {
	plugin := loadSyncVideoPlugin(t, syncVideoSource(t))
	const model = "example-video-model"
	// The request of 2026-12-09, and the same request with seconds.
	for _, request := range []map[string]any{
		{"model": model, "prompt": "a red kite over the dunes", "resolution": "480P", "duration": 2},
		{"model": model, "prompt": "a red kite over the dunes", "resolution": "480p", "seconds": "2"},
	} {
		decoded, err := decodeVideo(t, plugin, model, request)
		require.NoError(t, err)
		assert.Equal(t, "text_to_video", decoded["action"])
		assert.Equal(t, map[string]any{"model": model, "prompt": "a red kite over the dunes", "resolution": "480P", "duration": float64(2)}, decoded["requestBody"])
	}
	decoded, err := decodeVideo(t, plugin, model, map[string]any{"model": model, "prompt": "a red kite over the dunes", "resolution": "480P", "duration": 2})
	require.NoError(t, err)
	driver := syncVideoDriver(model, "upstream-video-model", decoded["requestBody"].(map[string]any), syncVideoModels)

	descriptor, err := callJSON(t, plugin, []string{"buildSubmitRequest"}, driver)
	require.NoError(t, err)
	assert.Equal(t, "https://api.upstream.example/v1/videos/generations", descriptor["url"])
	assert.Equal(t, "POST", descriptor["method"])
	assert.Equal(t, "Bearer sk-channel", descriptor["headers"].(map[string]any)["Authorization"])
	assert.Equal(t, map[string]any{"model": "upstream-video-model", "prompt": "a red kite over the dunes", "resolution": "480P", "duration": float64(2)}, descriptor["body"], "the duration reaches the upstream")
	assert.NotContains(t, descriptor, "model", "the descriptor never rewrites a mapped model")

	facts, err := callJSON(t, plugin, []string{"extractUsage"}, driver)
	require.NoError(t, err)
	assert.Equal(t, videoFacts(2, "480P", "NONE", "NONE"), facts)

	for _, answer := range syncVideoAnswers {
		t.Run(answer.name, func(t *testing.T) {
			var body map[string]any
			require.NoError(t, common.UnmarshalJsonStr(answer.body, &body))
			parsed, err := callJSON(t, plugin, []string{"parseSubmitResponse"}, driver, map[string]any{"statusCode": 200, "headers": map[string]any{}, "body": body})
			require.NoError(t, err)
			assert.Equal(t, answer.wantTaskID, parsed["taskId"])
			assert.Equal(t, map[string]any{"status": "SUCCESS", "progress": "100%"}, parsed["immediate"])
			assert.Equal(t, map[string]any{"video_url": answer.url}, parsed["state"], "the link stays in private plugin state")
			taskData := parsed["taskData"].(map[string]any)
			assert.Equal(t, map[string]any{"status": "completed", "seconds": answer.wantSeconds, "resolution": "480P"}, taskData)
			encodedData, err := common.Marshal(taskData)
			require.NoError(t, err)
			assert.NotContains(t, string(encodedData), "upstream.example", "task data is shown to the user and must not carry the link")

			completion, err := callJSON(t, plugin, []string{"extractUsageOnComplete"}, map[string]any{"taskId": answer.wantTaskID, "model": model, "upstreamModel": model, "data": taskData}, parsed["immediate"], taskData)
			require.NoError(t, err)
			assert.Equal(t, map[string]any{"seconds": answer.wantSeconds}, completion, "the answer's seconds settle the task")

			task := map[string]any{"task_id": "task_public", "status": "SUCCESS", "progress": "100%", "created_at": 10, "data": taskData, "properties": map[string]any{"origin_model_name": model}}
			video, err := callJSON(t, plugin, []string{"protocols", "openai_video", "render"}, map[string]any{"protocol": "openai_video", "operation": "retrieve"}, task)
			require.NoError(t, err)
			assert.Equal(t, "completed", video["status"])
			assert.Equal(t, common.Interface2String(answer.wantSeconds), video["seconds"])
			assert.Equal(t, "480P", video["resolution"])
			encodedVideo, err := common.Marshal(video)
			require.NoError(t, err)
			assert.NotContains(t, string(encodedVideo), "upstream.example")

			artifacts, err := plugin.Engine.Call(t.Context(), "listArtifacts", map[string]any{"taskId": "task_public", "status": "SUCCESS", "action": "text_to_video", "data": taskData, "producerVersion": "2.0.0"})
			require.NoError(t, err)
			encodedArtifacts, err := common.Marshal(artifacts)
			require.NoError(t, err)
			assert.JSONEq(t, `[{"key":"video","type":"video"}]`, string(encodedArtifacts))

			content, err := callJSON(t, plugin, []string{"buildContentRequest"}, map[string]any{
				"artifactKey": "video", "data": taskData, "state": parsed["state"], "upstreamTaskId": answer.wantTaskID,
				"baseUrl": "https://api.upstream.example", "apiKey": "sk-channel", "clientRequest": map[string]any{"method": "GET", "headers": map[string]any{}},
			})
			require.NoError(t, err)
			assert.Equal(t, map[string]any{"url": answer.url, "method": "GET", "credentialless": true}, content, "the gateway proxies the link without the channel key")
		})
	}
}

// TestOpenAISyncVideoRefusesWhatItCannotBill rejects, before the upstream is
// called, every request whose rate the model does not have or whose fields
// could select a rate the gateway does not bill.
func TestOpenAISyncVideoRefusesWhatItCannotBill(t *testing.T) {
	plugin := loadSyncVideoPlugin(t, syncVideoSource(t))
	const model = "upstream-video-model"

	t.Run("the decoder", func(t *testing.T) {
		for _, tc := range []struct {
			name, wantError string
			body            map[string]any
		}{
			{"unknown resolution", "resolution 8K is not supported", map[string]any{"model": model, "prompt": "p", "resolution": "8K", "seconds": 2}},
			{"duration beyond the host cap", "duration must be a number of seconds", map[string]any{"model": model, "prompt": "p", "resolution": "480P", "duration": 3601}},
			{"zero seconds", "duration must be a number of seconds", map[string]any{"model": model, "prompt": "p", "resolution": "480P", "seconds": "0"}},
			{"hex seconds", "duration must be a number of seconds", map[string]any{"model": model, "prompt": "p", "resolution": "480P", "seconds": "0x10"}},
			{"exponent seconds", "duration must be a number of seconds", map[string]any{"model": model, "prompt": "p", "resolution": "480P", "seconds": "1e3"}},
			{"seconds and duration", "send duration or seconds, not both", map[string]any{"model": model, "prompt": "p", "seconds": 2, "duration": 2}},
			{"structured member", "field image is not supported by this upstream", map[string]any{"model": model, "prompt": "p", "image": map[string]any{"url": "https://example.com/a.png"}}},
			{"no prompt", "prompt is required", map[string]any{"model": model, "resolution": "480P", "seconds": 2}},
		} {
			t.Run(tc.name, func(t *testing.T) {
				_, err := decodeVideo(t, plugin, model, tc.body)
				require.ErrorContains(t, err, tc.wantError)
			})
		}
		_, err := callJSON(t, plugin, []string{"protocols", "openai_video", "decodeRequest"}, map[string]any{
			"model": model, "upstreamModel": model,
			"body": map[string]any{"kind": "multipart", "fields": map[string]any{"prompt": []any{"p"}, "resolution": []any{"480P"}, "seconds": []any{"2"}},
				"files": []any{map[string]any{"ref": "request_file:input_reference", "field": "input_reference", "filename": "a.png", "mimeType": "image/png", "size": 1}}},
		})
		require.ErrorContains(t, err, "file inputs are not supported by this upstream")
	})

	t.Run("the channel's price keys", func(t *testing.T) {
		models := map[string]any{
			model: map[string]any{"keys": []any{"480P", "720P", "1080P"}, "max_duration": 10},
			// A model priced per video whose upstream answers 400 "An
			// explicit video duration is required." without one.
			"per-video-model": map[string]any{"keys": []any{"DEFAULT"}, "duration_required": true},
		}
		for _, tc := range []struct {
			name, model, wantError string
			body                   map[string]any
		}{
			{"a model the channel does not price", "other-video-model", "model other-video-model has no price keys on this channel", map[string]any{"prompt": "p", "resolution": "480P", "duration": 2}},
			{"resolution without a rate", model, "has no price for resolution 2K; it has 480P, 720P, 1080P", map[string]any{"prompt": "p", "resolution": "2K", "seconds": 2}},
			{"no resolution on a model with several rates", model, "resolution is required: one of 480P, 720P, 1080P", map[string]any{"prompt": "p", "seconds": 2}},
			{"a duration over the model's longest", model, "duration must not exceed 10 seconds for model " + model, map[string]any{"prompt": "p", "resolution": "480P", "duration": 11}},
			{"image input", model, "field input_reference is not supported by this upstream", map[string]any{"prompt": "p", "resolution": "480P", "seconds": 2, "input_reference": "https://example.com/a.png"}},
			{"size instead of resolution", model, "field size is not supported by this upstream", map[string]any{"prompt": "p", "size": "1280x720", "seconds": 2}},
			{"no duration where the model requires one", "per-video-model", "duration is required for model per-video-model", map[string]any{"prompt": "p"}},
		} {
			t.Run(tc.name, func(t *testing.T) {
				tc.body["model"] = tc.model
				_, _, err := planVideo(t, plugin, tc.model, tc.body, models)
				require.ErrorContains(t, err, tc.wantError)
			})
		}

		_, facts, err := planVideo(t, plugin, "per-video-model", map[string]any{"model": "per-video-model", "prompt": "p", "duration": 5}, models)
		require.NoError(t, err)
		assert.Equal(t, videoFacts(5, "NONE", "NONE", "NONE"), facts)
	})

	t.Run("a duration_seconds that is not a plain decimal settles on the requested duration", func(t *testing.T) {
		driver := syncVideoDriver(model, model, map[string]any{"model": model, "prompt": "p", "resolution": "480P", "duration": 2}, syncVideoModels)
		for _, reported := range []any{"0x10", "1e3", " ", "-2", "2.5s"} {
			body := map[string]any{"id": "job", "status": "completed", "videos": []any{map[string]any{"url": "https://objects.upstream.example/a.mp4", "duration_seconds": reported}}}
			parsed, err := callJSON(t, plugin, []string{"parseSubmitResponse"}, driver, map[string]any{"statusCode": 200, "headers": map[string]any{}, "body": body})
			require.NoError(t, err)
			assert.Equal(t, float64(2), parsed["taskData"].(map[string]any)["seconds"], reported)
		}
	})

	t.Run("an answer without a finished video is a failed task, never an error", func(t *testing.T) {
		driver := syncVideoDriver(model, model, map[string]any{"model": model, "prompt": "p", "resolution": "480P", "duration": 2}, syncVideoModels)
		for _, tc := range []struct {
			body       map[string]any
			wantReason string
		}{
			{map[string]any{"id": "job-1", "status": "processing"}, "the upstream returned no finished video"},
			{map[string]any{"id": "job-2", "status": "completed", "videos": []any{}}, "the upstream returned no finished video"},
			{map[string]any{"id": "job-3", "status": "failed", "error": map[string]any{"message": "prompt rejected"}}, "prompt rejected"},
			{map[string]any{"id": "job-4", "status": "failed", "error": map[string]any{"message": "fetch https://objects.upstream.example/in.png failed at API.Upstream.Example"}}, "fetch [link removed] failed at [upstream]"},
		} {
			parsed, err := callJSON(t, plugin, []string{"parseSubmitResponse"}, driver, map[string]any{"statusCode": 200, "headers": map[string]any{}, "body": tc.body})
			require.NoError(t, err, "a parse error would retry the generation on another channel")
			immediate := parsed["immediate"].(map[string]any)
			assert.Equal(t, "FAILURE", immediate["status"])
			assert.Equal(t, tc.wantReason, immediate["reason"], "the failure reason carries no upstream address")
			assert.Equal(t, tc.body["id"], parsed["taskId"])
			assert.NotContains(t, parsed, "state")
		}
	})
}

// TestOpenAISyncVideoChannelModelTable reads each model's price keys from the
// channel's Models setting, which an administrator's script writes through
// the channel API; the plugin file is never edited.
func TestOpenAISyncVideoChannelModelTable(t *testing.T) {
	plugin := loadSyncVideoPlugin(t, syncVideoSource(t))

	t.Run("the setting is a channel config field", func(t *testing.T) {
		models := `{"models":{"video-a":{"keys":["480P","720P+AUDIO"],"members":{"AUDIO":"generate_audio=true"},"duration_required":true,"max_duration":10}}}`
		saved, err := plugin.ValidateChannelConfig(json.RawMessage(models))
		require.NoError(t, err)
		assert.JSONEq(t, models, string(saved))
		_, err = plugin.ValidateChannelConfig(json.RawMessage(`{"models":["video-a"]}`))
		require.Error(t, err)
	})

	t.Run("a resolution and an option a request member selects", func(t *testing.T) {
		models := map[string]any{"video-av": map[string]any{"keys": []any{"720p", "720P+audio", "1080P"}, "members": map[string]any{"audio": "generate_audio=true"}}}
		body, facts, err := planVideo(t, plugin, "video-av", map[string]any{"model": "video-av", "prompt": "p", "resolution": "720P", "duration": 4, "generate_audio": true}, models)
		require.NoError(t, err)
		assert.Equal(t, map[string]any{"model": "video-av", "prompt": "p", "resolution": "720P", "duration": float64(4), "generate_audio": true}, body, "the member reaches the upstream")
		assert.Equal(t, videoFacts(4, "720P", "NONE", "AUDIO"), facts)

		body, facts, err = planVideo(t, plugin, "video-av", map[string]any{"model": "video-av", "prompt": "p", "resolution": "720P", "duration": 4, "generate_audio": false}, models)
		require.NoError(t, err)
		assert.Equal(t, false, body["generate_audio"])
		assert.Equal(t, videoFacts(4, "720P", "NONE", "NONE"), facts)

		_, _, err = planVideo(t, plugin, "video-av", map[string]any{"model": "video-av", "prompt": "p", "resolution": "720P", "duration": 4, "generate_audio": "sometimes"}, models)
		require.ErrorContains(t, err, "generate_audio sometimes has no price for model video-av: use true")
		_, _, err = planVideo(t, plugin, "video-av", map[string]any{"model": "video-av", "prompt": "p", "resolution": "1080P", "duration": 4, "generate_audio": true}, models)
		require.ErrorContains(t, err, "model video-av has no price for 1080P+AUDIO; it has 720P, 720P+AUDIO, 1080P")
	})

	t.Run("a price per request keyed by tier", func(t *testing.T) {
		models := map[string]any{"video-job": map[string]any{
			"keys":    []any{"pro+job", "std+job"},
			"members": map[string]any{"PRO": "mode=pro", "STD": "mode=std", "JOB": "task_type=job"},
		}}
		_, facts, err := planVideo(t, plugin, "video-job", map[string]any{"model": "video-job", "prompt": "p", "mode": "Pro", "task_type": "job", "resolution": "1080P"}, models)
		require.NoError(t, err)
		assert.Equal(t, videoFacts(3600, "NONE", "PRO", "JOB"), facts, "a model whose keys name no resolution forwards it unpriced and reserves the host's longest duration")
		_, facts, err = planVideo(t, plugin, "video-job", map[string]any{"model": "video-job", "prompt": "p", "mode": "std", "task_type": "job", "duration": 5}, models)
		require.NoError(t, err)
		assert.Equal(t, videoFacts(5, "NONE", "STD", "JOB"), facts)

		_, _, err = planVideo(t, plugin, "video-job", map[string]any{"model": "video-job", "prompt": "p", "mode": "pro"}, models)
		require.ErrorContains(t, err, "model video-job has no price for PRO; it has PRO+JOB, STD+JOB")
		_, _, err = planVideo(t, plugin, "video-job", map[string]any{"model": "video-job", "prompt": "p", "mode": "turbo", "task_type": "job"}, models)
		require.ErrorContains(t, err, "mode turbo has no price for model video-job: use pro or std")
	})

	t.Run("text to video needs no member", func(t *testing.T) {
		models := map[string]any{"video-t2v": map[string]any{"keys": []any{"720P+TEXT_TO_VIDEO"}, "max_duration": 8}}
		body, facts, err := planVideo(t, plugin, "video-t2v", map[string]any{"model": "video-t2v", "prompt": "p"}, models)
		require.NoError(t, err, "a model with one resolution needs none in the request")
		assert.Equal(t, map[string]any{"model": "video-t2v", "prompt": "p", "resolution": "720P"}, body, "a request without a duration reaches the upstream without one")
		assert.Equal(t, videoFacts(8, "720P", "NONE", "TEXT_TO_VIDEO"), facts, "and reserves the model's longest duration")
	})

	t.Run("a mapped model reads the client model's keys", func(t *testing.T) {
		decoded, err := decodeVideo(t, plugin, "client-video", map[string]any{"model": "client-video", "prompt": "p", "duration": 3})
		require.NoError(t, err)
		driver := syncVideoDriver("client-video", "vendor/video-1", decoded["requestBody"].(map[string]any), map[string]any{"client-video": map[string]any{"keys": []any{"DEFAULT"}}})
		descriptor, err := callJSON(t, plugin, []string{"buildSubmitRequest"}, driver)
		require.NoError(t, err)
		assert.Equal(t, "vendor/video-1", descriptor["body"].(map[string]any)["model"])
	})

	for _, tc := range []struct {
		name, wantError string
		entry           any
	}{
		{"an option without its member", "price key 720P+AUDIO needs the request member that selects AUDIO in members", map[string]any{"keys": []any{"720P+AUDIO"}}},
		{"a tier without its member", "price key PRO needs the request member that selects PRO in members", map[string]any{"keys": []any{"PRO"}}},
		{"a key a text request shares", "lists both 720P and 720P+TEXT_TO_VIDEO", map[string]any{"keys": []any{"720P", "720P+TEXT_TO_VIDEO"}}},
		{"an unknown part", "8K is not a resolution, tier or option this plugin prices", map[string]any{"keys": []any{"8K"}}},
		{"two resolutions", "price key 720P+1080P names two parts of one kind", map[string]any{"keys": []any{"720P+1080P"}}},
		{"a key twice", "lists price key 720P twice", map[string]any{"keys": []any{"720p", "720P"}}},
		{"no keys", "keys must list 1 to 256 price keys", map[string]any{"keys": []any{}}},
		{"an unknown setting", "has unknown setting price", map[string]any{"keys": []any{"480P"}, "price": 1}},
		{"a member that is not a part", "members: 480P is not a tier or option", map[string]any{"keys": []any{"480P"}, "members": map[string]any{"480P": "resolution=480p"}}},
		{"a member without a value", "member of AUDIO must read name=value, name=* or name!=value", map[string]any{"keys": []any{"480P+AUDIO"}, "members": map[string]any{"AUDIO": "generate_audio"}}},
		{"a member the plugin reads itself", "member of PRO cannot be duration", map[string]any{"keys": []any{"PRO"}, "members": map[string]any{"PRO": "duration=10"}}},
		{"a longest duration over the host cap", "max_duration must be a number of seconds between 0 and 3600", map[string]any{"keys": []any{"480P"}, "max_duration": 3601}},
		{"a duration rule that is not a boolean", "duration_required must be a boolean", map[string]any{"keys": []any{"480P"}, "duration_required": "yes"}},
		{"an entry that is not an object", "video-x price keys must be an object", []any{"480P"}},
	} {
		t.Run("rejects "+tc.name, func(t *testing.T) {
			_, _, err := planVideo(t, plugin, "video-x", map[string]any{"model": "video-x", "prompt": "p", "resolution": "480P", "duration": 2}, map[string]any{"video-x": tc.entry})
			require.ErrorContains(t, err, tc.wantError)
		})
	}

	t.Run("an added model takes the plugin's usage schema", func(t *testing.T) {
		registry := jsplugin.NewRegistry()
		_, err := registry.RegisterFactory(syncVideoSource(t), jsplugin.Options{Key: syncVideoKey})
		require.NoError(t, err)
		registry.SetAddedModels(map[string][]string{syncVideoKey: {"vendor-video-1"}})
		binding, claimed := registry.Generation().LookupEndpoint("POST", "/v1/videos", "vendor-video-1")
		require.True(t, claimed)
		assert.Equal(t, syncVideoKey, binding.Plugin.Meta.Key)
		schema, _ := binding.Plugin.Meta.UsageForModels("vendor-video-1")
		assert.Equal(t, binding.Plugin.Meta.UsageSchema, schema)
	})

	t.Run("rejects a submitIdempotent that is not a boolean", func(t *testing.T) {
		source := syncVideoSource(t)
		require.Contains(t, source, "submitIdempotent: false,")
		_, err := jsplugin.NewRegistry().RegisterFactory(strings.Replace(source, "submitIdempotent: false,", `submitIdempotent: "false",`, 1), jsplugin.Options{Key: syncVideoKey})
		require.ErrorContains(t, err, "submitIdempotent must be a boolean")
	})
}

// TestOpenAISyncVideoPriceShapes saves the task expression of each price
// shape an administrator writes for this plugin's facts and checks what it
// charges, in USD before the group ratio.
func TestOpenAISyncVideoPriceShapes(t *testing.T) {
	plugin := loadSyncVideoPlugin(t, syncVideoSource(t))
	for _, tc := range []struct {
		name, expression string
		facts            map[string]any
		wantUSD          float64
		wantTier         string
	}{
		{
			name:       "per second by resolution",
			expression: `u("resolution") == "480P" ? tier("480P", u("seconds") * 0.017) : u("resolution") == "720P" ? tier("720P", u("seconds") * 0.034) : tier("1080P", u("seconds") * 0.068)`,
			facts:      videoFacts(2.041666666666666667, "480P", "NONE", "NONE"),
			wantUSD:    2.041666666666666667 * 0.017, wantTier: "480P",
		},
		{
			name:       "per second by resolution and audio",
			expression: `u("resolution") == "720P" && u("modifier") == "AUDIO" ? tier("720P+audio", u("seconds") * 0.05) : u("resolution") == "720P" ? tier("720P", u("seconds") * 0.034) : tier("1080P", u("seconds") * 0.068)`,
			facts:      videoFacts(4, "720P", "NONE", "AUDIO"),
			wantUSD:    4 * 0.05, wantTier: "720P+audio",
		},
		{
			name:       "per video",
			expression: `tier("default", u("videos") * 0.25)`,
			facts:      videoFacts(5, "NONE", "NONE", "NONE"),
			wantUSD:    0.25, wantTier: "default",
		},
		{
			name:       "per video keyed by tier",
			expression: `u("tier") == "PRO" && u("modifier") == "JOB" ? tier("pro+job", u("videos") * 0.5) : tier("std+job", u("videos") * 0.25)`,
			facts:      videoFacts(3600, "NONE", "PRO", "JOB"),
			wantUSD:    0.5, wantTier: "pro+job",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			require.NoError(t, billing_setting.SmokeTestTaskExpr(tc.expression, plugin.Meta.UsageSchema))
			usd, trace, err := billingexpr.RunExprWithRequest(tc.expression, billingexpr.TokenParams{}, billingexpr.RequestInput{Usage: tc.facts})
			require.NoError(t, err)
			assert.InDelta(t, tc.wantUSD, usd, 1e-12)
			assert.Equal(t, tc.wantTier, trace.MatchedTier)
		})
	}
}
