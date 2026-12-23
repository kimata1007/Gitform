package apply

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/kimata1007/gitform/internal/application"
	"github.com/kimata1007/gitform/internal/domain"
)

type Engine struct {
	Files  application.Filesystem
	GitHub application.GitHub
	Store  application.StateStore
}

func (e *Engine) Commit(ctx context.Context, repo application.GitRepository, doc application.PlanDocument, c domain.Commit, head domain.CommitSHA, hasHead bool) error {
	opID, err := e.Store.BeginOperation(ctx, domain.Operation{RepositoryPath: repo.RootPath(), Branch: doc.Plan.Branch, Kind: domain.OperationCommit, Target: string(c.ID), Expected: string(head)})
	if err != nil {
		return err
	}
	if err = e.Store.PlanOperation(ctx, opID, ""); err != nil {
		return err
	}
	snapshot, err := e.Files.Snapshot(ctx, repo.RootPath(), doc, c)
	if err != nil {
		return e.fail(ctx, opID, domain.OperationFailed, err)
	}
	draft, err := repo.CreateCommit(ctx, doc.Plan.Branch, c.Message, snapshot, head, hasHead)
	if err != nil {
		return e.fail(ctx, opID, domain.OperationFailed, err)
	}
	if err = e.Files.VerifySnapshot(ctx, repo.RootPath(), doc, snapshot); err != nil {
		return e.fail(ctx, opID, domain.OperationFailed, err)
	}
	if err = e.Store.PlanOperation(ctx, opID, string(draft.SHA)); err != nil {
		return err
	}
	if err = repo.UpdateRef(ctx, doc.Plan.Branch, draft); err != nil {
		actual, found, observeErr := repo.Ref(ctx, doc.Plan.Branch)
		if observeErr == nil && actual == draft.SHA {
			executed := domain.ExecutedCommit{ID: c.ID, SHA: draft.SHA, Tree: draft.Tree, Parent: draft.Parent, Fingerprint: domain.Fingerprint(c)}
			if err = e.recordEvent(ctx, domain.Event{Repository: repo.RootPath(), Branch: doc.Plan.Branch, Kind: domain.EventCommit, CommitSHA: draft.SHA, Payload: string(c.ID)}); err != nil {
				return err
			}
			return e.Store.CompleteCommit(ctx, opID, executed)
		}
		if observeErr == nil && found == hasHead && actual == head {
			return e.fail(ctx, opID, domain.OperationFailed, err)
		}
		return e.fail(ctx, opID, domain.OperationUnknown, errors.Join(err, observeErr))
	}
	executed := domain.ExecutedCommit{ID: c.ID, SHA: draft.SHA, Tree: draft.Tree, Parent: draft.Parent, Fingerprint: domain.Fingerprint(c)}
	if err = e.recordEvent(ctx, domain.Event{Repository: repo.RootPath(), Branch: doc.Plan.Branch, Kind: domain.EventCommit, CommitSHA: draft.SHA, Payload: string(c.ID)}); err != nil {
		return err
	}
	if err = e.Store.CompleteCommit(ctx, opID, executed); err != nil {
		return err
	}
	return nil
}

