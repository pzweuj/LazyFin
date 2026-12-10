package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	_ "modernc.org/sqlite"
)

// Common store errors.
var (
	ErrNotFound         = errors.New("not found")
	ErrVersionConflict  = errors.New("draft version conflict")
	ErrInvalidBackup    = errors.New("invalid sqlite backup file")
	ErrInvalidOperation = errors.New("invalid operation")
)

// Store manages the SQLite database, migrations, and consistent backup/restore.
type Store struct {
	mu     sync.RWMutex
	dbPath string
	db     *sql.DB
	nowFn  func() time.Time
}

// Open initializes or opens the SQLite database at dbPath and runs versioned migrations.
func Open(dbPath string) (*Store, error) {
	if dbPath == "" {
		return nil, fmt.Errorf("dbPath is required")
	}
	dir := filepath.Dir(dbPath)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, fmt.Errorf("create data dir: %w", err)
	}

	s := &Store{dbPath: dbPath}
	if err := s.openAndMigrate(); err != nil {
		return nil, err
	}
	return s, nil
}

func (s *Store) openSQLite(path string) (*sql.DB, error) {
	dsn := path
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	// Single connection eliminates SQLITE_BUSY under concurrent HTTP writes while keeping RSS minimal.
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)

	pragmas := []string{
		"PRAGMA foreign_keys = ON;",
		"PRAGMA journal_mode = WAL;",
		"PRAGMA busy_timeout = 5000;",
		"PRAGMA synchronous = NORMAL;",
	}
	for _, p := range pragmas {
		if _, err := db.Exec(p); err != nil {
			_ = db.Close()
			return nil, fmt.Errorf("pragma %s: %w", p, err)
		}
	}
	return db, nil
}

func (s *Store) openAndMigrate() error {
	existed := fileNonEmpty(s.dbPath)
	db, err := s.openSQLite(s.dbPath)
	if err != nil {
		return err
	}
	s.db = db

	if _, err := s.db.Exec(`CREATE TABLE IF NOT EXISTS schema_migrations (
		version INTEGER PRIMARY KEY,
		name TEXT NOT NULL,
		applied_at TEXT NOT NULL
	);`); err != nil {
		_ = s.db.Close()
		return fmt.Errorf("init schema_migrations: %w", err)
	}

	applied := make(map[int]bool)
	rows, err := s.db.Query(`SELECT version FROM schema_migrations`)
	if err != nil {
		_ = s.db.Close()
		return err
	}
	for rows.Next() {
		var v int
		if err := rows.Scan(&v); err != nil {
			_ = rows.Close()
			_ = s.db.Close()
			return err
		}
		applied[v] = true
	}
	_ = rows.Close()

	var pending []migration
	for _, m := range migrations {
		if !applied[m.version] {
			pending = append(pending, m)
		}
	}

	// If migrating an already populated database, take a consistent pre-migration backup first.
	if existed && len(applied) > 0 && len(pending) > 0 {
		backupDir := filepath.Join(filepath.Dir(s.dbPath), "backups")
		if err := os.MkdirAll(backupDir, 0o700); err == nil {
			backupPath := filepath.Join(backupDir, fmt.Sprintf("pre-migrate-%s.db", time.Now().UTC().Format("20060102-150405")))
			_ = s.vacuumIntoLocked(context.Background(), backupPath)
			pruneBackupFiles(backupDir, "pre-migrate-", 10)
		}
	}

	for _, m := range pending {
		tx, err := s.db.Begin()
		if err != nil {
			_ = s.db.Close()
			return err
		}
		if _, err := tx.Exec(m.sql); err != nil {
			_ = tx.Rollback()
			_ = s.db.Close()
			return fmt.Errorf("apply migration %d (%s): %w", m.version, m.name, err)
		}
		if _, err := tx.Exec(`INSERT INTO schema_migrations(version, name, applied_at) VALUES(?, ?, ?)`, m.version, m.name, nowISO()); err != nil {
			_ = tx.Rollback()
			_ = s.db.Close()
			return err
		}
		if err := tx.Commit(); err != nil {
			_ = s.db.Close()
			return err
		}
	}

	// Tighten DB file permissions on Unix-like hosts (best-effort; no-op on Windows).
	_ = os.Chmod(s.dbPath, 0o600)

	return nil
}

// Close closes the underlying SQLite connection.
func (s *Store) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.db != nil {
		return s.db.Close()
	}
	return nil
}

