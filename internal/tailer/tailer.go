// Package tailer reads complete lines from a file and follows later appends.
package tailer

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"time"
)

const (
	readBufferSize = 32 * 1024
	maxLineBytes   = 1 << 20
)

// Follow emits complete lines from path and polls for appended data until ctx
// is canceled. A missing file is retried. If the file is replaced or truncated,
// any pending unterminated bytes are emitted as a final line before following
// the new contents.
func Follow(ctx context.Context, path string, interval time.Duration, output chan<- string) error {
	if interval <= 0 {
		return errors.New("poll interval must be positive")
	}

	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	var file *os.File
	var fileInfo os.FileInfo
	var partial []byte
	droppingOversizedLine := false
	missingReported := false
	defer func() {
		if file != nil {
			_ = file.Close()
		}
	}()

	for {
		if err := ctx.Err(); err != nil {
			return nil
		}

		pathInfo, statErr := os.Stat(path)
		if statErr != nil {
			if errors.Is(statErr, os.ErrNotExist) {
				if !missingReported {
					slog.Warn("log file is missing; waiting for it to appear", "path", path)
					missingReported = true
				}
			} else {
				slog.Error("cannot inspect log file; retrying", "path", path, "error", statErr)
			}
		} else {
			missingReported = false
			if file == nil {
				opened, openErr := os.Open(path)
				if openErr != nil {
					slog.Error("cannot open log file; retrying", "path", path, "error", openErr)
				} else {
					file = opened
					fileInfo, _ = opened.Stat()
					slog.Info("following log file", "path", path)
				}
			} else {
				offset, _ := file.Seek(0, io.SeekCurrent)
				replaced := fileInfo != nil && !os.SameFile(fileInfo, pathInfo)
				truncated := pathInfo.Size() < offset || (pathInfo.Size() == offset && fileInfo != nil && !pathInfo.ModTime().Equal(fileInfo.ModTime()))
				if replaced || truncated {
					if len(partial) > 0 {
						if !emit(ctx, output, string(partial)) {
							return nil
						}
						partial = nil
					}
					droppingOversizedLine = false
					if replaced {
						_ = file.Close()
						file, fileInfo = nil, nil
						slog.Info("log file was replaced; following new file", "path", path)
					} else {
						if _, err := file.Seek(0, io.SeekStart); err != nil {
							slog.Error("cannot rewind truncated log file; reopening", "path", path, "error", err)
							_ = file.Close()
							file, fileInfo = nil, nil
						} else {
							fileInfo = pathInfo
							slog.Info("log file was truncated; restarting from beginning", "path", path)
						}
					}
				}
			}

		}
		if file != nil {
			if err := readAvailable(ctx, file, &partial, &droppingOversizedLine, output); err != nil {
				if errors.Is(err, context.Canceled) {
					return nil
				}
				slog.Error("cannot read log file; retrying", "path", path, "error", err)
			}
			if info, err := file.Stat(); err == nil {
				fileInfo = info
			}
		}

		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		}
	}
}

func readAvailable(ctx context.Context, file *os.File, partial *[]byte, droppingOversizedLine *bool, output chan<- string) error {
	buffer := make([]byte, readBufferSize)
	for {
		n, err := file.Read(buffer)
		if n > 0 {
			data := buffer[:n]
			if *droppingOversizedLine {
				newline := bytes.IndexByte(data, '\n')
				if newline < 0 {
					if errors.Is(err, io.EOF) {
						return nil
					}
					continue
				}
				data = data[newline+1:]
				*droppingOversizedLine = false
			}
			data = append(*partial, data...)
			for {
				newline := bytes.IndexByte(data, '\n')
				if newline < 0 {
					if len(data) > maxLineBytes {
						*partial = nil
						*droppingOversizedLine = true
						slog.Error("dropping oversized log line", "max_bytes", maxLineBytes)
					} else {
						*partial = append((*partial)[:0], data...)
					}
					break
				}
				if newline+1 > maxLineBytes {
					slog.Error("dropping oversized log line", "max_bytes", maxLineBytes)
				} else if !emit(ctx, output, string(data[:newline+1])) {
					return context.Canceled
				}
				data = data[newline+1:]
			}
		}
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
	}
}

func emit(ctx context.Context, output chan<- string, line string) bool {
	select {
	case output <- line:
		return true
	case <-ctx.Done():
		return false
	}
}