func (e *Engine) Push(ctx context.Context, repo application.GitRepository, p domain.Plan, sha domain.CommitSHA) error {
	remote := p.Push.Remote
	current, exists, err := repo.RemoteSHA(ctx, remote, p.Branch)
	if err != nil {
		return err
	}
	expected := string(current)
	if !exists {
		expected = ""
	}
	opID, err := e.Store.BeginOperation(ctx, domain.Operation{RepositoryPath: repo.RootPath(), Branch: p.Branch, Kind: domain.OperationPush, Target: remote, Expected: expected})
	if err != nil {
		return err
	}
	if err = e.Store.PlanOperation(ctx, opID, string(sha)); err != nil {
		return err
	}
	if exists && current == sha {
		if err = e.recordEvent(ctx, domain.Event{Repository: repo.RootPath(), Branch: p.Branch, Kind: domain.EventPush, CommitSHA: sha, Payload: remote}); err != nil {
			return err
		}
		return e.Store.CompletePush(ctx, opID, remote, sha)
	}
	if exists {
		ancestor, ancestryErr := repo.IsAncestor(ctx, current, sha)
		if ancestryErr != nil {
			return e.fail(ctx, opID, domain.OperationUnknown, ancestryErr)
		}
		if !ancestor {
			return e.fail(ctx, opID, domain.OperationFailed, errors.New("remote branch diverged"))
		}
	}
	if err = repo.Push(ctx, remote, p.Branch, sha); err != nil {
		after, found, observeErr := repo.RemoteSHA(ctx, remote, p.Branch)
		if observeErr == nil && found && after == sha {
			if err = e.recordEvent(ctx, domain.Event{Repository: repo.RootPath(), Branch: p.Branch, Kind: domain.EventPush, CommitSHA: sha, Payload: remote}); err != nil {
				return err
			}
			return e.Store.CompletePush(ctx, opID, remote, sha)
		}
		if observeErr == nil && (!found || after == current) {
			return e.fail(ctx, opID, domain.OperationFailed, err)
		}
		return e.fail(ctx, opID, domain.OperationUnknown, errors.Join(err, observeErr))
	}
	if err = e.recordEvent(ctx, domain.Event{Repository: repo.RootPath(), Branch: p.Branch, Kind: domain.EventPush, CommitSHA: sha, Payload: remote}); err != nil {
		return err
	}
	return e.Store.CompletePush(ctx, opID, remote, sha)
}

func (e *Engine) PullRequestCreate(ctx context.Context, repoPath string, repoID domain.RepositoryID, p domain.Plan) error {
	opID, err := e.Store.BeginOperation(ctx, domain.Operation{RepositoryPath: repoPath, Branch: p.Branch, Kind: domain.OperationPullRequestCreate, Target: string(repoID), Expected: string(p.Branch) + ":" + p.PullRequest.Base})
	if err != nil {
		return err
	}
	if err = e.Store.PlanOperation(ctx, opID, p.PullRequest.Title); err != nil {
		return err
	}
	pr, err := e.GitHub.CreatePullRequest(ctx, repoID, p.Branch, domain.Branch(p.PullRequest.Base), p.PullRequest.Title, p.PullRequest.Body, p.PullRequest.State == domain.PRDraft)
	if err != nil {
		prs, findErr := e.GitHub.FindPullRequests(ctx, repoID, p.Branch, domain.Branch(p.PullRequest.Base))
		if findErr == nil && len(prs) == 1 {
			if evErr := e.prEvent(ctx, repoPath, p.Branch, prs[0]); evErr != nil {
				return evErr
			}
			return e.Store.CompletePullRequest(ctx, opID, prs[0])
		}
		return e.fail(ctx, opID, domain.OperationUnknown, errors.Join(err, findErr))
	}
	if err = e.prEvent(ctx, repoPath, p.Branch, pr); err != nil {
		return err
	}
	if err = e.Store.CompletePullRequest(ctx, opID, pr); err != nil {
		return err
	}
	return nil
}

