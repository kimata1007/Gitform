package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kimata1007/gitform/internal/api"
	"github.com/kimata1007/gitform/internal/domain"
)

func executeCommand(ctx context.Context, args ...string) (*bytes.Buffer, error) {
	cmd := newRoot(nil)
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

func TestStatusJSONUsesAgentHTTPAndTypedStatus(t *testing.T) {
	previous := sendRequest
	t.Cleanup(func() { sendRequest = previous })
	called := false
	sendRequest = func(_ context.Context, req api.Request) (api.Response, error) {
		called = true
		if req.Action != "status" || req.Path != "." {
			t.Fatalf("unexpected HTTP request: %+v", req)
		}
		status := domain.RepositoryStatus{Repository: "/repo", Plans: []domain.PlanStatus{{Branch: "feature", Commits: []domain.CommitStatus{{ID: "commit-one", State: domain.CommitReady, SHA: "abc123"}}}}}
		encoded, err := json.Marshal(status)
		return api.Response{OK: true, Lines: []string{string(encoded)}}, err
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
	sendRequest = func(_ context.Context, req api.Request) (api.Response, error) {
		called = true
		if req.Action != "events" || req.After != 3 {
			t.Fatalf("unexpected events HTTP request: %+v", req)
		}
		return api.Response{OK: true, Lines: []string{string(encoded)}}, nil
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

func TestEventsRejectNegativeCursorBeforeHTTP(t *testing.T) {
	previous := sendRequest
	t.Cleanup(func() { sendRequest = previous })
	called := false
	sendRequest = func(context.Context, api.Request) (api.Response, error) {
		called = true
		return api.Response{}, nil
	}
	_, err := executeCommand(context.Background(), "events", "--after", "-1")
	if err == nil || called {
		t.Fatalf("negative cursor error=%v, HTTP called=%t", err, called)
	}
}

func TestEventsDrainsShortPagesWithoutFollow(t *testing.T) {
	previous := sendRequest
	t.Cleanup(func() { sendRequest = previous })
	var cursors []int64
	sendRequest = func(_ context.Context, req api.Request) (api.Response, error) {
		cursors = append(cursors, req.After)
		switch req.After {
		case 0:
			return api.Response{OK: true, More: true, Lines: []string{`{"id":4}`}}, nil
		case 4:
			return api.Response{OK: true, Lines: []string{`{"id":9}`}}, nil
		default:
			t.Fatalf("unexpected cursor: %d", req.After)
			return api.Response{}, nil
		}
	}
	output, err := executeCommand(t.Context(), "events")
	if err != nil || output.String() != "{\"id\":4}\n{\"id\":9}\n" || len(cursors) != 2 {
		t.Fatalf("events output=%q cursors=%v err=%v", output, cursors, err)
	}
}

func TestRegisterMultipleRepositories(t *testing.T) {
	previous := sendRequest
	t.Cleanup(func() { sendRequest = previous })
	t.Chdir(t.TempDir())

	for _, tc := range []struct {
		name  string
		paths []string
		want  []string
	}{
		{name: "current repository", want: []string{"."}},
		{name: "continue after failure", paths: []string{"repo a", "missing", "repo-b"}, want: []string{"repo a", "missing", "repo-b"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			failure := errors.New("repository missing")
			var requested []string
			var wantPaths []string
			var wantOutput strings.Builder
			for _, path := range tc.want {
				absolutePath, err := filepath.Abs(path)
				if err != nil {
					t.Fatal(err)
				}
				wantPaths = append(wantPaths, absolutePath)
				if path != "missing" {
					wantOutput.WriteString("registered " + absolutePath + "\n")
				}
			}
			sendRequest = func(_ context.Context, req api.Request) (api.Response, error) {
				switch req.Action {
				case "ping":
					return api.Response{OK: true}, nil
				case "register":
					requested = append(requested, req.Path)
					if filepath.Base(req.Path) == "missing" {
						return api.Response{}, failure
					}
					return api.Response{OK: true, Message: "registered " + req.Path}, nil
				default:
					t.Fatalf("unexpected request: %+v", req)
					return api.Response{}, nil
				}
			}
			output, err := executeCommand(context.Background(), append([]string{"register"}, tc.paths...)...)
			if slices.Contains(tc.paths, "missing") {
				if !errors.Is(err, failure) || !strings.Contains(err.Error(), "register \"missing\"") {
					t.Fatalf("register error = %v", err)
				}
			} else if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(requested, wantPaths) || output.String() != wantOutput.String() {
				t.Fatalf("requested = %v, output = %q; want %v, %q", requested, output, wantPaths, wantOutput.String())
			}
		})
	}
}
