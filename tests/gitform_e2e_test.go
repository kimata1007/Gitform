package tests

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/kimata1007/gitform/internal/adapter/filesystem"
	gitadapter "github.com/kimata1007/gitform/internal/adapter/git"
	"github.com/kimata1007/gitform/internal/adapter/sqlite"
	"github.com/kimata1007/gitform/internal/application"
	"github.com/kimata1007/gitform/internal/application/apply"
	"github.com/kimata1007/gitform/internal/application/monitor"
	"github.com/kimata1007/gitform/internal/application/reconcile"
	"github.com/kimata1007/gitform/internal/domain"
)

type e2eGitHub struct {
	mu                 sync.Mutex
	requestID          domain.RepositoryID
	pr                 *domain.PullRequestRecord
	headSHA            domain.CommitSHA
	createCall         int
	listCalls          int
	loseCreateResponse bool
}

type e2eStore struct {
	application.StateStore
	loseCommitEvent bool
}

func (s *e2eStore) AppendEvent(ctx context.Context, event domain.Event) error {
	if s.loseCommitEvent && event.Kind == domain.EventCommit {
		s.loseCommitEvent = false
		return errors.New("simulated stop before commit identity persistence")
	}
	return s.StateStore.AppendEvent(ctx, event)
}

type e2eGit struct {
	application.Git
	mu                    sync.Mutex
	loseRefUpdateResponse bool
	losePushResponse      bool
}

func (g *e2eGit) Open(ctx context.Context, path string) (application.GitRepository, error) {
	repo, err := g.Git.Open(ctx, path)
	if err != nil {
		return nil, err
	}
	return &e2eGitRepository{GitRepository: repo, owner: g}, nil
}

type e2eGitRepository struct {
	application.GitRepository
	owner *e2eGit
}

func (r *e2eGitRepository) UpdateRef(ctx context.Context, branch domain.Branch, commit domain.DraftCommit) error {
	if err := r.GitRepository.UpdateRef(ctx, branch, commit); err != nil {
		return err
	}
	r.owner.mu.Lock()
	lose := r.owner.loseRefUpdateResponse
	r.owner.loseRefUpdateResponse = false
	r.owner.mu.Unlock()
	if lose {
		return errors.New("simulated lost ref update response")
	}
	return nil
}

func (r *e2eGitRepository) Push(ctx context.Context, remote string, branch domain.Branch, sha domain.CommitSHA) error {
	if err := r.GitRepository.Push(ctx, remote, branch, sha); err != nil {
		return err
	}
	r.owner.mu.Lock()
	lose := r.owner.losePushResponse
	r.owner.losePushResponse = false
	r.owner.mu.Unlock()
	if lose {
		return errors.New("simulated lost push response")
	}
	return nil
}

func (g *e2eGitHub) RepositoryID(context.Context, string) (domain.RepositoryID, error) {
	return g.requestID, nil
}

func (g *e2eGitHub) FindPullRequests(_ context.Context, id domain.RepositoryID, head, base domain.Branch) ([]domain.PullRequestRecord, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.listCalls++
	if g.pr == nil || g.pr.RepositoryID != id || g.pr.Head != head || g.pr.Base != base {
		return nil, nil
	}
	return []domain.PullRequestRecord{*g.pr}, nil
}

func (g *e2eGitHub) GetPullRequest(_ context.Context, id domain.RepositoryID, prID domain.PullRequestID, _ int) (domain.PullRequestRecord, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.pr == nil || g.pr.RepositoryID != id || g.pr.ID != prID {
		return domain.PullRequestRecord{}, fmt.Errorf("pull request not found")
	}
	return *g.pr, nil
}

func (g *e2eGitHub) CreatePullRequest(_ context.Context, id domain.RepositoryID, head, base domain.Branch, title, body string, draft bool) (domain.PullRequestRecord, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.createCall++
	g.pr = &domain.PullRequestRecord{RepositoryID: id, ID: "PR_e2e", Number: 1, HeadRepositoryID: id, Head: head, Base: base, State: "open", IsDraft: draft, Title: title, Body: body, HeadSHA: g.headSHA}
	lose := g.loseCreateResponse
	g.loseCreateResponse = false
	if lose {
		return *g.pr, errors.New("simulated lost PR creation response")
	}
	return *g.pr, nil
}

