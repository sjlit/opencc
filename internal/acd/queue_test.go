package acd

import (
	"errors"
	"testing"

	"github.com/sjlit/opencc/internal/telephony"
)

func TestNormalizeQueueMOH(t *testing.T) {
	def := QueueDefinition{Domain: "example.com", Name: "support", Enabled: true}
	if err := NormalizeQueueDefinition(&def); err != nil {
		t.Fatal(err)
	}
	if def.MOH != defaultQueueMOH {
		t.Fatalf("default moh = %q, want %q", def.MOH, defaultQueueMOH)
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
	if err := NormalizeQueueDefinition(&def); !errors.Is(err, telephony.ErrInvalidArgument) {
		t.Fatalf("expected invalid argument, got %v", err)
	}
}
