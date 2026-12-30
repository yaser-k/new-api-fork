package common

import (
	"strings"

	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

// DropResponseFields removes the channel's response_drop_fields paths from
// one event or chunk of a stream that is forwarded as the upstream wrote it.
// The paths are relative to data. Data that holds none of them is returned
// unchanged, without being re-encoded; a blank path is skipped, and a path
// that cannot be removed leaves the data as it was. What the gateway reads
// from an answer, it reads before this.
func (info *RelayInfo) DropResponseFields(data string) string {
	if info == nil || info.ChannelMeta == nil {
		return data
	}
	for _, path := range info.ChannelOtherSettings.ResponseDropFields {
		path = strings.TrimSpace(path)
		if path == "" || !gjson.Get(data, path).Exists() {
			continue
		}
		if dropped, err := sjson.Delete(data, path); err == nil {
			data = dropped
		}
	}
	return data
}

// DropResponseFieldsFromBody is DropResponseFields for a buffered answer.
func (info *RelayInfo) DropResponseFieldsFromBody(body []byte) []byte {
	if info == nil || info.ChannelMeta == nil || len(info.ChannelOtherSettings.ResponseDropFields) == 0 {
		return body
	}
	return []byte(info.DropResponseFields(string(body)))
}
