// Command ainspect inspects running AI coding agents (Claude Code, Codex).
package main

import (
	"context"
	"os"
	"os/signal"
	"syscall"

	"github.com/inferal-oss/ainspect/internal/cli"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer stop()
	if err := cli.Root().ExecuteContext(ctx); err != nil {
		os.Exit(1)
	}
}
