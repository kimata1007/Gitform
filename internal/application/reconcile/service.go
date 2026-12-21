package reconcile

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"

	"github.com/kimata1007/gitform/internal/application"
	"github.com/kimata1007/gitform/internal/application/apply"
	"github.com/kimata1007/gitform/internal/application/monitor"
	"github.com/kimata1007/gitform/internal/domain"
)

// Service observes external state and executes at most one durable operation
// per declaration in each pass. A subsequent pass re-observes every boundary.
type Service struct {
	Apply      *apply.Engine
	Monitor    *monitor.Service
	Files      application.Filesystem
	Git        application.Git
	GitHub     application.GitHub
	Store      application.StateStore
	Controller Controller
	RemoteOnly bool
}

func (s *Service) ReconcileRepository(ctx context.Context, path string) error {
	repo, err := s.Git.Open(ctx, path)
	if err != nil {
		return err
	}
	registered, err := s.Store.Repositories(ctx)
	if err != nil {
		return err
	}
	registeredRepo := domain.Repository{}
	for _, r := range registered {
		if r.Path == repo.RootPath() {
			registeredRepo = r
			break
		}
	}
	if registeredRepo.Path == "" {
		return nil
	}
	docs, err := s.Files.Discover(ctx, repo.RootPath())
	if err != nil {
		return err
	}
	var reconcileErrors []error
	for _, doc := range docs {
		if err = ctx.Err(); err != nil {
			return err
		}
		if err = repo.ValidateBranch(ctx, doc.Plan.Branch); err != nil {
			reconcileErrors = append(reconcileErrors, fmt.Errorf("%s: %w", doc.Path, err))
			continue
		}
		if doc.Plan.PullRequest != nil {
			if err = repo.ValidateBranch(ctx, domain.Branch(doc.Plan.PullRequest.Base)); err != nil {
				reconcileErrors = append(reconcileErrors, fmt.Errorf("invalid PR base branch %q: %w", doc.Plan.PullRequest.Base, err))
				continue
			}
		}
		tracked, err := repo.IndexTracksPlanDirectory(ctx)
		if err != nil {
			reconcileErrors = append(reconcileErrors, err)
			continue
		}
		if tracked {
			reconcileErrors = append(reconcileErrors, fmt.Errorf(".gitform is staged or tracked; remove it from the index before reconciliation"))
			continue
		}
		tracked, err = repo.PlanDirectoryTracked(ctx, doc.Plan.Branch)
		if err != nil {
			reconcileErrors = append(reconcileErrors, err)
			continue
		}
		if tracked {
			reconcileErrors = append(reconcileErrors, fmt.Errorf(".gitform is tracked on managed branch %s", doc.Plan.Branch))
			continue
		}
		oldHash, hasPlan, err := s.Store.PlanHash(ctx, repo.RootPath(), doc.Plan.Branch)
		if err != nil {
			reconcileErrors = append(reconcileErrors, err)
			continue
		}
		if hasPlan && oldHash != doc.Hash {
			if err = s.rejectChangedCompletedCommits(ctx, repo.RootPath(), doc.Plan); err != nil {
				reconcileErrors = append(reconcileErrors, err)
				continue
			}
		}
		if s.Controller != nil {
			if err = s.reconcileLocal(ctx, repo, registeredRepo, doc); err != nil {
				reconcileErrors = append(reconcileErrors, fmt.Errorf("%s: %w", doc.Path, err))
			}
			continue
		}
		previousPRState, hadPRState, err := s.Store.PlanPullRequestState(ctx, repo.RootPath(), doc.Plan.Branch)
		if err != nil {
			reconcileErrors = append(reconcileErrors, err)
			continue
		}
		reopenIntent, err := s.Store.PullRequestReopenIntent(ctx, repo.RootPath(), doc.Plan.Branch)
		if err != nil {
			reconcileErrors = append(reconcileErrors, err)
			continue
		}
		currentPRState := ""
		if doc.Plan.PullRequest != nil {
			currentPRState = string(doc.Plan.PullRequest.State)
		}
		requestedReopen := hadPRState && previousPRState == string(domain.PRClosed) && currentPRState != "" && currentPRState != string(domain.PRClosed)
		if requestedReopen {
			reopenIntent = true
		} else if currentPRState == string(domain.PRClosed) {
			reopenIntent = false
		}
		doc.ReopenIntent = reopenIntent
		allowReopen := reopenIntent && currentPRState != ""
		if err = s.Store.SavePlan(ctx, repo.RootPath(), doc); err != nil {
			reconcileErrors = append(reconcileErrors, err)
			continue
		}
		githubID, storedPR, monitorErr := s.observeStoredPullRequest(ctx, repo, registeredRepo, doc.Plan)
		if monitorErr != nil {
			reconcileErrors = append(reconcileErrors, monitorErr)
			continue
		}
		if githubID != "" {
			registeredRepo.GitHubID = githubID
		}
		reconcileErr := s.reconcilePlan(ctx, repo, registeredRepo, doc, allowReopen, storedPR)
		if reconcileErr != nil {
			reconcileErrors = append(reconcileErrors, fmt.Errorf("%s: %w", doc.Path, reconcileErr))
			continue
		}
		if reopenIntent && doc.Plan.PullRequest != nil && doc.Plan.PullRequest.State != domain.PRClosed {
			stored, found, storeErr := s.Store.PullRequest(ctx, repo.RootPath(), doc.Plan.Branch)
			if storeErr != nil {
				reconcileErrors = append(reconcileErrors, storeErr)
				continue
			}
			desiredDraft := doc.Plan.PullRequest.State == domain.PRDraft
			if found && stored.State == "open" && stored.IsDraft == desiredDraft {
				doc.ReopenIntent = false
				if err = s.Store.SavePlan(ctx, repo.RootPath(), doc); err != nil {
					reconcileErrors = append(reconcileErrors, err)
				}
			}
		}
	}
	return errors.Join(reconcileErrors...)
}

