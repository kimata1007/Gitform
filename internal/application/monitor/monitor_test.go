package monitor

import (
	"context"
	"errors"
	"testing"

	"github.com/kimata1007/gitform/internal/application"
	"github.com/kimata1007/gitform/internal/domain"
)

type observedGitHub struct {
	application.GitHub
	record     domain.PullRequestRecord
	observeErr error
}

func (g observedGitHub) GetPullRequest(context.Context, domain.RepositoryID, domain.PullRequestID, int) (domain.PullRequestRecord, error) {
	return g.record, nil
}

func (g observedGitHub) ObservePullRequest(context.Context, domain.RepositoryID, domain.PullRequestRecord) ([]domain.Event, error) {
	return nil, g.observeErr
}

type observedStore struct {
	application.StateStore
	record domain.PullRequestRecord
	events []domain.Event
}

func (s *observedStore) SavePullRequestState(_ context.Context, _ string, _ domain.Branch, record domain.PullRequestRecord) error {
	s.record = record
	return nil
}

func (s *observedStore) AppendEvent(_ context.Context, event domain.Event) error {
	s.events = append(s.events, event)
	return nil
}

func TestObserveRejectsRetargetedPullRequest(t *testing.T) {
	current := domain.PullRequestRecord{ID: "PR_1", Number: 1, RepositoryID: "42", HeadRepositoryID: "42", Head: "feature", Base: "main", State: "open"}
	observed := current
	observed.Base = "other"
	store := &observedStore{record: current}
	service := Service{GitHub: observedGitHub{record: observed}, Store: store}
	if _, err := service.Observe(t.Context(), "42", "42", "feature", current); err == nil {
		t.Fatal("accepted a PR that no longer matches the recorded target")
	}
	if store.record != current || len(store.events) != 0 {
		t.Fatalf("identity mismatch altered stored state: record=%+v events=%+v", store.record, store.events)
	}
}

func TestObservePersistsClosureBeforeRequestingCI(t *testing.T) {
	current := domain.PullRequestRecord{ID: "PR_1", Number: 1, RepositoryID: "42", HeadRepositoryID: "42", Head: "feature", Base: "main", State: "open"}
	observed := current
	observed.State = "closed"
	outage := errors.New("CI is unavailable")
	store := &observedStore{record: current}
	service := Service{GitHub: observedGitHub{record: observed, observeErr: outage}, Store: store}
	if _, err := service.Observe(t.Context(), "42", "42", "feature", current); !errors.Is(err, outage) {
		t.Fatalf("expected observable CI failure: %v", err)
	}
	if store.record != observed || len(store.events) != 1 || store.events[0].Kind != domain.EventPullRequest {
		t.Fatalf("closure was lost on CI outage: record=%+v events=%+v", store.record, store.events)
	}
}
