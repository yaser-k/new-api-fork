package billingexpr

import (
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/expr-lang/expr"
	"github.com/expr-lang/expr/ast"
	"github.com/expr-lang/expr/parser"
	"github.com/expr-lang/expr/vm"
)

// The display reader reads the prices a pricing page shows from an expression.
// It accepts exactly the shapes the web console's display adapters accept
// (web/src/features/pricing/lib/billing-expression/display.ts and the
// request-rule split in lib/billing-expr.ts): an ordered chain of token tiers,
// an audio and text pair, a per-image quantity, branches on the time of day and
// request multipliers. Any other expression has no displayed prices.

// DisplayCondition compares a token count with a literal: var is p, c or len.
type DisplayCondition struct {
	Var   string
	Op    string
	Value float64
}

// DisplayTimeCondition is a branch on the time of the request. The tier applies
// when the condition evaluates to Matches.
type DisplayTimeCondition struct {
	Condition string
	Matches   bool
	program   *vm.Program
}

// DisplayTier is one priced branch of an expression. Prices are per 1M tokens,
// keyed by token variable (p, c, cr, cc, cc1h, cc12h, img, img_cr, img_o, ai,
// ao); a request-priced tier has FixedPrice instead. Label is the tier's
// internal name.
type DisplayTier struct {
	Label          string
	Conditions     []DisplayCondition
	ConditionText  string
	TimeConditions []DisplayTimeCondition
	Prices         map[string]float64
	FixedPrice     *float64
	ImageCount     bool
}

// ExprDisplay is what the pricing page reads from an expression: its tiers in
// expression order and its request multipliers. Tiers is empty when the
// expression has no displayed prices.
type ExprDisplay struct {
	Tiers        []DisplayTier
	TimePricing  bool
	RequestRules []RequestRuleTrace
}

// CurrentTiers returns the tiers that apply at now. Without time branches it
// returns every tier.
func (d *ExprDisplay) CurrentTiers(now time.Time) []DisplayTier {
	if !d.TimePricing {
		return d.Tiers
	}
	current := make([]DisplayTier, 0, len(d.Tiers))
	for _, tier := range d.Tiers {
		matches := true
		for _, condition := range tier.TimeConditions {
			if evaluateTimeCondition(condition.program, now) != condition.Matches {
				matches = false
				break
			}
		}
		if matches {
			current = append(current, tier)
		}
	}
	return current
}

var (
	displayCacheMu sync.RWMutex
	displayCache   = make(map[string]*ExprDisplay, 64)
)

// ReadDisplay reads the displayed prices of an expression. The result is
// shared and must not be modified. An expression that does not compile has no
// tiers and no request rules.
func ReadDisplay(exprStr string) *ExprDisplay {
	displayCacheMu.RLock()
	display, ok := displayCache[exprStr]
	displayCacheMu.RUnlock()
	if ok {
		return display
	}
	display = readDisplay(exprStr)
	displayCacheMu.Lock()
	if len(displayCache) >= maxCacheSize {
		displayCache = make(map[string]*ExprDisplay, 64)
	}
	displayCache[exprStr] = display
	displayCacheMu.Unlock()
	return display
}

func readDisplay(exprStr string) *ExprDisplay {
	display := &ExprDisplay{}
	if _, ok := parseDisplayExpr(exprStr); !ok {
		return display
	}
	display.RequestRules = displayRequestRules(exprStr)
	billingExpr, _ := splitRequestRules(exprStr)
	tree, ok := parseDisplayExpr(billingExpr)
	if !ok {
		return display
	}
	if tiers, ok := readTokenTierChain(tree); ok {
		display.Tiers = tiers
		return display
	}
	if tiers, ok := timeTierBranches(tree, nil); ok {
		display.Tiers = tiers
		display.TimePricing = true
	}
	return display
}

