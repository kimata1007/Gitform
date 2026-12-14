package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"sync"
	"syscall"
	"time"

	"github.com/fsnotify/fsnotify"

	"github.com/kimata1007/gitform/internal/adapter/filesystem"
	gitadapter "github.com/kimata1007/gitform/internal/adapter/git"
	ghadapter "github.com/kimata1007/gitform/internal/adapter/github"
	"github.com/kimata1007/gitform/internal/adapter/sqlite"
	"github.com/kimata1007/gitform/internal/application"
	"github.com/kimata1007/gitform/internal/application/apply"
	"github.com/kimata1007/gitform/internal/application/monitor"
	"github.com/kimata1007/gitform/internal/application/reconcile"
	"github.com/kimata1007/gitform/internal/domain"
	"github.com/kimata1007/gitform/internal/ipc"
)

type (
	Request  = ipc.Request
	Response = ipc.Response
)

type daemon struct {
	store  *sqlite.Store
	files  filesystem.Adapter
	git    gitadapter.Adapter
	engine *reconcile.Service
	mu     sync.Mutex
	locks  map[string]*sync.Mutex
	stop   context.CancelFunc
}

func Paths() (string, string, error) {
	return ipc.Paths()
}

func Send(req Request) (Response, error) {
	return SendContext(context.Background(), req)
}

func SendContext(ctx context.Context, req Request) (Response, error) {
	return ipc.Send(ctx, req)
}

func Serve() error {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	store, err := sqlite.OpenUserStore(ctx)
	if err != nil {
		return err
	}
	defer func() {
		if closeErr := store.Close(); closeErr != nil {
			slog.Error("close state store", "error", closeErr)
		}
	}()
	var githubClient application.GitHub
	gh, authErr := ghadapter.FromGHAuth(ctx)
	if authErr != nil {
		slog.Warn("GitHub operations unavailable", "error", authErr)
	} else {
		githubClient = gh
	}
	d := &daemon{store: store, files: filesystem.Adapter{}, git: gitadapter.Adapter{}, locks: make(map[string]*sync.Mutex), stop: cancel}
	applier := &apply.Engine{Files: d.files, GitHub: githubClient, Store: store}
	monitorService := &monitor.Service{GitHub: githubClient, Store: store}
	d.engine = &reconcile.Service{Apply: applier, Monitor: monitorService, Files: d.files, Git: d.git, GitHub: githubClient, Store: store}
	watchDone := make(chan struct{})
	go func() {
		defer close(watchDone)
		d.watch(ctx)
	}()
	err = ipc.Serve(ctx, d.dispatch)
	cancel()
	<-watchDone
	if errors.Is(err, context.Canceled) {
		return nil
	}
	return err
}

func (d *daemon) lock(key string) *sync.Mutex {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.locks[key] == nil {
		d.locks[key] = &sync.Mutex{}
	}
	return d.locks[key]
}

func (d *daemon) dispatch(parent context.Context, q Request) Response {
	ctx, cancel := context.WithTimeout(parent, 30*time.Second)
	defer cancel()
	switch q.Action {
	case "ping":
		return Response{OK: true, Message: "running"}
	case "stop":
		d.stop()
		return Response{OK: true, Message: "stopping"}
	case "register":
		return d.register(ctx, q.Path)
	case "unregister":
		return d.unregister(ctx, q.Path)
	case "validate":
		return d.validate(ctx, q.Path)
	case "status":
		return d.status(ctx, q.Path)
	case "events":
		return d.events(ctx, q.Path, q.After)
	case "logs":
		_, pid, e := ipc.Paths()
		if e != nil {
			return fail(e)
		}
		b, e := os.ReadFile(filepath.Join(filepath.Dir(pid), "agent.log"))
		if e != nil && !os.IsNotExist(e) {
			return fail(e)
		}
		return Response{OK: true, Message: string(b)}
	default:
		return fail(fmt.Errorf("unknown agent action %q", q.Action))
	}
}

