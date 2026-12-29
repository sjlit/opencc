package ivr

import (
	"encoding/json"
	"reflect"
	"sort"
	"strings"
)

// Catalog returns every registered kind in sorted name order.
func Catalog(registries ...*Registry) KindCatalog {
	registry := BuiltinRegistry()
	if len(registries) > 0 && registries[0] != nil {
		registry = registries[0]
	}
	names := registry.KindNames()
	infos := make([]KindInfo, 0, len(names))
	for _, name := range names {
		kind, _ := registry.LookupKind(name)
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
