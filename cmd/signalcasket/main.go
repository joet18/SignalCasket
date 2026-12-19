package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	"github.com/joet18/signalcasket/internal/app"
)

func main() {
	defaults, err := defaultsFromEnv(os.LookupEnv)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	filePath := flag.String("file", defaults.filePath, "path to the log file to follow (required)")
	databasePath := flag.String("db-path", defaults.databasePath, "path to the persistent SQLite event database")
	httpAddress := flag.String("http-addr", defaults.httpAddress, "HTTP listen address")
	grpcAddress := flag.String("grpc-addr", defaults.grpcAddress, "gRPC ingestion listen address")
	pollInterval := flag.Duration("poll-interval", defaults.pollInterval, "interval for checking the log file for appended lines")
	maxRecords := flag.Int("max-records", defaults.maxRecords, "maximum number of newest log records retained in SQLite")
	maxStoreBytes := flag.Int64("max-store-bytes", defaults.maxStoreBytes, "maximum bytes of event content and metadata retained in SQLite")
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

type cliDefaults struct {
	filePath      string
	databasePath  string
	httpAddress   string
	grpcAddress   string
	pollInterval  time.Duration
	maxRecords    int
	maxStoreBytes int64
}

func defaultsFromEnv(lookup func(string) (string, bool)) (cliDefaults, error) {
	d := cliDefaults{databasePath: "signalcasket.db", httpAddress: "127.0.0.1:8080", grpcAddress: "127.0.0.1:50051", pollInterval: time.Second, maxRecords: 100_000, maxStoreBytes: 64 << 20}
	if value, ok := lookup("SIGNALCASKET_FILE"); ok && value != "" {
		d.filePath = value
	}
	if value, ok := lookup("SIGNALCASKET_DB_PATH"); ok && value != "" {
		d.databasePath = value
	}
	if value, ok := lookup("SIGNALCASKET_HTTP_ADDR"); ok && value != "" {
		d.httpAddress = value
	}
	if value, ok := lookup("SIGNALCASKET_GRPC_ADDR"); ok && value != "" {
		d.grpcAddress = value
	}
	if value, ok := lookup("SIGNALCASKET_POLL_INTERVAL"); ok {
		parsed, err := time.ParseDuration(value)
		if err != nil || parsed <= 0 {
			return d, fmt.Errorf("SIGNALCASKET_POLL_INTERVAL must be a positive duration")
		}
		d.pollInterval = parsed
	}
	if value, ok := lookup("SIGNALCASKET_MAX_RECORDS"); ok {
		parsed, err := strconv.Atoi(value)
		if err != nil || parsed <= 0 {
			return d, fmt.Errorf("SIGNALCASKET_MAX_RECORDS must be a positive integer")
		}
		d.maxRecords = parsed
	}
	if value, ok := lookup("SIGNALCASKET_MAX_STORE_BYTES"); ok {
		parsed, err := strconv.ParseInt(value, 10, 64)
		if err != nil || parsed <= 0 {
			return d, fmt.Errorf("SIGNALCASKET_MAX_STORE_BYTES must be a positive integer")
		}
		d.maxStoreBytes = parsed
	}
	return d, nil
}
