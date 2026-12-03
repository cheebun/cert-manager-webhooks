// SPDX-License-Identifier: MIT

package spaceship

import (
	"log/slog"
	"os"
)

// newLogger returns a JSON logger on stdout at info level and the level it reads.
func newLogger() (*slog.Logger, *slog.LevelVar) {
	lv := &slog.LevelVar{}
	return slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: lv})), lv
}
