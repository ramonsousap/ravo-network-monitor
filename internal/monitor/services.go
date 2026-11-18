package monitor

import (
	"context"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"ravo-monitor/internal/config"
	"ravo-monitor/internal/database"
	"ravo-monitor/internal/metrics"
	"ravo-monitor/internal/service"
)

// serviceState reúne o estado corrente de um serviço monitorado.
type serviceState struct {
	cfg  config.Service
	ring *Ring

	last           metrics.Sample
	lastStatusCode int
	lastDetail     string
	lastSuccessAt  time.Time
	lastFailureAt  time.Time
	sent           int64
	received       int64
}

// ServiceMonitor verifica os sites e serviços cadastrados.
//
// Cada serviço possui o seu próprio intervalo e tempo limite, de modo que os
// laços são independentes entre si e da coleta dos destinos.
type ServiceMonitor struct {
	checker *service.Checker
	db      *database.DB
	log     *slog.Logger

	mu       sync.RWMutex
	cfg      *config.Config
	services []*serviceState

	writeCh chan database.ServiceMeasurement
	dropped atomic.Int64

	// lifeMu serializa a criação e o encerramento dos laços de verificação.
	lifeMu sync.Mutex
	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup
}

// NewServiceMonitor cria o monitor de serviços a partir da configuração.
func NewServiceMonitor(cfg *config.Config, checker *service.Checker, db *database.DB, log *slog.Logger) *ServiceMonitor {
	return &ServiceMonitor{
		checker:  checker,
		db:       db,
		log:      log,
		cfg:      cfg,
		services: buildServices(cfg, nil),
		writeCh:  make(chan database.ServiceMeasurement, 1024),
	}
}

// buildServices cria o estado de cada serviço, reaproveitando o histórico
// recente dos serviços que continuam sendo monitorados.
func buildServices(cfg *config.Config, previous []*serviceState) []*serviceState {
	byName := make(map[string]*serviceState, len(previous))
	for _, s := range previous {
		byName[s.cfg.Name] = s
	}

	out := make([]*serviceState, 0, len(cfg.Services))
	for _, svc := range cfg.Services {
		if old := byName[svc.Name]; old != nil {
			old.cfg = svc
			out = append(out, old)
			continue
		}
		out = append(out, &serviceState{cfg: svc, ring: NewRing(serviceRingCapacity(cfg, svc))})
	}
	return out
}

// serviceRingCapacity dimensiona o histórico em memória de um serviço.
func serviceRingCapacity(cfg *config.Config, svc config.Service) int {
	interval := svc.Interval.Std()
	if interval <= 0 {
		interval = config.DefaultServiceInterval
	}
	capacity := int(cfg.LiveWindow.Std()/interval) + 2
	if capacity < 60 {
		capacity = 60
	}
	return capacity
}

// config devolve a configuração corrente. O ponteiro é somente leitura.
func (m *ServiceMonitor) config() *config.Config {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.cfg
}

// Start dispara os laços de verificação, gravação e limpeza.
func (m *ServiceMonitor) Start() {
	m.lifeMu.Lock()
	defer m.lifeMu.Unlock()

	m.ctx, m.cancel = context.WithCancel(context.Background())
	m.startLoopsLocked()

	m.log.Info("monitor de serviços iniciado", "servicos", len(m.config().Services))
}

// startLoopsLocked dispara os laços com o contexto corrente.
// Deve ser chamado com lifeMu mantido.
func (m *ServiceMonitor) startLoopsLocked() {
	ctx := m.ctx

	m.mu.RLock()
	services := append([]*serviceState(nil), m.services...)
	m.mu.RUnlock()

	for _, s := range services {
		if !s.cfg.IsEnabled() {
			continue
		}
		m.wg.Add(1)
		go m.checkLoop(ctx, s)
	}
	m.wg.Add(2)
	go m.writerLoop(ctx)
	go m.pruneLoop(ctx)
}

// Stop interrompe os laços e aguarda o encerramento, gravando o lote pendente.
func (m *ServiceMonitor) Stop() {
	m.lifeMu.Lock()
	defer m.lifeMu.Unlock()
	m.stopLoopsLocked()
}

// stopLoopsLocked encerra os laços correntes.
// Deve ser chamado com lifeMu mantido.
func (m *ServiceMonitor) stopLoopsLocked() {
	if m.cancel == nil {
		return
	}
	m.cancel()
	m.wg.Wait()
	m.log.Info("monitor de serviços encerrado")
}

// ApplyConfig aplica uma configuração nova à verificação dos serviços.
//
// Somente alterações nos próprios serviços reiniciam os laços; ajustes de
// retenção ou de apresentação são absorvidos sem interrupção.
func (m *ServiceMonitor) ApplyConfig(cfg *config.Config) {
	m.mu.Lock()
	restart := servicesChanged(m.cfg, cfg)
	previous := m.services
	m.cfg = cfg
	if restart {
		m.services = buildServices(cfg, previous)
	}
	m.mu.Unlock()

	if restart {
		m.lifeMu.Lock()
		m.stopLoopsLocked()
		m.ctx, m.cancel = context.WithCancel(context.Background())
		m.startLoopsLocked()
		m.lifeMu.Unlock()
	}

	m.log.Info("serviços monitorados atualizados", "servicos", len(cfg.Services), "lacos_reiniciados", restart)
}

// servicesChanged informa se a lista de serviços exige reiniciar os laços.
func servicesChanged(a, b *config.Config) bool {
	if a == nil {
		return len(b.Services) > 0
	}
	if len(a.Services) != len(b.Services) {
		return true
	}
	for i := range a.Services {
		if !sameService(a.Services[i], b.Services[i]) {
			return true
		}
	}
	return false
}

