// Package domain contains the canonical tenant domain validation rules.
package domain

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
)

const (
	// Default is the reserved system domain used for shared defaults.
	Default = "default"
	// MaxLength matches the width of every domain column in the database.
	MaxLength = 64
)

// ErrInvalid is returned when a tenant domain is empty, too long or malformed.
var ErrInvalid = errors.New("invalid domain")

// ErrNotFound is returned when a referenced tenant domain does not exist.
var ErrNotFound = errors.New("domain not found")

// Pattern matches one canonical lower-case tenant domain.
var Pattern = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9.-]{0,62}[a-z0-9])?$`)

// Normalize lower-cases and trims a domain name. It does not validate it.
func Normalize(raw string) string {
	return strings.ToLower(strings.TrimSpace(raw))
}

// Validate returns the canonical domain or ErrInvalid.
func Validate(raw string) (string, error) {
	normalized := Normalize(raw)
	if normalized == "" {
		return "", fmt.Errorf("%w: domain is required", ErrInvalid)
	}
	if len(normalized) > MaxLength || !Pattern.MatchString(normalized) {
		return "", fmt.Errorf("%w: %q", ErrInvalid, normalized)
	}
	return normalized, nil
}
