// Package monitor agenda as medições ICMP, mantém o estado recente em memória
// e persiste as medições em lotes no banco de dados.
package monitor

import (
	"context"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"ravo-monitor/internal/config"
	"ravo-monitor/internal/database"
	"ravo-monitor/internal/icmp"
	"ravo-monitor/internal/incidents"
	"ravo-monitor/internal/metrics"
	"ravo-monitor/internal/status"
)

// targetState reúne o estado corrente de um destino.
type targetState struct {
	cfg  config.Target
	ring *Ring

	last          metrics.Sample
	lastSuccessAt time.Time
	lastFailureAt time.Time
	sent          int64
	received      int64
}

// Collector executa o monitoramento contínuo da qualidade do link.
type Collector struct {
	prober  *icmp.Prober
	db      *database.DB
	log     *slog.Logger
	tracker *incidents.Tracker

	startedAt time.Time

	mu      sync.RWMutex
	cfg     *config.Config
	targets []*targetState
	// steady mantém a qualidade estável (com histerese) sobre a janela móvel.
	// É protegido por mu.
	steady status.Steady
	// windowSummary guarda o resumo da janela móvel avaliada mais recentemente.
	// É protegido por mu.
	windowSummary metrics.Summary

	writeCh chan database.Measurement
	dropped atomic.Int64

	// lifeMu serializa a criação e o encerramento dos laços de coleta.
	lifeMu sync.Mutex
	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup
}

// New cria o coletor a partir da configuração.
func New(cfg *config.Config, prober *icmp.Prober, db *database.DB, log *slog.Logger) *Collector {
	return &Collector{
		prober:    prober,
		db:        db,
		log:       log,
		tracker:   incidents.New(cfg, db, log),
		startedAt: time.Now(),
		cfg:       cfg,
		targets:   buildTargets(cfg, nil),
		writeCh:   make(chan database.Measurement, 4096),
	}
}

// buildTargets cria o estado de cada destino.
//
// O histórico recente dos destinos que continuam sendo monitorados é
// reaproveitado, para que uma alteração de configuração não apague a janela em
// memória exibida no dashboard.
func buildTargets(cfg *config.Config, previous []*targetState) []*targetState {
	byName := make(map[string]*targetState, len(previous))
	for _, t := range previous {
		byName[t.cfg.Name] = t
	}

	capacity := int(cfg.LiveWindow.Std()/cfg.PingInterval.Std()) + 2
	if capacity < 60 {
		capacity = 60
	}

	out := make([]*targetState, 0, len(cfg.Targets))
	for _, target := range cfg.Targets {
		if old := byName[target.Name]; old != nil {
			old.cfg = target
			out = append(out, old)
			continue
		}
		out = append(out, &targetState{cfg: target, ring: NewRing(capacity)})
	}
	return out
}

// config devolve a configuração corrente. O ponteiro é somente leitura.
func (c *Collector) config() *config.Config {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.cfg
}

// Start dispara os laços de coleta, gravação e limpeza.
func (c *Collector) Start() {
	c.lifeMu.Lock()
	defer c.lifeMu.Unlock()

	c.ctx, c.cancel = context.WithCancel(context.Background())

	// Adota um incidente eventualmente aberto antes da reinicialização, para
	// dar continuidade ao acompanhamento da disponibilidade.
	c.tracker.Start(c.ctx)

	c.startLoopsLocked()

	c.log.Info("coletor iniciado",
		"destinos", len(c.config().Targets),
		"intervalo", c.config().PingInterval.Std().String(),
		"timeout", c.config().PingTimeout.Std().String())
}

// startLoopsLocked dispara os laços de coleta com o contexto corrente.
// Deve ser chamado com lifeMu mantido.
func (c *Collector) startLoopsLocked() {
	ctx := c.ctx

	c.mu.RLock()
	targets := append([]*targetState(nil), c.targets...)
	c.mu.RUnlock()

	for _, t := range targets {
		c.wg.Add(1)
		go c.probeLoop(ctx, t)
	}
	c.wg.Add(3)
	go c.writerLoop(ctx)
	go c.pruneLoop(ctx)
	go c.qualityLoop(ctx)
}

