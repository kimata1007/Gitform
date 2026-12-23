package reconcile

import (
	"context"
	"errors"
	"fmt"

	"github.com/kimata1007/gitform/internal/application"
	"github.com/kimata1007/gitform/internal/domain"
)

// Controller is the local reconciler's outbound port for remote operations.
type Controller interface {
	Check(context.Context, domain.Repository, application.PlanDocument, *domain.PullRequestIdentity) (domain.RepositoryID, error)
	Apply(context.Context, domain.Repository, application.PlanDocument, domain.CommitSHA, application.GitRepository) error
}

// AdoptPullRequest imports a legacy binding only after independently checking
// the immutable identity on GitHub. Local plans and remote journals stay separate.
func (s *Service) AdoptPullRequest(ctx context.Context, key string, id domain.RepositoryID, branch domain.Branch, prior domain.PullRequestIdentity) error {
	if prior.ID == "" || prior.Number < 0 || prior.Base == "" {
		return errors.New("legacy pull request identity is incomplete")
	}
	current, err := s.GitHub.GetPullRequest(ctx, id, prior.ID, prior.Number)
	if err != nil {
		return err
	}
	if current.RepositoryID != id || current.HeadRepositoryID != id || current.Head != branch || current.Base != prior.Base {
		return errors.New("legacy pull request identity does not match the managed branch")
	}
	stored, found, err := s.Store.PullRequest(ctx, key, branch)
	if err != nil {
		return err
	}
	if found && stored.ID != current.ID {
		return errors.New("legacy pull request conflicts with the controller binding")
	}
	if found {
		return nil
	}
	return s.Store.SavePullRequestState(ctx, key, branch, current)
}

// Remote checks the persisted PR identity and the declaration before allowing
// the agent to write. It also handles the explicit reopen transition before
// allowing subsequent commit and push operations.
func (s *Service) CheckRemote(ctx context.Context, repo application.GitRepository, key string, id domain.RepositoryID, doc application.PlanDocument) error {
	p := doc.Plan
	previous, _, err := s.Store.PlanPullRequestState(ctx, key, p.Branch)
	if err != nil {
		return err
	}
	intent, err := s.Store.PullRequestReopenIntent(ctx, key, p.Branch)
	if err != nil {
		return err
	}
	stored, found, err := s.Store.PullRequest(ctx, key, p.Branch)
	if err != nil {
		return err
	}
	if found {
		stored, err = s.Monitor.Observe(ctx, key, id, p.Branch, stored)
		if err != nil {
			return err
		}
	}
	if p.PullRequest != nil {
		matches, err := s.GitHub.FindPullRequests(ctx, id, p.Branch, domain.Branch(p.PullRequest.Base))
		if err != nil {
			return err
		}
		if len(matches) > 1 {
			return errors.New("multiple matching pull requests")
		}
		if found && (stored.Base != domain.Branch(p.PullRequest.Base) || (len(matches) == 1 && matches[0].ID != stored.ID)) {
			return errors.New("declared pull request does not match the stored identity")
		}
		if p.PullRequest.State == domain.PRClosed {
			intent = false
		} else if found && previous == string(domain.PRClosed) {
			intent = true
		}
		if !found && len(matches) == 1 {
			stored, found = matches[0], true
			if err := s.Store.SavePullRequestState(ctx, key, p.Branch, stored); err != nil {
				return err
			}
		}
	}
	doc.ReopenIntent = intent
	if err = s.Store.SavePlan(ctx, key, doc); err != nil {
		return err
	}
	if err := s.confirmRemoteOperations(ctx, remoteKey{GitRepository: repo, key: key}, doc, id, stored, found); err != nil {
		return err
	}
	// Recovery may have completed a reopen and consumed its authorization.
	// Reload both values before deciding whether another external action is allowed.
	intent, err = s.Store.PullRequestReopenIntent(ctx, key, p.Branch)
	if err != nil {
		return err
	}
	stored, found, err = s.Store.PullRequest(ctx, key, p.Branch)
	if err != nil {
		return err
	}
	if !found {
		return nil
	}
	switch stored.State {
	case "merged":
		return errors.New("merged pull request is terminal")
	case "closed":
		if p.PullRequest == nil || p.PullRequest.State == domain.PRClosed || !intent {
			return errors.New("closed pull request pauses commit and push")
		}
		if err := s.Apply.PullRequestState(ctx, key, id, p, stored, true); err != nil {
			return err
		}
		doc.ReopenIntent = false
		return s.Store.SavePlan(ctx, key, doc)
	case "open":
		if p.PullRequest != nil && p.PullRequest.State == domain.PRClosed {
			if err := s.Apply.PullRequestState(ctx, key, id, p, stored, false); err != nil {
				return err
			}
			return errors.New("closed pull request pauses commit and push")
		}
	default:
		return errors.New("pull request state is unknown")
	}
	if intent && p.PullRequest != nil {
		doc.ReopenIntent = false
		return s.Store.SavePlan(ctx, key, doc)
	}
	return nil
}

