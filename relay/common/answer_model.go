package common

import (
	"bytes"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/setting/model_setting"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
)

// answerMember is a member that declares the model of an answer: its path and
// its key as the text holds it.
type answerMember struct {
	path string
	key  string
}

var (
	// A chat completion and its chunks, a completion, an embedding list, a
	// Messages or Responses object and the like declare their model in model;
	// a generate content answer and its chunks declare it in modelVersion.
	answerMembersOfBody = []answerMember{{"model", `"model"`}, {"modelVersion", `"modelVersion"`}}
	// The message_start event of a Messages stream carries the message.
	answerMembersOfMessage = []answerMember{{"message.model", `"model"`}}
	// The events of a Responses stream that carry the response itself.
	answerMembersOfResponse = []answerMember{{"response.model", `"model"`}}
	// The events of a realtime session that carry the session.
	answerMembersOfSession = []answerMember{{"session.model", `"model"`}}
)

// AnswerModelName is the name the answers of the request declare as their
// model when global.answer_requested_model_name is on: the name the client
// asked for. It is empty when the option is off or the request holds no asked
// name, and an answer then keeps the name it has.
func AnswerModelName(c *gin.Context) string {
	if c == nil || !model_setting.GetGlobalSettings().AnswerRequestedModelName {
		return ""
	}
	return common.GetContextKeyString(c, constant.ContextKeyOriginalModel)
}

// AnswerModel is the model an answer the gateway builds for the request
// declares: the given id, or the name the client asked for when
// global.answer_requested_model_name is on.
func (info *RelayInfo) AnswerModel(declared string) string {
	if info == nil || info.OriginModelName == "" || !model_setting.GetGlobalSettings().AnswerRequestedModelName {
		return declared
	}
	return info.OriginModelName
}

// AnswerModelInChunk returns one data line of a stream, or any other answer
// object, under the asked name: see AnswerModelInBody.
func AnswerModelInChunk(c *gin.Context, data string) string {
	name := AnswerModelName(c)
	if name == "" {
		return data
	}
	return nameAnswerModel(data, name, answerMembersOfBody)
}

// AnswerModelInBody returns a whole answer with the member that declares its
// model holding the name the client asked for, when the option is on. The
// member's value is the only part that changes: every other byte is the
// input's. A body that is no object, a body without the member and a member
// that is no string come back as they are, and so does the same key anywhere
// below the top of the object. The input is never written to.
func AnswerModelInBody(c *gin.Context, data []byte) []byte {
	name := AnswerModelName(c)
	if name == "" {
		return data
	}
	return nameAnswerModelBytes(data, name, answerMembersOfBody)
}

// AnswerModelInEvent returns the data of one event of a Messages or Responses
// stream under the asked name: the model of the message in message_start, and
// the model of the response in the events that carry the response. Any other
// event comes back as it is, unread.
func AnswerModelInEvent(c *gin.Context, eventType string, data string) string {
	members := answerMembersOfEvent(eventType)
	if members == nil {
		return data
	}
	name := AnswerModelName(c)
	if name == "" {
		return data
	}
	return nameAnswerModel(data, name, members)
}

// AnswerModelInSocketEvent is AnswerModelInEvent for a frame of the Responses
// WebSocket route or of the realtime route, whose type is a member of the
// frame. On the realtime route the frames that declare a model are the ones
// that carry the session.
func AnswerModelInSocketEvent(c *gin.Context, data []byte) []byte {
	name := AnswerModelName(c)
	if name == "" || !bytes.Contains(data, []byte(`"model"`)) {
		return data
	}
	members := answerMembersOfEvent(gjson.GetBytes(data, "type").String())
	if members == nil {
		return data
	}
	return nameAnswerModelBytes(data, name, members)
}

func answerMembersOfEvent(eventType string) []answerMember {
	switch eventType {
	case "message_start":
		return answerMembersOfMessage
	case "session.created", "session.updated":
		return answerMembersOfSession
	}
	// response.created, response.in_progress, response.completed,
	// response.failed and response.incomplete carry the response; the events
	// of its items and of their parts have a longer type and do not.
	if event, found := strings.CutPrefix(eventType, "response."); found && event != "" && !strings.Contains(event, ".") {
		return answerMembersOfResponse
	}
	return nil
}

// nameAnswerModel replaces the string value of each of the members with name
// and copies the rest of text. The cost is one pass over the text for the key
// and, where it is there, one more up to the member and one copy of the text.
func nameAnswerModel(text string, name string, members []answerMember) string {
	if !isJSONObject(text) {
		return text
	}
	name = answerModelText(name)
	for _, member := range members {
		if !strings.Contains(text, member.key) {
			continue
		}
		value := gjson.Get(text, member.path)
		start, end, found := answerModelValue(value, len(text))
		if found && text[start:end] == value.Raw && text[start+1:end-1] != name {
			text = text[:start+1] + name + text[end-1:]
		}
	}
	return text
}

// nameAnswerModelBytes is nameAnswerModel for a body held as bytes.
func nameAnswerModelBytes(text []byte, name string, members []answerMember) []byte {
	if !isJSONObject(text) {
		return text
	}
	name = answerModelText(name)
	for _, member := range members {
		if !bytes.Contains(text, []byte(member.key)) {
			continue
		}
		value := gjson.GetBytes(text, member.path)
		start, end, found := answerModelValue(value, len(text))
		if found && string(text[start:end]) == value.Raw && string(text[start+1:end-1]) != name {
			named := make([]byte, 0, len(text)-len(value.Raw)+len(name)+2)
			named = append(named, text[:start+1]...)
			named = append(named, name...)
			text = append(named, text[end-1:]...)
		}
	}
	return text
}

// answerModelText is name as it stands between the quotes of a JSON string.
func answerModelText(name string) string {
	for i := 0; i < len(name); i++ {
		if c := name[i]; c < ' ' || c > '~' || c == '"' || c == '\\' || c == '<' || c == '>' || c == '&' {
			quoted := gjson.AppendJSONString(nil, name)
			return string(quoted[1 : len(quoted)-1])
		}
	}
	return name
}

// answerModelValue is where the member's value stands, quotes included, in a
// text of the given size, when the member is there and is a string.
func answerModelValue(value gjson.Result, size int) (start int, end int, found bool) {
	start, end = value.Index, value.Index+len(value.Raw)
	return start, end, value.Type == gjson.String && start > 0 && end <= size && len(value.Raw) >= 2
}

func isJSONObject[T string | []byte](text T) bool {
	for i := 0; i < len(text); i++ {
		switch text[i] {
		case ' ', '\t', '\r', '\n':
		default:
			return text[i] == '{'
		}
	}
	return false
}
