package ivr

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	tenantdomain "github.com/sjlit/opencc/internal/domain"
)

// ArgError is one problem found while decoding a node's arguments. Code is
// stable for API clients: MISSING_<field>, INVALID_<field> or UNKNOWN_ARGUMENT.
type ArgError struct {
	Field   string
	Code    string
	Message string
}

// Validator is implemented by argument structs whose rules span fields.
type Validator interface {
	Validate() []ArgError
}

// Scalar is an argument that accepts a JSON string, number or boolean. The
// JSON text is kept verbatim, so a number such as 13800138000 never passes
// through float64 and comes back as 1.3800138e+10.
type Scalar string

func (s *Scalar) UnmarshalJSON(data []byte) error {
	text := strings.TrimSpace(string(data))
	switch {
	case text == "null":
		*s = ""
	case strings.HasPrefix(text, `"`):
		var value string
		if err := json.Unmarshal(data, &value); err != nil {
			return err
		}
		*s = Scalar(value)
	case text == "true", text == "false":
		*s = Scalar(text)
	default:
		var number json.Number
		if err := json.Unmarshal(data, &number); err != nil {
			return errors.New("must be a string, number or boolean")
		}
		*s = Scalar(number.String())
	}
	return nil
}

// Seconds is a duration written as a number of seconds in a flow definition.
type Seconds time.Duration

func (s *Seconds) UnmarshalJSON(data []byte) error {
	var seconds int64
	if err := json.Unmarshal(data, &seconds); err != nil {
		return errors.New("must be an integer number of seconds")
	}
	*s = Seconds(time.Duration(seconds) * time.Second)
	return nil
}

func (s Seconds) MarshalJSON() ([]byte, error) {
	return []byte(strconv.FormatInt(int64(time.Duration(s)/time.Second), 10)), nil
}

// Duration returns the value as a time.Duration.
func (s Seconds) Duration() time.Duration { return time.Duration(s) }

// The `v` struct tag lists rules separated by ";":
//
//	required          string must not be empty or blank
//	min=N;max=N       inclusive numeric range; a Seconds field counts seconds
//	enum=a,b          exact match against the listed values
//	pattern=<name>    value must satisfy a named pattern (see patterns below)
//	template          value is a ${var} template; the pattern check runs on it
//	                  with every ${...} replaced by a placeholder
//	ref               value names a flow variable or a call attribute
//	default=<json>    value used when the field is absent, as a JSON literal
//
// Rules for a slice field apply to each of its elements.
type argField struct {
	index    []int
	name     string
	list     bool
	required bool
	min, max int64
	hasMin   bool
	hasMax   bool
	enum     []string
	pattern  string
	template bool
	ref      bool
	def      json.RawMessage
}

type argSpec struct {
	fields []*argField
	byName map[string]*argField
}

var argSpecs sync.Map // reflect.Type -> *argSpec

var refNamePattern = regexp.MustCompile(`^[A-Za-z0-9_]{1,64}(\.[A-Za-z0-9_]{1,64})?$`)

var templatePattern = regexp.MustCompile(`\$\{([^{}]*)\}`)

func argSpecFor(t reflect.Type) *argSpec {
	if cached, ok := argSpecs.Load(t); ok {
		return cached.(*argSpec)
	}
	spec := &argSpec{byName: make(map[string]*argField)}
	collectArgFields(t, nil, spec)
	actual, _ := argSpecs.LoadOrStore(t, spec)
	return actual.(*argSpec)
}

func collectArgFields(t reflect.Type, prefix []int, spec *argSpec) {
	for i := 0; i < t.NumField(); i++ {
		field := t.Field(i)
		if !field.IsExported() {
			continue
		}
		path := append(append([]int(nil), prefix...), i)
		if field.Anonymous && field.Type.Kind() == reflect.Struct && field.Tag.Get("json") == "" {
			collectArgFields(field.Type, path, spec)
			continue
		}
		name, _, _ := strings.Cut(field.Tag.Get("json"), ",")
		if name == "" || name == "-" {
			continue
		}
		parsed := parseArgField(field, path, name)
		spec.fields = append(spec.fields, parsed)
		spec.byName[name] = parsed
	}
}

