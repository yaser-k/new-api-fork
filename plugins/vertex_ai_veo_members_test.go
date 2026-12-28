package plugins_test

import (
	"maps"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/pkg/jsplugin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	veoFrame      = "iVBORw0KGgoAAAAB"
	veoOtherFrame = "iVBORw0KGgoAAAAC"
	veoFrameURL   = "data:image/png;base64," + veoFrame
)

// veoEntry is one way a client's request reaches the plugin.
type veoEntry struct{ protocol, body string }

var (
	veoJSON      = veoEntry{"openai_video", "json"}
	veoMultipart = veoEntry{"openai_video", "multipart"}
	veoResponses = veoEntry{"openai_responses", "json"}
)

// veoRequest is a request as the plugin sends it upstream, with the facts the
// customer is charged for.
type veoRequest struct {
	Parameters map[string]any
	Image      any
	Facts      map[string]any
}

// submitVeo runs a client's members through the entry's decoder, the request
// hook and the usage hook, as a submission does. A multipart file field is a
// member named "file:" and the field's name.
func submitVeo(t *testing.T, entry veoEntry, upstreamModel string, members map[string]any) (veoRequest, error) {
	t.Helper()
	plugin := loadVertexAIPlugin(t)
	const model = "client-video"
	value := map[string]any{"model": model, "prompt": "waves"}
	if entry.protocol == "openai_responses" {
		value = map[string]any{"model": model, "input": "waves"}
	}
	maps.Copy(value, members)
	body, files := map[string]any{"kind": "json", "value": value}, []any{}
	if entry.body == "multipart" {
		fields := map[string]any{}
		for name, member := range value {
			if field, file := strings.CutPrefix(name, "file:"); file {
				files = append(files, map[string]any{"ref": "request_file:" + field, "field": field, "filename": "frame.png", "mimeType": member, "size": 12})
				continue
			}
			text, ok := member.(string)
			if !ok {
				encoded, err := common.Marshal(member)
				require.NoError(t, err)
				text = string(encoded)
			}
			fields[name] = []any{text}
		}
		body = map[string]any{"kind": "multipart", "fields": fields, "files": files}
	}
	decoded, err := plugin.Engine.CallPath(t.Context(), "protocols", []string{entry.protocol, "decodeRequest"}, map[string]any{"model": model, "body": body})
	if err != nil {
		return veoRequest{}, err
	}
	submission := map[string]any{
		"requestBody": decodePluginValue(t, decoded)["requestBody"], "files": files, "model": model, "upstreamModel": upstreamModel, "baseUrl": "https://gateway.example",
		"authHeader": "Bearer token", "auth": map[string]any{"authHeader": "Bearer token", "projectId": "project"},
	}
	built, err := plugin.Engine.Call(t.Context(), "buildSubmitRequest", submission)
	if err != nil {
		return veoRequest{}, err
	}
	facts, err := plugin.Engine.Call(t.Context(), "extractUsage", submission)
	if err != nil {
		return veoRequest{}, err
	}
	request := veoRequest{Facts: decodePluginValue(t, facts)}
	upstream := decodePluginValue(t, built)["body"].(map[string]any)
	if instances, veo := upstream["instances"].([]any); veo {
		request.Parameters, _ = upstream["parameters"].(map[string]any)
		request.Image = instances[0].(map[string]any)["image"]
	}
	return request, nil
}

