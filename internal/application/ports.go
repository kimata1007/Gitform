package application

import (
	"context"

	"github.com/kimata1007/gitform/internal/domain"
)

type PlanDocument struct {
	Plan         domain.Plan
	Path         string
	Bytes        []byte
	Hash         string
	ReopenIntent bool
}

type Filesystem interface {
	Discover(context.Context, string) ([]PlanDocument, error)
	Snapshot(context.Context, string, PlanDocument, domain.Commit) (domain.Snapshot, error)
	VerifySnapshot(context.Context, string, PlanDocument, domain.Snapshot) error
	Watch(context.Context, []string) (<-chan struct{}, <-chan error)
	Register(context.Context, string, string) error
}

type GitRepository interface {
	RootPath() string
	CommonDirPath() string
	ValidateBranch(context.Context, domain.Branch) error
	Ref(context.Context, domain.Branch) (domain.CommitSHA, bool, error)
	CommitObject(context.Context, domain.CommitSHA) (domain.DraftCommit, error)
	CheckedOut(context.Context, domain.Branch) (bool, error)
	IsAncestor(context.Context, domain.CommitSHA, domain.CommitSHA) (bool, error)
	RemoteSHA(context.Context, string, domain.Branch) (domain.CommitSHA, bool, error)
	RemoteDefaultSHA(context.Context, string) (domain.CommitSHA, bool, error)
	Push(context.Context, string, domain.Branch, domain.CommitSHA) error
	CreateCommit(context.Context, domain.Branch, string, domain.Snapshot, domain.CommitSHA, bool) (domain.DraftCommit, error)
	UpdateRef(context.Context, domain.Branch, domain.DraftCommit) error
	RemoteURL(context.Context, string) (string, error)
	ExcludePath(context.Context) (string, error)
	PlanDirectoryTracked(context.Context, domain.Branch) (bool, error)
	IndexTracksPlanDirectory(context.Context) (bool, error)
}

type Git interface {
	Open(context.Context, string) (GitRepository, error)
}

type GitHub interface {
	RepositoryID(context.Context, string) (domain.RepositoryID, error)
	FindPullRequests(context.Context, domain.RepositoryID, domain.Branch, domain.Branch) ([]domain.PullRequestRecord, error)
	GetPullRequest(context.Context, domain.RepositoryID, domain.PullRequestID, int) (domain.PullRequestRecord, error)
	CreatePullRequest(context.Context, domain.RepositoryID, domain.Branch, domain.Branch, string, string, bool) (domain.PullRequestRecord, error)
	UpdatePullRequest(context.Context, domain.RepositoryID, domain.PullRequestRecord, string, string) error
	SetDraft(context.Context, domain.RepositoryID, domain.PullRequestRecord, bool) error
	ClosePullRequest(context.Context, domain.RepositoryID, domain.PullRequestRecord) error
	ReopenPullRequest(context.Context, domain.RepositoryID, domain.PullRequestRecord) error
	ObservePullRequest(context.Context, domain.RepositoryID, domain.PullRequestRecord) ([]domain.Event, error)
}

type StateStore interface {
	Repositories(context.Context) ([]domain.Repository, error)
	RegisterRepository(context.Context, domain.Repository) error
	UnregisterRepository(context.Context, string) error
	PlanHash(context.Context, string, domain.Branch) (string, bool, error)
	PlanPullRequestState(context.Context, string, domain.Branch) (string, bool, error)
	PullRequestReopenIntent(context.Context, string, domain.Branch) (bool, error)
	SavePlan(context.Context, string, PlanDocument) error
	Commit(context.Context, string, domain.Branch, domain.CommitID) (domain.ExecutedCommit, bool, error)
	BranchHead(context.Context, string, domain.Branch) (domain.CommitSHA, bool, error)
	BeginOperation(context.Context, domain.Operation) (int64, error)
	PlanOperation(context.Context, int64, string) error
	CompleteCommit(context.Context, int64, domain.ExecutedCommit) error
	CompletePush(context.Context, int64, string, domain.CommitSHA) error
	CompletePullRequest(context.Context, int64, domain.PullRequestRecord) error
	FailOperation(context.Context, int64, domain.OperationPhase, error) error
	UnresolvedOperation(context.Context, string, domain.Branch, domain.OperationKind) (domain.Operation, bool, error)
	PushSHA(context.Context, string, domain.Branch, string) (domain.CommitSHA, bool, error)
	PullRequest(context.Context, string, domain.Branch) (domain.PullRequestRecord, bool, error)
	SavePullRequestState(context.Context, string, domain.Branch, domain.PullRequestRecord) error
	RecordPullRequestObservation(context.Context, domain.PullRequestRecord, domain.PullRequestRecord, domain.Event) error
	AppendEvent(context.Context, domain.Event) error
	Events(context.Context, string, int64) ([]domain.Event, error)
	EventPage(context.Context, string, int64) ([]domain.Event, bool, error)
	LatestRemoteRefs(context.Context, string) (map[domain.Branch]domain.Event, error)
	Status(context.Context, string) (domain.RepositoryStatus, error)
}
