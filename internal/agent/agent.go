package agent

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/fsnotify/fsnotify"
	"github.com/kimata1007/gitform/internal/gh"
	"github.com/kimata1007/gitform/internal/gitx"
	"github.com/kimata1007/gitform/internal/plan"
	"github.com/kimata1007/gitform/internal/store"
)

type Request struct {
	Action string `json:"action"`
	Path   string `json:"path,omitempty"`
	After  int64  `json:"after,omitempty"`
}
type Response struct {
	OK      bool     `json:"ok"`
	Message string   `json:"message,omitempty"`
	Lines   []string `json:"lines,omitempty"`
}

func Paths() (string, string, error) {
	base, e := os.UserConfigDir()
	if e != nil {
		return "", "", e
	}
	dir := filepath.Join(base, "gitform")
	if e = os.MkdirAll(dir, 0700); e != nil {
		return "", "", e
	}
	return filepath.Join(dir, "agent.sock"), filepath.Join(dir, "agent.pid"), nil
}
func Send(req Request) (Response, error) {
	sock, _, e := Paths()
	if e != nil {
		return Response{}, e
	}
	c, e := net.DialTimeout("unix", sock, 2*time.Second)
	if e != nil {
		return Response{}, e
	}
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(5 * time.Second))
	if e = json.NewEncoder(c).Encode(req); e != nil {
		return Response{}, e
	}
	var res Response
	e = json.NewDecoder(c).Decode(&res)
	if e != nil {
		return res, e
	}
	if !res.OK {
		return res, fmt.Errorf("%s", res.Message)
	}
	return res, nil
}

type daemon struct {
	db       *store.Store
	mu       sync.Mutex
	repos    map[string]*sync.Mutex
	listener net.Listener
	stop     chan struct{}
	stopOnce sync.Once
	wg       sync.WaitGroup
	connWG   sync.WaitGroup
}

