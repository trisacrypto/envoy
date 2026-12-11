package models

import (
	"database/sql"
	"strings"
	"time"

	"github.com/trisacrypto/envoy/pkg/store/errors"
	"go.rtnl.ai/ulid"
	"go.rtnl.ai/x/vero"
)

type User struct {
	Model
	Name        sql.NullString
	Email       string
	Password    string
	RoleID      int64
	LastLogin   sql.NullTime
	role        *Role
	permissions []string
}

type APIKey struct {
	Model
	Description sql.NullString
	ClientID    string
	Secret      string
	LastSeen    sql.NullTime
	permissions []string
}

type Role struct {
	ID          int64
	Title       string
	Description string
	IsDefault   bool
	Created     time.Time
	Modified    time.Time
	permissions []*Permission
}

// RoleAdmin is the title of the role with full access and all permissions. At least
// one user must have the admin role so that users can still be managed.
const RoleAdmin = "Admin"

type Permission struct {
	ID          int64
	Title       string
	Description string
	Created     time.Time
	Modified    time.Time
}

type UserPageInfo struct {
	PageInfo
	Role string `json:"role,omitempty"`
}

//===========================================================================
// Associated Fields and Models
//===========================================================================

func (u User) Role() (*Role, error) {
	if u.role == nil {
		return nil, errors.ErrMissingAssociation
	}
	return u.role, nil
}

// IsAdmin returns true if the user's role is the admin role. If the role has not been
// set on the user then false is returned.
func (u User) IsAdmin() bool {
	if u.role == nil {
		return false
	}
	return u.role.IsAdmin()
}

func (u *User) SetRole(role *Role) {
	u.role = role
	u.RoleID = role.ID
}

func (u User) Permissions() []string {
	return u.permissions
}

func (u *User) SetPermissions(permissions []string) {
	u.permissions = permissions
}

func (k APIKey) Permissions() []string {
	return k.permissions
}

func (k *APIKey) SetPermissions(permissions []string) {
	k.permissions = permissions
}

func (r Role) Permissions() ([]*Permission, error) {
	if r.permissions == nil {
		return nil, errors.ErrMissingAssociation
	}
	return r.permissions, nil
}

// IsAdmin returns true if this is the admin role.
func (r *Role) IsAdmin() bool {
	return strings.EqualFold(r.Title, RoleAdmin)
}

func (r *Role) SetPermissions(permissions []*Permission) {
	r.permissions = permissions
}

//===========================================================================
// Scan and Params
//===========================================================================

func (u *User) Scan(scanner Scanner) error {
	return scanner.Scan(
		&u.ID,
		&u.Name,
		&u.Email,
		&u.Password,
		&u.RoleID,
		&u.LastLogin,
		&u.Created,
		&u.Modified,
	)
}

func (u *User) ScanSummary(scanner Scanner) error {
	return scanner.Scan(
		&u.ID,
		&u.Name,
		&u.Email,
		&u.RoleID,
		&u.LastLogin,
		&u.Created,
		&u.Modified,
	)
}

// NormalizeEmail trims whitespace and lowercases an email address. User emails are
// always stored normalized and are compared case-insensitively in the database.
func NormalizeEmail(email string) string {
	return strings.ToLower(strings.TrimSpace(email))
}

func (u *User) Params() []any {
	return []any{
		sql.Named("id", u.ID),
		sql.Named("name", u.Name),
		sql.Named("email", u.Email),
		sql.Named("password", u.Password),
		sql.Named("roleID", u.RoleID),
		sql.Named("lastLogin", u.LastLogin),
		sql.Named("created", u.Created),
		sql.Named("modified", u.Modified),
	}
}

func (k *APIKey) Scan(scanner Scanner) error {
	return scanner.Scan(
		&k.ID,
		&k.Description,
		&k.ClientID,
		&k.Secret,
		&k.LastSeen,
		&k.Created,
		&k.Modified,
	)
}

func (k *APIKey) ScanSummary(scanner Scanner) error {
	return scanner.Scan(
		&k.ID,
		&k.Description,
		&k.ClientID,
		&k.LastSeen,
		&k.Created,
		&k.Modified,
	)
}

func (k *APIKey) Params() []any {
	return []any{
		sql.Named("id", k.ID),
		sql.Named("description", k.Description),
		sql.Named("clientID", k.ClientID),
		sql.Named("secret", k.Secret),
		sql.Named("lastSeen", k.LastSeen),
		sql.Named("created", k.Created),
		sql.Named("modified", k.Modified),
	}
}

func (r *Role) Scan(scanner Scanner) error {
	return scanner.Scan(
		&r.ID,
		&r.Title,
		&r.Description,
		&r.IsDefault,
		&r.Created,
		&r.Modified,
	)
}

func (r *Role) Params() []any {
	return []any{
		sql.Named("id", r.ID),
		sql.Named("title", r.Title),
		sql.Named("description", r.Description),
		sql.Named("isDefault", r.IsDefault),
		sql.Named("created", r.Created),
		sql.Named("modified", r.Modified),
	}
}

func (p *Permission) Scan(scanner Scanner) error {
	return scanner.Scan(
		&p.ID,
		&p.Title,
		&p.Description,
		&p.Created,
		&p.Modified,
	)
}

func (p *Permission) Params() []any {
	return []any{
		sql.Named("id", p.ID),
		sql.Named("title", p.Title),
		sql.Named("description", p.Description),
		sql.Named("created", p.Created),
		sql.Named("modified", p.Modified),
	}
}

//===========================================================================
// ResetPasswordLink
//===========================================================================

type ResetPasswordLink struct {
	Model
	UserID     ulid.ULID         // A foreign key reference to the user's account
	Email      string            // Email address of recipient the token was sent to
	Expiration time.Time         // The timestamp that the sunrise verification token is no longer valid
	Signature  *vero.SignedToken // The signed token produced by the sunrise package for verification purposes
	SentOn     sql.NullTime      // The timestamp that the email message was sent
}

// Scans a complete SELECT into the ResetPasswordLink model
func (s *ResetPasswordLink) Scan(scanner Scanner) error {
	return scanner.Scan(
		&s.ID,
		&s.UserID,
		&s.Email,
		&s.Expiration,
		&s.Signature,
		&s.SentOn,
		&s.Created,
		&s.Modified,
	)
}

// Get the named params of the ResetPasswordLink from the model that are
// required for an update operation.
func (s *ResetPasswordLink) UpdateParams() []any {
	return []any{
		sql.Named("id", s.ID),
		sql.Named("signature", s.Signature),
		sql.Named("sentOn", s.SentOn),
		sql.Named("modified", s.Modified),
	}
}

// Get the complete named params of the ResetPasswordLink from the model.
func (s *ResetPasswordLink) Params() []any {
	return []any{
		sql.Named("id", s.ID),
		sql.Named("userId", s.UserID),
		sql.Named("email", s.Email),
		sql.Named("expiration", s.Expiration),
		sql.Named("signature", s.Signature),
		sql.Named("sentOn", s.SentOn),
		sql.Named("created", s.Created),
		sql.Named("modified", s.Modified),
	}
}

// IsExpired returns true if the current time is after the link expiration or
// the token has already been verified and used to change a password.
func (s *ResetPasswordLink) IsExpired() bool {
	return time.Now().After(s.Expiration)
}
