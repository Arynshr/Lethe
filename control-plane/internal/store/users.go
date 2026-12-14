package store

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// User is the non-sensitive user projection (no hash; SEC-DB-07).
type User struct {
	ID        uuid.UUID
	Email     string
	Role      string
	Enabled   bool
	CreatedAt time.Time
}

// LoginUser adds the hash; only UserForLogin returns it.
type LoginUser struct {
	User
	PasswordHash *string
}

// NormalizeEmail lowercases and trims (SEC-AUTH-12).
func NormalizeEmail(e string) string { return strings.ToLower(strings.TrimSpace(e)) }

// UserForLogin is the dedicated auth query that may read password_hash.
func UserForLogin(ctx context.Context, q Q, email string) (LoginUser, error) {
	var u LoginUser
	err := q.QueryRow(ctx, `SELECT id, email, role, enabled, created_at, password_hash FROM users WHERE lower(email)=$1`,
		NormalizeEmail(email)).Scan(&u.ID, &u.Email, &u.Role, &u.Enabled, &u.CreatedAt, &u.PasswordHash)
	return u, mapNoRows(err)
}

// UserByID loads an enabled-or-not user; callers must check Enabled.
func UserByID(ctx context.Context, q Q, id uuid.UUID) (User, error) {
	var u User
	err := q.QueryRow(ctx, `SELECT id, email, role, enabled, created_at FROM users WHERE id=$1`, id).
		Scan(&u.ID, &u.Email, &u.Role, &u.Enabled, &u.CreatedAt)
	return u, mapNoRows(err)
}

// InsertUser creates a user; hash nil is allowed only for the system user.
func InsertUser(ctx context.Context, q Q, id uuid.UUID, email string, hash *string, role string) error {
	_, err := q.Exec(ctx, `INSERT INTO users (id, email, password_hash, role) VALUES ($1,$2,$3,$4)`,
		id, NormalizeEmail(email), hash, role)
	if IsUnique(err) {
		return ErrConflict
	}
	return err
}

// UpdatePasswordHash stores a rehash after a parameter upgrade (SEC-AUTH-01).
func UpdatePasswordHash(ctx context.Context, q Q, id uuid.UUID, hash string) error {
	_, err := q.Exec(ctx, `UPDATE users SET password_hash=$2 WHERE id=$1 AND password_hash IS NOT NULL`, id, hash)
	return err
}

// AnyAdminExists backs the bootstrap-admin refusal (SEC-SEC-08).
func AnyAdminExists(ctx context.Context, q Q) (bool, error) {
	var n int
	err := q.QueryRow(ctx, `SELECT count(*) FROM users WHERE role='admin' AND password_hash IS NOT NULL`).Scan(&n)
	return n > 0, err
}

// EnsureSystemUser creates the non-authenticating system user once (SEC-AUTH-10).
func EnsureSystemUser(ctx context.Context, q Q) error {
	_, err := q.Exec(ctx, `INSERT INTO users (id, email, password_hash, role, enabled)
		VALUES ($1,'system@lethe.invalid',NULL,'operator',true) ON CONFLICT DO NOTHING`, uuid.NameSpaceOID)
	return err
}

// ListUsers returns the non-sensitive user projection, newest first (admin screen). The column list is explicit:
// password_hash is never selected here (SEC-DB-07).
func ListUsers(ctx context.Context, q Q, after *Cursor, limit int) ([]User, error) {
	rows, err := q.Query(ctx, `SELECT id, email, role, enabled, created_at FROM users
		WHERE ($1::timestamptz IS NULL OR (created_at, id) < ($1::timestamptz, $2::uuid))
		ORDER BY created_at DESC, id DESC LIMIT $3`, after.T(), after.ID(), limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []User
	for rows.Next() {
		var u User
		if err := rows.Scan(&u.ID, &u.Email, &u.Role, &u.Enabled, &u.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

func mapNoRows(err error) error {
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	return err
}
