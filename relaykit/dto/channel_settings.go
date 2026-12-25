package dto

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/url"
	"slices"
	"strings"
	"sync"

	"github.com/MoeForge/moego/regexp"
	kitutil "github.com/QuantumNous/new-api/relaykit/relayconvert/kitutil"
	"github.com/QuantumNous/new-api/relaykit/types"
)

type ChannelSettings struct {
	TaskPluginKey             string `json:"task_plugin_key,omitempty"`
	ForceFormat               bool   `json:"force_format,omitempty"`
	ThinkingToContent         bool   `json:"thinking_to_content,omitempty"`
	Proxy                     string `json:"proxy"`
	PassThroughBodyEnabled    bool   `json:"pass_through_body_enabled,omitempty"`
	ResponsesWebSocketEnabled bool   `json:"responses_websocket_enabled,omitempty"`
	SystemPrompt              string `json:"system_prompt,omitempty"`
	SystemPromptOverride      bool   `json:"system_prompt_override,omitempty"`
	// TaskExtendPluginKeys lists the task plugins a New API channel (type 60)
	// is extended with. The upstream gateway may host many plugins, so the
	// channel serves every listed plugin's models while the request still pins
	// the executing plugin. TaskPluginKey remains the single type-61 binding
	// and stays valid on a New API channel as well.
	TaskExtendPluginKeys []string `json:"task_extend_plugin_keys,omitempty"`
	// HTTPProtocol controls outbound HTTP version negotiation for this channel.
	// Accepted values: "", "auto" (default), "http1".
	HTTPProtocol string `json:"http_protocol,omitempty"`
	// HTTP2ConnectionShards spreads HTTP/2 traffic across N independent transports
	// (1-8). Zero/unset means 1. Ignored when HTTPProtocol is "http1".
	HTTP2ConnectionShards int `json:"http2_connection_shards,omitempty"`
	// TLSInsecureSkipVerify accepts upstream certificates that fail
	// verification, such as self-signed ones, for this channel only.
	TLSInsecureSkipVerify bool `json:"tls_insecure_skip_verify,omitempty"`
	// NoChargeEmptyFailure refunds a stream the upstream ends without sending
	// a single event, for upstreams that do not bill such failures. Off keeps
	// charging the estimate.
	NoChargeEmptyFailure bool `json:"no_charge_empty_failure,omitempty"`
	// RequestPlugins lists the request plugin instances the channel binds,
	// by instance id, in run order.
	RequestPlugins []string `json:"request_plugins,omitempty"`
}

// BindsTaskPlugin reports whether the channel is bound to the task plugin,
// either through the single binding or the New API extension list.
func (s ChannelSettings) BindsTaskPlugin(key string) bool {
	if key == "" {
		return false
	}
	return s.TaskPluginKey == key || slices.Contains(s.TaskExtendPluginKeys, key)
}

// TaskPluginBindings returns the sorted, de-duplicated set of task plugins the
// channel binds through either field, so callers can compare bindings as a set.
func (s ChannelSettings) TaskPluginBindings() []string {
	bindings := make([]string, 0, len(s.TaskExtendPluginKeys)+1)
	if s.TaskPluginKey != "" {
		bindings = append(bindings, s.TaskPluginKey)
	}
	for _, key := range s.TaskExtendPluginKeys {
		if key != "" && !slices.Contains(bindings, key) {
			bindings = append(bindings, key)
		}
	}
	slices.Sort(bindings)
	return bindings
}

const (
	HTTPProtocolAuto         = "auto"
	HTTPProtocolHTTP1        = "http1"
	MaxHTTP2ConnectionShards = 8
)

// ValidateHTTPTransport validates save-time HTTP transport channel settings.
func (s *ChannelSettings) ValidateHTTPTransport() error {
	if s == nil {
		return nil
	}
	protocol := strings.ToLower(strings.TrimSpace(s.HTTPProtocol))
	switch protocol {
	case "", HTTPProtocolAuto, HTTPProtocolHTTP1:
	default:
		return fmt.Errorf("invalid http_protocol: %s", s.HTTPProtocol)
	}
	if s.HTTP2ConnectionShards < 0 || s.HTTP2ConnectionShards > MaxHTTP2ConnectionShards {
		return fmt.Errorf("invalid http2_connection_shards: %d", s.HTTP2ConnectionShards)
	}
	if protocol == HTTPProtocolHTTP1 && s.HTTP2ConnectionShards > 1 {
		return fmt.Errorf("http2_connection_shards must be 1 when http_protocol is http1")
	}
	return nil
}

type VertexKeyType string

const (
	VertexKeyTypeJSON   VertexKeyType = "json"
	VertexKeyTypeAPIKey VertexKeyType = "api_key"
)

type AwsKeyType string

const (
	AwsKeyTypeAKSK   AwsKeyType = "ak_sk" // 默认
	AwsKeyTypeApiKey AwsKeyType = "api_key"
)

type AwsApiType string

const (
	AwsApiTypeInvokeModel AwsApiType = "invoke_model"
	AwsApiTypeMantle      AwsApiType = "mantle"
)

