package monitor

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"github.com/kimata1007/gitform/internal/adapter/sqlite"
	"github.com/kimata1007/gitform/internal/application"
	"github.com/kimata1007/gitform/internal/domain"
)

type observedGitHub struct {
	application.GitHub
	record domain.PullRequestRecord
	getErr error
}

func (g observedGitHub) GetPullRequest(context.Context, domain.RepositoryID, domain.PullRequestID, int) (domain.PullRequestRecord, error) {
	return g.record, g.getErr
}

type observedStore struct {
	application.StateStore
	record domain.PullRequestRecord
	events []domain.Event
	err    error
}

func (s *observedStore) RecordPullRequestObservation(_ context.Context, _ domain.PullRequestRecord, record domain.PullRequestRecord, event domain.Event) error {
	if s.err != nil {
		return s.err
	}
	s.record = record
	s.events = append(s.events, event)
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

func TestObservePersistsClosure(t *testing.T) {
	current := domain.PullRequestRecord{ID: "PR_1", Number: 1, RepositoryID: "42", HeadRepositoryID: "42", Head: "feature", Base: "main", State: "open"}
	observed := current
	observed.State = "closed"
	store := &observedStore{record: current}
	service := Service{GitHub: observedGitHub{record: observed}, Store: store}
	got, err := service.Observe(t.Context(), "42", "42", "feature", current)
	if err != nil || got != observed {
		t.Fatalf("closure observation: got=%+v err=%v", got, err)
	}
	if store.record != observed || len(store.events) != 1 || store.events[0].Kind != domain.EventPullRequest {
		t.Fatalf("closure was not recorded: record=%+v events=%+v", store.record, store.events)
	}
}

func TestObservePropagatesSafetyFailures(t *testing.T) {
	current := domain.PullRequestRecord{ID: "PR_1", Number: 1, RepositoryID: "42", HeadRepositoryID: "42", Head: "feature", Base: "main", State: "open"}
	observed := current
	observed.State = "merged"
	failure := errors.New("unavailable")
	for _, tc := range []struct {
		name   string
		github observedGitHub
		store  *observedStore
	}{
		{name: "github", github: observedGitHub{getErr: failure}, store: &observedStore{record: current}},
		{name: "storage", github: observedGitHub{record: observed}, store: &observedStore{record: current, err: failure}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			service := Service{GitHub: tc.github, Store: tc.store}
			if _, err := service.Observe(t.Context(), "42", "42", "feature", current); !errors.Is(err, failure) {
				t.Fatalf("safety check must fail: %v", err)
			}
			if tc.store.record != current || len(tc.store.events) != 0 {
				t.Fatalf("failure changed stored state: %+v", tc.store)
			}
		})
	}
}

func TestObserveKeepsRepeatedTransitionsAtSameSHA(t *testing.T) {
	ctx := t.Context()
	store, err := sqlite.Open(ctx, filepath.Join(t.TempDir(), "controller.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	current := domain.PullRequestRecord{ID: "PR_1", Number: 1, RepositoryID: "42", HeadRepositoryID: "42", Head: "feature", Base: "main", State: "open", HeadSHA: "same-sha"}
	if err := store.SavePullRequestState(ctx, "42", "feature", current); err != nil {
		t.Fatal(err)
	}
	for _, next := range []string{"closed", "open", "closed"} {
		observed := current
		observed.State = next
		service := Service{GitHub: observedGitHub{record: observed}, Store: store}
		if _, err := service.Observe(ctx, "42", "42", "feature", current); err != nil {
			t.Fatal(err)
		}
		// A stale retry after successful persistence must not emit another event.
		if _, err := service.Observe(ctx, "42", "42", "feature", current); err != nil {
			t.Fatal(err)
		}
		current = observed
	}
	events, err := store.Events(ctx, "42", 0)
	if err != nil || len(events) != 3 {
		t.Fatalf("expected three transitions, got %d, err=%v", len(events), err)
	}
}
