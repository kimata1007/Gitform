package github

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"

	gh "github.com/google/go-github/v93/github"

	"github.com/kimata1007/gitform/internal/domain"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func mockResponse(req *http.Request, status int, header http.Header, body any) *http.Response {
	b, _ := json.Marshal(body)
	if header == nil {
		header = make(http.Header)
	}
	header.Set("Content-Type", "application/json")
	return &http.Response{StatusCode: status, Header: header, Body: io.NopCloser(strings.NewReader(string(b))), Request: req}
}

func TestFindPullRequestsPaginatesAndFiltersHeadRepository(t *testing.T) {
	pageCount := 0
	httpClient := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path == "/repos/acme/demo" {
			return mockResponse(r, 200, nil, map[string]any{"id": 42, "name": "demo", "owner": map[string]any{"login": "acme"}}), nil
		}
		if r.URL.Path != "/repos/acme/demo/pulls" {
			t.Errorf("path=%s", r.URL.Path)
		}
		if r.URL.Query().Get("state") != "all" {
			t.Errorf("state=%q", r.URL.Query().Get("state"))
		}
		pageCount++
		header := make(http.Header)
		page := r.URL.Query().Get("page")
		if page == "1" {
			next := *r.URL
			query := next.Query()
			query.Set("page", "2")
			next.RawQuery = query.Encode()
			header.Set("Link", fmt.Sprintf("<%s>; rel=\"next\"", next.String()))
		}
		var prs []map[string]any
		if page == "1" {
			prs = []map[string]any{mapPR(1, 42, "acme", "feature", "main", "open")}
		} else {
			prs = []map[string]any{mapPR(2, 99, "fork", "feature", "main", "open"), mapPR(3, 42, "acme", "feature", "main", "open")}
		}
		return mockResponse(r, 200, header, prs), nil
	})}
	client := New(httpClient)
	id, err := client.RepositoryID(context.Background(), "https://github.com/acme/demo.git")
	if err != nil {
		t.Fatal(err)
	}
	got, err := client.FindPullRequests(context.Background(), id, "feature", "main")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].Number != 1 || got[1].Number != 3 {
		t.Fatalf("unexpected PRs: %+v", got)
	}
	if pageCount != 2 {
		t.Fatalf("requested %d pages, want 2", pageCount)
	}
}

func TestCreatePullRequestUsesDraftAndPersistsIDs(t *testing.T) {
	var received gh.CreatePullRequest
	httpClient := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path == "/repos/acme/demo" {
			return mockResponse(r, 200, nil, map[string]any{"id": 42, "name": "demo", "owner": map[string]any{"login": "acme"}}), nil
		}
		if r.URL.Path != "/repos/acme/demo/pulls" {
			t.Errorf("path=%s", r.URL.Path)
		}
		if err := json.NewDecoder(r.Body).Decode(&received); err != nil {
			t.Error(err)
		}
		return mockResponse(r, 201, nil, mapPR(17, 42, "acme", "feature", "main", "open")), nil
	})}
	client := New(httpClient)
	id, err := client.RepositoryID(context.Background(), "https://github.com/acme/demo.git")
	if err != nil {
		t.Fatal(err)
	}
	pr, err := client.CreatePullRequest(context.Background(), id, "feature", "main", "Title", "Body", true)
	if err != nil {
		t.Fatal(err)
	}
	if received.GetDraft() != true || received.Head != "feature" || received.Base != "main" {
		t.Fatalf("request=%s", gh.Stringify(received))
	}
	if pr.ID != "PR_node17" || pr.Number != 17 || pr.RepositoryID != "42" {
		t.Fatalf("record=%+v", pr)
	}
}

