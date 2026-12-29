package push

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/sjlit/opencc/internal/realtime/schema"

	"github.com/sjlit/opencc/internal/events"
)

const (
	opSubscribe    = "subscribe"
	opUnsubscribe  = "unsubscribe"
	opAck          = "ack"
	opUnsubscribed = "unsubscribed"
	opSnapshot     = "snapshot"
	opDelta        = "delta"
	opEvent        = "event"
	opError        = "error"

	CodeInvalidFrame    = "INVALID_FRAME"
	CodeInvalidType     = "INVALID_TYPE"
	CodeInvalidFilter   = "INVALID_FILTER"
	CodeInvalidInterval = "INVALID_INTERVAL"
	CodeDuplicate       = "DUPLICATE_SUBSCRIPTION"
	CodeTooManySubs     = "TOO_MANY_SUBSCRIPTIONS"
	CodeLimitExceeded   = "LIMIT_EXCEEDED"
	CodeForbidden       = "FORBIDDEN"
	CodeInternal        = "INTERNAL"
)

type protocolError struct {
	code    string
	message string
}

func (e *protocolError) Error() string { return e.message }

func newProtocolError(code, format string, args ...any) *protocolError {
	return &protocolError{code: code, message: fmt.Sprintf(format, args...)}
}

type clientFrame struct {
	Op         string        `json:"op"`
	ID         string        `json:"id,omitempty"`
	Types      []string      `json:"types,omitempty"`
	Filter     schema.Filter `json:"filter,omitempty"`
	IntervalMS *int          `json:"interval_ms,omitempty"`
}

type validatedSubscribe struct {
	id       string
	types    []string
	filter   schema.Filter
	interval time.Duration
}

type ackFrame struct {
	Op     string `json:"op"`
	ID     string `json:"id"`
	Action string `json:"action"`
}

type unsubscribedFrame struct {
	Op string `json:"op"`
	ID string `json:"id"`
}

type errorFrame struct {
	Op      string `json:"op"`
	ID      string `json:"id,omitempty"`
	Code    string `json:"code"`
	Message string `json:"message"`
}

type snapshotFrame struct {
	Op       string            `json:"op"`
	ID       string            `json:"id"`
	Type     string            `json:"type"`
	Time     time.Time         `json:"ts"`
	Revision uint64            `json:"revision"`
	Data     []json.RawMessage `json:"data"`
}

type deltaFrame struct {
	Op       string       `json:"op"`
	ID       string       `json:"id"`
	Type     string       `json:"type"`
	Time     time.Time    `json:"ts"`
	Revision uint64       `json:"revision,omitempty"`
	Data     schema.Delta `json:"data"`
}

type eventFrame struct {
	Op      string          `json:"op"`
	EventID string          `json:"id,omitempty"`
	Type    string          `json:"type"`
	Time    time.Time       `json:"ts"`
	Data    json.RawMessage `json:"data"`
}

var allowedTypes = map[string]struct{}{
	schema.TypeCallAssigned: {},
	schema.TypeCallAnswered: {},
	schema.TypeCallHungup:   {},
	schema.TypeCallState:    {},
	"call.*":                {},
	"call.state.*":          {},
	schema.TypeDeviceState:  {},
	"device.*":              {},
	"device.state.*":        {},
	schema.TypeQueueWaiting: {},
	"queue.*":               {},
	"queue.waiting.*":       {},
	schema.TypeMonitorState: {},
	"monitor.*":             {},
	"monitor.state.*":       {},
}

func decodeClientFrame(data []byte) (clientFrame, error) {
	var frame clientFrame
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&frame); err != nil {
		return clientFrame{}, newProtocolError(CodeInvalidFrame, "invalid JSON frame: %v", err)
	}
	var trailing any
	if err := decoder.Decode(&trailing); err != io.EOF {
		return clientFrame{}, newProtocolError(CodeInvalidFrame, "unexpected trailing data")
	}
	return frame, nil
}