func parseArgField(field reflect.StructField, path []int, name string) *argField {
	spec := &argField{index: path, name: name}
	if field.Type.Kind() == reflect.Slice {
		spec.list = true
	}
	for _, item := range strings.Split(field.Tag.Get("v"), ";") {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}
		key, value, _ := strings.Cut(item, "=")
		switch key {
		case "required":
			spec.required = true
		case "min":
			spec.min, _ = strconv.ParseInt(value, 10, 64)
			spec.hasMin = true
		case "max":
			spec.max, _ = strconv.ParseInt(value, 10, 64)
			spec.hasMax = true
		case "enum":
			spec.enum = strings.Split(value, ",")
		case "pattern":
			spec.pattern = value
		case "template":
			spec.template = true
		case "ref":
			spec.ref = true
		case "default":
			spec.def = json.RawMessage(value)
		}
	}
	return spec
}

// decodeArgs fills dst from raw and returns every rule the values break.
// Unknown arguments are errors: a misspelled key must not publish silently.
func decodeArgs(raw json.RawMessage, dst any) []ArgError {
	spec := argSpecFor(reflect.TypeOf(dst).Elem())
	value := reflect.ValueOf(dst).Elem()
	var fields map[string]json.RawMessage
	if len(bytes.TrimSpace(raw)) > 0 {
		if err := json.Unmarshal(raw, &fields); err != nil {
			return []ArgError{{Code: "INVALID_ARGUMENTS", Message: "arguments must be a JSON object"}}
		}
	}
	names := make([]string, 0, len(fields))
	for name := range fields {
		names = append(names, name)
	}
	sort.Strings(names)

	var errs []ArgError
	// present holds the arguments that were given; failed, those that were
	// given but could not be decoded.
	present := make(map[string]bool, len(fields))
	failed := make(map[string]bool)
	for _, name := range names {
		field, known := spec.byName[name]
		if !known {
			errs = append(errs, ArgError{Field: name, Code: "UNKNOWN_ARGUMENT",
				Message: fmt.Sprintf("unknown argument %q", name)})
			continue
		}
		if problem, invalid := decodeField(fields[name], value.FieldByIndex(field.index), field); invalid {
			errs = append(errs, problem)
			failed[name] = true
			continue
		}
		present[name] = true
	}
	for _, field := range spec.fields {
		if failed[field.name] {
			// The problem was reported once already; a default or "required"
			// would describe a value the author never wrote.
			continue
		}
		target := value.FieldByIndex(field.index)
		if !present[field.name] {
			if len(field.def) == 0 {
				if field.required {
					errs = append(errs, missingArg(field))
				}
				continue
			}
			// A default is a JSON literal of the field's own type.
			_ = json.Unmarshal(field.def, target.Addr().Interface())
		}
		errs = append(errs, checkArgField(field, target)...)
	}
	return errs
}

func decodeField(raw json.RawMessage, target reflect.Value, field *argField) (ArgError, bool) {
	bad := func(problem string) (ArgError, bool) { return invalidArg(field, problem), true }
	if field.list {
		var items []json.RawMessage
		if err := json.Unmarshal(raw, &items); err != nil {
			return bad("must be an array")
		}
		if items == nil {
			// null leaves the field unset.
			target.Set(reflect.Zero(target.Type()))
			return ArgError{}, false
		}
		slice := reflect.MakeSlice(target.Type(), len(items), len(items))
		for i, item := range items {
			if err := json.Unmarshal(item, slice.Index(i).Addr().Interface()); err != nil {
				return bad("must be an array of strings, numbers or booleans")
			}
		}
		target.Set(slice)
		return ArgError{}, false
	}
	if err := json.Unmarshal(raw, target.Addr().Interface()); err != nil {
		return bad(typeProblem(target))
	}
	return ArgError{}, false
}

