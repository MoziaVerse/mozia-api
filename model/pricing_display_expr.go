package model

import (
	"crypto/sha256"
	"fmt"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/pkg/billingexpr"
	"github.com/QuantumNous/new-api/pkg/jsplugin"
	"github.com/QuantumNous/new-api/setting/billing_setting"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/expr-lang/expr/ast"
	"github.com/expr-lang/expr/parser"
)

type tokenDimensionMeta struct {
	variable string
	key      string
	label    string
}

var tokenDimensions = []tokenDimensionMeta{
	{"p", "input", "输入 Token"},
	{"c", "output", "输出 Token"},
	{"cr", "cache_read", "缓存读取"},
	{"cc", "cache_write", "缓存写入"},
	{"cc1h", "cache_write_1h", "缓存写入（1 小时）"},
	{"cc12h", "cache_write_12h", "缓存写入（12 小时）"},
	{"img", "image_input", "图片输入"},
	{"img_cr", "image_cache_read", "图片缓存读取"},
	{"img_o", "image_output", "图片输出"},
	{"ai", "audio_input", "音频输入"},
	{"ao", "audio_output", "音频输出"},
}

type exprBranch struct {
	keySuffix   string
	labelPrefix string
	condition   string
	note        string
	leaf        ast.Node
}

type lenConstraint struct {
	op    string // "<", "<=", ">", ">="
	value float64
}

type displayPredicate struct {
	key, label string
	// Simple equality checks can display a compact "other resolution" else path.
	excludesResolution bool
}

type BillingExprDiscountSummary struct {
	Matched     bool   `json:"matched"`
	Complete    bool   `json:"complete"`
	Uniform     bool   `json:"uniform"`
	MinDiscount string `json:"min_discount,omitempty"`
	MaxDiscount string `json:"max_discount,omitempty"`
	Method      string `json:"method,omitempty"` // "items" | "probe"
}

type BillingExprPreviewRequest struct {
	ModelName       string `json:"model_name"`
	BillingExpr     string `json:"billing_expr"`
	Currency        string `json:"currency"`
	CompareTarget   string `json:"compare_target,omitempty"` // "" | "platform" | "official" | "expr"
	CompareExpr     string `json:"compare_expr,omitempty"`
	CompareCurrency string `json:"compare_currency,omitempty"`
}

type BillingExprPreviewResult struct {
	Valid             bool                        `json:"valid"`
	Error             string                      `json:"error,omitempty"`
	Currency          string                      `json:"currency"`
	USDExchangeRate   float64                     `json:"usd_exchange_rate"`
	Items             []PricingDisplayItem        `json:"items"`
	IsDynamicFallback bool                        `json:"is_dynamic_fallback"`
	Comparison        *BillingExprDiscountSummary `json:"comparison,omitempty"`
	ComparisonItems   []PricingDisplayItem        `json:"comparison_items,omitempty"`
}

// extractExprPricingItems parses canonical billingexpr expressions into
// structured PricingDisplayItems scaled to USD (or caller's unit via scale).
// Returns nil when the expression uses constructs that cannot be represented
// faithfully as flat display items (caller falls back to "dynamic").
func extractExprPricingItems(expression string, scale float64, usageSchema map[string]jsplugin.UsageFieldSchema) []PricingDisplayItem {
	expression = strings.TrimSpace(expression)
	if expression == "" || math.IsNaN(scale) || math.IsInf(scale, 0) || scale < 0 {
		return nil
	}
	if _, err := billingexpr.CompileFromCache(expression); err != nil {
		return nil
	}
	_, body := billingexpr.ParseExprVersion(expression)
	tree, err := parser.Parse(body)
	if err != nil {
		return nil
	}

	node, multiplier, perImage, ok := unwrapOuterMultipliers(tree.Node)
	if !ok {
		return nil
	}
	totalScale := scale * multiplier
	if math.IsNaN(totalScale) || math.IsInf(totalScale, 0) || totalScale < 0 {
		return nil
	}

	branches, ok := flattenExprBranches(node, usageSchema)
	if !ok || len(branches) == 0 {
		return nil
	}

	items := make([]PricingDisplayItem, 0, len(branches)*3)
	for _, branch := range branches {
		branchItems, ok := extractLeafPricingItems(branch, totalScale, perImage, usageSchema)
		if !ok || len(branchItems) == 0 {
			if len(branches) == 1 {
				return nil
			}
			common.SysLog("pricing_display reason=unsupported_expression scope=tier")
			items = append(items, PricingDisplayItem{Key: appendKeySuffix("dynamic", branch.keySuffix), Item: "此档暂时无法完整报价", Unit: "dynamic", Condition: branch.condition, Note: "该条件下的费用待确认"})
			continue
		}
		items = append(items, branchItems...)
	}
	return items
}

func unwrapOuterMultipliers(node ast.Node) (ast.Node, float64, bool, bool) {
	scale := 1.0
	perImage := false
	for {
		binary, ok := node.(*ast.BinaryNode)
		if !ok || binary.Operator != "*" {
			break
		}
		// Keep single-term multiplication like `p * 3` or `u("seconds") * 0.4` intact.
		if isSinglePricingTerm(binary) {
			break
		}
		if ratio, valid := pricingNumber(binary.Right); valid {
			scale *= ratio
			node = binary.Left
			continue
		}
		if ratio, valid := pricingNumber(binary.Left); valid {
			scale *= ratio
			node = binary.Right
			continue
		}
		if ident, isIdent := binary.Right.(*ast.IdentifierNode); isIdent && ident.Value == "image_count" && !perImage {
			perImage = true
			node = binary.Left
			continue
		}
		if ident, isIdent := binary.Left.(*ast.IdentifierNode); isIdent && ident.Value == "image_count" && !perImage {
			perImage = true
			node = binary.Right
			continue
		}
		return nil, 0, false, false
	}
	return node, scale, perImage, true
}

func isSinglePricingTerm(node ast.Node) bool {
	binary, ok := node.(*ast.BinaryNode)
	if !ok || binary.Operator != "*" {
		return false
	}
	if ident, ok := binary.Left.(*ast.IdentifierNode); ok && ident.Value != "image_count" {
		return true
	}
	if ident, ok := binary.Right.(*ast.IdentifierNode); ok && ident.Value != "image_count" {
		return true
	}
	_, ok = parseUsageMul(binary)
	return ok
}

