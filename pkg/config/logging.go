package config

import (
	"fmt"
	"strconv"
)

// DefaultLoggingMaxEntries is the default bound of the log store.
const DefaultLoggingMaxEntries = 100_000

// LoggingConfig configures Observability Logs (NEBIUS_MOCKER_LOGGING_*).
type LoggingConfig struct {
	// MaxEntries bounds the in-memory log store across all projects; the
	// oldest entries are dropped first (NEBIUS_MOCKER_LOGGING_MAX_ENTRIES).
	MaxEntries int
}

func defaultLogging() LoggingConfig {
	return LoggingConfig{MaxEntries: DefaultLoggingMaxEntries}
}

func loggingParsers(l *LoggingConfig) []struct {
	name  string
	apply func(string) error
} {
	return []struct {
		name  string
		apply func(string) error
	}{
		{"LOGGING_MAX_ENTRIES", func(s string) error {
			n, err := strconv.Atoi(s)
			if err != nil || n < 1 {
				return fmt.Errorf("want a positive integer, got %q", s)
			}
			l.MaxEntries = n
			return nil
		}},
	}
}
