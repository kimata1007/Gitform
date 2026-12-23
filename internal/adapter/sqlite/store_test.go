package sqlite

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/kimata1007/gitform/internal/application"
	"github.com/kimata1007/gitform/internal/domain"
)

func TestOpenMigratesPrivateDatabase(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "state", "state.db")
	s, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("database mode=%o, want 600", info.Mode().Perm())
	}
	var version int
	if err := s.db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
		t.Fatal(err)
	}
	if version != currentSchemaVersion {
		t.Fatalf("schema version=%d, want %d", version, currentSchemaVersion)
	}
}

func TestCompleteCommitIsAtomicWithOperation(t *testing.T) {
	ctx := context.Background()
	s, err := Open(ctx, filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	if err = s.RegisterRepository(ctx, domain.Repository{Path: "/repo", CommonDir: "/repo/.git"}); err != nil {
		t.Fatal(err)
	}
	id, err := s.BeginOperation(ctx, domain.Operation{RepositoryPath: "/repo", Branch: "feature", Kind: domain.OperationCommit, Target: "change"})
	if err != nil {
		t.Fatal(err)
	}
	if err = s.PlanOperation(ctx, id, "abc123"); err != nil {
		t.Fatal(err)
	}
	commit := domain.ExecutedCommit{ID: "change", SHA: "abc123", Tree: "tree123", Fingerprint: "fp"}
	if err = s.CompleteCommit(ctx, id, commit); err != nil {
		t.Fatal(err)
	}
	got, found, err := s.Commit(ctx, "/repo", "feature", "change")
	if err != nil || !found || got.SHA != commit.SHA {
		t.Fatalf("Commit()=(%+v,%v,%v)", got, found, err)
	}
	var phase string
	if err = s.db.QueryRowContext(ctx, "SELECT phase FROM operations WHERE id=?", id).Scan(&phase); err != nil {
		t.Fatal(err)
	}
	if phase != string(domain.OperationSucceeded) {
		t.Fatalf("operation phase=%q", phase)
	}
}

func TestCompleteCommitMismatchRollsBackIdentityAndCompletion(t *testing.T) {
	ctx := context.Background()
	s, err := Open(ctx, filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	id, err := s.BeginOperation(ctx, domain.Operation{RepositoryPath: "/repo", Branch: "feature", Kind: domain.OperationCommit, Target: "change"})
	if err != nil {
		t.Fatal(err)
	}
	if err = s.PlanOperation(ctx, id, "planned-sha"); err != nil {
		t.Fatal(err)
	}
	if err = s.CompleteCommit(ctx, id, domain.ExecutedCommit{ID: "change", SHA: "other-sha", Tree: "tree", Fingerprint: "fp"}); err == nil {
		t.Fatal("completion accepted a commit SHA different from the durable plan")
	}
	var commits int
	var phase string
	if err = s.db.QueryRowContext(ctx, `SELECT count(*) FROM commits WHERE repo_path='/repo'`).Scan(&commits); err != nil {
		t.Fatal(err)
	}
	if err = s.db.QueryRowContext(ctx, `SELECT phase FROM operations WHERE id=?`, id).Scan(&phase); err != nil {
		t.Fatal(err)
	}
	if commits != 0 || phase != string(domain.OperationRunning) {
		t.Fatalf("rollback state: commits=%d phase=%s", commits, phase)
	}
}

func TestMigrationErrorIsReturned(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "state.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.ExecContext(ctx, "PRAGMA user_version=999"); err != nil {
		t.Fatal(err)
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	_, err = Open(ctx, path)
	if err == nil {
		t.Fatalf("Open() error=%v, want unsupported schema error", err)
	}
}

func TestLegacyDatabaseMigrationPreservesCommitAndPR(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "old.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	legacy := []string{
		`CREATE TABLE repositories(path TEXT PRIMARY KEY,common_dir TEXT NOT NULL,registered_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP)`,
		`CREATE TABLE plans(repo TEXT NOT NULL,branch TEXT NOT NULL,path TEXT NOT NULL,hash TEXT NOT NULL,generation TEXT NOT NULL,pr_state TEXT NOT NULL DEFAULT '',PRIMARY KEY(repo,branch))`,
		`CREATE TABLE commits(repo TEXT NOT NULL,branch TEXT NOT NULL,id TEXT NOT NULL,sha TEXT NOT NULL,tree TEXT NOT NULL,parent TEXT NOT NULL,fingerprint TEXT NOT NULL,PRIMARY KEY(repo,branch,id))`,
		`CREATE TABLE pushes(repo TEXT NOT NULL,branch TEXT NOT NULL,remote TEXT NOT NULL,sha TEXT NOT NULL,remote_sha TEXT NOT NULL DEFAULT '',PRIMARY KEY(repo,branch,remote))`,
		`CREATE TABLE pull_requests(repo TEXT NOT NULL,branch TEXT NOT NULL,repo_id TEXT NOT NULL DEFAULT '',pr_id TEXT NOT NULL DEFAULT '',number INTEGER NOT NULL DEFAULT 0,head TEXT NOT NULL,base TEXT NOT NULL,state TEXT NOT NULL,PRIMARY KEY(repo,branch))`,
		`CREATE TABLE operations(id INTEGER PRIMARY KEY AUTOINCREMENT,repo TEXT NOT NULL,branch TEXT NOT NULL,kind TEXT NOT NULL,target TEXT NOT NULL,expected TEXT NOT NULL,planned TEXT NOT NULL DEFAULT '',phase TEXT NOT NULL,error TEXT NOT NULL DEFAULT '',created_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP,updated_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP)`,
		`CREATE TABLE events(id INTEGER PRIMARY KEY AUTOINCREMENT,repo TEXT NOT NULL,branch TEXT NOT NULL,kind TEXT NOT NULL,sha TEXT NOT NULL DEFAULT '',payload TEXT NOT NULL,created_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP)`,
		`INSERT INTO repositories(path,common_dir) VALUES('/repo','/repo/.git')`,
		`INSERT INTO plans(repo,branch,path,hash,generation,pr_state) VALUES('/repo','feature','/repo/.gitform/feature.yaml','hash','hash','open')`,
		`INSERT INTO commits(repo,branch,id,sha,tree,parent,fingerprint) VALUES('/repo','feature','one','commitsha','treesha','','fingerprint')`,
		`INSERT INTO pull_requests(repo,branch,repo_id,pr_id,number,head,base,state) VALUES('/repo','feature','99','PR_node',3,'feature','main','open')`,
	}
	for _, q := range legacy {
		if _, err = db.ExecContext(ctx, q); err != nil {
			t.Fatalf("legacy setup %q: %v", q, err)
		}
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	s, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	commit, found, err := s.Commit(ctx, "/repo", "feature", "one")
	if err != nil || !found || commit.SHA != "commitsha" {
		t.Fatalf("commit after migration=(%+v,%v,%v)", commit, found, err)
	}
	pr, found, err := s.PullRequest(ctx, "/repo", "feature")
	if err != nil || !found || pr.ID != "PR_node" || pr.Number != 3 {
		t.Fatalf("PR after migration=(%+v,%v,%v)", pr, found, err)
	}
}

func TestCompleteReopenConsumesIntentAtomically(t *testing.T) {
	ctx := context.Background()
	s, err := Open(ctx, filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	const key = "42"
	const branch = "feature"
	doc := application.PlanDocument{Plan: domain.Plan{Branch: branch, PullRequest: &domain.PullRequest{State: domain.PROpen}}, ReopenIntent: true}
	if err := s.SavePlan(ctx, key, doc); err != nil {
		t.Fatal(err)
	}
	pr := domain.PullRequestRecord{RepositoryID: key, HeadRepositoryID: key, Head: branch, Base: "main", ID: "PR_1", Number: 1, State: "open"}
	id, err := s.BeginOperation(ctx, domain.Operation{
		RepositoryPath: key, Branch: branch, Kind: domain.OperationPullRequestReopen, Target: string(pr.ID), Expected: "closed",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.PlanOperation(ctx, id, "open"); err != nil {
		t.Fatal(err)
	}
	if err := s.CompletePullRequest(ctx, id, pr); err != nil {
		t.Fatal(err)
	}
	intent, err := s.PullRequestReopenIntent(ctx, key, branch)
	if err != nil || intent {
		t.Fatalf("reopen intent after completion = %t, err = %v", intent, err)
	}
}

func TestRecordPullRequestObservationRollsBackWhenEventInsertFails(t *testing.T) {
	ctx := t.Context()
	store, err := Open(ctx, filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	previous := domain.PullRequestRecord{ID: "PR_1", Number: 1, RepositoryID: "42", HeadRepositoryID: "42", Head: "feature", Base: "main", State: "open"}
	if err := store.SavePullRequestState(ctx, "42", "feature", previous); err != nil {
		t.Fatal(err)
	}
	observed := previous
	observed.State = "closed"
	event := domain.Event{Repository: "42", Branch: "feature", Kind: domain.EventPullRequest, PullRequestID: "PR_1", Payload: "{invalid JSON"}
	if err := store.RecordPullRequestObservation(ctx, previous, observed, event); err == nil {
		t.Fatal("accepted invalid event payload")
	}
	persisted, found, err := store.PullRequest(ctx, "42", "feature")
	if err != nil || !found || persisted != previous {
		t.Fatalf("PR observation was not rolled back: record=%+v found=%t err=%v", persisted, found, err)
	}
}

func TestEventPageUsesExclusiveCursorAndReportsRemainingRows(t *testing.T) {
	ctx := t.Context()
	store, err := Open(ctx, filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	for i := range 101 {
		event := domain.Event{Repository: "42", Branch: "feature", Kind: domain.EventPush, CommitSHA: domain.CommitSHA(strconv.Itoa(i))}
		if err := store.AppendEvent(ctx, event); err != nil {
			t.Fatal(err)
		}
	}
	first, more, err := store.EventPage(ctx, "42", 0)
	if err != nil || !more || len(first) != 100 {
		t.Fatalf("first page: len=%d more=%t err=%v", len(first), more, err)
	}
	last, more, err := store.EventPage(ctx, "42", first[len(first)-1].ID)
	if err != nil || more || len(last) != 1 || last[0].CommitSHA != "100" {
		t.Fatalf("last page: events=%+v more=%t err=%v", last, more, err)
	}
	latest, err := store.LatestRemoteRefs(ctx, "42")
	if err != nil || latest["feature"].ID != last[0].ID {
		t.Fatalf("latest remote refs=%+v err=%v", latest, err)
	}
}