func flattenExprBranches(node ast.Node, schema map[string]jsplugin.UsageFieldSchema) ([]exprBranch, bool) {
	cond, isCond := node.(*ast.ConditionalNode)
	if !isCond {
		return []exprBranch{{
			condition: "全部请求",
			leaf:      node,
		}}, true
	}

	// 1. Time-based conditional (preserves existing time_tier keys & formatting).
	if schedule := pricingTimeSchedule(cond.Cond); schedule != "" {
		// Time schedule supports two leaf branches.
		if _, leftNested := cond.Exp1.(*ast.ConditionalNode); leftNested {
			return nil, false
		}
		if _, rightNested := cond.Exp2.(*ast.ConditionalNode); rightNested {
			return nil, false
		}
		return []exprBranch{
			{
				keySuffix: "time_tier=0",
				condition: schedule,
				note:      "按结算时所在时段计费",
				leaf:      cond.Exp1,
			},
			{
				keySuffix: "time_tier=1",
				condition: "除「" + schedule + "」以外的时段",
				note:      "按结算时所在时段计费",
				leaf:      cond.Exp2,
			},
		}, true
	}

	// 2. Context length (`len`) conditional tree.
	if branches, ok := flattenLenBranches(node, nil); ok {
		return branches, true
	}

	// 3. Task usage enum/bool (`u(...)`) conditional tree.
	if branches, ok := flattenEnumBranches(node, nil, schema); ok {
		return branches, true
	}

	return nil, false
}

func flattenLenBranches(node ast.Node, inherited []lenConstraint) ([]exprBranch, bool) {
	cond, isCond := node.(*ast.ConditionalNode)
	if !isCond {
		if len(inherited) == 0 {
			return nil, false
		}
		key, label := formatLenConstraints(inherited)
		return []exprBranch{{
			keySuffix: key,
			condition: label,
			note:      "按完整输入上下文长度分档",
			leaf:      node,
		}}, true
	}

	pos, neg, ok := parseLenCondition(cond.Cond)
	if !ok {
		return nil, false
	}
	leftInherited := mergeLenConstraints(inherited, pos)
	leftBranches, ok := flattenLenBranches(cond.Exp1, leftInherited)
	if !ok {
		return nil, false
	}
	rightInherited := mergeLenConstraints(inherited, neg)
	rightBranches, ok := flattenLenBranches(cond.Exp2, rightInherited)
	if !ok {
		return nil, false
	}
	return append(leftBranches, rightBranches...), true
}

func parseLenCondition(node ast.Node) (pos []lenConstraint, neg []lenConstraint, ok bool) {
	binary, isBinary := node.(*ast.BinaryNode)
	if !isBinary {
		return nil, nil, false
	}

	op := binary.Operator
	var val float64
	if ident, ok := binary.Left.(*ast.IdentifierNode); ok && ident.Value == "len" {
		num, valid := pricingNumber(binary.Right)
		if !valid {
			return nil, nil, false
		}
		val = num
	} else if ident, ok := binary.Right.(*ast.IdentifierNode); ok && ident.Value == "len" {
		num, valid := pricingNumber(binary.Left)
		if !valid {
			return nil, nil, false
		}
		val = num
		op = flipComparisonOp(op)
	} else {
		return nil, nil, false
	}

	negOp := negateComparisonOp(op)
	if negOp == "" {
		return nil, nil, false
	}
	return []lenConstraint{{op: op, value: val}}, []lenConstraint{{op: negOp, value: val}}, true
}

func flipComparisonOp(op string) string {
	switch op {
	case "<":
		return ">"
	case "<=":
		return ">="
	case ">":
		return "<"
	case ">=":
		return "<="
	default:
		return ""
	}
}

func negateComparisonOp(op string) string {
	switch op {
	case "<":
		return ">="
	case "<=":
		return ">"
	case ">":
		return "<="
	case ">=":
		return "<"
	default:
		return ""
	}
}

func mergeLenConstraints(existing, added []lenConstraint) []lenConstraint {
	if len(added) == 0 {
		out := make([]lenConstraint, len(existing))
		copy(out, existing)
		return out
	}
	combined := make([]lenConstraint, 0, len(existing)+len(added))
	combined = append(combined, existing...)
	combined = append(combined, added...)

	// Tighten to at most one lower bound and one upper bound when possible.
	var lower *lenConstraint
	var upper *lenConstraint
	for i := range combined {
		c := combined[i]
		switch c.op {
		case ">", ">=":
			if lower == nil || c.value > lower.value || (c.value == lower.value && c.op == ">") {
				copyC := c
				lower = &copyC
			}
		case "<", "<=":
			if upper == nil || c.value < upper.value || (c.value == upper.value && c.op == "<") {
				copyC := c
				upper = &copyC
			}
		}
	}
	result := make([]lenConstraint, 0, 2)
	if lower != nil {
		result = append(result, *lower)
	}
	if upper != nil {
		result = append(result, *upper)
	}
	return result
}

func formatLenConstraints(constraints []lenConstraint) (key string, label string) {
	if len(constraints) == 0 {
		return "len_else", "其他上下文长度"
	}
	keyParts := make([]string, 0, len(constraints))
	labelParts := make([]string, 0, len(constraints))
	for _, c := range constraints {
		keyParts = append(keyParts, "len"+c.op+strconv.FormatFloat(c.value, 'f', -1, 64))
		symbol := c.op
		switch c.op {
		case "<=":
			symbol = "≤"
		case ">=":
			symbol = "≥"
		}
		labelParts = append(labelParts, symbol+" "+formatTokenThreshold(c.value))
	}
	return strings.Join(keyParts, "&"), "输入上下文 " + strings.Join(labelParts, " 且 ")
}

func formatTokenThreshold(value float64) string {
	if value >= 1_000_000 && math.Mod(value, 1_000_000) == 0 {
		return fmt.Sprintf("%.0fM", value/1_000_000)
	}
	if value >= 1_000 && math.Mod(value, 1_000) == 0 {
		return fmt.Sprintf("%.0fK", value/1_000)
	}
	return strconv.FormatFloat(value, 'f', -1, 64)
}