type ChannelOtherSettings struct {
	AzureResponsesVersion                 string                `json:"azure_responses_version,omitempty"`
	VertexKeyType                         VertexKeyType         `json:"vertex_key_type,omitempty"`    // "json" or "api_key"
	VertexProjectID                       string                `json:"vertex_project_id,omitempty"`  // 仅当 vertex_key_type=api_key 时使用；JSON 模式下从 service account 解析
	VertexAPIVersion                      string                `json:"vertex_api_version,omitempty"` // Google 模型（Gemini、Imagen）请求路径版本："v1"（默认）或 "v1beta1"
	OpenRouterEnterprise                  *bool                 `json:"openrouter_enterprise,omitempty"`
	ClaudeBetaQuery                       bool                  `json:"claude_beta_query,omitempty"`          // Claude 渠道是否强制追加 ?beta=true
	AllowServiceTier                      bool                  `json:"allow_service_tier,omitempty"`         // 是否允许 service_tier 透传（默认过滤以避免额外计费）
	AllowInferenceGeo                     bool                  `json:"allow_inference_geo,omitempty"`        // 是否允许 inference_geo 透传（仅 Claude，默认过滤以满足数据驻留合规
	AllowSpeed                            bool                  `json:"allow_speed,omitempty"`                // 是否允许 speed 透传（仅 Claude，默认过滤以避免意外切换推理速度模式）
	AllowSafetyIdentifier                 bool                  `json:"allow_safety_identifier,omitempty"`    // 是否允许 safety_identifier 透传（默认过滤以保护用户隐私）
	UpstreamEndUserIDField                string                `json:"upstream_end_user_id_field,omitempty"` // request field that carries an opaque id of the requesting user; empty sends none
	DisableStore                          bool                  `json:"disable_store,omitempty"`              // 是否禁用 store 透传（默认允许透传，禁用后可能导致 Codex 无法使用）
	AllowIncludeObfuscation               bool                  `json:"allow_include_obfuscation,omitempty"`  // 是否允许 stream_options.include_obfuscation 透传（默认过滤以避免关闭流混淆保护）
	ResponseDropFields                    []string              `json:"response_drop_fields,omitempty"`       // JSON paths removed from Messages, Responses and Chat Completions answers forwarded as they came
	ToolCallTextTailStrip                 map[string][]string   `json:"tool_call_text_tail_strip,omitempty"`  // per upstream model, literals removed from the end of an answer's text when a tool call follows
	DisableTaskPollingSleep               bool                  `json:"disable_task_polling_sleep,omitempty"` // 是否跳过异步任务轮询间隔
	AwsKeyType                            AwsKeyType            `json:"aws_key_type,omitempty"`
	AwsApiType                            AwsApiType            `json:"aws_api_type,omitempty"`
	UpstreamModelUpdateCheckEnabled       bool                  `json:"upstream_model_update_check_enabled,omitempty"`        // 是否检测上游模型更新
	UpstreamModelUpdateAutoSyncEnabled    bool                  `json:"upstream_model_update_auto_sync_enabled,omitempty"`    // 是否自动同步上游模型更新
	UpstreamModelUpdateLastCheckTime      int64                 `json:"upstream_model_update_last_check_time,omitempty"`      // 上次检测时间
	UpstreamModelUpdateLastDetectedModels []string              `json:"upstream_model_update_last_detected_models,omitempty"` // 上次检测到的可加入模型
	UpstreamModelUpdateLastRemovedModels  []string              `json:"upstream_model_update_last_removed_models,omitempty"`  // 上次检测到的可删除模型
	UpstreamModelUpdateIgnoredModels      []string              `json:"upstream_model_update_ignored_models,omitempty"`       // 手动忽略的模型
	AdvancedCustom                        *AdvancedCustomConfig `json:"advanced_custom,omitempty"`
	// OllamaOpenAIChat routes Ollama chat completions to the OpenAI-compatible
	// /v1/chat/completions endpoint. When unset, chat completions keep using
	// the native /api/chat protocol.
	OllamaOpenAIChat bool `json:"ollama_openai_chat,omitempty"`
	// ToolLossPolicy is a channel-level opt-in for request-phase conversion
	// rejection. Empty follows the default allow policy. Accepted values:
	// "", "allow", "safe", "strict".
	ToolLossPolicy string `json:"tool_loss_policy,omitempty"`
	// PluginConfig is the config a type-61 channel gives its plugin, checked
	// against the plugin's meta.channelConfig when the channel is saved.
	PluginConfig json.RawMessage `json:"plugin_config,omitempty"`
	// PluginRoutes switches relay routes of a type-61 channel's plugin on or
	// off, keyed by route (see pluginkit.RelayRouteKey). Only entries that
	// differ from the route's default are kept.
	PluginRoutes map[string]bool `json:"plugin_routes,omitempty"`
	// InterruptedAnswer set to "error" treats an answer the upstream did not
	// finish as a failure rather than billing it: a stream the upstream cuts
	// after it began is billed nothing, and a buffered answer without a
	// finish reason or usage fails so that another channel can answer. Unset,
	// such answers are billed on the estimate.
	InterruptedAnswer InterruptedAnswerPolicy `json:"interrupted_answer,omitempty"`
	// UpstreamCostBilling charges a request what it cost at the upstream,
	// times the markup of its group, in place of the table charge: the cost
	// the upstream reports in the answer, or a stated share of the table
	// charge. Unset, every request is charged the table charge.
	UpstreamCostBilling *UpstreamCostBilling `json:"upstream_cost_billing,omitempty"`
}

// UpstreamCostBilling is the upstream_cost_billing channel setting. It knows
// a request's cost in one of two ways, and carries exactly one of them:
// Readers, for an upstream that reports with every answer what that request
// cost, or TableShare, for an upstream that reports none and sells at a fixed
// share of the table's prices.
type UpstreamCostBilling struct {
	// Markup multiplies the reported cost for a group MarkupByGroup does not
	// name: a finite number above 0. It may be left out when MarkupByGroup
	// names a group; a group with no markup is charged the table charge.
	Markup float64 `json:"markup,omitempty"`
	// MarkupByGroup gives the groups it names a markup of their own, each a
	// finite number above 0. A name is compared as it is written.
	MarkupByGroup map[string]float64 `json:"markup_by_group,omitempty"`
	// Readers say where an answer carries its cost. They are tried in order
	// on a buffered answer and on every data line of a stream.
	Readers []UpstreamCostReader `json:"readers,omitempty"`
	// TableShare makes the request's cost the table charge it would have at
	// a group ratio of 1, times this share: a finite number above 0. No
	// answer is read for a cost and no line of a stream is kept from the
	// client.
	TableShare float64 `json:"table_share,omitempty"`
	// Cap keeps the charge at or below the table charge.
	Cap bool `json:"cap,omitempty"`
	// ForwardEventTypes names event types of the upstream's own that a
	// Messages or Responses stream forwards although they are none of the
	// stream's format. While a setting with Readers is in force, an event of
	// any other type that the format does not have is read by the readers
	// and kept from the client.
	ForwardEventTypes []string `json:"forward_event_types,omitempty"`
	// malformed is why the saved value cannot be used; such a setting is off.
	malformed error
}

