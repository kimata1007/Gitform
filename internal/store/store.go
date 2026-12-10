package store

import (
	"database/sql"
	"fmt"
	_ "github.com/mattn/go-sqlite3"
	"os"
	"path/filepath"
)

type Store struct{ DB *sql.DB }

func Open() (*Store, error) {
	base, err := os.UserConfigDir()
	if err != nil {
		return nil, err
	}
	dir := filepath.Join(base, "gitform")
	if err = os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	if err = os.Chmod(dir, 0700); err != nil {
		return nil, err
	}
	dbPath := filepath.Join(dir, "state.db")
	db, err := sql.Open("sqlite3", dbPath+"?_busy_timeout=5000&_journal_mode=WAL&_foreign_keys=on")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	stmts := []string{
		`CREATE TABLE IF NOT EXISTS repositories(path TEXT PRIMARY KEY, common_dir TEXT NOT NULL, registered_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP)`,
		`CREATE TABLE IF NOT EXISTS plans(repo TEXT NOT NULL, branch TEXT NOT NULL, path TEXT NOT NULL, hash TEXT NOT NULL, generation TEXT NOT NULL, pr_state TEXT NOT NULL DEFAULT '', PRIMARY KEY(repo,branch))`,
		`CREATE TABLE IF NOT EXISTS commits(repo TEXT NOT NULL, branch TEXT NOT NULL, id TEXT NOT NULL, sha TEXT NOT NULL, tree TEXT NOT NULL, parent TEXT NOT NULL, fingerprint TEXT NOT NULL, PRIMARY KEY(repo,branch,id))`,
		`CREATE TABLE IF NOT EXISTS pushes(repo TEXT NOT NULL, branch TEXT NOT NULL, remote TEXT NOT NULL, sha TEXT NOT NULL, remote_sha TEXT NOT NULL DEFAULT '', PRIMARY KEY(repo,branch,remote))`,
		`CREATE TABLE IF NOT EXISTS pull_requests(repo TEXT NOT NULL, branch TEXT NOT NULL, repo_id TEXT NOT NULL DEFAULT '', pr_id TEXT NOT NULL DEFAULT '', number INTEGER NOT NULL DEFAULT 0, head TEXT NOT NULL, base TEXT NOT NULL, state TEXT NOT NULL, PRIMARY KEY(repo,branch))`,
		`CREATE TABLE IF NOT EXISTS operations(id INTEGER PRIMARY KEY AUTOINCREMENT, repo TEXT NOT NULL, branch TEXT NOT NULL, kind TEXT NOT NULL, target TEXT NOT NULL, expected TEXT NOT NULL, planned TEXT NOT NULL DEFAULT '', phase TEXT NOT NULL, error TEXT NOT NULL DEFAULT '', created_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP, updated_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP)`,
		`CREATE TABLE IF NOT EXISTS events(id INTEGER PRIMARY KEY AUTOINCREMENT, repo TEXT NOT NULL, branch TEXT NOT NULL, kind TEXT NOT NULL, sha TEXT NOT NULL DEFAULT '', payload TEXT NOT NULL, created_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP)`,
		`CREATE UNIQUE INDEX IF NOT EXISTS events_deduplicate ON events(repo,branch,kind,sha,payload)`,
	}
	for _, q := range stmts {
		if _, err = db.Exec(q); err != nil {
			db.Close()
			return nil, err
		}
	}
	// Upgrade databases created by early development builds.
	_, _ = db.Exec(`ALTER TABLE plans ADD COLUMN pr_state TEXT NOT NULL DEFAULT ''`)
	if err = os.Chmod(dbPath, 0600); err != nil {
		db.Close()
		return nil, err
	}
	return &Store{db}, nil
}
func (s *Store) Close() error { return s.DB.Close() }
func (s *Store) Register(path, common string) error {
	_, e := s.DB.Exec(`INSERT INTO repositories(path,common_dir) VALUES(?,?) ON CONFLICT(path) DO UPDATE SET common_dir=excluded.common_dir`, path, common)
	return e
}
func (s *Store) Unregister(path string) error {
	_, e := s.DB.Exec(`DELETE FROM repositories WHERE path=?`, path)
	return e
}
func (s *Store) Repositories() ([]string, error) {
	rows, e := s.DB.Query(`SELECT path FROM repositories ORDER BY path`)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var x string
		if e = rows.Scan(&x); e != nil {
			return nil, e
		}
		out = append(out, x)
	}
	return out, rows.Err()
}
func (s *Store) SavePlan(repo, branch, path, hash, prState string) error {
	_, e := s.DB.Exec(`INSERT INTO plans(repo,branch,path,hash,generation,pr_state) VALUES(?,?,?,?,?,?) ON CONFLICT(repo,branch) DO UPDATE SET path=excluded.path,hash=excluded.hash,pr_state=CASE WHEN excluded.pr_state='' THEN plans.pr_state ELSE excluded.pr_state END`, repo, branch, path, hash, hash, prState)
	return e
}

