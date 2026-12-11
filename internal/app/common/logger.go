package common

import (
	"fmt"
	"log/slog"
	"os"
	"strings"
)

func InitLogger(debug bool, level string) {
	var slogLevel slog.Level
	switch strings.ToLower(level) {
	case "debug":
		slogLevel = slog.LevelDebug
	case "info":
		slogLevel = slog.LevelInfo
	case "warn":
		slogLevel = slog.LevelWarn
	case "error":
		slogLevel = slog.LevelError
	default:
		slogLevel = slog.LevelInfo
	}

	if !debug {
		logger := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{
			Level: slogLevel,
		}))
		slog.SetDefault(logger)
	} else {
		slog.SetLogLoggerLevel(slogLevel)
	}

	slog.Info("Logger initialized with level '" + strings.ToLower(slogLevel.String()) + "'")
}

func ErrCheck(err error, msg string) {
	if err != nil {
		if msg != "" {
			err = fmt.Errorf("%s: %w", msg, err)
		}
		slog.Error(err.Error())
		os.Exit(1)
	}
}
