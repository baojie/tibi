package store

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/baojie/tibi/internal/id"
)

// Scopes.
const (
	ScopeUpload      = "upload"
	ScopeReadPrivate = "read_private"
	ScopeDelete      = "delete"
	ScopeAdmin       = "admin"
)

// AllScopes lists valid scopes.
var AllScopes = []string{ScopeUpload, ScopeReadPrivate, ScopeDelete, ScopeAdmin}

// TokenPrefix starts every token.
const TokenPrefix = "tibi_"

// Token is an API token row (never contains the secret).
type Token struct {
	ID         int64
	Name       string
	UserID     int64 // 0: no user (cannot authenticate)
	UserName   string
	Scopes     []string
	QuotaBytes *int64 // this token's own limit, on top of UserQuota
	CreatedAt  int64
	LastUsedAt *int64
	RevokedAt  *int64

	UserQuota    *int64 // the user's quota over all its tokens
	UserDisabled bool
}

// Has reports whether the token carries scope (admin implies all).
func (t *Token) Has(scope string) bool {
	return slices.Contains(t.Scopes, scope) || slices.Contains(t.Scopes, ScopeAdmin)
}

// HashToken returns the stored hash of a secret token.
func HashToken(secret string) string {
	h := sha256.Sum256([]byte(secret))
	return hex.EncodeToString(h[:])
}

// ErrTokenInactive is returned for writes by a token that was revoked, or
// whose user was disabled, since the request was let in.
var ErrTokenInactive = errors.New("token was revoked or its user disabled")

// tokenUser returns the user of an active token within a transaction, so
// that nothing is stored for a token disabled a moment earlier.
func tokenUser(ctx context.Context, tx *sql.Tx, tokenID int64) (int64, string, error) {
	t, _, err := scanToken(tx.QueryRowContext(ctx, tokenQuery+` WHERE t.id = ?`, tokenID))
	if errors.Is(err, sql.ErrNoRows) || (err == nil && !t.active()) {
		return 0, "", ErrTokenInactive
	}
	if err != nil {
		return 0, "", err
	}
	return t.UserID, t.UserName, nil
}

// ParseScopes validates a comma-separated scope list.
func ParseScopes(s string) ([]string, error) {
	var out []string
	for _, p := range strings.Split(s, ",") {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		if !slices.Contains(AllScopes, p) {
			return nil, fmt.Errorf("unknown scope %q (valid: %s)", p, strings.Join(AllScopes, ","))
		}
		if !slices.Contains(out, p) {
			out = append(out, p)
		}
	}
	if len(out) == 0 {
		return nil, errors.New("at least one scope is required")
	}
	return out, nil
}

// CreateToken creates a token for a user and returns its secret (shown once).
func (s *Store) CreateToken(ctx context.Context, userID int64, name string, scopes []string, quota *int64) (string, *Token, error) {
	if name == "" {
		return "", nil, errors.New("token name is required")
	}
	u, err := scanUser(s.db.QueryRowContext(ctx, `SELECT `+userCols+` FROM users WHERE id = ?`, userID))
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil, fmt.Errorf("no user with id %d", userID)
	}
	if err != nil {
		return "", nil, err
	}
	if u.DisabledAt != nil {
		return "", nil, fmt.Errorf("user %q is disabled", u.Name)
	}
	secret := TokenPrefix + id.Random(32)
	now := s.Now().Unix()
	res, err := s.db.ExecContext(ctx,
		`INSERT INTO tokens(user_id, name, hash, scopes, quota_bytes, created_at) VALUES(?,?,?,?,?,?)`,
		u.ID, name, HashToken(secret), strings.Join(scopes, ","), nullInt64(quota), now)
	if err != nil {
		if strings.Contains(err.Error(), "UNIQUE") {
			return "", nil, fmt.Errorf("a token named %q already exists", name)
		}
		return "", nil, err
	}
	tid, _ := res.LastInsertId()
	return secret, &Token{ID: tid, Name: name, UserID: u.ID, UserName: u.Name, UserQuota: u.QuotaBytes, Scopes: scopes, QuotaBytes: quota, CreatedAt: now}, nil
}

