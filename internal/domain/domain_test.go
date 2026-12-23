package domain

import (
	"errors"
	"strings"
	"testing"
)

func TestNormalizeAndValidate(t *testing.T) {
	got, err := Validate(" Example.COM ")
	if err != nil || got != "example.com" {
		t.Fatalf("Validate = %q, %v", got, err)
	}
	if _, err := Validate(""); !errors.Is(err, ErrInvalid) {
		t.Fatalf("empty error = %v", err)
	}
	if _, err := Validate("bad domain"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("space error = %v", err)
	}
	if _, err := Validate("a"); err != nil {
		t.Fatalf("single label rejected: %v", err)
	}
	tooLong := strings.Repeat("a", MaxLength+1)
	if _, err := Validate(tooLong); !errors.Is(err, ErrInvalid) {
		t.Fatalf("long domain error = %v", err)
	}
}