// parseDisplayExpr returns the parsed tree of an expression that compiles as
// a billing expression.
func parseDisplayExpr(exprStr string) (ast.Node, bool) {
	version, body := ParseExprVersion(strings.TrimSpace(exprStr))
	if strings.TrimSpace(body) == "" {
		return nil, false
	}
	tree, err := parser.Parse(body)
	if err != nil {
		return nil, false
	}
	if ast.Find(tree.Node, func(node ast.Node) bool {
		identifier, ok := node.(*ast.IdentifierNode)
		return ok && identifier.Value == "fixed"
	}) != nil {
		if validateFixedPricingTree(tree.Node) != nil {
			return nil, false
		}
	}
	if _, err := expr.Compile(body, expr.Env(getCompileEnv(version)), expr.AsFloat64()); err != nil {
		return nil, false
	}
	return tree.Node, true
}

// displayRequestRules lists the request multipliers billing traces, in the
// order billing reports them.
func displayRequestRules(exprStr string) []RequestRuleTrace {
	version, body := ParseExprVersion(strings.TrimSpace(exprStr))
	patcher := &requestRulePatcher{}
	if _, err := expr.Compile(body, expr.Env(getCompileEnv(version)), expr.Patch(patcher), expr.AsFloat64()); err != nil {
		return nil
	}
	return patcher.requestRules
}

// isRequestRule reports whether node is a request multiplier: a condition on
// the request that selects a numeric multiplier or 1.
func isRequestRule(node ast.Node) bool {
	conditional, ok := node.(*ast.ConditionalNode)
	if !ok || !usesRequestProbe(conditional.Cond) {
		return false
	}
	_, ok = requestRuleNumber(conditional.Exp1)
	fallback, fallbackOK := requestRuleNumber(conditional.Exp2)
	return ok && fallbackOK && fallback == 1
}

// splitRequestRules separates request multipliers multiplied onto a single
// pricing expression, as the web console's splitBillingExprAndRequestRules
// does. Without such multipliers it returns the whole expression.
func splitRequestRules(exprStr string) (billingExpr, ruleExpr string) {
	trimmed := strings.TrimSpace(exprStr)
	parts := splitExpressionAtTopLevel(trimmed, "*")
	if len(parts) <= 1 {
		return trimmed, ""
	}
	var ruleParts, baseParts []string
	quantityParts := 0
	for _, part := range parts {
		if tree, ok := parseDisplayExpr(part); ok && isRequestRule(tree) {
			ruleParts = append(ruleParts, part)
			continue
		}
		baseParts = append(baseParts, part)
		if unwrapExpressionParens(part) == "image_count" {
			quantityParts++
		}
	}
	if len(ruleParts) == 0 || len(baseParts)-quantityParts != 1 {
		return trimmed, ""
	}
	for i, part := range baseParts {
		baseParts[i] = unwrapExpressionParens(part)
	}
	return strings.Join(baseParts, " * "), strings.Join(ruleParts, " * ")
}

// splitExpressionAtTopLevel splits source at operator outside brackets and
// strings. A top-level conditional is never split.
func splitExpressionAtTopLevel(source, operator string) []string {
	var parts []string
	start, depth := 0, 0
	var quote byte
	for i := 0; i < len(source); i++ {
		char := source[i]
		if quote != 0 {
			if char == '\\' {
				i++
				continue
			}
			if char == quote {
				quote = 0
			}
			continue
		}
		switch char {
		case '"', '\'':
			quote = char
			continue
		case '(', '[', '{':
			depth++
		case ')', ']', '}':
			depth--
		}
		if depth != 0 {
			continue
		}
		if char == '?' {
			return []string{strings.TrimSpace(source)}
		}
		if strings.HasPrefix(source[i:], operator) {
			parts = append(parts, strings.TrimSpace(source[start:i]))
			start = i + len(operator)
			i += len(operator) - 1
		}
	}
	parts = append(parts, strings.TrimSpace(source[start:]))
	nonEmpty := parts[:0]
	for _, part := range parts {
		if part != "" {
			nonEmpty = append(nonEmpty, part)
		}
	}
	return nonEmpty
}

