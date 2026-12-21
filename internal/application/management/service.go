package management

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"

	"github.com/kimata1007/gitform/internal/application"
	"github.com/kimata1007/gitform/internal/domain"
)

type Response struct {
	OK      bool
	Message string
	Lines   []string
	More    bool
}

type Service struct {
	store   application.StateStore
	files   application.Filesystem
	git     application.Git
	engine  Reconciler
	remote  RemoteView
	eventMu sync.Mutex
	cursors map[string]int64
	mu      sync.Mutex
	locks   map[string]*sync.Mutex
}

type Reconciler interface {
	ReconcileRepository(context.Context, string) error
}

type RemoteView interface {
	View(context.Context, domain.Repository, int64) (domain.RepositoryStatus, []domain.Event, bool, error)
}

func (d *Service) UseController(remote RemoteView) {
	d.remote = remote
	d.cursors = make(map[string]int64)
}

func (d *Service) syncRemote(ctx context.Context, path string) (domain.RepositoryStatus, error) {
	if d.remote == nil {
		return domain.RepositoryStatus{}, nil
	}
	d.eventMu.Lock()
	defer d.eventMu.Unlock()
	repos, err := d.store.Repositories(ctx)
	if err != nil {
		return domain.RepositoryStatus{}, err
	}
	for _, repo := range repos {
		if repo.Path != path || repo.RemoteURL == "" {
			continue
		}
		for {
			status, events, more, err := d.remote.View(ctx, repo, d.cursors[path])
			if err != nil {
				return status, err
			}
			for _, event := range events {
				if event.ID <= d.cursors[path] {
					return status, errors.New("controller events are not ordered by increasing ID")
				}
				event.Repository = path
				if err := d.store.AppendEvent(ctx, event); err != nil {
					return status, err
				}
				d.cursors[path] = event.ID
			}
			if more && len(events) == 0 {
				return status, errors.New("controller returned an empty nonterminal event page")
			}
			if !more {
				return status, nil
			}
		}
	}
	return domain.RepositoryStatus{}, nil
}

func New(store application.StateStore, files application.Filesystem, git application.Git, engine Reconciler) *Service {
	return &Service{store: store, files: files, git: git, engine: engine, locks: make(map[string]*sync.Mutex)}
}

func (d *Service) lock(key string) *sync.Mutex {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.locks[key] == nil {
		d.locks[key] = &sync.Mutex{}
	}
	return d.locks[key]
}

func (d *Service) Register(ctx context.Context, path string) Response {
	if path == "" {
		path = "."
	}
	repo, e := d.git.Open(ctx, path)
	if e != nil {
		return fail(e)
	}
	lock := d.lock(repo.CommonDirPath())
	lock.Lock()
	defer lock.Unlock()
	tracked, e := repo.IndexTracksPlanDirectory(ctx)
	if e != nil {
		return fail(e)
	}
	if tracked {
		return fail(errors.New(".gitform is staged or tracked; remove it from the index before registering"))
	}
	exclude, e := repo.ExcludePath(ctx)
	if e != nil {
		return fail(e)
	}
	if e = d.files.Register(ctx, repo.RootPath(), exclude); e != nil {
		return fail(e)
	}
	if e = d.store.RegisterRepository(ctx, domain.Repository{Path: repo.RootPath(), CommonDir: repo.CommonDirPath()}); e != nil {
		return fail(e)
	}
	return Response{OK: true, Message: "registered " + repo.RootPath()}
}

func (d *Service) Unregister(ctx context.Context, path string) Response {
	if path == "" {
		path = "."
	}
	repo, e := d.git.Open(ctx, path)
	if e != nil {
		return fail(e)
	}
	lock := d.lock(repo.CommonDirPath())
	lock.Lock()
	defer lock.Unlock()
	if e = d.store.UnregisterRepository(ctx, repo.RootPath()); e != nil {
		return fail(e)
	}
	return Response{OK: true, Message: "unregistered " + repo.RootPath()}
}

func (d *Service) Validate(ctx context.Context, path string) Response {
	if path == "" {
		path = "."
	}
	repo, e := d.git.Open(ctx, path)
	if e != nil {
		return fail(e)
	}
	docs, e := d.files.Discover(ctx, repo.RootPath())
	if e != nil {
		return fail(e)
	}
	lines := make([]string, 0, len(docs))
	for _, doc := range docs {
		if e = repo.ValidateBranch(ctx, doc.Plan.Branch); e != nil {
			return fail(fmt.Errorf("%s: %w", doc.Path, e))
		}
		if doc.Plan.PullRequest != nil {
			if e = repo.ValidateBranch(ctx, domain.Branch(doc.Plan.PullRequest.Base)); e != nil {
				return fail(fmt.Errorf("%s: invalid PR base branch: %w", doc.Path, e))
			}
		}
		lines = append(lines, fmt.Sprintf("valid: %s (%s, %d commits)", doc.Path, doc.Plan.Branch, len(doc.Plan.Commits)))
	}
	if len(lines) == 0 {
		lines = append(lines, "No declarations found in .gitform/")
	}
	return Response{OK: true, Lines: lines}
}