// Keep path predicates (including false edges) in source order. Never infer the
// default tier from a user-assigned tier name, or compare differently scoped rates.
func flattenEnumBranches(node ast.Node, path []displayPredicate, schema map[string]jsplugin.UsageFieldSchema) ([]exprBranch, bool) {
	cond, ok := node.(*ast.ConditionalNode)
	if !ok {
		keys, labels := []string{}, []string{}
		onlyOther := len(path) > 0
		for _, p := range path {
			keys = append(keys, p.key)
			labels = append(labels, p.label)
			onlyOther = onlyOther && p.excludesResolution
		}
		label := strings.Join(labels, " 且 ")
		if onlyOther {
			label = "其他分辨率"
		}
		sum := sha256.Sum256([]byte(strings.Join(keys, "\x00")))
		key := fmt.Sprintf("condition-%x", sum[:12])
		if len(path) == 1 && strings.HasPrefix(path[0].key, "resolution=") {
			key = path[0].key
		}
		return []exprBranch{{keySuffix: key, condition: label, leaf: node}}, true
	}
	pos, neg, ok := displayCondition(cond.Cond, schema)
	if !ok {
		return nil, false
	}
	left, ok := flattenEnumBranches(cond.Exp1, append(slices.Clone(path), pos), schema)
	if !ok {
		return nil, false
	}
	right, ok := flattenEnumBranches(cond.Exp2, append(slices.Clone(path), neg), schema)
	if !ok {
		return nil, false
	}
	return append(left, right...), true
}

var resolutionValue = regexp.MustCompile(`(?i)^([0-9]{2,5}p|[0-9]+(\.[0-9]+)?k|[0-9]{2,5}[x×][0-9]{2,5})$`)

func displayCondition(node ast.Node, schema map[string]jsplugin.UsageFieldSchema) (displayPredicate, displayPredicate, bool) {
	empty := displayPredicate{}
	if un, ok := node.(*ast.UnaryNode); ok && (un.Operator == "!" || un.Operator == "not") {
		pos, neg, ok := displayCondition(un.Node, schema)
		return neg, pos, ok
	}
	// A direct boolean selector is equivalent to a comparison with true only
	// when the field is known to be boolean.
	if call, ok := node.(*ast.CallNode); ok {
		truth := &ast.BoolNode{Value: true}
		k, _, _, known := extractUsageComparison(call, truth)
		if !known || (schema[k].Type != "boolean" && k != "layer_decomposition" && k != "has_audio") {
			return empty, empty, false
		}
		node = &ast.BinaryNode{Operator: "==", Left: call, Right: truth}
	}
	bin, ok := node.(*ast.BinaryNode)
	if !ok {
		return empty, empty, false
	}
	switch bin.Operator {
	case "&&", "and", "||", "or":
		lp, ln, lok := displayCondition(bin.Left, schema)
		rp, rn, rok := displayCondition(bin.Right, schema)
		if !lok || !rok {
			return empty, empty, false
		}
		op, inv := " 且 ", " 或 "
		if bin.Operator == "||" || bin.Operator == "or" {
			op, inv = inv, op
		}
		combine := func(l, r displayPredicate, join string) displayPredicate {
			return displayPredicate{key: "(" + l.key + join + r.key + ")", label: "（" + l.label + join + r.label + "）"}
		}
		return combine(lp, rp, op), combine(ln, rn, inv), true
	case "==", "!=":
		k, v, isBool, ok := extractUsageComparison(bin.Left, bin.Right)
		if !ok {
			k, v, isBool, ok = extractUsageComparison(bin.Right, bin.Left)
		}
		if !ok {
			return empty, empty, false
		}
		name := shortPricingLabel(schema[k].Description)
		if name == "" {
			switch k {
			case "resolution":
				name = "分辨率"
			case "layer_decomposition":
				name = "图层拆分"
			case "has_audio":
				name = "音频"
			case "video_input":
				name = "参考视频输入"
			default:
				logPricingField(k)
				return empty, empty, false
			}
		}
		val := shortPricingLabel(schema[k].EnumLabels[v])
		if val == "" {
			switch {
			case isBool:
				if v == "true" {
					val = "是"
				} else {
					val = "否"
				}
			case k == "video_input" && (v == "none" || v == "video"):
				if v == "none" {
					val = "无参考视频"
				} else {
					val = "有参考视频"
				}
			case k == "resolution" && resolutionValue.MatchString(v):
				val = v
			default:
				logPricingField(k)
				return empty, empty, false
			}
		}
		// Identity uses original case-sensitive values, not localized text.
		id := strconv.Quote(k) + ":" + strconv.FormatBool(isBool) + ":" + strconv.Quote(v)
		pos := displayPredicate{key: "eq:" + id, label: name + "为 " + val}
		neg := displayPredicate{key: "ne:" + id, label: name + "不为 " + val, excludesResolution: k == "resolution" && !isBool}
		if k == "resolution" && resolutionValue.MatchString(v) {
			pos.key = "resolution=" + v
		}
		if bin.Operator == "!=" {
			return neg, pos, true
		}
		return pos, neg, true
	default:
		pos, neg, ok := parseLenCondition(node)
		if !ok {
			return empty, empty, false
		}
		pk, pl := formatLenConstraints(pos)
		nk, nl := formatLenConstraints(neg)
		return displayPredicate{key: pk, label: pl}, displayPredicate{key: nk, label: nl}, true
	}
}

func extractUsageComparison(callSide, litSide ast.Node) (key string, val string, isBool bool, ok bool) {
	call, isCall := callSide.(*ast.CallNode)
	if !isCall || call.Callee.String() != "u" || len(call.Arguments) != 1 {
		return "", "", false, false
	}
	keyNode, isStr := call.Arguments[0].(*ast.StringNode)
	if !isStr || strings.TrimSpace(keyNode.Value) == "" {
		return "", "", false, false
	}
	switch lit := litSide.(type) {
	case *ast.StringNode:
		return keyNode.Value, lit.Value, false, true
	case *ast.BoolNode:
		return keyNode.Value, strconv.FormatBool(lit.Value), true, true
	default:
		return "", "", false, false
	}
}

