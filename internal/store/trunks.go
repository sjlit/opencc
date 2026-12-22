package store

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/sjlit/opencc/internal/store/model"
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
	TrunkModeRemoteRegister TrunkMode = "remote_register"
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
	TrunkMode        TrunkMode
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
	Revision         uint64
	CreatedAt        time.Time
	UpdatedAt        time.Time
}

type TrunkRepository struct {
	db *gorm.DB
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
	trunk.TrunkMode = TrunkMode(strings.ToLower(strings.TrimSpace(string(trunk.TrunkMode))))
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
	switch trunk.TrunkMode {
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
	var row model.Trunk
	err := r.db.WithContext(ctx).
		Where("domain = ? AND name = ?", domain, name).
		First(&row).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrTrunkNotFound
		}
		return nil, fmt.Errorf("get trunk %s/%s: %w", domain, name, err)
	}
	trunk := trunkFromModel(row)
	return &trunk, nil
}

func (r *TrunkRepository) ListTrunks(ctx context.Context, domain string) ([]Trunk, error) {
	domain = normalizeFlowDomain(domain)
	var rows []model.Trunk
	if err := r.db.WithContext(ctx).
		Where("domain = ?", domain).
		Order("name").
		Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("list trunks %s: %w", domain, err)
	}
	return trunksFromModels(rows), nil
}

type TrunkListFilter struct {
	Domain    string
	Query     string
	TrunkMode string
	Enabled   *bool
	Limit     int
	Offset    int
}

func (r *TrunkRepository) ListTrunksPage(ctx context.Context, filter TrunkListFilter) ([]Trunk, int64, error) {
	domain := normalizeFlowDomain(filter.Domain)
	build := func() *gorm.DB {
		query := r.db.WithContext(ctx).Model(&model.Trunk{}).Where("domain = ?", domain)
		if q := strings.TrimSpace(filter.Query); q != "" {
			pattern := LikePattern(q)
			query = query.Where("("+likeClause("name")+" OR "+likeClause("gateway_name")+" OR "+likeClause("proxy")+" OR "+likeClause("caller_id_number")+")", pattern, pattern, pattern, pattern)
		}
		if mode := strings.TrimSpace(filter.TrunkMode); mode != "" {
			query = query.Where("trunk_mode = ?", mode)
		}
		if filter.Enabled != nil {
			query = query.Where("enabled = ?", *filter.Enabled)
		}
		return query
	}
	var total int64
	if err := build().Count(&total).Error; err != nil {
		return nil, 0, fmt.Errorf("count trunks %s: %w", domain, err)
	}
	limit, offset := NormalizePage(filter.Limit, filter.Offset)
	var rows []model.Trunk
	if err := build().Order("name ASC").Limit(limit).Offset(offset).Find(&rows).Error; err != nil {
		return nil, 0, fmt.Errorf("list trunks %s: %w", domain, err)
	}
	return trunksFromModels(rows), total, nil
}

func (r *TrunkRepository) ListRemoteRegisters(ctx context.Context, domain string) ([]Trunk, error) {
	domain = normalizeFlowDomain(domain)
	var rows []model.Trunk
	if err := r.db.WithContext(ctx).
		Where("domain = ? AND trunk_mode = ? AND enabled = ?", domain, string(TrunkModeRemoteRegister), true).
		Order("register_user").
		Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("list remote-register trunks %s: %w", domain, err)
	}
	return trunksFromModels(rows), nil
}

func (r *TrunkRepository) GetRemoteRegister(ctx context.Context, domain, user string) (*Trunk, error) {
	domain = normalizeFlowDomain(domain)
	user = strings.TrimSpace(user)
	if user == "" {
		return nil, ErrTrunkNotFound
	}
	var row model.Trunk
	err := r.db.WithContext(ctx).
		Where("domain = ? AND trunk_mode = ? AND register_user = ? AND enabled = ?",
			domain, string(TrunkModeRemoteRegister), user, true).
		First(&row).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrTrunkNotFound
		}
		return nil, fmt.Errorf("get remote-register trunk %s/%s: %w", domain, user, err)
	}
	trunk := trunkFromModel(row)
	return &trunk, nil
}

