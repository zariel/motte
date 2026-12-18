package main

import (
	"context"
	"errors"
	"flag"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

var (
	decisions   = promauto.NewCounterVec(prometheus.CounterOpts{Name: "motte_decisions_total", Help: "Rule and item decisions by media type and outcome."}, []string{"kind", "outcome"})
	scans       = promauto.NewCounterVec(prometheus.CounterOpts{Name: "motte_scans_total", Help: "Scans by outcome."}, []string{"outcome"})
	lastSuccess = promauto.NewGauge(prometheus.GaugeOpts{Name: "motte_last_success_timestamp_seconds", Help: "Unix time of last successful scan."})
)

func main() {
	once := flag.Bool("once", false, "run one scan and exit")
	check := flag.Bool("check", false, "validate configuration and rules without contacting services")
	flag.Parse()
	var level slog.LevelVar
	slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stderr, &slog.HandlerOptions{Level: &level})))
	s, err := load()
	if err != nil {
		slog.Error("configuration failed", "error", err)
		os.Exit(1)
	}
	level.Set(s.logLevel)
	if *check {
		return
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if *once {
		err = s.scan(ctx, time.Now)
	} else {
		err = s.serve(ctx)
	}
	if err != nil && !errors.Is(err, context.Canceled) {
		slog.Error("motte failed", "error", err)
		os.Exit(1)
	}
}

func (s *service) serve(ctx context.Context) error {
	listener, err := net.Listen("tcp", s.listen)
	if err != nil {
		return err
	}
	mux := http.NewServeMux()
	mux.Handle("GET /metrics", promhttp.Handler())
	for _, path := range []string{"GET /livez", "GET /readyz"} {
		mux.HandleFunc(path, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	}
	server := &http.Server{Handler: mux, ReadHeaderTimeout: 5 * time.Second, WriteTimeout: 15 * time.Second, IdleTimeout: time.Minute}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		done <- server.Serve(listener)
		cancel()
	}()
	slog.Info("starting", "listen", listener.Addr().String(), "dry_run", s.dryRun, "interval", s.interval, "grace", s.grace)
	// Schedule from completion so scans never overlap, even after a slow run.
	for ctx.Err() == nil {
		if err := s.scan(ctx, time.Now); err != nil {
			if ctx.Err() != nil {
				break
			}
			scans.WithLabelValues("error").Inc()
			slog.Error("scan failed", "error", err)
		} else {
			scans.WithLabelValues("success").Inc()
			lastSuccess.SetToCurrentTime()
		}
		select {
		case <-ctx.Done():
		case <-time.After(s.interval):
		}
	}
	server.Close()
	if err := <-done; !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}
