package common

import (
	"math"
	"strconv"

	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/shopspring/decimal"
	"github.com/tidwall/gjson"
)

// Why a request was charged the table charge on a channel with
// upstream_cost_billing, as the administrator's log row says it: its group has
// no markup, its answer gave no usable cost, or, where the cost is a share of
// the table charge, the table charges the request nothing or its charge at a
// group ratio of 1 cannot be told.
const (
	UpstreamCostGroupNotNamed      = "group_not_named"
	UpstreamCostNoReaderMatched    = "no_reader_matched"
	UpstreamCostRequirementFailed  = "requirement_failed"
	UpstreamCostValueUnparsable    = "value_unparsable"
	UpstreamCostValueNotPositive   = "value_not_positive"
	UpstreamCostTableChargeZero    = "table_charge_zero"
	UpstreamCostTableChargeUnknown = "table_charge_unknown"
)

// UpstreamCostReading is what one of the channel's upstream_cost_billing
// readers found in the answer of the current attempt.
type UpstreamCostReading struct {
	// Cost is the reported cost in US dollars, usable when Reason is empty.
	Cost decimal.Decimal
	// Reason says why the reader's path was present without a usable cost.
	Reason string
}

// ObserveUpstreamCost runs the channel's upstream_cost_billing readers on a
// buffered answer or on one data line of a stream, as the upstream sent it,
// and keeps what they find for settlement. It reports whether a reader's path
// is present, so that a stream handler can keep a line that is no chunk of
// its format from the client. The first reader with a usable cost wins, and a
// usable cost is never replaced by a later reading without one.
func (info *RelayInfo) ObserveUpstreamCost(data string) bool {
	if info == nil || info.ChannelMeta == nil {
		return false
	}
	billing := info.ChannelOtherSettings.ChargesUpstreamCost()
	if billing == nil {
		return false
	}
	matched := false
	for _, reader := range billing.Readers {
		reading := readUpstreamCost(data, reader)
		if reading == nil {
			continue
		}
		matched = true
		usable := reading.Reason == ""
		if usable || info.UpstreamCost == nil || info.UpstreamCost.Reason != "" {
			info.UpstreamCost = reading
		}
		if usable {
			break
		}
	}
	return matched
}

// readUpstreamCost applies one reader to an answer or a stream data line.
// Nil means that the reader's path is absent. A cost counts when every
// required member equals its value and the cost, a JSON string or number, is
// a finite decimal above 0.
func readUpstreamCost(data string, reader dto.UpstreamCostReader) *UpstreamCostReading {
	value := gjson.Get(data, reader.Path)
	if !value.Exists() {
		return nil
	}
	for path, want := range reader.Require {
		got := gjson.Get(data, path)
		holds := false
		switch want := want.(type) {
		case string:
			holds = got.Type == gjson.String && got.Str == want
		case float64:
			holds = got.Type == gjson.Number && got.Num == want
		case bool:
			holds = got.Type == gjson.True && want || got.Type == gjson.False && !want
		}
		if !holds {
			return &UpstreamCostReading{Reason: UpstreamCostRequirementFailed}
		}
	}
	text := value.Raw
	switch value.Type {
	case gjson.String:
		text = value.Str
	case gjson.Number:
	default:
		return &UpstreamCostReading{Reason: UpstreamCostValueUnparsable}
	}
	// The decimal parser refuses what is no plain decimal number, and the
	// float parser what is beyond a finite one. The cost is kept as the
	// float's shortest decimal, which bounds its size.
	if _, err := decimal.NewFromString(text); err != nil {
		return &UpstreamCostReading{Reason: UpstreamCostValueUnparsable}
	}
	cost, err := strconv.ParseFloat(text, 64)
	if err != nil || math.IsNaN(cost) || math.IsInf(cost, 0) {
		return &UpstreamCostReading{Reason: UpstreamCostValueUnparsable}
	}
	if cost <= 0 {
		return &UpstreamCostReading{Reason: UpstreamCostValueNotPositive}
	}
	return &UpstreamCostReading{Cost: decimal.NewFromFloat(cost)}
}
