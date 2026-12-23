package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"sync"
	"syscall"
	"time"

	"github.com/kimata1007/gitform/internal/adapter/filesystem"
	gitadapter "github.com/kimata1007/gitform/internal/adapter/git"
	ghadapter "github.com/kimata1007/gitform/internal/adapter/github"
	"github.com/kimata1007/gitform/internal/adapter/githubremote"
	httpadapter "github.com/kimata1007/gitform/internal/adapter/http"
	"github.com/kimata1007/gitform/internal/adapter/sqlite"
	"github.com/kimata1007/gitform/internal/api"
	"github.com/kimata1007/gitform/internal/application"
	"github.com/kimata1007/gitform/internal/application/apply"
	"github.com/kimata1007/gitform/internal/application/monitor"
	"github.com/kimata1007/gitform/internal/application/reconcile"
	"github.com/kimata1007/gitform/internal/config"
	"github.com/kimata1007/gitform/internal/domain"
)

func serveController() (result error) {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	auth, err := config.GitHubApp()
	if err != nil {
		return err
	}
	app, err := ghadapter.NewApp(auth.AppID, auth.InstallationID, auth.PrivateKeyFile)
	if err != nil {
		return err
	}
	base, err := os.UserConfigDir()
	if err != nil {
		return err
	}
	db := config.Env("GITFORM_CONTROLLER_DB_PATH", filepath.Join(base, "gitform", "controller", "state.db"))
	store, err := sqlite.Open(ctx, db)
	if err != nil {
		return err
	}
	defer func() {
		result = errors.Join(result, store.Close())
	}()
	github := app.Client()
	observer := &monitor.Service{GitHub: github, Store: store}
	service := &reconcile.Service{
		Apply: &apply.Engine{GitHub: github, Store: store}, Monitor: observer,
		GitHub: github, Store: store, RemoteOnly: true,
	}
	controller := &controllerServer{service: service, tokens: app}
	done := make(chan struct{})
	go func() {
		defer close(done)
		controller.watch(ctx)
	}()
	err = httpadapter.ServeController(ctx, db+".lock", controller.handle)
	cancel()
	<-done
	return err
}

type controllerServer struct {
	service *reconcile.Service
	tokens  gitadapter.TokenProvider
	locks   sync.Map
}