func typeProblem(target reflect.Value) string {
	if target.Kind() == reflect.Ptr {
		target = target.Elem()
	}
	switch target.Type() {
	case reflect.TypeOf(Seconds(0)):
		return "must be an integer number of seconds"
	case reflect.TypeOf(Scalar("")):
		return "must be a string, number or boolean"
	}
	switch target.Kind() {
	case reflect.Int, reflect.Int64:
		return "must be an integer"
	case reflect.Bool:
		return "must be a boolean"
	case reflect.String:
		return "must be a string"
	}
	return "has an unsupported type"
}

func missingArg(field *argField) ArgError {
	return ArgError{Field: field.name, Code: "MISSING_" + strings.ToUpper(field.name),
		Message: fmt.Sprintf("%s is required", field.name)}
}

func invalidArg(field *argField, problem string) ArgError {
	return ArgError{Field: field.name, Code: "INVALID_" + strings.ToUpper(field.name),
		Message: fmt.Sprintf("%s %s", field.name, problem)}
}

func checkArgField(field *argField, target reflect.Value) []ArgError {
	if field.list {
		var errs []ArgError
		for i := 0; i < target.Len(); i++ {
			errs = append(errs, checkArgText(field, textOf(target.Index(i)))...)
		}
		return errs
	}
	if target.Kind() == reflect.Ptr && target.IsNil() {
		return nil
	}
	if isText(target) {
		return checkArgText(field, textOf(target))
	}
	if field.hasMin || field.hasMax {
		n := target.Int()
		if target.Type() == reflect.TypeOf(Seconds(0)) {
			n /= int64(time.Second)
		}
		if (field.hasMin && n < field.min) || (field.hasMax && n > field.max) {
			return []ArgError{invalidArg(field, fmt.Sprintf("must be between %d and %d", field.min, field.max))}
		}
	}
	return nil
}

func isText(target reflect.Value) bool {
	if target.Kind() == reflect.Ptr {
		if target.IsNil() {
			return false
		}
		target = target.Elem()
	}
	return target.Kind() == reflect.String
}

func textOf(target reflect.Value) string {
	if target.Kind() == reflect.Ptr {
		target = target.Elem()
	}
	return target.String()
}

func checkArgText(field *argField, text string) []ArgError {
	invalid := func(problem string) []ArgError {
		return []ArgError{invalidArg(field, problem)}
	}
	if field.required && strings.TrimSpace(text) == "" {
		return []ArgError{missingArg(field)}
	}
	if strings.TrimSpace(text) == "" {
		return nil
	}
	if field.enum != nil && !contains(field.enum, text) {
		return invalid(fmt.Sprintf("must be one of %s", strings.Join(field.enum, ", ")))
	}
	if field.template {
		if err := validateTemplate(text); err != nil {
			return invalid(err.Error())
		}
	}
	if field.ref {
		if !refNamePattern.MatchString(text) {
			return invalid("must be a flow variable name or call.<attribute>")
		}
	}
	if field.pattern != "" {
		check := patterns[field.pattern]
		if check == nil {
			return invalid("has an unknown pattern")
		}
		value := text
		if field.template {
			// The references are resolved at runtime; check the static part.
			value = templatePattern.ReplaceAllString(value, "x")
		}
		if err := check(value); err != nil {
			return invalid(err.Error())
		}
	}
	return nil
}

func contains(values []string, value string) bool {
	for _, candidate := range values {
		if candidate == value {
			return true
		}
	}
	return false
}

func validateTemplate(text string) error {
	for _, match := range templatePattern.FindAllStringSubmatchIndex(text, -1) {
		if !refNamePattern.MatchString(text[match[2]:match[3]]) {
			return errors.New("has a malformed ${...} reference")
		}
	}
	rest := templatePattern.ReplaceAllString(text, "")
	if strings.Contains(rest, "${") {
		return errors.New("has a malformed ${...} reference")
	}
	return nil
}

