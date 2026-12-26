package main

import (
	"fmt"
	"os"

	"github.com/kimata1007/gitform/internal/adapter/controllerauth"
	"github.com/kimata1007/gitform/internal/cli"
	"github.com/kimata1007/gitform/internal/config"
)

func main() {
	if err := cli.Run(os.Args[1:], serve, serveController, issueAgentToken); err != nil {
		fmt.Fprintln(os.Stderr, "gitform:", err)
		os.Exit(1)
	}
}

func issueAgentToken() (cli.AgentTokenFiles, error) {
	policy, err := config.ControllerAuthFile()
	if err != nil {
		return cli.AgentTokenFiles{}, err
	}
	token, err := config.ControllerTokenFile()
	if err != nil {
		return cli.AgentTokenFiles{}, err
	}
	expires, err := controllerauth.PolicyFile(policy).Issue(token)
	if err != nil {
		return cli.AgentTokenFiles{}, err
	}
	return cli.AgentTokenFiles{Token: token, Policy: policy, Expiry: expires}, nil
}