// UpstreamCostReader reads the cost from one shape of answer.
type UpstreamCostReader struct {
	// Path is the JSON path to the cost in US dollars, a string or a number.
	Path string `json:"path"`
	// Require maps JSON paths to the string, number or boolean each must
	// equal for the cost to count.
	Require map[string]any `json:"require,omitempty"`
}

// UnmarshalJSON never fails, so that a malformed upstream_cost_billing leaves
// the rest of the channel's settings readable: it reads as a setting that is
// off, and ValidateUpstreamCostBilling refuses it where a channel is saved.
func (b *UpstreamCostBilling) UnmarshalJSON(data []byte) error {
	parsed, err := parseUpstreamCostBilling(data)
	if err != nil {
		parsed = UpstreamCostBilling{malformed: err}
	}
	*b = parsed
	return nil
}

// parseUpstreamCostBilling reads a saved upstream_cost_billing value and
// accepts only the members the setting has, each of its own type. A JSON null
// is the setting left unset.
func parseUpstreamCostBilling(data []byte) (UpstreamCostBilling, error) {
	var billing UpstreamCostBilling
	if strings.TrimSpace(string(data)) == "null" {
		return billing, nil
	}
	var members map[string]json.RawMessage
	if err := kitutil.Unmarshal(data, &members); err != nil {
		return billing, fmt.Errorf("upstream_cost_billing must be an object")
	}
	var markup *float64
	var markupByGroup map[string]*float64
	var readers []map[string]json.RawMessage
	var forwardEventTypes []*string
	var tableShare *float64
	_, hasMarkup := members["markup"]
	_, hasReaders := members["readers"]
	_, hasForwardEventTypes := members["forward_event_types"]
	for member, value := range members {
		var err error
		switch member {
		case "markup":
			err = kitutil.Unmarshal(value, &markup)
		case "markup_by_group":
			err = kitutil.Unmarshal(value, &markupByGroup)
		case "readers":
			err = kitutil.Unmarshal(value, &readers)
		case "cap":
			err = kitutil.Unmarshal(value, &billing.Cap)
		case "table_share":
			if kitutil.Unmarshal(value, &tableShare) != nil || tableShare == nil {
				return billing, errTableShare
			}
		case "forward_event_types":
			if kitutil.Unmarshal(value, &forwardEventTypes) != nil || strings.TrimSpace(string(value)) == "null" {
				return billing, errForwardEventTypes
			}
		default:
			err = fmt.Errorf("unknown member")
		}
		if err != nil {
			return billing, fmt.Errorf("invalid upstream_cost_billing.%s: %w", member, err)
		}
	}
	for group, groupMarkup := range markupByGroup {
		if group == "" || strings.TrimSpace(group) != group {
			return billing, fmt.Errorf("upstream_cost_billing.markup_by_group has an empty group name or one with a space around it")
		}
		if groupMarkup == nil || *groupMarkup <= 0 || math.IsInf(*groupMarkup, 0) {
			return billing, fmt.Errorf("upstream_cost_billing.markup_by_group.%s must be a finite number above 0", group)
		}
		if billing.MarkupByGroup == nil {
			billing.MarkupByGroup = make(map[string]float64, len(markupByGroup))
		}
		billing.MarkupByGroup[group] = *groupMarkup
	}
	if hasMarkup || len(billing.MarkupByGroup) == 0 {
		if markup == nil || *markup <= 0 || math.IsInf(*markup, 0) {
			return billing, fmt.Errorf("upstream_cost_billing.markup must be a finite number above 0")
		}
		billing.Markup = *markup
	}
	for _, eventType := range forwardEventTypes {
		if eventType == nil || strings.TrimSpace(*eventType) == "" {
			return billing, errForwardEventTypes
		}
		billing.ForwardEventTypes = append(billing.ForwardEventTypes, *eventType)
	}
	if tableShare != nil {
		if *tableShare <= 0 || math.IsNaN(*tableShare) || math.IsInf(*tableShare, 0) {
			return billing, errTableShare
		}
		if hasReaders {
			return billing, fmt.Errorf("upstream_cost_billing takes readers or table_share, not both")
		}
		if hasForwardEventTypes {
			return billing, fmt.Errorf("upstream_cost_billing.forward_event_types needs readers: table_share reads no stream")
		}
		billing.TableShare = *tableShare
		return billing, nil
	}
	if !hasReaders {
		return billing, fmt.Errorf("upstream_cost_billing needs readers or table_share")
	}
	if len(readers) == 0 {
		return billing, fmt.Errorf("upstream_cost_billing.readers must list at least one reader")
	}
	for i, readerMembers := range readers {
		var reader UpstreamCostReader
		for member, value := range readerMembers {
			var err error
			switch member {
			case "path":
				err = kitutil.Unmarshal(value, &reader.Path)
			case "require":
				err = kitutil.Unmarshal(value, &reader.Require)
			default:
				err = fmt.Errorf("unknown member")
			}
			if err != nil {
				return billing, fmt.Errorf("invalid upstream_cost_billing.readers[%d].%s: %w", i, member, err)
			}
		}
		reader.Path = strings.TrimSpace(reader.Path)
		if reader.Path == "" {
			return billing, fmt.Errorf("upstream_cost_billing.readers[%d].path is required", i)
		}
		for path, want := range reader.Require {
			switch want.(type) {
			case string, float64, bool:
			default:
				return billing, fmt.Errorf("upstream_cost_billing.readers[%d].require.%s must be a string, a number or a boolean", i, path)
			}
			if strings.TrimSpace(path) == "" {
				return billing, fmt.Errorf("upstream_cost_billing.readers[%d].require has an empty path", i)
			}
		}
		billing.Readers = append(billing.Readers, reader)
	}
	return billing, nil
}

