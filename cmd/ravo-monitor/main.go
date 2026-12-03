// Comando ravo-monitor é o serviço de monitoramento de rede da RAVO.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"runtime"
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

// binaryName identifica o binário nas mensagens de versão e diagnóstico.
const binaryName = "ravo-monitor"

// version é preenchida na compilação com -ldflags "-X main.version=<tag>".
// Quando o binário é compilado sem essa marcação, vale "dev".
var version = "dev"

func main() {
	configPath := flag.String("config", "", "caminho do arquivo de configuração JSON (opcional)")
	adminUser := flag.String("admin-user", "admin", "usuário administrativo criado no primeiro acesso")
	adminPassword := flag.String("admin-password", "", "senha do primeiro acesso (vazio gera uma senha aleatória)")
	showVersion := flag.Bool("version", false, "mostra a versão do binário e encerra")
	checkConfig := flag.Bool("check-config", false, "valida a configuração, imprime o resumo e encerra")
	initOnly := flag.Bool("init", false, "cria o banco e o usuário administrativo inicial e encerra")
	credentialsFile := flag.String("credentials-file", "", "arquivo onde gravar as credenciais iniciais em modo -init")

	flag.Parse()

	if *showVersion {
		fmt.Printf("%s %s (%s/%s, %s)\n", binaryName, version, runtime.GOOS, runtime.GOARCH, runtime.Version())
		return
	}

	// O modo -init prepara o banco e cria o usuário administrativo inicial
	// antes de o serviço subir. A senha nasce no próprio binário e é entregue
	// ao instalador por um arquivo com permissão restrita — nunca por
	// argumento de linha de comando nem pelo log do serviço.
	if *initOnly {
		if err := initialize(*configPath, *adminUser, *adminPassword, *credentialsFile); err != nil {
			fmt.Fprintf(os.Stderr, "falha ao inicializar: %v\n", err)
			os.Exit(1)
		}
		return
	}

	// A conferência da configuração roda sem abrir o banco, sem usar o socket
	// ICMP e sem ocupar a porta de escuta: serve para validar o arquivo antes
	// de publicar uma versão e para diagnosticar o serviço no servidor.
	if *checkConfig {
		if err := checkConfiguration(*configPath); err != nil {
			fmt.Fprintf(os.Stderr, "configuração inválida: %v\n", err)
			os.Exit(1)
		}
		return
	}

	logger := slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo}))
	logger.Info("iniciando", "versao", version, "plataforma", runtime.GOOS+"/"+runtime.GOARCH)

	if err := run(logger, *configPath, *adminUser, *adminPassword); err != nil {
		logger.Error("encerrando por falha", "err", err)
		os.Exit(1)
	}
}

// checkConfiguration carrega e valida a configuração sem abrir o banco nem
// disputar o socket ICMP, imprimindo um resumo dos blocos reconhecidos.
//
// O resumo confirma explicitamente os blocos thresholds, quality,
// incident_policy e dashboard: é a prova de que o binário em execução entende
// a configuração completa entregue junto.
func checkConfiguration(path string) error {
	cfg, err := config.Load(path)
	if err != nil {
		return err
	}

	origem := path
	if origem == "" {
		origem = "(apenas valores padrão)"
	}

	externos, gateways := 0, 0
	for _, t := range cfg.Targets {
		if t.Kind == config.KindGateway {
			gateways++
			continue
		}
		externos++
	}

	fmt.Printf("configuração válida: %s\n", origem)
	fmt.Printf("  versão: %s\n", version)
	fmt.Printf("  listen_addr: %s\n", cfg.ListenAddr)
	fmt.Printf("  database_path: %s\n", cfg.DatabasePath)
	fmt.Printf("  destinos: %d (%d externos, %d gateway)\n", len(cfg.Targets), externos, gateways)
	fmt.Printf("  serviços: %d\n", len(cfg.Services))
	fmt.Printf("  thresholds: latência %.4g/%.4g/%.4g ms, jitter %.4g/%.4g/%.4g ms, perda %.4g/%.4g/%.4g %%\n",
		cfg.Thresholds.LatencyMs.Excellent, cfg.Thresholds.LatencyMs.Good, cfg.Thresholds.LatencyMs.Unstable,
		cfg.Thresholds.JitterMs.Excellent, cfg.Thresholds.JitterMs.Good, cfg.Thresholds.JitterMs.Unstable,
		cfg.Thresholds.LossPercent.Excellent, cfg.Thresholds.LossPercent.Good, cfg.Thresholds.LossPercent.Unstable)
	fmt.Printf("  quality: janela %s, mínimo %d amostras, piora %s, recuperação %s\n",
		cfg.Quality.Window.Std(), cfg.Quality.MinSamples,
		cfg.Quality.DegradeAfter.Std(), cfg.Quality.RecoverAfter.Std())
	fmt.Printf("  incident_policy: confirm_failures %d, wan_quorum %d, recover_successes %d\n",
		cfg.IncidentPolicy.ConfirmFailures, cfg.IncidentPolicy.WanQuorum, cfg.IncidentPolicy.RecoverSuccesses)
	fmt.Printf("  dashboard: indicadores %s, gráficos %s\n",
		cfg.Dashboard.RefreshCards.Std(), cfg.Dashboard.RefreshCharts.Std())
	return nil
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
		// Uma falha de bind (porta ocupada, por exemplo) precisa encerrar o
		// processo com erro, para que o serviço systemd entre em falha e o
		// instalador detecte o conflito em vez de declarar sucesso.
		logger.Error("servidor HTTP falhou", "err", err)
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := server.Shutdown(shutdownCtx); err != nil {
			logger.Warn("encerramento do servidor HTTP não concluído", "err", err)
		}
		return fmt.Errorf("servidor HTTP: %w", err)
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := server.Shutdown(shutdownCtx); err != nil {
		logger.Warn("encerramento do servidor HTTP não concluído", "err", err)
	}
	return nil
}

// initialize prepara o banco de dados e cria o usuário administrativo inicial.
//
// É usado pelo instalador, antes de o serviço subir, para que a senha gerada
// seja conhecida de forma segura: ela é gravada no arquivo indicado por
// credentialsFile (com permissão restrita) e nunca aparece em argumentos de
// processo ou no log. Quando já existe usuário administrativo, nada é criado
// nem redefinido — é o caminho de uma atualização sobre uma instalação
// existente.
func initialize(configPath, adminUser, adminPassword, credentialsFile string) error {
	cfg, err := config.Load(configPath)
	if err != nil {
		return err
	}

	db, err := database.Open(cfg.DatabasePath)
	if err != nil {
		return err
	}
	defer db.Close()

	logger := slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelWarn}))
	authSvc := auth.New(db, logger)

	generated, err := authSvc.EnsureAdmin(context.Background(), adminUser, adminPassword)
	if err != nil {
		return err
	}
	if generated == "" {
		fmt.Println("usuário administrativo já existe; nenhuma credencial foi alterada")
		return nil
	}

	if credentialsFile == "" {
		// Sem arquivo de destino, a senha só pode ser mostrada uma vez.
		fmt.Printf("usuario=%s\nsenha=%s\n", adminUser, generated)
		return nil
	}

	conteudo := fmt.Sprintf("usuario=%s\nsenha=%s\n", adminUser, generated)
	if err := os.WriteFile(credentialsFile, []byte(conteudo), 0o600); err != nil {
		return fmt.Errorf("gravando as credenciais iniciais: %w", err)
	}
	fmt.Printf("usuário administrativo criado; credenciais gravadas em %s\n", credentialsFile)
	return nil
}
