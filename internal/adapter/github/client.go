package github

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os/exec"
	"path"
	"strconv"
	"strings"
	"sync"
	"time"

	gh "github.com/google/go-github/v93/github"

	"github.com/kimata1007/gitform/internal/application"
	"github.com/kimata1007/gitform/internal/domain"
)

type repoKey struct {
	owner, name, host string
	api               *gh.Client
}

type Client struct {
	api        *gh.Client
	httpClient *http.Client
	token      string
	cliAuth    bool
	mu         sync.RWMutex
	repos      map[domain.RepositoryID]repoKey
}

func New(httpClient *http.Client) *Client {
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 30 * time.Second}
	}
	api, _ := gh.NewClient(gh.WithHTTPClient(httpClient))
	return &Client{api: api, httpClient: httpClient, repos: make(map[domain.RepositoryID]repoKey)}
}

func FromGHAuth(ctx context.Context) (*Client, error) {
	cmd := exec.CommandContext(ctx, "gh", "auth", "token")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	output, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("read GitHub CLI authentication token: %w: %s", err, strings.TrimSpace(stderr.String()))
	}
	token := strings.TrimSpace(string(output))
	if token == "" {
		return nil, errors.New("GitHub CLI returned an empty authentication token")
	}
	client := New(nil).WithToken(token)
	client.cliAuth = true
	return client, nil
}

func (c *Client) WithToken(token string) *Client {
	c.token = token
	c.api, _ = gh.NewClient(gh.WithHTTPClient(c.httpClient), gh.WithAuthToken(token))
	return c
}

var _ application.GitHub = (*Client)(nil)

func (c *Client) RepositoryID(ctx context.Context, remoteURL string) (domain.RepositoryID, error) {
	owner, name, host, err := parseRemote(remoteURL)
	if err != nil {
		return "", err
	}
	client := c.api
	if host != "github.com" {
		base := &url.URL{Scheme: "https", Host: host}
		opts := []gh.ClientOptionsFunc{gh.WithHTTPClient(c.httpClient), gh.WithEnterpriseURLs(base.String(), base.String())}
		token := c.token
		if c.cliAuth {
			token, err = ghAuthToken(ctx, host)
			if err != nil {
				return "", err
			}
		}
		if token != "" {
			opts = append(opts, gh.WithAuthToken(token))
		}
		var e error
		client, e = gh.NewClient(opts...)
		if e != nil {
			return "", e
		}
	}
	repository, _, err := client.Repositories.Get(ctx, owner, name)
	if err != nil {
		return "", err
	}
	id := domain.RepositoryID(strconv.FormatInt(repository.GetID(), 10))
	c.mu.Lock()
	c.repos[id] = repoKey{owner: owner, name: name, host: host, api: client}
	c.mu.Unlock()
	return id, nil
}

func ghAuthToken(ctx context.Context, host string) (string, error) {
	cmd := exec.CommandContext(ctx, "gh", "auth", "token", "--hostname", host)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("read GitHub CLI authentication token for %s: %w: %s", host, err, strings.TrimSpace(stderr.String()))
	}
	token := strings.TrimSpace(string(out))
	if token == "" {
		return "", fmt.Errorf("GitHub CLI returned an empty token for %s", host)
	}
	return token, nil
}

func parseRemote(value string) (owner, name, host string, err error) {
	u, parseErr := url.Parse(value)
	if parseErr == nil && u.Host != "" {
		parts := strings.Split(strings.Trim(path.Clean(u.Path), "/"), "/")
		if len(parts) < 2 {
			return "", "", "", errors.New("remote URL must identify an owner and repository")
		}
		return parts[len(parts)-2], strings.TrimSuffix(parts[len(parts)-1], ".git"), u.Hostname(), nil
	}
	parts := strings.SplitN(strings.TrimSuffix(value, ".git"), ":", 2)
	if len(parts) != 2 {
		return "", "", "", fmt.Errorf("unsupported GitHub remote URL %q", value)
	}
	host = strings.TrimPrefix(parts[0], "git@")
	repo := strings.Split(strings.Trim(parts[1], "/"), "/")
	if len(repo) < 2 {
		return "", "", "", errors.New("remote URL must identify an owner and repository")
	}
	return repo[len(repo)-2], repo[len(repo)-1], host, nil
}

func (c *Client) key(id domain.RepositoryID) (repoKey, error) {
	c.mu.RLock()
	key, ok := c.repos[id]
	c.mu.RUnlock()
	if !ok {
		return repoKey{}, fmt.Errorf("GitHub repository ID %s has not been resolved in this process", id)
	}
	return key, nil
}

