package main

import (
	"fmt"
	"os"
	"time"

	"github.com/kimata1007/gitform/internal/adapter/controllerauth"
	"github.com/kimata1007/gitform/internal/cli"
	"github.com/kimata1007/gitform/internal/config"
)

func main() {
	if err := cli.Run(os.Args[1:], serve, serveController, issueControllerToken); err != nil {
		fmt.Fprintln(os.Stderr, "gitform:", err)
		os.Exit(1)
	}
}

func issueControllerToken() (string, time.Time, error) {
	path, err := config.ControllerAuthFile()
	if err != nil {
		return "", time.Time{}, err
	}
	return controllerauth.PolicyFile(path).Issue()
}
