// Command uiserver starts the M8 single-page UI on port 8080.
//
// Reads decisions.jsonl (default out/decisions.jsonl) and serves a
// read-only table at / plus JSON APIs at /api/decisions and /api/summary.
//
// Usage:
//
//	go run ./cmd/uiserver --port 8080 --jsonl out/decisions.jsonl
//
//go:build tools

package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"multi-source-dispenser-explain/internal/ui"
)

func main() {
	port := flag.Int("port", 8080, "listen port")
	jsonl := flag.String("jsonl", "out/decisions.jsonl", "path to decisions.jsonl")
	bind := flag.String("bind", "0.0.0.0", "bind address")
	flag.Parse()

	srv, err := ui.NewServer(
		ui.WithPort(*port),
		ui.WithJSONLPath(*jsonl),
		ui.WithBind(*bind),
	)
	if err != nil {
		fmt.Fprintln(os.Stderr, "new server:", err)
		os.Exit(2)
	}

	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	fmt.Printf("[uiserver] listening on http://%s/  (jsonl=%s)\n", srv.Addr(), *jsonl)
	fmt.Printf("[uiserver] press Ctrl+C to stop\n")
	if err := srv.ListenAndServe(ctx); err != nil && err != context.Canceled {
		fmt.Fprintln(os.Stderr, "listen:", err)
		os.Exit(1)
	}
}