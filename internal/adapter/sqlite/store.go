package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	_ "modernc.org/sqlite"

	"github.com/kimata1007/gitform/internal/application"
	"github.com/kimata1007/gitform/internal/domain"
)

const currentSchemaVersion = 3

type Store struct{ db *sql.DB }

func Open(ctx context.Context, path string) (*Store, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	if err := os.Chmod(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", path+"?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=foreign_keys(1)")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	s := &Store{db: db}
	if err = s.migrate(ctx); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err = os.Chmod(path, 0o600); err != nil {
		_ = db.Close()
		return nil, err
	}
	return s, nil
}

func OpenUserStore(ctx context.Context) (*Store, error) {
	if path := os.Getenv("GITFORM_DB_PATH"); path != "" {
		return Open(ctx, path)
	}
	base, err := os.UserConfigDir()
	if err != nil {
		return nil, err
	}
	return Open(ctx, filepath.Join(base, "gitform", "state.db"))
}

func (s *Store) Close() error {
	return s.db.Close()
}

func (s *Store) migrate(ctx context.Context) error {
	var version int
	if err := s.db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
		return fmt.Errorf("read SQLite schema version: %w", err)
	}
	if version > currentSchemaVersion {
		return fmt.Errorf("database schema version %d is newer than supported version %d", version, currentSchemaVersion)
	}
	for version < currentSchemaVersion {
		next := version + 1
		tx, err := s.db.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		var migrationErr error
		switch next {
		case 1:
			migrationErr = migrateV1(ctx, tx)
		case 2:
			migrationErr = migrateV2(ctx, tx)
		case 3:
			_, migrationErr = tx.ExecContext(ctx, `ALTER TABLE repositories ADD COLUMN active INTEGER NOT NULL DEFAULT 1`)
			if migrationErr == nil {
				_, migrationErr = tx.ExecContext(ctx, `ALTER TABLE repositories ADD COLUMN remote_url TEXT NOT NULL DEFAULT ''`)
			}
		default:
			migrationErr = fmt.Errorf("no migration for schema version %d", next)
		}
		if migrationErr == nil {
			_, migrationErr = tx.ExecContext(ctx, fmt.Sprintf("PRAGMA user_version = %d", next))
		}
		if migrationErr != nil {
			_ = tx.Rollback()
			return fmt.Errorf("migrate SQLite schema to %d: %w", next, migrationErr)
		}
		if err = tx.Commit(); err != nil {
			return fmt.Errorf("commit SQLite migration %d: %w", next, err)
		}
		version = next
	}
	return nil
}

func migrateV2(ctx context.Context, tx *sql.Tx) error {
	_, err := tx.ExecContext(ctx, `ALTER TABLE plans ADD COLUMN pr_reopen_intent INTEGER NOT NULL DEFAULT 0`)
	return err
}