func (s *Store) PlanPRState(repo, branch string) (string, bool, error) {
	var state string
	err := s.DB.QueryRow(`SELECT pr_state FROM plans WHERE repo=? AND branch=?`, repo, branch).Scan(&state)
	if err == sql.ErrNoRows {
		return "", false, nil
	}
	return state, err == nil, err
}

func (s *Store) PlanHash(repo, branch string) (string, bool, error) {
	var hash string
	err := s.DB.QueryRow(`SELECT hash FROM plans WHERE repo=? AND branch=?`, repo, branch).Scan(&hash)
	if err == sql.ErrNoRows {
		return "", false, nil
	}
	return hash, err == nil, err
}
func (s *Store) Commit(repo, branch, id string) (sha, tree, parent, fingerprint string, found bool, err error) {
	err = s.DB.QueryRow(`SELECT sha,tree,parent,fingerprint FROM commits WHERE repo=? AND branch=? AND id=?`, repo, branch, id).Scan(&sha, &tree, &parent, &fingerprint)
	if err == sql.ErrNoRows {
		err = nil
		return "", "", "", "", false, nil
	}
	return sha, tree, parent, fingerprint, err == nil, err
}

func (s *Store) BranchHead(repo, branch string) (string, bool, error) {
	var sha string
	err := s.DB.QueryRow(`SELECT sha FROM commits WHERE repo=? AND branch=? ORDER BY rowid DESC LIMIT 1`, repo, branch).Scan(&sha)
	if err == sql.ErrNoRows {
		return "", false, nil
	}
	return sha, err == nil, err
}
func (s *Store) RecordCommit(repo, branch, id, sha, tree, parent, fingerprint string) error {
	_, e := s.DB.Exec(`INSERT INTO commits(repo,branch,id,sha,tree,parent,fingerprint) VALUES(?,?,?,?,?,?,?)`, repo, branch, id, sha, tree, parent, fingerprint)
	return e
}
func (s *Store) RecoverCommit(repo, branch, id string) (planned, expected string, found bool, err error) {
	err = s.DB.QueryRow(`SELECT planned,expected FROM operations WHERE repo=? AND branch=? AND kind='commit' AND target=? ORDER BY id DESC LIMIT 1`, repo, branch, id).Scan(&planned, &expected)
	if err == sql.ErrNoRows {
		err = nil
		return "", "", false, nil
	}
	return planned, expected, err == nil, err
}

// RecordPlannedCommit persists the object identity before updating the ref.
func (s *Store) RecordPlannedCommit(id int64, sha string) error {
	_, err := s.DB.Exec(`UPDATE operations SET planned=?,updated_at=CURRENT_TIMESTAMP WHERE id=?`, sha, id)
	return err
}

// CompleteCommit records the commit and journal completion atomically.
func (s *Store) CompleteCommit(op int64, repo, branch, id, sha, tree, parent, fingerprint string) error {
	tx, err := s.DB.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.Exec(`INSERT INTO commits(repo,branch,id,sha,tree,parent,fingerprint) VALUES(?,?,?,?,?,?,?)`, repo, branch, id, sha, tree, parent, fingerprint); err != nil {
		return err
	}
	if _, err = tx.Exec(`UPDATE operations SET phase='done',error='',updated_at=CURRENT_TIMESTAMP WHERE id=?`, op); err != nil {
		return err
	}
	return tx.Commit()
}

// CompletePR records the PR identity and journal completion atomically.
func (s *Store) CompletePR(op int64, repo, branch, repoID, prID string, number int, head, base, state string) error {
	tx, err := s.DB.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.Exec(`INSERT INTO pull_requests(repo,branch,repo_id,pr_id,number,head,base,state) VALUES(?,?,?,?,?,?,?,?) ON CONFLICT(repo,branch) DO UPDATE SET repo_id=excluded.repo_id,pr_id=excluded.pr_id,number=excluded.number,head=excluded.head,base=excluded.base,state=excluded.state`, repo, branch, repoID, prID, number, head, base, state); err != nil {
		return err
	}
	if _, err = tx.Exec(`UPDATE operations SET phase='done',error='',updated_at=CURRENT_TIMESTAMP WHERE id=?`, op); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) CompleteCommitRecovery(repo, branch, id string) error {
	_, err := s.DB.Exec(`UPDATE operations SET phase='done',error='',updated_at=CURRENT_TIMESTAMP WHERE id=(SELECT id FROM operations WHERE repo=? AND branch=? AND kind='commit' AND target=? ORDER BY id DESC LIMIT 1)`, repo, branch, id)
	return err
}
func (s *Store) PR(repo, branch string) (id string, number int, head, base, state string, found bool, err error) {
	err = s.DB.QueryRow(`SELECT pr_id,number,head,base,state FROM pull_requests WHERE repo=? AND branch=?`, repo, branch).Scan(&id, &number, &head, &base, &state)
	if err == sql.ErrNoRows {
		err = nil
		return "", 0, "", "", "", false, nil
	}
	return id, number, head, base, state, err == nil, err
}
func (s *Store) SavePR(repo, branch, repoID, prID string, number int, head, base, state string) error {
	_, e := s.DB.Exec(`INSERT INTO pull_requests(repo,branch,repo_id,pr_id,number,head,base,state) VALUES(?,?,?,?,?,?,?,?) ON CONFLICT(repo,branch) DO UPDATE SET repo_id=excluded.repo_id,pr_id=excluded.pr_id,number=excluded.number,head=excluded.head,base=excluded.base,state=excluded.state`, repo, branch, repoID, prID, number, head, base, state)
	return e
}
func (s *Store) HasUnresolved(repo, branch, kind string) bool {
	var n int
	_ = s.DB.QueryRow(`SELECT count(*) FROM operations WHERE repo=? AND branch=? AND kind=? AND phase IN ('intent','unknown')`, repo, branch, kind).Scan(&n)
	return n > 0
}