func (s *Service) reconcileLocal(ctx context.Context, repo application.GitRepository, registered domain.Repository, doc application.PlanDocument) error {
	p := doc.Plan
	key := repo.RootPath()
	for _, kind := range []domain.OperationKind{domain.OperationPush, domain.OperationPullRequestCreate, domain.OperationPullRequestUpdate, domain.OperationPullRequestClose, domain.OperationPullRequestReopen} {
		if _, unresolved, err := s.Store.UnresolvedOperation(ctx, key, p.Branch, kind); err != nil {
			return err
		} else if unresolved {
			return errors.New("legacy remote operation must be resolved before migrating to the controller")
		}
	}
	if err := s.Store.SavePlan(ctx, key, doc); err != nil {
		return err
	}
	// The controller derives identity from the canonical remote. Persist its
	// binding locally so removing the declaration cannot bypass the PR gate.
	remote := registered.RemoteURL
	if p.Push != nil || remote == "" {
		remoteName := "origin"
		if p.Push != nil {
			remoteName = p.Push.Remote
		}
		var err error
		remote, err = repo.RemoteURL(ctx, remoteName)
		if err != nil && (p.Push != nil || p.PullRequest != nil) {
			return err
		}
	}
	if registered.RemoteURL != "" && remote != registered.RemoteURL {
		return errors.New("configured remote changed after binding the repository")
	}
	if remote == "" && registered.GitHubID != "" {
		return errors.New("the registered GitHub repository has no configured remote")
	}
	if remote != "" {
		registered.RemoteURL = remote
		var prior *domain.PullRequestIdentity
		stored, found, err := s.Store.PullRequest(ctx, key, p.Branch)
		if err != nil {
			return err
		}
		if found {
			if stored.RepositoryID != registered.GitHubID {
				return errors.New("legacy pull request repository ID does not match the registration")
			}
			prior = &domain.PullRequestIdentity{ID: stored.ID, Number: stored.Number, Base: stored.Base}
		}
		id, err := s.Controller.Check(ctx, registered, doc, prior)
		if id != "" {
			registered.GitHubID = id
			err = errors.Join(err, s.Store.RegisterRepository(ctx, registered))
		}
		if err != nil {
			return err
		}
	}
	local := doc
	local.Plan.Push = nil
	local.Plan.PullRequest = nil
	if err := s.reconcilePlan(ctx, repo, registered, local, false, nil); err != nil {
		return err
	}
	if remote == "" || (p.Push == nil && p.PullRequest == nil) {
		return nil
	}
	head, exists, err := repo.Ref(ctx, p.Branch)
	if err != nil {
		return err
	}
	confirmed, recorded, err := s.Store.BranchHead(ctx, key, p.Branch)
	if err != nil {
		return err
	}
	if recorded && (!exists || head != confirmed) {
		return errors.New("managed branch changed before remote submission")
	}
	if !exists || (!recorded && len(p.Commits) != 0) {
		head = ""
	}
	docs, err := s.Files.Discover(ctx, repo.RootPath())
	if err != nil {
		return err
	}
	for _, current := range docs {
		if current.Path == doc.Path && current.Hash == doc.Hash {
			return s.Controller.Apply(ctx, registered, doc, head, repo)
		}
	}
	return errors.New("declaration changed before remote submission")
}

