// SPDX-License-Identifier: MIT

package alidns

import (
	"log/slog"
	"os"
)

// newLogger returns a JSON logger on stdout at info level and the level it reads, so
// SetLogLevel (LOG_LEVEL) can change it.
func newLogger() (*slog.Logger, *slog.LevelVar) {
	level := &slog.LevelVar{}
	level.Set(slog.LevelInfo)
	return slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: level})), level
}
