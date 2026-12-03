// SPDX-License-Identifier: MIT

package volcengine

import (
	"io"
	"log/slog"
)

// newLogger returns a JSON logger writing to w, and the LevelVar that controls it.
func newLogger(w io.Writer) (*slog.Logger, *slog.LevelVar) {
	level := &slog.LevelVar{}
	level.Set(slog.LevelInfo)
	return slog.New(slog.NewJSONHandler(w, &slog.HandlerOptions{Level: level})), level
}