// errForwardEventTypes refuses a forward_event_types that is no list of
// event type names.
var errForwardEventTypes = errors.New("upstream_cost_billing.forward_event_types must be a list of non-empty strings")

// errTableShare refuses a table_share that is no share of the table charge.
var errTableShare = errors.New("upstream_cost_billing.table_share must be a finite number above 0")

// ValidateUpstreamCostBilling refuses a malformed upstream_cost_billing where
// a channel is saved.
func (s *ChannelOtherSettings) ValidateUpstreamCostBilling() error {
	if s == nil || s.UpstreamCostBilling == nil {
		return nil
	}
	return s.UpstreamCostBilling.malformed
}

// ChargesUpstreamCost returns the channel's upstream_cost_billing when it is
// set and well-formed. Nil means that the channel charges the table charge.
func (s *ChannelOtherSettings) ChargesUpstreamCost() *UpstreamCostBilling {
	if s == nil || s.UpstreamCostBilling == nil {
		return nil
	}
	billing := s.UpstreamCostBilling
	// One way to know the cost, never both and never neither.
	reads := len(billing.Readers) > 0
	derives := billing.TableShare > 0 && !math.IsInf(billing.TableShare, 0)
	if billing.malformed != nil || reads == derives {
		return nil
	}
	if len(billing.MarkupByGroup) == 0 &&
		(billing.Markup <= 0 || math.IsNaN(billing.Markup) || math.IsInf(billing.Markup, 0)) {
		return nil
	}
	return billing
}

// MarkupFor returns the markup of a request answered in the given group: the
// group's own in MarkupByGroup, else Markup. False means that the setting has
// none for the group, which is then charged the table charge.
func (b *UpstreamCostBilling) MarkupFor(group string) (float64, bool) {
	markup, named := b.MarkupByGroup[group]
	if !named {
		markup = b.Markup
	}
	return markup, markup > 0 && !math.IsInf(markup, 0)
}

// InterruptedAnswerError is the interrupted_answer value that turns the
// setting on.
const InterruptedAnswerError InterruptedAnswerPolicy = "error"

// InterruptedAnswerPolicy is the interrupted_answer channel setting. A value
// that is not a JSON string reads as unset, so that it leaves the setting off
// without failing the rest of the channel's settings.
type InterruptedAnswerPolicy string

func (p *InterruptedAnswerPolicy) UnmarshalJSON(data []byte) error {
	var value string
	if kitutil.Unmarshal(data, &value) != nil {
		value = ""
	}
	*p = InterruptedAnswerPolicy(value)
	return nil
}

// FailsInterruptedAnswers reports whether interrupted_answer is "error". Any
// other value, or none, keeps billing unfinished answers on the estimate.
func (s *ChannelOtherSettings) FailsInterruptedAnswers() bool {
	return s != nil && s.InterruptedAnswer == InterruptedAnswerError
}

func (s *ChannelOtherSettings) IsOpenRouterEnterprise() bool {
	if s == nil || s.OpenRouterEnterprise == nil {
		return false
	}
	return *s.OpenRouterEnterprise
}

// ToolCallTextTails returns the literals that tool_call_text_tail_strip names
// for an upstream model, without empty ones. Nil means that the model's
// answers are forwarded unchanged.
func (s *ChannelOtherSettings) ToolCallTextTails(upstreamModel string) []string {
	if s == nil {
		return nil
	}
	var tails []string
	for _, tail := range s.ToolCallTextTailStrip[upstreamModel] {
		if tail != "" {
			tails = append(tails, tail)
		}
	}
	return tails
}

// ValidateToolLossPolicy validates the channel-level request-phase tool-loss
// policy. Empty keeps the default allow policy.
func (s *ChannelOtherSettings) ValidateToolLossPolicy() error {
	if s == nil {
		return nil
	}
	switch strings.TrimSpace(s.ToolLossPolicy) {
	case "", string(types.ConversionLossPolicyAllow), string(types.ConversionLossPolicySafe), string(types.ConversionLossPolicyStrict):
		return nil
	default:
		return fmt.Errorf("invalid tool_loss_policy: %s", s.ToolLossPolicy)
	}
}

// Request fields that can carry the opaque id of the requesting user, as
// chosen by upstream_end_user_id_field.
const (
	UpstreamEndUserIDFieldSafetyIdentifier = "safety_identifier"
	UpstreamEndUserIDFieldUser             = "user"
	UpstreamEndUserIDFieldMetadataUserID   = "metadata.user_id"
)

// ValidateUpstreamEndUserIDField validates the request field that carries the
// opaque id of the requesting user. Empty sends none.
func (s *ChannelOtherSettings) ValidateUpstreamEndUserIDField() error {
	if s == nil {
		return nil
	}
	switch s.UpstreamEndUserIDField {
	case "", UpstreamEndUserIDFieldSafetyIdentifier, UpstreamEndUserIDFieldUser, UpstreamEndUserIDFieldMetadataUserID:
		return nil
	default:
		return fmt.Errorf("invalid upstream_end_user_id_field: %s", s.UpstreamEndUserIDField)
	}
}

