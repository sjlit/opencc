package flow

import "encoding/json"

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
