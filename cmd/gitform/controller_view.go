package main

import (
	"context"
	"encoding/json"

	"github.com/kimata1007/gitform/internal/api"
	"github.com/kimata1007/gitform/internal/domain"
)

func (s *controllerServer) view(ctx context.Context, key string, after int64) api.Response {
	events, err := s.service.Store.Events(ctx, key, 0)
	if err != nil {
		return api.Response{Message: err.Error()}
	}
	latest := make(map[domain.Branch]domain.Event)
	for _, event := range events {
		if event.Kind == domain.EventRemoteRef || event.Kind == domain.EventPush {
			latest[event.Branch] = event
		}
	}
	status, err := s.service.Store.Status(ctx, key)
	if err != nil {
		return api.Response{Message: err.Error()}
	}
	for i := range status.Plans {
		plan := &status.Plans[i]
		pr, found, err := s.service.Store.PullRequest(ctx, key, plan.Branch)
		if err != nil {
			return api.Response{Message: err.Error()}
		}
		if found {
			plan.PullRequest = &domain.PullRequestStatus{ID: pr.ID, Number: pr.Number, State: pr.State, Draft: pr.IsDraft, HeadSHA: pr.HeadSHA}
		}
		if observed, found := latest[plan.Branch]; found {
			plan.Push = &domain.PushStatus{RemoteSHA: observed.CommitSHA}
		}
	}
	start := 0
	for start < len(events) && events[start].ID <= after {
		start++
	}
	events = events[start:]
	if len(events) > 100 {
		events = events[:100]
	}
	data, err := json.Marshal(status)
	if err != nil {
		return api.Response{Message: err.Error()}
	}
	lines := []string{string(data)}
	for _, event := range events {
		data, err = json.Marshal(event)
		if err != nil {
			return api.Response{Message: err.Error()}
		}
		lines = append(lines, string(data))
	}
	return api.Response{OK: true, Lines: lines}
}