func (c *Client) FindPullRequests(ctx context.Context, id domain.RepositoryID, head, base domain.Branch) ([]domain.PullRequestRecord, error) {
	k, err := c.key(id)
	if err != nil {
		return nil, err
	}
	page := 1
	out := make([]domain.PullRequestRecord, 0)
	for {
		prs, response, err := k.api.PullRequests.List(ctx, k.owner, k.name, &gh.PullRequestListOptions{State: "all", Head: k.owner + ":" + string(head), Base: string(base), ListOptions: gh.ListOptions{PerPage: 100, Page: page}})
		if err != nil {
			return nil, err
		}
		for _, pr := range prs {
			// The head repository check prevents selecting a fork with a matching branch name.
			if pr.GetHead().GetRepo() == nil || strconv.FormatInt(pr.GetHead().GetRepo().GetID(), 10) != string(id) {
				continue
			}
			out = append(out, record(id, pr))
		}
		if response == nil || response.NextPage == 0 {
			break
		}
		page = response.NextPage
	}
	return out, nil
}

func (c *Client) GetPullRequest(ctx context.Context, id domain.RepositoryID, prID domain.PullRequestID, number int) (domain.PullRequestRecord, error) {
	k, err := c.key(id)
	if err != nil {
		return domain.PullRequestRecord{}, err
	}
	if number > 0 {
		pr, _, getErr := k.api.PullRequests.Get(ctx, k.owner, k.name, number)
		if getErr != nil {
			return domain.PullRequestRecord{}, getErr
		}
		if idFor(pr) != prID {
			return domain.PullRequestRecord{}, fmt.Errorf("pull request number %d no longer matches stored ID", number)
		}
		return record(id, pr), nil
	}
	page := 1
	for {
		prs, response, err := k.api.PullRequests.List(ctx, k.owner, k.name, &gh.PullRequestListOptions{State: "all", ListOptions: gh.ListOptions{PerPage: 100, Page: page}})
		if err != nil {
			return domain.PullRequestRecord{}, err
		}
		for _, pr := range prs {
			if idFor(pr) == prID || strconv.FormatInt(pr.GetID(), 10) == string(prID) {
				return record(id, pr), nil
			}
		}
		if response == nil || response.NextPage == 0 {
			break
		}
		page = response.NextPage
	}
	return domain.PullRequestRecord{}, fmt.Errorf("pull request %s was not found", prID)
}

func (c *Client) CreatePullRequest(ctx context.Context, id domain.RepositoryID, head, base domain.Branch, title, body string, draft bool) (domain.PullRequestRecord, error) {
	titleValue, bodyValue := title, body
	k, err := c.key(id)
	if err != nil {
		return domain.PullRequestRecord{}, err
	}
	pr, _, err := k.api.PullRequests.Create(ctx, k.owner, k.name, gh.CreatePullRequest{Title: &titleValue, Body: &bodyValue, Head: string(head), Base: string(base), Draft: &draft})
	if err != nil {
		return domain.PullRequestRecord{}, err
	}
	return record(id, pr), nil
}

func (c *Client) UpdatePullRequest(ctx context.Context, id domain.RepositoryID, current domain.PullRequestRecord, title, body string) error {
	k, err := c.key(id)
	if err != nil {
		return err
	}
	number, err := c.number(current)
	if err != nil {
		return err
	}
	titleValue, bodyValue := title, body
	_, _, err = k.api.PullRequests.Edit(ctx, k.owner, k.name, number, &gh.PullRequest{Title: &titleValue, Body: &bodyValue})
	return err
}

func (c *Client) SetDraft(ctx context.Context, id domain.RepositoryID, current domain.PullRequestRecord, draft bool) error {
	k, err := c.key(id)
	if err != nil {
		return err
	}
	nodeID := string(current.ID)
	if nodeID == "" {
		return errors.New("pull request GraphQL node ID is missing; reobserve the pull request")
	}
	mutation := "mutation($id:ID!){convertPullRequestToDraft(input:{pullRequestId:$id}){pullRequest{id}}}"
	if !draft {
		mutation = "mutation($id:ID!){markPullRequestReadyForReview(input:{pullRequestId:$id}){pullRequest{id}}}"
	}
	return c.graphQL(ctx, k, mutation, map[string]string{"id": nodeID})
}

func (c *Client) ClosePullRequest(ctx context.Context, id domain.RepositoryID, current domain.PullRequestRecord) error {
	return c.setState(ctx, id, current, "closed")
}

func (c *Client) ReopenPullRequest(ctx context.Context, id domain.RepositoryID, current domain.PullRequestRecord) error {
	return c.setState(ctx, id, current, "open")
}