func extractLeafPricingItems(
	branch exprBranch,
	scale float64,
	perImage bool,
	usageSchema map[string]jsplugin.UsageFieldSchema,
) ([]PricingDisplayItem, bool) {
	leaf := branch.leaf
	leafScale := scale
	leafPerImage := perImage

	// Allow leaf-level multiplication like `tier("image", fixed(0.04)) * image_count`
	// or `tier("base", ...) * 0.5`.
	if unwrapped, mult, img, ok := unwrapOuterMultipliers(leaf); ok {
		if img && leafPerImage {
			return nil, false
		}
		leaf = unwrapped
		leafScale *= mult
		leafPerImage = leafPerImage || img
	}

	tierName := ""
	if call, ok := leaf.(*ast.CallNode); ok && call.Callee.String() == "tier" && len(call.Arguments) == 2 {
		nameNode, ok := call.Arguments[0].(*ast.StringNode)
		if !ok {
			return nil, false
		}
		tierName = nameNode.Value
		leaf = call.Arguments[1]
	}

	labelPrefix := formatTierLabelPrefix(tierName, branch.keySuffix)

	// Case 1: Fixed per-request or per-image price: `fixed(amount)`.
	if fixedCall, ok := leaf.(*ast.CallNode); ok && fixedCall.Callee.String() == "fixed" && len(fixedCall.Arguments) == 1 {
		amount, valid := pricingNumber(fixedCall.Arguments[0])
		if !valid {
			return nil, false
		}
		total := amount * leafScale
		if math.IsNaN(total) || math.IsInf(total, 0) || total < 0 {
			return nil, false
		}
		baseKey, baseLabel, unit := "task:request", "模型调用", "request"
		if leafPerImage {
			baseKey, baseLabel, unit = "task:image", "图片生成", "image"
		}
		key := appendKeySuffix(baseKey, branch.keySuffix)
		label := joinTierItemLabel(labelPrefix, baseLabel)
		return []PricingDisplayItem{
			pricingAmountItem(key, label, unit, branch.condition, branch.note, total),
		}, true
	}

	// Case 2: Task usage expression (`u("...")`).
	if containsUsageCall(leaf) {
		if leafPerImage {
			return nil, false
		}
		return extractUsageLeafItems(leaf, branch, labelPrefix, leafScale, usageSchema)
	}

	// Case 3: Token pricing expression (`p * 3 + c * 15 + ...`).
	if leafPerImage {
		return nil, false
	}
	rates := make(map[string]float64)
	partial := false
	var collect func(ast.Node)
	collect = func(term ast.Node) {
		if add, ok := term.(*ast.BinaryNode); ok && add.Operator == "+" {
			collect(add.Left)
			collect(add.Right)
			return
		}
		if !collectPricingTokenRates(term, rates) {
			partial = true
		}
	}
	collect(leaf)
	items := make([]PricingDisplayItem, 0, len(rates))
	for _, dim := range tokenDimensions {
		rate, exists := rates[dim.variable]
		if !exists {
			continue
		}
		amount := rate * leafScale
		if math.IsNaN(amount) || math.IsInf(amount, 0) || amount < 0 {
			return nil, false
		}
		key := appendKeySuffix("token:"+dim.key, branch.keySuffix)
		label := joinTierItemLabel(labelPrefix, dim.label)
		items = append(items, pricingAmountItem(key, label, "million_tokens", branch.condition, branch.note, amount))
		delete(rates, dim.variable)
	}
	if len(items) > 0 && (partial || len(rates) > 0) {
		items = append(items, partialPricingItem(branch))
	}
	return items, len(items) > 0
}

type usageTerm struct {
	key        string
	unitPrice  float64
	perMillion bool
	roundUp    bool
	overage    bool
	included   float64
}

func extractUsageLeafItems(
	leaf ast.Node,
	branch exprBranch,
	labelPrefix string,
	scale float64,
	usageSchema map[string]jsplugin.UsageFieldSchema,
) ([]PricingDisplayItem, bool) {
	var baseCost float64
	hasBaseCost := false
	terms := make([]usageTerm, 0, 3)

	partial := false
	var collect func(ast.Node)
	collect = func(n ast.Node) {
		if binary, ok := n.(*ast.BinaryNode); ok && binary.Operator == "+" {
			collect(binary.Left)
			collect(binary.Right)
			return
		}
		if num, ok := pricingNumber(n); ok {
			baseCost += num
			hasBaseCost = true
			return
		}
		if term, ok := parseUsageTerm(n); ok {
			terms = append(terms, term)
			return
		}
		partial = true
		return
	}
	collect(leaf)
	if len(terms) == 0 && !hasBaseCost {
		return nil, false
	}

	items := make([]PricingDisplayItem, 0, len(terms)+1)
	if hasBaseCost {
		amount := baseCost * scale
		if math.IsNaN(amount) || math.IsInf(amount, 0) || amount < 0 {
			return nil, false
		}
		items = append(items, pricingAmountItem(
			appendKeySuffix("task:base", branch.keySuffix),
			joinTierItemLabel(labelPrefix, "基础费用"),
			"request", branch.condition, branch.note, amount,
		))
	}

	// Merge duplicate usage terms only when they measure the same quantity.
	type usageKey struct {
		field      string
		roundUp    bool
		overage    bool
		included   float64
		perMillion bool
	}
	merged := make([]usageTerm, 0, len(terms))
	indexByKey := make(map[usageKey]int, len(terms))
	for _, term := range terms {
		key := usageKey{field: term.key, roundUp: term.roundUp, overage: term.overage, included: term.included, perMillion: term.perMillion}
		if idx, exists := indexByKey[key]; exists {
			merged[idx].unitPrice += term.unitPrice
			continue
		}
		indexByKey[key] = len(merged)
		merged = append(merged, term)
	}

	for _, term := range merged {
		amount := term.unitPrice * scale
		if math.IsNaN(amount) || math.IsInf(amount, 0) || amount < 0 {
			return nil, false
		}
		unit, baseLabel := describeUsageKey(term.key, term.perMillion, usageSchema)
		if unit == "" || baseLabel == "" {
			partial = true
			continue
		}
		key := "task:usage:" + term.key
		if term.perMillion {
			key += ":million"
		}
		note := branch.note
		if term.roundUp {
			if unit != "second" {
				partial = true
				continue
			}
			key += ":round_up"
			if note != "" {
				note += "。"
			}
			note += "不足一秒的部分按一秒计"
		}
		item := pricingAmountItem(appendKeySuffix(key, branch.keySuffix), joinTierItemLabel(labelPrefix, baseLabel), unit, branch.condition, note, amount)
		if term.overage {
			n := term.included
			if term.perMillion || ((unit == "image" || unit == "item") && (math.Trunc(n) != n || n >= float64(1<<53-1) || n >= float64(math.MaxInt))) {
				partial = true
				continue
			}
			item.Key = appendKeySuffix(key+":above="+strconv.FormatFloat(n, 'f', -1, 64), branch.keySuffix)
			if unit == "image" || unit == "item" {
				count := int(n)
				item.FreeCount = &count
			} else if unit == "second" {
				item.Note = strings.TrimSpace(item.Note + fmt.Sprintf(" 每次请求只收超过 %g 秒的部分", n))
			} else {
				partial = true
				continue
			}
			item.Item = joinTierItemLabel(labelPrefix, strings.TrimSuffix(baseLabel, "单价")+"附加费")
		}
		items = append(items, item)
	}
	// A plugin may give two distinct quantities the same short title. For the
	// documented image bands, preserve the distinction when both occur; a
	// profile using just one band keeps its model-specific plugin label.
	imageBandRows := map[string]int{}
	for i, item := range items {
		for _, field := range []string{"images_above_1_5k", "images_up_to_1_5k"} {
			if item.Key == appendKeySuffix("task:usage:"+field, branch.keySuffix) {
				imageBandRows[field] = i
			}
		}
	}
	if len(imageBandRows) == 2 {
		lo, hi := imageBandRows["images_up_to_1_5k"], imageBandRows["images_above_1_5k"]
		if items[lo].Item == items[hi].Item {
			items[lo].Condition += " · 生成图规格为 1.5K 及以下"
			items[hi].Condition += " · 生成图规格超过 1.5K"
		}
	}
	if partial && len(items) > 0 {
		items = append(items, partialPricingItem(branch))
	}
	return items, len(items) > 0
}

