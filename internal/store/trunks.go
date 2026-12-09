package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
)

var (
	ErrTrunkNotFound = errors.New("trunk not found")
	ErrTrunkExists   = errors.New("trunk already exists")
	ErrTrunkInvalid  = errors.New("trunk is invalid")
	ErrTrunkInUse    = errors.New("trunk is referenced by an outbound route")
)

type TrunkMode string

const (
	TrunkModePeer           TrunkMode = "peer"
	TrunkModeRegister       TrunkMode = "register"
	TrunkModeRemoteRegister TrunkMode = "remote-register"
)

var (
	trunkNamePattern    = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)
	trunkProfilePattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)
	trunkTransport      = regexp.MustCompile(`^(udp|tcp|tls)$`)
)

// Trunk is one outbound SIP line. Mode determines which fields are active:
//
//	peer            proxy + gateway, no registration
//	register        proxy + gateway with SIP registration
//	remote-register external gateway registers to FreeSWITCH
type Trunk struct {
	Domain           string
	Name             string
	Mode             TrunkMode
	Profile          string
	GatewayName      string
	Proxy            string
	Transport        string
	Username         string
	Password         string
	FromDomain       string
	FromUser         string
	RegisterUser     string
	RegisterPassword string
	CallerIDName     string
	CallerIDNumber   string
	ExpireSeconds    int
	RetrySeconds     int
	CodecPrefs       string
	Enabled          bool
	Version          uint64
	CreatedAt        time.Time
	UpdatedAt        time.Time
}

type TrunkRepository struct {
	db *sql.DB
}

func (s *Store) Trunks() *TrunkRepository {
	return &TrunkRepository{db: s.db}
}

func NormalizeTrunk(trunk *Trunk) error {
	if trunk == nil {
		return fmt.Errorf("%w: nil trunk", ErrTrunkInvalid)
	}
	trunk.Domain = normalizeFlowDomain(trunk.Domain)
	trunk.Name = strings.TrimSpace(trunk.Name)
	trunk.Mode = TrunkMode(strings.ToLower(strings.TrimSpace(string(trunk.Mode))))
	trunk.Profile = strings.TrimSpace(trunk.Profile)
	if trunk.Profile == "" {
		trunk.Profile = "default"
	}
	trunk.GatewayName = strings.TrimSpace(trunk.GatewayName)
	trunk.Proxy = strings.TrimSpace(trunk.Proxy)
	trunk.Transport = strings.ToLower(strings.TrimSpace(trunk.Transport))
	if trunk.Transport == "" {
		trunk.Transport = "udp"
	}
	trunk.Username = strings.TrimSpace(trunk.Username)
	trunk.FromDomain = strings.TrimSpace(trunk.FromDomain)
	trunk.FromUser = strings.TrimSpace(trunk.FromUser)
	trunk.RegisterUser = strings.TrimSpace(trunk.RegisterUser)
	trunk.CallerIDName = strings.TrimSpace(trunk.CallerIDName)
	trunk.CallerIDNumber = strings.TrimSpace(trunk.CallerIDNumber)
	trunk.CodecPrefs = strings.TrimSpace(trunk.CodecPrefs)

	if !trunkNamePattern.MatchString(trunk.Name) {
		return fmt.Errorf("%w: invalid trunk name", ErrTrunkInvalid)
	}
	if !trunkProfilePattern.MatchString(trunk.Profile) {
		return fmt.Errorf("%w: invalid profile", ErrTrunkInvalid)
	}
	if trunk.Profile != "default" {
		return fmt.Errorf("%w: only the default sofia profile is supported", ErrTrunkInvalid)
	}
	if !trunkTransport.MatchString(trunk.Transport) {
		return fmt.Errorf("%w: transport must be udp/tcp/tls", ErrTrunkInvalid)
	}
	if trunk.ExpireSeconds < 0 || trunk.ExpireSeconds > 86400 {
		return fmt.Errorf("%w: expire_seconds out of range", ErrTrunkInvalid)
	}
	if trunk.RetrySeconds < 0 || trunk.RetrySeconds > 3600 {
		return fmt.Errorf("%w: retry_seconds out of range", ErrTrunkInvalid)
	}
	switch trunk.Mode {
	case TrunkModePeer:
		if err := normalizeGatewayFields(trunk); err != nil {
			return err
		}
		if trunk.Username != "" || trunk.Password != "" {
			return fmt.Errorf("%w: peer trunks must not set username/password", ErrTrunkInvalid)
		}
		if trunk.RegisterUser != "" || trunk.RegisterPassword != "" {
			return fmt.Errorf("%w: peer trunks must not set register_user", ErrTrunkInvalid)
		}
	case TrunkModeRegister:
		if err := normalizeGatewayFields(trunk); err != nil {
			return err
		}
		if trunk.Username == "" || trunk.Password == "" {
			return fmt.Errorf("%w: register trunks require username/password", ErrTrunkInvalid)
		}
		if trunk.RegisterUser != "" || trunk.RegisterPassword != "" {
			return fmt.Errorf("%w: register trunks must not set register_user", ErrTrunkInvalid)
		}
		if trunk.ExpireSeconds == 0 {
			trunk.ExpireSeconds = 3600
		}
		if trunk.RetrySeconds == 0 {
			trunk.RetrySeconds = 30
		}
	case TrunkModeRemoteRegister:
		if trunk.RegisterUser == "" || trunk.RegisterPassword == "" {
			return fmt.Errorf("%w: remote-register trunks require register_user/password", ErrTrunkInvalid)
		}
		if trunk.GatewayName != "" || trunk.Proxy != "" || trunk.Username != "" || trunk.Password != "" {
			return fmt.Errorf("%w: remote-register trunks must not set gateway/proxy/username", ErrTrunkInvalid)
		}
	default:
		return fmt.Errorf("%w: mode must be peer/register/remote-register", ErrTrunkInvalid)
	}
	return nil
}

