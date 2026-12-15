package ivr

import (
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"unicode/utf8"
)

// MaxFlowNodes bounds the size of one flow definition.
const MaxFlowNodes = 500

var (
	jsonNumberPattern = regexp.MustCompile(`^-?(?:0|[1-9][0-9]*)(?:\.[0-9]+)?(?:[eE][+-]?[0-9]+)?$`)
)

// Issue is one compile finding. NodeID is empty for flow-level findings. Code
// is stable and safe for API clients to branch on.
type Issue struct {
	NodeID  string `json:"node_id,omitempty"`
	Code    string `json:"code"`
	Message string `json:"message"`
}

// LintResult separates errors, which stop a flow from compiling, from
// warnings, which are advisory.
type LintResult struct {
	Errors   []Issue `json:"errors"`
	Warnings []Issue `json:"warnings"`
}

func (r LintResult) Valid() bool { return len(r.Errors) == 0 }

// ValidationError carries every issue that stopped a flow from compiling.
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

// Compile checks a definition and decodes every node into its kind's
// arguments. Publishing and runtime loading share it: a definition with
// errors cannot be published, and one that fails at load is unavailable. The
// returned Flow is nil when the result has errors.
func Compile(def *FlowDef) (*Flow, LintResult) {
	c := &compiler{
		def:      &FlowDef{},
		lint:     LintResult{Errors: []Issue{}, Warnings: []Issue{}},
		assigned: make(map[string]bool),
		declared: make(map[string]VariableDef),
	}
	if def != nil {
		// Own the definition: the compiled flow must not alias the caller's,
		// including the transition and argument slices inside each node.
		*c.def = *def
		c.def.Variables = append([]VariableDef(nil), def.Variables...)
		c.def.Exports = append([]ExportDef(nil), def.Exports...)
		c.def.Nodes = append([]NodeDef(nil), def.Nodes...)
		for i := range c.def.Nodes {
			node := &c.def.Nodes[i]
			node.Transitions = append([]Transition(nil), node.Transitions...)
			node.Arguments = append(json.RawMessage(nil), node.Arguments...)
		}
	}
	c.byID = make(map[string]*NodeDef, len(c.def.Nodes))
	c.decoded = make(map[string]compiledArgs, len(c.def.Nodes))
	c.run()
	sortIssues(c.lint.Errors)
	sortIssues(c.lint.Warnings)
	if len(c.lint.Errors) > 0 {
		return nil, c.lint
	}
	return c.flow(), c.lint
}

type compiledArgs struct {
	kind Kind
	args Args
}

// compiler holds the state of one Compile call.
type compiler struct {
	def         *FlowDef
	lint        LintResult
	byID        map[string]*NodeDef
	decoded     map[string]compiledArgs
	assigned    map[string]bool
	declared    map[string]VariableDef
	hasFallback bool
}

func (c *compiler) run() {
	if len(c.def.Nodes) == 0 {
		c.error("", "NO_NODES", "flow has no nodes")
		return
	}
	if len(c.def.Nodes) > MaxFlowNodes {
		c.error("", "TOO_MANY_NODES", fmt.Sprintf("a flow may have at most %d nodes", MaxFlowNodes))
	}
	c.index()
	c.variables()
	c.exports()
	c.hasFallback = c.def.Fallback != "" && c.byID[c.def.Fallback] != nil
	c.decode()
	c.references()
	c.transitions()
	c.reachability()
	c.fallback()
}

func (c *compiler) error(nodeID, code, message string) {
	c.lint.Errors = append(c.lint.Errors, Issue{NodeID: nodeID, Code: code, Message: message})
}

func (c *compiler) warning(nodeID, code, message string) {
	c.lint.Warnings = append(c.lint.Warnings, Issue{NodeID: nodeID, Code: code, Message: message})
}

