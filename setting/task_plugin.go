package setting

import (
	"fmt"
	"slices"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
)

const (
	TaskPluginMarketplaceSourcesKey  = "TaskPluginMarketplaceSources"
	TaskPluginDisabledFactoryKeysKey = "TaskPluginDisabledFactoryKeys"
	// TaskPluginModelsKey holds the models an administrator adds to task
	// plugins: a JSON object from plugin key to a list of model names. A task
	// plugin serves each added model as if it declared it, together with the
	// other plugins that declare or add the same name.
	TaskPluginModelsKey = "TaskPluginModels"

	officialTaskPluginMarketplaceIndexURL = "https://www.newapi.ai/api/v1/plugins/index.json"
	githubTaskPluginMarketplaceIndexURL   = "https://raw.githubusercontent.com/QuantumNous/new-api-plugins/main/index.json"
	// CommunityTaskPluginMarketplaceIndexURL lists plugins their authors publish
	// on newapi.ai. Install counts go to this site only.
	CommunityTaskPluginMarketplaceIndexURL = "https://www.newapi.ai/api/v1/community/index.json"
)

// The kind of a marketplace source is decided by its address, never by what
// the source says about itself.
const (
	TaskPluginMarketplaceKindOfficial   = "official"
	TaskPluginMarketplaceKindCommunity  = "community"
	TaskPluginMarketplaceKindThirdParty = "third_party"
)

// TaskPluginMarketplaceSourceKind returns the kind of the source at indexURL:
// the built-in official addresses are official, the built-in community address
// is community, and anything else is a third-party source.
func TaskPluginMarketplaceSourceKind(indexURL string) string {
	switch strings.TrimSpace(indexURL) {
	case officialTaskPluginMarketplaceIndexURL, githubTaskPluginMarketplaceIndexURL:
		return TaskPluginMarketplaceKindOfficial
	case CommunityTaskPluginMarketplaceIndexURL:
		return TaskPluginMarketplaceKindCommunity
	}
	return TaskPluginMarketplaceKindThirdParty
}

type TaskPluginMarketplaceSource struct {
	Name     string `json:"name"`
	IndexURL string `json:"index_url"`
}

func defaultTaskPluginMarketplaceSources() []TaskPluginMarketplaceSource {
	return []TaskPluginMarketplaceSource{
		{Name: "Official", IndexURL: officialTaskPluginMarketplaceIndexURL},
		{Name: "GitHub", IndexURL: githubTaskPluginMarketplaceIndexURL},
		{Name: "Community", IndexURL: CommunityTaskPluginMarketplaceIndexURL},
	}
}

func GetTaskPluginMarketplaceSources() []TaskPluginMarketplaceSource {
	common.OptionMapRWMutex.RLock()
	raw := ""
	if common.OptionMap != nil {
		raw = common.OptionMap[TaskPluginMarketplaceSourcesKey]
	}
	common.OptionMapRWMutex.RUnlock()

	raw = strings.TrimSpace(raw)
	if raw == "" {
		return defaultTaskPluginMarketplaceSources()
	}
	var sources []TaskPluginMarketplaceSource
	if err := common.UnmarshalJsonStr(raw, &sources); err != nil {
		return defaultTaskPluginMarketplaceSources()
	}
	if sources == nil {
		return []TaskPluginMarketplaceSource{}
	}
	return sources
}

func TaskPluginMarketplaceSources2JsonString() string {
	encoded, err := common.Marshal(defaultTaskPluginMarketplaceSources())
	if err != nil {
		return "[]"
	}
	return string(encoded)
}

func ParseTaskPluginDisabledFactoryKeys(raw string) []string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return []string{}
	}
	var keys []string
	if err := common.Unmarshal([]byte(raw), &keys); err != nil {
		return []string{}
	}
	if keys == nil {
		return []string{}
	}
	return keys
}

