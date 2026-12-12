package main

import (
	"context"
	"flag"
	"log"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/joet18/signalcasket/internal/app"
)

func main() {
	filePath := flag.String("file", "", "path to the log file to follow (required)")
	httpAddress := flag.String("http-addr", ":8080", "HTTP listen address")
	grpcAddress := flag.String("grpc-addr", ":50051", "gRPC ingestion listen address")
	pollInterval := flag.Duration("poll-interval", time.Second, "interval for checking the log file for appended lines")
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
	if err := app.Run(ctx, app.Config{
		FilePath:     *filePath,
		HTTPAddress:  *httpAddress,
		GRPCAddress:  *grpcAddress,
		PollInterval: *pollInterval,
	}); err != nil {
		log.Fatal(err)
	}
}
