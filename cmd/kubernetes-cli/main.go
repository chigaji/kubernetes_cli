package main

import (
	"fmt"
	"os"

	"github.com/chigaji/kubernetes-cli/pkg/cli"
)

func main() {
	if err := cli.Execute(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
