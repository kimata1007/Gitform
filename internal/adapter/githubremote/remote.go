// Package githubremote validates and normalizes GitHub.com repository URLs.
package githubremote

import (
	"errors"
	"net/url"
	"regexp"
	"strings"
)

var (
	ownerPattern = regexp.MustCompile(`^[A-Za-z0-9]+(-[A-Za-z0-9]+)*$`)
	repoPattern  = regexp.MustCompile(`^[A-Za-z0-9_.-]+$`)
)

// Parse accepts GitHub.com HTTPS and standard GitHub.com SSH remotes.
func Parse(remote string) (owner, repo, httpsURL string, err error) {
	invalid := errors.New("remote must be a GitHub.com HTTPS or git SSH repository URL")
	if rest, ok := strings.CutPrefix(remote, "git@github.com:"); ok {
		remote = "ssh://git@github.com/" + rest
	}
	u, parseErr := url.Parse(remote)
	if parseErr != nil || !strings.EqualFold(u.Host, "github.com") ||
		u.RawPath != "" || u.RawQuery != "" || u.ForceQuery || strings.Contains(remote, "#") {
		return "", "", "", invalid
	}
	switch {
	case u.Scheme == "https" && u.User == nil:
	case u.Scheme == "ssh" && u.User != nil && u.User.String() == "git":
	default:
		return "", "", "", invalid
	}
	owner, repo, ok := strings.Cut(strings.TrimPrefix(u.Path, "/"), "/")
	repo = strings.TrimSuffix(repo, ".git")
	if !ok || !ownerPattern.MatchString(owner) || !repoPattern.MatchString(repo) || repo == "." || repo == ".." {
		return "", "", "", invalid
	}
	return owner, repo, "https://github.com/" + owner + "/" + repo + ".git", nil
}
