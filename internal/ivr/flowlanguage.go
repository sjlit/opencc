package ivr

import "github.com/sjlit/opencc/internal/flow"

// FlowLanguage adapts the IVR compiler and node registry to the flowservice
// validation port without making that workflow depend on the runtime package.
type FlowLanguage struct{}

func NewFlowLanguage() FlowLanguage { return FlowLanguage{} }

func (FlowLanguage) Compile(def *flow.FlowDef) flow.LintResult {
	_, lint := Compile(def)
	return lint
}

func (FlowLanguage) FlowVariables(def *flow.FlowDef) map[string]bool {
	return FlowVariables(def)
}

func (FlowLanguage) ExpressionListRefs(text string) []string {
	return ExpressionListRefs(text)
}

func (FlowLanguage) Catalog() flow.KindCatalog {
	return Catalog()
}