func migrateV1(ctx context.Context, tx *sql.Tx) error {
	legacy, err := prepareLegacySchema(ctx, tx)
	if err != nil {
		return err
	}
	statements := []string{
		`CREATE TABLE repositories(path TEXT PRIMARY KEY, common_dir TEXT NOT NULL, github_repo_id TEXT NOT NULL DEFAULT '', registered_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP)`,
		`CREATE TABLE plans(repo_path TEXT NOT NULL, branch TEXT NOT NULL, path TEXT NOT NULL, hash TEXT NOT NULL, generation TEXT NOT NULL, pr_state TEXT NOT NULL DEFAULT '', PRIMARY KEY(repo_path,branch))`,
		`CREATE TABLE commits(repo_path TEXT NOT NULL, branch TEXT NOT NULL, commit_id TEXT NOT NULL, commit_sha TEXT NOT NULL, tree_sha TEXT NOT NULL, parent_sha TEXT NOT NULL, fingerprint TEXT NOT NULL, created_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP, PRIMARY KEY(repo_path,branch,commit_id))`,
		`CREATE TABLE pushes(repo_path TEXT NOT NULL, branch TEXT NOT NULL, remote TEXT NOT NULL, ref TEXT NOT NULL, commit_sha TEXT NOT NULL, remote_sha TEXT NOT NULL DEFAULT '', updated_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP, PRIMARY KEY(repo_path,branch,remote,ref))`,
		`CREATE TABLE pull_requests(repo_path TEXT NOT NULL, branch TEXT NOT NULL, repository_id TEXT NOT NULL, pull_request_id TEXT NOT NULL, number INTEGER NOT NULL, head_repository_id TEXT NOT NULL, head_branch TEXT NOT NULL, base_branch TEXT NOT NULL, state TEXT NOT NULL, is_draft INTEGER NOT NULL, title TEXT NOT NULL, body TEXT NOT NULL, head_sha TEXT NOT NULL, updated_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP, PRIMARY KEY(repo_path,branch))`,
		`CREATE TABLE operations(id INTEGER PRIMARY KEY AUTOINCREMENT, repo_path TEXT NOT NULL, branch TEXT NOT NULL, kind TEXT NOT NULL, target TEXT NOT NULL, expected TEXT NOT NULL, planned TEXT NOT NULL DEFAULT '', phase TEXT NOT NULL, error TEXT NOT NULL DEFAULT '', created_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP, updated_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP)`,
		`CREATE INDEX operations_unresolved ON operations(repo_path,branch,kind,phase,id)`,
		`CREATE TABLE events(id INTEGER PRIMARY KEY AUTOINCREMENT, occurred_at TEXT NOT NULL, repository TEXT NOT NULL, branch TEXT NOT NULL, kind TEXT NOT NULL, commit_sha TEXT NOT NULL DEFAULT '', pull_request_id TEXT NOT NULL DEFAULT '', pull_request_number INTEGER NOT NULL DEFAULT 0, ci_state TEXT NOT NULL DEFAULT '', payload TEXT NOT NULL DEFAULT '')`,
		`CREATE UNIQUE INDEX events_deduplicate ON events(repository,branch,kind,commit_sha,pull_request_id,ci_state,payload)`,
	}
	for _, q := range statements {
		if _, err := tx.ExecContext(ctx, q); err != nil {
			return err
		}
	}
	if legacy {
		return importLegacySchema(ctx, tx)
	}
	return nil
}

func prepareLegacySchema(ctx context.Context, tx *sql.Tx) (bool, error) {
	var oldColumns int
	err := tx.QueryRowContext(ctx, `SELECT count(*) FROM pragma_table_info('commits') WHERE name='repo'`).Scan(&oldColumns)
	if err != nil {
		return false, err
	}
	if oldColumns == 0 {
		return false, nil
	}
	if _, err = tx.ExecContext(ctx, `DROP INDEX IF EXISTS events_deduplicate`); err != nil {
		return false, err
	}
	for _, name := range []string{"repositories", "plans", "commits", "pushes", "pull_requests", "operations", "events"} {
		var exists int
		if err = tx.QueryRowContext(ctx, `SELECT count(*) FROM sqlite_master WHERE type='table' AND name=?`, name).Scan(&exists); err != nil {
			return false, err
		}
		if exists == 0 {
			continue
		}
		if _, err = tx.ExecContext(ctx, `ALTER TABLE `+name+` RENAME TO legacy_`+name); err != nil {
			return false, err
		}
	}
	return true, nil
}