func (s *controllerServer) lock(ctx context.Context, key string) (func(), error) {
	value, _ := s.locks.LoadOrStore(key, make(chan struct{}, 1))
	sem := value.(chan struct{})
	select {
	case sem <- struct{}{}:
		return func() {
			<-sem
		}, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// transferBase chooses an existing remote commit to omit from the incoming pack.
func transferBase(ctx context.Context, repo application.GitRepository, plan domain.Plan) (domain.CommitSHA, error) {
	if err := repo.ValidateBranch(ctx, plan.Branch); err != nil {
		return "", err
	}
	sha, found, err := repo.RemoteSHA(ctx, "origin", plan.Branch)
	if err != nil || found {
		return sha, err
	}
	if plan.PullRequest != nil {
		base := domain.Branch(plan.PullRequest.Base)
		if err := repo.ValidateBranch(ctx, base); err != nil {
			return "", err
		}
		sha, found, err = repo.RemoteSHA(ctx, "origin", base)
		if err != nil || found {
			return sha, err
		}
	}
	sha, _, err = repo.RemoteDefaultSHA(ctx, "origin")
	return sha, err
}

func (s *controllerServer) handle(parent context.Context, req api.Request) api.Response {
	ctx, cancel := context.WithTimeout(parent, 85*time.Second)
	defer cancel()
	_, _, remote, err := githubremote.Parse(req.Repository)
	if err != nil {
		return api.Response{Message: err.Error()}
	}
	id, err := s.service.GitHub.RepositoryID(ctx, remote)
	if err != nil {
		return api.Response{Message: err.Error()}
	}
	if req.RepositoryID != "" && req.RepositoryID != string(id) {
		return api.Response{Message: "GitHub repository identity changed"}
	}
	key := string(id)
	unlock, err := s.lock(ctx, key)
	if err != nil {
		return api.Response{Message: err.Error()}
	}
	defer unlock()
	if req.Action == "remote-view" {
		return s.view(ctx, key, req.After)
	}
	doc, err := filesystem.DecodePlan("declaration", req.Declaration)
	if err != nil {
		return api.Response{Message: "invalid declaration"}
	}
	if req.Path != "" || len(req.Pack) > api.MaxPackSize || (req.Action == "check" && (req.Head != "" || len(req.Pack) != 0)) {
		return api.Response{Message: "invalid controller request"}
	}
	if req.Head != "" && (doc.Plan.Push == nil || doc.Plan.Push.State != domain.PushReady) {
		return api.Response{Message: "object transfer requires a ready push"}
	}
	if doc.Plan.Push != nil {
		doc.Plan.Push.Remote = "origin"
	}
	if req.Action == "base" {
		if doc.Plan.Push == nil || doc.Plan.Push.State != domain.PushReady || req.Head != "" || len(req.Pack) != 0 {
			return api.Response{Message: "base requires a ready push declaration"}
		}
		repo, cleanup, err := gitadapter.ReceivePack(ctx, s.tokens, remote, "", nil)
		if err != nil {
			return api.Response{Message: err.Error()}
		}
		defer func() { _ = cleanup() }()
		base, err := transferBase(ctx, repo, doc.Plan)
		if err != nil {
			return api.Response{Message: err.Error()}
		}
		return api.Response{OK: true, Base: string(base)}
	}
	var bases []domain.CommitSHA
	if req.Base != "" {
		if req.Action != "apply" || req.Head == "" {
			return api.Response{Message: "invalid base"}
		}
		bases = append(bases, domain.CommitSHA(req.Base))
	}
	repo, closeRepo, err := gitadapter.ReceivePack(ctx, s.tokens, remote, domain.CommitSHA(req.Head), req.Pack, bases...)
	if err != nil {
		return api.Response{Message: err.Error()}
	}
	defer func() {
		if err := closeRepo(); err != nil {
			slog.Error("remove temporary object store", "error", err)
		}
	}()
	err = repo.ValidateBranch(ctx, doc.Plan.Branch)
	if err == nil && doc.Plan.PullRequest != nil {
		err = repo.ValidateBranch(ctx, domain.Branch(doc.Plan.PullRequest.Base))
	}
	if err == nil {
		err = s.service.Store.RegisterRepository(ctx, domain.Repository{Path: key, GitHubID: id, RemoteURL: remote})
	}
	if prior := req.PriorPullRequest; err == nil && prior != nil {
		if req.Action != "check" || req.RepositoryID == "" {
			return api.Response{Message: "legacy pull request binding requires an identified repository check"}
		}
		err = s.service.AdoptPullRequest(ctx, key, id, doc.Plan.Branch, domain.PullRequestIdentity{ID: domain.PullRequestID(prior.ID), Number: prior.Number, Base: domain.Branch(prior.Base)})
	}
	if err == nil {
		if req.Action == "check" {
			err = s.service.CheckRemote(ctx, repo, key, id, doc)
		} else {
			err = s.service.ApplyRemote(ctx, repo, key, id, doc)
		}
	}
	if err != nil {
		return api.Response{RepositoryID: key, Message: err.Error()}
	}
	return api.Response{RepositoryID: key, OK: true}
}

func (s *controllerServer) watch(ctx context.Context) {
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			repos, err := s.service.Store.Repositories(ctx)
			if err != nil {
				slog.Error("list controller repositories", "error", err)
				continue
			}
			var wg sync.WaitGroup
			for _, repo := range repos {
				wg.Go(func() {
					pollCtx, cancel := context.WithTimeout(ctx, 25*time.Second)
					defer cancel()
					if err := s.observe(pollCtx, repo); err != nil {
						slog.Error("monitor remote repository", "repository_id", repo.GitHubID, "error", err)
					}
				})
			}
			wg.Wait()
		}
	}
}

func (s *controllerServer) observe(ctx context.Context, repo domain.Repository) (result error) {
	unlock, err := s.lock(ctx, repo.Path)
	if err != nil {
		return err
	}
	defer unlock()
	status, err := s.service.Store.Status(ctx, repo.Path)
	if err != nil {
		return err
	}
	git, cleanup, err := gitadapter.ReceivePack(ctx, s.tokens, repo.RemoteURL, "", nil)
	if err != nil {
		return err
	}
	defer func() {
		result = errors.Join(result, cleanup())
	}()
	lastRef, err := s.service.Store.LatestRemoteRefs(ctx, repo.Path)
	if err != nil {
		return err
	}
	var failures []error
	for _, plan := range status.Plans {
		pr, found, err := s.service.Store.PullRequest(ctx, repo.Path, plan.Branch)
		if err == nil && found {
			_, err = s.service.Monitor.Observe(ctx, repo.Path, repo.GitHubID, plan.Branch, pr)
		}
		if err != nil {
			failures = append(failures, err)
		}
		head, _, err := git.RemoteSHA(ctx, "origin", plan.Branch)
		if err != nil {
			failures = append(failures, err)
			continue
		}
		previous := lastRef[plan.Branch]
		if previous.ID != 0 && previous.CommitSHA == head {
			continue
		}
		if err := s.service.Store.AppendEvent(ctx, domain.Event{
			Repository: repo.Path, Branch: plan.Branch, Kind: domain.EventRemoteRef,
			CommitSHA: head, Payload: fmt.Sprintf("previous_event=%d", previous.ID),
		}); err != nil {
			failures = append(failures, err)
		}
	}
	return errors.Join(failures...)
}
