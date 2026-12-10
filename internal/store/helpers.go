package store

import (
	"errors"

	"gorm.io/gorm"
)

// isDuplicateKey reports a unique-key violation. GORM's TranslateError option
// normalizes MySQL error 1062 and PostgreSQL error 23505 to ErrDuplicatedKey.
func isDuplicateKey(err error) bool {
	return errors.Is(err, gorm.ErrDuplicatedKey)
}

// nullableString maps the empty string to SQL NULL. It is used for nullable
// unique columns where multiple empty values must not collide.
func nullableString(value string) *string {
	if value == "" {
		return nil
	}
	copy := value
	return &copy
}

func derefString(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}