// Every member a client gives for Veo on the shared entries is either in the
// upstream request, with the usage facts saying the same, or refused by name.
func TestVertexAIVeoMembers(t *testing.T) {
	const veo = "veo-3.1-generate-preview"
	video, every := []veoEntry{veoJSON, veoMultipart}, []veoEntry{veoJSON, veoMultipart, veoResponses}
	object := func(name string, value any) map[string]any { return map[string]any{name: value} }

	for _, tc := range []struct {
		name    string
		entries []veoEntry
		members map[string]any
		refusal []string // every text the refusal holds
	}{
		{"an unknown member", video, map[string]any{"quality": "high"}, []string{"quality"}},
		{"an unknown member without a value", []veoEntry{veoJSON}, map[string]any{"seed": nil}, []string{"seed"}},
		{"two resolutions", every, map[string]any{"resolution": "1080p", "metadata": object("resolution", "720p")}, []string{"resolution", "metadata.resolution"}},
		{"two audio choices", every, map[string]any{"generate_audio": false, "metadata": object("generateAudio", true)}, []string{"generate_audio", "metadata.generateAudio"}},
		{"two durations", every, map[string]any{"seconds": "4", "duration": 8}, []string{"seconds", "duration"}},
		{"a duration and another in metadata", every, map[string]any{"seconds": "4", "metadata": object("durationSeconds", 8)}, []string{"seconds", "metadata.durationSeconds"}},
		{"two first frames", every, map[string]any{"input_reference": veoFrameURL, "image": veoOtherFrame}, []string{"input_reference", "image"}},
		{"a frame and another in images", []veoEntry{veoJSON, veoResponses}, map[string]any{"input_reference": veoFrame, "images": []any{veoOtherFrame}}, []string{"input_reference", "images"}},
		{"a file and a string", []veoEntry{veoMultipart}, map[string]any{"file:input_reference": "image/png", "image": veoFrame}, []string{"input_reference", "image"}},
		{"a frame and another inside the input", []veoEntry{veoResponses}, map[string]any{"image": veoOtherFrame, "input": []any{map[string]any{"type": "input_image", "image_url": veoFrameURL}}}, []string{"image", "input"}},
		{"several images", []veoEntry{veoJSON, veoResponses}, map[string]any{"images": []any{veoFrame, veoOtherFrame}}, []string{"images"}},
		{"a resolution of another kind", every, map[string]any{"resolution": "480p"}, []string{"resolution"}},
		{"a number for the resolution", []veoEntry{veoJSON, veoResponses}, map[string]any{"resolution": 720}, []string{"resolution"}},
		{"a metadata resolution of another kind", every, map[string]any{"metadata": object("resolution", "480p")}, []string{"resolution"}},
		{"a text for the audio choice", []veoEntry{veoJSON, veoResponses}, map[string]any{"generate_audio": "false"}, []string{"generate_audio"}},
		{"another text for the audio choice", []veoEntry{veoMultipart}, map[string]any{"generate_audio": "no"}, []string{"generate_audio"}},
		{"a metadata text for the audio choice", every, map[string]any{"metadata": object("generateAudio", "false")}, []string{"metadata.generateAudio"}},
		{"a metadata duration Veo does not have", every, map[string]any{"metadata": object("durationSeconds", 5)}, []string{"durationSeconds"}},
		{"an address for the first frame", every, map[string]any{"input_reference": "https://example.com/frame.png"}, []string{"data URL or base64"}},
		{"an object for the first frame", []veoEntry{veoJSON, veoResponses}, map[string]any{"input_reference": object("image_url", veoFrameURL)}, []string{"data URL or base64"}},
		{"a first frame of another type", every, map[string]any{"image": "data:image/gif;base64,R0lGODlh"}, []string{"image/jpeg or image/png"}},
		{"a text for metadata", []veoEntry{veoJSON}, map[string]any{"metadata": "720p"}, []string{"metadata"}},
	} {
		for _, entry := range tc.entries {
			t.Run("refuses/"+tc.name+"/"+entry.protocol+" "+entry.body, func(t *testing.T) {
				_, err := submitVeo(t, entry, veo, tc.members)
				require.Error(t, err)
				for _, text := range tc.refusal {
					assert.ErrorContains(t, err, text)
				}
			})
		}
	}

	frame := map[string]any{"bytesBase64Encoded": veoFrame, "mimeType": "image/png"}
	for _, tc := range []struct {
		name       string
		entries    []veoEntry
		members    map[string]any
		parameters map[string]any
		image      any
		facts      map[string]any // over 8 seconds, 720p, with audio
	}{
		{name: "nothing", entries: every},
		{name: "the members of the official library", entries: video, members: map[string]any{"seconds": "4", "size": "720x1280"},
			parameters: map[string]any{"durationSeconds": 4, "resolution": "720p", "aspectRatio": "9:16"}, facts: map[string]any{"seconds": 4}},
		{name: "resolution", entries: every, members: map[string]any{"resolution": "1080P"}, parameters: map[string]any{"resolution": "1080p"}, facts: map[string]any{"resolution": "1080p"}},
		{name: "metadata.resolution", entries: every, members: map[string]any{"metadata": object("resolution", "4K")}, parameters: map[string]any{"resolution": "4k"}, facts: map[string]any{"resolution": "4k"}},
		{name: "one resolution twice", entries: every, members: map[string]any{"resolution": "1080p", "metadata": object("resolution", "1080P")}, parameters: map[string]any{"resolution": "1080p"}, facts: map[string]any{"resolution": "1080p"}},
		{name: "a resolution beside a size", entries: every, members: map[string]any{"resolution": "1080p", "size": "720x1280"},
			parameters: map[string]any{"resolution": "1080p", "aspectRatio": "9:16"}, facts: map[string]any{"resolution": "1080p"}},
		{name: "generate_audio", entries: every, members: map[string]any{"generate_audio": false}, parameters: map[string]any{"generateAudio": false}, facts: map[string]any{"generate_audio": false}},
		{name: "generate_audio on", entries: every, members: map[string]any{"generate_audio": true}, parameters: map[string]any{"generateAudio": true}},
		{name: "metadata.generateAudio", entries: every, members: map[string]any{"metadata": object("generateAudio", false)}, parameters: map[string]any{"generateAudio": false}, facts: map[string]any{"generate_audio": false}},
		{name: "one audio choice twice", entries: every, members: map[string]any{"generate_audio": false, "metadata": object("generateAudio", false)}, parameters: map[string]any{"generateAudio": false}, facts: map[string]any{"generate_audio": false}},
		{name: "duration", entries: every, members: map[string]any{"duration": 6}, parameters: map[string]any{"durationSeconds": 6}, facts: map[string]any{"seconds": 6}},
		{name: "metadata.durationSeconds", entries: every, members: map[string]any{"metadata": object("durationSeconds", 4)}, parameters: map[string]any{"durationSeconds": 4}, facts: map[string]any{"seconds": 4}},
		{name: "one duration in three forms", entries: every, members: map[string]any{"seconds": "6", "duration": 6, "metadata": object("durationSeconds", 6)}, parameters: map[string]any{"durationSeconds": 6}, facts: map[string]any{"seconds": 6}},
		{name: "input_reference as a data URL", entries: every, members: map[string]any{"input_reference": veoFrameURL}, image: frame},
		{name: "input_reference as base64", entries: every, members: map[string]any{"input_reference": veoFrame}, image: frame},
		{name: "image", entries: every, members: map[string]any{"image": veoFrameURL}, image: frame},
		{name: "one first frame in two forms", entries: every, members: map[string]any{"input_reference": veoFrameURL, "image": veoFrame}, image: frame},
		{name: "images", entries: []veoEntry{veoJSON, veoResponses}, members: map[string]any{"images": []any{veoFrame}, "image": veoFrame}, image: frame},
		{name: "one first frame in a member and the input", entries: []veoEntry{veoResponses}, members: map[string]any{"image": veoFrame, "input": []any{map[string]any{"type": "input_image", "image_url": veoFrameURL}}}, image: frame},
		{name: "a file", entries: []veoEntry{veoMultipart}, members: map[string]any{"file:input_reference": "image/png", "generate_audio": false},
			parameters: map[string]any{"generateAudio": false}, facts: map[string]any{"generate_audio": false},
			image: map[string]any{"bytesBase64Encoded": map[string]any{"__fileRef": "request_file:input_reference", "encoding": "base64", "maxBytes": float64(20971520)}, "mimeType": "image/png"}},
		{name: "empty and null members", entries: []veoEntry{veoJSON, veoResponses}, members: map[string]any{"resolution": "", "generate_audio": nil, "input_reference": nil, "image": ""}},
		{name: "a parameter of the upstream", entries: every, members: map[string]any{"metadata": object("negativePrompt", "rain")}, parameters: map[string]any{"negativePrompt": "rain"}},
	} {
		for _, entry := range tc.entries {
			t.Run("sends/"+tc.name+"/"+entry.protocol+" "+entry.body, func(t *testing.T) {
				sent, err := submitVeo(t, entry, veo, tc.members)
				require.NoError(t, err)
				want := map[string]any{"seconds": 8, "resolution": "720p", "generate_audio": true}
				maps.Copy(want, tc.facts)
				parameters := map[string]any{"sampleCount": 1}
				maps.Copy(parameters, tc.parameters)
				assert.Equal(t, decodePluginValue(t, parameters), sent.Parameters)
				assert.Equal(t, decodePluginValue(t, want), sent.Facts)
				assert.Equal(t, tc.image, sent.Image)
			})
		}
	}
}

