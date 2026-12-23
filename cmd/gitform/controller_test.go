package main

import (
	"context"
	"errors"
	"testing"

	"github.com/kimata1007/gitform/internal/application"
	"github.com/kimata1007/gitform/internal/domain"
)

type transferRepo struct {
	application.GitRepository
	refs       map[domain.Branch]domain.CommitSHA
	failure    error
	defaultSHA domain.CommitSHA
}

func (r transferRepo) ValidateBranch(_ context.Context, branch domain.Branch) error {
	if branch == "invalid" {
		return errors.New("invalid branch")
	}
	return nil
}

func (r transferRepo) RemoteSHA(_ context.Context, _ string, branch domain.Branch) (domain.CommitSHA, bool, error) {
	sha, found := r.refs[branch]
	return sha, found, r.failure
}

func (r transferRepo) RemoteDefaultSHA(_ context.Context, _ string) (domain.CommitSHA, bool, error) {
	return r.defaultSHA, r.defaultSHA != "", r.failure
}

func TestTransferBase(t *testing.T) {
	plan := domain.Plan{Branch: "feature", PullRequest: &domain.PullRequest{Base: "main"}}
	repo := transferRepo{refs: map[domain.Branch]domain.CommitSHA{"main": "main-sha"}}
	sha, err := transferBase(t.Context(), repo, plan)
	if err != nil || sha != "main-sha" {
		t.Fatalf("new branch base = %q, %v", sha, err)
	}
	repo.defaultSHA = "default-sha"
	sha, err = transferBase(t.Context(), repo, domain.Plan{Branch: "new"})
	if err != nil || sha != "default-sha" {
		t.Fatalf("push-only branch base = %q, %v", sha, err)
	}
	sha, err = transferBase(t.Context(), repo, domain.Plan{Branch: "new", PullRequest: &domain.PullRequest{Base: "missing"}})
	if err != nil || sha != "default-sha" {
		t.Fatalf("missing PR base fallback = %q, %v", sha, err)
	}
	repo.refs["feature"] = "feature-sha"
	sha, err = transferBase(t.Context(), repo, plan)
	if err != nil || sha != "feature-sha" {
		t.Fatalf("existing branch base = %q, %v", sha, err)
	}
	delete(repo.refs, "feature")
	plan.PullRequest.Base = "invalid"
	if _, err = transferBase(t.Context(), repo, plan); err == nil {
		t.Fatal("invalid base accepted")
	}
	repo.failure = errors.New("remote unavailable")
	if _, err = transferBase(t.Context(), repo, plan); !errors.Is(err, repo.failure) {
		t.Fatalf("remote failure = %v", err)
	}
}
