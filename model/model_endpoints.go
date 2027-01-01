package model

import (
	"slices"
	"strings"
	"sync"

	"github.com/MoeForge/moego/ojson"
	"github.com/QuantumNous/new-api/common"
)

// maxEndpointExampleMembers is how many members an endpoint's example may have.
const maxEndpointExampleMembers = 8

// modelEndpoint is one entry of a model row's endpoints object: a request of
// Type the row adds to its models or, when Removed, an inferred type it takes
// off them. Example holds the body members a sample request of Type shows, in
// the order the row writes them; it is nil when there is none.
type modelEndpoint struct {
	Type    string
	Removed bool
	Info    common.EndpointInfo
	Example common.RawMessage
}

// endpointEntries reads the row's endpoints object in the order it is written.
// The array form and anything that is no object give none, and an entry that is
// neither null, a path nor an object is left out.
func (mi *Model) endpointEntries() []modelEndpoint {
	if strings.TrimSpace(mi.Endpoints) == "" {
		return nil
	}
	var values map[string]any
	if err := common.UnmarshalJsonStr(mi.Endpoints, &values); err != nil {
		return nil
	}
	entries := make([]modelEndpoint, 0, len(values))
	for _, member := range orderedJSONMembers(ojson.Parse(mi.Endpoints)) {
		entry := modelEndpoint{Type: member.name, Info: common.EndpointInfo{Method: "POST"}}
		switch value := values[member.name].(type) {
		case nil:
			entry.Removed = true
		case string:
			entry.Info.Path = value
		case map[string]any:
			entry.Info.Path, _ = value["path"].(string)
			if method, ok := value["method"].(string); ok {
				entry.Info.Method = strings.ToUpper(method)
			}
			entry.Example = mi.endpointExample(member)
		default:
			continue
		}
		entries = append(entries, entry)
	}
	return entries
}

// reportedEndpointExamples holds the examples already logged as partly left
// out: the pricing is built again every minute.
var reportedEndpointExamples sync.Map

// endpointExample returns the example of an endpoint entry: its first eight
// members that are a text, a number or a boolean. Anything else in it is left
// out and logged once.
func (mi *Model) endpointExample(endpoint jsonMember) common.RawMessage {
	members := orderedJSONMembers(endpoint.value)
	position := slices.IndexFunc(members, func(member jsonMember) bool { return member.name == "example" })
	if position < 0 {
		return nil
	}
	value := members[position].value
	given := orderedJSONMembers(value)
	kept := make([]string, 0, min(len(given), maxEndpointExampleMembers))
	for _, member := range given {
		switch member.value.Type {
		case ojson.String, ojson.Number, ojson.True, ojson.False:
			if len(kept) < maxEndpointExampleMembers {
				kept = append(kept, member.rawName+":"+member.value.Raw)
			}
		}
	}
	if !value.IsObject() || len(kept) < len(given) {
		if _, reported := reportedEndpointExamples.LoadOrStore([3]string{mi.ModelName, endpoint.name, value.Raw}, true); !reported {
			common.SysLog(common.LogText("model row %q: the example of endpoint %q may hold up to %d texts, numbers and booleans; the rest is left out",
				mi.ModelName, endpoint.name, maxEndpointExampleMembers))
		}
	}
	if len(kept) == 0 {
		return nil
	}
	return common.RawMessage("{" + strings.Join(kept, ",") + "}")
}

type jsonMember struct {
	name    string
	rawName string
	value   ojson.Result
}

// orderedJSONMembers lists the members of a JSON object as they are written. A
// repeated name keeps its first place and its last value.
func orderedJSONMembers(object ojson.Result) []jsonMember {
	if !object.IsObject() {
		return nil
	}
	var members []jsonMember
	object.ForEach(func(key, value ojson.Result) bool {
		name := key.String()
		if position := slices.IndexFunc(members, func(member jsonMember) bool { return member.name == name }); position >= 0 {
			members[position].value = value
		} else {
			members = append(members, jsonMember{name: name, rawName: key.Raw, value: value})
		}
		return true
	})
	return members
}