const (
	AdvancedCustomConverterSGLangRerank                = "jina_rerank_to_sglang"
	advancedCustomConverterNone                        = "none"
	advancedCustomConverterClaudeMessagesToOpenAIChat  = "anthropic_messages_to_openai_chat_completions"
	advancedCustomConverterOpenAIChatToClaudeMessages  = "openai_chat_completions_to_anthropic_messages"
	advancedCustomConverterOpenAIChatToOpenAIResponses = "openai_chat_completions_to_openai_responses"
	advancedCustomConverterOpenAIResponsesToOpenAIChat = "openai_responses_to_openai_chat_completions"
	advancedCustomConverterOpenAIResponsesToGemini     = "openai_responses_to_gemini_generate_content"
	advancedCustomConverterGeminiContentToOpenAIChat   = "gemini_generate_content_to_openai_chat_completions"
	advancedCustomConverterOpenAIChatToGeminiContent   = "openai_chat_completions_to_gemini_generate_content"
	// Same values as relayconvert.ConverterClaudeMessagesToOpenAIResponses,
	// relayconvert.ConverterGeminiContentToOpenAIResponses and
	// relayconvert.ConverterOpenAIResponsesToClaudeMessages.
	advancedCustomConverterClaudeMessagesToOpenAIResponses = "claude_messages_to_openai_responses"
	advancedCustomConverterGeminiContentToOpenAIResponses  = "gemini_generate_content_to_openai_responses"
	advancedCustomConverterOpenAIResponsesToClaudeMessages = "openai_responses_to_claude_messages"
)

const (
	AdvancedCustomAuthTypeNone   = "none"
	AdvancedCustomAuthTypeHeader = "header"
	AdvancedCustomAuthTypeQuery  = "query"
)

type AdvancedCustomConfig struct {
	Routes []AdvancedCustomRoute `json:"advanced_routes,omitempty"`
}

type AdvancedCustomRoute struct {
	IncomingPath           string                   `json:"incoming_path,omitempty"`
	UpstreamPath           string                   `json:"upstream_path,omitempty"`
	Converter              string                   `json:"converter,omitempty"`
	Models                 []string                 `json:"models,omitempty"`
	Auth                   *AdvancedCustomRouteAuth `json:"auth,omitempty"`
	PassThroughBodyEnabled bool                     `json:"pass_through_body_enabled,omitempty"`
}

// SupportsPassThroughBody reports whether the route converter leaves the request body untouched.
func (r AdvancedCustomRoute) SupportsPassThroughBody() bool {
	switch strings.TrimSpace(r.Converter) {
	case "", advancedCustomConverterNone, AdvancedCustomConverterSGLangRerank:
		return true
	default:
		return false
	}
}

type AdvancedCustomRouteAuth struct {
	Type  string `json:"type,omitempty"`
	Name  string `json:"name,omitempty"`
	Value string `json:"value,omitempty"`
}

const (
	advancedCustomModelPlaceholder = "{model}"
	advancedCustomModelRegexPrefix = "re:"
)

const (
	advancedCustomEndpointPathOpenAIChat             = "/v1/chat/completions"
	advancedCustomEndpointPathOpenAIResponses        = "/v1/responses"
	advancedCustomEndpointPathOpenAIResponsesCompact = "/v1/responses/compact"
	advancedCustomEndpointPathOpenAIAlphaSearch      = "/v1/alpha/search"
	advancedCustomEndpointPathDeepSeekToolsSearch    = "/v1/tools/search"
	advancedCustomEndpointPathDeepSeekToolsFetch     = "/v1/tools/fetch"
	advancedCustomEndpointPathClaudeMessages         = "/v1/messages"
	advancedCustomEndpointPathJinaRerank             = "/v1/rerank"
	advancedCustomEndpointPathImageGeneration        = "/v1/images/generations"
	advancedCustomEndpointPathEmbeddings             = "/v1/embeddings"
)

const (
	// AdvancedCustomModelListPath identifies the optional OpenAI Models discovery route.
	AdvancedCustomModelListPath = "/v1/models"
	// AdvancedCustomBalancePath identifies the optional balance lookup route used by channel management.
	AdvancedCustomBalancePath = "/v1/dashboard/billing/credit_grants"
)

// AcceptsModel reports whether the route's Models list admits model, as
// MatchPathForModel matches it; an empty list admits every model.
func (r AdvancedCustomRoute) AcceptsModel(model string) bool {
	return matchAdvancedCustomRouteModel(r.Models, strings.TrimSpace(model))
}

// IsNative reports whether the route forwards requests without protocol
// conversion. Validate normalizes an empty converter to none, but callers may
// see configurations that were never saved.
func (r AdvancedCustomRoute) IsNative() bool {
	converter := strings.TrimSpace(r.Converter)
	return converter == "" || converter == advancedCustomConverterNone
}

// MatchPath returns the first route whose IncomingPath matches requestPath.
// Matching mirrors the relay adaptor: exact match, {model} placeholder, and
// :generateContent <-> :streamGenerateContent equivalence.
func (c *AdvancedCustomConfig) MatchPath(requestPath string) (AdvancedCustomRoute, bool) {
	if c == nil {
		return AdvancedCustomRoute{}, false
	}
	for _, route := range c.Routes {
		if matchAdvancedCustomIncomingPath(strings.TrimSpace(route.IncomingPath), requestPath) {
			return route, true
		}
	}
	return AdvancedCustomRoute{}, false
}

// MatchPathForModel returns the first route whose IncomingPath and Models match.
// An empty Models list is a catch-all fallback for that incoming path.
func (c *AdvancedCustomConfig) MatchPathForModel(requestPath string, model string) (AdvancedCustomRoute, bool) {
	if c == nil {
		return AdvancedCustomRoute{}, false
	}
	model = strings.TrimSpace(model)
	for _, route := range c.Routes {
		if matchAdvancedCustomIncomingPath(strings.TrimSpace(route.IncomingPath), requestPath) &&
			matchAdvancedCustomRouteModel(route.Models, model) {
			return route, true
		}
	}
	return AdvancedCustomRoute{}, false
}

