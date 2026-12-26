package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"github.com/kimata1007/gitform/internal/api"
	"github.com/kimata1007/gitform/internal/client"
	"github.com/kimata1007/gitform/internal/config"
	"github.com/kimata1007/gitform/internal/domain"
)

var (
	Version     = "dev"
	sendRequest = client.Send
)

var serve func() error

func Run(args []string, startServer func() error, startController func() error, issueToken func() (AgentTokenFiles, error)) error {
	serve = startServer
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	root := newRoot(issueToken)
	if startController != nil {
		controller := &cobra.Command{Use: "controller", Args: cobra.NoArgs}
		controller.AddCommand(&cobra.Command{Use: "serve", Args: cobra.NoArgs, RunE: func(*cobra.Command, []string) error {
			return startController()
		}})
		root.AddCommand(controller)
	}
	root.SetArgs(args)
	return root.ExecuteContext(ctx)
}

func newRoot(issueToken func() (AgentTokenFiles, error)) *cobra.Command {
	root := &cobra.Command{Use: "gitform", Short: "Declared Git operations safely", SilenceUsage: true, SilenceErrors: true}
	root.Version = Version
	agent := agentCommand()
	if issueToken != nil {
		agent.AddCommand(agentTokenCommand(issueToken))
	}
	root.AddCommand(agent, registerCommand(), unregisterCommand(), validateCommand(), statusCommand(), eventsCommand(), logsCommand())
	return root
}

func agentCommand() *cobra.Command {
	cmd := &cobra.Command{Use: "agent", Short: "Manage the local Gitform agent", Args: cobra.NoArgs}
	cmd.AddCommand(&cobra.Command{Use: "serve", Args: cobra.NoArgs, RunE: func(*cobra.Command, []string) error { return serve() }})
	cmd.AddCommand(&cobra.Command{Use: "start", Args: cobra.NoArgs, RunE: func(c *cobra.Command, _ []string) error { return start(c.Context()) }})
	cmd.AddCommand(&cobra.Command{Use: "stop", Args: cobra.NoArgs, RunE: func(c *cobra.Command, _ []string) error {
		_, err := sendRequest(c.Context(), api.Request{Action: "stop"})
		return err
	}})
	cmd.AddCommand(&cobra.Command{Use: "status", Args: cobra.NoArgs, RunE: func(c *cobra.Command, _ []string) error {
		res, err := sendRequest(c.Context(), api.Request{Action: "ping"})
		if err != nil {
			_, writeErr := fmt.Fprintln(c.OutOrStdout(), "stopped")
			return writeErr
		}
		_, err = fmt.Fprintln(c.OutOrStdout(), res.Message)
		return err
	}})
	return cmd
}

func registerCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "register [repository-path ...]",
		Short: "Register Git repositories (defaults to the current repository)",
		Args:  cobra.ArbitraryArgs,
		RunE: func(c *cobra.Command, paths []string) error {
			if err := start(c.Context()); err != nil {
				return err
			}
			if len(paths) == 0 {
				paths = []string{"."}
			}
			var registrationErrors []error
			for _, path := range paths {
				if err := c.Context().Err(); err != nil {
					return errors.Join(append(registrationErrors, err)...)
				}
				absolutePath, err := filepath.Abs(path)
				if err != nil {
					registrationErrors = append(registrationErrors, fmt.Errorf("resolve %q: %w", path, err))
					continue
				}
				res, err := sendRequest(c.Context(), api.Request{Action: "register", Path: absolutePath})
				if err != nil {
					registrationErrors = append(registrationErrors, fmt.Errorf("register %q: %w", path, err))
					continue
				}
				if _, err := fmt.Fprintln(c.OutOrStdout(), res.Message); err != nil {
					return errors.Join(append(registrationErrors, err)...)
				}
			}
			return errors.Join(registrationErrors...)
		},
	}
}

func unregisterCommand() *cobra.Command {
	return &cobra.Command{Use: "unregister", Short: "Stop managing the current Git repository", Args: cobra.NoArgs, RunE: func(c *cobra.Command, _ []string) error {
		res, err := sendRequest(c.Context(), api.Request{Action: "unregister", Path: "."})
		if err == nil {
			_, err = fmt.Fprintln(c.OutOrStdout(), res.Message)
		}
		return err
	}}
}

func validateCommand() *cobra.Command {
	return &cobra.Command{Use: "validate", Short: "Validate declarations in the current repository", Args: cobra.NoArgs, RunE: func(c *cobra.Command, _ []string) error {
		res, err := sendRequest(c.Context(), api.Request{Action: "validate", Path: "."})
		if err == nil {
			for _, line := range res.Lines {
				if _, err = fmt.Fprintln(c.OutOrStdout(), line); err != nil {
					return err
				}
			}
		}
		return err
	}}
}

