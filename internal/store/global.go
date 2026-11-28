package store

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"time"

	"github.com/devarispbrown/idea-harness/internal/id"
)

// ProjectRecord is a registered project in global.db.
type ProjectRecord struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	RootPath  string    `json:"root_path"`
	ProjectID string    `json:"project_id"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// NormalizeRootPath returns the canonical form of a project folder used to
// decide whether two paths are the same project: absolute, cleaned, and with
// symlinks resolved when the path exists. A path that cannot be resolved
// (missing folder) falls back to its absolute, cleaned form.
func NormalizeRootPath(p string) string {
	if abs, err := filepath.Abs(p); err == nil {
		p = abs
	}
	p = filepath.Clean(p)
	if resolved, err := filepath.EvalSymlinks(p); err == nil {
		p = resolved
	}
	return p
}

// FindProjectByRoot returns the registered project for a folder. Two paths
// name the same folder when their normalized forms are equal or, for folders
// that exist, when they are the same file on disk; the second test is what
// matches /Users/x and /users/x on a case-insensitive volume (APFS, NTFS).
// The projects table is not unique on root_path (and older versions
// registered one row per `idea init`), so when several rows match the oldest
// wins, deterministically. The second result is false when the folder is not
// registered.
func (db *DB) FindProjectByRoot(ctx context.Context, rootPath string) (ProjectRecord, bool, error) {
	return findProjectByRoot(ctx, db.SQL(), rootPath)
}

func findProjectByRoot(ctx context.Context, q querier, rootPath string) (ProjectRecord, bool, error) {
	all, err := listProjects(ctx, q) // ORDER BY created_at, rowid
	if err != nil {
		return ProjectRecord{}, false, err
	}
	want := NormalizeRootPath(rootPath)
	for _, p := range all {
		if NormalizeRootPath(p.RootPath) == want {
			return p, true, nil
		}
	}
	wantInfo, err := os.Stat(want)
	if err != nil {
		return ProjectRecord{}, false, nil
	}
	for _, p := range all {
		if info, err := os.Stat(p.RootPath); err == nil && os.SameFile(wantInfo, info) {
			return p, true, nil
		}
	}
	return ProjectRecord{}, false, nil
}

// querier is what both *sql.DB and *sql.Conn offer for reads.
type querier interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

// RegisterProject inserts or updates a project registry entry and returns the
// project id. The global registry has no event log, so this is a direct upsert.
//
// With an empty projectID the call is idempotent by folder: if rootPath is
// already registered (see FindProjectByRoot), that project's id is returned
// and only updated_at is touched (the name is kept). Otherwise a new id is
// generated. The lookup and the insert run in one BEGIN IMMEDIATE
// transaction, so two `idea init` runs at once on a new folder, from two
// processes, still register it once: the second waits for the first's write
// lock (busy_timeout) and then finds its row.
// A caller that passes an explicit projectID gets exactly that id.
func (db *DB) RegisterProject(ctx context.Context, name, rootPath, projectID string) (string, error) {
	now := time.Now().UTC().UnixMilli()
	if projectID != "" {
		_, err := db.SQL().ExecContext(ctx, upsertProjectSQL, projectID, name, rootPath, projectID, now, now)
		if err != nil {
			return "", err
		}
		return projectID, nil
	}
	conn, err := db.SQL().Conn(ctx)
	if err != nil {
		return "", err
	}
	defer conn.Close()
	if _, err := conn.ExecContext(ctx, "BEGIN IMMEDIATE"); err != nil {
		return "", err
	}
	committed := false
	defer func() {
		if !committed {
			_, _ = conn.ExecContext(context.Background(), "ROLLBACK")
		}
	}()
	existing, found, err := findProjectByRoot(ctx, conn, rootPath)
	if err != nil {
		return "", err
	}
	if found {
		projectID = existing.ProjectID
		_, err = conn.ExecContext(ctx, `UPDATE projects SET updated_at = ? WHERE project_id = ?`, now, projectID)
	} else {
		projectID = id.New()
		_, err = conn.ExecContext(ctx, upsertProjectSQL, projectID, name, NormalizeRootPath(rootPath), projectID, now, now)
	}
	if err != nil {
		return "", err
	}
	if _, err := conn.ExecContext(ctx, "COMMIT"); err != nil {
		return "", err
	}
	committed = true
	return projectID, nil
}

const upsertProjectSQL = `
		INSERT INTO projects (id, name, root_path, project_id, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT(project_id) DO UPDATE SET root_path = excluded.root_path, updated_at = excluded.updated_at`

// ListProjects returns all registered projects.
func (db *DB) ListProjects(ctx context.Context) ([]ProjectRecord, error) {
	return listProjects(ctx, db.SQL())
}

func listProjects(ctx context.Context, q querier) ([]ProjectRecord, error) {
	rows, err := q.QueryContext(ctx, `SELECT id, name, root_path, project_id, created_at, updated_at FROM projects ORDER BY created_at ASC, rowid ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]ProjectRecord, 0)
	for rows.Next() {
		var p ProjectRecord
		var created, updated int64
		if err := rows.Scan(&p.ID, &p.Name, &p.RootPath, &p.ProjectID, &created, &updated); err != nil {
			return nil, err
		}
		p.CreatedAt = time.UnixMilli(created)
		p.UpdatedAt = time.UnixMilli(updated)
		out = append(out, p)
	}
	return out, rows.Err()
}

// GetProject returns a project by its project_id.
func (db *DB) GetProject(ctx context.Context, projectID string) (ProjectRecord, error) {
	var p ProjectRecord
	var created, updated int64
	err := db.SQL().QueryRowContext(ctx, `SELECT id, name, root_path, project_id, created_at, updated_at FROM projects WHERE project_id = ?`, projectID).
		Scan(&p.ID, &p.Name, &p.RootPath, &p.ProjectID, &created, &updated)
	if err != nil {
		return p, notFoundIfNoRows(err, "project", projectID)
	}
	p.CreatedAt = time.UnixMilli(created)
	p.UpdatedAt = time.UnixMilli(updated)
	return p, nil
}

// SetDaemonMeta stores a daemon-wide key/value in global.db; an empty value
// deletes the key.
func (db *DB) SetDaemonMeta(ctx context.Context, key, value string) error {
	if value == "" {
		_, err := db.SQL().ExecContext(ctx, `DELETE FROM daemon_meta WHERE key = ?`, key)
		return err
	}
	_, err := db.SQL().ExecContext(ctx, `INSERT INTO daemon_meta (key, value) VALUES (?, ?)
		ON CONFLICT(key) DO UPDATE SET value = excluded.value`, key, value)
	return err
}

// DaemonMeta returns a daemon-wide value ("" when unset).
func (db *DB) DaemonMeta(ctx context.Context, key string) (string, error) {
	var v string
	err := db.SQL().QueryRowContext(ctx, `SELECT value FROM daemon_meta WHERE key = ?`, key).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return v, err
}