func (s *Store) LatestUnresolved(repo, branch, kind string) (id int64, target, expected, planned string, found bool, err error) {
	err = s.DB.QueryRow(`SELECT id,target,expected,planned FROM operations WHERE repo=? AND branch=? AND kind=? AND phase IN ('intent','unknown','error') ORDER BY id DESC LIMIT 1`, repo, branch, kind).Scan(&id, &target, &expected, &planned)
	if err == sql.ErrNoRows {
		return 0, "", "", "", false, nil
	}
	return id, target, expected, planned, err == nil, err
}
func (s *Store) Intent(repo, branch, kind, target, expected, planned string) (int64, error) {
	res, e := s.DB.Exec(`INSERT INTO operations(repo,branch,kind,target,expected,planned,phase) VALUES(?,?,?,?,?,?,?)`, repo, branch, kind, target, expected, planned, "intent")
	if e != nil {
		return 0, e
	}
	return res.LastInsertId()
}
func (s *Store) FinishOperation(id int64, phase, msg string) error {
	_, e := s.DB.Exec(`UPDATE operations SET phase=?,error=?,updated_at=CURRENT_TIMESTAMP WHERE id=?`, phase, msg, id)
	return e
}
func (s *Store) RecordPush(repo, branch, remote, sha string) error {
	_, e := s.DB.Exec(`INSERT INTO pushes(repo,branch,remote,sha,remote_sha) VALUES(?,?,?,?,?) ON CONFLICT(repo,branch,remote) DO UPDATE SET sha=excluded.sha,remote_sha=excluded.sha`, repo, branch, remote, sha, sha)
	return e
}

func (s *Store) PushedSHA(repo, branch, remote string) (string, bool, error) {
	var sha string
	err := s.DB.QueryRow(`SELECT sha FROM pushes WHERE repo=? AND branch=? AND remote=?`, repo, branch, remote).Scan(&sha)
	if err == sql.ErrNoRows {
		return "", false, nil
	}
	return sha, err == nil, err
}
func (s *Store) Event(repo, branch, kind, sha, payload string) error {
	_, e := s.DB.Exec(`INSERT OR IGNORE INTO events(repo,branch,kind,sha,payload) VALUES(?,?,?,?,?)`, repo, branch, kind, sha, payload)
	return e
}
func (s *Store) Status(repo string) ([]string, error) {
	rows, e := s.DB.Query(`SELECT branch || ': ' || id || ' ' || substr(sha,1,12) FROM commits WHERE repo=? ORDER BY branch,rowid`, repo)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var x string
		if e = rows.Scan(&x); e != nil {
			return nil, e
		}
		out = append(out, x)
	}
	var ops int
	if e = s.DB.QueryRow(`SELECT count(*) FROM operations WHERE repo=? AND phase IN ('intent','unknown','error')`, repo).Scan(&ops); e != nil {
		return nil, e
	}
	if ops > 0 {
		out = append(out, fmt.Sprintf("%d unresolved operation(s)", ops))
	}
	return out, rows.Err()
}
func (s *Store) Events(repo string, after int64) ([]string, error) {
	rows, e := s.DB.Query(`SELECT id,kind,branch,sha,payload,created_at FROM events WHERE repo=? AND id>? ORDER BY id`, repo, after)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id int64
		var k, b, sha, payload, at string
		if e = rows.Scan(&id, &k, &b, &sha, &payload, &at); e != nil {
			return nil, e
		}
		out = append(out, fmt.Sprintf("%d %s %s %s %s", id, at, k, b, payload))
	}
	return out, rows.Err()
}
