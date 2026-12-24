package main

import (
	"fmt"
	"os"

	"dclash-tui/internal/cli"
	"dclash-tui/internal/tui"
)

func main() {
	root := cli.NewRootCmd(tui.Run)
	if err := root.Execute(); err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}
}
