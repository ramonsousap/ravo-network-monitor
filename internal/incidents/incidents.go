// Package incidents registra interrupções da internet aplicando uma política
// de confirmação, para não tratar oscilações momentâneas como quedas.
//
// A disponibilidade da WAN é avaliada exclusivamente a partir dos destinos
// externos: um destino passa a ser considerado indisponível após uma
// quantidade configurável de falhas consecutivas, e a WAN é declarada em
// falha quando ao menos um quórum de destinos externos está indisponível ao
// mesmo tempo. O gateway do pfSense nunca entra nesse cálculo.
package incidents

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"ravo-monitor/internal/config"
	"ravo-monitor/internal/database"
)

// KindWAN identifica incidentes de indisponibilidade da internet.
const KindWAN = "wan"

// dbTimeout limita cada operação de persistência de incidentes.
const dbTimeout = 5 * time.Second

// counter acompanha as amostras consecutivas de um destino.
type counter struct {
	kind  config.TargetKind
	oks   int
	fails int
	down  bool
}

// Status é a visão corrente da disponibilidade da WAN.
type Status struct {
	// WANDown indica se a internet está confirmada como indisponível.
	WANDown bool `json:"wan_down"`
	// DownSince é o instante em que o estado atual de falha começou.
	DownSince *time.Time `json:"down_since,omitempty"`
	// UpSince é o instante em que a WAN passou ao estado atual de operação.
	UpSince *time.Time `json:"up_since,omitempty"`
	// LastOutageEndedAt é o instante do encerramento da última interrupção.
	LastOutageEndedAt *time.Time `json:"last_outage_ended_at,omitempty"`
}

// Tracker avalia a disponibilidade da WAN e persiste os incidentes.
type Tracker struct {
	policy config.IncidentPolicy
	db     *database.DB
	log    *slog.Logger

	mu        sync.RWMutex
	targets   map[string]*counter
	wanDown   bool
	downSince time.Time
	upSince   time.Time
	lastEnded time.Time
	openID    int64
}

// New cria o rastreador de incidentes.
func New(cfg *config.Config, db *database.DB, log *slog.Logger) *Tracker {
	return &Tracker{
		policy:  cfg.IncidentPolicy,
		db:      db,
		log:     log,
		targets: make(map[string]*counter),
		upSince: time.Now(),
	}
}

// Start adota um incidente eventualmente aberto antes da reinicialização do
// serviço, para não perder o registro de uma queda em andamento.
func (t *Tracker) Start(ctx context.Context) {
	inc, err := t.db.CurrentIncident(ctx, KindWAN)
	if err != nil {
		t.log.Error("falha ao verificar incidente aberto", "err", err)
		return
	}
	if inc == nil {
		return
	}

	t.mu.Lock()
	t.wanDown = true
	t.downSince = inc.StartedAt
	t.openID = inc.ID
	t.upSince = inc.StartedAt
	t.mu.Unlock()

	t.log.Warn("incidente aberto adotado após reinicialização",
		"id", inc.ID, "inicio", inc.StartedAt)
}

// Configure atualiza a política de indisponibilidade e a lista de destinos
// acompanhados.
//
// O estado corrente da WAN é preservado: uma alteração de configuração não
// deve, por si só, abrir ou encerrar incidentes. Os destinos removidos deixam
// de ser contabilizados e os que permanecem mantêm o seu histórico de falhas.
func (t *Tracker) Configure(targets []config.Target, policy config.IncidentPolicy) {
	t.mu.Lock()
	defer t.mu.Unlock()

	t.policy = policy

	keep := make(map[string]config.TargetKind, len(targets))
	for _, target := range targets {
		keep[target.Name] = target.Kind
	}
	for name := range t.targets {
		if _, ok := keep[name]; !ok {
			delete(t.targets, name)
		}
	}
	for name, kind := range keep {
		if c := t.targets[name]; c != nil {
			c.kind = kind
		}
	}
}

// Observe registra o resultado de uma medição e reavalia o estado da WAN.
func (t *Tracker) Observe(name string, kind config.TargetKind, ts time.Time, success bool) {
	t.mu.Lock()
	defer t.mu.Unlock()

	c := t.targets[name]
	if c == nil {
		c = &counter{kind: kind}
		t.targets[name] = c
	}
	c.kind = kind

	if success {
		c.oks++
		c.fails = 0
		if c.down && c.oks >= t.policy.RecoverSuccesses {
			c.down = false
		}
	} else {
		c.fails++
		c.oks = 0
		if !c.down && c.fails >= t.policy.ConfirmFailures {
			c.down = true
		}
	}

	externals, down := 0, 0
	for _, tc := range t.targets {
		if tc.kind != config.KindExternal {
			continue
		}
		externals++
		if tc.down {
			down++
		}
	}
	quorum := t.policy.WanQuorum
	if quorum > externals {
		quorum = externals
	}
	wanDown := externals > 0 && quorum > 0 && down >= quorum

	switch {
	case wanDown && !t.wanDown:
		t.wanDown = true
		t.downSince = ts
		t.openIncident(ts)
	case !wanDown && t.wanDown:
		t.wanDown = false
		t.upSince = ts
		t.lastEnded = ts
		t.closeIncident(ts)
	}
	if t.upSince.IsZero() {
		t.upSince = ts
	}
}

// openIncident persiste a abertura de um incidente. Deve ser chamado com o
// mutex mantido.
func (t *Tracker) openIncident(ts time.Time) {
	ctx, cancel := context.WithTimeout(context.Background(), dbTimeout)
	defer cancel()

	id, err := t.db.OpenIncident(ctx, KindWAN, ts)
	if err != nil {
		t.log.Error("falha ao registrar início de incidente", "err", err)
		return
	}
	t.openID = id
	t.log.Warn("incidente aberto", "id", id, "inicio", ts)
}

// closeIncident persiste o encerramento do incidente em andamento. Deve ser
// chamado com o mutex mantido.
func (t *Tracker) closeIncident(ts time.Time) {
	if t.openID == 0 {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), dbTimeout)
	defer cancel()

	if err := t.db.CloseIncident(ctx, t.openID, ts); err != nil {
		t.log.Error("falha ao encerrar incidente", "err", err, "id", t.openID)
		return
	}
	t.log.Info("incidente encerrado", "id", t.openID, "fim", ts, "duracao", ts.Sub(t.downSince).String())
	t.openID = 0
}

// Status devolve o estado corrente da disponibilidade da WAN.
func (t *Tracker) Status() Status {
	t.mu.RLock()
	defer t.mu.RUnlock()

	st := Status{WANDown: t.wanDown}
	if t.wanDown && !t.downSince.IsZero() {
		at := t.downSince
		st.DownSince = &at
	}
	if !t.upSince.IsZero() {
		at := t.upSince
		st.UpSince = &at
	}
	if !t.lastEnded.IsZero() {
		at := t.lastEnded
		st.LastOutageEndedAt = &at
	}
	return st
}
