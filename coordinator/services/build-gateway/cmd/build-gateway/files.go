package main

import (
	"context"
	"log/slog"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/builds"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/install"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/s3artifact"
)

// buildStorage connects to the object store. Without one the service still runs,
// and refuses the builds that need it. So it does with an address and no bucket or the
// other way round: older installations set the address when nothing read it yet. Settings
// that cannot be right stop it.
func buildStorage(ctx context.Context, logger *slog.Logger) s3artifact.Storage {
	cfg := s3artifact.Config{
		Endpoint:        os.Getenv("BUILD_GATEWAY_S3_ENDPOINT"),
		Region:          os.Getenv("BUILD_GATEWAY_S3_REGION"),
		Bucket:          os.Getenv("BUILD_GATEWAY_S3_BUCKET"),
		AccessKeyID:     os.Getenv("BUILD_GATEWAY_S3_ACCESS_KEY_ID"),
		SecretAccessKey: os.Getenv("BUILD_GATEWAY_S3_SECRET_ACCESS_KEY"),
		CAFile:          os.Getenv("BUILD_GATEWAY_S3_CA_FILE"),
		PathStyle:       true,
	}
	if cfg.Endpoint == "" || cfg.Bucket == "" {
		logger.Warn("no object store set",
			slog.Bool("endpoint", cfg.Endpoint != ""), slog.Bool("bucket", cfg.Bucket != ""),
			slog.String("impact", "builds with an uploaded source or with results to return are refused; set BUILD_GATEWAY_S3_* or OBJECT_STORAGE_BINDING_DIR"))
		return nil
	}
	if v := os.Getenv("BUILD_GATEWAY_S3_PATH_STYLE"); v != "" {
		style, err := strconv.ParseBool(v)
		if err != nil {
			logger.Error("refusing to start: BUILD_GATEWAY_S3_PATH_STYLE must be true or false")
			os.Exit(1)
		}
		cfg.PathStyle = style
	}
	st, err := s3artifact.NewS3(cfg)
	if err != nil {
		logger.Error("refusing to start: the object store cannot be used", slog.String("error", err.Error()))
		os.Exit(1)
	}
	// It may start after us, so that it is away now is no reason to stop.
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if err := st.Check(ctx); err != nil {
		logger.Error("the object store does not answer as it should", slog.String("bucket", cfg.Bucket), slog.String("error", err.Error()))
	} else {
		logger.Info("object store ready", slog.String("bucket", cfg.Bucket))
	}
	return st
}

// buildSealer makes what encrypts customers' secrets, nil without a key.
func buildSealer(logger *slog.Logger) *builds.Sealer {
	key := os.Getenv("BUILD_GATEWAY_SECRETS_KEY")
	if key == "" {
		logger.Warn("no BUILD_GATEWAY_SECRETS_KEY set", slog.String("impact", "builds with secrets are refused"))
		return nil
	}
	sealer, err := builds.NewSealer(key)
	if err != nil {
		logger.Error("refusing to start: BUILD_GATEWAY_SECRETS_KEY cannot be used", slog.String("error", err.Error()))
		os.Exit(1)
	}
	return sealer
}

// numberEnv reads a whole number above 0. 0 stands for "not set": the service then
// takes its default.
func numberEnv(logger *slog.Logger, name string) int64 {
	v := strings.TrimSpace(os.Getenv(name))
	if v == "" {
		return 0
	}
	n, err := strconv.ParseInt(v, 10, 32)
	if err != nil || n <= 0 {
		logger.Error("refusing to start: a setting must be a whole number above 0", slog.String("setting", name))
		os.Exit(1)
	}
	return n
}

// buildLimits reads the limits. What is not set is 0 here, and the service takes its
// default.
func buildLimits(logger *slog.Logger) builds.Limits {
	l := builds.Limits{
		Source:        numberEnv(logger, "BUILD_GATEWAY_MAX_SOURCE_MB") << 20,
		Result:        numberEnv(logger, "BUILD_GATEWAY_MAX_RESULT_MB") << 20,
		BuildBytes:    numberEnv(logger, "BUILD_GATEWAY_MAX_BUILD_MB") << 20,
		BuildFiles:    int(numberEnv(logger, "BUILD_GATEWAY_MAX_BUILD_FILES")),
		CustomerBytes: numberEnv(logger, "BUILD_GATEWAY_MAX_CUSTOMER_MB") << 20,
		StoredBytes:   numberEnv(logger, "BUILD_GATEWAY_MAX_STORED_MB") << 20,
		CustomerApps:  numberEnv(logger, "BUILD_GATEWAY_MAX_CUSTOMER_APPS_MB") << 20,
		StoredApps:    numberEnv(logger, "BUILD_GATEWAY_MAX_STORED_APPS_MB") << 20,
		OpenBuilds:    int(numberEnv(logger, "BUILD_GATEWAY_MAX_OPEN_BUILDS")),
		LogReaders:    int(numberEnv(logger, "BUILD_GATEWAY_MAX_LOG_READERS")),
		List:          int(numberEnv(logger, "BUILD_GATEWAY_MAX_LIST")),
	}
	if err := l.Check(); err != nil {
		logger.Error("refusing to start: the limits do not fit each other", slog.String("error", err.Error()))
		os.Exit(1)
	}
	return l
}

// startPurge deletes results and logs after their retention time, and what the transfers of
// stopped pods have left: until then nobody else gets that room.
func startPurge(ctx context.Context, svc *builds.Service, installs *install.Service, logger *slog.Logger) {
	go repeat(ctx, logger, time.Hour, "old results and logs", svc.Purge)
	go repeat(ctx, logger, time.Minute, "the rest of broken transfers", svc.Sweep)
	if installs != nil {
		go repeat(ctx, logger, time.Minute, "files for iPhones that nobody needs", installs.Sweep)
	}
}

// repeat purges at once and then again and again, until ctx ends.
func repeat(ctx context.Context, logger *slog.Logger, every time.Duration, what string, purge func(context.Context) error) {
	ticker := time.NewTicker(every)
	defer ticker.Stop()
	for {
		if err := purge(ctx); err != nil && ctx.Err() == nil {
			logger.Warn(what+" not deleted, will be tried again", slog.String("error", err.Error()))
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
