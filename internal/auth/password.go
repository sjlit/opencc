package auth

import (
	"fmt"

	"golang.org/x/crypto/bcrypt"
)

const (
	PasswordMinBytes = 8
	PasswordMaxBytes = 72
	bcryptCost       = 12
)

var dummyPasswordHash = []byte("$2a$12$6eD27cxswHo5PmGj0zgtVOD3ZREzFbw784XkPEZGspbScCFG56JSi")

func ValidatePassword(password string) error {
	if len(password) < PasswordMinBytes {
		return fmt.Errorf("password must be at least %d bytes", PasswordMinBytes)
	}
	if len(password) > PasswordMaxBytes {
		return fmt.Errorf("password must be at most %d bytes", PasswordMaxBytes)
	}
	return nil
}

func HashPassword(password string) (string, error) {
	if err := ValidatePassword(password); err != nil {
		return "", err
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcryptCost)
	if err != nil {
		return "", fmt.Errorf("hash password: %w", err)
	}
	return string(hash), nil
}

func VerifyPassword(hash, password string) bool {
	return bcrypt.CompareHashAndPassword([]byte(hash), []byte(password)) == nil
}

// CompareDummyPassword burns roughly the same amount of time as a real
// bcrypt comparison, preventing user-name enumeration through response time.
func CompareDummyPassword(password string) {
	_ = bcrypt.CompareHashAndPassword(dummyPasswordHash, []byte(password))
}
