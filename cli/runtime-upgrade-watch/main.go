package main

import (
	"os"

	"github.com/urfoundation/sn/runtimeupgrade"
)

var Version string

func main() {
	if Version != "" {
		runtimeupgrade.Version = Version
	}
	runtimeupgrade.Run(os.Args[1:])
}