// Health verifies the database connection is ready.
func (s *Store) Health(ctx context.Context) error {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var one int
	return s.db.QueryRowContext(ctx, `SELECT 1`).Scan(&one)
}

func (s *Store) vacuumIntoLocked(ctx context.Context, destPath string) error {
	_ = os.Remove(destPath)
	escaped := strings.ReplaceAll(destPath, "'", "''")
	if _, err := s.db.ExecContext(ctx, fmt.Sprintf("VACUUM INTO '%s'", escaped)); err != nil {
		return err
	}
	_ = os.Chmod(destPath, 0o600)
	return nil
}

// BackupToFile creates a consistent single-file SQLite snapshot (flushing active WAL transactions)
// at destPath using VACUUM INTO, and strips ephemeral sessions & plaintext LLM API keys from the exported copy.
func (s *Store) BackupToFile(ctx context.Context, destPath string) error {
	s.mu.Lock()
	err := s.vacuumIntoLocked(ctx, destPath)
	s.mu.Unlock()
	if err != nil {
		return err
	}
	if err := sanitizeBackupFile(ctx, destPath); err != nil {
		_ = os.Remove(destPath)
		return err
	}
	return nil
}

func sanitizeBackupFile(ctx context.Context, path string) error {
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return fmt.Errorf("open backup for sanitization: %w", err)
	}
	defer db.Close()

	// Strip ephemeral login sessions and plaintext third-party LLM API keys so exported backups never leak secrets.
	if _, err := db.ExecContext(ctx, `DELETE FROM user_sessions;`); err != nil {
		return fmt.Errorf("strip user_sessions from backup: %w", err)
	}
	if _, err := db.ExecContext(ctx, `DELETE FROM app_settings WHERE key = 'llm_api_key' OR key LIKE 'agent_%_api_key';`); err != nil {
		return fmt.Errorf("strip api keys from backup: %w", err)
	}

	var leftoverSessions, leftoverKeys int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM user_sessions;`).Scan(&leftoverSessions); err != nil {
		return fmt.Errorf("verify sanitized sessions: %w", err)
	}
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM app_settings WHERE key = 'llm_api_key' OR key LIKE 'agent_%_api_key';`).Scan(&leftoverKeys); err != nil {
		return fmt.Errorf("verify sanitized api keys: %w", err)
	}
	if leftoverSessions != 0 || leftoverKeys != 0 {
		return fmt.Errorf("backup sanitization incomplete (sessions=%d, keys=%d)", leftoverSessions, leftoverKeys)
	}

	// Reclaim freed pages so deleted secrets do not remain in unallocated SQLite pages.
	if _, err := db.ExecContext(ctx, `VACUUM;`); err != nil {
		return fmt.Errorf("vacuum sanitized backup: %w", err)
	}
	_ = os.Chmod(path, 0o600)
	return nil
}

func sqliteReadOnlyDSN(path string) string {
	abs, err := filepath.Abs(path)
	if err != nil {
		abs = path
	}
	slashed := filepath.ToSlash(abs)
	if !strings.HasPrefix(slashed, "/") {
		slashed = "/" + slashed
	}
	u := &url.URL{
		Scheme:   "file",
		Path:     slashed,
		RawQuery: "mode=ro",
	}
	return u.String()
}