func (s *Service) observeStoredPullRequest(ctx context.Context, repo application.GitRepository, registered domain.Repository, plan domain.Plan) (domain.RepositoryID, *domain.PullRequestRecord, error) {
	stored, found, err := s.Store.PullRequest(ctx, repo.RootPath(), plan.Branch)
	if err != nil {
		return "", nil, err
	}
	if !found {
		return registered.GitHubID, nil, nil
	}
	if s.GitHub == nil || s.Monitor == nil {
		return registered.GitHubID, nil, errors.New("stored pull request cannot be monitored without the GitHub adapter")
	}
	repoID := registered.GitHubID
	if repoID == "" {
		remoteName := "origin"
		if plan.Push != nil {
			remoteName = plan.Push.Remote
		}
		remote, err := repo.RemoteURL(ctx, remoteName)
		if err != nil {
			return "", nil, err
		}
		repoID, err = s.GitHub.RepositoryID(ctx, remote)
		if err != nil {
			return "", nil, err
		}
		if repoID != stored.RepositoryID {
			return "", nil, errors.New("stored pull request repository identity does not match configured remote")
		}
		registered.GitHubID = repoID
		if err = s.Store.RegisterRepository(ctx, registered); err != nil {
			return "", nil, err
		}
	}
	observed, err := s.Monitor.Observe(ctx, repo.RootPath(), repoID, plan.Branch, stored)
	if err != nil {
		return repoID, nil, err
	}
	return repoID, &observed, nil
}

func (s *Service) rejectChangedCompletedCommits(ctx context.Context, repo string, plan domain.Plan) error {
	for _, declared := range plan.Commits {
		stored, ok, err := s.Store.Commit(ctx, repo, plan.Branch, declared.ID)
		if err != nil {
			return err
		}
		if ok && stored.Fingerprint != domain.Fingerprint(declared) {
			return fmt.Errorf("completed commit %q is immutable", declared.ID)
		}
	}
	return nil
}

