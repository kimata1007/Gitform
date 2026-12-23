package reconcile

import (
	"testing"

	"github.com/kimata1007/gitform/internal/domain"
)

func TestDecideCommitOrderAndPending(t *testing.T) {
	first := domain.Commit{ID: "first", State: domain.CommitReady, Message: "one", Files: []string{"one"}}
	second := domain.Commit{ID: "second", State: domain.CommitReady, Message: "two", Files: []string{"two"}}
	tests := []struct {
		name        string
		plan        domain.Plan
		observed    Observation
		wantAction  domain.OperationKind
		wantPending bool
		wantBlocked bool
	}{
		{name: "first commit", plan: domain.Plan{Version: 1, Branch: "feat/x", Commits: []domain.Commit{first}}, observed: Observation{Commits: map[domain.CommitID]domain.ExecutedCommit{}}, wantAction: domain.OperationCommit},
		{name: "pending stops later commit", plan: domain.Plan{Version: 1, Branch: "feat/x", Commits: []domain.Commit{first, {ID: "second", State: domain.CommitPending, Message: "two", Files: []string{"two"}}, second}}, observed: Observation{Commits: map[domain.CommitID]domain.ExecutedCommit{first.ID: {ID: first.ID, SHA: "sha1", Fingerprint: domain.Fingerprint(first)}}}, wantPending: true},
		{name: "executed commit immutable", plan: domain.Plan{Version: 1, Branch: "feat/x", Commits: []domain.Commit{{ID: first.ID, State: first.State, Message: "edited", Files: first.Files}}}, observed: Observation{Commits: map[domain.CommitID]domain.ExecutedCommit{first.ID: {ID: first.ID, SHA: "sha1", Fingerprint: domain.Fingerprint(first)}}}, wantBlocked: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := Decide(tt.plan, tt.observed)
			if (got.Blocked != "") != tt.wantBlocked {
				t.Fatalf("blocked=%q wantBlocked=%v", got.Blocked, tt.wantBlocked)
			}
			if got.Pending != tt.wantPending {
				t.Fatalf("pending=%v want=%v", got.Pending, tt.wantPending)
			}
			if tt.wantAction != "" && (len(got.Actions) == 0 || got.Actions[0].Kind != tt.wantAction) {
				t.Fatalf("actions=%+v want first %s", got.Actions, tt.wantAction)
			}
		})
	}
}

func TestDecidePushOnlyWhenDeclared(t *testing.T) {
	p := domain.Plan{Version: 1, Branch: "feat/x"}
	o := Observation{BranchExists: true, BranchHead: "head", Commits: map[domain.CommitID]domain.ExecutedCommit{}}
	if got := Decide(p, o); len(got.Actions) != 0 {
		t.Fatalf("undeclared operation: %+v", got.Actions)
	}
	p.Push = &domain.Push{State: domain.PushReady, Remote: "origin"}
	got := Decide(p, o)
	if len(got.Actions) != 1 || got.Actions[0].Kind != domain.OperationPush {
		t.Fatalf("want explicit push action, got %+v", got.Actions)
	}
}

func TestDecidePushesOnlyRecordedPrefixWhilePending(t *testing.T) {
	p := domain.Plan{Version: 1, Branch: "feat/x", Commits: []domain.Commit{{ID: "done", State: domain.CommitReady, Message: "done", Files: []string{"a"}}, {ID: "later", State: domain.CommitPending, Message: "later"}}, Push: &domain.Push{State: domain.PushReady, Remote: "origin"}}
	o := Observation{BranchExists: true, BranchHead: "head", RemoteHead: "old", RemoteExists: true, RemoteIsAncestor: true, Commits: map[domain.CommitID]domain.ExecutedCommit{"done": {ID: "done", SHA: "head", Fingerprint: domain.Fingerprint(p.Commits[0])}}}
	got := Decide(p, o)
	if !got.Pending || len(got.Actions) != 1 || got.Actions[0].Kind != domain.OperationPush {
		t.Fatalf("pending plan did not push the recorded prefix: %+v", got)
	}
	o.BranchHead = "unrecorded"
	if got = Decide(p, o); !got.Pending || len(got.Actions) != 0 {
		t.Fatalf("unrecorded branch scheduled writes: %+v", got)
	}
	o.BranchHead = "head"
	o.RemoteIsAncestor = false
	if got = Decide(p, o); got.Blocked == "" || len(got.Actions) != 0 {
		t.Fatalf("diverged remote scheduled writes: %+v", got)
	}
	o.RemoteHead = "head"
	if got = Decide(p, o); !got.Pending || len(got.Actions) != 0 {
		t.Fatalf("already pushed prefix scheduled writes: %+v", got)
	}
}