func Serve() error {
	slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stderr, nil)))
	sock, pid, e := Paths()
	if e != nil {
		return e
	}
	if c, e := net.DialTimeout("unix", sock, 200*time.Millisecond); e == nil {
		c.Close()
		return fmt.Errorf("agent is already running")
	}
	_ = os.Remove(sock)
	l, e := net.Listen("unix", sock)
	if e != nil {
		return e
	}
	defer l.Close()
	_ = os.Chmod(sock, 0600)
	defer os.Remove(sock)
	_ = os.WriteFile(pid, []byte(fmt.Sprint(os.Getpid())), 0600)
	defer os.Remove(pid)
	db, e := store.Open()
	if e != nil {
		return e
	}
	defer db.Close()
	d := &daemon{db: db, repos: map[string]*sync.Mutex{}, listener: l, stop: make(chan struct{})}
	slog.Info("agent started", "socket", sock)
	watchDone := make(chan struct{})
	go func() { d.watch(); close(watchDone) }()
	for {
		c, e := l.Accept()
		if e != nil {
			select {
			case <-d.stop:
				<-watchDone
				d.connWG.Wait()
				return nil
			default:
				d.stopOnce.Do(func() { close(d.stop) })
				<-watchDone
				d.connWG.Wait()
				return e
			}
		}
		d.connWG.Add(1)
		go d.handle(c)
	}
}
func (d *daemon) lock(path string) *sync.Mutex {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.repos[path] == nil {
		d.repos[path] = &sync.Mutex{}
	}
	return d.repos[path]
}
func (d *daemon) handle(c net.Conn) {
	defer d.connWG.Done()
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(30 * time.Second))
	var q Request
	dec := json.NewDecoder(c)
	res := Response{OK: true}
	if e := dec.Decode(&q); e != nil {
		res = Response{Message: e.Error()}
	} else {
		res = d.dispatch(q)
	}
	_ = json.NewEncoder(c).Encode(res)
}
func (d *daemon) dispatch(q Request) Response {
	switch q.Action {
	case "ping":
		return Response{OK: true, Message: "running"}
	case "stop":
		d.stopOnce.Do(func() { close(d.stop) })
		_ = d.listener.Close()
		return Response{OK: true, Message: "stopping"}
	case "register":
		r, e := gitx.Open(q.Path)
		if e != nil {
			return fail(e)
		}
		if e = os.MkdirAll(filepath.Join(r.Root, ".gitform"), 0700); e != nil {
			return fail(e)
		}
		info, e := os.Lstat(filepath.Join(r.Root, ".gitform"))
		if e != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			return Response{Message: ".gitform must be a real directory inside the repository"}
		}
		if e = exclude(r); e != nil {
			return fail(e)
		}
		tracked, e := r.Run("ls-files", "--", ".gitform")
		if e != nil {
			return fail(e)
		}
		if strings.TrimSpace(string(tracked)) != "" {
			return Response{Message: ".gitform is tracked by Git; remove it from the index before registering"}
		}
		if e = ensureInstructions(r.Root); e != nil {
			return fail(e)
		}
		if e = d.db.Register(r.Root, r.Common); e != nil {
			return fail(e)
		}
		return Response{OK: true, Message: "registered " + r.Root}
	case "unregister":
		r, e := gitx.Open(q.Path)
		if e != nil {
			return fail(e)
		}
		if e = d.db.Unregister(r.Root); e != nil {
			return fail(e)
		}
		return Response{OK: true, Message: "unregistered " + r.Root}
	case "status":
		r, e := gitx.Open(q.Path)
		if e != nil {
			return fail(e)
		}
		lines, e := d.db.Status(r.Root)
		if e != nil {
			return fail(e)
		}
		plans, e := plan.Discover(r.Root)
		if e != nil {
			return fail(e)
		}
		for _, p := range plans {
			lines = append(lines, fmt.Sprintf("%s: declared (%d commits)", p.Branch, len(p.Commits)))
			if sha, ok, err := r.Ref(p.Branch); err == nil && ok {
				lines = append(lines, fmt.Sprintf("  commit head: %s", sha))
			}
			if p.Push != nil {
				if sha, ok, err := d.db.PushedSHA(r.Root, p.Branch, p.Push.Remote); err == nil && ok {
					lines = append(lines, fmt.Sprintf("  push %s: %s", p.Push.Remote, sha))
				}
				if sha, err := r.RemoteSHA(p.Push.Remote, p.Branch); err == nil {
					if sha == "" {
						sha = "absent"
					}
					lines = append(lines, fmt.Sprintf("  remote %s: %s", p.Push.Remote, sha))
				}
			}
			if _, number, _, _, _, ok, err := d.db.PR(r.Root, p.Branch); err == nil && ok {
				if pr, err := gh.State(r.Root, number); err == nil {
					lines = append(lines, fmt.Sprintf("  PR #%d: %s", number, strings.ToLower(pr.State)))
					if signals, err := gh.Signals(r.Root, number); err == nil {
						for _, s := range signals {
							if s.Kind == "ci" || s.Kind == "review" {
								lines = append(lines, fmt.Sprintf("  %s %s: %s", s.Kind, s.SHA, s.Payload))
							}
						}
					}
				}
			}
		}
		return Response{OK: true, Lines: lines}
	case "events":
		r, e := gitx.Open(q.Path)
		if e != nil {
			return fail(e)
		}
		lines, e := d.db.Events(r.Root, q.After)
		if e != nil {
			return fail(e)
		}
		return Response{OK: true, Lines: lines}
	case "logs":
		_, log, e := Paths()
		if e != nil {
			return fail(e)
		}
		b, e := os.ReadFile(filepath.Join(filepath.Dir(log), "agent.log"))
		if e != nil && !os.IsNotExist(e) {
			return fail(e)
		}
		return Response{OK: true, Message: string(b)}
	default:
		return Response{Message: "unknown agent request"}
	}
}

