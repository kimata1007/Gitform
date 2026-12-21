package monitor

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/kimata1007/gitform/internal/application"
	"github.com/kimata1007/gitform/internal/domain"
)

// Service observes remote PR state independently from applying declared work.
type Service struct {
	GitHub application.GitHub
	Store  application.StateStore
}

func (s *Service) Observe(ctx context.Context, repoPath string, repoID domain.RepositoryID, branch domain.Branch, current domain.PullRequestRecord) (domain.PullRequestRecord, error) {
	observed, err := s.GitHub.GetPullRequest(ctx, repoID, current.ID, current.Number)
	if err != nil {
		return domain.PullRequestRecord{}, fmt.Errorf("observe pull request %s: %w", current.ID, err)
	}
	if observed.RepositoryID != repoID || observed.HeadRepositoryID != repoID ||
		observed.Head != branch || observed.Base != current.Base {
		return domain.PullRequestRecord{}, fmt.Errorf("pull request %s no longer matches the recorded repository and branches", current.ID)
	}
	if observed.State != current.State || observed.IsDraft != current.IsDraft || observed.HeadSHA != current.HeadSHA || observed.Title != current.Title || observed.Body != current.Body {
		payload, _ := json.Marshal(map[string]any{"state": observed.State, "draft": observed.IsDraft, "head_sha": observed.HeadSHA, "title_changed": observed.Title != current.Title, "body_changed": observed.Body != current.Body})
		if err = s.Store.AppendEvent(ctx, domain.Event{Time: time.Now().UTC(), Repository: repoPath, Branch: branch, Kind: domain.EventPullRequest, PullRequestID: observed.ID, PullRequestNumber: observed.Number, CommitSHA: observed.HeadSHA, Payload: string(payload)}); err != nil {
			return domain.PullRequestRecord{}, err
		}
		if err = s.Store.SavePullRequestState(ctx, repoPath, branch, observed); err != nil {
			return domain.PullRequestRecord{}, err
		}
	}
	events, err := s.GitHub.ObservePullRequest(ctx, repoID, observed)
	if err != nil {
		return domain.PullRequestRecord{}, fmt.Errorf("observe CI and reviews for pull request %s: %w", current.ID, err)
	}
	for _, event := range events {
		event.Repository = repoPath
		if event.Branch == "" {
			event.Branch = branch
		}
		if err = s.Store.AppendEvent(ctx, event); err != nil {
			return domain.PullRequestRecord{}, err
		}
	}
	return observed, nil
}