func importLegacySchema(ctx context.Context, tx *sql.Tx) error {
	queries := []string{
		`INSERT INTO repositories(path,common_dir) SELECT path,common_dir FROM legacy_repositories`,
		`INSERT INTO plans(repo_path,branch,path,hash,generation,pr_state) SELECT repo,branch,path,hash,generation,pr_state FROM legacy_plans`,
		`INSERT INTO commits(repo_path,branch,commit_id,commit_sha,tree_sha,parent_sha,fingerprint) SELECT repo,branch,id,sha,tree,parent,fingerprint FROM legacy_commits`,
		`INSERT INTO pushes(repo_path,branch,remote,ref,commit_sha,remote_sha) SELECT repo,branch,remote,'refs/heads/'||branch,sha,remote_sha FROM legacy_pushes`,
		`INSERT INTO pull_requests(repo_path,branch,repository_id,pull_request_id,number,head_repository_id,head_branch,base_branch,state,is_draft,title,body,head_sha) SELECT repo,branch,repo_id,pr_id,number,repo_id,head,base,state,0,'','', '' FROM legacy_pull_requests`,
		`INSERT INTO operations(id,repo_path,branch,kind,target,expected,planned,phase,error,created_at,updated_at) SELECT id,repo,branch,kind,target,expected,planned,CASE phase WHEN 'done' THEN 'succeeded' WHEN 'error' THEN 'failed' ELSE phase END,error,created_at,updated_at FROM legacy_operations`,
		`INSERT INTO events(id,occurred_at,repository,branch,kind,commit_sha,payload) SELECT id,created_at,repo,branch,kind,sha,payload FROM legacy_events`,
	}
	for _, q := range queries {
		if _, err := tx.ExecContext(ctx, q); err != nil {
			return fmt.Errorf("import existing Gitform database: %w", err)
		}
	}
	for _, name := range []string{"repositories", "plans", "commits", "pushes", "pull_requests", "operations", "events"} {
		if _, err := tx.ExecContext(ctx, `DROP TABLE legacy_`+name); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) Repositories(ctx context.Context) ([]domain.Repository, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT path,common_dir,github_repo_id,remote_url FROM repositories WHERE active=1 ORDER BY path`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := make([]domain.Repository, 0)
	for rows.Next() {
		var r domain.Repository
		var id string
		if err = rows.Scan(&r.Path, &r.CommonDir, &id, &r.RemoteURL); err != nil {
			return nil, err
		}
		r.GitHubID = domain.RepositoryID(id)
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *Store) RegisterRepository(ctx context.Context, r domain.Repository) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO repositories(path,common_dir,github_repo_id,remote_url) VALUES(?,?,?,?) ON CONFLICT(path) DO UPDATE SET active=1,common_dir=excluded.common_dir,github_repo_id=CASE WHEN excluded.github_repo_id='' THEN repositories.github_repo_id ELSE excluded.github_repo_id END,remote_url=CASE WHEN excluded.remote_url='' THEN repositories.remote_url ELSE excluded.remote_url END`, r.Path, r.CommonDir, r.GitHubID, r.RemoteURL)
	return err
}

func (s *Store) UnregisterRepository(ctx context.Context, path string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE repositories SET active=0 WHERE path=?`, path)
	return err
}

func (s *Store) PlanHash(ctx context.Context, repo string, branch domain.Branch) (string, bool, error) {
	var value string
	err := s.db.QueryRowContext(ctx, `SELECT hash FROM plans WHERE repo_path=? AND branch=?`, repo, branch).Scan(&value)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	return value, err == nil, err
}

func (s *Store) PlanPullRequestState(ctx context.Context, repo string, branch domain.Branch) (string, bool, error) {
	var state string
	err := s.db.QueryRowContext(ctx, `SELECT pr_state FROM plans WHERE repo_path=? AND branch=?`, repo, branch).Scan(&state)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	return state, err == nil, err
}

func (s *Store) PullRequestReopenIntent(ctx context.Context, repo string, branch domain.Branch) (bool, error) {
	var value int
	err := s.db.QueryRowContext(ctx, `SELECT pr_reopen_intent FROM plans WHERE repo_path=? AND branch=?`, repo, branch).Scan(&value)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return value != 0, err
}

func (s *Store) SavePlan(ctx context.Context, repo string, doc application.PlanDocument) error {
	prState := ""
	if doc.Plan.PullRequest != nil {
		prState = string(doc.Plan.PullRequest.State)
	}
	reopenIntent := 0
	if doc.ReopenIntent {
		reopenIntent = 1
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO plans(repo_path,branch,path,hash,generation,pr_state,pr_reopen_intent) VALUES(?,?,?,?,?,?,?) ON CONFLICT(repo_path,branch) DO UPDATE SET path=excluded.path,hash=excluded.hash,generation=excluded.generation,pr_state=CASE WHEN excluded.pr_state='' THEN plans.pr_state ELSE excluded.pr_state END,pr_reopen_intent=excluded.pr_reopen_intent`, repo, doc.Plan.Branch, doc.Path, doc.Hash, doc.Hash, prState, reopenIntent)
	return err
}

