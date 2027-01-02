package monitor

import (
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	githubadapter "github.com/kimata1007/gitform/internal/adapter/github"
	"github.com/kimata1007/gitform/internal/domain"
)

type transportFunc func(*http.Request) (*http.Response, error)

func (f transportFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func TestObserveQueriesOnlyPullRequestState(t *testing.T) {
	var paths []string
	client := githubadapter.New(&http.Client{Transport: transportFunc(func(r *http.Request) (*http.Response, error) {
		paths = append(paths, r.URL.Path)
		var body string
		switch r.URL.Path {
		case "/repos/acme/demo":
			body = `{"id":42,"name":"demo","owner":{"login":"acme"}}`
		case "/repos/acme/demo/pulls/17":
			body = `{"id":123,"node_id":"PR_node17","number":17,"state":"open","head":{"ref":"feature","sha":"abc","repo":{"id":42}},"base":{"ref":"main"}}`
		default:
			return nil, fmt.Errorf("unexpected GitHub API request: %s", r.URL.Path)
		}
		return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
	})})
	ctx := t.Context()
	id, err := client.RepositoryID(ctx, "https://github.com/acme/demo.git")
	if err != nil {
		t.Fatal(err)
	}
	current := domain.PullRequestRecord{ID: "PR_node17", Number: 17, RepositoryID: id, HeadRepositoryID: id, Head: "feature", Base: "main", State: "open", HeadSHA: "abc"}
	service := Service{GitHub: client, Store: &observedStore{record: current}}
	if _, err := service.Observe(ctx, "repo", id, "feature", current); err != nil {
		t.Fatal(err)
	}
	if len(paths) != 2 || paths[0] != "/repos/acme/demo" || paths[1] != "/repos/acme/demo/pulls/17" {
		t.Fatalf("unexpected requests: %v", paths)
	}
}
