package ivr

import (
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// Issue is one flow validation finding. NodeID is empty for flow-level
// findings. Code is stable and safe for API clients to branch on.
type Issue struct {
	NodeID  string `json:"node_id,omitempty"`
	Code    string `json:"code"`
	Message string `json:"message"`
}

// LintResult separates hard validation errors from publish-time warnings.
// Errors block a new flow version; warnings are advisory.
type LintResult struct {
	Errors   []Issue `json:"errors"`
	Warnings []Issue `json:"warnings"`
}

func (r LintResult) Valid() bool { return len(r.Errors) == 0 }

// ValidationError is returned by Flow.Validate. It carries every structural
// issue so callers do not need to fix one problem per request.
type ValidationError struct {
	Issues []Issue
}

func (e *ValidationError) Error() string {
	if e == nil || len(e.Issues) == 0 {
		return "flow is invalid"
	}
	var builder strings.Builder
	for i, issue := range e.Issues {
		if i > 0 {
			builder.WriteString("; ")
		}
		if issue.NodeID != "" {
			builder.WriteString(issue.NodeID)
			builder.WriteString(": ")
		}
		if issue.Code != "" {
			builder.WriteString(issue.Code)
			builder.WriteString(": ")
		}
		builder.WriteString(issue.Message)
	}
	return builder.String()
}

type fieldKind string

const (
	kindString     fieldKind = "string"
	kindScalar     fieldKind = "scalar"
	kindInt        fieldKind = "int"
	kindDuration   fieldKind = "duration"
	kindEnum       fieldKind = "enum"
	kindSound      fieldKind = "sound"
	kindVariable   fieldKind = "variable"
	kindDevice     fieldKind = "device"
	kindRegexp     fieldKind = "regexp"
	kindTerminator fieldKind = "terminator"
	kindQueueName  fieldKind = "queue_name"
	kindCause      fieldKind = "cause"
)

type fieldSpec struct {
	Kind     fieldKind
	Required bool
	Min      int
	Max      int
	Enum     []string
	Pattern  *regexp.Regexp
}

type runnableSpec struct {
	Fields map[string]fieldSpec
	// Terminal means a successful execution ends the flow, so a node with no
	// outgoing transitions is not automatically a dead end.
	Terminal bool
	// RequiresErrorEdge marks nodes that can fail at runtime and must either
	// define an @error transition or rely on the flow-level fallback.
	RequiresErrorEdge bool
	// ExpectedResults lists results the node produces on its main path. Lint
	// requires an edge for each one unless the flow has a fallback.
	ExpectedResults []string
	// RequiresInputEdge marks digit-collection nodes. Lint requires at least
	// one digit transition unless the flow has a fallback.
	RequiresInputEdge bool
}

var (
	soundPattern      = regexp.MustCompile(`^[^\s"'\\\x00-\x1f]{1,512}$`)
	regexpArgPattern  = regexp.MustCompile(`^[^\s"'\x00-\x1f]{1,128}$`)
	variableName      = regexp.MustCompile(`^[A-Za-z0-9_]{1,64}$`)
	deviceTarget      = regexp.MustCompile(`^[A-Za-z0-9_+*#.\-]{1,64}$`)
	queueNamePattern  = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,64}$`)
	terminatorPattern = regexp.MustCompile(`^[0-9*#]{1,8}$`)
	causePattern      = regexp.MustCompile(`^[A-Za-z0-9_]{0,64}$`)
	nodeIDPattern     = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,63}$`)
	targetPattern     = regexp.MustCompile(`^[A-Za-z0-9_+*#.\-]{1,128}$`)
	domainPattern     = regexp.MustCompile(`^[A-Za-z0-9_.:\-]{1,128}$`)
	contextPattern    = regexp.MustCompile(`^[A-Za-z0-9_.\-]{1,64}$`)
	inputResult       = regexp.MustCompile(`^[0-9*#]{1,32}$`)
)

func digitFields() map[string]fieldSpec {
	return map[string]fieldSpec{
		"sound":               {Kind: kindSound, Required: true},
		"invalid_sound":       {Kind: kindSound},
		"store_variable":      {Kind: kindVariable},
		"min":                 {Kind: kindInt, Min: 1, Max: 32},
		"max":                 {Kind: kindInt, Min: 1, Max: 32},
		"tries":               {Kind: kindInt, Min: 1, Max: 10},
		"timeout_ms":          {Kind: kindInt, Min: 1000, Max: 60000},
		"digit_timeout_ms":    {Kind: kindInt, Min: 1000, Max: 60000},
		"terminator":          {Kind: kindTerminator},
		"regexp":              {Kind: kindRegexp},
		"transfer_on_failure": {Kind: kindDevice},
		"node_timeout_seconds": {
			Kind: kindDuration, Min: 1, Max: 600,
		},
	}
}

var runnableSpecs = map[string]runnableSpec{
	"start": {
		ExpectedResults: []string{ResultSuccess},
	},
	"playback": {
		Fields: map[string]fieldSpec{
			"sound":           {Kind: kindSound, Required: true},
			"timeout_seconds": {Kind: kindDuration, Min: 1, Max: 300},
		},
		RequiresErrorEdge: true,
		ExpectedResults:   []string{ResultSuccess},
	},
	"menu": {
		Fields:            digitFields(),
		RequiresErrorEdge: true,
		RequiresInputEdge: true,
	},
	"getdigit": {
		Fields:            digitFields(),
		RequiresErrorEdge: true,
		RequiresInputEdge: true,
	},
	"condition": {
		Fields: map[string]fieldSpec{
			"variable": {Kind: kindVariable, Required: true},
			"equals":   {Kind: kindScalar},
		},
		RequiresErrorEdge: true,
		ExpectedResults:   []string{ResultSuccess},
	},
	"assignment": {
		Fields: map[string]fieldSpec{
			"variable": {Kind: kindVariable, Required: true},
			"value":    {Kind: kindScalar},
		},
		ExpectedResults: []string{ResultSuccess},
	},
	"sleep": {
		Fields: map[string]fieldSpec{
			"seconds": {Kind: kindDuration, Min: 1, Max: 86400},
		},
		ExpectedResults: []string{ResultSuccess},
	},
	"queue": {
		Fields: map[string]fieldSpec{
			"queue_name":       {Kind: kindQueueName, Required: true},
			"max_wait_seconds": {Kind: kindDuration, Min: 0, Max: 86400},
		},
		Terminal:          true,
		RequiresErrorEdge: true,
	},
	"transfer": {
		Fields: map[string]fieldSpec{
			"target":        {Kind: kindString, Required: true, Pattern: targetPattern},
			"transfer_mode": {Kind: kindEnum, Enum: []string{"device", "dialplan"}},
			"target_domain": {Kind: kindString, Pattern: domainPattern},
			"context":       {Kind: kindString, Pattern: contextPattern},
		},
		Terminal:          true,
		RequiresErrorEdge: true,
	},
	"hangup": {
		Fields: map[string]fieldSpec{
			"cause": {Kind: kindCause},
		},
		Terminal: true,
	},
}

// validateStructure performs runtime-safe validation: node identity, known
// runnable, typed arguments, transitions and fallback target. It deliberately
// does not apply publish-time policy such as requiring an @error edge.
func (f *Flow) validateStructure() []Issue {
	issues := make([]Issue, 0)
	add := func(nodeID, code, message string) {
		issues = append(issues, Issue{NodeID: nodeID, Code: code, Message: message})
	}
	if f == nil || len(f.Nodes) == 0 {
		add("", "NO_NODES", "flow has no nodes")
		return issues
	}
	if f.Start != "" && f.Node(f.Start) == nil {
		add("", "MISSING_START_NODE", fmt.Sprintf("start node %q not found", f.Start))
	}
	if f.Fallback != "" && f.Node(f.Fallback) == nil {
		add("", "MISSING_FALLBACK_NODE", fmt.Sprintf("fallback node %q not found", f.Fallback))
	}
	seen := make(map[string]struct{}, len(f.Nodes))
	for i := range f.Nodes {
		node := &f.Nodes[i]
		if node.ID == "" {
			add("", "MISSING_NODE_ID", fmt.Sprintf("node at index %d has no id", i))
			continue
		}
		if !nodeIDPattern.MatchString(node.ID) {
			add(node.ID, "INVALID_NODE_ID", "node id must match [A-Za-z0-9][A-Za-z0-9_.-]{0,63}")
		}
		if utf8.RuneCountInString(node.Title) > 128 {
			add(node.ID, "NODE_TITLE_TOO_LONG", "node title must be at most 128 characters")
		}
		if _, ok := seen[node.ID]; ok {
			add(node.ID, "DUPLICATE_NODE_ID", fmt.Sprintf("duplicate node id %q", node.ID))
			continue
		}
		seen[node.ID] = struct{}{}
	}
	for i := range f.Nodes {
		node := &f.Nodes[i]
		if node.ID == "" {
			continue
		}
		if node.Runnable == "" {
			add(node.ID, "MISSING_RUNNABLE", "node has no runnable")
			continue
		}
		spec, ok := runnableSpecs[node.Runnable]
		if !ok {
			add(node.ID, "UNKNOWN_RUNNABLE", fmt.Sprintf("unknown runnable %q", node.Runnable))
			continue
		}
		issues = append(issues, validateNodeArguments(node, spec)...)
		if node.Runnable == "menu" || node.Runnable == "getdigit" {
			issues = append(issues, validateDigitRange(node)...)
		}
		if node.Runnable == "transfer" {
			issues = append(issues, validateTransferTarget(node)...)
		}
		results := make(map[string]struct{}, len(node.Transitions))
		for _, next := range node.Transitions {
			rawResult := next.Result
			result := strings.TrimSpace(rawResult)
			if result == "" {
				add(node.ID, "EMPTY_TRANSITION_RESULT", "transition result is empty")
				continue
			}
			if result != rawResult {
				add(node.ID, "INVALID_TRANSITION_RESULT", fmt.Sprintf("transition result %q has leading or trailing whitespace", rawResult))
				continue
			}
			if _, dup := results[result]; dup {
				add(node.ID, "DUPLICATE_TRANSITION_RESULT", fmt.Sprintf("duplicate transition result %q", result))
				continue
			}
			results[result] = struct{}{}
			if f.Node(next.Next) == nil {
				add(node.ID, "MISSING_TRANSITION_TARGET", fmt.Sprintf("transition %q references missing node %q", result, next.Next))
			}
		}
	}
	return issues
}

func validateDigitRange(node *Node) []Issue {
	minimum, minimumOK := intArgDefault(node.Arguments, "min", 1)
	maximum, maximumOK := intArgDefault(node.Arguments, "max", 1)
	if !minimumOK || !maximumOK || minimum <= maximum {
		return nil
	}
	return []Issue{{
		NodeID:  node.ID,
		Code:    "INVALID_DIGIT_RANGE",
		Message: "min must not exceed max",
	}}
}

func intArgDefault(args map[string]any, key string, fallback int) (int, bool) {
	value, ok := args[key]
	if !ok || value == nil {
		return fallback, true
	}
	return intValue(value)
}

func validateNodeArguments(node *Node, spec runnableSpec) []Issue {
	issues := make([]Issue, 0)
	keys := make([]string, 0, len(spec.Fields))
	for key := range spec.Fields {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		field := spec.Fields[key]
		value, ok := node.Arguments[key]
		if !ok || value == nil {
			if field.Required {
				issues = append(issues, Issue{
					NodeID:  node.ID,
					Code:    "MISSING_" + strings.ToUpper(key),
					Message: fmt.Sprintf("%s is required", key),
				})
			}
			continue
		}
		if field.Required {
			if text, isString := stringValue(value); isString && strings.TrimSpace(text) == "" {
				issues = append(issues, Issue{
					NodeID:  node.ID,
					Code:    "MISSING_" + strings.ToUpper(key),
					Message: fmt.Sprintf("%s is required", key),
				})
				continue
			}
		}
		if message := validateFieldValue(field, value); message != "" {
			issues = append(issues, Issue{
				NodeID:  node.ID,
				Code:    "INVALID_" + strings.ToUpper(key),
				Message: fmt.Sprintf("%s %s", key, message),
			})
		}
	}
	return issues
}

func validateTransferTarget(node *Node) []Issue {
	target := strings.TrimSpace(argString(node.Arguments, "target", ""))
	if target == "" {
		return nil
	}
	mode := strings.ToLower(strings.TrimSpace(argString(node.Arguments, "transfer_mode", "")))
	if mode == "" {
		if deviceTarget.MatchString(target) {
			mode = "device"
		} else {
			mode = "dialplan"
		}
	}
	if mode != "device" {
		return nil
	}
	if !deviceTarget.MatchString(target) {
		return []Issue{{
			NodeID:  node.ID,
			Code:    "INVALID_TARGET",
			Message: fmt.Sprintf("target %q is not a valid device number for transfer_mode=device", target),
		}}
	}
	return nil
}

func validateFieldValue(field fieldSpec, value any) string {
	switch field.Kind {
	case kindString:
		text, ok := stringValue(value)
		if !ok {
			return "must be a string"
		}
		if text == "" {
			return ""
		}
		if field.Pattern != nil && !field.Pattern.MatchString(text) {
			return "has an invalid format"
		}
	case kindScalar:
		switch value.(type) {
		case string, int, int64, float64, bool:
		default:
			return "must be a string, number or boolean"
		}
	case kindInt:
		number, ok := intValue(value)
		if !ok {
			return "must be an integer"
		}
		if number < field.Min || number > field.Max {
			return fmt.Sprintf("must be between %d and %d", field.Min, field.Max)
		}
	case kindDuration:
		duration, ok := durationValue(value)
		if !ok {
			return "must be a duration in seconds or a duration string"
		}
		if duration < time.Duration(field.Min)*time.Second || duration > time.Duration(field.Max)*time.Second {
			return fmt.Sprintf("must be between %ds and %ds", field.Min, field.Max)
		}
	case kindEnum:
		text, ok := stringValue(value)
		if !ok {
			return "must be a string"
		}
		text = strings.ToLower(strings.TrimSpace(text))
		if text == "" {
			return ""
		}
		for _, allowed := range field.Enum {
			if text == allowed {
				return ""
			}
		}
		return fmt.Sprintf("must be one of %s", strings.Join(field.Enum, ", "))
	case kindSound:
		text, ok := stringValue(value)
		if !ok {
			return "must be a string"
		}
		if text == "" {
			return ""
		}
		if err := validateSoundValue(text); err != nil {
			return err.Error()
		}
	case kindVariable:
		text, ok := stringValue(value)
		if !ok {
			return "must be a string"
		}
		if text == "" {
			return ""
		}
		if !variableName.MatchString(text) {
			return "must match [A-Za-z0-9_]{1,64}"
		}
	case kindDevice:
		text, ok := stringValue(value)
		if !ok {
			return "must be a string"
		}
		if text == "" {
			return ""
		}
		if !deviceTarget.MatchString(text) {
			return "is not a valid device number"
		}
	case kindRegexp:
		text, ok := stringValue(value)
		if !ok {
			return "must be a string"
		}
		if text == "" {
			return ""
		}
		if err := validateRegexpValue(text); err != nil {
			return err.Error()
		}
	case kindTerminator:
		text, ok := stringValue(value)
		if !ok {
			return "must be a string"
		}
		if text == "" {
			return ""
		}
		if !terminatorPattern.MatchString(text) {
			return "must contain only digits, * and # (1-8 characters)"
		}
	case kindQueueName:
		text, ok := stringValue(value)
		if !ok {
			return "must be a string"
		}
		if text == "" {
			return ""
		}
		if !queueNamePattern.MatchString(text) {
			return "must match [A-Za-z0-9_.-]{1,64}"
		}
	case kindCause:
		text, ok := stringValue(value)
		if !ok {
			return "must be a string"
		}
		if !causePattern.MatchString(text) {
			return "must match [A-Za-z0-9_]{0,64}"
		}
	}
	return ""
}

// Lint applies publish-time policy on top of structural validation. Errors
// block publishing; warnings are advisory.
func (f *Flow) Lint() LintResult {
	result := LintResult{
		Errors:   f.validateStructure(),
		Warnings: make([]Issue, 0),
	}
	if f == nil || len(f.Nodes) == 0 {
		return result
	}
	warn := func(nodeID, code, message string) {
		result.Warnings = append(result.Warnings, Issue{NodeID: nodeID, Code: code, Message: message})
	}
	if f.Start == "" {
		warn("", "MISSING_START", "flow.start is not set; runtime uses the start node or the first node")
	}
	if f.Fallback == "" {
		warn("", "NO_FALLBACK", "flow has no fallback node; unmatched results hang up the caller")
	}
	reachable := f.reachableNodes()
	for i := range f.Nodes {
		node := &f.Nodes[i]
		if node.ID == "" {
			continue
		}
		if !reachable[node.ID] {
			result.Errors = append(result.Errors, Issue{
				NodeID:  node.ID,
				Code:    "UNREACHABLE_NODE",
				Message: "node is not reachable from the start or fallback node",
			})
		}
		spec, ok := runnableSpecs[node.Runnable]
		if !ok {
			continue
		}
		if spec.RequiresErrorEdge && f.Fallback == "" && !hasResult(node, ResultError) {
			result.Errors = append(result.Errors, Issue{
				NodeID:  node.ID,
				Code:    "NO_ERROR_EDGE",
				Message: "node can fail but has no @error transition and the flow has no fallback",
			})
		}
		if !spec.Terminal && len(node.Transitions) == 0 && f.Fallback == "" {
			result.Errors = append(result.Errors, Issue{
				NodeID:  node.ID,
				Code:    "NO_TRANSITIONS",
				Message: "node has no outgoing transition and the flow has no fallback",
			})
		}
		if f.Fallback == "" {
			for _, expected := range spec.ExpectedResults {
				if hasResult(node, expected) {
					continue
				}
				code := "MISSING_" + strings.ToUpper(strings.TrimPrefix(expected, "@")) + "_EDGE"
				warn(node.ID, code, fmt.Sprintf("node returns %s but has no transition for it and the flow has no fallback", expected))
			}
			if spec.RequiresInputEdge && !hasInputEdge(node) {
				result.Errors = append(result.Errors, Issue{
					NodeID:  node.ID,
					Code:    "MISSING_INPUT_EDGE",
					Message: "digit node has no digit transition and the flow has no fallback",
				})
			}
		}
		if node.Runnable == "condition" {
			if value, ok := node.Arguments["equals"]; !ok || value == nil {
				result.Errors = append(result.Errors, Issue{
					NodeID:  node.ID,
					Code:    "CONDITION_NO_COMPARISON",
					Message: "condition requires equals; otherwise it always succeeds",
				})
			}
		}
		if node.Runnable == "sleep" {
			if duration, ok := durationValue(node.Arguments["seconds"]); ok && duration > 300*time.Second {
				warn(node.ID, "SLEEP_TOO_LONG", "sleep longer than 300s prevents in-flow interaction")
			}
		}
		for key := range node.Arguments {
			if _, ok := spec.Fields[key]; !ok {
				warn(node.ID, "UNKNOWN_ARGUMENT", fmt.Sprintf("unknown argument %q", key))
			}
		}
	}
	sort.SliceStable(result.Errors, func(i, j int) bool {
		if result.Errors[i].NodeID == result.Errors[j].NodeID {
			if result.Errors[i].Code == result.Errors[j].Code {
				return result.Errors[i].Message < result.Errors[j].Message
			}
			return result.Errors[i].Code < result.Errors[j].Code
		}
		return result.Errors[i].NodeID < result.Errors[j].NodeID
	})
	sort.SliceStable(result.Warnings, func(i, j int) bool {
		if result.Warnings[i].NodeID == result.Warnings[j].NodeID {
			if result.Warnings[i].Code == result.Warnings[j].Code {
				return result.Warnings[i].Message < result.Warnings[j].Message
			}
			return result.Warnings[i].Code < result.Warnings[j].Code
		}
		return result.Warnings[i].NodeID < result.Warnings[j].NodeID
	})
	return result
}

func (f *Flow) reachableNodes() map[string]bool {
	reachable := make(map[string]bool, len(f.Nodes))
	queue := make([]*Node, 0, 2)
	if start := f.StartNode(); start != nil {
		queue = append(queue, start)
	}
	if fallback := f.FallbackNode(); fallback != nil {
		queue = append(queue, fallback)
	}
	for len(queue) > 0 {
		node := queue[0]
		queue = queue[1:]
		if node == nil || node.ID == "" || reachable[node.ID] {
			continue
		}
		reachable[node.ID] = true
		for _, next := range node.Transitions {
			if target := f.Node(next.Next); target != nil {
				queue = append(queue, target)
			}
		}
	}
	return reachable
}

func hasResult(node *Node, result string) bool {
	for _, next := range node.Transitions {
		if next.Result == result {
			return true
		}
	}
	return false
}

// hasInputEdge reports whether a menu/getdigit node has a transition that a
// DTMF result can actually produce. Result length must fit min/max; otherwise
// a transition like "10" with max=1 would hide a missing input route.
func hasInputEdge(node *Node) bool {
	minimum, minimumOK := intArgDefault(node.Arguments, "min", 1)
	maximum, maximumOK := intArgDefault(node.Arguments, "max", 1)
	if !minimumOK || minimum < 1 {
		minimum = 1
	}
	if !maximumOK || maximum < minimum {
		maximum = minimum
	}
	for _, next := range node.Transitions {
		result := next.Result
		if len(result) < minimum || len(result) > maximum {
			continue
		}
		if inputResult.MatchString(result) {
			return true
		}
	}
	return false
}

func stringValue(value any) (string, bool) {
	text, ok := value.(string)
	return text, ok
}

func intValue(value any) (int, bool) {
	switch v := value.(type) {
	case int:
		return v, true
	case int64:
		return int(v), true
	case float64:
		if v != float64(int(v)) {
			return 0, false
		}
		return int(v), true
	case string:
		number, err := strconv.Atoi(strings.TrimSpace(v))
		if err != nil {
			return 0, false
		}
		return number, true
	default:
		return 0, false
	}
}

func durationValue(value any) (time.Duration, bool) {
	switch v := value.(type) {
	case time.Duration:
		return v, true
	case int:
		return time.Duration(v) * time.Second, true
	case int64:
		return time.Duration(v) * time.Second, true
	case float64:
		return time.Duration(v * float64(time.Second)), true
	case string:
		text := strings.TrimSpace(v)
		if text == "" {
			return 0, false
		}
		if duration, err := time.ParseDuration(text); err == nil {
			return duration, true
		}
		if number, err := strconv.Atoi(text); err == nil {
			return time.Duration(number) * time.Second, true
		}
	}
	return 0, false
}

func validateSoundValue(value string) error {
	if !soundPattern.MatchString(value) {
		return fmt.Errorf("must not contain whitespace, quotes, backslashes or control characters")
	}
	return nil
}

func validateRegexpValue(value string) error {
	if !regexpArgPattern.MatchString(value) {
		return fmt.Errorf("must not contain whitespace, quotes or control characters")
	}
	if _, err := regexp.Compile(value); err != nil {
		return fmt.Errorf("is not a valid regular expression: %v", err)
	}
	return nil
}

func validateVariableName(value string) error {
	if !variableName.MatchString(value) {
		return fmt.Errorf("must match [A-Za-z0-9_]{1,64}")
	}
	return nil
}