func validateSubscribe(frame clientFrame, maxFilterValues int, minInterval, maxInterval time.Duration) (validatedSubscribe, error) {
	id := strings.TrimSpace(frame.ID)
	if id == "" {
		return validatedSubscribe{}, newProtocolError(CodeInvalidFrame, "subscription id is required")
	}
	if len(id) > 128 {
		return validatedSubscribe{}, newProtocolError(CodeInvalidFrame, "subscription id is too long")
	}
	if len(frame.Types) == 0 {
		return validatedSubscribe{}, newProtocolError(CodeInvalidType, "at least one event type is required")
	}
	types := make([]string, 0, len(frame.Types))
	seen := make(map[string]struct{}, len(frame.Types))
	for _, raw := range frame.Types {
		eventType := strings.TrimSpace(raw)
		if eventType == "" {
			return validatedSubscribe{}, newProtocolError(CodeInvalidType, "empty event type")
		}
		if _, ok := allowedTypes[eventType]; !ok {
			return validatedSubscribe{}, newProtocolError(CodeInvalidType, "unsupported event type %q", eventType)
		}
		if _, ok := seen[eventType]; ok {
			continue
		}
		seen[eventType] = struct{}{}
		types = append(types, eventType)
	}
	filter, err := validateFilter(frame.Filter, maxFilterValues)
	if err != nil {
		return validatedSubscribe{}, err
	}
	if err := validateFilterApplicability(types, filter); err != nil {
		return validatedSubscribe{}, err
	}
	intervalMS := 0
	if frame.IntervalMS != nil {
		intervalMS = *frame.IntervalMS
	}
	if intervalMS < 0 {
		return validatedSubscribe{}, newProtocolError(CodeInvalidInterval, "interval_ms must not be negative")
	}
	interval := time.Duration(intervalMS) * time.Millisecond
	if interval > 0 && (interval < minInterval || interval > maxInterval) {
		return validatedSubscribe{}, newProtocolError(CodeInvalidInterval,
			"interval_ms must be 0 or between %d and %d", minInterval.Milliseconds(), maxInterval.Milliseconds())
	}
	return validatedSubscribe{id: id, types: types, filter: filter, interval: interval}, nil
}

func validateFilter(filter schema.Filter, maxValues int) (schema.Filter, error) {
	if maxValues <= 0 {
		maxValues = 256
	}
	total := len(filter.UserIDs) + len(filter.DeviceNumbers) + len(filter.QueueNames) + len(filter.CallIDs)
	if total > maxValues {
		return schema.Filter{}, newProtocolError(CodeLimitExceeded, "filter has too many values (max %d)", maxValues)
	}
	for _, id := range filter.UserIDs {
		if id == 0 {
			return schema.Filter{}, newProtocolError(CodeInvalidFilter, "user_ids must not contain 0")
		}
	}
	normalized := schema.Filter{
		UserIDs: append([]uint64(nil), filter.UserIDs...),
	}
	var err error
	if normalized.DeviceNumbers, err = normalizeStringList(filter.DeviceNumbers); err != nil {
		return schema.Filter{}, err
	}
	if normalized.QueueNames, err = normalizeStringList(filter.QueueNames); err != nil {
		return schema.Filter{}, err
	}
	if normalized.CallIDs, err = normalizeStringList(filter.CallIDs); err != nil {
		return schema.Filter{}, err
	}
	return normalized, nil
}

// validateFilterApplicability rejects filters whose fields do not apply to
// any of the subscribed event types. Ignoring an inapplicable field silently
// would turn e.g. {"user_ids":[...]} on a queue subscription into "all queues".
func validateFilterApplicability(types []string, filter schema.Filter) error {
	var allowUsers, allowDevices, allowQueues, allowCalls bool
	for _, pattern := range types {
		for _, callType := range []string{
			schema.TypeCallAssigned, schema.TypeCallAnswered, schema.TypeCallHungup,
			schema.TypeCallState,
		} {
			if events.MatchType(pattern, callType) {
				allowUsers, allowDevices, allowQueues, allowCalls = true, true, true, true
			}
		}
		if events.MatchType(pattern, schema.TypeDeviceState) {
			allowUsers, allowDevices = true, true
		}
		if events.MatchType(pattern, schema.TypeQueueWaiting) {
			allowQueues = true
		}
		if events.MatchType(pattern, schema.TypeMonitorState) {
			allowDevices, allowCalls = true, true
		}
	}
	switch {
	case len(filter.UserIDs) > 0 && !allowUsers:
		return newProtocolError(CodeInvalidFilter, "user_ids does not apply to the subscribed event types")
	case len(filter.DeviceNumbers) > 0 && !allowDevices:
		return newProtocolError(CodeInvalidFilter, "device_numbers does not apply to the subscribed event types")
	case len(filter.QueueNames) > 0 && !allowQueues:
		return newProtocolError(CodeInvalidFilter, "queue_names does not apply to the subscribed event types")
	case len(filter.CallIDs) > 0 && !allowCalls:
		return newProtocolError(CodeInvalidFilter, "call_ids does not apply to the subscribed event types")
	}
	return nil
}

func normalizeStringList(values []string) ([]string, error) {
	if len(values) == 0 {
		return nil, nil
	}
	result := make([]string, 0, len(values))
	for _, value := range values {
		trimmed := strings.TrimSpace(value)
		if trimmed == "" {
			return nil, newProtocolError(CodeInvalidFilter, "filter values must not be empty")
		}
		result = append(result, trimmed)
	}
	return result, nil
}

