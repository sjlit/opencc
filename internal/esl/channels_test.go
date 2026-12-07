package esl

import "testing"

func TestParseChannelsObject(t *testing.T) {
	body := []byte(`{
		"row_count": 2,
		"rows": [
			{"uuid":"uuid-1","call_uuid":"call-1","name":"1000","direction":"inbound","created_epoch":"1700000000"},
			{"uuid":"uuid-2","call_uuid":"call-1","name":"2000","direction":"outbound","created_epoch":1700000001}
		]
	}`)
	channels, err := parseChannels(body)
	if err != nil {
		t.Fatal(err)
	}
	if len(channels) != 2 {
		t.Fatalf("channels = %d, want 2", len(channels))
	}
	if channels[0].UUID != "uuid-1" || channels[0].CallUUID != "call-1" || channels[0].CreatedEpoch != 1700000000 {
		t.Fatalf("unexpected first channel: %+v", channels[0])
	}
	if channels[1].CreatedEpoch != 1700000001 {
		t.Fatalf("unexpected second channel: %+v", channels[1])
	}
}

func TestParseChannelsArray(t *testing.T) {
	channels, err := parseChannels([]byte(`[{"uuid":"uuid-1","call_uuid":"call-1"}]`))
	if err != nil {
		t.Fatal(err)
	}
	if len(channels) != 1 || channels[0].UUID != "uuid-1" {
		t.Fatalf("unexpected channels: %+v", channels)
	}
}

func TestParseChannelsEmptyRows(t *testing.T) {
	channels, err := parseChannels([]byte(`{"row_count":0,"rows":[]}`))
	if err != nil {
		t.Fatal(err)
	}
	if len(channels) != 0 {
		t.Fatalf("channels = %d, want 0", len(channels))
	}
}

func TestParseChannelsRejectsEmptyResponse(t *testing.T) {
	if _, err := parseChannels(nil); err == nil {
		t.Fatal("expected an error for an empty response")
	}
}

func TestParseChannelsEmptyWithoutRows(t *testing.T) {
	channels, err := parseChannels([]byte(`{"row_count":0}`))
	if err != nil {
		t.Fatal(err)
	}
	if len(channels) != 0 {
		t.Fatalf("channels = %d, want 0", len(channels))
	}
}

func TestParseChannelsRejectsMissingRows(t *testing.T) {
	if _, err := parseChannels([]byte(`{"row_count":2}`)); err == nil {
		t.Fatal("expected an error when rows is missing")
	}
}

func TestParseChannelsRejectsRowWithoutUUID(t *testing.T) {
	if _, err := parseChannels([]byte(`{"rows":[{"call_uuid":"call-1"}]}`)); err == nil {
		t.Fatal("expected an error when a row has no uuid")
	}
}
