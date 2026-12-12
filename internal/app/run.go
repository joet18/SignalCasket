// Package app wires the tailer, shared store, and HTTP API together.
package app

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"time"

	signalcasketv1 "github.com/joet18/signalcasket/gen/go/signalcasket/v1"
	"github.com/joet18/signalcasket/internal/grpcapi"
	"github.com/joet18/signalcasket/internal/httpapi"
	"github.com/joet18/signalcasket/internal/store"
	"github.com/joet18/signalcasket/internal/tailer"
	"google.golang.org/grpc"
)

// Config contains the runtime settings for SignalCasket.
type Config struct {
	FilePath     string
	HTTPAddress  string
	GRPCAddress  string
	PollInterval time.Duration
}

// Run starts the HTTP API, gRPC ingestion service, and file tailer, then shuts
// them down when ctx is canceled or a component exits unexpectedly.
func Run(ctx context.Context, config Config) error {
	if config.FilePath == "" {
		return errors.New("a log file path is required")
	}
	if config.HTTPAddress == "" {
		return errors.New("an HTTP listen address is required")
	}
	if config.GRPCAddress == "" {
		return errors.New("a gRPC listen address is required")
	}
	if config.PollInterval <= 0 {
		return errors.New("poll interval must be positive")
	}

	logs := &store.Store{}
	httpServer := &http.Server{
		Addr:              config.HTTPAddress,
		Handler:           httpapi.NewHandler(logs),
		ReadHeaderTimeout: 5 * time.Second,
	}
	httpListener, err := net.Listen("tcp", config.HTTPAddress)
	if err != nil {
		return fmt.Errorf("listen for HTTP on %s: %w", config.HTTPAddress, err)
	}
	grpcListener, err := net.Listen("tcp", config.GRPCAddress)
	if err != nil {
		_ = httpListener.Close()
		return fmt.Errorf("listen for gRPC on %s: %w", config.GRPCAddress, err)
	}
	defer httpListener.Close()
	defer grpcListener.Close()
	grpcServer := grpc.NewServer(
		grpc.MaxRecvMsgSize(1<<20),
		grpc.MaxConcurrentStreams(32),
	)
	signalcasketv1.RegisterTrailingServiceServer(grpcServer, grpcapi.NewIngestServer(logs))

	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	serverErr := make(chan error, 2)
	go func() {
		log.Printf("HTTP API listening on %s", httpListener.Addr())
		serverErr <- fmt.Errorf("HTTP server: %w", httpServer.Serve(httpListener))
	}()
	go func() {
		log.Printf("gRPC ingestion listening on %s", grpcListener.Addr())
		serverErr <- fmt.Errorf("gRPC server: %w", grpcServer.Serve(grpcListener))
	}()

	lines := make(chan string, 128)
	tailerErr := make(chan error, 1)
	tailerDone := make(chan struct{})
	go func() {
		defer close(tailerDone)
		tailerErr <- tailer.Follow(runCtx, config.FilePath, config.PollInterval, lines)
	}()

	var runErr error
	workerStopped := false
	for {
		select {
		case <-ctx.Done():
			goto shutdown
		case err := <-serverErr:
			runErr = err
			goto shutdown
		case err := <-tailerErr:
			workerStopped = true
			if err != nil {
				runErr = err
			} else if ctx.Err() == nil {
				runErr = errors.New("file tailer stopped unexpectedly")
			}
			goto shutdown
		case line := <-lines:
			logs.Append(line)
			log.Printf("tailed log line (%d bytes)", len(line))
		}
	}

shutdown:
	cancel()
	shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer shutdownCancel()
	if err := httpServer.Shutdown(shutdownCtx); err != nil {
		_ = httpServer.Close()
		if runErr == nil {
			runErr = fmt.Errorf("shut down HTTP server: %w", err)
		}
	}
	grpcStopped := make(chan struct{})
	go func() {
		grpcServer.GracefulStop()
		close(grpcStopped)
	}()
	select {
	case <-grpcStopped:
	case <-time.After(5 * time.Second):
		grpcServer.Stop()
		<-grpcStopped
	}
	if !workerStopped {
		<-tailerDone
	}
	log.Printf("SignalCasket stopped")
	return runErr
}