func (s *Service) reconcilePlan(ctx context.Context, repo application.GitRepository, registered domain.Repository, doc application.PlanDocument, allowReopen bool, storedPR *domain.PullRequestRecord) error {
	p := doc.Plan
	head, branchExists, err := repo.Ref(ctx, p.Branch)
	if err != nil {
		return err
	}
	commits := make(map[domain.CommitID]domain.ExecutedCommit, len(p.Commits))
	declaredIDs := make(map[domain.CommitID]bool, len(p.Commits))
	for _, c := range p.Commits {
		declaredIDs[c.ID] = true
	}
	if len(p.Commits) != 0 {
		status, err := s.Store.Status(ctx, repo.RootPath())
		if err != nil {
			return err
		}
		for _, planStatus := range status.Plans {
			if planStatus.Branch != p.Branch {
				continue
			}
			for _, commitStatus := range planStatus.Commits {
				if !declaredIDs[commitStatus.ID] {
					return fmt.Errorf("completed commit %q was removed from its declaration", commitStatus.ID)
				}
			}
		}
	}
	for _, c := range p.Commits {
		executed, found, err := s.Store.Commit(ctx, repo.RootPath(), p.Branch, c.ID)
		if err != nil {
			return err
		}
		if found {
			commits[c.ID] = executed
		}
	}
	if s.Controller != nil {
		if handled, err := s.recoverCommit(ctx, repo, p); handled || err != nil {
			return err
		}
	}
	var lastExecuted domain.CommitSHA
	for _, c := range p.Commits {
		if executed, ok := commits[c.ID]; ok {
			lastExecuted = executed.SHA
		}
	}
	if lastExecuted != "" && (!branchExists || head != lastExecuted) {
		return fmt.Errorf("managed branch ref changed outside Gitform (recorded %s, observed %s)", lastExecuted, head)
	}
	observation := Observation{BranchHead: head, BranchExists: branchExists, Commits: commits}
	observation.AllowReopen = allowReopen
	if storedPR != nil {
		observation.PullRequests = []domain.PullRequestRecord{*storedPR}
	}
	if p.Push != nil || (s.RemoteOnly && p.PullRequest != nil) {
		remote := "origin"
		if p.Push != nil {
			remote = p.Push.Remote
		}
		remoteHead, remoteExists, err := repo.RemoteSHA(ctx, remote, p.Branch)
		if err != nil {
			return err
		}
		observation.RemoteHead, observation.RemoteExists = remoteHead, remoteExists
		if remoteExists && branchExists {
			observation.RemoteIsAncestor, err = repo.IsAncestor(ctx, remoteHead, head)
			if err != nil {
				return err
			}
		}
	}
	// Observe all PRs before any branch write, including when commit or push is pending.
	if p.PullRequest != nil && !s.RemoteOnly {
		if s.GitHub == nil {
			return errors.New("GitHub adapter is unavailable")
		}
		if p.Push == nil {
			return errors.New("pull request declaration requires an explicit push remote")
		}
		remote, err := repo.RemoteURL(ctx, p.Push.Remote)
		if err != nil {
			return err
		}
		resolvedID, err := s.GitHub.RepositoryID(ctx, remote)
		if err != nil {
			return err
		}
		if registered.GitHubID != "" && registered.GitHubID != resolvedID {
			return errors.New("stored GitHub repository ID does not match the configured remote")
		}
		if registered.GitHubID == "" {
			registered.GitHubID = resolvedID
			if err = s.Store.RegisterRepository(ctx, registered); err != nil {
				return err
			}
		}
		prs, err := s.GitHub.FindPullRequests(ctx, registered.GitHubID, p.Branch, domain.Branch(p.PullRequest.Base))
		if err != nil {
			observation.PullRequestOutcomeUnknown = true
		} else {
			observation.PullRequests = prs
			if storedPR != nil {
				storedFound := false
				for i, candidate := range prs {
					if candidate.ID == storedPR.ID {
						storedFound = true
						prs[i] = *storedPR
						break
					}
				}
				if !storedFound {
					observation.PullRequests = append(observation.PullRequests, *storedPR)
				}
			}
			matching := 0
			var matched domain.PullRequestRecord
			for _, pr := range prs {
				if pr.Head == p.Branch && pr.Base == domain.Branch(p.PullRequest.Base) {
					matching++
					matched = pr
				}
			}
			if matching == 1 {
				if err = s.Store.SavePullRequestState(ctx, repo.RootPath(), p.Branch, matched); err != nil {
					return err
				}
			}
		}
	}
	if observation.PullRequestOutcomeUnknown {
		return errors.New("GitHub pull request state is unknown; writes are paused")
	}
	if s.Controller == nil {
		if handled, err := s.recoverOperation(ctx, repo, p, registered.GitHubID, observation); handled || err != nil {
			return err
		}
	}

	canPush := observation.BranchExists && p.Push != nil && p.Push.State == domain.PushReady
	if s.RemoteOnly && p.PullRequest != nil && !observation.RemoteExists && !canPush {
		return errors.New("pull request requires an existing remote branch or a ready push with a commit")
	}
	if s.RemoteOnly {
		observation.ExistingRemoteMayBeUsed = observation.RemoteExists
	}
	decision := Decide(p, observation)
	if decision.Blocked != "" {
		return errors.New(decision.Blocked)
	}
	if len(decision.Actions) == 0 {
		return nil
	}
	a := decision.Actions[0]
	target := string(p.Branch)
	if a.Commit != nil {
		target = string(a.Commit.ID)
	} else if a.PullRequest != nil {
		target = string(a.PullRequest.ID)
	}
	slog.Info("applying declared operation", "repository", repo.RootPath(), "branch", p.Branch, "operation", a.Kind, "target", target)
	switch a.Kind {
	case domain.OperationCommit:
		return s.Apply.Commit(ctx, repo, doc, *a.Commit, head, branchExists)
	case domain.OperationPush:
		return s.Apply.Push(ctx, repo, p, head)
	case domain.OperationPullRequestCreate:
		return s.Apply.PullRequestCreate(ctx, repo.RootPath(), registered.GitHubID, p)
	case domain.OperationPullRequestUpdate:
		return s.Apply.PullRequestUpdate(ctx, repo.RootPath(), registered.GitHubID, p, *a.PullRequest)
	case domain.OperationPullRequestClose:
		return s.Apply.PullRequestState(ctx, repo.RootPath(), registered.GitHubID, p, *a.PullRequest, false)
	case domain.OperationPullRequestReopen:
		return s.Apply.PullRequestState(ctx, repo.RootPath(), registered.GitHubID, p, *a.PullRequest, true)
	default:
		return fmt.Errorf("unsupported reconcile action %q", a.Kind)
	}
}