// RestoreFromFile validates an uploaded SQLite database file, backs up the current database,
// atomically replaces the database file, and reopens + migrates it (rolling back on failure).
func (s *Store) RestoreFromFile(ctx context.Context, srcPath string) error {
	// 1. Verify SQLite file header before opening
	f, err := os.Open(srcPath)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrInvalidBackup, err)
	}
	header := make([]byte, 16)
	n, readErr := io.ReadFull(f, header)
	_ = f.Close()
	if readErr != nil || n < 16 || string(header) != "SQLite format 3\x00" {
		return fmt.Errorf("%w: not a SQLite 3 database file", ErrInvalidBackup)
	}

	// 2. Open candidate DB strictly read-only and run integrity, schema, and foreign-key checks
	candDB, err := sql.Open("sqlite", sqliteReadOnlyDSN(srcPath))
	if err != nil {
		return fmt.Errorf("%w: %v", ErrInvalidBackup, err)
	}
	var integrity string
	if err := candDB.QueryRowContext(ctx, `PRAGMA integrity_check;`).Scan(&integrity); err != nil || integrity != "ok" {
		_ = candDB.Close()
		return fmt.Errorf("%w: integrity check failed (%s)", ErrInvalidBackup, integrity)
	}
	requiredTables := []string{"accounts", "annual_archives", "archive_versions", "balance_items"}
	for _, tbl := range requiredTables {
		var name string
		err := candDB.QueryRowContext(ctx, `SELECT name FROM sqlite_master WHERE type='table' AND name=?`, tbl).Scan(&name)
		if err != nil {
			_ = candDB.Close()
			return fmt.Errorf("%w: missing required table %s", ErrInvalidBackup, tbl)
		}
	}
	fkRows, err := candDB.QueryContext(ctx, `PRAGMA foreign_key_check;`)
	if err != nil {
		_ = candDB.Close()
		return fmt.Errorf("%w: foreign key check failed: %v", ErrInvalidBackup, err)
	}
	hasFKViolation := fkRows.Next()
	_ = fkRows.Close()
	if hasFKViolation {
		_ = candDB.Close()
		return fmt.Errorf("%w: foreign key integrity violation detected", ErrInvalidBackup)
	}
	_ = candDB.Close()

	// 3. Lock store, take safety backup of existing DB, swap cleanly with rollback protection
	s.mu.Lock()
	defer s.mu.Unlock()

	var safetyPath string
	backupDir := filepath.Join(filepath.Dir(s.dbPath), "backups")
	if err := os.MkdirAll(backupDir, 0o700); err == nil && fileNonEmpty(s.dbPath) {
		candSafety := filepath.Join(backupDir, fmt.Sprintf("pre-restore-%s.db", time.Now().UTC().Format("20060102-150405")))
		if err := s.vacuumIntoLocked(context.Background(), candSafety); err == nil {
			safetyPath = candSafety
			pruneBackupFiles(backupDir, "pre-restore-", 10)
		}
	}

	if s.db != nil {
		_, _ = s.db.ExecContext(context.Background(), `PRAGMA wal_checkpoint(TRUNCATE);`)
		_ = s.db.Close()
		s.db = nil
	}

	// Remove stale WAL/SHM sidecar files before replacing main DB
	_ = os.Remove(s.dbPath + "-wal")
	_ = os.Remove(s.dbPath + "-shm")

	rollback := func() {
		_ = os.Remove(s.dbPath + "-wal")
		_ = os.Remove(s.dbPath + "-shm")
		if safetyPath != "" && fileNonEmpty(safetyPath) {
			_ = copyFile(safetyPath, s.dbPath)
		}
		_ = s.openAndMigrate()
	}

	if err := copyFile(srcPath, s.dbPath); err != nil {
		rollback()
		return fmt.Errorf("replace db file: %w", err)
	}

	if err := s.openAndMigrate(); err != nil {
		rollback()
		return fmt.Errorf("%w: reopen/migrate restored db failed: %v", ErrInvalidBackup, err)
	}
	return nil
}

func pruneBackupFiles(dir, prefix string, keep int) {
	if keep <= 0 {
		return
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	var matched []string
	for _, e := range entries {
		if !e.IsDir() && strings.HasPrefix(e.Name(), prefix) && strings.HasSuffix(e.Name(), ".db") {
			matched = append(matched, e.Name())
		}
	}
	if len(matched) <= keep {
		return
	}
	sort.Strings(matched)
	for _, name := range matched[:len(matched)-keep] {
		_ = os.Remove(filepath.Join(dir, name))
	}
}

func (s *Store) now() time.Time {
	if s != nil && s.nowFn != nil {
		return s.nowFn()
	}
	return time.Now()
}

func (s *Store) nowISO() string {
	return s.now().UTC().Format(time.RFC3339)
}

func (s *Store) todayDate() string {
	return s.now().Format("2006-01-02")
}

func newID() string {
	return uuid.NewString()
}

func nowISO() string {
	return time.Now().UTC().Format(time.RFC3339)
}

func todayDate() string {
	return time.Now().Format("2006-01-02")
}

func fileNonEmpty(p string) bool {
	st, err := os.Stat(p)
	return err == nil && !st.IsDir() && st.Size() > 0
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()

	tmp := dst + ".restoring"
	out, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := out.Sync(); err != nil {
		_ = out.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := out.Close(); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return os.Rename(tmp, dst)
}

func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}
