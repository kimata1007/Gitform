package cli

import (
	"fmt"
	"time"

	"github.com/spf13/cobra"
)

func controllerTokenCommand(issue func() (string, time.Time, error)) *cobra.Command {
	tokens := &cobra.Command{Use: "token", Short: "Manage controller API keys", Args: cobra.NoArgs}
	create := &cobra.Command{
		Use:   "create",
		Short: "Issue an API key and register it in the controller auth file",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			output, expires, err := issue()
			if err != nil {
				return err
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "API key written to %s (expires %s)\n", output, expires.Format(time.RFC3339))
			return err
		},
	}
	tokens.AddCommand(create)
	return tokens
}