// Stop interrompe os laços e aguarda o encerramento, gravando o lote pendente.
func (c *Collector) Stop() {
	c.lifeMu.Lock()
	defer c.lifeMu.Unlock()
	c.stopLoopsLocked()
}

// stopLoopsLocked encerra os laços correntes.
// Deve ser chamado com lifeMu mantido.
func (c *Collector) stopLoopsLocked() {
	if c.cancel == nil {
		return
	}
	c.cancel()
	c.wg.Wait()
	c.log.Info("coletor encerrado")
}

// ApplyConfig aplica uma configuração nova à coleta.
//
// Alterações que não afetam a medição são absorvidas sem reiniciar nada, pois
// os laços leem a configuração corrente a cada ciclo. Já a lista de destinos,
// os tempos de medição e a política de incidentes exigem reiniciar os laços.
func (c *Collector) ApplyConfig(cfg *config.Config) {
	c.mu.Lock()
	restart := collectionChanged(c.cfg, cfg)
	previous := c.targets
	c.cfg = cfg
	if restart {
		c.targets = buildTargets(cfg, previous)
	}
	c.mu.Unlock()

	c.tracker.Configure(cfg.Targets, cfg.IncidentPolicy)

	if restart {
		c.lifeMu.Lock()
		c.stopLoopsLocked()
		c.ctx, c.cancel = context.WithCancel(context.Background())
		c.startLoopsLocked()
		c.lifeMu.Unlock()
	}

	c.log.Info("configuração de coleta atualizada",
		"destinos", len(cfg.Targets), "lacos_reiniciados", restart)
}

// collectionChanged informa se uma alteração exige reiniciar os laços.
func collectionChanged(a, b *config.Config) bool {
	if a.PingInterval != b.PingInterval || a.PingTimeout != b.PingTimeout {
		return true
	}
	if a.IncidentPolicy != b.IncidentPolicy {
		return true
	}
	if len(a.Targets) != len(b.Targets) {
		return true
	}
	for i := range a.Targets {
		if a.Targets[i] != b.Targets[i] {
			return true
		}
	}
	return false
}

func (c *Collector) probeLoop(ctx context.Context, t *targetState) {
	defer c.wg.Done()

	ticker := time.NewTicker(c.config().PingInterval.Std())
	defer ticker.Stop()

	c.probeOnce(ctx, t)
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			c.probeOnce(ctx, t)
		}
	}
}

func (c *Collector) probeOnce(ctx context.Context, t *targetState) {
	cfg := c.config()

	pingCtx, cancel := context.WithTimeout(ctx, cfg.PingTimeout.Std())
	defer cancel()

	rtt, err := c.prober.Ping(pingCtx, t.cfg.Address, cfg.PingTimeout.Std())
	sample := metrics.Sample{
		TS:      time.Now(),
		RTT:     rtt,
		Success: err == nil,
	}
	if err != nil && pingCtx.Err() == nil {
		c.log.Debug("falha na medição", "destino", t.cfg.Name, "err", err)
	}

	c.mu.Lock()
	t.ring.Add(sample)
	t.last = sample
	t.sent++
	if sample.Success {
		t.received++
		t.lastSuccessAt = sample.TS
	} else {
		t.lastFailureAt = sample.TS
	}
	c.mu.Unlock()

	// A avaliação da disponibilidade da WAN é feita fora do lock do coletor.
	c.tracker.Observe(t.cfg.Name, t.cfg.Kind, sample.TS, sample.Success)

	select {
	case c.writeCh <- database.Measurement{
		Target:  t.cfg.Name,
		TS:      sample.TS,
		RTT:     rtt,
		Success: sample.Success,
	}:
	default:
		// O canal é grande o suficiente para a carga esperada; se ainda assim
		// encher, descartar é preferível a bloquear a coleta.
		c.dropped.Add(1)
	}
}