// index checks node identity and the flow-level targets.
func (c *compiler) index() {
	for i := range c.def.Nodes {
		node := &c.def.Nodes[i]
		if node.ID == "" {
			c.error("", "MISSING_NODE_ID", fmt.Sprintf("node at index %d has no id", i))
			continue
		}
		if !nodeIDPattern.MatchString(node.ID) {
			c.error(node.ID, "INVALID_NODE_ID", "node id must match [A-Za-z0-9][A-Za-z0-9_.-]{0,63}")
		}
		if utf8.RuneCountInString(node.Title) > 128 {
			c.error(node.ID, "NODE_TITLE_TOO_LONG", "node title must be at most 128 characters")
		}
		if _, duplicate := c.byID[node.ID]; duplicate {
			c.error(node.ID, "DUPLICATE_NODE_ID", fmt.Sprintf("duplicate node id %q", node.ID))
			continue
		}
		c.byID[node.ID] = node
	}
	switch {
	case c.def.Start == "":
		c.error("", "MISSING_START", "flow.start is not set")
	case c.byID[c.def.Start] == nil:
		c.error("", "MISSING_START_NODE", fmt.Sprintf("start node %q not found", c.def.Start))
	}
	if c.def.Fallback != "" && c.byID[c.def.Fallback] == nil {
		c.error("", "MISSING_FALLBACK_NODE", fmt.Sprintf("fallback node %q not found", c.def.Fallback))
	}
}

// variables checks flow-level variable declarations and defaults.
func (c *compiler) variables() {
	for i := range c.def.Variables {
		decl := c.def.Variables[i]
		if decl.Name == "" {
			c.error("", "INVALID_VARIABLE_NAME", fmt.Sprintf("variable at index %d has no name", i))
			continue
		}
		if !variablePattern.MatchString(decl.Name) {
			c.error("", "INVALID_VARIABLE_NAME", fmt.Sprintf("variable name %q must match [A-Za-z0-9_]{1,64}", decl.Name))
			continue
		}
		if _, duplicate := c.declared[decl.Name]; duplicate {
			c.error("", "DUPLICATE_VARIABLE", fmt.Sprintf("duplicate variable %q", decl.Name))
			continue
		}
		kind := strings.TrimSpace(decl.Type)
		if kind == "" {
			kind = "string"
		}
		switch kind {
		case "string":
		case "number":
			if decl.Default != nil && !jsonNumberPattern.MatchString(string(*decl.Default)) {
				c.error("", "INVALID_VARIABLE_DEFAULT",
					fmt.Sprintf("variable %q is a number but default %q is not", decl.Name, *decl.Default))
			}
		case "bool":
			if decl.Default != nil && *decl.Default != "true" && *decl.Default != "false" {
				c.error("", "INVALID_VARIABLE_DEFAULT",
					fmt.Sprintf("variable %q is a bool but default %q is not", decl.Name, *decl.Default))
			}
		default:
			c.error("", "INVALID_VARIABLE_TYPE",
				fmt.Sprintf("variable %q has unknown type %q; known: string, number, bool", decl.Name, decl.Type))
			continue
		}
		c.declared[decl.Name] = decl
	}
}

const maxFlowExports = 30

var exportNamePattern = regexp.MustCompile(`^cc_var_[a-z0-9_]{1,55}$`)

// exports validates flow-level variable exports.
func (c *compiler) exports() {
	if len(c.def.Exports) > maxFlowExports {
		c.error("", "TOO_MANY_EXPORTS",
			fmt.Sprintf("a flow may export at most %d variables", maxFlowExports))
	}
	seen := make(map[string]bool, len(c.def.Exports))
	for _, export := range c.def.Exports {
		if !exportNamePattern.MatchString(export.Name) {
			c.error("", "INVALID_EXPORT_NAME",
				fmt.Sprintf("export name %q must match cc_var_[a-z0-9_]{1,55}", export.Name))
			continue
		}
		if seen[export.Name] {
			c.error("", "DUPLICATE_EXPORT_NAME", fmt.Sprintf("duplicate export name %q", export.Name))
			continue
		}
		seen[export.Name] = true
		if strings.TrimSpace(export.Variable) == "" {
			c.error("", "INVALID_EXPORT_VARIABLE", "export variable is required")
		}
	}
}

