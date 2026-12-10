package store

import (
	"context"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	pbkdf2Iterations = 210_000
	pbkdf2KeyLen     = 32
	sessionTTL       = 30 * 24 * time.Hour
)

var (
	ErrAlreadyInitialized = errors.New("user already initialized")
	ErrInvalidCredentials = errors.New("invalid username or password")
	ErrUnauthorized       = errors.New("unauthorized")
)

// AuthUser represents the single local account.
type AuthUser struct {
	ID        string `json:"id"`
	Username  string `json:"username"`
	CreatedAt string `json:"created_at"`
}

// HasAnyUser reports whether the single local user account has been initialized.
func (s *Store) HasAnyUser(ctx context.Context) (bool, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var count int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM users`).Scan(&count); err != nil {
		return false, err
	}
	return count > 0, nil
}

// SetupSingleUser creates the single local user account (fails if a user already exists).
func (s *Store) SetupSingleUser(ctx context.Context, username, password string) (AuthUser, string, error) {
	username = strings.TrimSpace(username)
	uLen := utf8.RuneCountInString(username)
	if uLen < 2 || uLen > 64 {
		return AuthUser{}, "", fmt.Errorf("%w: 用户名长度需在 2-64 位之间", ErrInvalidOperation)
	}
	if utf8.RuneCountInString(password) < 6 {
		return AuthUser{}, "", fmt.Errorf("%w: 密码长度至少为 6 位", ErrInvalidOperation)
	}

	hash, err := hashPassword(password)
	if err != nil {
		return AuthUser{}, "", err
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	var count int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM users`).Scan(&count); err != nil {
		return AuthUser{}, "", err
	}
	if count > 0 {
		return AuthUser{}, "", ErrAlreadyInitialized
	}

	now := nowISO()
	u := AuthUser{
		ID:        newID(),
		Username:  username,
		CreatedAt: now,
	}
	if _, err := s.db.ExecContext(ctx, `
		INSERT INTO users(id, username, password_hash, created_at, updated_at)
		VALUES(?, ?, ?, ?, ?)
	`, u.ID, u.Username, hash, now, now); err != nil {
		return AuthUser{}, "", err
	}

	token, err := s.createSessionLocked(ctx, u.ID)
	if err != nil {
		return AuthUser{}, "", err
	}
	return u, token, nil
}

// Login verifies username and password and issues a fresh session token.
// Expensive PBKDF2 verification runs outside the store mutex so concurrent reads/writes are never stalled.
func (s *Store) Login(ctx context.Context, username, password string) (AuthUser, string, error) {
	username = strings.TrimSpace(username)
	if username == "" || password == "" {
		return AuthUser{}, "", ErrInvalidCredentials
	}

	var u AuthUser
	var storedHash string
	s.mu.RLock()
	err := s.db.QueryRowContext(ctx, `
		SELECT id, username, password_hash, created_at FROM users WHERE lower(username) = lower(?)
	`, username).Scan(&u.ID, &u.Username, &storedHash, &u.CreatedAt)
	s.mu.RUnlock()
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return AuthUser{}, "", ErrInvalidCredentials
		}
		return AuthUser{}, "", err
	}

	if !verifyPassword(password, storedHash) {
		return AuthUser{}, "", ErrInvalidCredentials
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	// Clean expired sessions opportunistically
	_, _ = s.db.ExecContext(ctx, `DELETE FROM user_sessions WHERE expires_at < ?`, s.nowISO())

	token, err := s.createSessionLocked(ctx, u.ID)
	if err != nil {
		return AuthUser{}, "", err
	}
	return u, token, nil
}

// ValidateSession checks a raw session token and returns the associated user.
func (s *Store) ValidateSession(ctx context.Context, rawToken string) (AuthUser, error) {
	rawToken = strings.TrimSpace(rawToken)
	if rawToken == "" {
		return AuthUser{}, ErrUnauthorized
	}
	tokenHash := sha256Hex(rawToken)

	s.mu.RLock()
	defer s.mu.RUnlock()

	var u AuthUser
	var expiresAt string
	err := s.db.QueryRowContext(ctx, `
		SELECT u.id, u.username, u.created_at, s.expires_at
		FROM user_sessions s
		JOIN users u ON u.id = s.user_id
		WHERE s.token_hash = ?
	`, tokenHash).Scan(&u.ID, &u.Username, &u.CreatedAt, &expiresAt)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return AuthUser{}, ErrUnauthorized
		}
		return AuthUser{}, err
	}
	exp, err := time.Parse(time.RFC3339, expiresAt)
	if err != nil || s.now().UTC().After(exp) {
		return AuthUser{}, ErrUnauthorized
	}
	return u, nil
}