func (d *daemon) register(ctx context.Context, path string) Response {
	if path == "" {
		path = "."
	}
	repo, e := d.git.Open(ctx, path)
	if e != nil {
		return fail(e)
	}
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

func (d *daemon) unregister(ctx context.Context, path string) Response {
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

func (d *daemon) validate(ctx context.Context, path string) Response {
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

func (d *daemon) status(ctx context.Context, path string) Response {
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
	byBranch := make(map[domain.Branch]int, len(s.Plans))
	for i := range s.Plans {
		byBranch[s.Plans[i].Branch] = i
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
			remoteSHA, found, err := repo.RemoteSHA(ctx, doc.Plan.Push.Remote, doc.Plan.Branch)
			if err != nil {
				return fail(err)
			}
			localSHA, hasLocal, err := repo.Ref(ctx, doc.Plan.Branch)
			if err != nil {
				return fail(err)
			}
			push := &domain.PushStatus{Remote: doc.Plan.Push.Remote, Desired: doc.Plan.Push.State}
			if hasLocal {
				push.LocalSHA = localSHA
			}
			if found {
				push.RemoteSHA = remoteSHA
			}
			ps.Push = push
		}
		if pr, found, err := d.store.PullRequest(ctx, repo.RootPath(), doc.Plan.Branch); err != nil {
			return fail(err)
		} else if found {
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

func (d *daemon) events(ctx context.Context, path string, after int64) Response {
	if path == "" {
		path = "."
	}
	repo, e := d.git.Open(ctx, path)
	if e != nil {
		return fail(e)
	}
	events, e := d.store.Events(ctx, repo.RootPath(), after)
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
	return Response{OK: true, Lines: lines}
}

func (d *daemon) watch(ctx context.Context) {
	ticker := time.NewTicker(15 * time.Second)
	defer ticker.Stop()
	watcher, e := fsnotify.NewWatcher()
	if e != nil {
		slog.Error("create filesystem watcher", "error", e)
		watcher = nil
	} else {
		defer func() {
			if closeErr := watcher.Close(); closeErr != nil {
				slog.Error("close filesystem watcher", "error", closeErr)
			}
		}()
	}
	known := map[string]bool{}
	var wg sync.WaitGroup
	type retryState struct {
		delay time.Duration
		next  time.Time
	}
	var retryMu sync.Mutex
	retries := make(map[string]retryState)
	run := func(force bool) {
		if ctx.Err() != nil {
			return
		}
		repos, e := d.store.Repositories(ctx)
		if e != nil {
			slog.Error("list repositories", "error", e)
			return
		}
		live := map[string]bool{}
		for _, r := range repos {
			live[r.Path] = true
			retryMu.Lock()
			retry := retries[r.Path]
			if force {
				retry.next = time.Time{}
				retries[r.Path] = retry
			}
			blocked := time.Now().Before(retry.next)
			retryMu.Unlock()
			if blocked {
				continue
			}
			wp := filepath.Join(r.Path, ".gitform")
			if watcher != nil && !known[wp] {
				if e = watcher.Add(wp); e == nil {
					known[wp] = true
				} else if !os.IsNotExist(e) {
					slog.Warn("watch declarations", "path", wp, "error", e)
				}
			}
			key := r.CommonDir
			if key == "" {
				key = r.Path
			}
			lock := d.lock(key)
			if !lock.TryLock() {
				continue
			}
			wg.Add(1)
			go func(root string, l *sync.Mutex) {
				defer wg.Done()
				defer l.Unlock()
				if err := d.engine.ReconcileRepository(ctx, root); err != nil {
					retryMu.Lock()
					state := retries[root]
					if state.delay == 0 {
						state.delay = 15 * time.Second
					} else {
						state.delay *= 2
					}
					if state.delay > 5*time.Minute {
						state.delay = 5 * time.Minute
					}
					state.next = time.Now().Add(state.delay)
					retries[root] = state
					retryMu.Unlock()
					slog.Error("reconcile failed; retry scheduled", "repository", root, "retry_after", state.delay, "error", err)
					return
				}
				retryMu.Lock()
				delete(retries, root)
				retryMu.Unlock()
			}(r.Path, lock)
		}
		for wp := range known {
			if !live[filepath.Dir(wp)] {
				if watcher != nil {
					_ = watcher.Remove(wp)
				}
				delete(known, wp)
			}
		}
	}
	run(false)
	for {
		if watcher == nil {
			select {
			case <-ctx.Done():
				wg.Wait()
				return
			case <-ticker.C:
				run(false)
			}
			continue
		}
		select {
		case <-ctx.Done():
			wg.Wait()
			return
		case <-ticker.C:
			run(false)
		case event, ok := <-watcher.Events:
			if !ok {
				watcher = nil
				continue
			}
			if event.Op&(fsnotify.Write|fsnotify.Create|fsnotify.Rename|fsnotify.Remove) != 0 {
				run(true)
			}
		case err, ok := <-watcher.Errors:
			if ok {
				slog.Warn("filesystem watcher error", "error", err)
			}
		}
	}
}

func fail(e error) Response {
	return Response{Message: e.Error()}
}