func (e *Engine) PullRequestUpdate(ctx context.Context, repoPath string, repoID domain.RepositoryID, p domain.Plan, current domain.PullRequestRecord) error {
	previous, _ := json.Marshal(map[string]any{"title": current.Title, "body": current.Body, "draft": current.IsDraft, "state": current.State})
	opID, err := e.Store.BeginOperation(ctx, domain.Operation{RepositoryPath: repoPath, Branch: p.Branch, Kind: domain.OperationPullRequestUpdate, Target: string(current.ID), Expected: string(previous)})
	if err != nil {
		return err
	}
	if err = e.Store.PlanOperation(ctx, opID, p.PullRequest.Title); err != nil {
		return err
	}
	if current.Title != p.PullRequest.Title || current.Body != p.PullRequest.Body {
		if err = e.GitHub.UpdatePullRequest(ctx, repoID, current, p.PullRequest.Title, p.PullRequest.Body); err != nil {
			return e.fail(ctx, opID, domain.OperationUnknown, err)
		}
	}
	desiredDraft := p.PullRequest.State == domain.PRDraft
	if current.IsDraft != desiredDraft {
		if err = e.GitHub.SetDraft(ctx, repoID, current, desiredDraft); err != nil {
			return e.fail(ctx, opID, domain.OperationUnknown, err)
		}
		current.IsDraft = desiredDraft
	}
	current.Title, current.Body = p.PullRequest.Title, p.PullRequest.Body
	if err = e.prEvent(ctx, repoPath, p.Branch, current); err != nil {
		return err
	}
	if err = e.Store.CompletePullRequest(ctx, opID, current); err != nil {
		return err
	}
	return nil
}

func (e *Engine) PullRequestState(ctx context.Context, repoPath string, repoID domain.RepositoryID, p domain.Plan, current domain.PullRequestRecord, reopen bool) error {
	kind := domain.OperationPullRequestClose
	if reopen {
		kind = domain.OperationPullRequestReopen
	}
	opID, err := e.Store.BeginOperation(ctx, domain.Operation{RepositoryPath: repoPath, Branch: p.Branch, Kind: kind, Target: string(current.ID), Expected: current.State})
	if err != nil {
		return err
	}
	plannedState := string(kind)
	if reopen {
		plannedState = "open"
		if p.PullRequest != nil && p.PullRequest.State == domain.PRDraft {
			plannedState = "draft"
		}
	}
	if err = e.Store.PlanOperation(ctx, opID, plannedState); err != nil {
		return err
	}
	if reopen {
		err = e.GitHub.ReopenPullRequest(ctx, repoID, current)
		if err == nil && p.PullRequest != nil && current.IsDraft != (p.PullRequest.State == domain.PRDraft) {
			err = e.GitHub.SetDraft(ctx, repoID, current, p.PullRequest.State == domain.PRDraft)
		}
	} else {
		err = e.GitHub.ClosePullRequest(ctx, repoID, current)
	}
	if err != nil {
		observed, getErr := e.GitHub.GetPullRequest(ctx, repoID, current.ID, current.Number)
		want := "closed"
		if reopen {
			want = "open"
		}
		if getErr == nil && observed.State == want && (!reopen || p.PullRequest == nil || observed.IsDraft == (p.PullRequest.State == domain.PRDraft)) {
			if evErr := e.prEvent(ctx, repoPath, p.Branch, observed); evErr != nil {
				return evErr
			}
			return e.Store.CompletePullRequest(ctx, opID, observed)
		}
		return e.fail(ctx, opID, domain.OperationUnknown, errors.Join(err, getErr))
	}
	if reopen {
		current.State = "open"
		if p.PullRequest != nil {
			current.IsDraft = p.PullRequest.State == domain.PRDraft
		}
	} else {
		current.State = "closed"
	}
	if err = e.prEvent(ctx, repoPath, p.Branch, current); err != nil {
		return err
	}
	return e.Store.CompletePullRequest(ctx, opID, current)
}

func (e *Engine) recordEvent(ctx context.Context, event domain.Event) error {
	return e.Store.AppendEvent(ctx, event)
}

func (e *Engine) prEvent(ctx context.Context, repo string, branch domain.Branch, pr domain.PullRequestRecord) error {
	return e.recordEvent(ctx, domain.Event{Repository: repo, Branch: branch, Kind: domain.EventPullRequest, PullRequestID: pr.ID, PullRequestNumber: pr.Number, CommitSHA: pr.HeadSHA, Payload: fmt.Sprintf("state=%s draft=%t", pr.State, pr.IsDraft)})
}

func (e *Engine) fail(ctx context.Context, id int64, phase domain.OperationPhase, cause error) error {
	return errors.Join(cause, e.Store.FailOperation(ctx, id, phase, cause))
}
