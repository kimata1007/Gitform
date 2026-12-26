package cli

import (
	"fmt"
	"os"
	"time"

	"github.com/spf13/cobra"
)

type ControllerTokenOptions struct {
	AuthFile     string
	Output       string
	Repositories []string
	TTL          time.Duration
}

func controllerTokenCommand(issue func(ControllerTokenOptions) (time.Time, error)) *cobra.Command {
	tokens := &cobra.Command{Use: "token", Short: "Manage controller API keys", Args: cobra.NoArgs}
	var options ControllerTokenOptions
	create := &cobra.Command{
		Use:   "create",
		Short: "Issue an API key and register it in the controller auth file",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			expires, err := issue(options)
			if err != nil {
				return err
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "API key written to %s (expires %s)\n", options.Output, expires.Format(time.RFC3339))
			return err
		},
	}
	flags := create.Flags()
	flags.StringVar(&options.AuthFile, "auth-file", os.Getenv("GITFORM_CONTROLLER_AUTH_FILE"), "Controller auth JSON file")
	flags.StringVar(&options.Output, "output", "", "New file for the secret API key")
	flags.StringArrayVar(&options.Repositories, "repository", nil, "Allowed GitHub owner/repo (repeat for multiple repositories)")
	flags.DurationVar(&options.TTL, "ttl", 30*24*time.Hour, "API key lifetime")
	tokens.AddCommand(create)
	return tokens
}
