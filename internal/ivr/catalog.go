package ivr

import (
	"encoding/json"
	"reflect"
	"sort"
	"strings"
)

// CatalogLimits are the flow-level bounds the compiler enforces.
type CatalogLimits struct {
	MaxNodes       int      `json:"max_nodes"`
	MaxExports     int      `json:"max_exports"`
	NodeIDPattern  string   `json:"node_id_pattern"`
	CallAttributes []string `json:"call_attributes"`
}

// OutcomeInfo is one result a kind can produce.
type OutcomeInfo struct {
	Value   string `json:"value"`
	Failure bool   `json:"failure"`
}

// FieldInfo describes one argument field of a node kind. It mirrors the
// compiler's own argument tags so an editor can build forms and basic checks
// without duplicating the rules; Compile remains authoritative.
type FieldInfo struct {
	Name     string          `json:"name"`
	Type     string          `json:"type"`
	Required bool            `json:"required,omitempty"`
	Min      *int64          `json:"min,omitempty"`
	Max      *int64          `json:"max,omitempty"`
	Enum     []string        `json:"enum,omitempty"`
	Pattern  string          `json:"pattern,omitempty"`
	Template bool            `json:"template,omitempty"`
	Ref      bool            `json:"ref,omitempty"`
	Default  json.RawMessage `json:"default,omitempty"`
}

// KindInfo is one registered node kind as exposed to clients.
type KindInfo struct {
	Name       string        `json:"name"`
	EndsRun    bool          `json:"ends_run"`
	TakesInput bool          `json:"takes_input"`
	Outcomes   []OutcomeInfo `json:"outcomes"`
	Fields     []FieldInfo   `json:"fields"`
}

// KindCatalog is the full description of the flow language.
type KindCatalog struct {
	Limits CatalogLimits `json:"limits"`
	Kinds  []KindInfo    `json:"kinds"`
}

// Catalog returns every registered kind in sorted name order.
func Catalog() KindCatalog {
	names := KindNames()
	infos := make([]KindInfo, 0, len(names))
	for _, name := range names {
		kind := kinds[name]
		outcomes := make([]OutcomeInfo, 0, len(kind.Outcomes()))
		for _, outcome := range kind.Outcomes() {
			outcomes = append(outcomes, OutcomeInfo{Value: outcome.Value, Failure: outcome.Failure})
		}
		fields := kind.fields()
		if fields == nil {
			fields = []FieldInfo{}
		}
		infos = append(infos, KindInfo{
			Name:       kind.Name(),
			EndsRun:    kind.EndsRun(),
			TakesInput: kind.TakesInput(),
			Outcomes:   outcomes,
			Fields:     fields,
		})
	}
	return KindCatalog{
		Limits: CatalogLimits{
			MaxNodes:       MaxFlowNodes,
			MaxExports:     maxFlowExports,
			NodeIDPattern:  nodeIDPattern.String(),
			CallAttributes: callAttributeNames(),
		},
		Kinds: infos,
	}
}

func callAttributeNames() []string {
	names := make([]string, 0, len(callAttributesByName))
	for name := range callAttributesByName {
		names = append(names, "call."+name)
	}
	sort.Strings(names)
	return names
}

func fieldInfosOf(t reflect.Type) []FieldInfo {
	spec := argSpecFor(t)
	fields := make([]FieldInfo, 0, len(spec.fields))
	for _, field := range spec.fields {
		info := FieldInfo{
			Name:     field.name,
			Type:     fieldTypeName(t.FieldByIndex(field.index).Type),
			Required: field.required,
			Pattern:  field.pattern,
			Template: field.template,
			Ref:      field.ref,
		}
		if field.hasMin {
			v := field.min
			info.Min = &v
		}
		if field.hasMax {
			v := field.max
			info.Max = &v
		}
		if len(field.enum) > 0 {
			info.Enum = append([]string(nil), field.enum...)
		}
		if len(field.def) > 0 {
			info.Default = append(json.RawMessage(nil), field.def...)
		}
		fields = append(fields, info)
	}
	return fields
}

func fieldTypeName(t reflect.Type) string {
	if t.Kind() == reflect.Ptr {
		t = t.Elem()
	}
	switch t {
	case reflect.TypeOf(Scalar("")):
		return "scalar"
	case reflect.TypeOf([]Scalar(nil)):
		return "scalar_list"
	case reflect.TypeOf(Seconds(0)):
		return "seconds"
	case reflect.TypeOf(map[string]string{}):
		return "string_map"
	}
	switch t.Kind() {
	case reflect.Bool:
		return "bool"
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return "int"
	case reflect.String:
		return "string"
	case reflect.Slice:
		if t.Elem().Kind() == reflect.String {
			return "string_list"
		}
	}
	return strings.ToLower(t.Kind().String())
}
