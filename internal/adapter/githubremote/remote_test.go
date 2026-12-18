package githubremote

import "testing"

func TestParse(t *testing.T) {
	for _, remote := range []string{
		"https://github.com/acme-team/demo.git",
		"git@github.com:acme-team/demo",
		"ssh://git@github.com/acme-team/demo.git",
	} {
		owner, repo, target, err := Parse(remote)
		if err != nil || owner != "acme-team" || repo != "demo" || target != "https://github.com/acme-team/demo.git" {
			t.Errorf("unexpected parse result for %s: %s %s %s %v", remote, owner, repo, target, err)
		}
	}
	for _, remote := range []string{
		"https://github.com:443/acme/demo",
		"https://github.com.example/acme/demo",
		"https://user:secret@github.com/acme/demo",
		"https://github.com/acme/../demo",
		"https://github.com/acme/%2e%2e",
		"https://github.com/acme%2Fdemo",
		"https://github.com/acme/demo?other",
		"https://github.com/acme/demo#",
		"https://github.com/acme/demo/extra",
		"https://github.com/acme/demo/",
		"ssh://other@github.com/acme/demo",
		"git@elsewhere:acme/demo",
		"ext::git upload-pack /path",
	} {
		if _, _, _, err := Parse(remote); err == nil {
			t.Errorf("accepted %s", remote)
		}
	}
}
