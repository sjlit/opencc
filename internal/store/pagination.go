package store

import (
	"strings"

	"github.com/sjlit/opencc/internal/pagination"
)

const (
	DefaultPageLimit = pagination.DefaultLimit
	MaxPageLimit     = pagination.MaxLimit
)

// NormalizePage applies the API-wide pagination defaults and bounds.
func NormalizePage(limit, offset int) (int, int) {
	if limit <= 0 {
		limit = DefaultPageLimit
	}
	if limit > MaxPageLimit {
		limit = MaxPageLimit
	}
	if offset < 0 {
		offset = 0
	}
	return limit, offset
}

// LikePattern builds a parameterized LIKE pattern with an explicit escape
// character (!) so user supplied wildcards match literally across dialects.
func LikePattern(query string) string {
	escaped := strings.NewReplacer("!", "!!", "%", "!%", "_", "!_").Replace(query)
	return "%" + escaped + "%"
}

func likeClause(column string) string {
	return column + " LIKE ? ESCAPE '!'"
}