// ModelListRoute returns the explicitly configured OpenAI Models discovery route.
// Template routes that merely happen to match /v1/models are not discovery routes.
func (c *AdvancedCustomConfig) ModelListRoute() (AdvancedCustomRoute, bool) {
	if c == nil {
		return AdvancedCustomRoute{}, false
	}
	for _, route := range c.Routes {
		if strings.TrimSpace(route.IncomingPath) == AdvancedCustomModelListPath {
			return route, true
		}
	}
	return AdvancedCustomRoute{}, false
}

// BalanceRoute returns the explicitly configured channel-management balance route.
func (c *AdvancedCustomConfig) BalanceRoute() (AdvancedCustomRoute, bool) {
	if c == nil {
		return AdvancedCustomRoute{}, false
	}
	for _, route := range c.Routes {
		if strings.TrimSpace(route.IncomingPath) == AdvancedCustomBalancePath {
			return route, true
		}
	}
	return AdvancedCustomRoute{}, false
}

// SupportsPath reports whether any route matches requestPath.
func (c *AdvancedCustomConfig) SupportsPath(requestPath string) bool {
	_, ok := c.MatchPath(requestPath)
	return ok
}

// SupportsPathForModel reports whether any route matches requestPath and model.
func (c *AdvancedCustomConfig) SupportsPathForModel(requestPath string, model string) bool {
	_, ok := c.MatchPathForModel(requestPath, model)
	return ok
}

func (c *AdvancedCustomConfig) SupportedEndpointTypesForModel(model string) []types.EndpointType {
	if c == nil {
		return nil
	}
	model = strings.TrimSpace(model)
	endpoints := make([]types.EndpointType, 0, len(c.Routes))
	seen := make(map[types.EndpointType]struct{}, len(c.Routes))
	for _, route := range c.Routes {
		if !matchAdvancedCustomRouteModel(route.Models, model) {
			continue
		}
		endpointType, ok := advancedCustomEndpointTypeFromIncomingPath(strings.TrimSpace(route.IncomingPath))
		if !ok {
			continue
		}
		if _, exists := seen[endpointType]; exists {
			continue
		}
		seen[endpointType] = struct{}{}
		endpoints = append(endpoints, endpointType)
	}
	return endpoints
}

func advancedCustomEndpointTypeFromIncomingPath(incomingPath string) (types.EndpointType, bool) {
	switch incomingPath {
	case advancedCustomEndpointPathOpenAIChat:
		return types.EndpointTypeOpenAI, true
	case advancedCustomEndpointPathOpenAIResponses:
		return types.EndpointTypeOpenAIResponse, true
	case advancedCustomEndpointPathOpenAIResponsesCompact:
		return types.EndpointTypeOpenAIResponseCompact, true
	case advancedCustomEndpointPathOpenAIAlphaSearch:
		return types.EndpointTypeOpenAIAlphaSearch, true
	case advancedCustomEndpointPathDeepSeekToolsSearch:
		return types.EndpointTypeDeepSeekToolsSearch, true
	case advancedCustomEndpointPathDeepSeekToolsFetch:
		return types.EndpointTypeDeepSeekToolsFetch, true
	case advancedCustomEndpointPathClaudeMessages:
		return types.EndpointTypeAnthropic, true
	case advancedCustomEndpointPathJinaRerank:
		return types.EndpointTypeJinaRerank, true
	case advancedCustomEndpointPathImageGeneration:
		return types.EndpointTypeImageGeneration, true
	case advancedCustomEndpointPathEmbeddings:
		return types.EndpointTypeEmbeddings, true
	default:
		if isAdvancedCustomGeminiIncomingPath(incomingPath) {
			return types.EndpointTypeGemini, true
		}
		return "", false
	}
}

func isAdvancedCustomGeminiIncomingPath(incomingPath string) bool {
	if !strings.HasPrefix(incomingPath, "/v1beta/models/") {
		return false
	}
	return strings.Contains(incomingPath, ":generateContent") || strings.Contains(incomingPath, ":streamGenerateContent")
}

func matchAdvancedCustomRouteModel(models []string, model string) bool {
	normalizedModels := normalizeAdvancedCustomRouteModels(models)
	if len(normalizedModels) == 0 {
		return true
	}
	for _, allowedModel := range normalizedModels {
		if matchAdvancedCustomRouteModelRule(allowedModel, model) {
			return true
		}
	}
	return false
}

// advancedCustomModelRegexCache caches compiled route model patterns. Route model
// matching runs on the request hot path (distributor affinity, ability filtering,
// channel cache filtering, adaptor resolve), so patterns must not be recompiled per
// request. Invalid patterns are cached as nil to avoid recompiling them as well.
var advancedCustomModelRegexCache sync.Map // pattern string -> *regexp.Regexp (nil when invalid)

func compileAdvancedCustomModelRegex(pattern string) *regexp.Regexp {
	if cached, ok := advancedCustomModelRegexCache.Load(pattern); ok {
		re, _ := cached.(*regexp.Regexp)
		return re
	}
	re, err := regexp.Compile(pattern)
	if err != nil {
		re = nil
	}
	advancedCustomModelRegexCache.Store(pattern, re)
	return re
}

func matchAdvancedCustomRouteModelRule(rule string, model string) bool {
	if !strings.HasPrefix(rule, advancedCustomModelRegexPrefix) {
		return rule == model
	}
	pattern := strings.TrimPrefix(rule, advancedCustomModelRegexPrefix)
	if pattern == "" {
		return false
	}
	re := compileAdvancedCustomModelRegex(pattern)
	return re != nil && re.MatchString(model)
}

func matchAdvancedCustomIncomingPath(configuredPath string, requestPath string) bool {
	if matchAdvancedCustomIncomingPathTemplate(configuredPath, requestPath) {
		return true
	}
	if strings.Contains(configuredPath, ":generateContent") {
		streamPath := strings.Replace(configuredPath, ":generateContent", ":streamGenerateContent", 1)
		return matchAdvancedCustomIncomingPathTemplate(streamPath, requestPath)
	}
	return false
}