func normalizeGatewayFields(trunk *Trunk) error {
	if trunk.Proxy == "" {
		return fmt.Errorf("%w: proxy is required", ErrTrunkInvalid)
	}
	if trunk.GatewayName == "" {
		trunk.GatewayName = gatewayNameFor(trunk.Domain, trunk.Name)
	}
	if len(trunk.GatewayName) > 64 {
		return fmt.Errorf("%w: gateway_name is too long", ErrTrunkInvalid)
	}
	return nil
}

func gatewayNameFor(domain, name string) string {
	raw := "cc_" + domain + "_" + name
	var b strings.Builder
	for _, r := range raw {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '_', r == '-', r == '.':
			b.WriteRune(r)
		default:
			b.WriteByte('_')
		}
	}
	out := b.String()
	if len(out) > 64 {
		out = out[:64]
	}
	return out
}

func (r *TrunkRepository) GetTrunk(ctx context.Context, domain, name string) (*Trunk, error) {
	domain = normalizeFlowDomain(domain)
	name = strings.TrimSpace(name)
	if name == "" {
		return nil, ErrTrunkNotFound
	}
	trunk, err := scanTrunk(r.db.QueryRowContext(ctx, trunkSelect+`
WHERE domain = ? AND name = ?
LIMIT 1`, domain, name))
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrTrunkNotFound
		}
		return nil, fmt.Errorf("get trunk %s/%s: %w", domain, name, err)
	}
	return trunk, nil
}

const trunkSelect = `
SELECT domain, name, mode, profile, gateway_name, proxy, transport,
       username, password, from_domain, from_user, register_user, register_password,
       caller_id_name, caller_id_number, expire_seconds, retry_seconds, codec_prefs,
       enabled, version, created_at, updated_at
FROM trunks`

func (r *TrunkRepository) ListTrunks(ctx context.Context, domain string) ([]Trunk, error) {
	domain = normalizeFlowDomain(domain)
	rows, err := r.db.QueryContext(ctx, trunkSelect+`
WHERE domain = ?
ORDER BY name`, domain)
	if err != nil {
		return nil, fmt.Errorf("list trunks %s: %w", domain, err)
	}
	defer rows.Close()
	result := make([]Trunk, 0)
	for rows.Next() {
		trunk, err := scanTrunk(rows)
		if err != nil {
			return nil, fmt.Errorf("scan trunk %s: %w", domain, err)
		}
		result = append(result, *trunk)
	}
	return result, rows.Err()
}

func (r *TrunkRepository) ListRemoteRegisters(ctx context.Context, domain string) ([]Trunk, error) {
	domain = normalizeFlowDomain(domain)
	rows, err := r.db.QueryContext(ctx, trunkSelect+`
WHERE domain = ? AND mode = 'remote-register' AND enabled = 1
ORDER BY register_user`, domain)
	if err != nil {
		return nil, fmt.Errorf("list remote-register trunks %s: %w", domain, err)
	}
	defer rows.Close()
	result := make([]Trunk, 0)
	for rows.Next() {
		trunk, err := scanTrunk(rows)
		if err != nil {
			return nil, fmt.Errorf("scan remote-register trunk %s: %w", domain, err)
		}
		result = append(result, *trunk)
	}
	return result, rows.Err()
}