// unwrapExpressionParens removes parentheses that enclose the whole source.
func unwrapExpressionParens(source string) string {
	expression := strings.TrimSpace(source)
	for strings.HasPrefix(expression, "(") && strings.HasSuffix(expression, ")") {
		depth := 0
		var quote byte
		closesAtEnd := false
		for i := 0; i < len(expression); i++ {
			char := expression[i]
			if quote != 0 {
				if char == '\\' {
					i++
					continue
				}
				if char == quote {
					quote = 0
				}
				continue
			}
			if char == '"' || char == '\'' {
				quote = char
				continue
			}
			if char == '(' {
				depth++
			}
			if char == ')' {
				depth--
			}
			if depth == 0 {
				closesAtEnd = i == len(expression)-1
				break
			}
		}
		if !closesAtEnd {
			break
		}
		expression = strings.TrimSpace(expression[1 : len(expression)-1])
	}
	return expression
}

func flattenBinary(node ast.Node, operator string) []ast.Node {
	binary, ok := node.(*ast.BinaryNode)
	if !ok || binary.Operator != operator {
		return []ast.Node{node}
	}
	return append(flattenBinary(binary.Left, operator), flattenBinary(binary.Right, operator)...)
}

func numberLiteral(node ast.Node) (float64, bool) {
	return requestRuleNumber(node)
}

func identifierName(node ast.Node) (string, bool) {
	identifier, ok := node.(*ast.IdentifierNode)
	if !ok {
		return "", false
	}
	return identifier.Value, true
}

func callName(node ast.Node) (string, []ast.Node, bool) {
	switch call := node.(type) {
	case *ast.CallNode:
		name, ok := identifierName(call.Callee)
		return name, call.Arguments, ok
	case *ast.BuiltinNode:
		return call.Name, call.Arguments, true
	}
	return "", nil, false
}

func tokenConditions(node ast.Node) ([]DisplayCondition, bool) {
	var conditions []DisplayCondition
	for _, part := range flattenBinary(node, "&&") {
		binary, ok := part.(*ast.BinaryNode)
		if !ok {
			return nil, false
		}
		switch binary.Operator {
		case "<", "<=", ">", ">=":
		default:
			return nil, false
		}
		name, ok := identifierName(binary.Left)
		if !ok || (name != "p" && name != "c" && name != "len") {
			return nil, false
		}
		value, ok := numberLiteral(binary.Right)
		if !ok || value < 0 {
			return nil, false
		}
		conditions = append(conditions, DisplayCondition{Var: name, Op: binary.Operator, Value: value})
	}
	return conditions, true
}

func nonnegativePriceLiteral(node ast.Node) (float64, bool) {
	if value, ok := numberLiteral(node); ok {
		return value, value >= 0
	}
	unary, ok := node.(*ast.UnaryNode)
	if !ok || unary.Operator != "-" {
		return 0, false
	}
	if value, ok := numberLiteral(unary.Node); ok && value == 0 {
		return math.Copysign(0, -1), true
	}
	return 0, false
}

func isZeroLiteral(node ast.Node) bool {
	value, ok := numberLiteral(node)
	return ok && value == 0
}