func TestDecidePausesOnUnknownPRAndRemoteDivergence(t *testing.T) {
	p := domain.Plan{Version: 1, Branch: "feat/x", Push: &domain.Push{State: domain.PushReady, Remote: "origin"}, PullRequest: &domain.PullRequest{State: domain.PROpen, Title: "title", Base: "main"}}
	base := Observation{BranchExists: true, BranchHead: "head", RemoteHead: "other", RemoteExists: true, Commits: map[domain.CommitID]domain.ExecutedCommit{}}
	base.PullRequestOutcomeUnknown = true
	if got := Decide(p, base); got.Blocked == "" || len(got.Actions) != 0 {
		t.Fatalf("unknown PR state did not block: %+v", got)
	}
	base.PullRequestOutcomeUnknown = false
	if got := Decide(p, base); got.Blocked == "" {
		t.Fatalf("remote divergence did not block: %+v", got)
	}
}

func TestDecideTreatsMergedAsTerminalAndRequiresExplicitReopen(t *testing.T) {
	p := domain.Plan{Version: 1, Branch: "feat/x", Push: &domain.Push{State: domain.PushReady, Remote: "origin"}, PullRequest: &domain.PullRequest{State: domain.PROpen, Title: "title", Base: "main"}}
	merged := domain.PullRequestRecord{Head: p.Branch, Base: "main", State: "merged"}
	if got := Decide(p, Observation{BranchExists: true, BranchHead: "head", RemoteHead: "head", RemoteExists: true, Commits: map[domain.CommitID]domain.ExecutedCommit{}, PullRequests: []domain.PullRequestRecord{merged}}); got.Blocked == "" {
		t.Fatalf("merged PR was not terminal: %+v", got)
	}
	closed := merged
	closed.State = "closed"
	got := Decide(p, Observation{BranchExists: true, BranchHead: "head", RemoteHead: "head", RemoteExists: true, AllowReopen: true, Commits: map[domain.CommitID]domain.ExecutedCommit{}, PullRequests: []domain.PullRequestRecord{closed}})
	if len(got.Actions) != 1 || got.Actions[0].Kind != domain.OperationPullRequestReopen {
		t.Fatalf("closed PR reopen action=%+v", got)
	}
}

func TestClosedAndMergedPullRequestsBlockCommitAndPushBeforeActions(t *testing.T) {
	commit := domain.Commit{ID: "next", State: domain.CommitReady, Message: "next", Files: []string{"next.txt"}}
	plan := domain.Plan{Version: 1, Branch: "feat/x", Commits: []domain.Commit{commit}, Push: &domain.Push{State: domain.PushReady, Remote: "origin"}, PullRequest: &domain.PullRequest{State: domain.PROpen, Title: "title", Base: "main"}}
	base := Observation{BranchExists: true, BranchHead: "head", RemoteHead: "head", RemoteExists: true, Commits: map[domain.CommitID]domain.ExecutedCommit{}, PullRequests: []domain.PullRequestRecord{{Head: plan.Branch, Base: "main", State: "closed"}}}
	for _, state := range []string{"closed", "merged"} {
		t.Run(state, func(t *testing.T) {
			observed := base
			observed.PullRequests = []domain.PullRequestRecord{{Head: plan.Branch, Base: "main", State: state}}
			decision := Decide(plan, observed)
			if decision.Blocked == "" || len(decision.Actions) != 0 {
				t.Fatalf("terminal PR allowed branch writes: %+v", decision)
			}
		})
	}
	plan.PullRequest = nil
	decision := Decide(plan, base)
	if decision.Blocked == "" || len(decision.Actions) != 0 {
		t.Fatalf("removed declaration allowed writes after external close: %+v", decision)
	}
}

func TestExplicitReopenAllowsDeclaredCommitBeforeReopening(t *testing.T) {
	plan := domain.Plan{Version: 1, Branch: "feat/x", Commits: []domain.Commit{{ID: "next", State: domain.CommitReady, Message: "next", Files: []string{"next.txt"}}}, Push: &domain.Push{State: domain.PushReady, Remote: "origin"}, PullRequest: &domain.PullRequest{State: domain.PROpen, Title: "title", Base: "main"}}
	decision := Decide(plan, Observation{BranchExists: true, BranchHead: "head", RemoteHead: "head", RemoteExists: true, Commits: map[domain.CommitID]domain.ExecutedCommit{}, PullRequests: []domain.PullRequestRecord{{Head: plan.Branch, Base: "main", State: "closed"}}, AllowReopen: true})
	if len(decision.Actions) != 1 || decision.Actions[0].Kind != domain.OperationCommit {
		t.Fatalf("explicit reopen flow first action=%+v", decision)
	}
}

func TestDecideRejectsInsertedCommitBeforeCompletedPrefix(t *testing.T) {
	inserted := domain.Commit{ID: "inserted", State: domain.CommitReady, Message: "inserted", Files: []string{"new"}}
	completed := domain.Commit{ID: "completed", State: domain.CommitReady, Message: "completed", Files: []string{"old"}}
	plan := domain.Plan{Branch: "feature", Commits: []domain.Commit{inserted, completed}}
	history := Observation{Commits: map[domain.CommitID]domain.ExecutedCommit{
		completed.ID: {ID: completed.ID, SHA: "head", Fingerprint: domain.Fingerprint(completed)},
	}}
	got := Decide(plan, history)
	if got.Blocked == "" || len(got.Actions) != 0 {
		t.Fatalf("invalid order scheduled work: %+v", got)
	}
}
