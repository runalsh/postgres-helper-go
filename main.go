package main

import (
	"os"

	"github.com/runalsh/postgres-helper-go/cmd"
)

func main() {
	if err := cmd.NewRootCmd().Execute(); err != nil {
		os.Exit(cmd.ExitCode(err))
	}
}