func (d *Service) Status(ctx context.Context, path string) Response {
	if path == "" {
		path = "."
	}
	repo, e := d.git.Open(ctx, path)
	if e != nil {
		return fail(e)
	}
	s, e := d.store.Status(ctx, repo.RootPath())
	if e != nil {
		return fail(e)
	}
	docs, e := d.files.Discover(ctx, repo.RootPath())
	if e != nil {
		return fail(e)
	}
	remote, e := d.syncRemote(ctx, repo.RootPath())
	if e != nil {
		return fail(e)
	}
	remotePlans := make(map[domain.Branch]domain.PlanStatus, len(remote.Plans))
	for _, plan := range remote.Plans {
		remotePlans[plan.Branch] = plan
	}
	for _, op := range remote.Unresolved {
		op.RepositoryPath = repo.RootPath()
		s.Unresolved = append(s.Unresolved, op)
	}
	byBranch := make(map[domain.Branch]int, len(s.Plans))
	for i := range s.Plans {
		byBranch[s.Plans[i].Branch] = i
		if rp, ok := remotePlans[s.Plans[i].Branch]; ok {
			s.Plans[i].PullRequest = rp.PullRequest
			s.Plans[i].Push = rp.Push
		}
	}
	for _, doc := range docs {
		i, ok := byBranch[doc.Plan.Branch]
		if !ok {
			s.Plans = append(s.Plans, domain.PlanStatus{Branch: doc.Plan.Branch, Commits: []domain.CommitStatus{}})
			i = len(s.Plans) - 1
			byBranch[doc.Plan.Branch] = i
		}
		ps := &s.Plans[i]
		executed := map[domain.CommitID]domain.CommitSHA{}
		for _, c := range ps.Commits {
			executed[c.ID] = c.SHA
		}
		ps.Commits = ps.Commits[:0]
		for _, c := range doc.Plan.Commits {
			ps.Commits = append(ps.Commits, domain.CommitStatus{ID: c.ID, State: c.State, SHA: executed[c.ID]})
		}
		if doc.Plan.Push != nil {
			var remoteSHA domain.CommitSHA
			if d.remote == nil {
				sha, _, err := repo.RemoteSHA(ctx, doc.Plan.Push.Remote, doc.Plan.Branch)
				if err != nil {
					return fail(err)
				}
				remoteSHA = sha
			} else if observed := remotePlans[doc.Plan.Branch].Push; observed != nil {
				remoteSHA = observed.RemoteSHA
			}
			localSHA, hasLocal, err := repo.Ref(ctx, doc.Plan.Branch)
			if err != nil {
				return fail(err)
			}
			push := &domain.PushStatus{Remote: doc.Plan.Push.Remote, Desired: doc.Plan.Push.State}
			if hasLocal {
				push.LocalSHA = localSHA
			}
			push.RemoteSHA = remoteSHA
			ps.Push = push
		}
		if pr, found, err := d.store.PullRequest(ctx, repo.RootPath(), doc.Plan.Branch); err != nil {
			return fail(err)
		} else if found && d.remote == nil {
			ps.PullRequest = &domain.PullRequestStatus{ID: pr.ID, Number: pr.Number, State: pr.State, Draft: pr.IsDraft, HeadSHA: pr.HeadSHA}
		}
	}
	allEvents, e := d.store.Events(ctx, repo.RootPath(), 0)
	if e != nil {
		return fail(e)
	}
	for _, event := range allEvents {
		idx, ok := byBranch[event.Branch]
		if !ok || s.Plans[idx].PullRequest == nil {
			continue
		}
		var fields map[string]any
		if json.Unmarshal([]byte(event.Payload), &fields) != nil {
			continue
		}
		switch event.Kind {
		case domain.EventCI:
			name, _ := fields["name"].(string)
			state, _ := fields["conclusion"].(string)
			if state == "" {
				state, _ = fields["status"].(string)
			}
			url, _ := fields["url"].(string)
			s.Plans[idx].PullRequest.Checks = append(s.Plans[idx].PullRequest.Checks, domain.CheckStatus{Name: name, State: state, SHA: event.CommitSHA, URL: url})
		case domain.EventReview:
			author, _ := fields["author"].(string)
			state, _ := fields["state"].(string)
			s.Plans[idx].PullRequest.Reviews = append(s.Plans[idx].PullRequest.Reviews, domain.ReviewStatus{Author: author, State: state, SHA: event.CommitSHA, SubmittedAt: event.Time})
		}
	}
	b, e := json.Marshal(s)
	if e != nil {
		return fail(e)
	}
	return Response{OK: true, Lines: []string{string(b)}}
}

func (d *Service) Events(ctx context.Context, path string, after int64) Response {
	if path == "" {
		path = "."
	}
	repo, e := d.git.Open(ctx, path)
	if e != nil {
		return fail(e)
	}
	if _, e := d.syncRemote(ctx, repo.RootPath()); e != nil {
		return fail(e)
	}
	events, more, e := d.store.EventPage(ctx, repo.RootPath(), after)
	if e != nil {
		return fail(e)
	}
	lines := make([]string, 0, len(events))
	for _, item := range events {
		b, e := json.Marshal(item)
		if e != nil {
			return fail(e)
		}
		lines = append(lines, string(b))
	}
	return Response{OK: true, Lines: lines, More: more}
}

func fail(e error) Response {
	return Response{Message: e.Error()}
}