func TestObservePullRequestReportsReviewsAndEveryCheckAttemptState(t *testing.T) {
	requests := map[string]int{}
	httpClient := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		requests[r.URL.Path]++
		switch r.URL.Path {
		case "/repos/acme/demo":
			return mockResponse(r, 200, nil, map[string]any{"id": 42, "name": "demo", "owner": map[string]any{"login": "acme"}}), nil
		case "/repos/acme/demo/pulls/17/reviews":
			return mockResponse(r, 200, nil, []map[string]any{{"id": 7, "user": map[string]any{"login": "reviewer"}, "state": "APPROVED", "commit_id": "headsha", "submitted_at": "2026-12-10T10:00:00Z"}}), nil
		case "/repos/acme/demo/commits/headsha/check-runs":
			return mockResponse(r, 200, nil, map[string]any{"total_count": 2, "check_runs": []map[string]any{
				{"id": 100, "name": "build", "status": "in_progress", "html_url": "https://github.test/runs/100"},
				{"id": 101, "name": "build", "status": "completed", "conclusion": "success", "html_url": "https://github.test/runs/101"},
			}}), nil
		default:
			return nil, &url.Error{Op: "request", URL: r.URL.String(), Err: fmt.Errorf("unexpected request path")}
		}
	})}
	client := New(httpClient)
	id, err := client.RepositoryID(context.Background(), "https://github.com/acme/demo.git")
	if err != nil {
		t.Fatal(err)
	}
	events, err := client.ObservePullRequest(context.Background(), id, domain.PullRequestRecord{ID: "PR_node17", Number: 17, Head: "feature", HeadSHA: "headsha"})
	if err != nil {
		t.Fatal(err)
	}
	if requests["/repos/acme/demo/pulls/17/reviews"] != 1 || requests["/repos/acme/demo/commits/headsha/check-runs"] != 1 {
		t.Fatalf("request counts=%v", requests)
	}
	seenReview, seenRunning, seenSuccess := false, false, false
	for _, event := range events {
		switch event.Kind {
		case domain.EventReview:
			seenReview = event.CommitSHA == "headsha" && strings.Contains(event.Payload, "APPROVED")
		case domain.EventCI:
			var payload map[string]any
			if err = json.Unmarshal([]byte(event.Payload), &payload); err != nil {
				t.Fatal(err)
			}
			id, _ := payload["check_run_id"].(float64)
			switch event.CIState {
			case "in_progress":
				seenRunning = id == 100
			case "success":
				seenSuccess = id == 101
			}
		}
	}
	if !seenReview || !seenRunning || !seenSuccess {
		t.Fatalf("missing observed states: review=%t running=%t success=%t events=%+v", seenReview, seenRunning, seenSuccess, events)
	}
}

func TestRepositoryIDPreservesTypedRateLimitError(t *testing.T) {
	client := New(&http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		header := make(http.Header)
		header.Set("X-RateLimit-Remaining", "0")
		header.Set("X-RateLimit-Reset", "1796900000")
		return mockResponse(r, http.StatusForbidden, header, map[string]any{"message": "API rate limit exceeded"}), nil
	})})
	_, err := client.RepositoryID(context.Background(), "https://github.com/acme/demo.git")
	var rateLimit *gh.RateLimitError
	if !errors.As(err, &rateLimit) {
		t.Fatalf("RepositoryID() error=%T %v, want *RateLimitError", err, err)
	}
}

func mapPR(number, headRepoID int, owner, head, base, state string) map[string]any {
	return map[string]any{"id": number, "node_id": "PR_node" + strconv.Itoa(number), "number": number, "state": state, "title": "title", "body": "body", "draft": false, "head": map[string]any{"ref": head, "sha": "headsha", "repo": map[string]any{"id": headRepoID, "name": "demo", "owner": map[string]any{"login": owner}}}, "base": map[string]any{"ref": base, "repo": map[string]any{"id": 42, "name": "demo", "owner": map[string]any{"login": "acme"}}}}
}

func TestGetPullRequestResolvesStoredRepositoryIDAfterRestart(t *testing.T) {
	requests := 0
	client := New(&http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		switch r.URL.Path {
		case "/repositories/42":
			requests++
			return mockResponse(r, 200, nil, map[string]any{
				"id": 42, "owner": map[string]string{"login": "acme"}, "name": "demo",
			}), nil
		case "/repos/acme/demo/pulls/17":
			return mockResponse(r, 200, nil, mapPR(17, 42, "acme", "feature", "main", "open")), nil
		default:
			t.Errorf("unexpected API request %q", r.URL.Path)
			return nil, errors.New("unexpected request")
		}
	})})
	for range 2 {
		pr, err := client.GetPullRequest(context.Background(), "42", "PR_node17", 17)
		if err != nil || pr.Number != 17 {
			t.Fatalf("get stored pull request = %+v, %v", pr, err)
		}
	}
	if requests != 1 {
		t.Fatalf("repository requests = %d, want 1", requests)
	}
}