func (r *TrunkRepository) CountRemoteRegisters(ctx context.Context, domain string) (int64, error) {
	domain = normalizeFlowDomain(domain)
	var count int64
	if err := r.db.WithContext(ctx).Model(&model.Trunk{}).
		Where("domain = ? AND trunk_mode = ? AND enabled = ?", domain, string(TrunkModeRemoteRegister), true).
		Count(&count).Error; err != nil {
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
	if err := r.ensureGatewayAvailable(ctx, r.db.WithContext(ctx), trunk, ""); err != nil {
		return err
	}
	row := newTrunkModel(trunk)
	if err := r.db.WithContext(ctx).Create(&row).Error; err != nil {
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
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var row model.Trunk
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Select("id", "revision").
			Where("domain = ? AND name = ?", trunk.Domain, trunk.Name).
			First(&row).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrTrunkNotFound
			}
			return err
		}
		if trunk.Revision > 0 && trunk.Revision != row.Revision {
			return ErrRevisionConflict
		}
		if err := r.ensureDirectoryAvailableTx(ctx, tx, trunk, trunk.Name); err != nil {
			return err
		}
		if err := r.ensureGatewayAvailable(ctx, tx, trunk, trunk.Name); err != nil {
			return err
		}
		result := tx.Model(&model.Trunk{}).Where("id = ?", row.ID).
			Updates(map[string]any{
				"trunk_mode":        string(trunk.TrunkMode),
				"profile":           trunk.Profile,
				"gateway_name":      trunk.GatewayName,
				"proxy":             trunk.Proxy,
				"transport":         trunk.Transport,
				"username":          trunk.Username,
				"password":          trunk.Password,
				"from_domain":       trunk.FromDomain,
				"from_user":         trunk.FromUser,
				"register_user":     trunk.RegisterUser,
				"register_password": trunk.RegisterPassword,
				"caller_id_name":    trunk.CallerIDName,
				"caller_id_number":  trunk.CallerIDNumber,
				"expire_seconds":    trunk.ExpireSeconds,
				"retry_seconds":     trunk.RetrySeconds,
				"codec_prefs":       trunk.CodecPrefs,
				"enabled":           trunk.Enabled,
				"revision":          gorm.Expr("revision + 1"),
			})
		if result.Error != nil {
			return fmt.Errorf("update trunk %s/%s: %w", trunk.Domain, trunk.Name, result.Error)
		}
		return nil
	})
}

func (r *TrunkRepository) DeleteTrunk(ctx context.Context, domain, name string) error {
	domain = normalizeFlowDomain(domain)
	name = strings.TrimSpace(name)
	var references int64
	if err := r.db.WithContext(ctx).Model(&model.OutboundRoute{}).
		Where("domain = ? AND trunk_name = ?", domain, name).
		Count(&references).Error; err != nil {
		return fmt.Errorf("check trunk references %s/%s: %w", domain, name, err)
	}
	if references > 0 {
		return ErrTrunkInUse
	}
	result := r.db.WithContext(ctx).
		Where("domain = ? AND name = ?", domain, name).
		Delete(&model.Trunk{})
	if result.Error != nil {
		return fmt.Errorf("delete trunk %s/%s: %w", domain, name, result.Error)
	}
	if result.RowsAffected == 0 {
		return ErrTrunkNotFound
	}
	return nil
}

func (r *TrunkRepository) ensureGatewayAvailable(ctx context.Context, db *gorm.DB, trunk Trunk, selfName string) error {
	if trunk.TrunkMode != TrunkModePeer && trunk.TrunkMode != TrunkModeRegister {
		return nil
	}
	var count int64
	if err := db.WithContext(ctx).Model(&model.Trunk{}).
		Where("profile = ? AND gateway_name = ? AND name <> ?", trunk.Profile, trunk.GatewayName, selfName).
		Count(&count).Error; err != nil {
		return fmt.Errorf("check gateway name conflict %s: %w", trunk.GatewayName, err)
	}
	if count > 0 {
		return ErrTrunkExists
	}
	return nil
}

func (r *TrunkRepository) ensureDirectoryAvailable(ctx context.Context, trunk Trunk, selfName string) error {
	return r.ensureDirectoryAvailableTx(ctx, r.db.WithContext(ctx), trunk, selfName)
}

