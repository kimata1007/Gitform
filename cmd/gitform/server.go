package main

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/kimata1007/gitform/internal/adapter/filesystem"
	gitadapter "github.com/kimata1007/gitform/internal/adapter/git"
	ghadapter "github.com/kimata1007/gitform/internal/adapter/github"
	httpadapter "github.com/kimata1007/gitform/internal/adapter/http"
	"github.com/kimata1007/gitform/internal/adapter/sqlite"
	"github.com/kimata1007/gitform/internal/api"
	"github.com/kimata1007/gitform/internal/application"
	"github.com/kimata1007/gitform/internal/application/apply"
	"github.com/kimata1007/gitform/internal/application/management"
	"github.com/kimata1007/gitform/internal/application/monitor"
	"github.com/kimata1007/gitform/internal/application/reconcile"
)

func serve() error {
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
	files := filesystem.Adapter{}
	git := gitadapter.Adapter{}
	applier := &apply.Engine{Files: files, GitHub: githubClient, Store: store}
	monitorService := &monitor.Service{GitHub: githubClient, Store: store}
	engine := &reconcile.Service{Apply: applier, Monitor: monitorService, Files: files, Git: git, GitHub: githubClient, Store: store}
	d := management.New(store, files, git, engine)
	watchDone := make(chan struct{})
	go func() {
		defer close(watchDone)
		d.Watch(ctx)
	}()
	err = httpadapter.Serve(ctx, func(parent context.Context, q api.Request) api.Response {
		ctx, stop := context.WithTimeout(parent, 30*time.Second)
		defer stop()
		var result management.Response
		switch q.Action {
		case "ping":
			return api.Response{OK: true, Message: "running"}
		case "stop":
			cancel()
			return api.Response{OK: true, Message: "stopping"}
		case "register":
			result = d.Register(ctx, q.Path)
		case "unregister":
			result = d.Unregister(ctx, q.Path)
		case "validate":
			result = d.Validate(ctx, q.Path)
		case "status":
			result = d.Status(ctx, q.Path)
			if gh != nil {
				result.Lines = append(result.Lines, gh.AuthenticationStatus()...)
			}
		case "events":
			result = d.Events(ctx, q.Path, q.After)
		case "logs":
			return api.Response{Message: "logs are available from server output"}
		}
		return api.Response{OK: result.OK, Message: result.Message, Lines: result.Lines}
	})
	cancel()
	<-watchDone
	if errors.Is(err, context.Canceled) {
		return nil
	}
	return err
}
