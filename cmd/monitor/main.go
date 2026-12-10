package main

import (
	"context"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	"github.com/Carlos20052030/cloudmonitor/internal/checker"
	"github.com/Carlos20052030/cloudmonitor/internal/config"
	"github.com/Carlos20052030/cloudmonitor/internal/domain"
	"github.com/Carlos20052030/cloudmonitor/internal/metrics"
	"github.com/Carlos20052030/cloudmonitor/internal/notifier"
	"github.com/Carlos20052030/cloudmonitor/internal/scheduler"
	"github.com/Carlos20052030/cloudmonitor/internal/storage"
)

// Store is the contract used by main. The concrete *storage.Store
// satisfies it implicitly — Go does not require "implements".
type Store interface {
	Save(ctx context.Context, r domain.Result) error
	Close() error
}

func main() {
	slog.SetDefault(slog.New(slog.NewTextHandler(os.Stdout, nil)))

	cfg, err := config.Load("config.yaml")
	if err != nil {
		slog.Error("config", "err", err)
		os.Exit(1)
	}

	store, err := storage.New("cloudmonitor.db")
	if err != nil {
		slog.Error("storage", "err", err)
		os.Exit(1)
	}
	defer func() {
		if err := store.Close(); err != nil {
			slog.Error("store close", "err", err)
		}
	}()

	// Notifier is optional. Only created when Telegram is enabled in config.
	var tg notifier.Notifier
	if cfg.Telegram.Enabled {
		chatID, err := strconv.ParseInt(cfg.Telegram.ChatID, 10, 64)
		if err != nil {
			slog.Error("telegram chat_id invalid", "err", err)
			os.Exit(1)
		}
		t, err := notifier.NewTelegram(cfg.Telegram.BotToken, chatID)
		if err != nil {
			slog.Error("telegram", "err", err)
			os.Exit(1)
		}
		tg = t
		slog.Info("telegram enabled", "chat_id", chatID)
	} else {
		slog.Info("telegram disabled")
	}

	targets := make([]domain.Target, 0, len(cfg.Targets))
	for _, t := range cfg.Targets {
		targets = append(targets, domain.Target{Name: t.Name, URL: t.URL})
	}

	c := checker.New(time.Duration(cfg.RequestTimeoutSeconds) * time.Second)

	onResult := func(r domain.Result) {
		slog.Info("check",
			"target", r.TargetName,
			"status", r.Status,
			"status_code", r.StatusCode,
			"latency_ms", r.LatencyMS,
		)
		if err := store.Save(context.Background(), r); err != nil {
			slog.Error("save", "err", err)
		}
		if tg != nil {
			tg.Notify(r)
		}
	}

	interval := time.Duration(cfg.CheckIntervalSeconds) * time.Second
	sched := scheduler.New(c, interval, targets, onResult)

	// Optional: Metrics checker for 5xx error rates
	var metricsChecker *metrics.MetricsChecker
	if cfg.Metrics.Enabled {
		metricsChecker = metrics.NewMetricsChecker(metrics.MetricsConfig{
			URL:                  cfg.Metrics.URL,
			ThresholdCount:       cfg.Metrics.ThresholdCount,
			ThresholdPercent:     cfg.Metrics.ThresholdPercent,
			AlertCooldownSeconds: cfg.Metrics.AlertCooldownSeconds,
			RequestTimeout:       time.Duration(cfg.RequestTimeoutSeconds) * time.Second,
		})
		slog.Info("metrics monitoring enabled", "url", cfg.Metrics.URL, "threshold_count", cfg.Metrics.ThresholdCount)
	}

	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()

	// Dedicated HTTP health server with graceful shutdown
	srv := &http.Server{
		Addr:           "127.0.0.1:8085",
		ReadHeaderTimeout: 5 * time.Second,
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			w.Write([]byte(`{"status":"healthy"}`))
		}),
	}

	go func() {
		slog.Info("starting health endpoint", "addr", "127.0.0.1:8085")
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			slog.Error("health endpoint", "err", err)
		}
	}()

	// Graceful shutdown on signal
	go func() {
		<-ctx.Done()
		shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer shutdownCancel()
		if err := srv.Shutdown(shutdownCtx); err != nil {
			slog.Error("health endpoint shutdown error", "err", err)
		} else {
			slog.Info("health endpoint stopped gracefully")
		}
	}()

	slog.Info("monitor starting", "targets", len(targets), "interval", interval, "metrics_enabled", cfg.Metrics.Enabled)

	// Run metrics checker in a separate goroutine if enabled
	if metricsChecker != nil {
		go func() {
			ticker := time.NewTicker(interval)
			defer ticker.Stop()

			// Run immediately
			checkMetrics(ctx, metricsChecker, store, tg)

			for {
				select {
				case <-ctx.Done():
					return
				case <-ticker.C:
					checkMetrics(ctx, metricsChecker, store, tg)
				}
			}
		}()
	}

	sched.Run(ctx)
	slog.Info("monitor stopped")
}

func checkMetrics(ctx context.Context, mc *metrics.MetricsChecker, store Store, tg notifier.Notifier) {
	r := mc.Check(ctx)
	slog.Info("metrics check",
		"target", r.TargetName,
		"status", r.Status,
		"status_code", r.StatusCode,
		"latency_ms", r.LatencyMS,
	)
	if r.Error != "" {
		slog.Info("metrics alert", "details", r.Error)
	}
	if err := store.Save(context.Background(), r); err != nil {
		slog.Error("metrics save", "err", err)
	}
	if tg != nil {
		tg.Notify(r)
	}
}