func (c *Client) setState(ctx context.Context, id domain.RepositoryID, current domain.PullRequestRecord, state string) error {
	k, err := c.key(id)
	if err != nil {
		return err
	}
	number, err := c.number(current)
	if err != nil {
		return err
	}
	stateValue := state
	_, _, err = k.api.PullRequests.Edit(ctx, k.owner, k.name, number, &gh.PullRequest{State: &stateValue})
	return err
}

func (c *Client) number(p domain.PullRequestRecord) (int, error) {
	if p.Number > 0 {
		return p.Number, nil
	}
	return 0, fmt.Errorf("pull request %s has no REST number", p.ID)
}

func (c *Client) ObservePullRequest(ctx context.Context, id domain.RepositoryID, current domain.PullRequestRecord) ([]domain.Event, error) {
	k, err := c.key(id)
	if err != nil {
		return nil, err
	}
	number, err := c.number(current)
	if err != nil {
		return nil, err
	}
	events := make([]domain.Event, 0)
	page := 1
	for {
		reviews, response, err := k.api.PullRequests.ListReviews(ctx, k.owner, k.name, number, &gh.ListOptions{PerPage: 100, Page: page})
		if err != nil {
			return nil, err
		}
		for _, review := range reviews {
			payload, _ := json.Marshal(map[string]any{"author": review.GetUser().GetLogin(), "state": review.GetState(), "commit_id": review.GetCommitID(), "submitted_at": review.GetSubmittedAt()})
			events = append(events, domain.Event{Time: review.GetSubmittedAt().Time, Repository: string(id), Branch: current.Head, Kind: domain.EventReview, PullRequestID: current.ID, PullRequestNumber: number, CommitSHA: domain.CommitSHA(review.GetCommitID()), Payload: string(payload)})
		}
		if response == nil || response.NextPage == 0 {
			break
		}
		page = response.NextPage
	}
	page = 1
	for {
		checks, response, err := k.api.Checks.ListCheckRunsForRef(ctx, k.owner, k.name, string(current.HeadSHA), &gh.ListCheckRunsOptions{ListOptions: gh.ListOptions{PerPage: 100, Page: page}})
		if err != nil {
			return nil, err
		}
		for _, check := range checks.CheckRuns {
			state := check.GetConclusion()
			if state == "" {
				state = check.GetStatus()
			}
			payload, _ := json.Marshal(map[string]any{"name": check.GetName(), "status": check.GetStatus(), "conclusion": check.GetConclusion(), "url": check.GetHTMLURL(), "check_run_id": check.GetID()})
			events = append(events, domain.Event{Repository: string(id), Branch: current.Head, Kind: domain.EventCI, CommitSHA: current.HeadSHA, PullRequestID: current.ID, PullRequestNumber: number, CIState: state, Payload: string(payload)})
		}
		if response == nil || response.NextPage == 0 {
			break
		}
		page = response.NextPage
	}
	return events, nil
}

func (c *Client) graphQL(ctx context.Context, key repoKey, query string, variables map[string]string) error {
	body, err := json.Marshal(map[string]any{"query": query, "variables": variables})
	if err != nil {
		return err
	}
	endpoint := "https://api.github.com/graphql"
	if key.host != "github.com" {
		endpoint = "https://" + key.host + "/api/graphql"
	}
	req, err := key.api.NewRequest(ctx, "POST", endpoint, json.RawMessage(body))
	if err != nil {
		return err
	}
	var result struct {
		Errors []struct{ Message string } `json:"errors"`
	}
	_, err = key.api.Do(req, &result)
	if err != nil {
		return err
	}
	if len(result.Errors) > 0 {
		return errors.New(result.Errors[0].Message)
	}
	return nil
}

func idFor(pr *gh.PullRequest) domain.PullRequestID {
	if pr.GetNodeID() != "" {
		return domain.PullRequestID(pr.GetNodeID())
	}
	return domain.PullRequestID(strconv.FormatInt(pr.GetID(), 10))
}

func record(repoID domain.RepositoryID, pr *gh.PullRequest) domain.PullRequestRecord {
	record := domain.PullRequestRecord{RepositoryID: repoID, ID: idFor(pr), Number: pr.GetNumber(), State: strings.ToLower(pr.GetState()), IsDraft: pr.GetDraft(), Title: pr.GetTitle(), Body: pr.GetBody(), Head: domain.Branch(pr.GetHead().GetRef()), Base: domain.Branch(pr.GetBase().GetRef()), HeadSHA: domain.CommitSHA(pr.GetHead().GetSHA())}
	if pr.GetMerged() {
		record.State = "merged"
	}
	if pr.GetHead().GetRepo() != nil {
		record.HeadRepositoryID = domain.RepositoryID(strconv.FormatInt(pr.GetHead().GetRepo().GetID(), 10))
	}
	return record
}
