package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/portpowered/portos-cli/internal/exitcode"
	"github.com/portpowered/portos-cli/internal/wire"
)

// version is set at build time via ldflags: -X main.version=<value>
var version = "dev"

func main() {
	// Initialize CLI with wire dependency injection
	var err error
	cli, err := wire.InitializeCLI()
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error: failed to initialize CLI: %v\n", err)
		os.Exit(1)
	}

	// Generate the root command from injected dependencies
	rootCmd := cli.Generate()
	rootCmd.Version = version

	// The first Ctrl+C or SIGTERM cancels the command, which ends the sessions it opened on a device before
	// it returns. A later one kills the process, for a command that does not stop. A repeat within the
	// first second is the same request: the terminal or supervisor and the npm launcher each deliver it.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	context.AfterFunc(ctx, func() { time.AfterFunc(time.Second, stop) })

	classify := exitcode.TrackUsageErrors(rootCmd)
	ran, err := rootCmd.ExecuteContextC(ctx)
	err = exitcode.Interrupted(ctx, classify(err))
	if err != nil {
		// Route all errors through the centralized handler (SilenceErrors suppresses Cobra's own print)
		cli.HandleError(err)
	}
	cli.Notifier.Notify(ctx, ran)
	if err != nil {
		os.Exit(exitcode.Code(err))
	}
}