func tokenTier(node ast.Node, conditions []DisplayCondition) (DisplayTier, bool) {
	name, args, ok := callName(node)
	if !ok || name != "tier" || len(args) != 2 {
		return DisplayTier{}, false
	}
	label, ok := args[0].(*ast.StringNode)
	if !ok {
		return DisplayTier{}, false
	}
	tier := DisplayTier{Label: label.Value, Conditions: conditions, Prices: map[string]float64{}}
	if bodyName, bodyArgs, ok := callName(args[1]); ok && bodyName == "fixed" && len(bodyArgs) == 1 {
		if price, ok := numberLiteral(bodyArgs[0]); ok {
			tier.FixedPrice = &price
			return tier, true
		}
	}
	for _, term := range flattenBinary(args[1], "+") {
		product, ok := term.(*ast.BinaryNode)
		if !ok || product.Operator != "*" {
			return DisplayTier{}, false
		}
		input := product.Left
		price, ok := nonnegativePriceLiteral(product.Right)
		if !ok {
			if price, ok = nonnegativePriceLiteral(product.Left); !ok {
				return DisplayTier{}, false
			}
			input = product.Right
		}
		variable, ok := identifierName(input)
		if !ok || variable == "len" || variable == "image_count" {
			// max(len - ai, 0): the text part of the prompt.
			maxName, maxArgs, isCall := callName(input)
			if !isCall || maxName != "max" || len(maxArgs) != 2 {
				return DisplayTier{}, false
			}
			remainder := maxArgs[0]
			if isZeroLiteral(remainder) {
				remainder = maxArgs[1]
			} else if !isZeroLiteral(maxArgs[1]) {
				return DisplayTier{}, false
			}
			difference, ok := remainder.(*ast.BinaryNode)
			if !ok || difference.Operator != "-" {
				return DisplayTier{}, false
			}
			left, leftOK := identifierName(difference.Left)
			right, rightOK := identifierName(difference.Right)
			if !leftOK || !rightOK || left != "len" || right != "ai" {
				return DisplayTier{}, false
			}
			variable = "p"
		}
		if _, duplicate := tier.Prices[variable]; duplicate {
			return DisplayTier{}, false
		}
		tier.Prices[variable] = price
	}
	if len(tier.Prices) == 0 {
		return DisplayTier{}, false
	}
	return tier, true
}

// readTokenTierChain reads an ordered chain of token tiers: conditions on
// token counts, each selecting a tier, and a last tier for every other request.
func readTokenTierChain(node ast.Node) ([]DisplayTier, bool) {
	if conditional, ok := node.(*ast.ConditionalNode); ok {
		if either, ok := conditional.Cond.(*ast.BinaryNode); ok && either.Operator == "||" {
			present := map[string]bool{}
			for _, part := range []ast.Node{either.Left, either.Right} {
				comparison, ok := part.(*ast.BinaryNode)
				if !ok || comparison.Operator != ">" || !isZeroLiteral(comparison.Right) {
					continue
				}
				if name, ok := identifierName(comparison.Left); ok && (name == "ai" || name == "ao") {
					present[name] = true
				}
			}
			if len(present) == 2 {
				audio, audioOK := tokenTier(conditional.Exp1, nil)
				text, textOK := tokenTier(conditional.Exp2, nil)
				if audioOK && textOK {
					audio.ConditionText = "Audio requests"
					text.ConditionText = "Text-only requests"
					return []DisplayTier{audio, text}, true
				}
			}
		}
	}
	if product, ok := node.(*ast.BinaryNode); ok && product.Operator == "*" {
		for _, pair := range [][2]ast.Node{{product.Left, product.Right}, {product.Right, product.Left}} {
			if name, ok := identifierName(pair[0]); ok && name == "image_count" {
				tiers, ok := readTokenTierChain(pair[1])
				if !ok {
					return nil, false
				}
				for i := range tiers {
					tiers[i].ImageCount = true
				}
				return tiers, true
			}
		}
	}
	var tiers []DisplayTier
	remaining := node
	for {
		conditional, ok := remaining.(*ast.ConditionalNode)
		if !ok {
			break
		}
		conditions, ok := tokenConditions(conditional.Cond)
		if !ok {
			return nil, false
		}
		tier, ok := tokenTier(conditional.Exp1, conditions)
		if !ok {
			return nil, false
		}
		tiers = append(tiers, tier)
		remaining = conditional.Exp2
	}
	fallback, ok := tokenTier(remaining, nil)
	if !ok {
		return nil, false
	}
	return append(tiers, fallback), true
}

