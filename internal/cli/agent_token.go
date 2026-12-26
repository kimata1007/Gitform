package cli

import (
	"fmt"
	"time"

	"github.com/spf13/cobra"
)

type AgentTokenFiles struct {
	Token  string
	Policy string
	Expiry time.Time
}

func agentTokenCommand(issue func() (AgentTokenFiles, error)) *cobra.Command {
	tokens := &cobra.Command{Use: "token", Short: "Manage the local agent token", Args: cobra.NoArgs}
	create := &cobra.Command{
		Use:   "create",
		Short: "Create a local agent token and a policy file for the controller",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			files, err := issue()
			if err != nil {
				return err
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "Local agent token: %s (expires %s)\nController policy to deploy: %s\n", files.Token, files.Expiry.Format(time.RFC3339), files.Policy)
			return err
		},
	}
	tokens.AddCommand(create)
	return tokens
}
