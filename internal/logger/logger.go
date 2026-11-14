package logger

import (
	"log"
	"strings"
	"sync/atomic"
)

type Level int32

const (
	LevelDebug Level = iota
	LevelInfo
	LevelWarn
	LevelError
)

var currentLevel atomic.Int32

func init() {
	currentLevel.Store(int32(LevelInfo))
}

// SetLevel sets the global logging verbosity level ("debug", "info", "warn", "error").
func SetLevel(levelStr string) {
	switch strings.ToLower(strings.TrimSpace(levelStr)) {
	case "debug":
		currentLevel.Store(int32(LevelDebug))
	case "warn", "warning":
		currentLevel.Store(int32(LevelWarn))
	case "error":
		currentLevel.Store(int32(LevelError))
	case "info":
		fallthrough
	default:
		currentLevel.Store(int32(LevelInfo))
	}
}

// IsDebug returns true if the current log level is DEBUG.
func IsDebug() bool {
	return Level(currentLevel.Load()) <= LevelDebug
}

// Debugf logs a formatted message if the current level is DEBUG.
func Debugf(format string, v ...interface{}) {
	if Level(currentLevel.Load()) <= LevelDebug {
		log.Printf("[DEBUG] "+format, v...)
	}
}

// Infof logs a formatted message if the current level is INFO or lower.
func Infof(format string, v ...interface{}) {
	if Level(currentLevel.Load()) <= LevelInfo {
		log.Printf("[INFO] "+format, v...)
	}
}

// Warnf logs a formatted message if the current level is WARN or lower.
func Warnf(format string, v ...interface{}) {
	if Level(currentLevel.Load()) <= LevelWarn {
		log.Printf("[WARN] "+format, v...)
	}
}

// Errorf logs a formatted message if the current level is ERROR or lower.
func Errorf(format string, v ...interface{}) {
	if Level(currentLevel.Load()) <= LevelError {
		log.Printf("[ERROR] "+format, v...)
	}
}