var timeFunctions = map[string]bool{"hour": true, "minute": true, "weekday": true, "month": true, "day": true}

// isTimeCondition reports whether node reads only the time of the request:
// time functions and math helpers over literals.
func isTimeCondition(node ast.Node) bool {
	usesTime, valid := false, true
	var visit func(ast.Node)
	visit = func(part ast.Node) {
		if !valid {
			return
		}
		switch typed := part.(type) {
		case *ast.CallNode, *ast.BuiltinNode:
			name, args, ok := callName(typed)
			switch {
			case !ok:
				valid = false
			case timeFunctions[name]:
				usesTime = true
			case name != "min" && name != "max" && name != "abs" && name != "ceil" && name != "floor":
				valid = false
			}
			for _, arg := range args {
				visit(arg)
			}
		case *ast.BinaryNode:
			visit(typed.Left)
			visit(typed.Right)
		case *ast.UnaryNode:
			visit(typed.Node)
		case *ast.ConditionalNode:
			visit(typed.Cond)
			visit(typed.Exp1)
			visit(typed.Exp2)
		case *ast.IntegerNode, *ast.FloatNode, *ast.StringNode, *ast.BoolNode:
		default:
			valid = false
		}
	}
	visit(node)
	return valid && usesTime
}

func timeTierBranches(node ast.Node, path []DisplayTimeCondition) ([]DisplayTier, bool) {
	if conditional, ok := node.(*ast.ConditionalNode); ok && isTimeCondition(conditional.Cond) {
		condition := conditional.Cond.String()
		program, err := expr.Compile(condition, expr.Env(timeConditionEnv(time.Time{})), expr.AsBool())
		if err != nil {
			return nil, false
		}
		yes, yesOK := timeTierBranches(conditional.Exp1, appendTimeCondition(path, DisplayTimeCondition{Condition: condition, Matches: true, program: program}))
		no, noOK := timeTierBranches(conditional.Exp2, appendTimeCondition(path, DisplayTimeCondition{Condition: condition, Matches: false, program: program}))
		if !yesOK || !noOK {
			return nil, false
		}
		return append(yes, no...), true
	}
	tiers, ok := readTokenTierChain(node)
	if !ok || len(path) == 0 {
		return nil, false
	}
	description := make([]string, 0, len(path))
	for _, condition := range path {
		if condition.Matches {
			description = append(description, "("+condition.Condition+")")
		} else {
			description = append(description, "!("+condition.Condition+")")
		}
	}
	timeDescription := strings.Join(description, " && ")
	for i := range tiers {
		parts := []string{timeDescription}
		for _, condition := range tiers[i].Conditions {
			parts = append(parts, fmt.Sprintf("%s %s %s", condition.Var, condition.Op, FormatJSNumber(condition.Value)))
		}
		tiers[i].TimeConditions = path
		tiers[i].ConditionText = strings.Join(parts, " && ")
	}
	return tiers, true
}

func appendTimeCondition(path []DisplayTimeCondition, condition DisplayTimeCondition) []DisplayTimeCondition {
	return append(path[:len(path):len(path)], condition)
}

// timeConditionEnv evaluates time functions at now, in the named zone, as
// billing does at the time of the request.
func timeConditionEnv(now time.Time) map[string]any {
	at := func(tz string) time.Time {
		tz = strings.TrimSpace(tz)
		if tz == "" {
			return now.UTC()
		}
		location, err := time.LoadLocation(tz)
		if err != nil {
			return now.UTC()
		}
		return now.In(location)
	}
	return map[string]any{
		"hour":    func(tz string) int { return at(tz).Hour() },
		"minute":  func(tz string) int { return at(tz).Minute() },
		"weekday": func(tz string) int { return int(at(tz).Weekday()) },
		"month":   func(tz string) int { return int(at(tz).Month()) },
		"day":     func(tz string) int { return at(tz).Day() },
		"max":     math.Max,
		"min":     math.Min,
		"abs":     math.Abs,
		"ceil":    math.Ceil,
		"floor":   math.Floor,
	}
}