func (s *Store) Commit(ctx context.Context, repo string, branch domain.Branch, id domain.CommitID) (domain.ExecutedCommit, bool, error) {
	var c domain.ExecutedCommit
	var cid, sha, tree, parent string
	err := s.db.QueryRowContext(ctx, `SELECT commit_id,commit_sha,tree_sha,parent_sha,fingerprint FROM commits WHERE repo_path=? AND branch=? AND commit_id=?`, repo, branch, id).Scan(&cid, &sha, &tree, &parent, &c.Fingerprint)
	if errors.Is(err, sql.ErrNoRows) {
		return c, false, nil
	}
	c.ID = domain.CommitID(cid)
	c.SHA = domain.CommitSHA(sha)
	c.Tree = domain.TreeSHA(tree)
	c.Parent = domain.CommitSHA(parent)
	return c, err == nil, err
}

func (s *Store) BranchHead(ctx context.Context, repo string, branch domain.Branch) (domain.CommitSHA, bool, error) {
	var sha string
	err := s.db.QueryRowContext(ctx, `SELECT commit_sha FROM commits WHERE repo_path=? AND branch=? ORDER BY rowid DESC LIMIT 1`, repo, branch).Scan(&sha)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	return domain.CommitSHA(sha), err == nil, err
}

func (s *Store) BeginOperation(ctx context.Context, op domain.Operation) (int64, error) {
	res, err := s.db.ExecContext(ctx, `INSERT INTO operations(repo_path,branch,kind,target,expected,planned,phase) VALUES(?,?,?,?,?,?,?)`, op.RepositoryPath, op.Branch, op.Kind, op.Target, op.Expected, op.Planned, domain.OperationIntent)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

func (s *Store) PlanOperation(ctx context.Context, id int64, planned string) error {
	result, err := s.db.ExecContext(ctx, `UPDATE operations SET planned=?,phase=?,updated_at=CURRENT_TIMESTAMP WHERE id=? AND phase IN (?,?)`, planned, domain.OperationRunning, id, domain.OperationIntent, domain.OperationRunning)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return fmt.Errorf("operation %d is not awaiting a plan", id)
	}
	return nil
}

func (s *Store) CompleteCommit(ctx context.Context, opID int64, c domain.ExecutedCommit) error {
	return s.transaction(ctx, func(tx *sql.Tx) error {
		repo, branch, err := verifyOperation(ctx, tx, opID, domain.OperationCommit, string(c.ID), string(c.SHA))
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO commits(repo_path,branch,commit_id,commit_sha,tree_sha,parent_sha,fingerprint) VALUES(?,?,?,?,?,?,?) ON CONFLICT(repo_path,branch,commit_id) DO NOTHING`, repo, branch, c.ID, c.SHA, c.Tree, c.Parent, c.Fingerprint); err != nil {
			return err
		}
		var sha, tree, parent, fingerprint string
		if err = tx.QueryRowContext(ctx, `SELECT commit_sha,tree_sha,parent_sha,fingerprint FROM commits WHERE repo_path=? AND branch=? AND commit_id=?`, repo, branch, c.ID).Scan(&sha, &tree, &parent, &fingerprint); err != nil {
			return err
		}
		if sha != string(c.SHA) || tree != string(c.Tree) || parent != string(c.Parent) || fingerprint != c.Fingerprint {
			return fmt.Errorf("commit identity %s conflicts with persisted state", c.ID)
		}
		return finishOperationTx(ctx, tx, opID)
	})
}

func (s *Store) CompletePush(ctx context.Context, opID int64, remote string, sha domain.CommitSHA) error {
	return s.transaction(ctx, func(tx *sql.Tx) error {
		repo, branch, err := verifyOperation(ctx, tx, opID, domain.OperationPush, remote, string(sha))
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO pushes(repo_path,branch,remote,ref,commit_sha,remote_sha) VALUES(?,?,?,?,?,?) ON CONFLICT(repo_path,branch,remote,ref) DO UPDATE SET commit_sha=excluded.commit_sha,remote_sha=excluded.remote_sha,updated_at=CURRENT_TIMESTAMP`, repo, branch, remote, "refs/heads/"+branch, sha, sha); err != nil {
			return err
		}
		return finishOperationTx(ctx, tx, opID)
	})
}

