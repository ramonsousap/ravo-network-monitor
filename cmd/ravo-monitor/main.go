// Comando ravo-monitor é o serviço de monitoramento de rede da RAVO.
package main

import (
	"context"
	"errors"
	"flag"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"ravo-monitor/internal/api"
	"ravo-monitor/internal/auth"
	"ravo-monitor/internal/config"
	"ravo-monitor/internal/database"
	"ravo-monitor/internal/icmp"
	"ravo-monitor/internal/monitor"
	"ravo-monitor/internal/service"
	"ravo-monitor/internal/settings"
	"ravo-monitor/internal/waninfo"
)

func main() {
	configPath := flag.String("config", "", "caminho do arquivo de configuração JSON (opcional)")
	adminUser := flag.String("admin-user", "admin", "usuário administrativo criado no primeiro acesso")
	adminPassword := flag.String("admin-password", "", "senha do primeiro acesso (vazio gera uma senha aleatória)")
	flag.Parse()

	logger := slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo}))

	if err := run(logger, *configPath, *adminUser, *adminPassword); err != nil {
		logger.Error("encerrando por falha", "err", err)
		os.Exit(1)
	}
}

func run(logger *slog.Logger, configPath, adminUser, adminPassword string) error {
	cfg, err := config.Load(configPath)
	if err != nil {
		return err
	}

	db, err := database.Open(cfg.DatabasePath)
	if err != nil {
		return err
	}
	defer db.Close()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	store, err := settings.New(ctx, cfg, db, logger)
	if err != nil {
		return err
	}

	authSvc := auth.New(db, logger)
	generated, err := authSvc.EnsureAdmin(ctx, adminUser, adminPassword)
	if err != nil {
		return err
	}
	if generated != "" {
		logger.Warn("usuário administrativo criado; guarde a senha e altere-a no primeiro acesso",
			"usuario", adminUser, "senha", generated)
	}

	prober, err := icmp.NewProber()
	if err != nil {
		return err
	}
	defer prober.Close()

	collector := monitor.New(store.Config(), prober, db, logger)
	// A coleta acompanha as alterações feitas na área administrativa.
	store.Subscribe(collector.ApplyConfig)
	collector.Start()
	defer collector.Stop()

	checker := service.NewChecker(prober)
	services := monitor.NewServiceMonitor(store.Config(), checker, db, logger)
	// Os serviços monitorados também acompanham as alterações da administração.
	store.Subscribe(services.ApplyConfig)
	services.Start()
	defer services.Stop()

	origin := waninfo.NewMonitor(waninfo.NewHTTPProvider(), waninfo.DefaultInterval, logger)
	origin.Start()
	defer origin.Stop()

	server := &http.Server{
		Addr:              cfg.ListenAddr,
		Handler:           api.New(store, collector, services, origin, db, authSvc, logger).Handler(),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       60 * time.Second,
	}

	serverErr := make(chan error, 1)
	go func() {
		logger.Info("servidor HTTP escutando", "endereco", cfg.ListenAddr)
		if err := server.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			serverErr <- err
		}
	}()

	select {
	case <-ctx.Done():
		logger.Info("sinal recebido, encerrando")
	case err := <-serverErr:
		logger.Error("servidor HTTP falhou", "err", err)
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := server.Shutdown(shutdownCtx); err != nil {
		logger.Warn("encerramento do servidor HTTP não concluído", "err", err)
	}
	return nil
}
