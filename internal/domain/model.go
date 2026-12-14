package domain

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
)

type (
	CommitID      string
	CommitSHA     string
	TreeSHA       string
	RepositoryID  string
	PullRequestID string
	Branch        string
)

type CommitState string

const (
	CommitPending CommitState = "pending"
	CommitReady   CommitState = "ready"
)

type PushState string

const (
	PushPending PushState = "pending"
	PushReady   PushState = "ready"
)

type PullRequestState string

const (
	PRDraft  PullRequestState = "draft"
	PROpen   PullRequestState = "open"
	PRClosed PullRequestState = "closed"
)

type OperationKind string

const (
	OperationCommit            OperationKind = "commit"
	OperationPush              OperationKind = "push"
	OperationPullRequestCreate OperationKind = "pr-create"
	OperationPullRequestUpdate OperationKind = "pr-update"
	OperationPullRequestClose  OperationKind = "pr-close"
	OperationPullRequestReopen OperationKind = "pr-reopen"
)

type OperationPhase string

const (
	OperationIntent    OperationPhase = "intent"
	OperationRunning   OperationPhase = "running"
	OperationSucceeded OperationPhase = "succeeded"
	OperationFailed    OperationPhase = "failed"
	OperationUnknown   OperationPhase = "unknown"
)

type Commit struct {
	ID      CommitID
	State   CommitState
	Message string
	Files   []string
}

type Push struct {
	State  PushState
	Remote string
}

type PullRequest struct {
	State PullRequestState
	Title string
	Base  string
	Body  string
}

type Plan struct {
	Version     int
	Branch      Branch
	Commits     []Commit
	Push        *Push
	PullRequest *PullRequest
}

type SnapshotFile struct {
	Path    string
	Content []byte
	Mode    string
	Exists  bool
	SHA256  [32]byte
}

type Snapshot struct {
	DeclarationSHA256 [32]byte
	Files             []SnapshotFile
}

type DraftCommit struct {
	SHA         CommitSHA
	Tree        TreeSHA
	Parent      CommitSHA
	ExpectedOld CommitSHA
	HadOldRef   bool
}

type Repository struct {
	Path      string
	CommonDir string
	GitHubID  RepositoryID
}

type ExecutedCommit struct {
	ID          CommitID
	SHA         CommitSHA
	Tree        TreeSHA
	Parent      CommitSHA
	Fingerprint string
}

type PullRequestRecord struct {
	RepositoryID     RepositoryID
	ID               PullRequestID
	Number           int
	HeadRepositoryID RepositoryID
	Head             Branch
	Base             Branch
	State            string
	IsDraft          bool
	Title            string
	Body             string
	HeadSHA          CommitSHA
}

type Operation struct {
	ID             int64
	RepositoryPath string
	Branch         Branch
	Kind           OperationKind
	Target         string
	Expected       string
	Planned        string
	Phase          OperationPhase
	Error          string
}

type EventKind string

const (
	EventCommit      EventKind = "commit"
	EventPush        EventKind = "push"
	EventPullRequest EventKind = "pr"
	EventCI          EventKind = "ci"
	EventReview      EventKind = "review"
	EventRemoteRef   EventKind = "remote-ref"
	EventError       EventKind = "error"
)

type Event struct {
	ID                int64         `json:"id"`
	Time              time.Time     `json:"time"`
	Repository        string        `json:"repository"`
	Branch            Branch        `json:"branch"`
	Kind              EventKind     `json:"kind"`
	CommitSHA         CommitSHA     `json:"commit_sha,omitempty"`
	PullRequestID     PullRequestID `json:"pull_request_id,omitempty"`
	PullRequestNumber int           `json:"pull_request_number,omitempty"`
	CIState           string        `json:"ci_state,omitempty"`
	Payload           string        `json:"payload,omitempty"`
}

type RepositoryStatus struct {
	Repository string       `json:"repository"`
	Plans      []PlanStatus `json:"plans"`
	Unresolved []Operation  `json:"unresolved,omitempty"`
}

type PlanStatus struct {
	Branch      Branch             `json:"branch"`
	Ref         CommitSHA          `json:"ref,omitempty"`
	Commits     []CommitStatus     `json:"commits"`
	Push        *PushStatus        `json:"push,omitempty"`
	PullRequest *PullRequestStatus `json:"pull_request,omitempty"`
}

type CommitStatus struct {
	ID    CommitID    `json:"id"`
	State CommitState `json:"state"`
	SHA   CommitSHA   `json:"sha,omitempty"`
}