// TemplateRefs lists the references used by a template.
func TemplateRefs(text string) []string {
	matches := templatePattern.FindAllStringSubmatch(text, -1)
	refs := make([]string, 0, len(matches))
	for _, match := range matches {
		refs = append(refs, match[1])
	}
	return refs
}

// templatedValues returns every template string in a decoded argument set.
func templatedValues(args Args) []string {
	spec := argSpecFor(reflect.TypeOf(args).Elem())
	value := reflect.ValueOf(args).Elem()
	var values []string
	for _, field := range spec.fields {
		if !field.template {
			continue
		}
		target := value.FieldByIndex(field.index)
		if field.list {
			for i := 0; i < target.Len(); i++ {
				values = append(values, textOf(target.Index(i)))
			}
			continue
		}
		if isText(target) {
			values = append(values, textOf(target))
		}
	}
	return values
}

// refValues returns every variable reference in a decoded argument set.
func refValues(args Args) []string {
	spec := argSpecFor(reflect.TypeOf(args).Elem())
	value := reflect.ValueOf(args).Elem()
	var refs []string
	for _, field := range spec.fields {
		if field.ref && isText(value.FieldByIndex(field.index)) {
			refs = append(refs, textOf(value.FieldByIndex(field.index)))
		}
	}
	return refs
}

var (
	soundPattern      = regexp.MustCompile(`^[^\s"'\\\x00-\x1f]{1,512}$`)
	regexpArgPattern  = regexp.MustCompile(`^[^\s"'\x00-\x1f]{1,128}$`)
	variablePattern   = regexp.MustCompile(`^[A-Za-z0-9_]{1,64}$`)
	devicePattern     = regexp.MustCompile(`^[A-Za-z0-9_+*#.\-]{1,64}$`)
	queueNamePattern  = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,64}$`)
	calendarPattern   = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,64}$`)
	terminatorPattern = regexp.MustCompile(`^[0-9*#]{1,8}$`)
	nodeIDPattern     = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,63}$`)
	targetPattern     = regexp.MustCompile(`^[A-Za-z0-9_+*#.\-]{1,128}$`)
	contextPattern    = regexp.MustCompile(`^[A-Za-z0-9_.\-]{1,64}$`)
)

