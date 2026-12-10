package plan

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"gopkg.in/yaml.v3"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

type Commit struct {
	ID      string   `yaml:"id"`
	State   string   `yaml:"state"`
	Message string   `yaml:"message"`
	Files   []string `yaml:"files"`
}
type Push struct {
	State  string `yaml:"state"`
	Remote string `yaml:"remote"`
}
type PR struct {
	State string `yaml:"state"`
	Title string `yaml:"title"`
	Base  string `yaml:"base"`
	Body  string `yaml:"body"`
}
type Plan struct {
	Version int      `yaml:"version"`
	Branch  string   `yaml:"branch"`
	Commits []Commit `yaml:"commits"`
	Push    *Push    `yaml:"push"`
	PR      *PR      `yaml:"pr"`
	Path    string   `yaml:"-"`
	Hash    string   `yaml:"-"`
}

var idPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)

func Load(path, root string) (*Plan, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var p Plan
	d := yaml.NewDecoder(strings.NewReader(string(b)))
	d.KnownFields(true)
	if err := d.Decode(&p); err != nil {
		return nil, fmt.Errorf("parse %s: %w", path, err)
	}
	var extra any
	if err := d.Decode(&extra); err != io.EOF {
		return nil, fmt.Errorf("%s: exactly one YAML document is allowed", path)
	}
	p.Path = path
	sum := sha256.Sum256(b)
	p.Hash = hex.EncodeToString(sum[:])
	if err := p.Validate(root); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return &p, nil
}

func (p *Plan) Validate(root string) error {
	if p.Version != 1 {
		return fmt.Errorf("version must be 1")
	}
	if p.Branch == "" || strings.HasPrefix(p.Branch, "-") {
		return fmt.Errorf("branch is required and must be a valid branch name")
	}
	if strings.Contains(p.Branch, "..") || strings.ContainsAny(p.Branch, " ~^:?*[\\") || strings.HasSuffix(p.Branch, ".") || strings.HasSuffix(p.Branch, "/") {
		return fmt.Errorf("invalid branch %q", p.Branch)
	}
	ids := map[string]bool{}
	for i, c := range p.Commits {
		if !idPattern.MatchString(c.ID) {
			return fmt.Errorf("commits[%d].id is invalid", i)
		}
		if ids[c.ID] {
			return fmt.Errorf("duplicate commit id %q", c.ID)
		}
		ids[c.ID] = true
		if c.State != "ready" && c.State != "pending" {
			return fmt.Errorf("commits[%d].state must be ready or pending", i)
		}
		if c.Message == "" {
			return fmt.Errorf("commits[%d].message is required", i)
		}
		if strings.ContainsRune(c.Message, 0) {
			return fmt.Errorf("commits[%d].message contains a NUL byte", i)
		}
		if len(c.Files) == 0 && c.State == "ready" {
			return fmt.Errorf("commits[%d].files must not be empty", i)
		}
		seen := map[string]bool{}
		for _, name := range c.Files {
			if filepath.IsAbs(name) || filepath.Clean(name) != name || name == "." || name == ".." || strings.HasPrefix(name, ".."+string(filepath.Separator)) {
				return fmt.Errorf("unsafe file path %q", name)
			}
			if seen[name] {
				return fmt.Errorf("duplicate file %q", name)
			}
			seen[name] = true
			if strings.HasPrefix(filepath.ToSlash(name), ".gitform/") {
				return fmt.Errorf(".gitform files cannot be committed")
			}
			matches, err := filepath.Glob(filepath.Join(root, name))
			if err != nil {
				return fmt.Errorf("invalid glob %q: %w", name, err)
			}
			if len(matches) == 0 {
				if strings.ContainsAny(name, "*?[") {
					return fmt.Errorf("file pattern %q matched nothing", name)
				}
				continue
			}
			for _, match := range matches {
				rel, err := filepath.Rel(root, match)
				if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
					return fmt.Errorf("file pattern escapes repository: %q", name)
				}
				if strings.HasPrefix(filepath.ToSlash(rel), ".gitform/") {
					return fmt.Errorf(".gitform files cannot be committed")
				}
				cursor := root
				for _, part := range strings.Split(rel, string(filepath.Separator)) {
					cursor = filepath.Join(cursor, part)
					component, err := os.Lstat(cursor)
					if err != nil {
						return err
					}
					if component.Mode()&fs.ModeSymlink != 0 {
						return fmt.Errorf("symlink path components are not supported: %q", cursor)
					}
				}
				info, err := os.Lstat(match)
				if err != nil {
					return err
				}
				if info.IsDir() {
					return fmt.Errorf("directories are not supported in files: %q", match)
				}
				if info.Mode()&fs.ModeSymlink != 0 {
					return fmt.Errorf("symlinks are not supported: %q", match)
				}
				if !info.Mode().IsRegular() {
					return fmt.Errorf("unsupported file type: %q", match)
				}
			}
		}
	}
	if p.Push != nil && (p.Push.State != "ready" && p.Push.State != "pending" || p.Push.Remote == "") {
		return fmt.Errorf("push requires state pending/ready and remote")
	}
	if p.PR != nil {
		if p.PR.State != "draft" && p.PR.State != "open" && p.PR.State != "closed" {
			return fmt.Errorf("pr.state must be draft, open, or closed")
		}
		if p.PR.Title == "" || p.PR.Base == "" {
			return fmt.Errorf("pr.title and pr.base are required")
		}
	}
	return nil
}

func Discover(root string) ([]*Plan, error) {
	dir := filepath.Join(root, ".gitform")
	info, statErr := os.Lstat(dir)
	if statErr == nil && (info.Mode()&fs.ModeSymlink != 0 || !info.IsDir()) {
		return nil, fmt.Errorf(".gitform must be a real directory")
	}
	if statErr != nil && !os.IsNotExist(statErr) {
		return nil, statErr
	}
	entries, err := os.ReadDir(dir)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []*Plan
	branches := map[string]string{}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".yaml") && !strings.HasSuffix(e.Name(), ".yml") {
			continue
		}
		path := filepath.Join(dir, e.Name())
		fileInfo, err := os.Lstat(path)
		if err != nil {
			return nil, err
		}
		if fileInfo.Mode()&fs.ModeSymlink != 0 || !fileInfo.Mode().IsRegular() {
			return nil, fmt.Errorf("declaration must be a regular file: %s", path)
		}
		p, err := Load(path, root)
		if err != nil {
			return nil, err
		}
		if prev, ok := branches[p.Branch]; ok {
			return nil, fmt.Errorf("multiple plans manage branch %q (%s, %s)", p.Branch, prev, e.Name())
		}
		branches[p.Branch] = e.Name()
		out = append(out, p)
	}
	return out, nil
}
