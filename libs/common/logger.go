package common

import (
	"os"
	"sync"

	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
)

var (
	logger     *zap.Logger
	loggerOnce sync.Once
)

// Logger returns the singleton structured logger.
func Logger() *zap.Logger {
	loggerOnce.Do(func() {
		level := zapcore.InfoLevel
		if lvl := os.Getenv("LOG_LEVEL"); lvl != "" {
			_ = level.UnmarshalText([]byte(lvl))
		}

		config := zap.Config{
			Level:       zap.NewAtomicLevelAt(level),
			Development: os.Getenv("ENV") != "production",
			Encoding:    "json",
			EncoderConfig: zapcore.EncoderConfig{
				TimeKey:        "ts",
				LevelKey:       "level",
				NameKey:        "logger",
				CallerKey:      "caller",
				MessageKey:     "msg",
				StacktraceKey:  "stacktrace",
				LineEnding:     zapcore.DefaultLineEnding,
				EncodeLevel:    zapcore.LowercaseLevelEncoder,
				EncodeTime:     zapcore.ISO8601TimeEncoder,
				EncodeDuration: zapcore.MillisDurationEncoder,
				EncodeCaller:   zapcore.ShortCallerEncoder,
			},
			OutputPaths:      []string{"stdout"},
			ErrorOutputPaths: []string{"stderr"},
		}

		var err error
		logger, err = config.Build()
		if err != nil {
			panic("failed to init logger: " + err.Error())
		}
	})
	return logger
}

// L returns the sugared logger for convenience.
func L() *zap.SugaredLogger {
	return Logger().Sugar()
}