func (s *Service) recoverOperation(ctx context.Context, repo application.GitRepository, p domain.Plan, repoID domain.RepositoryID, observed Observation) (bool, error) {
	kinds := []domain.OperationKind{domain.OperationCommit, domain.OperationPush, domain.OperationPullRequestCreate, domain.OperationPullRequestUpdate, domain.OperationPullRequestClose, domain.OperationPullRequestReopen}
	return s.recoverOperations(ctx, repo, p, repoID, observed, kinds)
}

func (s *Service) recoverOperations(ctx context.Context, repo application.GitRepository, p domain.Plan, repoID domain.RepositoryID, observed Observation, kinds []domain.OperationKind) (bool, error) {
	for _, kind := range kinds {
		op, found, err := s.Store.UnresolvedOperation(ctx, repo.RootPath(), p.Branch, kind)
		if err != nil {
			return false, err
		}
		if !found {
			continue
		}
		if op.Phase == domain.OperationIntent && kind != domain.OperationPullRequestReopen {
			return true, s.Store.FailOperation(ctx, op.ID, domain.OperationFailed, fmt.Errorf("operation stopped before the external side effect was planned"))
		}
		switch kind {
		case domain.OperationCommit:
			return s.finishCommitRecovery(ctx, repo, p, op)
		case domain.OperationPush:
			remote := op.Target
			actual, exists, err := repo.RemoteSHA(ctx, remote, p.Branch)
			if err != nil {
				return false, err
			}
			if op.Planned != "" && exists && string(actual) == op.Planned {
				if err = s.Store.AppendEvent(ctx, domain.Event{Repository: repo.RootPath(), Branch: p.Branch, Kind: domain.EventPush, CommitSHA: domain.CommitSHA(op.Planned), Payload: remote}); err != nil {
					return false, err
				}
				return true, s.Store.CompletePush(ctx, op.ID, remote, domain.CommitSHA(op.Planned))
			}
			if (!exists && op.Expected == "") || (exists && string(actual) == op.Expected) {
				return true, s.Store.FailOperation(ctx, op.ID, domain.OperationFailed, errors.New("remote ref remained at its expected value before the push"))
			}
			cause := fmt.Errorf("push operation %d has an unknown remote outcome; inspect GitHub before continuing", op.ID)
			return false, errors.Join(cause, s.Store.FailOperation(ctx, op.ID, domain.OperationUnknown, cause))
		case domain.OperationPullRequestCreate:
			if len(observed.PullRequests) == 1 {
				if err = s.Store.AppendEvent(ctx, domain.Event{Repository: repo.RootPath(), Branch: p.Branch, Kind: domain.EventPullRequest, PullRequestID: observed.PullRequests[0].ID, PullRequestNumber: observed.PullRequests[0].Number, CommitSHA: observed.PullRequests[0].HeadSHA, Payload: fmt.Sprintf("state=%s draft=%t", observed.PullRequests[0].State, observed.PullRequests[0].IsDraft)}); err != nil {
					return false, err
				}
				return true, s.Store.CompletePullRequest(ctx, op.ID, observed.PullRequests[0])
			}
			return false, fmt.Errorf("PR creation operation %d is unresolved; matching PR count is %d, human inspection is required", op.ID, len(observed.PullRequests))
		case domain.OperationPullRequestUpdate, domain.OperationPullRequestClose, domain.OperationPullRequestReopen:
			if s.GitHub == nil || repoID == "" {
				return false, fmt.Errorf("PR operation %d is unresolved without GitHub access", op.ID)
			}
			stored, found, err := s.Store.PullRequest(ctx, repo.RootPath(), p.Branch)
			if err != nil {
				return false, err
			}
			if !found {
				return false, fmt.Errorf("PR operation %d has no stored PR identity", op.ID)
			}
			current, err := s.GitHub.GetPullRequest(ctx, repoID, stored.ID, stored.Number)
			if err != nil {
				return false, err
			}
			if kind == domain.OperationPullRequestReopen && current.State == "open" {
				wantDraft, knownDraftState := desiredReopenDraft(op.Planned, p)
				if !knownDraftState {
					return false, fmt.Errorf("PR reopen operation %d has no persisted desired draft state", op.ID)
				}
				if current.IsDraft != wantDraft {
					err = s.GitHub.SetDraft(ctx, repoID, current, wantDraft)
				}
				observedPR, getErr := s.GitHub.GetPullRequest(ctx, repoID, current.ID, current.Number)
				if getErr == nil && observedPR.State == "open" && observedPR.IsDraft == wantDraft {
					if err = appendPREvent(ctx, s.Store, repo.RootPath(), p.Branch, observedPR); err != nil {
						return false, err
					}
					return true, s.Store.CompletePullRequest(ctx, op.ID, observedPR)
				}
				cause := errors.Join(err, getErr)
				if persistErr := s.Store.FailOperation(ctx, op.ID, domain.OperationUnknown, cause); persistErr != nil {
					return false, persistErr
				}
				return false, cause
			}
			if prMatchesDesired(current, p, kind) {
				if err = appendPREvent(ctx, s.Store, repo.RootPath(), p.Branch, current); err != nil {
					return false, err
				}
				return true, s.Store.CompletePullRequest(ctx, op.ID, current)
			}
			if prMatchesExpected(current, op.Expected, kind) {
				if kind == domain.OperationPullRequestReopen && p.PullRequest != nil {
					if op.Phase == domain.OperationIntent {
						planned := "open"
						if p.PullRequest.State == domain.PRDraft {
							planned = "draft"
						}
						if err = s.Store.PlanOperation(ctx, op.ID, planned); err != nil {
							return false, err
						}
					}
					err = s.GitHub.ReopenPullRequest(ctx, repoID, current)
					observedPR, getErr := s.GitHub.GetPullRequest(ctx, repoID, current.ID, current.Number)
					if getErr == nil && observedPR.State == "open" {
						if p.PullRequest.State == domain.PRDraft && !observedPR.IsDraft {
							if err = s.GitHub.SetDraft(ctx, repoID, observedPR, true); err != nil {
								getErr = err
							} else {
								observedPR, getErr = s.GitHub.GetPullRequest(ctx, repoID, observedPR.ID, observedPR.Number)
							}
						}
						if getErr == nil && observedPR.IsDraft == (p.PullRequest.State == domain.PRDraft) {
							if err = appendPREvent(ctx, s.Store, repo.RootPath(), p.Branch, observedPR); err != nil {
								return false, err
							}
							return true, s.Store.CompletePullRequest(ctx, op.ID, observedPR)
						}
					}
					if persistErr := s.Store.FailOperation(ctx, op.ID, domain.OperationUnknown, errors.Join(err, getErr)); persistErr != nil {
						return false, persistErr
					}
					return false, errors.Join(err, getErr)
				}
				if kind == domain.OperationPullRequestClose || kind == domain.OperationPullRequestUpdate {
					if op.Phase == domain.OperationIntent {
						if err = s.Store.PlanOperation(ctx, op.ID, "retry"); err != nil {
							return false, err
						}
					}
					if kind == domain.OperationPullRequestClose {
						err = s.GitHub.ClosePullRequest(ctx, repoID, current)
					} else {
						err = s.GitHub.UpdatePullRequest(ctx, repoID, current, p.PullRequest.Title, p.PullRequest.Body)
						if err == nil {
							err = s.GitHub.SetDraft(ctx, repoID, current, p.PullRequest.State == domain.PRDraft)
						}
					}
					observedPR, getErr := s.GitHub.GetPullRequest(ctx, repoID, current.ID, current.Number)
					if getErr == nil && prMatchesDesired(observedPR, p, kind) {
						if err = appendPREvent(ctx, s.Store, repo.RootPath(), p.Branch, observedPR); err != nil {
							return false, err
						}
						return true, s.Store.CompletePullRequest(ctx, op.ID, observedPR)
					}
					if persistErr := s.Store.FailOperation(ctx, op.ID, domain.OperationUnknown, errors.Join(err, getErr)); persistErr != nil {
						return false, persistErr
					}
					return false, errors.Join(err, getErr)
				}
				return true, s.Store.FailOperation(ctx, op.ID, domain.OperationFailed, fmt.Errorf("PR remained unchanged before the requested update"))
			}
			return false, fmt.Errorf("PR operation %d has a partially changed or unknown outcome; human inspection is required", op.ID)
		}
	}
	return false, nil
}