// decode turns every node's raw arguments into its kind's argument struct.
func (c *compiler) decode() {
	for i := range c.def.Nodes {
		node := &c.def.Nodes[i]
		if _, indexed := c.byID[node.ID]; !indexed {
			continue
		}
		if node.Runnable == "" {
			c.error(node.ID, "MISSING_RUNNABLE", "node has no runnable")
			continue
		}
		kind, known := LookupKind(node.Runnable)
		if !known {
			c.error(node.ID, "UNKNOWN_RUNNABLE", fmt.Sprintf("unknown runnable %q; known: %s",
				node.Runnable, strings.Join(KindNames(), ", ")))
			continue
		}
		args, errs := kind.decode(node.Arguments)
		for _, err := range errs {
			c.error(node.ID, err.Code, err.Message)
		}
		if args == nil {
			continue
		}
		c.decoded[node.ID] = compiledArgs{kind: kind, args: args}
		if writer, ok := args.(VariableWriter); ok {
			for _, name := range writer.Writes() {
				c.assigned[name] = true
			}
		}
		for _, issue := range kind.Warnings(args) {
			c.warning(node.ID, issue.Code, issue.Message)
		}
	}
}

// references checks that every variable reference names a call attribute or a
// variable some node of the flow assigns.
func (c *compiler) references() {
	checkExport := func(export ExportDef) {
		if strings.TrimSpace(export.Variable) == "" {
			return
		}
		if decl, declared := c.declared[export.Variable]; declared {
			if decl.Default != nil || c.assigned[export.Variable] {
				return
			}
			c.error("", "UNKNOWN_VARIABLE",
				fmt.Sprintf("export %q references variable %q that is never set", export.Name, export.Variable))
			return
		}
		if !IsCallReference(export.Variable) && !c.assigned[export.Variable] {
			c.error("", "UNKNOWN_VARIABLE",
				fmt.Sprintf("export %q references unknown variable %q", export.Name, export.Variable))
		}
	}
	for _, export := range c.def.Exports {
		checkExport(export)
	}
	for i := range c.def.Nodes {
		node := &c.def.Nodes[i]
		decoded, ok := c.decoded[node.ID]
		if !ok {
			continue
		}
		check := func(ref string) {
			if _, declared := c.declared[ref]; declared {
				return
			}
			if !IsCallReference(ref) && !c.assigned[ref] {
				c.error(node.ID, "UNKNOWN_VARIABLE",
					fmt.Sprintf("%q is not a call attribute and no node assigns it", ref))
			}
		}
		for _, template := range templatedValues(decoded.args) {
			for _, ref := range TemplateRefs(template) {
				check(ref)
			}
		}
		for _, ref := range refValues(decoded.args) {
			check(ref)
		}
		if referencer, ok := decoded.args.(interface{ References() []string }); ok {
			for _, ref := range referencer.References() {
				check(ref)
			}
		}
	}
}

func edgeSet(node *NodeDef) map[string]bool {
	edges := make(map[string]bool, len(node.Transitions))
	for _, transition := range node.Transitions {
		edges[transition.Result] = true
	}
	return edges
}

// transitions checks every edge against what the node can produce, and every
// outcome against the edges it has.
func (c *compiler) transitions() {
	for i := range c.def.Nodes {
		node := &c.def.Nodes[i]
		decoded, ok := c.decoded[node.ID]
		if !ok {
			for _, transition := range node.Transitions {
				if c.byID[transition.Next] == nil {
					c.error(node.ID, "MISSING_TRANSITION_TARGET", fmt.Sprintf("transition %q references missing node %q", transition.Result, transition.Next))
				}
			}
			continue
		}
		c.nodeTransitions(node, decoded)
	}
}

