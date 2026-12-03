// SPDX-License-Identifier: MIT

package namesilo

import (
	"io"
	"log/slog"
)

// newLogger returns a JSON logger at info level and the variable that controls its level.
func newLogger(w io.Writer) (*slog.Logger, *slog.LevelVar) {
	level := &slog.LevelVar{}
	return slog.New(slog.NewJSONHandler(w, &slog.HandlerOptions{Level: level})), level
}
