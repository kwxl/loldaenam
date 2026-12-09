package main

import (
	"context"
	"log/slog"
	"os"
	"os/signal"
	"sync"
	"syscall"

	"github.com/kwxl/loldaenam/internal/bot"
	"github.com/kwxl/loldaenam/internal/config"
	"github.com/kwxl/loldaenam/internal/store"
	"github.com/kwxl/loldaenam/internal/web"
)

func main() {
	logger := slog.New(slog.NewTextHandler(os.Stdout, nil))

	cfg, err := config.Load()
	if err != nil {
		logger.Error("load config", "error", err)
		os.Exit(1)
	}

	st, err := store.New(cfg.DataPath)
	if err != nil {
		logger.Error("initialize store", "error", err)
		os.Exit(1)
	}
	defer func() {
		if err := st.Close(); err != nil {
			logger.Error("close store", "error", err)
		}
	}()

	webSrv, err := web.NewServer(cfg.WebAddr, cfg.WebBaseURL, logger)
	if err != nil {
		logger.Error("initialize web server", "error", err)
		os.Exit(1)
	}

	b, err := bot.New(cfg, st, webSrv, logger)
	if err != nil {
		logger.Error("initialize bot", "error", err)
		os.Exit(1)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	var (
		wg     sync.WaitGroup
		runErr error
		errMu  sync.Mutex
	)

	recordErr := func(name string, err error) {
		if err == nil {
			return
		}
		errMu.Lock()
		if runErr == nil {
			runErr = err
		}
		errMu.Unlock()
		logger.Error("service failed", "service", name, "error", err)
		cancel()
	}

	wg.Add(2)
	go func() {
		defer wg.Done()
		recordErr("web", webSrv.Run(ctx))
	}()
	go func() {
		defer wg.Done()
		recordErr("bot", b.Run(ctx))
	}()

	wg.Wait()
	if runErr != nil {
		os.Exit(1)
	}
}