func (c *Collector) writerLoop(ctx context.Context) {
	defer c.wg.Done()

	ticker := time.NewTicker(c.config().WriteFlushInterval.Std())
	defer ticker.Stop()

	batch := make([]database.Measurement, 0, c.config().WriteBatchSize)
	flush := func() {
		if len(batch) == 0 {
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := c.db.InsertBatch(ctx, batch); err != nil {
			c.log.Error("falha ao gravar medições", "err", err, "quantidade", len(batch))
		}
		batch = batch[:0]
	}

	for {
		select {
		case <-ctx.Done():
			// Drena o que ainda estiver pendente antes de gravar.
			for {
				select {
				case m := <-c.writeCh:
					batch = append(batch, m)
					continue
				default:
				}
				break
			}
			flush()
			return

		case m := <-c.writeCh:
			batch = append(batch, m)
			if len(batch) >= c.config().WriteBatchSize {
				flush()
			}

		case <-ticker.C:
			flush()
		}
	}
}

func (c *Collector) pruneLoop(ctx context.Context) {
	defer c.wg.Done()

	ticker := time.NewTicker(c.config().PruneInterval.Std())
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			cfg := c.config()

			cutoff := time.Now().Add(-cfg.RawRetention.Std())
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			removed, err := c.db.Prune(ctx, cutoff)
			cancel()
			if err != nil {
				c.log.Error("falha ao limpar histórico antigo", "err", err)
				continue
			}
			if removed > 0 {
				c.log.Info("histórico antigo removido", "linhas", removed)
			}

			incidentCutoff := time.Now().Add(-cfg.IncidentRetention.Std())
			ctx, cancel = context.WithTimeout(context.Background(), 30*time.Second)
			removed, err = c.db.PruneIncidents(ctx, incidentCutoff)
			cancel()
			if err != nil {
				c.log.Error("falha ao limpar incidentes antigos", "err", err)
				continue
			}
			if removed > 0 {
				c.log.Info("incidentes antigos removidos", "linhas", removed)
			}
		}
	}
}

// qualityLoop avalia periodicamente a qualidade atual do link.
//
// A avaliação é feita aqui, e não a cada consulta do dashboard, para que a
// histerese seja aplicada de forma uniforme no tempo, independente de quando
// o painel pede o estado.
func (c *Collector) qualityLoop(ctx context.Context) {
	defer c.wg.Done()

	interval := c.config().PingInterval.Std()
	if interval <= 0 {
		interval = time.Second
	}
	if interval > 5*time.Second {
		interval = 5 * time.Second
	}

	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	c.evaluateQuality(time.Now())
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-ticker.C:
			c.evaluateQuality(now)
		}
	}
}

// evaluateQuality recalcula a classificação da qualidade a partir da janela
// móvel de medições válidas dos destinos externos e atualiza o estado estável.
//
// Somente a janela recente determina a qualidade atual: o acumulado de toda a
// execução permanece no histórico, mas não penaliza o estado exibido.
func (c *Collector) evaluateQuality(now time.Time) {
	cfg := c.config()

	c.mu.Lock()
	defer c.mu.Unlock()

	cutoff := now.Add(-cfg.Quality.Window.Std())
	summaries := make([]metrics.Summary, 0, len(c.targets))
	for _, t := range c.targets {
		if t.cfg.Kind != config.KindExternal {
			continue
		}
		samples := t.ring.Since(cutoff)
		if len(samples) == 0 {
			continue
		}
		summaries = append(summaries, metrics.Summarize(samples))
	}

	window := metrics.Merge(summaries...)
	raw := status.ClassifyWindow(window, cfg.Thresholds, cfg.Quality.MinSamples)

	c.windowSummary = window
	c.steady.Observe(raw, now, cfg.Quality.DegradeAfter.Std(), cfg.Quality.RecoverAfter.Std())
}