// RevokeSession deletes a session token on logout.
func (s *Store) RevokeSession(ctx context.Context, rawToken string) error {
	rawToken = strings.TrimSpace(rawToken)
	if rawToken == "" {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.ExecContext(ctx, `DELETE FROM user_sessions WHERE token_hash = ?`, sha256Hex(rawToken))
	return err
}

// ChangePassword updates the user's password after verifying the current password,
// revoking other sessions and issuing a fresh session token.
func (s *Store) ChangePassword(ctx context.Context, userID, currentPassword, newPassword string) (string, error) {
	if utf8.RuneCountInString(newPassword) < 6 {
		return "", fmt.Errorf("%w: 新密码长度至少为 6 位", ErrInvalidOperation)
	}

	var storedHash string
	s.mu.RLock()
	err := s.db.QueryRowContext(ctx, `SELECT password_hash FROM users WHERE id = ?`, userID).Scan(&storedHash)
	s.mu.RUnlock()
	if err != nil {
		return "", ErrUnauthorized
	}
	if !verifyPassword(currentPassword, storedHash) {
		return "", ErrInvalidCredentials
	}

	newHash, err := hashPassword(newPassword)
	if err != nil {
		return "", err
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	now := s.nowISO()
	if _, err := s.db.ExecContext(ctx, `UPDATE users SET password_hash = ?, updated_at = ? WHERE id = ?`, newHash, now, userID); err != nil {
		return "", err
	}
	_, _ = s.db.ExecContext(ctx, `DELETE FROM user_sessions WHERE user_id = ?`, userID)
	return s.createSessionLocked(ctx, userID)
}

// ResetSingleUserPassword resets the single local user's password via trusted host CLI,
// revoking all active sessions.
func (s *Store) ResetSingleUserPassword(ctx context.Context, newPassword string) (AuthUser, error) {
	if utf8.RuneCountInString(newPassword) < 6 {
		return AuthUser{}, fmt.Errorf("%w: 新密码长度至少为 6 位", ErrInvalidOperation)
	}

	newHash, err := hashPassword(newPassword)
	if err != nil {
		return AuthUser{}, err
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	var u AuthUser
	err = s.db.QueryRowContext(ctx, `SELECT id, username, created_at FROM users ORDER BY created_at ASC LIMIT 1`).Scan(&u.ID, &u.Username, &u.CreatedAt)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return AuthUser{}, ErrNotFound
		}
		return AuthUser{}, err
	}

	now := s.nowISO()
	if _, err := s.db.ExecContext(ctx, `UPDATE users SET password_hash = ?, updated_at = ? WHERE id = ?`, newHash, now, u.ID); err != nil {
		return AuthUser{}, err
	}
	_, _ = s.db.ExecContext(ctx, `DELETE FROM user_sessions`)
	return u, nil
}

// ResetAuth removes local login credentials and sessions via trusted host CLI so the next web visit
// can re-initialize the single user account without touching any financial records.
func (s *Store) ResetAuth(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM user_sessions`); err != nil {
		_ = tx.Rollback()
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM users`); err != nil {
		_ = tx.Rollback()
		return err
	}
	return tx.Commit()
}

// IssueSessionForSingleUser creates a fresh session for the restored database's single user
// (used right after an already-authenticated owner restores a backup, avoiding abrupt 401 lockouts).
func (s *Store) IssueSessionForSingleUser(ctx context.Context) (AuthUser, string, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	var u AuthUser
	err := s.db.QueryRowContext(ctx, `SELECT id, username, created_at FROM users ORDER BY created_at ASC LIMIT 1`).Scan(&u.ID, &u.Username, &u.CreatedAt)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return AuthUser{}, "", false, nil
		}
		return AuthUser{}, "", false, err
	}
	token, err := s.createSessionLocked(ctx, u.ID)
	if err != nil {
		return AuthUser{}, "", true, err
	}
	return u, token, true, nil
}

func (s *Store) createSessionLocked(ctx context.Context, userID string) (string, error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	rawToken := base64.RawURLEncoding.EncodeToString(buf)
	now := s.now().UTC()
	exp := now.Add(sessionTTL).Format(time.RFC3339)

	if _, err := s.db.ExecContext(ctx, `
		INSERT INTO user_sessions(token_hash, user_id, expires_at, created_at)
		VALUES(?, ?, ?, ?)
	`, sha256Hex(rawToken), userID, exp, now.Format(time.RFC3339)); err != nil {
		return "", err
	}
	return rawToken, nil
}

func hashPassword(password string) (string, error) {
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return "", err
	}
	dk, err := pbkdf2.Key(sha256.New, password, salt, pbkdf2Iterations, pbkdf2KeyLen)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("pbkdf2_sha256$%d$%s$%s",
		pbkdf2Iterations,
		base64.RawStdEncoding.EncodeToString(salt),
		base64.RawStdEncoding.EncodeToString(dk),
	), nil
}

func verifyPassword(password, encoded string) bool {
	parts := strings.Split(encoded, "$")
	if len(parts) != 4 || parts[0] != "pbkdf2_sha256" {
		return false
	}
	var iters int
	if _, err := fmt.Sscanf(parts[1], "%d", &iters); err != nil || iters < 10_000 {
		return false
	}
	salt, err := base64.RawStdEncoding.DecodeString(parts[2])
	if err != nil {
		return false
	}
	expected, err := base64.RawStdEncoding.DecodeString(parts[3])
	if err != nil {
		return false
	}
	dk, err := pbkdf2.Key(sha256.New, password, salt, iters, len(expected))
	if err != nil {
		return false
	}
	return subtle.ConstantTimeCompare(dk, expected) == 1
}

func sha256Hex(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}