func ensureInstructions(root string) error {
	path := filepath.Join(root, "AGENTS.md")
	if info, err := os.Lstat(path); err == nil && (info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular()) {
		return fmt.Errorf("AGENTS.md must be a regular file")
	}
	data, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	const start = "<!-- gitform instructions:start -->"
	const section = "<!-- gitform instructions:start -->\nUse Gitform declarations in `.gitform/*.yaml` (version 1) for asynchronous Git operations. Mark a completed commit `ready` only after its files are final; keep commit IDs stable and never edit a completed commit declaration. Use explicit `push.state: ready` and an existing remote to permit a push. Declare PRs only when wanted; PR creation requires an explicitly ready push. Run `gitform validate`, `gitform status`, and `gitform events` to inspect results. Never retry an operation reported as unknown before a human checks Git/GitHub. Removing declarations does not undo completed operations.\n<!-- gitform instructions:end -->\n"
	if strings.Contains(string(data), start) {
		return nil
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0644)
	if err != nil {
		return err
	}
	defer f.Close()
	if len(data) > 0 && !strings.HasSuffix(string(data), "\n") {
		if _, err = f.WriteString("\n"); err != nil {
			return err
		}
	}
	if len(data) > 0 {
		if _, err = f.WriteString("\n"); err != nil {
			return err
		}
	}
	_, err = f.WriteString(section)
	return err
}
func fail(e error) Response { return Response{Message: e.Error()} }
func exclude(r *gitx.Repo) error {
	b, e := r.Run("rev-parse", "--git-path", "info/exclude")
	if e != nil {
		return e
	}
	p := strings.TrimSpace(string(b))
	if !filepath.IsAbs(p) {
		p = filepath.Join(r.Root, p)
	}
	if info, err := os.Lstat(p); err == nil && (info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular()) {
		return fmt.Errorf("Git exclude must be a regular file")
	}
	data, e := os.ReadFile(p)
	if e != nil && !os.IsNotExist(e) {
		return e
	}
	for _, line := range strings.Split(string(data), "\n") {
		if strings.TrimSpace(line) == "/.gitform/" {
			return nil
		}
	}
	f, e := os.OpenFile(p, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if e != nil {
		return e
	}
	defer f.Close()
	if len(data) > 0 && !strings.HasSuffix(string(data), "\n") {
		if _, e = f.WriteString("\n"); e != nil {
			return e
		}
	}
	_, e = f.WriteString("\n# Gitform declarations (local only)\n/.gitform/\n")
	return e
}

func (d *daemon) watch() { // Reconciliation is periodic even when filesystem notifications are lost.
	w, _ := fsnotify.NewWatcher()
	if w != nil {
		defer w.Close()
	}
	ticker := time.NewTicker(15 * time.Second)
	defer ticker.Stop()
	run := func() {
		roots, e := d.db.Repositories()
		if e != nil {
			return
		}
		for _, root := range roots {
			if w != nil {
				_ = w.Add(filepath.Join(root, ".gitform"))
			}
			common := root
			if repo, e := gitx.Open(root); e == nil {
				common = repo.Common
			}
			lock := d.lock(common)
			if !lock.TryLock() {
				continue
			}
			d.wg.Add(1)
			go func(root string, lock *sync.Mutex) {
				defer d.wg.Done()
				defer lock.Unlock()
				_ = d.reconcile(root)
			}(root, lock)
		}
	}
	run()
	for {
		select {
		case <-ticker.C:
			run()
		case _, ok := <-watchEvents(w):
			if ok {
				run()
			}
		case <-d.stop:
			d.wg.Wait()
			return
		}
	}
}
func watchEvents(w *fsnotify.Watcher) <-chan fsnotify.Event {
	if w == nil {
		return make(chan fsnotify.Event)
	}
	return w.Events
}
func (d *daemon) reconcile(root string) error {
	r, e := gitx.Open(root)
	if e != nil {
		return e
	}
	plans, e := plan.Discover(r.Root)
	if e != nil {
		return e
	}
	for _, p := range plans {
		previousPRState, hadPlan, e := d.db.PlanPRState(r.Root, p.Branch)
		if e != nil {
			return e
		}
		currentPRState := ""
		if p.PR != nil {
			currentPRState = p.PR.State
		}
		allowReopen := hadPlan && previousPRState == "closed" && currentPRState != "" && currentPRState != "closed"
		if e = d.db.SavePlan(r.Root, p.Branch, p.Path, p.Hash, currentPRState); e != nil {
			return e
		}
		if e = d.apply(r, p, allowReopen); e != nil {
			slog.Error("plan reconciliation failed", "repository", r.Root, "branch", p.Branch, "error", e)
			_ = d.db.Event(r.Root, p.Branch, "error", "", e.Error())
		} else if p.PR == nil {
			if _, number, _, _, _, ok, err := d.db.PR(r.Root, p.Branch); err == nil && ok {
				_ = d.monitorPR(r.Root, p.Branch, number)
			}
		}
		if p.Push != nil {
			remoteSHA, err := r.RemoteSHA(p.Push.Remote, p.Branch)
			if err == nil {
				confirmed, known, _ := d.db.PushedSHA(r.Root, p.Branch, p.Push.Remote)
				if !known || remoteSHA != confirmed {
					_ = d.db.Event(r.Root, p.Branch, "remote-ref", remoteSHA, p.Push.Remote+" refs/heads/"+p.Branch)
				}
			}
		}
	}
	return nil
}
func expand(root string, patterns []string) ([]string, error) {
	set := map[string]bool{}
	for _, pattern := range patterns {
		matches, e := filepath.Glob(filepath.Join(root, pattern))
		if e != nil {
			return nil, e
		}
		if len(matches) == 0 {
			if strings.ContainsAny(pattern, "*?[") {
				return nil, fmt.Errorf("pattern %q matched nothing", pattern)
			}
			matches = []string{filepath.Join(root, pattern)}
		}
		for _, m := range matches {
			rel, e := filepath.Rel(root, m)
			if e != nil || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
				return nil, fmt.Errorf("path escapes repository")
			}
			set[filepath.ToSlash(rel)] = true
		}
	}
	out := make([]string, 0, len(set))
	for x := range set {
		out = append(out, x)
	}
	sort.Strings(out)
	return out, nil
}
func fingerprint(c plan.Commit) string {
	h := sha256.New()
	fmt.Fprintf(h, "%s\x00%s\x00", c.ID, c.Message)
	files := append([]string(nil), c.Files...)
	sort.Strings(files)
	for _, f := range files {
		fmt.Fprintf(h, "%s\x00", f)
	}
	return hex.EncodeToString(h.Sum(nil))
}
func (d *daemon) apply(r *gitx.Repo, p *plan.Plan, allowReopen bool) error {
	// Observe the associated PR before performing any local or remote writes.
	_, number, _, _, _, known, err := d.db.PR(r.Root, p.Branch)
	if err != nil {
		return err
	}
	if known {
		observed, err := gh.State(r.Root, number)
		if err != nil {
			return err
		}
		if err := d.monitorPR(r.Root, p.Branch, number); err != nil {
			return err
		}
		if strings.EqualFold(observed.State, "MERGED") {
			return nil
		}
		if strings.EqualFold(observed.State, "CLOSED") {
			if !allowReopen || p.PR == nil || p.PR.State == "closed" {
				return nil
			}
			// Reopen the existing PR before allowing subsequent writes.
			return d.applyPR(r, p, "", true, allowReopen)
		}
	}
	if e := r.ValidateBranch(p.Branch); e != nil {
		return e
	}
	baseRef := "HEAD"
	if _, exists, e := r.Ref(p.Branch); e != nil {
		return e
	} else if exists {
		baseRef = "refs/heads/" + p.Branch
	}
	trackedPlan, e := r.Run("ls-tree", "-r", "--name-only", baseRef, "--", ".gitform")
	if e != nil && baseRef != "HEAD" {
		return e
	}
	if strings.TrimSpace(string(trackedPlan)) != "" {
		return fmt.Errorf(".gitform is tracked in the managed branch; refusing to commit")
	}
	ref, exists, e := r.Ref(p.Branch)
	if e != nil {
		return e
	}
	dbHead, recorded, e := d.db.BranchHead(r.Root, p.Branch)
	if e != nil {
		return e
	}
	if recorded && (!exists || ref != dbHead) {
		recoverable := false
		for _, commit := range p.Commits {
			planned, _, found, err := d.db.RecoverCommit(r.Root, p.Branch, commit.ID)
			if err != nil {
				return err
			}
			if found && planned != "" && ref == planned {
				recoverable = true
				break
			}
		}
		if !recoverable {
			return fmt.Errorf("managed branch moved outside Gitform: database expects %s, Git has %s", dbHead, ref)
		}
	}
	if exists {
		if e = r.RejectCheckedOut(p.Branch); e != nil {
			return e
		}
	}
	missingCommit := false
	previousCommit := ""
	for _, declared := range p.Commits {
		sha, _, parent, _, found, err := d.db.Commit(r.Root, p.Branch, declared.ID)
		if err != nil {
			return err
		}
		if !found {
			missingCommit = true
			continue
		}
		if missingCommit {
			return fmt.Errorf("completed commits are no longer a declaration-order prefix; refusing to rewrite history")
		}
		if previousCommit != "" && parent != previousCommit {
			return fmt.Errorf("completed commit order changed in declaration; refusing to rewrite history")
		}
		previousCommit = sha
	}
	blocked := false
	for _, c := range p.Commits {
		if c.State != "ready" {
			blocked = true
			break
		}
		fp := fingerprint(c)
		sha, tree, parent, oldfp, found, e := d.db.Commit(r.Root, p.Branch, c.ID)
		if e != nil {
			return e
		}
		if found {
			if oldfp != fp {
				return fmt.Errorf("executed commit %q was edited; refusing history rewrite", c.ID)
			}
			if !ancestor(r, sha, p.Branch) {
				return fmt.Errorf("executed commit %q is no longer on branch %s", c.ID, p.Branch)
			}
			ref, exists, e = r.Ref(p.Branch)
			if e != nil {
				return e
			}
			continue
		}
		files, e := expand(r.Root, c.Files)
		if e != nil {
			return e
		}
		planned, _, hasOp, e := d.db.RecoverCommit(r.Root, p.Branch, c.ID)
		if e != nil {
			return e
		}
		if hasOp {
			if planned == "" {
				return fmt.Errorf("commit %q outcome is unknown; refusing to retry", c.ID)
			}
			ref, exists, e = r.Ref(p.Branch)
			if e != nil {
				return e
			}
			if exists && ref == planned {
				treeB, e := r.Run("show", "-s", "--format=%T", planned)
				if e != nil {
					return e
				}
				parentB, e := r.Run("show", "-s", "--format=%P", planned)
				if e != nil {
					return e
				}
				parent = strings.TrimSpace(string(parentB))
				tree = strings.TrimSpace(string(treeB))
				if e = d.db.RecordCommit(r.Root, p.Branch, c.ID, planned, tree, parent, fp); e != nil {
					return e
				}
				if e = d.db.CompleteCommitRecovery(r.Root, p.Branch, c.ID); e != nil {
					return e
				}
				continue
			}
			return fmt.Errorf("commit %q outcome is unknown; refusing to retry", c.ID)
		}
		idOp, e := d.db.Intent(r.Root, p.Branch, "commit", c.ID, ref, "")
		if e != nil {
			return e
		}
		sha, tree, e = r.Commit(p.Branch, c.ID, c.Message, files, ref, func(s, t string) error {
			return d.db.RecordPlannedCommit(idOp, s)
		})
		if e != nil {
			_ = d.db.FinishOperation(idOp, "error", e.Error())
			return e
		}
		parentB, e := r.Run("show", "-s", "--format=%P", sha)
		if e != nil {
			return e
		}
		parent = strings.TrimSpace(string(parentB))
		if e = d.db.CompleteCommit(idOp, r.Root, p.Branch, c.ID, sha, tree, parent, fp); e != nil {
			return e
		}
		if e = d.db.Event(r.Root, p.Branch, "commit", sha, c.Message); e != nil {
			return e
		}
		ref = sha
		exists = true
	}
	if !exists {
		ref, exists, e = r.Ref(p.Branch)
		if e != nil {
			return e
		}
	}
	if p.Push != nil && p.Push.State == "ready" && exists {
		if op, remote, _, planned, pending, e := d.db.LatestUnresolved(r.Root, p.Branch, "push"); e != nil {
			return e
		} else if pending {
			remoteSHA, e := r.RemoteSHA(remote, p.Branch)
			if e != nil {
				return e
			}
			if planned != "" && remoteSHA == planned {
				_ = d.db.FinishOperation(op, "done", "")
				_ = d.db.RecordPush(r.Root, p.Branch, remote, planned)
			} else {
				return fmt.Errorf("push outcome is unknown (remote has %q, expected %q); refusing to retry", remoteSHA, planned)
			}
		}
		pushed, known, e := d.db.PushedSHA(r.Root, p.Branch, p.Push.Remote)
		if e != nil {
			return e
		}
		remoteSHA, e := r.RemoteSHA(p.Push.Remote, p.Branch)
		if e != nil {
			return e
		}
		if remoteSHA == ref {
			_ = d.db.RecordPush(r.Root, p.Branch, p.Push.Remote, ref)
			return d.applyPRIfAllowed(r, p, ref, exists, allowReopen, blocked)
		}
		if remoteSHA != "" && !r.IsAncestor(remoteSHA, ref) {
			return fmt.Errorf("remote branch diverged or is ahead (remote %s, local %s); refusing to push", remoteSHA, ref)
		}
		if known && pushed == ref && remoteSHA != ref {
			return fmt.Errorf("remote branch changed after the last confirmed push (remote %s, expected %s)", remoteSHA, ref)
		}
		if !known || pushed != ref {
			op, e := d.db.Intent(r.Root, p.Branch, "push", p.Push.Remote, ref, ref)
			if e != nil {
				return e
			}
			if e = r.Push(p.Push.Remote, p.Branch, ref); e != nil {
				_ = d.db.FinishOperation(op, "unknown", e.Error())
				return e
			}
			_ = d.db.FinishOperation(op, "done", "")
			_ = d.db.RecordPush(r.Root, p.Branch, p.Push.Remote, ref)
			_ = d.db.Event(r.Root, p.Branch, "push", ref, p.Push.Remote)
		}
	}
	return d.applyPRIfAllowed(r, p, ref, exists, allowReopen, blocked)
}

