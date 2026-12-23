// This compatibility entry point preserves go run . and go build . from the module root.
package main

import (
	"os"

	"github.com/sky-bai/opsagent/internal/command"
)

func main() {
	os.Exit(command.Main())
}