func partialPricingItem(branch exprBranch) PricingDisplayItem {
	common.SysLog("pricing_display reason=unsupported_expression scope=addend")
	return PricingDisplayItem{Key: appendKeySuffix("partial", branch.keySuffix), Item: "另有费用待确认", Unit: "dynamic", Condition: branch.condition, Note: "以上仅为已确认的独立费用，暂时无法完整报价"}
}

func parseUsageTerm(node ast.Node) (usageTerm, bool) {
	// Support `u("tokens") * 9.8 / 1000000`
	if div, ok := node.(*ast.BinaryNode); ok && div.Operator == "/" {
		divisor, valid := pricingNumber(div.Right)
		if !valid || divisor != 1_000_000 {
			return usageTerm{}, false
		}
		inner, ok := parseUsageMul(div.Left)
		if !ok {
			return usageTerm{}, false
		}
		inner.perMillion = true
		return inner, true
	}
	return parseUsageMul(node)
}

func parseUsageMul(node ast.Node) (usageTerm, bool) {
	binary, ok := node.(*ast.BinaryNode)
	if !ok || binary.Operator != "*" {
		return usageTerm{}, false
	}
	for _, pair := range [][2]ast.Node{{binary.Left, binary.Right}, {binary.Right, binary.Left}} {
		price, ok := pricingNumber(pair[1])
		if !ok {
			continue
		}
		term, ok := parseUsageOperand(pair[0])
		if ok {
			term.unitPrice = price
			return term, true
		}
	}
	return usageTerm{}, false
}

func parseUsageOperand(node ast.Node) (usageTerm, bool) {
	term := usageTerm{}
	if builtin, ok := node.(*ast.BuiltinNode); ok {
		switch builtin.Name {
		case "ceil":
			if len(builtin.Arguments) != 1 {
				return usageTerm{}, false
			}
			node = builtin.Arguments[0]
			term.roundUp = true
		case "max":
			if len(builtin.Arguments) != 2 {
				return usageTerm{}, false
			}
			left, right := builtin.Arguments[0], builtin.Arguments[1]
			if z, ok := pricingNumber(right); ok && z == 0 {
				left, right = right, left
			}
			z, ok := pricingNumber(left)
			if !ok || z != 0 {
				return usageTerm{}, false
			}
			diff, ok := right.(*ast.BinaryNode)
			if !ok || diff.Operator != "-" {
				return usageTerm{}, false
			}
			count, ok := pricingNumber(diff.Right)
			if !ok {
				return usageTerm{}, false
			}
			term.overage = true
			term.included = count
			node = diff.Left
		default:
			return usageTerm{}, false
		}
	}
	call, ok := node.(*ast.CallNode)
	if !ok || call.Callee.String() != "u" || len(call.Arguments) != 1 {
		return usageTerm{}, false
	}
	str, ok := call.Arguments[0].(*ast.StringNode)
	if !ok || str.Value == "" {
		return usageTerm{}, false
	}
	term.key = str.Value
	return term, true
}

func containsUsageCall(node ast.Node) bool {
	return ast.Find(node, func(n ast.Node) bool {
		call, ok := n.(*ast.CallNode)
		return ok && call.Callee.String() == "u"
	}) != nil
}

func shortPricingLabel(text jsplugin.LocalizedText) string {
	label := strings.TrimSpace(text.Text("zh"))
	if label == "" || utf8.RuneCountInString(label) > 32 || strings.ContainsAny(label, "\r\n{};；。`_<>\\") || strings.IndexFunc(label, func(r rune) bool { return unicode.Is(unicode.Han, r) }) < 0 {
		return ""
	}
	return label
}

func logPricingField(field string) {
	common.SysLog(fmt.Sprintf("pricing_display reason=plugin_metadata_missing field=%.96q", field))
}

