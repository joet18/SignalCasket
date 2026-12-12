// Package tailer reads complete lines from a file and follows later appends.
package tailer

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"time"
)

// Follow opens path, emits its existing complete lines, then polls for appended
// lines until ctx is canceled. A final line without a newline is held until a
// newline is written, so subsequent appends are not split into separate lines.
func Follow(ctx context.Context, path string, interval time.Duration, output chan<- string) error {
	if interval <= 0 {
		return errors.New("poll interval must be positive")
	}

	file, err := os.Open(path)
	if err != nil {
		return fmt.Errorf("open log file %q: %w", path, err)
	}
	defer file.Close()

	reader := bufio.NewReader(file)
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	var partial string

	for {
		line, readErr := reader.ReadString('\n')
		partial += line
		if readErr == nil {
			select {
			case output <- partial:
				partial = ""
			case <-ctx.Done():
				return nil
			}
			continue
		}
		if !errors.Is(readErr, io.EOF) {
			return fmt.Errorf("read log file %q: %w", path, readErr)
		}

		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		}
	}
}