// Gemini Omni and the plugin's own route take what they took before.
func TestVertexAIVeoMembersLeaveTheRestAlone(t *testing.T) {
	const omni = "gemini-omni-1.2-flash"
	for _, entry := range []veoEntry{veoJSON, veoMultipart} {
		sent, err := submitVeo(t, entry, omni, map[string]any{"seconds": "4", "resolution": "1080p", "quality": "high", "generate_audio": "no", "metadata": map[string]any{"resolution": "720p"}})
		require.NoError(t, err, entry)
		assert.Equal(t, map[string]any{"input_tokens": float64(0), "output_tokens": float64(0), "video_tokens": float64(4 * 8688)}, sent.Facts)
	}

	plugin := loadVertexAIPlugin(t)
	decoded, err := plugin.CallRouteDecode(t.Context(), 0, "modelMethod", jsplugin.RouteRequestContext{
		Method: http.MethodPost, Params: map[string]string{"model": "veo-3.0-generate-001:predictLongRunning"},
		Body: map[string]any{"kind": "json", "value": map[string]any{
			"instances":  []any{map[string]any{"prompt": "waves", "image": map[string]any{"bytesBase64Encoded": veoFrame, "mimeType": "image/png"}}},
			"parameters": map[string]any{"durationSeconds": 6, "resolution": "1080P", "generateAudio": "false", "seed": 7}, "seed": 7,
		}},
	})
	require.NoError(t, err)
	submission := map[string]any{"requestBody": decoded.Result["requestBody"], "model": "veo-3.0-generate-001", "upstreamModel": "veo-3.0-generate-001", "baseUrl": "https://gateway.example", "auth": map[string]any{"projectId": "project"}}
	built, err := plugin.Engine.Call(t.Context(), "buildSubmitRequest", submission)
	require.NoError(t, err)
	assert.Equal(t, map[string]any{"durationSeconds": float64(6), "resolution": "1080p", "generateAudio": "false", "seed": float64(7), "sampleCount": float64(1)},
		decodePluginValue(t, built)["body"].(map[string]any)["parameters"])
	facts, err := plugin.Engine.Call(t.Context(), "extractUsage", submission)
	require.NoError(t, err)
	assert.Equal(t, map[string]any{"seconds": float64(6), "resolution": "1080p", "generate_audio": true}, decodePluginValue(t, facts))
}

// A generation is billable work: only an answer that certainly started none is
// tried again elsewhere.
func TestVertexAISaysWhenARepeatIsSafe(t *testing.T) {
	meta := loadVertexAIPlugin(t).Meta
	require.NotNil(t, meta.SubmitIdempotent)
	assert.False(t, *meta.SubmitIdempotent)
	assert.Equal(t, []int{http.StatusInternalServerError, http.StatusServiceUnavailable}, slices.Sorted(slices.Values(meta.SubmitRetryStatuses)))
}