func (s *Store) CompletePullRequest(ctx context.Context, opID int64, p domain.PullRequestRecord) error {
	return s.transaction(ctx, func(tx *sql.Tx) error {
		var kind string
		if err := tx.QueryRowContext(ctx, `SELECT kind FROM operations WHERE id=?`, opID).Scan(&kind); err != nil {
			return err
		}
		operationKind := domain.OperationKind(kind)
		switch operationKind {
		case domain.OperationPullRequestCreate, domain.OperationPullRequestUpdate, domain.OperationPullRequestClose, domain.OperationPullRequestReopen:
		default:
			return fmt.Errorf("operation %d is not a pull request operation", opID)
		}
		target := string(p.ID)
		if operationKind == domain.OperationPullRequestCreate {
			target = string(p.RepositoryID)
		}
		repo, branch, err := verifyOperation(ctx, tx, opID, operationKind, target, "")
		if err != nil {
			return err
		}
		var oldID string
		queryErr := tx.QueryRowContext(ctx, `SELECT pull_request_id FROM pull_requests WHERE repo_path=? AND branch=?`, repo, branch).Scan(&oldID)
		if queryErr != nil && !errors.Is(queryErr, sql.ErrNoRows) {
			return queryErr
		}
		if queryErr == nil && oldID != string(p.ID) {
			return fmt.Errorf("pull request identity conflicts with persisted branch state")
		}
		if err := upsertPR(ctx, tx, repo, domain.Branch(branch), p); err != nil {
			return err
		}
		if operationKind == domain.OperationPullRequestReopen {
			if _, err := tx.ExecContext(ctx, `UPDATE plans SET pr_reopen_intent=0 WHERE repo_path=? AND branch=?`, repo, branch); err != nil {
				return err
			}
		}
		return finishOperationTx(ctx, tx, opID)
	})
}

func verifyOperation(ctx context.Context, tx *sql.Tx, id int64, wantKind domain.OperationKind, wantTarget, wantPlanned string) (string, string, error) {
	var repo, branch, kind, target, planned, phase string
	err := tx.QueryRowContext(ctx, `SELECT repo_path,branch,kind,target,planned,phase FROM operations WHERE id=?`, id).Scan(&repo, &branch, &kind, &target, &planned, &phase)
	if err != nil {
		return "", "", err
	}
	if domain.OperationKind(kind) != wantKind || target != wantTarget {
		return "", "", fmt.Errorf("operation %d identity does not match completion request", id)
	}
	if phase != string(domain.OperationIntent) && phase != string(domain.OperationRunning) && phase != string(domain.OperationUnknown) {
		return "", "", fmt.Errorf("operation %d is not unresolved", id)
	}
	if wantPlanned != "" && planned != wantPlanned {
		return "", "", fmt.Errorf("operation %d planned value does not match completion", id)
	}
	return repo, branch, nil
}

func finishOperationTx(ctx context.Context, tx *sql.Tx, id int64) error {
	result, err := tx.ExecContext(ctx, `UPDATE operations SET phase=?,error='',updated_at=CURRENT_TIMESTAMP WHERE id=? AND phase IN ('intent','running','unknown')`, domain.OperationSucceeded, id)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return fmt.Errorf("operation %d was not unresolved", id)
	}
	return nil
}

