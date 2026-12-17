package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"
)

// InitialUserID is the user every instance starts with; migration 0009 gave
// it everything that existed before there were users.
const InitialUserID = 1

// User owns tokens and, through them, items, collections and uploads.
type User struct {
	ID         int64
	Name       string
	QuotaBytes *int64 // nil = unlimited
	CreatedAt  int64
	DisabledAt *int64
}

// UserInfo is a user with what belongs to it, for listings.
type UserInfo struct {
	User
	Tokens    int // active
	Items     int // live
	UsedBytes int64
}

const userCols = `id, name, quota_bytes, created_at, disabled_at`

func scanUser(sc interface{ Scan(...any) error }, extra ...any) (*User, error) {
	var u User
	var quota, disabled sql.NullInt64
	if err := sc.Scan(append([]any{&u.ID, &u.Name, &quota, &u.CreatedAt, &disabled}, extra...)...); err != nil {
		return nil, err
	}
	if quota.Valid {
		u.QuotaBytes = &quota.Int64
	}
	if disabled.Valid {
		u.DisabledAt = &disabled.Int64
	}
	return &u, nil
}

func validUserName(name string) error {
	if name == "" || name != strings.TrimSpace(name) || utf8.RuneCountInString(name) > 64 ||
		strings.ContainsFunc(name, func(r rune) bool { return !unicode.IsPrint(r) }) {
		return errors.New("user name must be 1–64 printable characters without spaces around it")
	}
	return nil
}

// CreateUser adds a user. quota nil means unlimited.
func (s *Store) CreateUser(ctx context.Context, name string, quota *int64) (*User, error) {
	if err := validUserName(name); err != nil {
		return nil, err
	}
	now := s.Now().Unix()
	res, err := s.db.ExecContext(ctx, `INSERT INTO users (name, quota_bytes, created_at) VALUES (?,?,?)`, name, nullInt64(quota), now)
	if err != nil {
		if strings.Contains(err.Error(), "UNIQUE") {
			return nil, fmt.Errorf("a user named %q already exists", name)
		}
		return nil, err
	}
	id, err := res.LastInsertId()
	return &User{ID: id, Name: name, QuotaBytes: quota, CreatedAt: now}, err
}

// UserByName returns a user, disabled or not.
func (s *Store) UserByName(ctx context.Context, name string) (*User, error) {
	u, err := scanUser(s.db.QueryRowContext(ctx, `SELECT `+userCols+` FROM users WHERE name = ?`, name))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("no user named %q: %w", name, ErrNotFound)
	}
	return u, err
}

// ListUsers returns all users, oldest first.
func (s *Store) ListUsers(ctx context.Context) ([]*UserInfo, error) {
	now := s.Now().Unix()
	rows, err := s.db.QueryContext(ctx, `SELECT `+userCols+`,
		(SELECT COUNT(*) FROM tokens t WHERE t.user_id = users.id AND t.revoked_at IS NULL),
		(SELECT COUNT(*) FROM items i JOIN tokens t ON t.id = i.token_id WHERE t.user_id = users.id
			AND i.deleted_at IS NULL AND (i.expires_at IS NULL OR i.expires_at > ?)),
		(SELECT COALESCE(SUM(i.size), 0) FROM items i JOIN tokens t ON t.id = i.token_id WHERE t.user_id = users.id
			AND i.deleted_at IS NULL AND (i.expires_at IS NULL OR i.expires_at > ?))
		FROM users ORDER BY id`, now, now)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*UserInfo
	for rows.Next() {
		var in UserInfo
		u, err := scanUser(rows, &in.Tokens, &in.Items, &in.UsedBytes)
		if err != nil {
			return nil, err
		}
		in.User = *u
		out = append(out, &in)
	}
	return out, rows.Err()
}

// SetUserQuota changes a user's quota; nil means unlimited.
func (s *Store) SetUserQuota(ctx context.Context, name string, quota *int64) error {
	return s.updateUser(ctx, fmt.Sprintf("no user named %q", name),
		`UPDATE users SET quota_bytes = ? WHERE name = ?`, nullInt64(quota), name)
}

// DisableUser makes all of a user's tokens stop working at once. Nothing is
// deleted, and links to the user's items keep working.
func (s *Store) DisableUser(ctx context.Context, name string) error {
	return s.updateUser(ctx, fmt.Sprintf("no active user named %q", name),
		`UPDATE users SET disabled_at = ? WHERE name = ? AND disabled_at IS NULL`, s.Now().Unix(), name)
}

// EnableUser undoes DisableUser.
func (s *Store) EnableUser(ctx context.Context, name string) error {
	return s.updateUser(ctx, fmt.Sprintf("no disabled user named %q", name),
		`UPDATE users SET disabled_at = NULL WHERE name = ? AND disabled_at IS NOT NULL`, name)
}

func (s *Store) updateUser(ctx context.Context, none, query string, args ...any) error {
	res, err := s.db.ExecContext(ctx, query, args...)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return errors.New(none)
	}
	return nil
}

// Access says whose rows a listing covers. The zero value covers nothing.
type Access struct {
	// All lifts every limit (an admin asking for everybody's items).
	All bool
	// UserID limits the listing to one user's rows.
	UserID int64
	// Private includes the user's private and burn-after-read items (a
	// read_private token); without it only those uploaded by TokenID.
	Private bool
	TokenID int64
}

// clause returns an SQL condition (with its arguments) limiting the rows of
// collections; col is the column prefix.
func (a Access) clause(col string) (string, []any) {
	return a.where(col, col+"visibility != 'private'")
}

// itemClause is clause for items: burn-after-read items are limited like
// private ones, since knowing one's ID is enough to consume it.
func (a Access) itemClause(col string) (string, []any) {
	return a.where(col, "("+col+"visibility != 'private' AND "+col+"burn_after_read = 0)")
}

func (a Access) where(col, open string) (string, []any) {
	if a.All {
		return "", nil
	}
	q := " AND " + col + "token_id IN (SELECT id FROM tokens WHERE user_id = ?)"
	if a.Private {
		return q, []any{a.UserID}
	}
	return q + " AND (" + open + " OR " + col + "token_id = ?)", []any{a.UserID, a.TokenID}
}