func statusCommand() *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{Use: "status", Short: "Show reconciled repository state", Args: cobra.NoArgs, RunE: func(c *cobra.Command, _ []string) error {
		res, err := sendRequest(c.Context(), api.Request{Action: "status", Path: "."})
		if err != nil {
			return err
		}
		if len(res.Lines) == 0 {
			return nil
		}
		var status domain.RepositoryStatus
		if err = json.Unmarshal([]byte(res.Lines[0]), &status); err != nil {
			return err
		}
		if asJSON {
			return json.NewEncoder(c.OutOrStdout()).Encode(status)
		}
		if _, err = fmt.Fprintf(c.OutOrStdout(), "Repository: %s\n", status.Repository); err != nil {
			return err
		}
		for _, p := range status.Plans {
			if _, err = fmt.Fprintf(c.OutOrStdout(), "Branch: %s\n", p.Branch); err != nil {
				return err
			}
			if p.Ref != "" {
				if _, err = fmt.Fprintf(c.OutOrStdout(), "  head: %s\n", p.Ref); err != nil {
					return err
				}
			}
			for _, commit := range p.Commits {
				if _, err = fmt.Fprintf(c.OutOrStdout(), "  commit %s: %s %s\n", commit.ID, commit.State, commit.SHA); err != nil {
					return err
				}
			}
		}
		for _, op := range status.Unresolved {
			if _, err = fmt.Fprintf(c.OutOrStdout(), "Unresolved operation %d: %s %s\n", op.ID, op.Kind, op.Phase); err != nil {
				return err
			}
		}
		return nil
	}}
	cmd.Flags().BoolVar(&asJSON, "json", false, "print machine-readable JSON")
	return cmd
}

func eventsCommand() *cobra.Command {
	var follow bool
	var asJSON bool
	var after int64
	cmd := &cobra.Command{Use: "events", Short: "Print repository events as JSON Lines", Args: cobra.NoArgs, PreRunE: func(_ *cobra.Command, _ []string) error {
		if after < 0 {
			return fmt.Errorf("--after must be zero or greater")
		}
		return nil
	}, RunE: func(c *cobra.Command, _ []string) error {
		for {
			res, err := sendRequest(c.Context(), api.Request{Action: "events", Path: ".", After: after})
			if err != nil {
				return err
			}
			for _, line := range res.Lines {
				var event domain.Event
				if err := json.Unmarshal([]byte(line), &event); err != nil {
					return fmt.Errorf("agent returned an invalid JSON event: %w", err)
				}
				if event.ID <= after {
					return errors.New("agent events are not ordered by increasing ID")
				}
				if _, err := fmt.Fprintln(c.OutOrStdout(), line); err != nil {
					return err
				}
				after = event.ID
			}
			if res.More {
				if len(res.Lines) == 0 {
					return errors.New("agent returned an empty nonterminal event page")
				}
				continue
			}
			if !follow {
				return nil
			}
			timer := time.NewTimer(time.Second)
			select {
			case <-c.Context().Done():
				timer.Stop()
				return c.Context().Err()
			case <-timer.C:
			}
		}
	}}
	cmd.Flags().BoolVar(&follow, "follow", false, "continue waiting for events")
	cmd.Flags().Int64Var(&after, "after", 0, "print events with IDs greater than this value")
	cmd.Flags().BoolVar(&asJSON, "json", false, "validate and print structured JSON Lines")
	return cmd
}

func logsCommand() *cobra.Command {
	return &cobra.Command{Use: "logs", Short: "Print agent logs", Args: cobra.NoArgs, RunE: func(c *cobra.Command, _ []string) error {
		res, err := sendRequest(c.Context(), api.Request{Action: "logs"})
		if err == nil {
			_, err = fmt.Fprint(c.OutOrStdout(), res.Message)
			return err
		}
		_, pid, pathErr := config.Paths()
		if pathErr != nil {
			return pathErr
		}
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		b, readErr := os.ReadFile(filepath.Join(filepath.Dir(pid), "agent.log"))
		if readErr != nil && !os.IsNotExist(readErr) {
			return readErr
		}
		_, err = fmt.Fprint(c.OutOrStdout(), string(b))
		return err
	}}
}

func start(ctx context.Context) error {
	if os.Getenv("GITFORM_API_URL") != "" {
		_, err := sendRequest(ctx, api.Request{Action: "ping"})
		return err
	}
	if _, err := sendRequest(ctx, api.Request{Action: "ping"}); err == nil {
		return nil
	}
	sock, _, err := config.Paths()
	if err != nil {
		return err
	}
	logPath := filepath.Join(filepath.Dir(sock), "agent.log")
	f, err := os.OpenFile(logPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	cmd := exec.Command(exe, "agent", "serve")
	cmd.Stdin = nil
	cmd.Stdout = f
	cmd.Stderr = f
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err = cmd.Start(); err != nil {
		return err
	}
	if err = cmd.Process.Release(); err != nil {
		return err
	}
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	deadline := time.NewTimer(5 * time.Second)
	defer deadline.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-deadline.C:
			return fmt.Errorf("agent failed to start; inspect gitform logs")
		case <-ticker.C:
			if _, err = sendRequest(ctx, api.Request{Action: "ping"}); err == nil {
				return nil
			}
		}
	}
}