// tokenQuery selects tokens (t) with their users (u).
const tokenQuery = `SELECT t.id, t.name, t.hash, t.scopes, t.quota_bytes, t.created_at, t.last_used_at, t.revoked_at,
	u.id, u.name, u.quota_bytes, u.disabled_at FROM tokens t LEFT JOIN users u ON u.id = t.user_id`

func scanToken(sc interface{ Scan(...any) error }) (*Token, string, error) {
	var t Token
	var hash, scopes string
	var quota, last, rev, uid, uquota, disabled sql.NullInt64
	var uname sql.NullString
	if err := sc.Scan(&t.ID, &t.Name, &hash, &scopes, &quota, &t.CreatedAt, &last, &rev,
		&uid, &uname, &uquota, &disabled); err != nil {
		return nil, "", err
	}
	t.Scopes = strings.Split(scopes, ",")
	t.UserID, t.UserName, t.UserDisabled = uid.Int64, uname.String, disabled.Valid
	if uquota.Valid {
		t.UserQuota = &uquota.Int64
	}
	if quota.Valid {
		t.QuotaBytes = &quota.Int64
	}
	if last.Valid {
		t.LastUsedAt = &last.Int64
	}
	if rev.Valid {
		t.RevokedAt = &rev.Int64
	}
	return &t, hash, nil
}

// active reports whether the token may be used: not revoked, and owned by
// a user that is not disabled.
func (t *Token) active() bool { return t.RevokedAt == nil && t.UserID != 0 && !t.UserDisabled }

// ActiveToken returns the token with this ID, or ErrNotFound if it may not
// be used (any more).
func (s *Store) ActiveToken(ctx context.Context, id int64) (*Token, error) {
	t, _, err := scanToken(s.db.QueryRowContext(ctx, tokenQuery+` WHERE t.id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) || (err == nil && !t.active()) {
		return nil, ErrNotFound
	}
	return t, err
}

// Authenticate resolves a secret to an active token (see Token.active).
func (s *Store) Authenticate(ctx context.Context, secret string) (*Token, error) {
	if !strings.HasPrefix(secret, TokenPrefix) {
		return nil, ErrNotFound
	}
	want := HashToken(secret)
	row := s.db.QueryRowContext(ctx, tokenQuery+` WHERE t.hash = ?`, want)
	t, hash, err := scanToken(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if subtle.ConstantTimeCompare([]byte(hash), []byte(want)) != 1 || !t.active() {
		return nil, ErrNotFound
	}
	_, _ = s.db.ExecContext(ctx, `UPDATE tokens SET last_used_at = ? WHERE id = ?`, s.Now().Unix(), t.ID)
	return t, nil
}

// ListTokens returns all tokens, oldest first.
func (s *Store) ListTokens(ctx context.Context) ([]*Token, error) {
	rows, err := s.db.QueryContext(ctx, tokenQuery+` ORDER BY t.id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Token
	for rows.Next() {
		t, _, err := scanToken(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// AssignToken gives a token without a user, and with it everything it
// uploaded, to a user. Such tokens were created by a version without users
// on a database that has them (after a rollback). Tokens that have a user
// keep it.
func (s *Store) AssignToken(ctx context.Context, name string, userID int64) error {
	res, err := s.db.ExecContext(ctx, `UPDATE tokens SET user_id = ? WHERE name = ? AND user_id IS NULL`, userID, name)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("no token named %q without a user", name)
	}
	return nil
}

// TokensWithoutUser returns the names of the tokens AssignToken is for.
func (s *Store) TokensWithoutUser(ctx context.Context) ([]string, error) {
	toks, err := s.ListTokens(ctx)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, t := range toks {
		if t.UserID == 0 {
			out = append(out, t.Name)
		}
	}
	return out, nil
}

// RevokeToken revokes the token with the given name.
func (s *Store) RevokeToken(ctx context.Context, name string) error {
	res, err := s.db.ExecContext(ctx, `UPDATE tokens SET revoked_at = ? WHERE name = ? AND revoked_at IS NULL`, s.Now().Unix(), name)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("no active token named %q", name)
	}
	return nil
}
