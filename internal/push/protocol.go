package push

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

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

	CodeInvalidFrame        = "INVALID_FRAME"
	CodeInvalidType         = "INVALID_TYPE"
	CodeInvalidFilter       = "INVALID_FILTER"
	CodeInvalidInterval     = "INVALID_INTERVAL"
	CodeDuplicate           = "DUPLICATE_SUBSCRIPTION"
	CodeTooManySubs         = "TOO_MANY_SUBSCRIPTIONS"
	CodeLimitExceeded       = "LIMIT_EXCEEDED"
	CodeSnapshotUnavailable = "SNAPSHOT_UNAVAILABLE"
	CodeInternal            = "INTERNAL"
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
	Filter     events.Filter `json:"filter,omitempty"`
	IntervalMS *int          `json:"interval_ms,omitempty"`
}

type validatedSubscribe struct {
	id       string
	types    []string
	filter   events.Filter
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
	Data     events.Delta `json:"data"`
}

type eventFrame struct {
	Op      string          `json:"op"`
	EventID string          `json:"id,omitempty"`
	Type    string          `json:"type"`
	Time    time.Time       `json:"ts"`
	Data    json.RawMessage `json:"data"`
}

var allowedTypes = map[string]struct{}{
	events.TypeCallAssigned: {},
	events.TypeCallAnswered: {},
	events.TypeCallHungup:   {},
	events.TypeCallState:    {},
	"call.*":                {},
	"call.state.*":          {},
	events.TypeDeviceState:  {},
	"device.*":              {},
	"device.state.*":        {},
	events.TypeQueueWaiting: {},
	"queue.*":               {},
	"queue.waiting.*":       {},
	events.TypeMonitorState: {},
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

func validateFilter(filter events.Filter, maxValues int) (events.Filter, error) {
	if maxValues <= 0 {
		maxValues = 256
	}
	total := len(filter.UserIDs) + len(filter.DeviceNumbers) + len(filter.QueueNames) + len(filter.CallIDs)
	if total > maxValues {
		return events.Filter{}, newProtocolError(CodeLimitExceeded, "filter has too many values (max %d)", maxValues)
	}
	for _, id := range filter.UserIDs {
		if id == 0 {
			return events.Filter{}, newProtocolError(CodeInvalidFilter, "user_ids must not contain 0")
		}
	}
	normalized := events.Filter{
		UserIDs: append([]uint64(nil), filter.UserIDs...),
	}
	var err error
	if normalized.DeviceNumbers, err = normalizeStringList(filter.DeviceNumbers); err != nil {
		return events.Filter{}, err
	}
	if normalized.QueueNames, err = normalizeStringList(filter.QueueNames); err != nil {
		return events.Filter{}, err
	}
	if normalized.CallIDs, err = normalizeStringList(filter.CallIDs); err != nil {
		return events.Filter{}, err
	}
	return normalized, nil
}

// validateFilterApplicability rejects filters whose fields do not apply to
// any of the subscribed event types. Ignoring an inapplicable field silently
// would turn e.g. {"user_ids":[...]} on a queue subscription into "all queues".
func validateFilterApplicability(types []string, filter events.Filter) error {
	var allowUsers, allowDevices, allowQueues, allowCalls bool
	for _, pattern := range types {
		for _, callType := range []string{
			events.TypeCallAssigned, events.TypeCallAnswered, events.TypeCallHungup,
			events.TypeCallState,
		} {
			if events.MatchType(pattern, callType) {
				allowUsers, allowDevices, allowQueues, allowCalls = true, true, true, true
			}
		}
		if events.MatchType(pattern, events.TypeDeviceState) {
			allowUsers, allowDevices = true, true
		}
		if events.MatchType(pattern, events.TypeQueueWaiting) {
			allowQueues = true
		}
		if events.MatchType(pattern, events.TypeMonitorState) {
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

func errorFrameFor(err error) errorFrame {
	var pErr *protocolError
	if errors.As(err, &pErr) {
		return errorFrame{Op: opError, Code: pErr.code, Message: pErr.message}
	}
	return errorFrame{Op: opError, Code: CodeInternal, Message: "internal error"}
}