// patterns are the named value checks a `v:"pattern=..."` tag can ask for.
// Kinds reuse them on values expanded at runtime.
var patterns = map[string]func(string) error{
	"sound":      validateSound,
	"regexp":     validateRegexp,
	"variable":   validateVariable,
	"device":     validatePattern(devicePattern, "is not a valid device number"),
	"queue":      validatePattern(queueNamePattern, "must match [A-Za-z0-9_.-]{1,64}"),
	"calendar":   validatePattern(calendarPattern, "must match [A-Za-z0-9_.-]{1,64}"),
	"terminator": validatePattern(terminatorPattern, "must contain only digits, * and # (1-8 characters)"),
	"target":     validatePattern(targetPattern, "has an invalid format"),
	"domain":     validateDomain,
	"context":    validatePattern(contextPattern, "has an invalid format"),
	"cause":      validateCause,
	"tts_engine": validatePattern(ttsEnginePattern, "must match [A-Za-z0-9_.-]{1,32}"),
	"tts_voice":  validatePattern(ttsVoicePattern, "must match [A-Za-z0-9_.:+-]{1,64}"),
	"speech":     validateSpeech,
	"flow_id":    validatePattern(regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,63}$`), "must match [a-z0-9][a-z0-9_-]{0,63}"),
}

func validatePattern(pattern *regexp.Regexp, problem string) func(string) error {
	return func(value string) error {
		if !pattern.MatchString(value) {
			return errors.New(problem)
		}
		return nil
	}
}

func validateDomain(value string) error {
	if _, err := tenantdomain.Validate(value); err != nil {
		return errors.New("has an invalid format")
	}
	return nil
}

func validateSound(value string) error {
	if !soundPattern.MatchString(value) {
		return errors.New("must not contain whitespace, quotes, backslashes or control characters")
	}
	return nil
}

func validateRegexp(value string) error {
	if !regexpArgPattern.MatchString(value) {
		return errors.New("must not contain whitespace, quotes or control characters")
	}
	if _, err := regexp.Compile(value); err != nil {
		return fmt.Errorf("is not a valid regular expression: %v", err)
	}
	return nil
}

func validateVariable(value string) error {
	if !variablePattern.MatchString(value) {
		return errors.New("must match [A-Za-z0-9_]{1,64}")
	}
	return nil
}

func validateCause(value string) error {
	if !contains(HangupCauses, value) {
		return errors.New("is not a FreeSWITCH hangup cause")
	}
	return nil
}

// HangupCauses are the cause names FreeSWITCH 1.10.10 accepts for a hangup.
var HangupCauses = []string{
	"NONE", "UNALLOCATED_NUMBER", "NO_ROUTE_TRANSIT_NET", "NO_ROUTE_DESTINATION",
	"CHANNEL_UNACCEPTABLE", "CALL_AWARDED_DELIVERED", "NORMAL_CLEARING", "USER_BUSY",
	"NO_USER_RESPONSE", "NO_ANSWER", "SUBSCRIBER_ABSENT", "CALL_REJECTED",
	"NUMBER_CHANGED", "REDIRECTION_TO_NEW_DESTINATION", "EXCHANGE_ROUTING_ERROR",
	"DESTINATION_OUT_OF_ORDER", "INVALID_NUMBER_FORMAT", "FACILITY_REJECTED",
	"RESPONSE_TO_STATUS_ENQUIRY", "NORMAL_UNSPECIFIED", "NORMAL_CIRCUIT_CONGESTION",
	"NETWORK_OUT_OF_ORDER", "NORMAL_TEMPORARY_FAILURE", "SWITCH_CONGESTION",
	"ACCESS_INFO_DISCARDED", "REQUESTED_CHAN_UNAVAIL", "PRE_EMPTED",
	"FACILITY_NOT_SUBSCRIBED", "OUTGOING_CALL_BARRED", "INCOMING_CALL_BARRED",
	"BEARERCAPABILITY_NOTAUTH", "BEARERCAPABILITY_NOTAVAIL", "SERVICE_UNAVAILABLE",
	"BEARERCAPABILITY_NOTIMPL", "CHAN_NOT_IMPLEMENTED", "FACILITY_NOT_IMPLEMENTED",
	"SERVICE_NOT_IMPLEMENTED", "INVALID_CALL_REFERENCE", "INCOMPATIBLE_DESTINATION",
	"INVALID_MSG_UNSPECIFIED", "MANDATORY_IE_MISSING", "MESSAGE_TYPE_NONEXIST",
	"WRONG_MESSAGE", "IE_NONEXIST", "INVALID_IE_CONTENTS", "WRONG_CALL_STATE",
	"RECOVERY_ON_TIMER_EXPIRE", "MANDATORY_IE_LENGTH_ERROR", "PROTOCOL_ERROR",
	"INTERWORKING", "SUCCESS", "ORIGINATOR_CANCEL", "CRASH", "SYSTEM_SHUTDOWN",
	"LOSE_RACE", "MANAGER_REQUEST", "BLIND_TRANSFER", "ATTENDED_TRANSFER",
	"ALLOTTED_TIMEOUT", "USER_CHALLENGE", "MEDIA_TIMEOUT", "PICKED_OFF",
	"USER_NOT_REGISTERED", "PROGRESS_TIMEOUT", "INVALID_GATEWAY", "GATEWAY_DOWN",
	"INVALID_URL", "INVALID_PROFILE", "NO_PICKUP", "SRTP_READ_ERROR", "BOWOUT",
	"BUSY_EVERYWHERE", "DECLINE", "DOES_NOT_EXIST_ANYWHERE", "NOT_ACCEPTABLE",
	"UNWANTED", "NO_IDENTITY", "BAD_IDENTITY_INFO", "UNSUPPORTED_CERTIFICATE",
	"INVALID_IDENTITY", "STALE_DATE", "REJECT_ALL",
}