func describeUsageKey(key string, perMillion bool, schema map[string]jsplugin.UsageFieldSchema) (unit string, label string) {
	field := schema[key]
	switch key {
	case "seconds", "duration":
		unit, label = "second", "视频时长"
	case "images", "image_count", "output_images":
		unit, label = "image", "图片生成"
	case "input_images":
		unit, label = "image", "输入图片"
	case "images_above_1_5k":
		unit, label = "image", "图片生成单价（1.5K 以上）"
	case "images_up_to_1_5k":
		unit, label = "image", "图片生成单价（1.5K 及以下）"
	case "tokens", "total_tokens":
		label = "任务 Token"
	case "completion_tokens":
		label = "输出 Token"
	case "units", "credits":
		unit, label = "item", "资源点"
	}
	if descr := shortPricingLabel(field.Description); descr != "" {
		label = descr
	}
	switch field.Unit {
	case "second":
		unit = "second"
		if label == "" {
			label = "计费时长"
		}
	case "count":
		if field.UnitLabel.Text("zh") == "张" || field.UnitLabel["en"] == "image" {
			unit = "image"
		} else if unit != "image" {
			unit = "item"
		}
	case "credit":
		unit = "item"
	case "token":
		if !perMillion {
			logPricingField(key)
			return "", ""
		}
	}
	if perMillion {
		if field.Unit != "token" && (field.Unit != "" || (key != "tokens" && key != "completion_tokens" && key != "total_tokens")) {
			logPricingField(key)
			return "", ""
		}
		unit = "million_tokens"
	}
	if label == "" || unit == "" {
		logPricingField(key)
		return "", ""
	}
	return unit, label
}

func formatTierLabelPrefix(tierName string, keySuffix string) string {
	if keySuffix == "" {
		return ""
	}
	switch strings.TrimSpace(tierName) {
	case "":
		return ""
	case "peak":
		return "高峰"
	case "off_peak":
		return "空闲"
	case "standard":
		return "标准"
	case "long_context", "long":
		return "长上下文"
	case "short":
		return "短上下文"
	case "base":
		return ""
	default:
		return ""
	}
}

func joinTierItemLabel(prefix, label string) string {
	if prefix == "" {
		return label
	}
	return prefix + " · " + label
}

func appendKeySuffix(baseKey, suffix string) string {
	if suffix == "" {
		return baseKey
	}
	return baseKey + ":" + suffix
}

// currencyToUSDScale converts an amount in currency to gateway base ledger units.
func currencyToUSDScale(currency string) (float64, bool) {
	return billing_setting.CurrencyToBaseUnitScale(currency)
}

// platformEffectiveExpr constructs an equivalent billingexpr string for a
// model's platform pricing regardless of whether it uses tiered_expr or legacy
// ModelRatio/ModelPrice.
func platformEffectiveExpr(pricing Pricing) string {
	if pricing.BillingMode == billing_setting.BillingModeTieredExpr && strings.TrimSpace(pricing.BillingExpr) != "" {
		return strings.TrimSpace(pricing.BillingExpr)
	}
	if pricing.QuotaType == 1 {
		return fmt.Sprintf(`tier("request", fixed(%s))`, strconv.FormatFloat(pricing.ModelPrice, 'f', -1, 64))
	}
	inputPrice := pricing.ModelRatio * 2
	terms := []string{
		fmt.Sprintf("p * %s", strconv.FormatFloat(inputPrice, 'f', -1, 64)),
		fmt.Sprintf("c * %s", strconv.FormatFloat(inputPrice*pricing.CompletionRatio, 'f', -1, 64)),
	}
	optional := []struct {
		variable string
		ratio    *float64
	}{
		{"cr", pricing.CacheRatio},
		{"cc", pricing.CreateCacheRatio},
		{"img", pricing.ImageRatio},
		{"ai", pricing.AudioRatio},
		{"ao", pricing.AudioCompletionRatio},
	}
	for _, opt := range optional {
		if opt.ratio == nil {
			continue
		}
		terms = append(terms, fmt.Sprintf("%s * %s", opt.variable, strconv.FormatFloat(inputPrice**opt.ratio, 'f', -1, 64)))
	}
	return fmt.Sprintf(`tier("base", %s)`, strings.Join(terms, " + "))
}

// compareExpressionsByProbes evaluates two billing expressions across
// deterministic positive vectors and computes the observed multiplier range
// relative to official pricing (1 = 100%, 0.95 = 95%).
func compareExpressionsByProbes(
	ourExpr string,
	ourScale float64,
	officialExpr string,
	officialScale float64,
) (*PricingOfficialDiscount, float64) {
	if strings.TrimSpace(ourExpr) == "" || strings.TrimSpace(officialExpr) == "" {
		return nil, 0
	}
	if _, err := billingexpr.CompileFromCache(ourExpr); err != nil {
		return nil, 0
	}
	if _, err := billingexpr.CompileFromCache(officialExpr); err != nil {
		return nil, 0
	}

	ourUsesUsage := len(billingexpr.UsedUsageKeys(ourExpr)) > 0 || billingexpr.UsedVars(ourExpr)["u"]
	offUsesUsage := len(billingexpr.UsedUsageKeys(officialExpr)) > 0 || billingexpr.UsedVars(officialExpr)["u"]
	if ourUsesUsage != offUsesUsage {
		return nil, 0
	}

	minRate := math.Inf(1)
	maxRate := 0.0
	samples := 0

	record := func(ourVal, offVal float64) {
		if math.IsNaN(ourVal) || math.IsInf(ourVal, 0) || math.IsNaN(offVal) || math.IsInf(offVal, 0) {
			return
		}
		ourUSD := ourVal * ourScale
		offUSD := offVal * officialScale
		if offUSD <= 0 || ourUSD <= 0 {
			return
		}
		rate := ourUSD / offUSD
		if rate < minRate {
			minRate = rate
		}
		if rate > maxRate {
			maxRate = rate
		}
		samples++
	}

	if ourUsesUsage {
		vectors := buildUsageComparisonProbeVectors(ourExpr, officialExpr)
		for _, usage := range vectors {
			req := billingexpr.RequestInput{Usage: usage}
			ourVal, _, err1 := billingexpr.RunExprWithRequest(ourExpr, billingexpr.TokenParams{}, req)
			offVal, _, err2 := billingexpr.RunExprWithRequest(officialExpr, billingexpr.TokenParams{}, req)
			if err1 == nil && err2 == nil {
				record(ourVal, offVal)
			}
		}
	} else {
		ourVars := billingexpr.UsedVars(ourExpr)
		offVars := billingexpr.UsedVars(officialExpr)
		rawVectors := []tokenComparisonRawProbe{
			{totalP: 1000, totalC: 0},
			{totalP: 0, totalC: 1000},
			{totalP: 1000, totalC: 1000},
			{totalP: 1000, totalC: 500, cr: 400},
			{totalP: 1000, totalC: 500, cr: 300, cc: 200},
			{totalP: 1000, totalC: 500, cr: 200, cc: 100, cc12h: 100},
			{totalP: 1000, totalC: 500, cr: 200, cc: 100, cc1h: 100, claudeSemantic: true},
			{totalP: 1200, totalC: 600, img: 300, ai: 100, imgO: 200, ao: 100},
			{totalP: 250000, totalC: 50000, cr: 100000},
			{totalP: 600000, totalC: 50000, cr: 100000},
		}
		for _, raw := range rawVectors {
			ourParams := normalizeComparisonTokenProbe(raw, ourVars)
			offParams := normalizeComparisonTokenProbe(raw, offVars)
			ourVal, _, err1 := billingexpr.RunExprWithRequest(ourExpr, ourParams, billingexpr.RequestInput{})
			offVal, _, err2 := billingexpr.RunExprWithRequest(officialExpr, offParams, billingexpr.RequestInput{})
			if err1 == nil && err2 == nil {
				record(ourVal, offVal)
			}
		}
	}

	if samples == 0 || math.IsInf(minRate, 1) {
		return nil, 0
	}
	return &PricingOfficialDiscount{
		Editable: maxRate-minRate < 0.00001,
		BaseMin:  formatOfficialDiscount(minRate),
		BaseMax:  formatOfficialDiscount(maxRate),
	}, minRate
}

