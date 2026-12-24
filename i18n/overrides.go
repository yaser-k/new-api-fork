package i18n

import (
	"fmt"
	"io"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"text/template"
	"unicode/utf8"

	"gopkg.in/yaml.v3"

	"github.com/QuantumNous/new-api/common"
)

const (
	// TextOverridesOptionKey is the option an operator replaces the text of
	// shipped messages with: a JSON object of language (one of
	// SupportedLanguages) to an object of message key to the text written
	// instead. A message without an entry keeps its shipped text.
	TextOverridesOptionKey = "message_setting.text_overrides"
	// maxTextOverridesPerLanguage bounds the messages one language may replace.
	maxTextOverridesPerLanguage = 200
	// maxTextOverrideLength bounds one replacement text, in characters.
	maxTextOverrideLength = 2000
)

// textOverrides holds the replacements in effect: language to message key to
// the parsed replacement. Translate reads it on every message.
var textOverrides atomic.Pointer[map[string]map[string]*template.Template]

var messageFieldPattern = regexp.MustCompile(`\{\{\s*\.(\w+)\s*\}\}`)

// shippedMessageFields maps every shipped message key to the fields its text
// takes in any language, such as Quota for "{{.Quota}}".
var shippedMessageFields = sync.OnceValues(func() (map[string][]string, error) {
	fields := make(map[string][]string)
	for _, lang := range SupportedLanguages() {
		data, err := localeFS.ReadFile("locales/" + lang + ".yaml")
		if err != nil {
			return nil, err
		}
		var messages map[string]string
		if err = yaml.Unmarshal(data, &messages); err != nil {
			return nil, err
		}
		for key, text := range messages {
			if _, ok := fields[key]; !ok {
				fields[key] = nil
			}
			for _, match := range messageFieldPattern.FindAllStringSubmatch(text, -1) {
				if !slices.Contains(fields[key], match[1]) {
					fields[key] = append(fields[key], match[1])
				}
			}
		}
	}
	return fields, nil
})

// parseTextOverride reads the replacement text of one message. The text is a
// template like the shipped one and may use the fields the shipped message
// takes, so it is rendered once with every such field to prove that it can be
// written whenever the message is.
func parseTextOverride(key string, text string) (*template.Template, error) {
	shipped, err := shippedMessageFields()
	if err != nil {
		return nil, err
	}
	fields, ok := shipped[key]
	if !ok {
		return nil, fmt.Errorf("message text overrides name %q, which is not a message of this server", key)
	}
	if strings.TrimSpace(text) == "" {
		return nil, fmt.Errorf("the message text override of %q is empty; remove the entry to bring the shipped text back", key)
	}
	if utf8.RuneCountInString(text) > maxTextOverrideLength {
		return nil, fmt.Errorf("the message text override of %q is longer than %d characters", key, maxTextOverrideLength)
	}
	parsed, err := template.New(key).Option("missingkey=error").Parse(text)
	if err != nil {
		return nil, fmt.Errorf("the message text override of %q is not a valid text: %w", key, err)
	}
	sample := make(map[string]any, len(fields))
	for _, field := range fields {
		sample[field] = ""
	}
	if err = parsed.Execute(io.Discard, sample); err != nil {
		fieldNames := "none"
		if len(fields) > 0 {
			fieldNames = "{{." + strings.Join(fields, "}}, {{.") + "}}"
		}
		return nil, fmt.Errorf("the message text override of %q cannot be written (fields this message takes: %s): %w", key, fieldNames, err)
	}
	return parsed, nil
}

func decodeTextOverrides(value string) (map[string]map[string]string, error) {
	if strings.TrimSpace(value) == "" {
		return nil, nil
	}
	var overrides map[string]map[string]string
	if err := common.UnmarshalJsonStr(value, &overrides); err != nil {
		return nil, fmt.Errorf("message text overrides must be a JSON object of language to an object of message key to replacement text: %w", err)
	}
	return overrides, nil
}

// ValidateTextOverridesJSON checks a TextOverridesOptionKey value before it is
// saved: every language is one the server writes, every key is a shipped
// message, and every text can be written with the fields its message takes.
func ValidateTextOverridesJSON(value string) error {
	overrides, err := decodeTextOverrides(value)
	if err != nil {
		return err
	}
	for lang, texts := range overrides {
		if !slices.Contains(SupportedLanguages(), lang) {
			return fmt.Errorf("message text overrides name the language %q; the server writes %s", lang, strings.Join(SupportedLanguages(), ", "))
		}
		if len(texts) > maxTextOverridesPerLanguage {
			return fmt.Errorf("message text overrides for language %q have %d entries; the limit is %d", lang, len(texts), maxTextOverridesPerLanguage)
		}
		for key, text := range texts {
			if _, err = parseTextOverride(key, text); err != nil {
				return err
			}
		}
	}
	return nil
}

// LoadTextOverridesFromJSONString puts a stored TextOverridesOptionKey value
// into effect. An entry that does not pass the check of
// ValidateTextOverridesJSON is left out, so its message keeps the shipped text.
func LoadTextOverridesFromJSONString(value string) {
	overrides, err := decodeTextOverrides(value)
	if err != nil {
		common.SysError(common.LogText("failed to load message text overrides: %s", err.Error()))
		textOverrides.Store(nil)
		return
	}
	loaded := make(map[string]map[string]*template.Template, len(overrides))
	for lang, texts := range overrides {
		if !slices.Contains(SupportedLanguages(), lang) {
			common.SysError(common.LogText("message text overrides skipped for language %s: the server does not write it", lang))
			continue
		}
		for key, text := range texts {
			parsed, err := parseTextOverride(key, text)
			if err != nil {
				common.SysError(common.LogText("message text override skipped: %s", err.Error()))
				continue
			}
			if loaded[lang] == nil {
				loaded[lang] = make(map[string]*template.Template, len(texts))
			}
			loaded[lang][key] = parsed
		}
	}
	textOverrides.Store(&loaded)
}

// overriddenText writes the replacement of a message in a language, if the
// operator set one. A replacement that cannot be written with the values the
// caller gave is not used.
func overriddenText(lang string, key string, data map[string]any) (string, bool) {
	overrides := textOverrides.Load()
	if overrides == nil {
		return "", false
	}
	parsed := (*overrides)[lang][key]
	if parsed == nil {
		return "", false
	}
	var text strings.Builder
	if err := parsed.Execute(&text, data); err != nil {
		return "", false
	}
	return text.String(), true
}
