package ivr

import (
	"fmt"
	"strings"
	"time"
)

// CallAttributes are the read-only facts about the call a flow runs on. They
// are exposed to templates and conditions as call.<name>.
type CallAttributes struct {
	ID            string    `json:"id"`
	Domain        string    `json:"domain"`
	CallerNumber  string    `json:"caller_number"`
	CallerName    string    `json:"caller_name"`
	Destination   string    `json:"destination"`
	CallStartedAt time.Time `json:"call_started_at,omitempty"`
}

var callAttributesByName = map[string]func(CallAttributes) string{
	"id":            func(c CallAttributes) string { return c.ID },
	"domain":        func(c CallAttributes) string { return c.Domain },
	"caller_number": func(c CallAttributes) string { return c.CallerNumber },
	"caller_name":   func(c CallAttributes) string { return c.CallerName },
	"destination":   func(c CallAttributes) string { return c.Destination },
}

// IsCallReference reports whether ref is spelled call.<attribute> for one of
// the known call attributes.
func IsCallReference(ref string) bool {
	name, ok := strings.CutPrefix(ref, "call.")
	if !ok {
		return false
	}
	_, ok = callAttributesByName[name]
	return ok
}

// UnknownVariableError reports a reference to a flow variable that has no value.
type UnknownVariableError struct {
	Name string
}

func (e *UnknownVariableError) Error() string {
	return fmt.Sprintf("unknown variable %q", e.Name)
}

// TemplateValueError reports a value that holds template syntax of its own. A
// value is data: resolving it again would hand a caller-supplied name, such as
// the caller name, to FreeSWITCH's own variable expansion.
type TemplateValueError struct {
	Ref string
}

func (e *TemplateValueError) Error() string {
	return fmt.Sprintf("value of %q holds template syntax", e.Ref)
}

// Scope holds the variables of one flow run. Flow variables are written by
// input and assignment nodes; call attributes are read-only.
type Scope struct {
	call  CallAttributes
	flow  map[string]string
	types map[string]string
	lists CallerListResolver
}

// SetCallerListResolver attaches the caller-list lookup used by in_list().
func (s *Scope) SetCallerListResolver(resolver CallerListResolver) {
	s.lists = resolver
}

func NewScope(call CallAttributes) *Scope {
	return &Scope{call: call, flow: make(map[string]string), types: make(map[string]string)}
}

// Declare records the declared type of a flow variable.
func (s *Scope) Declare(name, kind string) {
	if kind == "" {
		kind = "string"
	}
	s.types[name] = kind
}

// Type returns the declared type of a variable, defaulting to string.
func (s *Scope) Type(name string) string {
	if kind := s.types[name]; kind != "" {
		return kind
	}
	return "string"
}

// CheckTyped validates value against the declared type of name without
// writing it.
func (s *Scope) CheckTyped(name, value string) error {
	switch s.Type(name) {
	case "number":
		if !jsonNumberPattern.MatchString(value) {
			return fmt.Errorf("variable %q expects a number, got %q", name, value)
		}
	case "bool":
		if value != "true" && value != "false" {
			return fmt.Errorf("variable %q expects a bool, got %q", name, value)
		}
	}
	return nil
}

// SetTyped writes a variable after checking its declared type.
func (s *Scope) SetTyped(name, value string) error {
	if err := s.CheckTyped(name, value); err != nil {
		return err
	}
	s.flow[name] = value
	return nil
}

func (s *Scope) Call() CallAttributes { return s.call }

// Set writes a flow variable.
func (s *Scope) Set(name, value string) { s.flow[name] = value }

// Lookup reads a reference for a condition: call.<attribute>, or the name of a
// flow variable. A flow variable that was never set reads as an empty value;
// ok is false only for a reference that names nothing.
func (s *Scope) Lookup(ref string) (value string, ok bool) {
	if name, isCall := strings.CutPrefix(ref, "call."); isCall {
		attribute, known := callAttributesByName[name]
		if !known {
			return "", false
		}
		return attribute(s.call), true
	}
	// A flow variable that was never set reads as empty; only a reference
	// that names nothing at all is unknown.
	return s.flow[ref], true
}

// Has reports whether ref currently has a value. Call attributes always
// exist; flow variables exist only after a node wrote them.
func (s *Scope) Has(ref string) bool {
	if name, isCall := strings.CutPrefix(ref, "call."); isCall {
		_, known := callAttributesByName[name]
		return known
	}
	_, set := s.flow[ref]
	return set
}

// FlowVars returns a copy of the flow variables.
func (s *Scope) FlowVars() map[string]string {
	vars := make(map[string]string, len(s.flow))
	for name, value := range s.flow {
		vars[name] = value
	}
	return vars
}

// Expand replaces every ${ref} in template with its value. A reference that
// names nothing, or a flow variable that was never set, is an error: an
// unresolved template must never be handed to FreeSWITCH, which would expand
// it against its own channel variables. The same goes for a value that holds
// a template itself; values are written once and never resolved again.
func (s *Scope) Expand(template string) (string, error) {
	var out strings.Builder
	last := 0
	for _, match := range templatePattern.FindAllStringSubmatchIndex(template, -1) {
		out.WriteString(template[last:match[0]])
		ref := template[match[2]:match[3]]
		value, err := s.resolve(ref)
		if err != nil {
			return "", err
		}
		if strings.Contains(value, "${") {
			return "", &TemplateValueError{Ref: ref}
		}
		out.WriteString(value)
		last = match[1]
	}
	out.WriteString(template[last:])
	if expanded := out.String(); strings.Contains(expanded, "${") {
		// No value holds a template, so one left over came from the template
		// itself and was never well formed.
		return "", fmt.Errorf("template %q is malformed", template)
	}
	return out.String(), nil
}

func (s *Scope) resolve(ref string) (string, error) {
	if name, isCall := strings.CutPrefix(ref, "call."); isCall {
		attribute, known := callAttributesByName[name]
		if !known {
			return "", &UnknownVariableError{Name: ref}
		}
		return attribute(s.call), nil
	}
	value, set := s.flow[ref]
	if !set {
		return "", &UnknownVariableError{Name: ref}
	}
	return value, nil
}