type PushStatus struct {
	Remote    string    `json:"remote"`
	Desired   PushState `json:"desired"`
	LocalSHA  CommitSHA `json:"local_sha,omitempty"`
	RemoteSHA CommitSHA `json:"remote_sha,omitempty"`
}

type PullRequestStatus struct {
	ID      PullRequestID  `json:"id,omitempty"`
	Number  int            `json:"number,omitempty"`
	State   string         `json:"state"`
	Draft   bool           `json:"draft"`
	HeadSHA CommitSHA      `json:"head_sha,omitempty"`
	Checks  []CheckStatus  `json:"checks,omitempty"`
	Reviews []ReviewStatus `json:"reviews,omitempty"`
}

type CheckStatus struct {
	Name  string    `json:"name"`
	State string    `json:"state"`
	SHA   CommitSHA `json:"sha"`
	URL   string    `json:"url,omitempty"`
}

type ReviewStatus struct {
	Author      string    `json:"author"`
	State       string    `json:"state"`
	SHA         CommitSHA `json:"sha"`
	SubmittedAt time.Time `json:"submitted_at"`
}

var idRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)

type ValidationError struct {
	Field string
	Err   error
}

func (e *ValidationError) Error() string {
	return fmt.Sprintf("%s: %v", e.Field, e.Err)
}

func (e *ValidationError) Unwrap() error {
	return e.Err
}

var ErrInvalidValue = errors.New("invalid value")

func (p Plan) Validate() error {
	if p.Version != 1 {
		return &ValidationError{Field: "version", Err: ErrInvalidValue}
	}
	if p.Branch == "" {
		return &ValidationError{Field: "branch", Err: ErrInvalidValue}
	}
	seen := make(map[CommitID]struct{}, len(p.Commits))
	for i, c := range p.Commits {
		field := fmt.Sprintf("commits[%d]", i)
		if !idRE.MatchString(string(c.ID)) {
			return &ValidationError{Field: field + ".id", Err: ErrInvalidValue}
		}
		if _, ok := seen[c.ID]; ok {
			return &ValidationError{Field: field + ".id", Err: fmt.Errorf("duplicate commit id %q", c.ID)}
		}
		seen[c.ID] = struct{}{}
		if c.State != CommitPending && c.State != CommitReady {
			return &ValidationError{Field: field + ".state", Err: ErrInvalidValue}
		}
		if c.Message == "" {
			return &ValidationError{Field: field + ".message", Err: ErrInvalidValue}
		}
		if c.State == CommitReady && len(c.Files) == 0 {
			return &ValidationError{Field: field + ".files", Err: ErrInvalidValue}
		}
		files := make(map[string]struct{}, len(c.Files))
		for _, f := range c.Files {
			if f == "" {
				return &ValidationError{Field: field + ".files", Err: ErrInvalidValue}
			}
			if _, ok := files[f]; ok {
				return &ValidationError{Field: field + ".files", Err: fmt.Errorf("duplicate path %q", f)}
			}
			files[f] = struct{}{}
		}
	}
	if p.Push != nil {
		if p.Push.State != PushReady && p.Push.State != PushPending {
			return &ValidationError{Field: "push.state", Err: ErrInvalidValue}
		}
		if p.Push.Remote == "" {
			return &ValidationError{Field: "push.remote", Err: ErrInvalidValue}
		}
		if strings.HasPrefix(p.Push.Remote, "-") || strings.ContainsAny(p.Push.Remote, "\r\n\x00") {
			return &ValidationError{Field: "push.remote", Err: ErrInvalidValue}
		}
	}
	if p.PullRequest != nil {
		if p.PullRequest.State != PRDraft && p.PullRequest.State != PROpen && p.PullRequest.State != PRClosed {
			return &ValidationError{Field: "pr.state", Err: ErrInvalidValue}
		}
		if p.PullRequest.Title == "" || p.PullRequest.Base == "" {
			return &ValidationError{Field: "pr", Err: ErrInvalidValue}
		}
		if p.PullRequest.State != PRClosed && (p.Push == nil || p.Push.State != PushReady) {
			return &ValidationError{Field: "pr", Err: fmt.Errorf("a pull request requires an explicitly ready push: %w", ErrInvalidValue)}
		}
	}
	return nil
}

// Fingerprint is stable across YAML key order and files-list order.
func Fingerprint(c Commit) string {
	files := slices.Clone(c.Files)
	slices.Sort(files)
	h := sha256.New()
	_, _ = fmt.Fprintf(h, "%s\x00%s\x00", c.ID, c.Message)
	for _, f := range files {
		_, _ = fmt.Fprintf(h, "%s\x00", f)
	}
	return hex.EncodeToString(h.Sum(nil))
}