func (r *TrunkRepository) GetRemoteRegister(ctx context.Context, domain, user string) (*Trunk, error) {
	domain = normalizeFlowDomain(domain)
	user = strings.TrimSpace(user)
	if user == "" {
		return nil, ErrTrunkNotFound
	}
	trunk, err := scanTrunk(r.db.QueryRowContext(ctx, trunkSelect+`
WHERE domain = ? AND mode = 'remote-register' AND register_user = ? AND enabled = 1
LIMIT 1`, domain, user))
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrTrunkNotFound
		}
		return nil, fmt.Errorf("get remote-register trunk %s/%s: %w", domain, user, err)
	}
	return trunk, nil
}

func (r *TrunkRepository) CountRemoteRegisters(ctx context.Context, domain string) (int64, error) {
	domain = normalizeFlowDomain(domain)
	var count int64
	if err := r.db.QueryRowContext(ctx, `
SELECT COUNT(*) FROM trunks
WHERE domain = ? AND mode = 'remote-register' AND enabled = 1`, domain).Scan(&count); err != nil {
		return 0, fmt.Errorf("count remote-register trunks %s: %w", domain, err)
	}
	return count, nil
}

func (r *TrunkRepository) CreateTrunk(ctx context.Context, trunk Trunk) error {
	if err := NormalizeTrunk(&trunk); err != nil {
		return err
	}
	if err := r.ensureDirectoryAvailable(ctx, trunk, ""); err != nil {
		return err
	}
	if err := r.ensureGatewayAvailable(ctx, r.db, trunk, ""); err != nil {
		return err
	}
	_, err := r.db.ExecContext(ctx, `
INSERT INTO trunks
(domain, name, mode, profile, gateway_name, proxy, transport,
 username, password, from_domain, from_user, register_user, register_password,
 caller_id_name, caller_id_number, expire_seconds, retry_seconds, codec_prefs, enabled)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		trunk.Domain, trunk.Name, string(trunk.Mode), trunk.Profile, trunk.GatewayName,
		trunk.Proxy, trunk.Transport, trunk.Username, trunk.Password, trunk.FromDomain,
		trunk.FromUser, trunk.RegisterUser, trunk.RegisterPassword, trunk.CallerIDName,
		trunk.CallerIDNumber, trunk.ExpireSeconds, trunk.RetrySeconds, trunk.CodecPrefs,
		boolInt(trunk.Enabled))
	if err != nil {
		if isDuplicateKey(err) {
			return ErrTrunkExists
		}
		return fmt.Errorf("create trunk %s/%s: %w", trunk.Domain, trunk.Name, err)
	}
	return nil
}

func (r *TrunkRepository) UpdateTrunk(ctx context.Context, trunk Trunk) error {
	if err := NormalizeTrunk(&trunk); err != nil {
		return err
	}
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	var id int64
	var current uint64
	if err := tx.QueryRowContext(ctx, `
SELECT id, version FROM trunks WHERE domain = ? AND name = ? FOR UPDATE`,
		trunk.Domain, trunk.Name).Scan(&id, &current); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrTrunkNotFound
		}
		return err
	}
	if trunk.Version > 0 && trunk.Version != current {
		return ErrVersionConflict
	}
	if err := r.ensureDirectoryAvailableTx(ctx, tx, trunk, trunk.Name); err != nil {
		return err
	}
	if err := r.ensureGatewayAvailable(ctx, tx, trunk, trunk.Name); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `
UPDATE trunks
SET mode = ?, profile = ?, gateway_name = ?, proxy = ?, transport = ?,
    username = ?, password = ?, from_domain = ?, from_user = ?,
    register_user = ?, register_password = ?, caller_id_name = ?, caller_id_number = ?,
    expire_seconds = ?, retry_seconds = ?, codec_prefs = ?, enabled = ?,
    version = version + 1
WHERE id = ?`,
		string(trunk.Mode), trunk.Profile, trunk.GatewayName, trunk.Proxy, trunk.Transport,
		trunk.Username, trunk.Password, trunk.FromDomain, trunk.FromUser,
		trunk.RegisterUser, trunk.RegisterPassword, trunk.CallerIDName, trunk.CallerIDNumber,
		trunk.ExpireSeconds, trunk.RetrySeconds, trunk.CodecPrefs, boolInt(trunk.Enabled),
		id); err != nil {
		return fmt.Errorf("update trunk %s/%s: %w", trunk.Domain, trunk.Name, err)
	}
	return tx.Commit()
}

func (r *TrunkRepository) DeleteTrunk(ctx context.Context, domain, name string) error {
	domain = normalizeFlowDomain(domain)
	name = strings.TrimSpace(name)
	var references int
	if err := r.db.QueryRowContext(ctx, `
SELECT COUNT(*) FROM outbound_routes WHERE domain = ? AND trunk_name = ?`,
		domain, name).Scan(&references); err != nil {
		return fmt.Errorf("check trunk references %s/%s: %w", domain, name, err)
	}
	if references > 0 {
		return ErrTrunkInUse
	}
	result, err := r.db.ExecContext(ctx, `DELETE FROM trunks WHERE domain = ? AND name = ?`, domain, name)
	if err != nil {
		return fmt.Errorf("delete trunk %s/%s: %w", domain, name, err)
	}
	rows, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if rows == 0 {
		return ErrTrunkNotFound
	}
	return nil
}

func (r *TrunkRepository) ensureGatewayAvailable(ctx context.Context, q trunkQueryer, trunk Trunk, selfName string) error {
	if trunk.Mode != TrunkModePeer && trunk.Mode != TrunkModeRegister {
		return nil
	}
	var exists int
	err := q.QueryRowContext(ctx, `
SELECT 1 FROM trunks
WHERE profile = ? AND gateway_name = ? AND name <> ?
LIMIT 1`, trunk.Profile, trunk.GatewayName, selfName).Scan(&exists)
	if err == nil {
		return ErrTrunkExists
	}
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	return fmt.Errorf("check gateway name conflict %s: %w", trunk.GatewayName, err)
}

func (r *TrunkRepository) ensureDirectoryAvailable(ctx context.Context, trunk Trunk, selfName string) error {
	return r.ensureDirectoryAvailableTx(ctx, r.db, trunk, selfName)
}

type trunkQueryer interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

func (r *TrunkRepository) ensureDirectoryAvailableTx(ctx context.Context, q trunkQueryer, trunk Trunk, selfName string) error {
	if trunk.Mode != TrunkModeRemoteRegister {
		return nil
	}
	var exists int
	err := q.QueryRowContext(ctx, `
SELECT 1 FROM devices WHERE domain = ? AND extension = ? LIMIT 1`,
		trunk.Domain, trunk.RegisterUser).Scan(&exists)
	if err == nil {
		return ErrDirectoryUserExists
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("check device conflict %s/%s: %w", trunk.Domain, trunk.RegisterUser, err)
	}
	err = q.QueryRowContext(ctx, `
SELECT 1 FROM trunks
WHERE domain = ? AND mode = 'remote-register' AND register_user = ? AND name <> ?
LIMIT 1`, trunk.Domain, trunk.RegisterUser, selfName).Scan(&exists)
	if err == nil {
		return ErrDirectoryUserExists
	}
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	return fmt.Errorf("check trunk user conflict %s/%s: %w", trunk.Domain, trunk.RegisterUser, err)
}

func scanTrunk(row rowScanner) (*Trunk, error) {
	var (
		trunk   Trunk
		mode    string
		enabled int
	)
	if err := row.Scan(
		&trunk.Domain, &trunk.Name, &mode, &trunk.Profile, &trunk.GatewayName,
		&trunk.Proxy, &trunk.Transport, &trunk.Username, &trunk.Password,
		&trunk.FromDomain, &trunk.FromUser, &trunk.RegisterUser, &trunk.RegisterPassword,
		&trunk.CallerIDName, &trunk.CallerIDNumber, &trunk.ExpireSeconds, &trunk.RetrySeconds,
		&trunk.CodecPrefs, &enabled, &trunk.Version, &trunk.CreatedAt, &trunk.UpdatedAt,
	); err != nil {
		return nil, err
	}
	trunk.Mode = TrunkMode(mode)
	trunk.Enabled = enabled != 0
	return &trunk, nil
}

// ListGateways returns enabled peer/register trunks for sofia.conf generation.
func (r *TrunkRepository) ListGateways(ctx context.Context) ([]Trunk, error) {
	rows, err := r.db.QueryContext(ctx, trunkSelect+`
WHERE mode IN ('peer', 'register') AND enabled = 1
ORDER BY profile, gateway_name`)
	if err != nil {
		return nil, fmt.Errorf("list trunk gateways: %w", err)
	}
	defer rows.Close()
	result := make([]Trunk, 0)
	for rows.Next() {
		trunk, err := scanTrunk(rows)
		if err != nil {
			return nil, fmt.Errorf("scan trunk gateway: %w", err)
		}
		result = append(result, *trunk)
	}
	return result, rows.Err()
}

func (r *TrunkRepository) ListAllTrunks(ctx context.Context) ([]Trunk, error) {
	rows, err := r.db.QueryContext(ctx, trunkSelect+`
ORDER BY domain, name`)
	if err != nil {
		return nil, fmt.Errorf("list all trunks: %w", err)
	}
	defer rows.Close()
	result := make([]Trunk, 0)
	for rows.Next() {
		trunk, err := scanTrunk(rows)
		if err != nil {
			return nil, fmt.Errorf("scan all trunks: %w", err)
		}
		result = append(result, *trunk)
	}
	return result, rows.Err()
}
