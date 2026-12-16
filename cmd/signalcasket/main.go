package main

import (
	"context"
	"flag"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/joet18/signalcasket/internal/app"
)

func main() {
	filePath := flag.String("file", "", "path to the log file to follow (required)")
	databasePath := flag.String("db-path", "signalcasket.db", "path to the persistent SQLite event database")
	httpAddress := flag.String("http-addr", ":8080", "HTTP listen address")
	grpcAddress := flag.String("grpc-addr", ":50051", "gRPC ingestion listen address")
	pollInterval := flag.Duration("poll-interval", time.Second, "interval for checking the log file for appended lines")
	maxRecords := flag.Int("max-records", 100_000, "maximum number of newest log records retained in SQLite")
	maxStoreBytes := flag.Int64("max-store-bytes", 64<<20, "maximum bytes of event content and metadata retained in SQLite")
	flag.Parse()

	if *filePath == "" && flag.NArg() > 0 {
		*filePath = flag.Arg(0)
	}
	if *filePath == "" {
		flag.Usage()
		os.Exit(2)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stderr, nil)))
	if err := app.Run(ctx, app.Config{
		FilePath:      *filePath,
		DatabasePath:  *databasePath,
		HTTPAddress:   *httpAddress,
		GRPCAddress:   *grpcAddress,
		PollInterval:  *pollInterval,
		MaxRecords:    *maxRecords,
		MaxStoreBytes: *maxStoreBytes,
	}); err != nil {
		slog.Error("SignalCasket exited with an error", "error", err)
		os.Exit(1)
	}
}