func (r *TrunkRepository) ensureDirectoryAvailableTx(ctx context.Context, db *gorm.DB, trunk Trunk, selfName string) error {
	if trunk.TrunkMode != TrunkModeRemoteRegister {
		return nil
	}
	var count int64
	if err := db.WithContext(ctx).Model(&model.Device{}).
		Where("domain = ? AND number = ?", trunk.Domain, trunk.RegisterUser).
		Count(&count).Error; err != nil {
		return fmt.Errorf("check device conflict %s/%s: %w", trunk.Domain, trunk.RegisterUser, err)
	}
	if count > 0 {
		return ErrDirectoryUserExists
	}
	if err := db.WithContext(ctx).Model(&model.Trunk{}).
		Where("domain = ? AND trunk_mode = ? AND register_user = ? AND name <> ?",
			trunk.Domain, string(TrunkModeRemoteRegister), trunk.RegisterUser, selfName).
		Count(&count).Error; err != nil {
		return fmt.Errorf("check trunk user conflict %s/%s: %w", trunk.Domain, trunk.RegisterUser, err)
	}
	if count > 0 {
		return ErrDirectoryUserExists
	}
	return nil
}

// ListGateways returns enabled peer/register trunks for sofia.conf generation.
func (r *TrunkRepository) ListGateways(ctx context.Context) ([]Trunk, error) {
	var rows []model.Trunk
	if err := r.db.WithContext(ctx).
		Where("trunk_mode IN ? AND enabled = ?", []string{string(TrunkModePeer), string(TrunkModeRegister)}, true).
		Order("profile, gateway_name").
		Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("list trunk gateways: %w", err)
	}
	return trunksFromModels(rows), nil
}

func (r *TrunkRepository) ListAllTrunks(ctx context.Context) ([]Trunk, error) {
	var rows []model.Trunk
	if err := r.db.WithContext(ctx).Order("domain, name").Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("list all trunks: %w", err)
	}
	return trunksFromModels(rows), nil
}

func trunkFromModel(row model.Trunk) Trunk {
	return Trunk{
		Domain:           row.Domain,
		Name:             row.Name,
		TrunkMode:        TrunkMode(row.TrunkMode),
		Profile:          row.Profile,
		GatewayName:      row.GatewayName,
		Proxy:            row.Proxy,
		Transport:        row.Transport,
		Username:         row.Username,
		Password:         row.Password,
		FromDomain:       row.FromDomain,
		FromUser:         row.FromUser,
		RegisterUser:     row.RegisterUser,
		RegisterPassword: row.RegisterPassword,
		CallerIDName:     row.CallerIDName,
		CallerIDNumber:   row.CallerIDNumber,
		ExpireSeconds:    row.ExpireSeconds,
		RetrySeconds:     row.RetrySeconds,
		CodecPrefs:       row.CodecPrefs,
		Enabled:          row.Enabled,
		Revision:         row.Revision,
		CreatedAt:        row.CreatedAt,
		UpdatedAt:        row.UpdatedAt,
	}
}

func trunksFromModels(rows []model.Trunk) []Trunk {
	result := make([]Trunk, 0, len(rows))
	for _, row := range rows {
		result = append(result, trunkFromModel(row))
	}
	return result
}

func newTrunkModel(trunk Trunk) model.Trunk {
	return model.Trunk{
		Domain:           trunk.Domain,
		Name:             trunk.Name,
		TrunkMode:        string(trunk.TrunkMode),
		Profile:          trunk.Profile,
		GatewayName:      trunk.GatewayName,
		Proxy:            trunk.Proxy,
		Transport:        trunk.Transport,
		Username:         trunk.Username,
		Password:         trunk.Password,
		FromDomain:       trunk.FromDomain,
		FromUser:         trunk.FromUser,
		RegisterUser:     trunk.RegisterUser,
		RegisterPassword: trunk.RegisterPassword,
		CallerIDName:     trunk.CallerIDName,
		CallerIDNumber:   trunk.CallerIDNumber,
		ExpireSeconds:    trunk.ExpireSeconds,
		RetrySeconds:     trunk.RetrySeconds,
		CodecPrefs:       trunk.CodecPrefs,
		Enabled:          trunk.Enabled,
		Revision:         1,
	}
}
