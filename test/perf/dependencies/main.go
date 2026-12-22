// Command dependencies reports, as Markdown, what each direct dependency adds to the size and the memory of ds-mcp.
package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"time"
)

const deadline = 15 * time.Minute

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	ctx, cancel := context.WithTimeout(ctx, deadline)
	defer cancel()
	if err := run(ctx); err != nil {
		fmt.Fprintln(os.Stderr, "report the dependencies:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context) error {
	shipped, err := listPackages(ctx)
	if err != nil {
		return err
	}
	modules, err := directModules(ctx)
	if err != nil {
		return err
	}
	if err := shipped.collectUses(modules); err != nil {
		return err
	}
	costs, err := measure(ctx, modules)
	if err != nil {
		return err
	}
	return costs.writeMarkdown(os.Stdout)
}