// TargetView é a visão do estado atual de um destino.
type TargetView struct {
	Name          string            `json:"name"`
	Address       string            `json:"address"`
	Kind          config.TargetKind `json:"kind"`
	Online        bool              `json:"online"`
	LastRTTMs     float64           `json:"last_rtt_ms"`
	LastAt        time.Time         `json:"last_at,omitempty"`
	LastSuccessAt *time.Time        `json:"last_success_at,omitempty"`
	LastFailureAt *time.Time        `json:"last_failure_at,omitempty"`
	Sent          int64             `json:"sent"`
	Received      int64             `json:"received"`
	Summary       metrics.Summary   `json:"summary"`
}

// Snapshot é o retrato completo do monitor em um instante.
type Snapshot struct {
	Now        time.Time        `json:"now"`
	StartedAt  time.Time        `json:"started_at"`
	UptimeSecs int64            `json:"uptime_seconds"`
	WAN        incidents.Status `json:"wan"`
	// External é o resumo dos destinos externos na janela em memória completa
	// (LiveWindow). Serve de base para a disponibilidade recente.
	External metrics.Summary `json:"external_summary"`
	// QualityWindow é o resumo da janela móvel de qualidade (últimos segundos
	// de medições válidas dos destinos externos). É a base dos indicadores
	// atuais de latência, jitter e perda exibidos no painel.
	QualityWindow metrics.Summary `json:"quality_window"`
	// QualityWindowSecs é a duração da janela móvel, em segundos.
	QualityWindowSecs int `json:"quality_window_seconds"`
	// Stable é a classificação estável da qualidade (com histerese) usada
	// pelos indicadores e pelo estado geral.
	Stable  status.Quality `json:"quality_stable"`
	Targets []TargetView   `json:"targets"`
}

// Snapshot devolve o estado atual de todos os destinos.
//
// External contém o resumo agregado dos destinos externos na janela em memória
// completa, usado para a disponibilidade recente; QualityWindow traz o resumo
// da janela móvel de qualidade e Stable a classificação estável derivada dela.
// O gateway é reportado separadamente como um destino comum, sem influenciar
// esses agregados.
func (c *Collector) Snapshot() Snapshot {
	c.mu.RLock()
	defer c.mu.RUnlock()

	snap := Snapshot{
		Now:               time.Now(),
		StartedAt:         c.startedAt,
		UptimeSecs:        int64(time.Since(c.startedAt).Seconds()),
		WAN:               c.tracker.Status(),
		QualityWindow:     c.windowSummary,
		QualityWindowSecs: int(c.cfg.Quality.Window.Std().Seconds()),
		Stable:            c.steady.Current(),
		Targets:           make([]TargetView, 0, len(c.targets)),
	}

	externalSummaries := make([]metrics.Summary, 0, len(c.targets))

	for _, t := range c.targets {
		summary := metrics.Summarize(t.ring.Snapshot())

		view := TargetView{
			Name:     t.cfg.Name,
			Address:  t.cfg.Address,
			Kind:     t.cfg.Kind,
			Online:   t.last.Success,
			Sent:     t.sent,
			Received: t.received,
			Summary:  summary,
		}
		if t.last.Success {
			view.LastRTTMs = metrics.Millis(t.last.RTT)
		}
		if !t.last.TS.IsZero() {
			view.LastAt = t.last.TS
		}
		if !t.lastSuccessAt.IsZero() {
			at := t.lastSuccessAt
			view.LastSuccessAt = &at
		}
		if !t.lastFailureAt.IsZero() {
			at := t.lastFailureAt
			view.LastFailureAt = &at
		}

		snap.Targets = append(snap.Targets, view)
		if t.cfg.Kind == config.KindExternal {
			externalSummaries = append(externalSummaries, summary)
		}
	}

	snap.External = metrics.Merge(externalSummaries...)
	return snap
}