func matchAdvancedCustomIncomingPathTemplate(configuredPath string, requestPath string) bool {
	if !strings.Contains(configuredPath, advancedCustomModelPlaceholder) {
		return configuredPath == requestPath
	}

	parts := strings.Split(configuredPath, advancedCustomModelPlaceholder)
	if len(parts) != 2 {
		return false
	}
	if !strings.HasPrefix(requestPath, parts[0]) || !strings.HasSuffix(requestPath, parts[1]) {
		return false
	}

	model := strings.TrimSuffix(strings.TrimPrefix(requestPath, parts[0]), parts[1])
	return model != "" && !strings.Contains(model, "/")
}

func IsAdvancedCustomConverterAllowed(converter string) bool {
	switch converter {
	case advancedCustomConverterNone,
		AdvancedCustomConverterSGLangRerank,
		advancedCustomConverterClaudeMessagesToOpenAIChat,
		advancedCustomConverterOpenAIChatToClaudeMessages,
		advancedCustomConverterOpenAIChatToOpenAIResponses,
		advancedCustomConverterOpenAIResponsesToOpenAIChat,
		advancedCustomConverterOpenAIResponsesToGemini,
		advancedCustomConverterOpenAIResponsesToClaudeMessages,
		advancedCustomConverterGeminiContentToOpenAIChat,
		advancedCustomConverterOpenAIChatToGeminiContent,
		advancedCustomConverterClaudeMessagesToOpenAIResponses,
		advancedCustomConverterGeminiContentToOpenAIResponses:
		return true
	default:
		return false
	}
}

func (c *AdvancedCustomConfig) Validate() error {
	if c == nil {
		return fmt.Errorf("advanced_custom is required")
	}
	if len(c.Routes) == 0 {
		return fmt.Errorf("advanced_custom requires at least one route")
	}

	paths := make(map[string]*advancedCustomPathModelState, len(c.Routes))
	modelListRouteIndex := -1
	balanceRouteIndex := -1
	for i := range c.Routes {
		route := c.Routes[i]
		route.IncomingPath = strings.TrimSpace(route.IncomingPath)
		upstreamPath := strings.TrimSpace(route.UpstreamPath)
		route.Converter = strings.TrimSpace(route.Converter)
		if route.Converter == "" {
			route.Converter = advancedCustomConverterNone
		}

		if route.IncomingPath == "" {
			return fmt.Errorf("advanced_custom.advanced_routes[%d].incoming_path is required", i)
		}
		if !strings.HasPrefix(route.IncomingPath, "/") {
			return fmt.Errorf("advanced_custom.advanced_routes[%d].incoming_path must start with /", i)
		}
		if strings.Contains(route.IncomingPath, "?") {
			return fmt.Errorf("advanced_custom.advanced_routes[%d].incoming_path must not include query", i)
		}
		if route.IncomingPath == AdvancedCustomModelListPath || route.IncomingPath == AdvancedCustomBalancePath {
			managementRouteName := route.IncomingPath
			previousIndex := modelListRouteIndex
			if route.IncomingPath == AdvancedCustomBalancePath {
				previousIndex = balanceRouteIndex
			}
			if previousIndex >= 0 {
				return fmt.Errorf("advanced_custom.advanced_routes[%d] duplicates the %s route at advanced_routes[%d]", i, managementRouteName, previousIndex)
			}
			if route.IncomingPath == AdvancedCustomModelListPath {
				modelListRouteIndex = i
			} else {
				balanceRouteIndex = i
			}
			if len(normalizeAdvancedCustomRouteModels(route.Models)) > 0 {
				return fmt.Errorf("advanced_custom.advanced_routes[%d].models must be empty for %s", i, managementRouteName)
			}
			if route.Converter != advancedCustomConverterNone {
				return fmt.Errorf("advanced_custom.advanced_routes[%d].converter must be none for %s", i, managementRouteName)
			}
			if strings.Contains(upstreamPath, advancedCustomModelPlaceholder) {
				return fmt.Errorf("advanced_custom.advanced_routes[%d].upstream_path must not contain %s for %s", i, advancedCustomModelPlaceholder, managementRouteName)
			}
			if route.PassThroughBodyEnabled {
				return fmt.Errorf("advanced_custom.advanced_routes[%d].pass_through_body_enabled must be false for %s", i, managementRouteName)
			}
		}
		if err := validateAdvancedCustomRouteModels(i, route.IncomingPath, route.Models, paths); err != nil {
			return err
		}

		if upstreamPath == "" {
			return fmt.Errorf("advanced_custom.advanced_routes[%d].upstream_path is required", i)
		}
		if err := validateAdvancedCustomUpstreamTarget(i, upstreamPath); err != nil {
			return err
		}

		if !IsAdvancedCustomConverterAllowed(route.Converter) {
			return fmt.Errorf("advanced_custom.advanced_routes[%d].converter is not registered: %s", i, route.Converter)
		}
		if err := validateAdvancedCustomConverterPath(i, route.IncomingPath, route.Converter); err != nil {
			return err
		}
		if route.PassThroughBodyEnabled && !route.SupportsPassThroughBody() {
			return fmt.Errorf("advanced_custom.advanced_routes[%d].pass_through_body_enabled requires converter none: %s", i, route.Converter)
		}
		if err := validateAdvancedCustomRouteAuth(i, route.Auth); err != nil {
			return err
		}
	}

	return nil
}

type advancedCustomPathModelState struct {
	catchAllIndex int
	modelIndexes  map[string]int
}