func (g *e2eGitHub) UpdatePullRequest(_ context.Context, _ domain.RepositoryID, current domain.PullRequestRecord, title, body string) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	current.Title, current.Body = title, body
	g.pr = &current
	return nil
}

func (g *e2eGitHub) SetDraft(_ context.Context, _ domain.RepositoryID, current domain.PullRequestRecord, draft bool) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	current.IsDraft = draft
	g.pr = &current
	return nil
}

func (g *e2eGitHub) ClosePullRequest(_ context.Context, _ domain.RepositoryID, current domain.PullRequestRecord) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	current.State = "closed"
	g.pr = &current
	return nil
}

func (g *e2eGitHub) ReopenPullRequest(_ context.Context, _ domain.RepositoryID, current domain.PullRequestRecord) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	current.State = "open"
	g.pr = &current
	return nil
}

func (*e2eGitHub) ObservePullRequest(context.Context, domain.RepositoryID, domain.PullRequestRecord) ([]domain.Event, error) {
	return nil, nil
}

func TestCommitPushAndPRReconcileIsIdempotent(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	repoPath := filepath.Join(root, "work")
	remotePath := filepath.Join(root, "remote.git")
	runGit(t, root, "init", "--bare", "--quiet", remotePath)
	runGit(t, root, "init", "--quiet", "--initial-branch=main", repoPath)
	runGit(t, repoPath, "config", "user.name", "Gitform test")
	runGit(t, repoPath, "config", "user.email", "gitform-test@example.invalid")
	if err := os.WriteFile(filepath.Join(repoPath, "base.txt"), []byte("base\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runGit(t, repoPath, "add", "base.txt")
	runGit(t, repoPath, "commit", "--quiet", "-m", "base")
	runGit(t, repoPath, "remote", "add", "origin", remotePath)
	runGit(t, repoPath, "push", "--quiet", "origin", "main")
	if err := os.WriteFile(filepath.Join(repoPath, "new.txt"), []byte("managed\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	planDir := filepath.Join(repoPath, ".gitform")
	if err := os.Mkdir(planDir, 0o700); err != nil {
		t.Fatal(err)
	}
	plan := "version: 1\nbranch: feature/e2e\ncommits:\n  - id: add-managed-file\n    state: ready\n    message: 'feat: add managed file'\n    files:\n      - new.txt\npush:\n  state: ready\n  remote: origin\npr:\n  state: open\n  title: E2E pull request\n  base: main\n  body: Created by the integration test.\n"
	if err := os.WriteFile(filepath.Join(planDir, "feature.yaml"), []byte(plan), 0o600); err != nil {
		t.Fatal(err)
	}
	store, err := sqlite.Open(ctx, filepath.Join(root, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = store.Close() }()
	git := gitadapter.Adapter{}
	repo, err := git.Open(ctx, repoPath)
	if err != nil {
		t.Fatal(err)
	}
	if err = store.RegisterRepository(ctx, domain.Repository{Path: repo.RootPath(), CommonDir: repo.CommonDirPath()}); err != nil {
		t.Fatal(err)
	}
	github := &e2eGitHub{requestID: "repo-42"}
	files := filesystem.Adapter{}
	serviceStore := &e2eStore{StateStore: store, loseCommitEvent: true}
	gitWithLostResponses := &e2eGit{Git: git, loseRefUpdateResponse: true, losePushResponse: true}
	github.loseCreateResponse = true
	engine := &apply.Engine{Files: files, GitHub: github, Store: serviceStore}
	service := &reconcile.Service{Apply: engine, Monitor: &monitor.Service{GitHub: github, Store: serviceStore}, Files: files, Git: gitWithLostResponses, GitHub: github, Store: serviceStore}

	if err = service.ReconcileRepository(ctx, repoPath); err == nil || !strings.Contains(err.Error(), "simulated stop") {
		t.Fatalf("first pass error=%v, want commit persistence fault", err)
	}
	// Reobserve the ref from the durable planned SHA, record the commit, and
	// continue one external operation per pass.
	if err = service.ReconcileRepository(ctx, repoPath); err != nil {
		t.Fatal(err)
	}
	commit, found, err := store.Commit(ctx, repo.RootPath(), "feature/e2e", "add-managed-file")
	if err != nil || !found {
		t.Fatalf("commit was not recorded: found=%t err=%v", found, err)
	}
	github.headSHA = commit.SHA
	if err = service.ReconcileRepository(ctx, repoPath); err != nil {
		t.Fatal(err)
	}
	remoteSHA, exists, err := repo.RemoteSHA(ctx, "origin", "feature/e2e")
	if err != nil || !exists || remoteSHA != commit.SHA {
		t.Fatalf("remote head=(%s,%t,%v), want %s", remoteSHA, exists, err, commit.SHA)
	}
	if err = service.ReconcileRepository(ctx, repoPath); err != nil {
		t.Fatal(err)
	}
	for range 100 {
		if err = service.ReconcileRepository(ctx, repoPath); err != nil {
			t.Fatal(err)
		}
	}
	github.mu.Lock()
	github.pr.State = "closed" // A human closes the PR outside Gitform.
	github.mu.Unlock()
	plan = strings.Replace(plan, "state: open\n  title: E2E pull request", "state: closed\n  title: E2E pull request", 1)
	if err = os.WriteFile(filepath.Join(planDir, "feature.yaml"), []byte(plan), 0o600); err != nil {
		t.Fatal(err)
	}
	if err = service.ReconcileRepository(ctx, repoPath); err != nil {
		t.Fatal(err)
	}
	secondPlan := "  - id: add-second-managed-file\n    state: ready\n    message: 'feat: add second managed file'\n    files:\n      - second.txt\n"
	plan = strings.Replace(plan, "state: closed\n  title: E2E pull request", "state: open\n  title: E2E pull request", 1)
	plan = strings.Replace(plan, "      - new.txt\npush:", "      - new.txt\n"+secondPlan+"push:", 1)
	if err = os.WriteFile(filepath.Join(repoPath, "second.txt"), []byte("second managed\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(planDir, "feature.yaml"), []byte(plan), 0o600); err != nil {
		t.Fatal(err)
	}
	beforeStatus := runGit(t, repoPath, "status", "--porcelain", "--untracked-files=all")
	beforeIndex := runGit(t, repoPath, "ls-files", "--stage")
	if err = service.ReconcileRepository(ctx, repoPath); err != nil {
		t.Fatal(err)
	}
	secondCommit, found, err := store.Commit(ctx, repo.RootPath(), "feature/e2e", "add-second-managed-file")
	if err != nil || !found {
		t.Fatalf("second commit was not recorded: found=%t err=%v", found, err)
	}
	intent, err := store.PullRequestReopenIntent(ctx, repo.RootPath(), "feature/e2e")
	if err != nil || !intent {
		t.Fatalf("reopen intent after commit=(%t,%v), want persisted", intent, err)
	}
	if err = service.ReconcileRepository(ctx, repoPath); err != nil { // Push the new commit before reopening.
		t.Fatal(err)
	}
	github.mu.Lock()
	github.pr.HeadSHA = secondCommit.SHA
	github.mu.Unlock()
	if err = service.ReconcileRepository(ctx, repoPath); err != nil {
		t.Fatal(err)
	}
	github.mu.Lock()
	reopened := github.pr.State == "open"
	github.mu.Unlock()
	intent, err = store.PullRequestReopenIntent(ctx, repo.RootPath(), "feature/e2e")
	if err != nil || intent || !reopened {
		t.Fatalf("reopen completion: state-open=%t intent=%t err=%v", reopened, intent, err)
	}
	github.mu.Lock()
	createCalls := github.createCall
	github.mu.Unlock()
	if createCalls != 1 {
		t.Fatalf("PR create called %d times, want 1", createCalls)
	}
	pr, found, err := store.PullRequest(ctx, repo.RootPath(), "feature/e2e")
	if err != nil || !found || pr.HeadSHA != secondCommit.SHA {
		t.Fatalf("stored PR head=(%+v,%t,%v), want commit %s", pr, found, err, secondCommit.SHA)
	}
	branchCommits := runGit(t, repoPath, "rev-list", "--count", "refs/heads/feature/e2e")
	if branchCommits != "3" {
		t.Fatalf("managed branch has %s commits, want base plus two declared commits", branchCommits)
	}
	if got := runGit(t, repoPath, "status", "--porcelain", "--untracked-files=all"); got != beforeStatus {
		t.Fatalf("worktree status changed: before=%q after=%q", beforeStatus, got)
	}
	if got := runGit(t, repoPath, "ls-files", "--stage"); got != beforeIndex {
		t.Fatalf("normal index changed: before=%q after=%q", beforeIndex, got)
	}
	status, err := store.Status(ctx, repo.RootPath())
	if err != nil {
		t.Fatal(err)
	}
	if len(status.Unresolved) != 0 {
		t.Fatalf("unresolved operations remain: %+v", status.Unresolved)
	}
	events, err := store.Events(ctx, repo.RootPath(), 0)
	if err != nil {
		t.Fatal(err)
	}
	seen := map[domain.EventKind]bool{}
	for _, event := range events {
		seen[event.Kind] = true
	}
	for _, kind := range []domain.EventKind{domain.EventCommit, domain.EventPush, domain.EventPullRequest} {
		if !seen[kind] {
			t.Errorf("missing persisted %s event", kind)
		}
	}
}

func runGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.CommandContext(context.Background(), "git", args...)
	cmd.Dir = dir
	output, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, output)
	}
	return strings.TrimSpace(string(output))
}

type splitController struct {
	service *reconcile.Service
	remote  string
}

func (c splitController) Check(ctx context.Context, _ domain.Repository, doc application.PlanDocument, prior *domain.PullRequestIdentity) (domain.RepositoryID, error) {
	repo, cleanup, err := gitadapter.ReceivePack(ctx, nil, c.remote, "", nil)
	if err != nil {
		return "", err
	}
	key := string(c.serviceID())
	if prior != nil {
		if err := c.service.AdoptPullRequest(ctx, key, c.serviceID(), doc.Plan.Branch, *prior); err != nil {
			return c.serviceID(), errors.Join(err, cleanup())
		}
	}
	return c.serviceID(), errors.Join(c.service.CheckRemote(ctx, repo, key, c.serviceID(), doc), cleanup())
}

func (c splitController) Apply(ctx context.Context, _ domain.Repository, doc application.PlanDocument, head domain.CommitSHA, local application.GitRepository) error {
	var pack []byte
	if head != "" && doc.Plan.Push != nil && doc.Plan.Push.State == domain.PushReady {
		var err error
		pack, err = gitadapter.ExportPack(ctx, local, head, 1<<20)
		if err != nil {
			return err
		}
	} else {
		head = ""
	}
	repo, cleanup, err := gitadapter.ReceivePack(ctx, nil, c.remote, head, pack)
	if err != nil {
		return err
	}
	key := string(c.serviceID())
	return errors.Join(c.service.ApplyRemote(ctx, repo, key, c.serviceID(), doc), cleanup())
}

func (splitController) serviceID() domain.RepositoryID {
	return "42"
}

func TestSplitReconciliationUsesSeparateStoresAndPausesOnClosedPR(t *testing.T) {
	ctx := context.Background()
	localRoot := t.TempDir()
	remoteRoot := t.TempDir()
	remote := filepath.Join(remoteRoot, "github.git")
	runGit(t, remoteRoot, "init", "--bare", "--quiet", remote)
	runGit(t, localRoot, "init", "--quiet", "--initial-branch=main")
	runGit(t, localRoot, "config", "user.name", "Gitform test")
	runGit(t, localRoot, "config", "user.email", "gitform-test@example.invalid")
	runGit(t, localRoot, "commit", "--allow-empty", "-m", "base")
	runGit(t, localRoot, "remote", "add", "origin", remote)

	createStore := func(path string) *sqlite.Store {
		t.Helper()
		store, err := sqlite.Open(ctx, path)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if err := store.Close(); err != nil {
				t.Error(err)
			}
		})
		return store
	}
	localStore := createStore(filepath.Join(t.TempDir(), "local.db"))
	remoteStore := createStore(filepath.Join(remoteRoot, "remote.db"))
	git := gitadapter.Adapter{}
	repo, err := git.Open(ctx, localRoot)
	if err != nil {
		t.Fatal(err)
	}
	if err := localStore.RegisterRepository(ctx, domain.Repository{Path: repo.RootPath(), CommonDir: repo.CommonDirPath()}); err != nil {
		t.Fatal(err)
	}
	files := filesystem.Adapter{}
	github := &e2eGitHub{requestID: "42", loseCreateResponse: true}
	remoteService := &reconcile.Service{
		Apply:   &apply.Engine{GitHub: github, Store: remoteStore},
		Monitor: &monitor.Service{GitHub: github, Store: remoteStore},
		GitHub:  github, Store: remoteStore, RemoteOnly: true,
	}
	localService := &reconcile.Service{
		Apply: &apply.Engine{Files: files, Store: localStore},
		Files: files, Git: git, Store: localStore,
		Controller: splitController{service: remoteService, remote: remote},
	}

	if err := os.Mkdir(filepath.Join(localRoot, ".gitform"), 0o700); err != nil {
		t.Fatal(err)
	}
	write := func(path, content string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(localRoot, path), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	runGit(t, localRoot, "branch", "push-only")
	write(".gitform/push-only.yaml", "version: 1\nbranch: push-only\npush:\n  state: ready\n  remote: origin\n")
	if err := localService.ReconcileRepository(ctx, localRoot); err != nil {
		t.Fatal(err)
	}
	if got, want := runGit(t, remote, "rev-parse", "refs/heads/push-only"), runGit(t, localRoot, "rev-parse", "refs/heads/push-only"); got != want {
		t.Fatalf("push-only tip = %s, want %s", got, want)
	}
	if err := os.Remove(filepath.Join(localRoot, ".gitform", "push-only.yaml")); err != nil {
		t.Fatal(err)
	}
	write("first", "first")
	write("second", "second")
	plan := "version: 1\nbranch: feature\ncommits:\n  - id: first\n    state: ready\n    message: first\n    files: [first]\n  - id: second\n    state: pending\n    message: second\n    files: [second]\npush:\n  state: ready\n  remote: origin\n"
	const pr = "pr:\n  state: open\n  title: Feature\n  base: main\n"
	write(".gitform/feature.yaml", plan+pr)
	if err := localService.ReconcileRepository(ctx, localRoot); err != nil {
		t.Fatal(err)
	}
	commit, found, err := localStore.Commit(ctx, repo.RootPath(), "feature", "first")
	if err != nil || !found {
		t.Fatalf("local commit: found=%t err=%v", found, err)
	}
	if got := runGit(t, remote, "rev-parse", "refs/heads/feature"); got != string(commit.SHA) {
		t.Fatalf("remote tip = %s, want %s", got, commit.SHA)
	}
	github.headSHA = commit.SHA
	for range 2 {
		if err := localService.ReconcileRepository(ctx, localRoot); err != nil {
			t.Fatal(err)
		}
	}
	if github.createCall != 1 {
		t.Fatalf("create calls=%d, want 1 after lost response", github.createCall)
	}
	github.pr.State = "closed"
	write(".gitform/feature.yaml", strings.Replace(plan, "state: pending", "state: ready", 1))
	if err := localService.ReconcileRepository(ctx, localRoot); err == nil || !strings.Contains(err.Error(), "closed pull request") {
		t.Fatalf("missing controller stop condition: %v", err)
	}
	if head, found, err := repo.Ref(ctx, "feature"); err != nil || !found || head != commit.SHA {
		t.Fatalf("local head changed after closure: %s %t %v", head, found, err)
	}
	if _, found, err := localStore.PullRequest(ctx, repo.RootPath(), "feature"); err != nil || found {
		t.Fatalf("PR should live only in remote store: found=%t err=%v", found, err)
	}
}

func TestControllerAdoptsLegacyClosedPRWithRemovedDeclaration(t *testing.T) {
	ctx := context.Background()
	store, err := sqlite.Open(ctx, filepath.Join(t.TempDir(), "controller.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	github := &e2eGitHub{requestID: "42", pr: &domain.PullRequestRecord{
		RepositoryID: "42", HeadRepositoryID: "42", ID: "PR_existing", Number: 7,
		Base: "main", Head: "feature", State: "closed",
	}}
	service := &reconcile.Service{
		GitHub: github, Store: store, RemoteOnly: true,
		Monitor: &monitor.Service{GitHub: github, Store: store},
	}
	prior := domain.PullRequestIdentity{ID: "PR_existing", Number: 7, Base: "main"}
	if err := service.AdoptPullRequest(ctx, "42", "42", "different-feature", prior); err == nil {
		t.Fatal("controller adopted a pull request for another branch")
	}
	if err := service.AdoptPullRequest(ctx, "42", "42", "feature", prior); err != nil {
		t.Fatal(err)
	}
	doc := application.PlanDocument{Plan: domain.Plan{Branch: "feature"}}
	if err := service.CheckRemote(ctx, nil, "42", "42", doc); err == nil || !strings.Contains(err.Error(), "closed pull request") {
		t.Fatalf("legacy closure did not block writes: %v", err)
	}
}

func TestControllerDoesNotRetryUncertainCreateAfterRestart(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "controller.db")
	store, err := sqlite.Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	id, err := store.BeginOperation(ctx, domain.Operation{
		Kind: domain.OperationPullRequestCreate, RepositoryPath: "42",
		Branch: "feature", Target: "42", Expected: "feature:main",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.PlanOperation(ctx, id, "Feature"); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	store, err = sqlite.Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	github := &e2eGitHub{requestID: "42"}
	service := &reconcile.Service{
		Apply:  &apply.Engine{GitHub: github, Store: store},
		GitHub: github, Store: store, RemoteOnly: true,
	}
	doc := application.PlanDocument{Plan: domain.Plan{
		Branch: "feature", PullRequest: &domain.PullRequest{State: domain.PROpen, Base: "main", Title: "Feature"},
	}}
	for range 2 {
		if err := service.CheckRemote(ctx, nil, "42", "42", doc); err == nil || !strings.Contains(err.Error(), "unresolved") {
			t.Fatalf("uncertain create did not block: %v", err)
		}
	}
	op, found, err := store.UnresolvedOperation(ctx, "42", "feature", domain.OperationPullRequestCreate)
	if err != nil || !found || op.Phase != domain.OperationUnknown || github.createCall != 0 {
		t.Fatalf("recovery: operation=%+v found=%t createCalls=%d err=%v", op, found, github.createCall, err)
	}
}

func TestRecoveredReopenDoesNotAuthorizeAnotherReopen(t *testing.T) {
	ctx := t.Context()
	store, err := sqlite.Open(ctx, filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	pr := domain.PullRequestRecord{RepositoryID: "42", HeadRepositoryID: "42", ID: "PR_1", Number: 1, Head: "feature", Base: "main", State: "open"}
	github := &e2eGitHub{requestID: "42", pr: &pr}
	service := &reconcile.Service{
		GitHub: github, Store: store, RemoteOnly: true,
		Apply:   &apply.Engine{GitHub: github, Store: store},
		Monitor: &monitor.Service{GitHub: github, Store: store},
	}
	doc := application.PlanDocument{Plan: domain.Plan{Branch: "feature", PullRequest: &domain.PullRequest{State: domain.PROpen, Base: "main", Title: "Feature"}}, ReopenIntent: true}
	if err := store.SavePlan(ctx, "42", doc); err != nil {
		t.Fatal(err)
	}
	if err := store.SavePullRequestState(ctx, "42", "feature", pr); err != nil {
		t.Fatal(err)
	}
	op, err := store.BeginOperation(ctx, domain.Operation{RepositoryPath: "42", Branch: "feature", Kind: domain.OperationPullRequestReopen, Target: "PR_1", Expected: "closed"})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.PlanOperation(ctx, op, "open"); err != nil {
		t.Fatal(err)
	}
	repo, cleanup, err := gitadapter.ReceivePack(ctx, nil, "https://github.com/example/test.git", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cleanup() })
	if err := service.CheckRemote(ctx, repo, "42", "42", doc); err != nil {
		t.Fatal(err)
	}
	intent, err := store.PullRequestReopenIntent(ctx, "42", "feature")
	if err != nil || intent {
		t.Fatalf("reopen authorization survived recovery: %t %v", intent, err)
	}
	github.pr.State = "closed"
	if err := service.CheckRemote(ctx, repo, "42", "42", doc); err == nil {
		t.Fatal("external close was reopened without new authorization")
	}
	if github.pr.State != "closed" {
		t.Fatal("external close was overridden")
	}
}
