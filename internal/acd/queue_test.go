package acd

import (
	"errors"
	"testing"

	tptypes "github.com/sjlit/opencc/internal/telephony/types"
)

func TestNormalizeQueueMOH(t *testing.T) {
	def := QueueDefinition{Domain: "example.com", Name: "support", Enabled: true}
	if err := NormalizeQueueDefinition(&def); err != nil {
		t.Fatal(err)
	}
	if def.MOH != defaultQueueMOH {
		t.Fatalf("default moh = %q, want %q", def.MOH, defaultQueueMOH)
	}
	if def.TTSEngine != defaultTTSEngine || def.AnnounceTemplate != defaultAnnounceText {
		t.Fatalf("unexpected tts defaults: %+v", def)
	}

	def.MOH = "local_stream://moh/8000"
	if err := NormalizeQueueDefinition(&def); err != nil {
		t.Fatal(err)
	}
	if def.MOH != "local_stream://moh/8000" {
		t.Fatalf("moh = %q", def.MOH)
	}

	def.MOH = "none"
	if err := NormalizeQueueDefinition(&def); err != nil {
		t.Fatal(err)
	}
	if queueMediaSound(def.MOH) != "" {
		t.Fatalf("none should disable media, got %q", queueMediaSound(def.MOH))
	}

	def.MOH = "bad sound with spaces"
	if err := NormalizeQueueDefinition(&def); !errors.Is(err, tptypes.ErrInvalidArgument) {
		t.Fatalf("expected invalid argument, got %v", err)
	}

	def.MOH = "local_stream://default"
	def.AnnounceTemplate = "you are | number {position}"
	if err := NormalizeQueueDefinition(&def); !errors.Is(err, tptypes.ErrInvalidArgument) {
		t.Fatalf("expected invalid announce template, got %v", err)
	}
	def.AnnounceTemplate = "您当前排在第{position}位，请稍候。"
	def.TTSVoice = "bad voice"
	if err := NormalizeQueueDefinition(&def); !errors.Is(err, tptypes.ErrInvalidArgument) {
		t.Fatalf("expected invalid tts voice, got %v", err)
	}
}

func TestNormalizeQueueWaitingCalls(t *testing.T) {
	tests := []struct {
		in   int
		want int
	}{
		{in: -2, want: -1},
		{in: -1, want: -1},
		{in: 0, want: 0},
		{in: 500, want: 500},
		{in: maxQueueWaitingCalls + 1, want: maxQueueWaitingCalls},
	}
	for _, tt := range tests {
		def := QueueDefinition{Domain: "example.com", Name: "support", Enabled: true, MaxWaitingCalls: tt.in}
		if err := NormalizeQueueDefinition(&def); err != nil {
			t.Fatal(err)
		}
		if def.MaxWaitingCalls != tt.want {
			t.Fatalf("MaxWaitingCalls(%d) = %d, want %d", tt.in, def.MaxWaitingCalls, tt.want)
		}
	}
}
