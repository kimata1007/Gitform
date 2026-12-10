package domain

import (
	"errors"
	"testing"
)

func validPlan() Plan {
	return Plan{Version: 1, Branch: "feat/auth", Commits: []Commit{{ID: "model", State: CommitReady, Message: "feat: add model", Files: []string{"internal/model.go"}}}}
}

func TestPlanValidate(t *testing.T) {
	tests := []struct {
		name    string
		mutate  func(*Plan)
		wantErr bool
	}{
		{name: "valid"},
		{name: "unknown state", mutate: func(p *Plan) { p.Commits[0].State = "done" }, wantErr: true},
		{name: "duplicate id", mutate: func(p *Plan) { p.Commits = append(p.Commits, p.Commits[0]) }, wantErr: true},
		{name: "ready without files", mutate: func(p *Plan) { p.Commits[0].Files = nil }, wantErr: true},
		{name: "invalid push", mutate: func(p *Plan) { p.Push = &Push{State: "ready"} }, wantErr: true},
		{name: "invalid pr", mutate: func(p *Plan) { p.PullRequest = &PullRequest{State: "merged", Title: "x", Base: "main"} }, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := validPlan()
			if tt.mutate != nil {
				tt.mutate(&p)
			}
			err := p.Validate()
			if (err != nil) != tt.wantErr {
				t.Fatalf("Validate() error=%v, wantErr=%v", err, tt.wantErr)
			}
			if tt.wantErr && !errors.Is(err, ErrInvalidValue) && err == nil {
				t.Fatal("expected a validation error")
			}
		})
	}
}

func TestFingerprintIgnoresFileOrder(t *testing.T) {
	a := Commit{ID: "stable", Message: "feat", Files: []string{"b.go", "a.go"}}
	b := Commit{ID: "stable", Message: "feat", Files: []string{"a.go", "b.go"}}
	if Fingerprint(a) != Fingerprint(b) {
		t.Fatal("file list order changed fingerprint")
	}
	b.Message = "fix"
	if Fingerprint(a) == Fingerprint(b) {
		t.Fatal("message edit did not change fingerprint")
	}
}
