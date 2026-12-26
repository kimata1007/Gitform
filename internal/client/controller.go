package client

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"net"
	"os"
	"strings"
	"time"

	gitadapter "github.com/kimata1007/gitform/internal/adapter/git"
	"github.com/kimata1007/gitform/internal/api"
	"github.com/kimata1007/gitform/internal/application"
	"github.com/kimata1007/gitform/internal/config"
	"github.com/kimata1007/gitform/internal/domain"
)

type Controller struct{}

func (Controller) Check(ctx context.Context, repo domain.Repository, doc application.PlanDocument, prior *domain.PullRequestIdentity) (domain.RepositoryID, error) {
	req := api.Request{Action: "check", Repository: repo.RemoteURL, RepositoryID: string(repo.GitHubID), Declaration: doc.Bytes}
	if prior != nil {
		req.PriorPullRequest = &api.PriorPullRequest{ID: string(prior.ID), Number: prior.Number, Base: string(prior.Base)}
	}
	response, err := sendController(ctx, req)
	if err == nil && response.RepositoryID == "" {
		return "", errors.New("controller did not verify repository identity")
	}
	return domain.RepositoryID(response.RepositoryID), err
}

func (Controller) Apply(ctx context.Context, target domain.Repository, doc application.PlanDocument, head domain.CommitSHA, repo application.GitRepository) error {
	var pack []byte
	var baseSHA domain.CommitSHA
	if doc.Plan.Push != nil && doc.Plan.Push.State == domain.PushReady && head != "" {
		var err error
		base, err := sendController(ctx, api.Request{Action: "base", Repository: target.RemoteURL, RepositoryID: string(target.GitHubID), Declaration: doc.Bytes})
		if err != nil {
			return err
		}
		baseSHA = domain.CommitSHA(base.Base)
		pack, err = gitadapter.ExportPack(ctx, repo, head, api.MaxPackSize, optionalBase(baseSHA)...)
		if err != nil {
			return err
		}
	} else {
		head = ""
	}
	_, err := sendController(ctx, api.Request{Action: "apply", Repository: target.RemoteURL, RepositoryID: string(target.GitHubID), Declaration: doc.Bytes, Head: string(head), Base: string(baseSHA), Pack: pack})
	return err
}

func sendController(ctx context.Context, req api.Request) (api.Response, error) {
	address := net.JoinHostPort(config.Env("GITFORM_CONTROLLER_HOST", "127.0.0.1"), config.Env("GITFORM_CONTROLLER_PORT", "8444"))
	endpoint, err := apiEndpoint(config.Env("GITFORM_CONTROLLER_URL", "http://"+address))
	if err != nil {
		return api.Response{}, err
	}
	var tlsConfig *tls.Config
	if endpoint.Scheme == "https" {
		tlsConfig, err = config.ControllerTLSConfig(false)
		if err != nil {
			return api.Response{}, err
		}
	}
	tokenFile, err := config.ControllerTokenFile()
	if err != nil {
		return api.Response{}, err
	}
	raw, err := os.ReadFile(tokenFile)
	if err != nil {
		return api.Response{}, errors.New("cannot read controller token file")
	}
	token := strings.TrimSpace(string(raw))
	if !config.ValidControllerToken(token) {
		return api.Response{}, errors.New("invalid controller token file")
	}
	return send(ctx, req, tlsConfig, endpoint, 90*time.Second, token)
}

func (Controller) View(ctx context.Context, repo domain.Repository, after int64) (domain.RepositoryStatus, []domain.Event, bool, error) {
	var status domain.RepositoryStatus
	response, err := sendController(ctx, api.Request{Action: "remote-view", Repository: repo.RemoteURL, RepositoryID: string(repo.GitHubID), After: after})
	if err != nil {
		return status, nil, false, err
	}
	if len(response.Lines) == 0 {
		return status, nil, false, errors.New("controller returned an empty view")
	}
	if err := json.Unmarshal([]byte(response.Lines[0]), &status); err != nil {
		return status, nil, false, err
	}
	events := make([]domain.Event, 0, len(response.Lines)-1)
	for _, line := range response.Lines[1:] {
		var event domain.Event
		if err := json.Unmarshal([]byte(line), &event); err != nil {
			return status, nil, false, err
		}
		events = append(events, event)
	}
	return status, events, response.More, nil
}

func optionalBase(base domain.CommitSHA) []domain.CommitSHA {
	if base == "" {
		return nil
	}
	return []domain.CommitSHA{base}
}