func upsertPR(ctx context.Context, tx *sql.Tx, repo string, branch domain.Branch, p domain.PullRequestRecord) error {
	var existing string
	err := tx.QueryRowContext(ctx, `SELECT pull_request_id FROM pull_requests WHERE repo_path=? AND branch=?`, repo, branch).Scan(&existing)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if err == nil && existing != string(p.ID) {
		return fmt.Errorf("pull request identity changed from %s to %s for branch %s", existing, p.ID, branch)
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO pull_requests(repo_path,branch,repository_id,pull_request_id,number,head_repository_id,head_branch,base_branch,state,is_draft,title,body,head_sha) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?) ON CONFLICT(repo_path,branch) DO UPDATE SET repository_id=excluded.repository_id,pull_request_id=excluded.pull_request_id,number=excluded.number,head_repository_id=excluded.head_repository_id,head_branch=excluded.head_branch,base_branch=excluded.base_branch,state=excluded.state,is_draft=excluded.is_draft,title=excluded.title,body=excluded.body,head_sha=excluded.head_sha,updated_at=CURRENT_TIMESTAMP`, repo, branch, p.RepositoryID, p.ID, p.Number, p.HeadRepositoryID, p.Head, p.Base, p.State, p.IsDraft, p.Title, p.Body, p.HeadSHA)
	return err
}

func (s *Store) transaction(ctx context.Context, fn func(*sql.Tx) error) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	if err = fn(tx); err != nil {
		_ = tx.Rollback()
		return err
	}
	return tx.Commit()
}

func (s *Store) FailOperation(ctx context.Context, id int64, phase domain.OperationPhase, cause error) error {
	if phase != domain.OperationFailed && phase != domain.OperationUnknown {
		return fmt.Errorf("invalid failure phase %q", phase)
	}
	message := ""
	if cause != nil {
		message = cause.Error()
	}
	result, err := s.db.ExecContext(ctx, `UPDATE operations SET phase=?,error=?,updated_at=CURRENT_TIMESTAMP WHERE id=? AND phase IN ('intent','running','unknown')`, phase, message, id)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return fmt.Errorf("operation %d is not unresolved", id)
	}
	return nil
}

func (s *Store) UnresolvedOperation(ctx context.Context, repo string, branch domain.Branch, kind domain.OperationKind) (domain.Operation, bool, error) {
	var o domain.Operation
	var b, k, p string
	err := s.db.QueryRowContext(ctx, `SELECT id,repo_path,branch,kind,target,expected,planned,phase,error FROM operations WHERE repo_path=? AND branch=? AND kind=? AND phase IN ('intent','running','unknown') ORDER BY id DESC LIMIT 1`, repo, branch, kind).Scan(&o.ID, &o.RepositoryPath, &b, &k, &o.Target, &o.Expected, &o.Planned, &p, &o.Error)
	if errors.Is(err, sql.ErrNoRows) {
		return o, false, nil
	}
	o.Branch = domain.Branch(b)
	o.Kind = domain.OperationKind(k)
	o.Phase = domain.OperationPhase(p)
	return o, err == nil, err
}

func (s *Store) PushSHA(ctx context.Context, repo string, branch domain.Branch, remote string) (domain.CommitSHA, bool, error) {
	var sha string
	err := s.db.QueryRowContext(ctx, `SELECT remote_sha FROM pushes WHERE repo_path=? AND branch=? AND remote=? ORDER BY updated_at DESC LIMIT 1`, repo, branch, remote).Scan(&sha)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	return domain.CommitSHA(sha), err == nil, err
}

const selectPullRequest = `SELECT repository_id,pull_request_id,number,head_repository_id,head_branch,base_branch,state,is_draft,title,body,head_sha FROM pull_requests WHERE repo_path=? AND branch=?`

func (s *Store) PullRequest(ctx context.Context, repo string, branch domain.Branch) (domain.PullRequestRecord, bool, error) {
	p, err := scanPR(s.db.QueryRowContext(ctx, selectPullRequest, repo, branch))
	if errors.Is(err, sql.ErrNoRows) {
		return p, false, nil
	}
	return p, err == nil, err
}

type rowScanner interface{ Scan(...any) error }

func scanPR(row rowScanner) (domain.PullRequestRecord, error) {
	var p domain.PullRequestRecord
	var repo, id, headRepo, head, base, sha string
	var draft int
	err := row.Scan(&repo, &id, &p.Number, &headRepo, &head, &base, &p.State, &draft, &p.Title, &p.Body, &sha)
	p.RepositoryID = domain.RepositoryID(repo)
	p.ID = domain.PullRequestID(id)
	p.HeadRepositoryID = domain.RepositoryID(headRepo)
	p.Head = domain.Branch(head)
	p.Base = domain.Branch(base)
	p.IsDraft = draft != 0
	p.HeadSHA = domain.CommitSHA(sha)
	return p, err
}

func (s *Store) SavePullRequestState(ctx context.Context, repo string, branch domain.Branch, p domain.PullRequestRecord) error {
	return s.transaction(ctx, func(tx *sql.Tx) error { return upsertPR(ctx, tx, repo, branch, p) })
}

// RecordPullRequestObservation commits the observed state and its event together.
func (s *Store) RecordPullRequestObservation(ctx context.Context, previous, observed domain.PullRequestRecord, event domain.Event) error {
	return s.transaction(ctx, func(tx *sql.Tx) error {
		current, err := scanPR(tx.QueryRowContext(ctx, selectPullRequest, event.Repository, event.Branch))
		if err != nil {
			return err
		}
		if current == observed {
			return nil
		}
		if current != previous {
			return errors.New("pull request state changed before recording the observation")
		}
		if err := upsertPR(ctx, tx, event.Repository, event.Branch, observed); err != nil {
			return err
		}
		// Include the previous event ID so an identical transition at the same
		// SHA can recur without being discarded during forwarding to the agent.
		_, err = tx.ExecContext(ctx, `
			INSERT INTO events(occurred_at,repository,branch,kind,commit_sha,pull_request_id,pull_request_number,payload)
			VALUES(?,?,?,?,?,?,?,json_set(?, '$.previous_event',
				(SELECT COALESCE(MAX(id), 0) FROM events WHERE repository=? AND branch=? AND kind=?)))`,
			event.Time.UTC().Format(time.RFC3339Nano), event.Repository, event.Branch, event.Kind, event.CommitSHA,
			event.PullRequestID, event.PullRequestNumber, event.Payload, event.Repository, event.Branch, event.Kind)
		return err
	})
}

func (s *Store) AppendEvent(ctx context.Context, e domain.Event) error {
	if e.Repository == "" || e.Branch == "" || e.Kind == "" {
		return fmt.Errorf("event requires repository, branch, and kind")
	}
	at := e.Time
	if at.IsZero() {
		at = time.Now().UTC()
	}
	e.Time = at
	payload := e.Payload
	if payload == "" {
		b, err := json.Marshal(e)
		if err != nil {
			return err
		}
		payload = string(b)
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO events(occurred_at,repository,branch,kind,commit_sha,pull_request_id,pull_request_number,ci_state,payload) VALUES(?,?,?,?,?,?,?,?,?) ON CONFLICT(repository,branch,kind,commit_sha,pull_request_id,ci_state,payload) DO NOTHING`, at.UTC().Format(time.RFC3339Nano), e.Repository, e.Branch, e.Kind, e.CommitSHA, e.PullRequestID, e.PullRequestNumber, e.CIState, payload)
	return err
}

