package github

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	gh "github.com/google/go-github/v93/github"

	"github.com/kimata1007/gitform/internal/adapter/githubremote"
	"github.com/kimata1007/gitform/internal/application"
	"github.com/kimata1007/gitform/internal/domain"
)

type repoKey struct {
	owner, name string
}

type Client struct {
	api   *gh.Client
	mu    sync.RWMutex
	repos map[domain.RepositoryID]repoKey
}

func New(httpClient *http.Client) *Client {
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 30 * time.Second}
	}
	api, _ := gh.NewClient(gh.WithHTTPClient(httpClient))
	return &Client{api: api, repos: make(map[domain.RepositoryID]repoKey)}
}

var _ application.GitHub = (*Client)(nil)

func (c *Client) RepositoryID(ctx context.Context, remoteURL string) (domain.RepositoryID, error) {
	owner, name, _, err := githubremote.Parse(remoteURL)
	if err != nil {
		return "", err
	}
	repository, _, err := c.api.Repositories.Get(ctx, owner, name)
	if err != nil {
		return "", err
	}
	if repository.GetID() <= 0 {
		return "", errors.New("GitHub returned an invalid repository ID")
	}
	id := domain.RepositoryID(strconv.FormatInt(repository.GetID(), 10))
	c.remember(id, repoKey{owner: owner, name: name})
	return id, nil
}

func (c *Client) remember(id domain.RepositoryID, key repoKey) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.repos[id] = key
}

func (c *Client) key(ctx context.Context, id domain.RepositoryID) (repoKey, error) {
	c.mu.RLock()
	key, ok := c.repos[id]
	c.mu.RUnlock()
	if ok {
		return key, nil
	}

	// A restarted agent already has the numeric repository ID in SQLite.
	// Resolve it on demand before monitoring the stored pull request.
	numericID, err := strconv.ParseInt(string(id), 10, 64)
	if err != nil || numericID <= 0 {
		return repoKey{}, errors.New("invalid stored GitHub repository ID")
	}
	repository, _, err := c.api.Repositories.GetByID(ctx, numericID)
	if err != nil {
		return repoKey{}, err
	}
	key = repoKey{owner: repository.GetOwner().GetLogin(), name: repository.GetName()}
	if repository.GetID() != numericID || key.owner == "" || key.name == "" {
		return repoKey{}, errors.New("GitHub returned an unexpected repository identity")
	}
	c.remember(id, key)
	return key, nil
}

func (c *Client) FindPullRequests(ctx context.Context, id domain.RepositoryID, head, base domain.Branch) ([]domain.PullRequestRecord, error) {
	k, err := c.key(ctx, id)
	if err != nil {
		return nil, err
	}
	page := 1
	out := make([]domain.PullRequestRecord, 0)
	for {
		prs, response, err := c.api.PullRequests.List(ctx, k.owner, k.name, &gh.PullRequestListOptions{State: "all", Head: k.owner + ":" + string(head), Base: string(base), ListOptions: gh.ListOptions{PerPage: 100, Page: page}})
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
	k, err := c.key(ctx, id)
	if err != nil {
		return domain.PullRequestRecord{}, err
	}
	if number > 0 {
		pr, _, getErr := c.api.PullRequests.Get(ctx, k.owner, k.name, number)
		if getErr != nil {
			return domain.PullRequestRecord{}, getErr
		}
		if idFor(pr) != prID && strconv.FormatInt(pr.GetID(), 10) != string(prID) {
			return domain.PullRequestRecord{}, fmt.Errorf("pull request number %d no longer matches stored ID", number)
		}
		return record(id, pr), nil
	}
	page := 1
	for {
		prs, response, err := c.api.PullRequests.List(ctx, k.owner, k.name, &gh.PullRequestListOptions{State: "all", ListOptions: gh.ListOptions{PerPage: 100, Page: page}})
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
	k, err := c.key(ctx, id)
	if err != nil {
		return domain.PullRequestRecord{}, err
	}
	pr, _, err := c.api.PullRequests.Create(ctx, k.owner, k.name, gh.CreatePullRequest{Title: &titleValue, Body: &bodyValue, Head: string(head), Base: string(base), Draft: &draft})
	if err != nil {
		return domain.PullRequestRecord{}, err
	}
	return record(id, pr), nil
}

func (c *Client) UpdatePullRequest(ctx context.Context, id domain.RepositoryID, current domain.PullRequestRecord, title, body string) error {
	k, err := c.key(ctx, id)
	if err != nil {
		return err
	}
	number, err := c.number(current)
	if err != nil {
		return err
	}
	titleValue, bodyValue := title, body
	_, _, err = c.api.PullRequests.Edit(ctx, k.owner, k.name, number, &gh.PullRequest{Title: &titleValue, Body: &bodyValue})
	return err
}

func (c *Client) SetDraft(ctx context.Context, id domain.RepositoryID, current domain.PullRequestRecord, draft bool) error {
	if _, err := c.key(ctx, id); err != nil {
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
	return c.graphQL(ctx, mutation, map[string]string{"id": nodeID})
}

func (c *Client) ClosePullRequest(ctx context.Context, id domain.RepositoryID, current domain.PullRequestRecord) error {
	return c.setState(ctx, id, current, "closed")
}

func (c *Client) ReopenPullRequest(ctx context.Context, id domain.RepositoryID, current domain.PullRequestRecord) error {
	return c.setState(ctx, id, current, "open")
}

func (c *Client) setState(ctx context.Context, id domain.RepositoryID, current domain.PullRequestRecord, state string) error {
	k, err := c.key(ctx, id)
	if err != nil {
		return err
	}
	number, err := c.number(current)
	if err != nil {
		return err
	}
	stateValue := state
	_, _, err = c.api.PullRequests.Edit(ctx, k.owner, k.name, number, &gh.PullRequest{State: &stateValue})
	return err
}

func (c *Client) number(p domain.PullRequestRecord) (int, error) {
	if p.Number > 0 {
		return p.Number, nil
	}
	return 0, fmt.Errorf("pull request %s has no REST number", p.ID)
}

func (c *Client) ObservePullRequest(ctx context.Context, id domain.RepositoryID, current domain.PullRequestRecord) ([]domain.Event, error) {
	k, err := c.key(ctx, id)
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
		reviews, response, err := c.api.PullRequests.ListReviews(ctx, k.owner, k.name, number, &gh.ListOptions{PerPage: 100, Page: page})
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
		checks, response, err := c.api.Checks.ListCheckRunsForRef(ctx, k.owner, k.name, string(current.HeadSHA), &gh.ListCheckRunsOptions{ListOptions: gh.ListOptions{PerPage: 100, Page: page}})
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

func (c *Client) graphQL(ctx context.Context, query string, variables map[string]string) error {
	body, err := json.Marshal(map[string]any{"query": query, "variables": variables})
	if err != nil {
		return err
	}
	req, err := c.api.NewRequest(ctx, "POST", "graphql", json.RawMessage(body))
	if err != nil {
		return err
	}
	var result struct {
		Errors []struct{ Message string } `json:"errors"`
	}
	_, err = c.api.Do(req, &result)
	if err != nil {
		return err
	}
	if len(result.Errors) > 0 {
		return errors.New("GitHub GraphQL mutation failed")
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
