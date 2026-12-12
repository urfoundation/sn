package main

import (
	"os"

	"github.com/urfoundation/sn/v2026/runtimeupgrade"
)

var Version string

func main() {
	if Version != "" {
		runtimeupgrade.Version = Version
	}
	runtimeupgrade.Run(os.Args[1:])
}