func (d *daemon) applyPRIfAllowed(r *gitx.Repo, p *plan.Plan, ref string, exists, allowReopen, blocked bool) error {
	if p.PR != nil && (!blocked || p.PR.State == "closed") {
		return d.applyPR(r, p, ref, exists, allowReopen)
	}
	return nil
}
func ancestor(r *gitx.Repo, sha, branch string) bool {
	_, e := r.Run("merge-base", "--is-ancestor", sha, "refs/heads/"+branch)
	return e == nil
}
func (d *daemon) applyPR(r *gitx.Repo, p *plan.Plan, head string, exists bool, allowReopen bool) error {
	pr := p.PR
	if pr.State != "closed" {
		if p.Push == nil || p.Push.State != "ready" {
			return fmt.Errorf("PR requires an explicitly ready push")
		}
		if !exists {
			return fmt.Errorf("PR requires a branch head")
		}
	}
	_, number, _, _, oldState, has, e := d.db.PR(r.Root, p.Branch)
	if e != nil {
		return e
	}
	opID, _, _, _, unresolved, e := d.db.LatestUnresolved(r.Root, p.Branch, "pr-create")
	if e != nil {
		return e
	}
	var found *gh.PR
	if has {
		pstate, e := gh.State(r.Root, number)
		if e == nil {
			found = &pstate
		} else if strings.Contains(strings.ToLower(e.Error()), "not found") {
			found = nil
		} else {
			return e
		}
	}
	if found == nil {
		candidates, e := gh.List(r.Root, p.Branch, pr.Base)
		if e != nil {
			return e
		}
		if len(candidates) > 1 {
			return fmt.Errorf("multiple pull requests match head/base; refusing to choose")
		}
		if len(candidates) == 1 {
			found = &candidates[0]
		}
	}
	if unresolved {
		if found == nil {
			return fmt.Errorf("PR creation outcome is unknown; no matching PR found, human confirmation required")
		}
		repoID, err := gh.RepositoryID(r.Root)
		if err != nil {
			return err
		}
		if e = d.db.CompletePR(opID, r.Root, p.Branch, repoID, found.ID, found.Number, found.HeadRefName, found.BaseRefName, strings.ToLower(found.State)); e != nil {
			return e
		}
	}
	repoID := ""
	if found != nil {
		repoID, e = gh.RepositoryID(r.Root)
		if e != nil {
			return e
		}
	}
	if found != nil && strings.EqualFold(found.State, "MERGED") {
		_ = d.db.SavePR(r.Root, p.Branch, repoID, found.ID, found.Number, p.Branch, pr.Base, "merged")
		return d.monitorPR(r.Root, p.Branch, found.Number)
	}
	if found != nil && strings.EqualFold(found.State, "CLOSED") && pr.State != "closed" {
		if oldState != "closed" || !allowReopen {
			_ = d.db.SavePR(r.Root, p.Branch, repoID, found.ID, found.Number, p.Branch, pr.Base, "closed")
			_ = d.monitorPR(r.Root, p.Branch, found.Number)
			return fmt.Errorf("PR was closed externally; change its declaration after confirming the existing PR to reopen")
		}
		if e = gh.Reopen(r.Root, found.Number); e != nil {
			return e
		}
		state, stateErr := gh.State(r.Root, found.Number)
		e = stateErr
		if e != nil {
			return e
		}
		found = &state
	}
	if pr.State == "closed" {
		if found == nil {
			return nil
		}
		if !strings.EqualFold(found.State, "CLOSED") {
			if e = gh.Close(r.Root, found.Number); e != nil {
				return e
			}
		}
		if e = d.db.SavePR(r.Root, p.Branch, repoID, found.ID, found.Number, p.Branch, pr.Base, "closed"); e != nil {
			return e
		}
		return d.monitorPR(r.Root, p.Branch, found.Number)
	}
	if found == nil {
		op, e := d.db.Intent(r.Root, p.Branch, "pr-create", pr.Base, head, "")
		if e != nil {
			return e
		}
		created, e := gh.Create(r.Root, p.Branch, pr.Base, pr.Title, pr.Body, pr.State == "draft")
		if e != nil {
			_ = d.db.FinishOperation(op, "unknown", e.Error())
			return fmt.Errorf("PR create result uncertain; refusing retry: %w", e)
		}
		repoID, e = gh.RepositoryID(r.Root)
		if e != nil {
			return e
		}
		if e = d.db.CompletePR(op, r.Root, p.Branch, repoID, created.ID, created.Number, p.Branch, pr.Base, strings.ToLower(created.State)); e != nil {
			return e
		}
		found = &created
	}
	if strings.EqualFold(found.State, "CLOSED") {
		return fmt.Errorf("PR was closed externally; update declaration explicitly after human confirmation")
	}
	if found.Title != pr.Title || found.Body != pr.Body || found.IsDraft != (pr.State == "draft") {
		if e = gh.Edit(r.Root, found.Number, pr.Title, pr.Body, pr.State == "draft"); e != nil {
			return e
		}
	}
	state := strings.ToLower(found.State)
	if pr.State == "draft" {
		state = "draft"
	} else {
		state = "open"
	}
	if repoID == "" {
		repoID, e = gh.RepositoryID(r.Root)
		if e != nil {
			return e
		}
	}
	if e = d.db.SavePR(r.Root, p.Branch, repoID, found.ID, found.Number, p.Branch, pr.Base, state); e != nil {
		return e
	}
	return d.monitorPR(r.Root, p.Branch, found.Number)
}

func (d *daemon) monitorPR(repo, branch string, number int) error {
	signals, err := gh.Signals(repo, number)
	if err != nil {
		return err
	}
	for _, signal := range signals {
		if err = d.db.Event(repo, branch, signal.Kind, signal.SHA, signal.Payload); err != nil {
			return err
		}
	}
	return nil
}