type tokenComparisonRawProbe struct {
	totalP         float64
	totalC         float64
	cr             float64
	cc             float64
	cc1h           float64
	cc12h          float64
	img            float64
	imgO           float64
	ai             float64
	ao             float64
	claudeSemantic bool
}

func normalizeComparisonTokenProbe(raw tokenComparisonRawProbe, usedVars map[string]bool) billingexpr.TokenParams {
	const (
		claude1hMultiplier  = 6.0 / 3.75
		openai12hMultiplier = 2.0
	)
	p := raw.totalP
	c := raw.totalC
	cr := raw.cr
	cc := raw.cc
	cc1h := raw.cc1h
	cc12h := raw.cc12h
	img := raw.img
	imgO := raw.imgO
	ai := raw.ai
	ao := raw.ao
	inputLen := p

	if raw.claudeSemantic {
		textP := max(0, p-cr-cc-cc1h)
		p = textP
		inputLen = textP + cr + cc + cc1h
		if !usedVars["cr"] {
			p += cr
		}
		if !usedVars["cc1h"] {
			cc += cc1h * claude1hMultiplier
			cc1h = 0
		}
		if !usedVars["cc"] {
			p += cc
			cc = 0
		}
	} else {
		if usedVars["cr"] {
			p -= cr
		}
		ccTokens := cc
		if usedVars["cc12h"] {
			p -= cc12h
		} else {
			ccTokens += cc12h
			cc += cc12h * openai12hMultiplier
			cc12h = 0
		}
		if usedVars["cc"] {
			p -= ccTokens
		} else {
			p += cc - ccTokens
			cc = 0
		}
		if usedVars["cc1h"] {
			p -= cc1h
		}
		if usedVars["img"] {
			p -= img
		}
		if usedVars["ai"] {
			p -= ai
		}
	}
	if usedVars["img_o"] {
		c -= imgO
	}
	if usedVars["ao"] {
		c -= ao
	}
	if !usedVars["cr"] {
		cr = 0
	}
	if !usedVars["img"] {
		img = 0
	}
	if !usedVars["ai"] {
		ai = 0
	}
	if !usedVars["img_o"] {
		imgO = 0
	}
	if !usedVars["ao"] {
		ao = 0
	}
	return billingexpr.TokenParams{
		P:     max(0, p),
		C:     max(0, c),
		Len:   inputLen,
		CR:    cr,
		CC:    cc,
		CC1h:  cc1h,
		CC12h: cc12h,
		Img:   img,
		ImgO:  imgO,
		AI:    ai,
		AO:    ao,
	}
}

type exprUsageProbeHintCollector struct {
	enumValues map[string][]string
	boolKeys   map[string]bool
}

func (c *exprUsageProbeHintCollector) Visit(node *ast.Node) {
	binary, ok := (*node).(*ast.BinaryNode)
	if !ok || (binary.Operator != "==" && binary.Operator != "!=") {
		return
	}
	inspect := func(callSide, litSide ast.Node) {
		call, ok := callSide.(*ast.CallNode)
		if !ok || call.Callee.String() != "u" || len(call.Arguments) != 1 {
			return
		}
		keyNode, ok := call.Arguments[0].(*ast.StringNode)
		if !ok || strings.TrimSpace(keyNode.Value) == "" {
			return
		}
		switch lit := litSide.(type) {
		case *ast.StringNode:
			if !slices.Contains(c.enumValues[keyNode.Value], lit.Value) {
				c.enumValues[keyNode.Value] = append(c.enumValues[keyNode.Value], lit.Value)
			}
		case *ast.BoolNode:
			c.boolKeys[keyNode.Value] = true
		}
	}
	inspect(binary.Left, binary.Right)
	inspect(binary.Right, binary.Left)
}

func buildUsageComparisonProbeVectors(ourExpr, officialExpr string) []map[string]any {
	usageKeys := make(map[string]bool)
	for k := range billingexpr.UsedUsageKeys(ourExpr) {
		usageKeys[k] = true
	}
	for k := range billingexpr.UsedUsageKeys(officialExpr) {
		usageKeys[k] = true
	}
	if len(usageKeys) == 0 {
		return []map[string]any{{}}
	}
	collector := &exprUsageProbeHintCollector{
		enumValues: make(map[string][]string),
		boolKeys:   make(map[string]bool),
	}
	for _, rawExpr := range []string{ourExpr, officialExpr} {
		_, body := billingexpr.ParseExprVersion(rawExpr)
		if tree, err := parser.Parse(body); err == nil {
			ast.Walk(&tree.Node, collector)
		}
	}

	keys := make([]string, 0, len(usageKeys))
	for k := range usageKeys {
		keys = append(keys, k)
	}
	slices.Sort(keys)

	type dim struct {
		key    string
		values []any
	}
	dims := make([]dim, 0, len(keys))
	for _, k := range keys {
		if enums := collector.enumValues[k]; len(enums) > 0 {
			vals := make([]any, 0, len(enums)+1)
			for _, v := range enums {
				vals = append(vals, v)
			}
			vals = append(vals, "")
			dims = append(dims, dim{key: k, values: vals})
			continue
		}
		if collector.boolKeys[k] {
			dims = append(dims, dim{key: k, values: []any{false, true}})
			continue
		}
		dims = append(dims, dim{key: k, values: []any{float64(1), float64(5), float64(100000)}})
	}

	const maxProbes = 64
	out := make([]map[string]any, 0, maxProbes)
	var walk func(idx int, cur map[string]any)
	walk = func(idx int, cur map[string]any) {
		if len(out) >= maxProbes {
			return
		}
		if idx == len(dims) {
			cp := make(map[string]any, len(cur))
			for k, v := range cur {
				cp[k] = v
			}
			out = append(out, cp)
			return
		}
		for _, val := range dims[idx].values {
			cur[dims[idx].key] = val
			walk(idx+1, cur)
		}
		delete(cur, dims[idx].key)
	}
	walk(0, make(map[string]any, len(dims)))
	return out
}

