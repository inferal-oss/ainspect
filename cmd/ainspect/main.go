// Command ainspect inspects running AI coding agents (Claude Code, Codex).
package main

import (
	"os"

	"github.com/yrashk/ainspect/internal/cli"
)

func main() {
	if err := cli.Root().Execute(); err != nil {
		os.Exit(1)
	}
}
