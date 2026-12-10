package main

import (
	"fmt"
	"github.com/kimata1007/gitform/internal/cli"
	"os"
)

func main() {
	if err := cli.Run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "gitform:", err)
		os.Exit(1)
	}
}
