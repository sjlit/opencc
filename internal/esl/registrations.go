package esl

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
)

// RegistrationInfo is one row from "show registrations as json".
type RegistrationInfo struct {
	User        string
	Realm       string
	Contact     string
	Profile     string
	NetworkIP   string
	NetworkPort int
	Expires     int64
}

// Registrations lists the current SIP registrations on the node. It is used to
// rebuild in-memory registration state after an opencc restart.
func (c *Client) Registrations(ctx context.Context) ([]RegistrationInfo, error) {
	body, err := c.API(ctx, "show registrations as json")
	if err != nil {
		return nil, err
	}
	return parseRegistrations([]byte(body))
}

func parseRegistrations(body []byte) ([]RegistrationInfo, error) {
	body = bytes.TrimSpace(body)
	if len(body) == 0 {
		return nil, fmt.Errorf("show registrations returned an empty response")
	}
	var rows []map[string]any
	if body[0] == '[' {
		if err := json.Unmarshal(body, &rows); err != nil {
			return nil, fmt.Errorf("parse registrations: %w", err)
		}
	} else {
		var wrapper struct {
			Rows []map[string]any `json:"rows"`
		}
		if err := json.Unmarshal(body, &wrapper); err != nil {
			return nil, fmt.Errorf("parse registrations: %w", err)
		}
		rows = wrapper.Rows
	}
	result := make([]RegistrationInfo, 0, len(rows))
	for _, row := range rows {
		info := RegistrationInfo{
			User:      stringValue(row, "reg_user"),
			Realm:     stringValue(row, "realm"),
			Contact:   stringValue(row, "url"),
			NetworkIP: stringValue(row, "network_ip"),
		}
		info.Profile, info.Contact = parseRegistrationURL(info.Contact)
		if port, err := strconv.Atoi(stringValue(row, "network_port")); err == nil {
			info.NetworkPort = port
		}
		if expires, err := strconv.ParseInt(stringValue(row, "expires"), 10, 64); err == nil {
			info.Expires = expires
		}
		if info.User == "" || info.Realm == "" {
			continue
		}
		result = append(result, info)
	}
	return result, nil
}

func parseRegistrationURL(raw string) (profile, contact string) {
	raw = strings.TrimSpace(raw)
	if !strings.HasPrefix(raw, "sofia/") {
		return "", raw
	}
	rest := strings.TrimPrefix(raw, "sofia/")
	if idx := strings.IndexByte(rest, '/'); idx >= 0 {
		return rest[:idx], rest[idx+1:]
	}
	return rest, ""
}

func stringValue(row map[string]any, key string) string {
	value, ok := row[key]
	if !ok {
		return ""
	}
	return strings.TrimSpace(fmt.Sprint(value))
}