const selectEvents = `SELECT id,occurred_at,repository,branch,kind,commit_sha,pull_request_id,pull_request_number,ci_state,payload FROM events`

func (s *Store) Events(ctx context.Context, repo string, after int64) ([]domain.Event, error) {
	return s.readEvents(ctx, selectEvents+` WHERE repository=? AND id>? ORDER BY id`, repo, after)
}

func (s *Store) EventPage(ctx context.Context, repo string, after int64) ([]domain.Event, bool, error) {
	const pageSize = 100
	events, err := s.readEvents(ctx, selectEvents+` WHERE repository=? AND id>? ORDER BY id LIMIT ?`, repo, after, pageSize+1)
	if len(events) > pageSize {
		return events[:pageSize], true, err
	}
	return events, false, err
}

func (s *Store) LatestRemoteRefs(ctx context.Context, repo string) (map[domain.Branch]domain.Event, error) {
	events, err := s.readEvents(ctx, selectEvents+` WHERE id IN (
		SELECT MAX(id) FROM events WHERE repository=? AND kind IN (?,?) GROUP BY branch
	)`, repo, domain.EventRemoteRef, domain.EventPush)
	if err != nil {
		return nil, err
	}
	latest := make(map[domain.Branch]domain.Event, len(events))
	for _, event := range events {
		latest[event.Branch] = event
	}
	return latest, nil
}

