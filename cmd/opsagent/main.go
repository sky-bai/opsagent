// Command opsagent runs read-only incident triage.
package main

import (
	"os"

	"github.com/sky-bai/opsagent/internal/command"
)

func main() {
	os.Exit(command.Main())
}
