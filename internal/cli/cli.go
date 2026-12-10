package cli

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/kimata1007/gitform/internal/agent"
	"github.com/kimata1007/gitform/internal/gitx"
	"github.com/kimata1007/gitform/internal/plan"
	"github.com/kimata1007/gitform/internal/store"
)

func Run(args []string) error {
	if len(args) == 0 {
		return usage()
	}
	switch args[0] {
	case "agent":
		if len(args) < 2 {
			return usage()
		}
		switch args[1] {
		case "serve":
			return agent.Serve()
		case "start":
			return start()
		case "stop":
			_, e := agent.Send(agent.Request{Action: "stop"})
			return e
		case "status":
			r, e := agent.Send(agent.Request{Action: "ping"})
			if e == nil {
				fmt.Println(r.Message)
				return nil
			}
			fmt.Println("stopped")
			return nil
		default:
			return usage()
		}
	case "register":
		if e := startIfNeeded(); e != nil {
			return e
		}
		r, e := agent.Send(agent.Request{Action: "register", Path: "."})
		if e == nil {
			fmt.Println(r.Message)
		}
		return e
	case "unregister":
		r, e := agent.Send(agent.Request{Action: "unregister", Path: "."})
		if e == nil {
			fmt.Println(r.Message)
		}
		return e
	case "validate":
		return validate()
	case "status":
		r, e := agent.Send(agent.Request{Action: "status", Path: "."})
		if e != nil {
			return e
		}
		for _, line := range r.Lines {
			fmt.Println(line)
		}
		if len(r.Lines) == 0 {
			fmt.Println("No commits or plans")
		}
		return nil
	case "logs":
		sock, _, e := agent.Paths()
		if e != nil {
			return e
		}
		b, e := os.ReadFile(filepath.Join(filepath.Dir(sock), "agent.log"))
		if e != nil && !os.IsNotExist(e) {
			return e
		}
		fmt.Print(string(b))
		return nil
	case "events":
		return events(args[1:])
	default:
		return usage()
	}
}
func usage() error {
	return fmt.Errorf("usage: gitform agent {start|stop|status} | register | unregister | status | logs | events [--follow] | validate")
}
func start() error {
	if _, e := agent.Send(agent.Request{Action: "ping"}); e == nil {
		return nil
	}
	sock, _, e := agent.Paths()
	if e != nil {
		return e
	}
	logPath := filepath.Join(filepath.Dir(sock), "agent.log")
	f, e := os.OpenFile(logPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if e != nil {
		return e
	}
	defer f.Close()
	exe, e := os.Executable()
	if e != nil {
		return e
	}
	cmd := exec.Command(exe, "agent", "serve")
	cmd.Stdin = nil
	cmd.Stdout = f
	cmd.Stderr = f
	if e = cmd.Start(); e != nil {
		return e
	}
	_ = cmd.Process.Release()
	for i := 0; i < 50; i++ {
		if _, e = agent.Send(agent.Request{Action: "ping"}); e == nil {
			return nil
		}
		time.Sleep(100 * time.Millisecond)
	}
	return fmt.Errorf("agent failed to start; inspect gitform logs")
}
func startIfNeeded() error {
	if _, e := agent.Send(agent.Request{Action: "ping"}); e == nil {
		return nil
	}
	return start()
}
func validate() error {
	r, e := gitx.Open(".")
	if e != nil {
		return e
	}
	ps, e := plan.Discover(r.Root)
	if e != nil {
		return e
	}
	if len(ps) == 0 {
		fmt.Println("No declarations found in .gitform/")
		return nil
	}
	for _, p := range ps {
		if e := r.ValidateBranch(p.Branch); e != nil {
			return fmt.Errorf("%s: %w", p.Path, e)
		}
		fmt.Printf("valid: %s (%s, %d commits)\n", p.Path, p.Branch, len(p.Commits))
	}
	return nil
}
func events(args []string) error {
	follow := false
	after := int64(0)
	for i := 0; i < len(args); i++ {
		if args[i] == "--follow" {
			follow = true
		} else if args[i] == "--after" && i+1 < len(args) {
			i++
			n, e := strconv.ParseInt(args[i], 10, 64)
			if e != nil {
				return e
			}
			after = n
		} else {
			return usage()
		}
	}
	r, e := gitx.Open(".")
	if e != nil {
		return e
	}
	db, e := store.Open()
	if e != nil {
		return e
	}
	defer db.Close()
	for {
		lines, e := db.Events(r.Root, after)
		if e != nil {
			return e
		}
		for _, line := range lines {
			fmt.Println(line)
			fields := strings.Fields(line)
			if len(fields) > 0 {
				if n, e := strconv.ParseInt(fields[0], 10, 64); e == nil {
					after = n
				}
			}
		}
		if !follow {
			return nil
		}
		time.Sleep(time.Second)
	}
}