func (s *Store) readEvents(ctx context.Context, query string, args ...any) ([]domain.Event, error) {
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := make([]domain.Event, 0)
	for rows.Next() {
		var e domain.Event
		var at, branch, kind, sha, prid string
		err = rows.Scan(&e.ID, &at, &e.Repository, &branch, &kind, &sha, &prid, &e.PullRequestNumber, &e.CIState, &e.Payload)
		if err != nil {
			return nil, err
		}
		e.Time, err = time.Parse(time.RFC3339Nano, at)
		if err != nil {
			return nil, err
		}
		e.Branch = domain.Branch(branch)
		e.Kind = domain.EventKind(kind)
		e.CommitSHA = domain.CommitSHA(sha)
		e.PullRequestID = domain.PullRequestID(prid)
		out = append(out, e)
	}
	return out, rows.Err()
}

func (s *Store) Status(ctx context.Context, repo string) (domain.RepositoryStatus, error) {
	status := domain.RepositoryStatus{Repository: repo, Plans: []domain.PlanStatus{}}
	rows, err := s.db.QueryContext(ctx, `SELECT branch FROM plans WHERE repo_path=? ORDER BY branch`, repo)
	if err != nil {
		return status, err
	}
	branches := []domain.Branch{}
	for rows.Next() {
		var b string
		if err = rows.Scan(&b); err != nil {
			_ = rows.Close()
			return status, err
		}
		branches = append(branches, domain.Branch(b))
	}
	if err = rows.Err(); err != nil {
		_ = rows.Close()
		return status, err
	}
	if err = rows.Close(); err != nil {
		return status, err
	}
	for _, branch := range branches {
		ps := domain.PlanStatus{Branch: branch, Commits: []domain.CommitStatus{}}
		if head, ok, e := s.BranchHead(ctx, repo, branch); e != nil {
			return status, e
		} else if ok {
			ps.Ref = head
		}
		cs, e := s.db.QueryContext(ctx, `SELECT commit_id,commit_sha FROM commits WHERE repo_path=? AND branch=? ORDER BY rowid`, repo, branch)
		if e != nil {
			return status, e
		}
		for cs.Next() {
			var id, sha string
			if e = cs.Scan(&id, &sha); e != nil {
				_ = cs.Close()
				return status, e
			}
			ps.Commits = append(ps.Commits, domain.CommitStatus{ID: domain.CommitID(id), SHA: domain.CommitSHA(sha), State: domain.CommitReady})
		}
		if e = cs.Err(); e != nil {
			_ = cs.Close()
			return status, e
		}
		if e = cs.Close(); e != nil {
			return status, e
		}
		status.Plans = append(status.Plans, ps)
	}
	ops, err := s.db.QueryContext(ctx, `SELECT id,repo_path,branch,kind,target,expected,planned,phase,error FROM operations WHERE repo_path=? AND phase IN ('intent','running','unknown') ORDER BY id`, repo)
	if err != nil {
		return status, err
	}
	for ops.Next() {
		var op domain.Operation
		var branch, kind, phase string
		if err = ops.Scan(&op.ID, &op.RepositoryPath, &branch, &kind, &op.Target, &op.Expected, &op.Planned, &phase, &op.Error); err != nil {
			_ = ops.Close()
			return status, err
		}
		op.Branch = domain.Branch(branch)
		op.Kind = domain.OperationKind(kind)
		op.Phase = domain.OperationPhase(phase)
		status.Unresolved = append(status.Unresolved, op)
	}
	if err = ops.Err(); err != nil {
		_ = ops.Close()
		return status, err
	}
	if err = ops.Close(); err != nil {
		return status, err
	}
	return status, nil
}
