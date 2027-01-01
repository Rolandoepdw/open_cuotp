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
	"github.com/Rolandoepdw/open_cuotp/internal/otp"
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

// resolveOTPSecret prefers the external OTP_SECRET environment variable so a
// copy of the SQLite database alone cannot decrypt OTPs or forge hashes (SEC-02).
// When OTP_SECRET is provided, any legacy database-stored secret is removed.
// Plain-http local development without OTP_SECRET falls back to the legacy DB
// secret with a warning; HTTPS deployments fail closed.
func resolveOTPSecret(ctx context.Context, st *store.Store, cfg config.Config) ([]byte, error) {
	if cfg.OTPSecret != "" {
		secret, err := otp.DecodeMasterSecret(cfg.OTPSecret)
		if err != nil {
			return nil, err
		}
		if err := st.DeleteSecret(ctx, "otp_secret"); err != nil {
			return nil, err
		}
		st.CheckpointTruncate(ctx)
		return secret, nil
	}
	if strings.HasPrefix(strings.ToLower(cfg.PublicURL), "https://") {
		return nil, errors.New("OTP_SECRET es obligatorio en despliegues HTTPS (genera 32 bytes en base64 y configúralo como variable de entorno)")
	}
	slog.Warn("OTP_SECRET not set; using legacy database-stored secret (local development only)")
	return st.Secret(ctx, "otp_secret")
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

	secret, err := resolveOTPSecret(ctx, st, cfg)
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
