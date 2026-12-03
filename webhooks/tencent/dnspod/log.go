// SPDX-License-Identifier: MIT

package dnspod

import (
	"fmt"
	"log/slog"
	"os"
)

func newLogger() (*slog.Logger, *slog.LevelVar) {
	level := &slog.LevelVar{}
	level.Set(slog.LevelInfo)
	return slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: level})), level
}

// SetLogLevel sets the log level: debug, info, warn or error (LOG_LEVEL).
func (s *Solver) SetLogLevel(level string) error {
	if err := s.logLevel.UnmarshalText([]byte(level)); err != nil {
		return fmt.Errorf("log level %q (valid: debug, info, warn, error): %w", level, err)
	}
	return nil
}
