package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/kimata1007/gitform/internal/agent"
	"github.com/kimata1007/gitform/internal/domain"
)

func executeCommand(ctx context.Context, args ...string) (*bytes.Buffer, error) {
	cmd := newRoot()
	output := &bytes.Buffer{}
	cmd.SetOut(output)
	cmd.SetErr(&bytes.Buffer{})
	cmd.SetArgs(args)
	return output, cmd.ExecuteContext(ctx)
}

func TestRootHelpVersionAndArgumentValidation(t *testing.T) {
	output, err := executeCommand(context.Background(), "--help")
	if err != nil || !strings.Contains(output.String(), "Available Commands:") || !strings.Contains(output.String(), "completion") {
		t.Fatalf("help=(%q,%v)", output.String(), err)
	}
	oldVersion := Version
	Version = "test-version"
	t.Cleanup(func() { Version = oldVersion })
	output, err = executeCommand(context.Background(), "--version")
	if err != nil || !strings.Contains(output.String(), "test-version") {
		t.Fatalf("version=(%q,%v)", output.String(), err)
	}
	if _, err = executeCommand(context.Background(), "status", "extra"); err == nil {
		t.Fatal("status accepted an unexpected argument")
	}
}

func TestStatusJSONUsesAgentIPCAndTypedStatus(t *testing.T) {
	previous := sendRequest
	t.Cleanup(func() { sendRequest = previous })
	called := false
	sendRequest = func(_ context.Context, req agent.Request) (agent.Response, error) {
		called = true
		if req.Action != "status" || req.Path != "." {
			t.Fatalf("unexpected IPC request: %+v", req)
		}
		status := domain.RepositoryStatus{Repository: "/repo", Plans: []domain.PlanStatus{{Branch: "feature", Commits: []domain.CommitStatus{{ID: "commit-one", State: domain.CommitReady, SHA: "abc123"}}}}}
		encoded, err := json.Marshal(status)
		return agent.Response{OK: true, Lines: []string{string(encoded)}}, err
	}
	output, err := executeCommand(context.Background(), "status", "--json")
	if err != nil || !called {
		t.Fatalf("status --json=(%q,%v), called=%t", output.String(), err, called)
	}
	var got domain.RepositoryStatus
	if err = json.Unmarshal(output.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.Repository != "/repo" || len(got.Plans) != 1 || got.Plans[0].Commits[0].SHA != "abc123" {
		t.Fatalf("status payload=%+v", got)
	}
}

func TestEventsJSONAfterAndFollowCancellation(t *testing.T) {
	previous := sendRequest
	t.Cleanup(func() { sendRequest = previous })
	called := false
	event := domain.Event{ID: 9, Repository: "/repo", Branch: "feature", Kind: domain.EventCommit, CommitSHA: "abc123"}
	encoded, err := json.Marshal(event)
	if err != nil {
		t.Fatal(err)
	}
	sendRequest = func(_ context.Context, req agent.Request) (agent.Response, error) {
		called = true
		if req.Action != "events" || req.After != 3 {
			t.Fatalf("unexpected events IPC request: %+v", req)
		}
		return agent.Response{OK: true, Lines: []string{string(encoded)}}, nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	timer := time.AfterFunc(100*time.Millisecond, cancel)
	defer timer.Stop()
	output, err := executeCommand(ctx, "events", "--json", "--after", "3", "--follow")
	if err != context.Canceled || !called {
		t.Fatalf("events follow=(%q,%v), called=%t", output.String(), err, called)
	}
	var got domain.Event
	if err = json.Unmarshal(bytes.TrimSpace(output.Bytes()), &got); err != nil {
		t.Fatalf("events output is not a JSON line: %v", err)
	}
	if got.ID != event.ID {
		t.Fatalf("event id=%d, want %d", got.ID, event.ID)
	}
}

func TestEventsRejectNegativeCursorBeforeIPC(t *testing.T) {
	previous := sendRequest
	t.Cleanup(func() { sendRequest = previous })
	called := false
	sendRequest = func(context.Context, agent.Request) (agent.Response, error) {
		called = true
		return agent.Response{}, nil
	}
	_, err := executeCommand(context.Background(), "events", "--after", "-1")
	if err == nil || called {
		t.Fatalf("negative cursor error=%v, IPC called=%t", err, called)
	}
}