func (s *Service) confirmRemoteOperations(ctx context.Context, repo application.GitRepository, doc application.PlanDocument, id domain.RepositoryID, pr domain.PullRequestRecord, found bool) error {
	p := doc.Plan
	for _, kind := range []domain.OperationKind{domain.OperationPush, domain.OperationPullRequestCreate, domain.OperationPullRequestUpdate, domain.OperationPullRequestClose, domain.OperationPullRequestReopen} {
		op, pending, err := s.Store.UnresolvedOperation(ctx, repo.RootPath(), p.Branch, kind)
		if err != nil {
			return err
		}
		if !pending {
			continue
		}
		if kind == domain.OperationPush {
			if _, err := s.recoverOperations(ctx, repo, p, id, Observation{}, []domain.OperationKind{kind}); err != nil {
				return err
			}
			continue
		}
		if op.Phase == domain.OperationIntent {
			if err := s.Store.FailOperation(ctx, op.ID, domain.OperationFailed, errors.New("operation stopped before its side effect was planned")); err != nil {
				return err
			}
			continue
		}
		confirmed := false
		if found && kind == domain.OperationPullRequestCreate {
			confirmed = op.Target == string(id) && op.Expected == string(pr.Head)+":"+string(pr.Base)
		} else if found && op.Target == string(pr.ID) {
			switch kind {
			case domain.OperationPullRequestClose:
				confirmed = pr.State == "closed" || pr.State == "merged"
			case domain.OperationPullRequestReopen:
				confirmed = pr.State == "open" && (op.Planned == "open" || op.Planned == "draft") && pr.IsDraft == (op.Planned == "draft")
			case domain.OperationPullRequestUpdate:
				confirmed = p.PullRequest != nil && pr.Title == op.Planned && prMatchesDesired(pr, p, kind)
			}
		}
		if !confirmed {
			cause := fmt.Errorf("remote operation %d is unresolved; inspect GitHub before continuing", op.ID)
			return errors.Join(cause, s.Store.FailOperation(ctx, op.ID, domain.OperationUnknown, cause))
		}
		if err := appendPREvent(ctx, s.Store, repo.RootPath(), p.Branch, pr); err != nil {
			return err
		}
		if err := s.Store.CompletePullRequest(ctx, op.ID, pr); err != nil {
			return err
		}
	}
	return nil
}

type remoteKey struct {
	application.GitRepository
	key string
}

func (r remoteKey) RootPath() string {
	return r.key
}

// ApplyRemote reconciles only the remote portion against an isolated Git
// repository whose Ref resolves to the submitted, verified commit.
func (s *Service) ApplyRemote(ctx context.Context, repo application.GitRepository, key string, id domain.RepositoryID, doc application.PlanDocument) error {
	if err := s.CheckRemote(ctx, repo, key, id, doc); err != nil {
		return err
	}
	doc.Plan.Commits = nil
	stored, found, err := s.Store.PullRequest(ctx, key, doc.Plan.Branch)
	if err != nil {
		return err
	}
	var pr *domain.PullRequestRecord
	if found {
		pr = &stored
	}
	if err = s.reconcilePlan(ctx, remoteKey{GitRepository: repo, key: key}, domain.Repository{GitHubID: id}, doc, false, pr); err != nil {
		return fmt.Errorf("remote reconciliation: %w", err)
	}
	return nil
}
