// Package app wires the tailer, shared store, and HTTP API together.
package app

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"time"

	"github.com/joet18/signalcasket/internal/httpapi"
	"github.com/joet18/signalcasket/internal/store"
	"github.com/joet18/signalcasket/internal/tailer"
)

// Config contains the runtime settings for SignalCasket.
type Config struct {
	FilePath     string
	HTTPAddress  string
	PollInterval time.Duration
}

// Run starts the HTTP API and file tailer, then shuts them down when ctx is
// canceled or either component exits unexpectedly.
func Run(ctx context.Context, config Config) error {
	if config.FilePath == "" {
		return errors.New("a log file path is required")
	}
	if config.HTTPAddress == "" {
		return errors.New("an HTTP listen address is required")
	}
	if config.PollInterval <= 0 {
		return errors.New("poll interval must be positive")
	}

	logs := &store.Store{}
	server := &http.Server{
		Addr:              config.HTTPAddress,
		Handler:           httpapi.NewHandler(logs),
		ReadHeaderTimeout: 5 * time.Second,
	}

	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	serverErr := make(chan error, 1)
	go func() {
		log.Printf("HTTP API listening on %s", config.HTTPAddress)
		serverErr <- server.ListenAndServe()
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
			if !errors.Is(err, http.ErrServerClosed) {
				runErr = fmt.Errorf("HTTP server: %w", err)
			}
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
	if err := server.Shutdown(shutdownCtx); err != nil {
		_ = server.Close()
		if runErr == nil {
			runErr = fmt.Errorf("shut down HTTP server: %w", err)
		}
	}
	if !workerStopped {
		<-tailerDone
	}
	log.Printf("SignalCasket stopped")
	return runErr
}