func evaluateTimeCondition(program *vm.Program, now time.Time) bool {
	if program == nil {
		return false
	}
	out, err := expr.Run(program, timeConditionEnv(now))
	if err != nil {
		return false
	}
	matched, _ := out.(bool)
	return matched
}

// FormatJSNumber writes a number as JavaScript's String(number) does, so text
// built here reads the same as text the web console builds.
func FormatJSNumber(value float64) string {
	if value == 0 {
		return "0"
	}
	if math.IsNaN(value) {
		return "NaN"
	}
	if math.IsInf(value, 1) {
		return "Infinity"
	}
	if math.IsInf(value, -1) {
		return "-Infinity"
	}
	if magnitude := math.Abs(value); magnitude >= 1e21 || magnitude < 1e-6 {
		text := strconv.FormatFloat(value, 'e', -1, 64)
		mantissa, exponent, _ := strings.Cut(text, "e")
		if exponent[0] == '+' {
			return mantissa + "e+" + strings.TrimLeft(exponent[1:], "0")
		}
		return mantissa + "e-" + strings.TrimLeft(exponent[1:], "0")
	}
	return strconv.FormatFloat(value, 'f', -1, 64)
}

// TaskDisplayField is what the task display reader knows of a usage field a
// plugin declares: its type (number, enum or boolean), the unit of a number
// and the values of an enum.
type TaskDisplayField struct {
	Type string
	Unit string
	Enum []string
}

// TaskDisplayCondition selects a task tier: the usage field has Value, an
// enum value or "true" / "false".
type TaskDisplayCondition struct {
	Field string
	Value string
}

// TaskDisplayTier is one tier of a task usage expression: the conditions that
// select it, all of which must hold, a USD price per task and a USD price per
// unit of each numeric usage field it bills, per 1M tokens for a token field.
// Label is the tier's internal name.
type TaskDisplayTier struct {
	Label      string
	Conditions []TaskDisplayCondition
	Constant   float64
	UnitPrices map[string]float64
}

// ReadTaskDisplay reads the tiers of a task usage expression in the canonical
// shape the console's editor writes (see "Task Usage Expressions" in expr.md),
// as the console's readTaskTierChain reads it: conditions compare declared
// enum or boolean fields with literals, joined by &&, and each tier is an
// optional constant plus u("<number field>") * <unit price> terms, a token
// field's divided by 1000000. A branch no request can select is skipped, as
// are conditions and prices on fields the schema no longer declares, and a
// branch without conditions ends the chain. Request multipliers are read by
// ReadDisplay. Any other expression has no tiers.
func ReadTaskDisplay(exprStr string, schema map[string]TaskDisplayField) []TaskDisplayTier {
	if len(schema) == 0 {
		return nil
	}
	if _, ok := parseDisplayExpr(exprStr); !ok {
		return nil
	}
	billingExpr, _ := splitRequestRules(exprStr)
	node, ok := parseDisplayExpr(billingExpr)
	if !ok {
		return nil
	}
	var tiers []TaskDisplayTier
	for {
		conditional, isConditional := node.(*ast.ConditionalNode)
		if !isConditional {
			break
		}
		conditions, reachable, ok := taskConditions(conditional.Cond, schema)
		if !ok {
			return nil
		}
		for _, earlier := range tiers {
			if reachable && taskConditionsCover(earlier.Conditions, conditions) {
				reachable = false
			}
		}
		if reachable {
			tier, ok := taskTier(conditional.Exp1, conditions, schema)
			if !ok {
				return nil
			}
			tiers = append(tiers, tier)
			if len(conditions) == 0 {
				return tiers
			}
		}
		node = conditional.Exp2
	}
	fallback, ok := taskTier(node, nil, schema)
	if !ok {
		return nil
	}
	return append(tiers, fallback)
}