// PreviewBillingExpression validates a draft billing expression, extracts its
// structured display items (in USD), and optionally compares it against the
// model's platform pricing, official pricing, or an explicit expression.
func PreviewBillingExpression(req BillingExprPreviewRequest) BillingExprPreviewResult {
	currency := strings.ToUpper(strings.TrimSpace(req.Currency))
	if currency == "" {
		currency = "USD"
	}
	res := BillingExprPreviewResult{
		Currency:        currency,
		USDExchangeRate: operation_setting.USDExchangeRate,
	}
	if currency != "USD" && currency != "CNY" {
		res.Error = fmt.Sprintf("currency must be USD or CNY, got %q", req.Currency)
		return res
	}
	exprStr := strings.TrimSpace(req.BillingExpr)
	if exprStr == "" {
		res.Error = "billing expression is required"
		return res
	}
	if err := billing_setting.SmokeTestAnyBillingExpr(req.ModelName, exprStr); err != nil {
		res.Error = err.Error()
		return res
	}
	usdScale, ok := currencyToUSDScale(currency)
	if !ok {
		res.Error = "USD exchange rate is not configured"
		return res
	}

	var modelPricing *Pricing
	var usageSchema map[string]jsplugin.UsageFieldSchema
	if name := strings.TrimSpace(req.ModelName); name != "" {
		for _, p := range GetPricing() {
			if p.ModelName == name {
				copyP := p
				modelPricing = &copyP
				usageSchema = p.BillingUsageSchema
				break
			}
		}
	}

	items := extractExprPricingItems(exprStr, usdScale, usageSchema)
	if len(items) == 0 {
		res.IsDynamicFallback = true
		items = []PricingDisplayItem{{
			Key: "dynamic", Item: "动态计费", Unit: "dynamic",
			Condition: "按请求内容、参数与实际用量", Note: "以实际账单为准",
		}}
	}
	res.Valid = true
	res.Items = items

	switch strings.ToLower(strings.TrimSpace(req.CompareTarget)) {
	case "platform":
		// Draft is official pricing; compare platform (our) vs draft (official).
		if modelPricing != nil {
			platformDisplay := buildPlatformDisplayItems(*modelPricing, 1)
			attachOfficialItemsFromExpr(platformDisplay, exprStr, usdScale, usageSchema)
			res.ComparisonItems = platformDisplay
			res.Comparison = summarizeDisplayComparison(platformDisplay, platformEffectiveExpr(*modelPricing), platformExprBaseUnitScale(*modelPricing), exprStr, usdScale)
		}
	case "official":
		// Draft is upstream cost; compare draft (our cost) vs stored official pricing.
		if official, exists := billing_setting.GetOfficialPricing(strings.TrimSpace(req.ModelName)); exists {
			if offScale, ok := currencyToUSDScale(official.Currency); ok {
				compared := slices.Clone(items)
				attachOfficialItemsFromExpr(compared, official.BillingExpr, offScale, usageSchema)
				res.ComparisonItems = compared
				res.Comparison = summarizeDisplayComparison(compared, exprStr, usdScale, official.BillingExpr, offScale)
			}
		}
	case "expr":
		// Compare draft (our) vs explicit compare_expr (baseline).
		if strings.TrimSpace(req.CompareExpr) != "" {
			cmpCurrency := strings.ToUpper(strings.TrimSpace(req.CompareCurrency))
			if cmpCurrency == "" {
				cmpCurrency = "USD"
			}
			if cmpScale, ok := currencyToUSDScale(cmpCurrency); ok {
				compared := slices.Clone(items)
				attachOfficialItemsFromExpr(compared, req.CompareExpr, cmpScale, usageSchema)
				res.ComparisonItems = compared
				res.Comparison = summarizeDisplayComparison(compared, exprStr, usdScale, req.CompareExpr, cmpScale)
			}
		}
	}

	return res
}

func summarizeDisplayComparison(
	items []PricingDisplayItem,
	ourExpr string,
	ourScale float64,
	officialExpr string,
	officialScale float64,
) *BillingExprDiscountSummary {
	minRate := math.Inf(1)
	maxRate := 0.0
	complete := len(items) > 0
	for _, item := range items {
		if item.OurAmountUSD == nil || *item.OurAmountUSD <= 0 || item.OfficialAmountUSD == nil || *item.OfficialAmountUSD <= 0 {
			complete = false
			continue
		}
		rate := *item.OurAmountUSD / *item.OfficialAmountUSD
		if rate < minRate {
			minRate = rate
		}
		if rate > maxRate {
			maxRate = rate
		}
	}
	if !math.IsInf(minRate, 1) {
		return &BillingExprDiscountSummary{
			Matched:     true,
			Complete:    complete,
			Uniform:     complete && maxRate-minRate < 0.000001,
			MinDiscount: formatOfficialDiscount(minRate),
			MaxDiscount: formatOfficialDiscount(maxRate),
			Method:      "items",
		}
	}

	if ref, _ := compareExpressionsByProbes(ourExpr, ourScale, officialExpr, officialScale); ref != nil {
		return &BillingExprDiscountSummary{
			Matched:     true,
			Complete:    ref.Editable,
			Uniform:     ref.Editable,
			MinDiscount: ref.BaseMin,
			MaxDiscount: ref.BaseMax,
			Method:      "probe",
		}
	}
	return &BillingExprDiscountSummary{Matched: false}
}
