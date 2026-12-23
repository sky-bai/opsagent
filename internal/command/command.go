// Package command connects the operating system to the OpsAgent application.
package command

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"

	"github.com/sky-bai/opsagent/internal/app"
)

// Main owns signal cleanup. Only the executable calls os.Exit, after Main returns.
func Main() int {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return execute(ctx, os.Args[1:], os.Stdout, os.Stderr)
}

func execute(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	if err := app.Run(ctx, args, stdout); err != nil && !errors.Is(err, flag.ErrHelp) {
		fmt.Fprintln(stderr, "OpsAgent 未完成排查，", err)
		return 1
	}
	return 0
}
