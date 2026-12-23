package api

const (
	MaxPackSize     = 32 << 20
	MaxResponseSize = 1 << 20
)

type PriorPullRequest struct {
	ID     string `json:"id"`
	Number int    `json:"number"`
	Base   string `json:"base"`
}

type Request struct {
	Action           string            `json:"action"`
	Path             string            `json:"path,omitempty"`
	After            int64             `json:"after,omitempty"`
	RepositoryID     string            `json:"repository_id,omitempty"`
	Repository       string            `json:"repository,omitempty"`
	Declaration      []byte            `json:"declaration,omitempty"`
	Base             string            `json:"base,omitempty"`
	Head             string            `json:"head,omitempty"`
	PriorPullRequest *PriorPullRequest `json:"prior_pull_request,omitempty"`
	Pack             []byte            `json:"pack,omitempty"`
}

type Response struct {
	RepositoryID string   `json:"repository_id,omitempty"`
	Base         string   `json:"base,omitempty"`
	OK           bool     `json:"ok"`
	Message      string   `json:"message,omitempty"`
	More         bool     `json:"more,omitempty"`
	Lines        []string `json:"lines,omitempty"`
}
