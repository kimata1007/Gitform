package main

import (
	"fmt"
	"os"
	"time"

	"github.com/kimata1007/gitform/internal/adapter/controllerauth"
	"github.com/kimata1007/gitform/internal/cli"
)

func main() {
	if err := cli.Run(os.Args[1:], serve, serveController, issueControllerToken); err != nil {
		fmt.Fprintln(os.Stderr, "gitform:", err)
		os.Exit(1)
	}
}

func issueControllerToken(options cli.ControllerTokenOptions) (time.Time, error) {
	return controllerauth.PolicyFile(options.AuthFile).Issue(options.Output, options.Repositories, options.TTL)
}
