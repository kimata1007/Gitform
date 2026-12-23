package main

import (
	"fmt"
	"os"

	"github.com/kimata1007/gitform/internal/cli"
)

func main() {
	if err := cli.Run(os.Args[1:], serve, serveController); err != nil {
		fmt.Fprintln(os.Stderr, "gitform:", err)
		os.Exit(1)
	}
}
