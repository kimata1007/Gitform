package reconcile

import (
	"fmt"

	"github.com/kimata1007/gitform/internal/domain"
)

type Observation struct {
	BranchHead                domain.CommitSHA
	BranchExists              bool
	RemoteHead                domain.CommitSHA
	RemoteExists              bool
	RemoteIsAncestor          bool
	Commits                   map[domain.CommitID]domain.ExecutedCommit
	PullRequests              []domain.PullRequestRecord
	PullRequestOutcomeUnknown bool
	AllowReopen               bool
	ExistingRemoteMayBeUsed   bool
}

type Action struct {
	Kind        domain.OperationKind
	Commit      *domain.Commit
	PullRequest *domain.PullRequestRecord
}

type Decision struct {
	Actions []Action
	Blocked string
	Pending bool
}

// Decide is a pure comparison of the declaration and observed Git/GitHub state.
func Decide(plan domain.Plan, observed Observation) Decision {
	d := Decision{}
	var match *domain.PullRequestRecord
	for i := range observed.PullRequests {
		pr := observed.PullRequests[i]
		if pr.Head != plan.Branch {
			continue
		}
		if plan.PullRequest != nil && pr.Base != domain.Branch(plan.PullRequest.Base) {
			continue
		}
		if match != nil {
			return Decision{Blocked: "multiple pull requests match the declared head and base"}
		}
		copy := pr
		match = &copy
	}
	if observed.PullRequestOutcomeUnknown && plan.PullRequest != nil {
		return Decision{Blocked: "pull request creation outcome is unknown"}
	}
	if match != nil {
		if match.State == "merged" {
			return Decision{Blocked: "merged pull requests are terminal"}
		}
		if match.State == "closed" && plan.PullRequest != nil && plan.PullRequest.State == domain.PRClosed {
			return d
		}
		if match.State == "closed" && !observed.AllowReopen {
			return Decision{Blocked: "pull request was closed externally; change the declaration from closed to open or draft to explicitly reopen it"}
		}
	}
	var previous domain.CommitSHA
	var next *domain.Commit
	for i := range plan.Commits {
		commit := &plan.Commits[i]
		executed, ok := observed.Commits[commit.ID]
		if !ok {
			if next == nil {
				next = commit
			}
			continue
		}
		if next != nil {
			return Decision{Blocked: fmt.Sprintf("completed commit %q follows an unexecuted commit", commit.ID)}
		}
		if executed.Fingerprint != domain.Fingerprint(*commit) {
			return Decision{Blocked: fmt.Sprintf("completed commit %q was edited", commit.ID)}
		}
		if previous != "" && executed.Parent != previous {
			return Decision{Blocked: "completed commit order changed"}
		}
		previous = executed.SHA
	}
	if next != nil {
		if next.State == domain.CommitPending {
			// Only a recorded, verified prefix may be pushed while later
			// commits are pending. Do not create or update a PR here.
			if previous != "" && observed.BranchExists && observed.BranchHead == previous &&
				plan.Push != nil && plan.Push.State == domain.PushReady {
				if observed.RemoteExists && observed.RemoteHead != previous && !observed.RemoteIsAncestor {
					return Decision{Blocked: "remote branch is ahead or diverged"}
				}
				if observed.RemoteHead != previous {
					return Decision{Pending: true, Actions: []Action{{Kind: domain.OperationPush}}}
				}
			}
			return Decision{Pending: true}
		}
		return Decision{Actions: []Action{{Kind: domain.OperationCommit, Commit: next}}}
	}
	if plan.Push != nil && plan.Push.State == domain.PushReady && observed.BranchExists {
		if observed.RemoteExists && observed.RemoteHead != observed.BranchHead && !observed.RemoteIsAncestor {
			return Decision{Blocked: "remote branch is ahead or diverged"}
		}
		if observed.RemoteHead != observed.BranchHead {
			d.Actions = append(d.Actions, Action{Kind: domain.OperationPush})
		}
	}
	if plan.PullRequest == nil {
		return d
	}
	if plan.PullRequest.State != domain.PRClosed && !observed.ExistingRemoteMayBeUsed && (plan.Push == nil || plan.Push.State != domain.PushReady) {
		d.Blocked = "pull request requires an explicitly ready push"
		return d
	}
	if match == nil && plan.PullRequest.State != domain.PRClosed {
		d.Actions = append(d.Actions, Action{Kind: domain.OperationPullRequestCreate})
		return d
	}
	if match != nil {
		if plan.PullRequest.State == domain.PRClosed {
			if match.State != "closed" {
				d.Actions = append(d.Actions, Action{Kind: domain.OperationPullRequestClose, PullRequest: match})
			}
			return d
		}
		if match.State == "closed" {
			d.Actions = append(d.Actions, Action{Kind: domain.OperationPullRequestReopen, PullRequest: match})
			return d
		}
		if match.Title != plan.PullRequest.Title || match.Body != plan.PullRequest.Body || (plan.PullRequest.State == domain.PRDraft) != match.IsDraft {
			d.Actions = append(d.Actions, Action{Kind: domain.OperationPullRequestUpdate, PullRequest: match})
		}
	}
	return d
}
