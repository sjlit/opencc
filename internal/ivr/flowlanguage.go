package ivr

import "github.com/sjlit/opencc/internal/flow"

// FlowLanguage adapts the IVR compiler and node registry to the flowservice
// validation port without making that workflow depend on the runtime package.
type FlowLanguage struct {
	registry *Registry
}

func NewFlowLanguage(registries ...*Registry) FlowLanguage {
	registry := BuiltinRegistry()
	if len(registries) > 0 && registries[0] != nil {
		registry = registries[0]
	}
	return FlowLanguage{registry: registry}
}

func (l FlowLanguage) Compile(def *flow.FlowDef) flow.LintResult {
	_, lint := Compile(def, l.registry)
	return lint
}

func (l FlowLanguage) FlowVariables(def *flow.FlowDef) map[string]bool {
	return FlowVariables(def, l.registry)
}

func (l FlowLanguage) ExpressionListRefs(text string) []string {
	return ExpressionListRefs(text)
}

func (l FlowLanguage) Catalog() flow.KindCatalog {
	return Catalog(l.registry)
}
