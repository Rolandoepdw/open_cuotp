// Command opencuotp runs the OpenCuOTP API, worker gateway and dashboard.
package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"
	_ "time/tzdata"

	"github.com/Rolandoepdw/open_cuotp/internal/config"
	"github.com/Rolandoepdw/open_cuotp/internal/pool"
	"github.com/Rolandoepdw/open_cuotp/internal/service"
	"github.com/Rolandoepdw/open_cuotp/internal/store"
	"github.com/Rolandoepdw/open_cuotp/web"
)

func main() {
	level := slog.LevelInfo
	switch strings.ToLower(strings.TrimSpace(os.Getenv("LOG_LEVEL"))) {
	case "debug":
		level = slog.LevelDebug
	case "warn", "warning":
		level = slog.LevelWarn
	case "error":
		level = slog.LevelError
	}
	slog.SetDefault(slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: level})))

	if err := run(); err != nil {
		slog.Error("fatal", "err", err)
		os.Exit(1)
	}
}

func run() error {
	cfg := config.Load()
	ctx := context.Background()

	st, err := store.Open(cfg.DatabasePath)
	if err != nil {
		return err
	}
	defer func() { _ = st.Close() }()

	created, err := st.EnsureBootstrapAdmin(ctx, cfg.AdminUsername, cfg.AdminPassword)
	if err != nil {
		if errors.Is(err, context.Canceled) {
			return err
		}
		return err
	}
	if created {
		slog.Info("bootstrap admin created", "username", strings.ToLower(strings.TrimSpace(cfg.AdminUsername)))
	}

	secret, err := st.Secret(ctx, "otp_secret")
	if err != nil {
		return err
	}

	pm := pool.NewManager(st)
	pm.SetRetentionDays(cfg.RetentionDays)
	svc := service.New(st, pm, secret)
	webSrv, err := web.New(cfg, st, svc, pm, secret)
	if err != nil {
		return err
	}

	runCtx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	go pm.Run(runCtx)

	httpSrv := &http.Server{
		Addr:              cfg.ListenAddr(),
		Handler:           webSrv.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      60 * time.Second,
		IdleTimeout:       120 * time.Second,
	}

	errCh := make(chan error, 1)
	go func() {
		slog.Info("OpenCuOTP listening", "addr", cfg.ListenAddr(), "database", cfg.DatabasePath, "public_url", cfg.PublicURL)
		if err := httpSrv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
		close(errCh)
	}()

	select {
	case <-runCtx.Done():
		slog.Info("shutdown signal received")
	case err := <-errCh:
		if err != nil {
			return err
		}
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := httpSrv.Shutdown(shutdownCtx); err != nil {
		slog.Warn("http shutdown error", "err", err)
	}
	stop()
	return nil
}
