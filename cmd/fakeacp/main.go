// Command fakeacp is a scripted ACP agent for Compose tests and the VM
// smoke; see internal/fakeacp.
package main

import (
	"os"

	"github.com/paulourio/bqui/internal/fakeacp"
)

func main() {
	os.Exit(fakeacp.Run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}