func validateAdvancedCustomRouteModels(index int, incomingPath string, models []string, paths map[string]*advancedCustomPathModelState) error {
	state := paths[incomingPath]
	if state == nil {
		state = &advancedCustomPathModelState{
			catchAllIndex: -1,
			modelIndexes:  make(map[string]int),
		}
		paths[incomingPath] = state
	}

	normalizedModels := normalizeAdvancedCustomRouteModels(models)
	if len(normalizedModels) == 0 {
		if state.catchAllIndex >= 0 {
			return fmt.Errorf("advanced_custom.advanced_routes[%d].models catch-all already exists for incoming_path: %s", index, incomingPath)
		}
		state.catchAllIndex = index
		return nil
	}

	if state.catchAllIndex >= 0 {
		return fmt.Errorf("advanced_custom.advanced_routes[%d].models catch-all route must be last for incoming_path: %s", index, incomingPath)
	}

	seenInRoute := make(map[string]struct{}, len(normalizedModels))
	for _, model := range normalizedModels {
		if err := validateAdvancedCustomRouteModelRule(index, incomingPath, model); err != nil {
			return err
		}
		if _, exists := seenInRoute[model]; exists {
			return fmt.Errorf("advanced_custom.advanced_routes[%d].models contains duplicate model for incoming_path %s: %s", index, incomingPath, model)
		}
		seenInRoute[model] = struct{}{}
		if existingIndex, exists := state.modelIndexes[model]; exists {
			return fmt.Errorf("advanced_custom.advanced_routes[%d].models overlaps with advanced_routes[%d] for incoming_path %s: %s", index, existingIndex, incomingPath, model)
		}
		state.modelIndexes[model] = index
	}
	return nil
}

func validateAdvancedCustomRouteModelRule(index int, incomingPath string, model string) error {
	if !strings.HasPrefix(model, advancedCustomModelRegexPrefix) {
		return nil
	}
	pattern := strings.TrimPrefix(model, advancedCustomModelRegexPrefix)
	if pattern == "" {
		return fmt.Errorf("advanced_custom.advanced_routes[%d].models regex is empty for incoming_path %s: %s", index, incomingPath, model)
	}
	if _, err := regexp.Compile(pattern); err != nil {
		return fmt.Errorf("advanced_custom.advanced_routes[%d].models regex is invalid for incoming_path %s: %s", index, incomingPath, model)
	}
	return nil
}

func normalizeAdvancedCustomRouteModels(models []string) []string {
	if len(models) == 0 {
		return nil
	}
	normalized := make([]string, 0, len(models))
	for _, model := range models {
		model = strings.TrimSpace(model)
		if model != "" {
			normalized = append(normalized, model)
		}
	}
	return normalized
}

func validateAdvancedCustomUpstreamTarget(index int, upstreamPath string) error {
	if strings.HasPrefix(upstreamPath, "/") {
		if strings.HasPrefix(upstreamPath, "//") {
			return fmt.Errorf("advanced_custom.advanced_routes[%d].upstream_path must be a full URL or a path starting with /", index)
		}
		return nil
	}

	parsedURL, err := url.Parse(upstreamPath)
	if err != nil || parsedURL.Scheme == "" || parsedURL.Host == "" {
		return fmt.Errorf("advanced_custom.advanced_routes[%d].upstream_path must be a full URL or a path starting with /", index)
	}
	if !strings.EqualFold(parsedURL.Scheme, "http") && !strings.EqualFold(parsedURL.Scheme, "https") {
		return fmt.Errorf("advanced_custom.advanced_routes[%d].upstream_path must use http or https", index)
	}
	return nil
}

func validateAdvancedCustomConverterPath(index int, incomingPath string, converter string) error {
	if converter == AdvancedCustomConverterSGLangRerank && (incomingPath == "/v1/rerank" || incomingPath == "/rerank") {
		return nil
	}
	if incomingPath == advancedCustomEndpointPathOpenAIAlphaSearch {
		if converter == advancedCustomConverterNone {
			return nil
		}
		return fmt.Errorf("advanced_custom.advanced_routes[%d].converter does not match incoming_path: %s", index, converter)
	}
	switch converter {
	case advancedCustomConverterNone:
		return nil
	case advancedCustomConverterClaudeMessagesToOpenAIChat,
		advancedCustomConverterClaudeMessagesToOpenAIResponses:
		if incomingPath == "/v1/messages" {
			return nil
		}
	case advancedCustomConverterOpenAIChatToClaudeMessages,
		advancedCustomConverterOpenAIChatToOpenAIResponses,
		advancedCustomConverterOpenAIChatToGeminiContent:
		if incomingPath == "/v1/chat/completions" {
			return nil
		}
	case advancedCustomConverterOpenAIResponsesToOpenAIChat,
		advancedCustomConverterOpenAIResponsesToGemini,
		advancedCustomConverterOpenAIResponsesToClaudeMessages:
		if incomingPath == "/v1/responses" {
			return nil
		}
	case advancedCustomConverterGeminiContentToOpenAIChat,
		advancedCustomConverterGeminiContentToOpenAIResponses:
		if strings.Contains(incomingPath, ":generateContent") || strings.Contains(incomingPath, ":streamGenerateContent") {
			return nil
		}
	}
	return fmt.Errorf("advanced_custom.advanced_routes[%d].converter does not match incoming_path: %s", index, converter)
}

func validateAdvancedCustomRouteAuth(index int, auth *AdvancedCustomRouteAuth) error {
	if auth == nil {
		return nil
	}
	authType := strings.TrimSpace(auth.Type)
	switch authType {
	case AdvancedCustomAuthTypeNone:
		return nil
	case AdvancedCustomAuthTypeHeader, AdvancedCustomAuthTypeQuery:
		if strings.TrimSpace(auth.Name) == "" {
			return fmt.Errorf("advanced_custom.advanced_routes[%d].auth.name is required", index)
		}
		if strings.TrimSpace(auth.Value) == "" {
			return fmt.Errorf("advanced_custom.advanced_routes[%d].auth.value is required", index)
		}
		return nil
	default:
		return fmt.Errorf("advanced_custom.advanced_routes[%d].auth.type is invalid: %s", index, auth.Type)
	}
}
