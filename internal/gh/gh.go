package gh

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os/exec"
	"strings"
)

type Signal struct{ Kind, SHA, Payload string }

func RepositoryID(dir string) (string, error) {
	b, e := call(dir, "repo", "view", "--json", "id")
	if e != nil {
		return "", e
	}
	var result struct {
		ID string `json:"id"`
	}
	if e = json.Unmarshal(b, &result); e != nil {
		return "", e
	}
	if result.ID == "" {
		return "", fmt.Errorf("GitHub repository ID is empty")
	}
	return result.ID, nil
}

func Signals(dir string, number int) ([]Signal, error) {
	b, e := call(dir, "pr", "view", fmt.Sprint(number), "--json", "state,mergedAt,reviews,commits,headRefOid")
	if e != nil {
		return nil, e
	}
	var detail struct {
		State      string `json:"state"`
		MergedAt   string `json:"mergedAt"`
		HeadRefOID string `json:"headRefOid"`
		Reviews    []struct {
			Author struct {
				Login string `json:"login"`
			} `json:"author"`
			State       string `json:"state"`
			SubmittedAt string `json:"submittedAt"`
			Commit      struct {
				OID string `json:"oid"`
			} `json:"commit"`
		} `json:"reviews"`
		Commits []struct {
			OID string `json:"oid"`
		} `json:"commits"`
	}
	if e = json.Unmarshal(b, &detail); e != nil {
		return nil, e
	}
	head := detail.HeadRefOID
	if head == "" && len(detail.Commits) > 0 {
		head = detail.Commits[len(detail.Commits)-1].OID
	}
	out := []Signal{{Kind: "pr", SHA: head, Payload: strings.ToLower(detail.State) + " mergedAt=" + detail.MergedAt}}
	for _, review := range detail.Reviews {
		sha := review.Commit.OID
		if sha == "" {
			sha = head
		}
		payload := review.Author.Login + " " + review.State + " " + review.SubmittedAt
		out = append(out, Signal{Kind: "review", SHA: sha, Payload: payload})
	}
	checks, e := call(dir, "pr", "checks", fmt.Sprint(number), "--json", "name,state,link")
	if e != nil {
		return out, nil
	}
	var rows []struct {
		Name  string `json:"name"`
		State string `json:"state"`
		Link  string `json:"link"`
	}
	if e = json.Unmarshal(checks, &rows); e != nil {
		return nil, e
	}
	for _, row := range rows {
		out = append(out, Signal{Kind: "ci", SHA: head, Payload: row.Name + " " + row.State + " " + row.Link})
	}
	return out, nil
}

type PR struct {
	Number      int    `json:"number"`
	ID          string `json:"id"`
	State       string `json:"state"`
	IsDraft     bool   `json:"isDraft"`
	Title       string `json:"title"`
	Body        string `json:"body"`
	HeadRefName string `json:"headRefName"`
	BaseRefName string `json:"baseRefName"`
	URL         string `json:"url"`
}

func call(dir string, args ...string) ([]byte, error) {
	c := exec.Command("gh", args...)
	c.Dir = dir
	var out, er bytes.Buffer
	c.Stdout = &out
	c.Stderr = &er
	if e := c.Run(); e != nil {
		return nil, fmt.Errorf("gh %s: %w: %s", strings.Join(args, " "), e, strings.TrimSpace(er.String()))
	}
	return out.Bytes(), nil
}
func List(dir, head, base string) ([]PR, error) {
	b, e := call(dir, "pr", "list", "--state", "all", "--head", head, "--base", base, "--json", "number,id,state,isDraft,title,body,headRefName,baseRefName,url")
	if e != nil {
		return nil, e
	}
	var ps []PR
	e = json.Unmarshal(b, &ps)
	return ps, e
}
func Create(dir, head, base, title, body string, draft bool) (PR, error) {
	args := []string{"pr", "create", "--head", head, "--base", base, "--title", title, "--body", body}
	if draft {
		args = append(args, "--draft")
	}
	b, e := call(dir, args...)
	if e != nil {
		return PR{}, e
	}
	url := strings.TrimSpace(string(b))
	ps, e := List(dir, head, base)
	if e != nil {
		return PR{URL: url}, e
	}
	for _, p := range ps {
		if p.URL == url {
			return p, nil
		}
	}
	return PR{}, fmt.Errorf("gh pr create returned but the new pull request could not be confirmed: %s", url)
}
func Edit(dir string, number int, title, body string, draft bool) error {
	_, e := call(dir, "pr", "edit", fmt.Sprint(number), "--title", title, "--body", body)
	if e != nil {
		return e
	}
	if draft {
		_, e = call(dir, "pr", "ready", fmt.Sprint(number), "--undo")
	} else {
		_, e = call(dir, "pr", "ready", fmt.Sprint(number))
	}
	return e
}
func Close(dir string, number int) error {
	_, e := call(dir, "pr", "close", fmt.Sprint(number))
	return e
}
func Reopen(dir string, number int) error {
	_, e := call(dir, "pr", "reopen", fmt.Sprint(number))
	return e
}
func State(dir string, number int) (PR, error) {
	b, e := call(dir, "pr", "view", fmt.Sprint(number), "--json", "number,id,state,isDraft,title,body,headRefName,baseRefName,url")
	if e != nil {
		return PR{}, e
	}
	var p PR
	e = json.Unmarshal(b, &p)
	return p, e
}
