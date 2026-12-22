package main

import (
	"os"

	"github.com/orbelle/shipelle/internal/cli"
)

func main() {
	os.Exit(cli.Run(os.Args[1:], os.Stdout, os.Stderr))
}