func (s *Service) recoverCommit(ctx context.Context, repo application.GitRepository, p domain.Plan) (bool, error) {
	op, found, err := s.Store.UnresolvedOperation(ctx, repo.RootPath(), p.Branch, domain.OperationCommit)
	if err != nil || !found {
		return false, err
	}
	if op.Phase == domain.OperationIntent {
		return true, s.Store.FailOperation(ctx, op.ID, domain.OperationFailed, errors.New("commit stopped before ref update was planned"))
	}
	return s.finishCommitRecovery(ctx, repo, p, op)
}

func (s *Service) finishCommitRecovery(ctx context.Context, repo application.GitRepository, p domain.Plan, op domain.Operation) (bool, error) {
	actual, exists, err := repo.Ref(ctx, p.Branch)
	if err != nil {
		return false, err
	}
	if op.Planned != "" && exists && string(actual) == op.Planned {
		var declared *domain.Commit
		for i := range p.Commits {
			if string(p.Commits[i].ID) == op.Target {
				declared = &p.Commits[i]
				break
			}
		}
		if declared == nil {
			return false, fmt.Errorf("unresolved commit operation %d references removed declaration %q", op.ID, op.Target)
		}
		object, err := repo.CommitObject(ctx, domain.CommitSHA(op.Planned))
		if err != nil {
			return false, err
		}
		if err = s.Store.AppendEvent(ctx, domain.Event{Repository: repo.RootPath(), Branch: p.Branch, Kind: domain.EventCommit, CommitSHA: object.SHA, Payload: string(declared.ID)}); err != nil {
			return false, err
		}
		return true, s.Store.CompleteCommit(ctx, op.ID, domain.ExecutedCommit{ID: declared.ID, SHA: object.SHA, Tree: object.Tree, Parent: object.Parent, Fingerprint: domain.Fingerprint(*declared)})
	}
	if (!exists && op.Expected == "") || (exists && string(actual) == op.Expected) {
		return true, s.Store.FailOperation(ctx, op.ID, domain.OperationFailed, fmt.Errorf("managed ref remained at its expected value before the commit ref update"))
	}
	cause := fmt.Errorf("commit operation %d has an unknown ref outcome; inspect Git before continuing", op.ID)
	return false, errors.Join(cause, s.Store.FailOperation(ctx, op.ID, domain.OperationUnknown, cause))
}