// sameService compara dois serviços considerando os valores efetivos.
func sameService(a, b config.Service) bool {
	return a.Name == b.Name &&
		a.Target == b.Target &&
		a.Kind == b.Kind &&
		a.Interval == b.Interval &&
		a.Timeout == b.Timeout &&
		a.ExpectStatus == b.ExpectStatus &&
		a.IsEnabled() == b.IsEnabled()
}

func (m *ServiceMonitor) checkLoop(ctx context.Context, s *serviceState) {
	defer m.wg.Done()

	interval := s.cfg.Interval.Std()
	if interval <= 0 {
		interval = config.DefaultServiceInterval
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	m.checkOnce(ctx, s)
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			m.checkOnce(ctx, s)
		}
	}
}

func (m *ServiceMonitor) checkOnce(ctx context.Context, s *serviceState) {
	if ctx.Err() != nil {
		return
	}

	result := m.checker.Check(ctx, s.cfg)
	sample := metrics.Sample{TS: time.Now(), RTT: result.Latency, Success: result.Success}

	m.mu.Lock()
	s.ring.Add(sample)
	s.last = sample
	s.lastStatusCode = result.StatusCode
	s.lastDetail = result.Detail
	s.sent++
	if sample.Success {
		s.received++
		s.lastSuccessAt = sample.TS
	} else {
		s.lastFailureAt = sample.TS
	}
	m.mu.Unlock()

	if !result.Success {
		m.log.Debug("serviço sem resposta", "servico", s.cfg.Name, "detalhe", result.Detail)
	}

	select {
	case m.writeCh <- database.ServiceMeasurement{
		Service:    s.cfg.Name,
		TS:         sample.TS,
		Latency:    result.Latency,
		StatusCode: result.StatusCode,
		Success:    result.Success,
	}:
	default:
		// O canal é grande o suficiente para a carga esperada; se ainda assim
		// encher, descartar é preferível a bloquear a verificação.
		m.dropped.Add(1)
	}
}

func (m *ServiceMonitor) writerLoop(ctx context.Context) {
	defer m.wg.Done()

	ticker := time.NewTicker(m.config().WriteFlushInterval.Std())
	defer ticker.Stop()

	batch := make([]database.ServiceMeasurement, 0, m.config().WriteBatchSize)
	flush := func() {
		if len(batch) == 0 {
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := m.db.InsertServiceBatch(ctx, batch); err != nil {
			m.log.Error("falha ao gravar verificações de serviços", "err", err, "quantidade", len(batch))
		}
		batch = batch[:0]
	}

	for {
		select {
		case <-ctx.Done():
			for {
				select {
				case item := <-m.writeCh:
					batch = append(batch, item)
					continue
				default:
				}
				break
			}
			flush()
			return

		case item := <-m.writeCh:
			batch = append(batch, item)
			if len(batch) >= m.config().WriteBatchSize {
				flush()
			}

		case <-ticker.C:
			flush()
		}
	}
}

func (m *ServiceMonitor) pruneLoop(ctx context.Context) {
	defer m.wg.Done()

	ticker := time.NewTicker(m.config().PruneInterval.Std())
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			cfg := m.config()

			cutoff := time.Now().Add(-cfg.RawRetention.Std())
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			removed, err := m.db.PruneServices(ctx, cutoff)
			cancel()
			if err != nil {
				m.log.Error("falha ao limpar verificações antigas de serviços", "err", err)
				continue
			}
			if removed > 0 {
				m.log.Info("verificações antigas de serviços removidas", "linhas", removed)
			}
		}
	}
}

// ServiceView é a visão do estado atual de um serviço.
type ServiceView struct {
	Name          string             `json:"name"`
	Target        string             `json:"target"`
	Kind          config.ServiceKind `json:"kind"`
	Enabled       bool               `json:"enabled"`
	Online        bool               `json:"online"`
	StatusCode    int                `json:"status_code"`
	LastLatencyMs float64            `json:"last_latency_ms"`
	LastAt        time.Time          `json:"last_at,omitempty"`
	Detail        string             `json:"detail,omitempty"`
	Sent          int64              `json:"sent"`
	Received      int64              `json:"received"`
	Summary       metrics.Summary    `json:"summary"`
}

// ServiceSnapshot é o retrato de todos os serviços em um instante.
type ServiceSnapshot struct {
	Now      time.Time     `json:"now"`
	Services []ServiceView `json:"services"`
}

// SnapshotServices devolve o estado atual de todos os serviços.
func (m *ServiceMonitor) SnapshotServices() ServiceSnapshot {
	m.mu.RLock()
	defer m.mu.RUnlock()

	snap := ServiceSnapshot{
		Now:      time.Now(),
		Services: make([]ServiceView, 0, len(m.services)),
	}

	for _, s := range m.services {
		view := ServiceView{
			Name:       s.cfg.Name,
			Target:     s.cfg.Target,
			Kind:       s.cfg.Kind,
			Enabled:    s.cfg.IsEnabled(),
			Online:     s.last.Success,
			StatusCode: s.lastStatusCode,
			Detail:     s.lastDetail,
			Sent:       s.sent,
			Received:   s.received,
			Summary:    metrics.Summarize(s.ring.Snapshot()),
		}
		if s.last.Success {
			view.LastLatencyMs = metrics.Millis(s.last.RTT)
		}
		if !s.last.TS.IsZero() {
			view.LastAt = s.last.TS
		}
		snap.Services = append(snap.Services, view)
	}
	return snap
}
