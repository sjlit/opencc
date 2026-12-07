package esl

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strconv"
)

// ChannelInfo is the subset of `show channels as json` used for reconciliation.
type ChannelInfo struct {
	UUID         string `json:"uuid"`
	CallUUID     string `json:"call_uuid"`
	Name         string `json:"name"`
	Direction    string `json:"direction"`
	CreatedEpoch int64  `json:"created_epoch"`
}

// Channels lists the channels that currently exist on the node. A failed or
// malformed response is returned as an error; callers must never treat an
// error as an empty channel list.
func (c *Client) Channels(ctx context.Context) ([]ChannelInfo, error) {
	body, err := c.API(ctx, "show channels as json")
	if err != nil {
		return nil, err
	}
	return parseChannels([]byte(body))
}

func parseChannels(body []byte) ([]ChannelInfo, error) {
	body = bytes.TrimSpace(body)
	if len(body) == 0 {
		return nil, fmt.Errorf("show channels returned an empty response")
	}

	var rows []map[string]any
	if body[0] == '[' {
		if err := json.Unmarshal(body, &rows); err != nil {
			return nil, fmt.Errorf("parse channels: %w", err)
		}
	} else {
		var wrapper struct {
			RowCount *int             `json:"row_count"`
			Rows     []map[string]any `json:"rows"`
		}
		if err := json.Unmarshal(body, &wrapper); err != nil {
			return nil, fmt.Errorf("parse channels: %w", err)
		}
		if wrapper.Rows == nil {
			var probe map[string]json.RawMessage
			if err := json.Unmarshal(body, &probe); err != nil {
				return nil, fmt.Errorf("parse channels: %w", err)
			}
			if _, ok := probe["rows"]; !ok {
				// FreeSWITCH returns {"row_count":0} with no rows array when
				// the node is idle.
				if wrapper.RowCount == nil || *wrapper.RowCount != 0 {
					return nil, fmt.Errorf("parse channels: missing rows field")
				}
			}
		}
		rows = wrapper.Rows
	}

	channels := make([]ChannelInfo, 0, len(rows))
	for i, row := range rows {
		uuid := fieldString(row, "uuid")
		if uuid == "" {
			return nil, fmt.Errorf("parse channels: row %d has no uuid", i)
		}
		channels = append(channels, ChannelInfo{
			UUID:         uuid,
			CallUUID:     fieldString(row, "call_uuid"),
			Name:         fieldString(row, "name"),
			Direction:    fieldString(row, "direction"),
			CreatedEpoch: fieldInt64(row, "created_epoch"),
		})
	}
	return channels, nil
}

func fieldString(row map[string]any, key string) string {
	switch value := row[key].(type) {
	case string:
		return value
	case float64:
		return strconv.FormatFloat(value, 'f', -1, 64)
	case json.Number:
		return value.String()
	default:
		return ""
	}
}

func fieldInt64(row map[string]any, key string) int64 {
	switch value := row[key].(type) {
	case string:
		n, _ := strconv.ParseInt(value, 10, 64)
		return n
	case float64:
		return int64(value)
	case json.Number:
		n, _ := value.Int64()
		return n
	default:
		return 0
	}
}