func prMatchesDesired(current domain.PullRequestRecord, p domain.Plan, kind domain.OperationKind) bool {
	if p.PullRequest == nil {
		return false
	}
	switch kind {
	case domain.OperationPullRequestUpdate:
		return current.Title == p.PullRequest.Title && current.Body == p.PullRequest.Body && current.IsDraft == (p.PullRequest.State == domain.PRDraft)
	case domain.OperationPullRequestClose:
		return current.State == "closed" || current.State == "merged"
	case domain.OperationPullRequestReopen:
		return current.State == "open" && current.IsDraft == (p.PullRequest.State == domain.PRDraft)
	default:
		return false
	}
}

func desiredReopenDraft(planned string, plan domain.Plan) (bool, bool) {
	switch planned {
	case "open":
		return false, true
	case "draft":
		return true, true
	case "reopen": // Recover an operation written by the previous schema version.
		if plan.PullRequest != nil && plan.PullRequest.State != domain.PRClosed {
			return plan.PullRequest.State == domain.PRDraft, true
		}
	}
	return false, false
}

func prMatchesExpected(current domain.PullRequestRecord, expected string, kind domain.OperationKind) bool {
	if kind == domain.OperationPullRequestClose || kind == domain.OperationPullRequestReopen {
		return current.State == expected
	}
	var before struct {
		Title string `json:"title"`
		Body  string `json:"body"`
		Draft bool   `json:"draft"`
		State string `json:"state"`
	}
	if json.Unmarshal([]byte(expected), &before) != nil {
		return false
	}
	return current.Title == before.Title && current.Body == before.Body && current.IsDraft == before.Draft && current.State == before.State
}

func appendPREvent(ctx context.Context, store application.StateStore, repo string, branch domain.Branch, pr domain.PullRequestRecord) error {
	return store.AppendEvent(ctx, domain.Event{Repository: repo, Branch: branch, Kind: domain.EventPullRequest, PullRequestID: pr.ID, PullRequestNumber: pr.Number, CommitSHA: pr.HeadSHA, Payload: fmt.Sprintf("state=%s draft=%t", pr.State, pr.IsDraft)})
}