func (c *compiler) nodeTransitions(node *NodeDef, decoded compiledArgs) {
	kind := decoded.kind
	if kind.Name() == "return" && len(node.Transitions) > 0 {
		c.error(node.ID, "RETURN_HAS_TRANSITIONS", "return node cannot have transitions")
	}
	edges := make(map[string]bool, len(node.Transitions))
	routesInput := false
	unroutable := false
	for _, transition := range node.Transitions {
		switch {
		case strings.TrimSpace(transition.Result) == "":
			c.error(node.ID, "EMPTY_TRANSITION_RESULT", "transition result is empty")
			continue
		case transition.Result != strings.TrimSpace(transition.Result):
			c.error(node.ID, "INVALID_TRANSITION_RESULT", fmt.Sprintf("transition result %q has leading or trailing whitespace", transition.Result))
			continue
		case edges[transition.Result]:
			c.error(node.ID, "DUPLICATE_TRANSITION_RESULT", fmt.Sprintf("duplicate transition result %q", transition.Result))
			continue
		}
		edges[transition.Result] = true
		if produces(kind, decoded.args, transition.Result) {
			if !strings.HasPrefix(transition.Result, "@") {
				routesInput = true
			}
		} else {
			unroutable = true
			c.error(node.ID, "IMPOSSIBLE_TRANSITION",
				fmt.Sprintf("transition %q can never match: %s does not produce it", transition.Result, kind.Name()))
		}
		if c.byID[transition.Next] == nil {
			c.error(node.ID, "MISSING_TRANSITION_TARGET", fmt.Sprintf("transition %q references missing node %q", transition.Result, transition.Next))
		}
	}

	missingErrorEdge := false
	for _, outcome := range kind.Outcomes() {
		if outcome.Failure {
			// A failure result without its own transition takes @error.
			if !edges[outcome.Value] && !edges[ResultError] && !c.hasFallback {
				missingErrorEdge = true
			}
			continue
		}
		// Input's @success only routes values no key transition claims.
		if outcome.Value == ResultSuccess && kind.TakesInput() {
			continue
		}
		// A terminal kind's successful result may end the run with no
		// outgoing edge: the call is handed off or the flow finished.
		// Other non-failure outcomes (queue @digit when DTMF is enabled)
		// still need an edge or the flow fallback.
		if kind.EndsRun() && !outcome.Failure {
			if outcome.Value == ResultSuccess {
				continue
			}
			if gated, ok := decoded.args.(interface{ RequiresEdge(string) bool }); ok &&
				!gated.RequiresEdge(outcome.Value) {
				continue
			}
		}
		if !edges[outcome.Value] && !c.hasFallback {
			c.error(node.ID, missingEdgeCode(outcome.Value),
				fmt.Sprintf("node returns %s but has no transition for it and the flow has no fallback", outcome.Value))
		}
	}
	if missingErrorEdge {
		c.error(node.ID, "NO_ERROR_EDGE",
			"node can fail but has no @error transition and the flow has no fallback")
	}
	// A value transition the kind rejects leaves the node unroutable, which
	// IMPOSSIBLE_TRANSITION already reports.
	if kind.TakesInput() && !unroutable && !edges[ResultSuccess] && !routesInput && !c.hasFallback {
		c.error(node.ID, "MISSING_INPUT_EDGE",
			"input node routes neither a key nor @success and the flow has no fallback")
	}
}

func produces(kind Kind, args Args, result string) bool {
	if strings.HasPrefix(result, "@") {
		for _, outcome := range kind.Outcomes() {
			if outcome.Value == result {
				return true
			}
		}
		return false
	}
	return kind.Accepts(result, args)
}

func missingEdgeCode(result string) string {
	return "MISSING_" + strings.ToUpper(strings.TrimPrefix(result, "@")) + "_EDGE"
}

// reachability reports nodes that neither the start nor the fallback can reach.
func (c *compiler) reachability() {
	reachable := make(map[string]bool, len(c.byID))
	queue := make([]*NodeDef, 0, 2)
	for _, id := range []string{c.def.Start, c.def.Fallback} {
		if node := c.byID[id]; node != nil {
			queue = append(queue, node)
		}
	}
	for len(queue) > 0 {
		node := queue[0]
		queue = queue[1:]
		if reachable[node.ID] {
			continue
		}
		reachable[node.ID] = true
		for _, transition := range node.Transitions {
			if target := c.byID[transition.Next]; target != nil {
				queue = append(queue, target)
			}
		}
	}
	for id := range c.byID {
		if !reachable[id] {
			c.error(id, "UNREACHABLE_NODE", "node is not reachable from the start or fallback node")
		}
	}
}