func marshalFrame(value any) ([]byte, error) {
	data, err := json.Marshal(value)
	if err != nil {
		return nil, err
	}
	return data, nil
}

// appendJSONString writes a JSON string without the reflection and temporary
// allocations of encoding/json. Invalid UTF-8 is replaced like encoding/json.
func appendJSONString(dst []byte, value string) []byte {
	dst = append(dst, '"')
	for i := 0; i < len(value); {
		c := value[i]
		if c < utf8.RuneSelf {
			switch c {
			case '"', '\\':
				dst = append(dst, '\\', c)
			case '\b':
				dst = append(dst, '\\', 'b')
			case '\f':
				dst = append(dst, '\\', 'f')
			case '\n':
				dst = append(dst, '\\', 'n')
			case '\r':
				dst = append(dst, '\\', 'r')
			case '\t':
				dst = append(dst, '\\', 't')
			default:
				if c < 0x20 {
					const hex = "0123456789abcdef"
					dst = append(dst, '\\', 'u', '0', '0', hex[c>>4], hex[c&0x0f])
				} else {
					dst = append(dst, c)
				}
			}
			i++
			continue
		}
		r, size := utf8.DecodeRuneInString(value[i:])
		if r == utf8.RuneError && size == 1 {
			dst = append(dst, `\ufffd`...)
			i++
			continue
		}
		if r == '\u2028' || r == '\u2029' {
			const hex = "0123456789abcdef"
			dst = append(dst, '\\', 'u', '2', '0', '2', hex[r&0x0f])
			i += size
			continue
		}
		dst = append(dst, value[i:i+size]...)
		i += size
	}
	return append(dst, '"')
}

// appendDeltaFrame encodes a delta frame directly. frame.Data.Upsert must
// contain valid JSON; ApplyState validates items once at ingress so this inner
// encoder can append them verbatim. Unlike encoding/json it does not escape
// HTML-sensitive characters (<, >, &); the output remains valid JSON.
func appendDeltaFrame(dst []byte, frame deltaFrame) []byte {
	return appendDeltaFrameAt(dst, frame, frame.Time.Format(time.RFC3339Nano))
}

func appendDeltaFrameAt(dst []byte, frame deltaFrame, ts string) []byte {
	size := 80 + len(frame.ID) + len(frame.Type) + len(ts)
	for _, item := range frame.Data.Upsert {
		size += len(item) + 1
	}
	for _, key := range frame.Data.Remove {
		size += len(key) + 3
	}
	if cap(dst)-len(dst) < size {
		grown := make([]byte, len(dst), len(dst)+size)
		copy(grown, dst)
		dst = grown
	}
	dst = append(dst, `{"op":"delta","id":`...)
	dst = appendJSONString(dst, frame.ID)
	dst = append(dst, `,"type":`...)
	dst = appendJSONString(dst, frame.Type)
	dst = append(dst, `,"ts":`...)
	dst = appendJSONString(dst, ts)
	if frame.Revision != 0 {
		dst = append(dst, `,"revision":`...)
		dst = appendUint(dst, frame.Revision)
	}
	dst = append(dst, `,"data":{`...)
	first := true
	if len(frame.Data.Upsert) > 0 {
		dst = append(dst, `"upsert":[`...)
		for i, item := range frame.Data.Upsert {
			if i > 0 {
				dst = append(dst, ',')
			}
			dst = append(dst, item...)
		}
		dst = append(dst, ']')
		first = false
	}
	if len(frame.Data.Remove) > 0 {
		if !first {
			dst = append(dst, ',')
		}
		dst = append(dst, `"remove":[`...)
		for i, key := range frame.Data.Remove {
			if i > 0 {
				dst = append(dst, ',')
			}
			dst = appendJSONString(dst, key)
		}
		dst = append(dst, ']')
	}
	dst = append(dst, `}}`...)
	return dst
}

func appendUint(dst []byte, value uint64) []byte {
	if value == 0 {
		return append(dst, '0')
	}
	var buf [20]byte
	pos := len(buf)
	for value > 0 {
		pos--
		buf[pos] = byte('0' + value%10)
		value /= 10
	}
	return append(dst, buf[pos:]...)
}

func errorFrameFor(err error) errorFrame {
	var pErr *protocolError
	if errors.As(err, &pErr) {
		return errorFrame{Op: opError, Code: pErr.code, Message: pErr.message}
	}
	return errorFrame{Op: opError, Code: CodeInternal, Message: "internal error"}
}
