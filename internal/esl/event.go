package esl

import (
	"maps"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const (
	EventNameDisconnected = "DISCONNECTED"
)

// Event 是 FreeSWITCH 的一个事件。
// 保留原始 header 名称（FreeSWITCH 的自定义变量通常是 variable_xxx 小写）。
type Event struct {
	Node        string
	ContentType string
	// ReceivedAt is the local receive time set by the reader. It is used for
	// dispatch-delay metrics and is zero for synthetic events in tests.
	ReceivedAt time.Time
	values     map[string]string
}

func newEvent(contentType string) *Event {
	return &Event{
		ContentType: contentType,
		values:      make(map[string]string),
	}
}

// NewEvent 创建一个空事件，主要用于测试和 fake ESL server。
func NewEvent() *Event {
	return newEvent(ContentTypeEventPlain)
}

func (e *Event) Set(key, value string) {
	if e.values == nil {
		e.values = make(map[string]string)
	}
	e.values[key] = value
}

func (e *Event) Get(key string) string {
	if e == nil || e.values == nil {
		return ""
	}
	if v, ok := e.values[key]; ok {
		return v
	}
	// FreeSWITCH uses a few headers whose spelling differs from the
	// canonical Go MIME form (for example Bridge-A-Unique-ID). Fall back to
	// a case-insensitive lookup so callers do not silently lose events.
	for k, v := range e.values {
		if strings.EqualFold(k, key) {
			return v
		}
	}
	return ""
}

// Getter 按顺序返回第一个非空值。
func (e *Event) Getter(keys ...string) string {
	if e == nil || e.values == nil {
		return ""
	}
	for _, key := range keys {
		if v := e.Get(key); v != "" {
			return v
		}
	}
	return ""
}

func (e *Event) Name() string {
	return e.Get("Event-Name")
}

func (e *Event) Subclass() string {
	return e.Get("Event-Subclass")
}

func (e *Event) UniqueID() string {
	return e.Get("Unique-ID")
}

func (e *Event) Timestamp() time.Time {
	if raw := e.Get("Event-Date-Timestamp"); raw != "" {
		if us, err := strconv.ParseInt(raw, 10, 64); err == nil && us > 0 {
			return time.UnixMicro(us)
		}
	}
	return time.Now()
}

func (e *Event) Values() map[string]string {
	out := make(map[string]string, len(e.values))
	maps.Copy(out, e.values)
	return out
}

func parsePlainEvent(buf []byte) *Event {
	event := newEvent(ContentTypeEventPlain)
	for rawLine := range strings.SplitSeq(string(buf), "\n") {
		line := strings.TrimSuffix(rawLine, "\r")
		if line == "" {
			continue
		}
		idx := strings.IndexByte(line, ':')
		if idx <= 0 {
			continue
		}
		key := strings.TrimSpace(line[:idx])
		value := strings.TrimSpace(line[idx+1:])
		if key == "" {
			continue
		}
		if strings.Contains(value, "%") {
			// FreeSWITCH uses percent-encoding, not HTML form encoding. Unlike
			// QueryUnescape, PathUnescape keeps a literal '+' in values such as
			// caller numbers and SIP URIs.
			if decoded, err := url.PathUnescape(value); err == nil {
				value = decoded
			}
		}
		event.Set(key, value)
	}
	return event
}