// fallback checks the fallback node itself. It is entered at most once, so
// every result it can produce needs a transition of its own.
func (c *compiler) fallback() {
	node := c.byID[c.def.Fallback]
	if node == nil {
		c.warning("", "NO_FALLBACK", "flow has no fallback node; an unmatched result hangs up the caller")
		return
	}
	decoded, ok := c.decoded[node.ID]
	if !ok {
		return
	}
	edges := edgeSet(node)
	canFail := false
	for _, outcome := range decoded.kind.Outcomes() {
		canFail = canFail || outcome.Failure
	}
	if canFail && !edges[ResultError] {
		// No @error transition means every failure needs a transition of its own.
		for _, outcome := range decoded.kind.Outcomes() {
			if outcome.Failure && !edges[outcome.Value] {
				c.error(node.ID, "FALLBACK_NO_ERROR_EDGE",
					fmt.Sprintf("fallback node can return %s but has no transition for it", outcome.Value))
				break
			}
		}
	}
	for _, outcome := range decoded.kind.Outcomes() {
		if outcome.Failure {
			continue
		}
		// A terminal node's successful result ends the flow; input's @success
		// covers unclaimed values. Other outcomes such as queue @digit still
		// need a transition unless the kind says this outcome is impossible.
		settled := (decoded.kind.EndsRun() && outcome.Value == ResultSuccess) ||
			(decoded.kind.TakesInput() && edges[ResultSuccess])
		if decoded.kind.EndsRun() && outcome.Value != ResultSuccess {
			if gated, ok := decoded.args.(interface{ RequiresEdge(string) bool }); ok &&
				!gated.RequiresEdge(outcome.Value) {
				settled = true
			}
		}
		if !edges[outcome.Value] && !settled {
			c.error(node.ID, "FALLBACK_NO_EXIT",
				fmt.Sprintf("fallback node returns %s but has no transition for it", outcome.Value))
		}
	}
}

func (c *compiler) flow() *Flow {
	flow := &Flow{
		ID:       c.def.ID,
		Domain:   c.def.Domain,
		Version:  c.def.Version,
		def:      c.def,
		byID:     make(map[string]*Node, len(c.decoded)),
		defaults: make(map[string]string, len(c.declared)),
		varTypes: make(map[string]string, len(c.declared)),
		exports:  append([]ExportDef(nil), c.def.Exports...),
	}
	for name, decl := range c.declared {
		if decl.Default != nil {
			flow.defaults[name] = string(*decl.Default)
		}
		kind := strings.TrimSpace(decl.Type)
		if kind == "" {
			kind = "string"
		}
		flow.varTypes[name] = kind
	}
	for i := range c.def.Nodes {
		def := &c.def.Nodes[i]
		decoded, ok := c.decoded[def.ID]
		if !ok {
			continue
		}
		node := &Node{NodeDef: *def, Kind: decoded.kind, Args: decoded.args}
		node.failures = make(map[string]bool)
		for _, outcome := range decoded.kind.Outcomes() {
			node.failures[outcome.Value] = outcome.Failure
		}
		node.input = decoded.kind.TakesInput()
		flow.nodes = append(flow.nodes, node)
		flow.byID[def.ID] = node
	}
	flow.start = flow.byID[c.def.Start]
	flow.fallback = flow.byID[c.def.Fallback]
	return flow
}

func sortIssues(issues []Issue) {
	sort.SliceStable(issues, func(i, j int) bool {
		if issues[i].NodeID != issues[j].NodeID {
			return issues[i].NodeID < issues[j].NodeID
		}
		if issues[i].Code != issues[j].Code {
			return issues[i].Code < issues[j].Code
		}
		return issues[i].Message < issues[j].Message
	})
}
