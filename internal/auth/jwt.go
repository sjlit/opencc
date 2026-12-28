package auth

import (
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"

	"github.com/sjlit/opencc/internal/identity"
)

var (
	ErrTokenExpired = errors.New("access token expired")
	ErrTokenInvalid = errors.New("invalid access token")
)

// Claims is the access token payload. Domain/username/role/device number are
// informational for clients; the server always reloads the authoritative
// values from the users table.
type Claims struct {
	Domain              string `json:"domain"`
	Username            string `json:"username"`
	Role                string `json:"role,omitempty"`
	PrimaryDeviceNumber string `json:"device_number,omitempty"`
	SessionID           string `json:"sid"`
	jwt.RegisteredClaims
}

type Tokens struct {
	secret    []byte
	issuer    string
	audience  string
	accessTTL time.Duration
}

func NewTokens(secret, issuer, audience string, accessTTL time.Duration) *Tokens {
	return &Tokens{
		secret:    []byte(secret),
		issuer:    issuer,
		audience:  audience,
		accessTTL: accessTTL,
	}
}

func (t *Tokens) Issue(user identity.User, sessionID string) (string, time.Time, error) {
	now := time.Now()
	expiresAt := now.Add(t.accessTTL)
	claims := Claims{
		Domain:              user.Domain,
		Username:            user.Username,
		Role:                user.RoleCode,
		PrimaryDeviceNumber: user.PrimaryDeviceNumber,
		SessionID:           sessionID,
		Issuer:              t.issuer,
		Audience:            jwt.ClaimStrings{t.audience},
		Subject:             strconv.FormatUint(user.ID, 10),
		ID:                  uuid.NewString(),
		IssuedAt:            jwt.NewNumericDate(now),
		NotBefore:           jwt.NewNumericDate(now),
		ExpiresAt:           jwt.NewNumericDate(expiresAt),
	}
	token, err := jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString(t.secret)
	if err != nil {
		return "", time.Time{}, fmt.Errorf("sign access token: %w", err)
	}
	return token, expiresAt, nil
}

func (t *Tokens) Parse(raw string) (*Claims, error) {
	claims := &Claims{}
	token, err := jwt.ParseWithClaims(raw, claims, func(*jwt.Token) (any, error) {
		return t.secret, nil
	},
		jwt.WithValidMethods([]string{jwt.SigningMethodHS256.Alg()}),
		jwt.WithIssuer(t.issuer),
		jwt.WithAudience(t.audience),
		jwt.WithExpirationRequired(),
	)
	if err != nil {
		if errors.Is(err, jwt.ErrTokenExpired) {
			return nil, ErrTokenExpired
		}
		return nil, ErrTokenInvalid
	}
	if !token.Valid {
		return nil, ErrTokenInvalid
	}
	if claims.SessionID == "" || claims.Subject == "" {
		return nil, ErrTokenInvalid
	}
	return claims, nil
}