func GetTaskPluginDisabledFactoryKeys() []string {
	common.OptionMapRWMutex.RLock()
	raw := ""
	if common.OptionMap != nil {
		raw = common.OptionMap[TaskPluginDisabledFactoryKeysKey]
	}
	common.OptionMapRWMutex.RUnlock()
	return ParseTaskPluginDisabledFactoryKeys(raw)
}

func SetTaskPluginDisabledFactoryKeysOption(keys []string) error {
	normalized := make([]string, 0, len(keys))
	seen := make(map[string]struct{}, len(keys))
	for _, key := range keys {
		key = strings.TrimSpace(key)
		if key == "" {
			continue
		}
		if _, exists := seen[key]; exists {
			continue
		}
		seen[key] = struct{}{}
		normalized = append(normalized, key)
	}
	sort.Strings(normalized)
	encoded, err := common.Marshal(normalized)
	if err != nil {
		return err
	}
	common.OptionMapRWMutex.Lock()
	if common.OptionMap == nil {
		common.OptionMap = make(map[string]string)
	}
	common.OptionMap[TaskPluginDisabledFactoryKeysKey] = string(encoded)
	common.OptionMapRWMutex.Unlock()
	return nil
}

func IsTaskPluginFactoryDisabled(key string) bool {
	return slices.Contains(GetTaskPluginDisabledFactoryKeys(), key)
}

const (
	taskPluginModelsPerPlugin = 1000
	taskPluginModelNameRunes  = 128
)

// ParseTaskPluginModels reads the TaskPluginModels option: a JSON object from
// plugin key to a list of model names. It refuses an empty key or name, a name
// longer than 128 characters or holding a control character, a name listed
// twice for one plugin in any letter case, and more than 1000 names for one
// plugin. Names are trimmed. An empty value is an empty map.
func ParseTaskPluginModels(raw string) (map[string][]string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return map[string][]string{}, nil
	}
	var parsed map[string][]string
	if err := common.UnmarshalJsonStr(raw, &parsed); err != nil {
		return nil, fmt.Errorf("task plugin models must be an object from plugin key to a list of model names: %w", err)
	}
	models := make(map[string][]string, len(parsed))
	for key, names := range parsed {
		trimmedKey := strings.TrimSpace(key)
		if trimmedKey == "" || trimmedKey != key {
			return nil, fmt.Errorf("task plugin key %q is not a plugin key", key)
		}
		if len(names) > taskPluginModelsPerPlugin {
			return nil, fmt.Errorf("plugin %s: at most %d models can be added", key, taskPluginModelsPerPlugin)
		}
		seen := make(map[string]struct{}, len(names))
		list := make([]string, 0, len(names))
		for _, name := range names {
			name = strings.TrimSpace(name)
			if name == "" {
				return nil, fmt.Errorf("plugin %s: a model name is empty", key)
			}
			if utf8.RuneCountInString(name) > taskPluginModelNameRunes || strings.IndexFunc(name, unicode.IsControl) >= 0 {
				return nil, fmt.Errorf("plugin %s: model name %q is longer than %d characters or holds a control character", key, name, taskPluginModelNameRunes)
			}
			folded := strings.ToLower(name)
			if _, duplicate := seen[folded]; duplicate {
				return nil, fmt.Errorf("plugin %s: model %q is listed twice", key, name)
			}
			seen[folded] = struct{}{}
			list = append(list, name)
		}
		models[key] = list
	}
	return models, nil
}

// GetTaskPluginModels returns the models an administrator added to task
// plugins; a stored value that no longer parses adds none.
func GetTaskPluginModels() map[string][]string {
	common.OptionMapRWMutex.RLock()
	raw := ""
	if common.OptionMap != nil {
		raw = common.OptionMap[TaskPluginModelsKey]
	}
	common.OptionMapRWMutex.RUnlock()
	models, err := ParseTaskPluginModels(raw)
	if err != nil {
		return map[string][]string{}
	}
	return models
}
