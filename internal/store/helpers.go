package store

import (
	"context"
	"errors"
	"fmt"
	"time"

	"gorm.io/gorm"

	"github.com/sjlit/opencc/internal/store/model"
	"github.com/sjlit/opencc/internal/timebase"
)

// isDuplicateKey reports a unique-key violation. GORM's TranslateError option
// normalizes MySQL error 1062 and PostgreSQL error 23505 to ErrDuplicatedKey.
func isDuplicateKey(err error) bool {
	return errors.Is(err, gorm.ErrDuplicatedKey)
}

// isForeignKeyViolation reports a foreign-key violation. GORM translates the
// MySQL/PostgreSQL errors to ErrForeignKeyViolated.
func isForeignKeyViolation(err error) bool {
	return errors.Is(err, gorm.ErrForeignKeyViolated)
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

func intPointer(value int) *int {
	if value <= 0 {
		return nil
	}
	copy := value
	return &copy
}

func intValue(value *int) int {
	if value == nil {
		return 0
	}
	return *value
}

func nullableIntValue(value int) any {
	if value <= 0 {
		return nil
	}
	return value
}

func derefString(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}

// domainExists reports whether a canonical domain row exists.
func domainExists(ctx context.Context, db *gorm.DB, domain string) (bool, error) {
	var count int64
	if err := db.WithContext(ctx).Model(&model.Domain{}).
		Where("name = ?", normalizeFlowDomain(domain)).
		Count(&count).Error; err != nil {
		return false, err
	}
	return count > 0, nil
}

// classifyDomainError translates a domain foreign-key violation into
// ErrDomainNotFound when the referenced domain row is missing.
func classifyDomainError(ctx context.Context, db *gorm.DB, domain string, err error) error {
	if err == nil || !isForeignKeyViolation(err) {
		return nil
	}
	exists, checkErr := domainExists(ctx, db, domain)
	if checkErr != nil {
		return fmt.Errorf("check domain %s: %w", domain, checkErr)
	}
	if !exists {
		return ErrDomainNotFound
	}
	return nil
}

func derefTime(value *time.Time) time.Time {
	if value == nil || value.IsZero() {
		return time.Time{}
	}
	return timebase.In(*value)
}

func timePtr(value time.Time) *time.Time {
	if value.IsZero() {
		return nil
	}
	copy := timebase.In(value)
	return &copy
}
