package locallog

import (
	"os"

	"github.com/rs/zerolog"
)

// New returns a zerolog logger that writes directly to stderr.
func New() zerolog.Logger {
	return zerolog.New(os.Stderr).With().Timestamp().Logger()
}