// taskConditionsCover reports whether every condition of earlier is among
// conditions, so a branch on conditions is never reached after earlier.
func taskConditionsCover(earlier, conditions []TaskDisplayCondition) bool {
	for _, condition := range earlier {
		if !slices.Contains(conditions, condition) {
			return false
		}
	}
	return true
}

func taskConditions(node ast.Node, schema map[string]TaskDisplayField) (conditions []TaskDisplayCondition, reachable, ok bool) {
	reachable = true
	for _, part := range flattenBinary(node, "&&") {
		comparison, isBinary := part.(*ast.BinaryNode)
		if !isBinary || comparison.Operator != "==" {
			return nil, false, false
		}
		field, isUsage := usageField(comparison.Left)
		if !isUsage {
			return nil, false, false
		}
		definition, declared := schema[field]
		var value string
		switch literal := comparison.Right.(type) {
		case *ast.StringNode:
			if declared && (definition.Type == "boolean" || len(definition.Enum) == 0) {
				return nil, false, false
			}
			if declared && !slices.Contains(definition.Enum, literal.Value) {
				reachable = false
			}
			value = literal.Value
		case *ast.BoolNode:
			// A plugin reports a boolean its schema dropped as false.
			if !declared {
				reachable = reachable && !literal.Value
				continue
			}
			if definition.Type != "boolean" {
				return nil, false, false
			}
			value = strconv.FormatBool(literal.Value)
		default:
			return nil, false, false
		}
		if declared {
			conditions = append(conditions, TaskDisplayCondition{Field: field, Value: value})
		}
	}
	return conditions, reachable, true
}

// usageField returns the field a u("<field>") call reads.
func usageField(node ast.Node) (string, bool) {
	name, args, ok := callName(node)
	if !ok || name != "u" || len(args) != 1 {
		return "", false
	}
	field, ok := args[0].(*ast.StringNode)
	if !ok {
		return "", false
	}
	return field.Value, true
}

func taskTier(node ast.Node, conditions []TaskDisplayCondition, schema map[string]TaskDisplayField) (TaskDisplayTier, bool) {
	name, args, ok := callName(node)
	if !ok || name != "tier" || len(args) != 2 {
		return TaskDisplayTier{}, false
	}
	label, ok := args[0].(*ast.StringNode)
	if !ok {
		return TaskDisplayTier{}, false
	}
	tier := TaskDisplayTier{Label: label.Value, Conditions: conditions, UnitPrices: map[string]float64{}}
	hasConstant := false
	for _, term := range flattenBinary(args[1], "+") {
		if constant, isConstant := nonnegativePriceLiteral(term); isConstant {
			if hasConstant {
				return TaskDisplayTier{}, false
			}
			hasConstant, tier.Constant = true, constant
			continue
		}
		scaled := false
		if quotient, isQuotient := term.(*ast.BinaryNode); isQuotient && quotient.Operator == "/" {
			if divisor, isNumber := numberLiteral(quotient.Right); !isNumber || divisor != 1000000 {
				return TaskDisplayTier{}, false
			}
			term, scaled = quotient.Left, true
		}
		product, isProduct := term.(*ast.BinaryNode)
		if !isProduct || product.Operator != "*" {
			return TaskDisplayTier{}, false
		}
		field, isUsage := usageField(product.Left)
		price, isPrice := nonnegativePriceLiteral(product.Right)
		if !isUsage || !isPrice {
			return TaskDisplayTier{}, false
		}
		definition, declared := schema[field]
		// A plugin reports a quantity its schema dropped as zero.
		if !declared {
			continue
		}
		if _, duplicate := tier.UnitPrices[field]; duplicate || definition.Type != "number" || definition.Unit == "" || (definition.Unit == "token") != scaled {
			return TaskDisplayTier{}, false
		}
		tier.UnitPrices[field] = price
	}
	if len(tier.UnitPrices) == 0 {
		return TaskDisplayTier{}, false
	}
	return tier, true
}
