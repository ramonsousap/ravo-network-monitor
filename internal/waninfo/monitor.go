// Package waninfo identifica o endereço público de saída e sua operadora.
package waninfo

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
)

const (
	// DefaultEndpoint é o serviço HTTPS consultado para identificar o IP de saída.
	DefaultEndpoint = "https://ipwho.is/"
	// DefaultInterval mantém as consultas abaixo do limite diário do provedor.
	DefaultInterval = 5 * time.Minute
	// RefreshCooldown é o intervalo mínimo entre duas atualizações manuais.
	RefreshCooldown = 30 * time.Second
	requestTimeout  = 8 * time.Second
	maxResponseSize = 64 * 1024
)

// ErrRefreshCooldown indica que uma atualização manual foi pedida antes do
// intervalo mínimo.
var ErrRefreshCooldown = errors.New("atualização manual solicitada antes do intervalo mínimo")

// Identity contém o endereço público e a operadora informada pela consulta.
type Identity struct {
	IP           string
	ISP          string
	Organization string
	ASN          int64
}

// Lookup obtém a identificação atual da rota de saída.
type Lookup interface {
	Lookup(context.Context) (Identity, error)
}

// Snapshot é a última identificação da rota de saída conhecida pelo monitor.
type Snapshot struct {
	IP           string    `json:"ip,omitempty"`
	ISP          string    `json:"isp,omitempty"`
	Organization string    `json:"organization,omitempty"`
	ASN          int64     `json:"asn,omitempty"`
	CheckedAt    time.Time `json:"checked_at,omitempty"`
	Available    bool      `json:"available"`
	Stale        bool      `json:"stale"`
}

// HTTPProvider consulta o endpoint HTTPS de inteligência de IP configurado.
type HTTPProvider struct {
	endpoint string
	client   *http.Client
}

// NewHTTPProvider cria um provedor com tempo limite e sem redirecionamentos.
func NewHTTPProvider() *HTTPProvider {
	return &HTTPProvider{
		endpoint: DefaultEndpoint,
		client: &http.Client{
			Timeout: requestTimeout,
			CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
	}
}

// Lookup consulta o provedor para identificar o IP público da requisição.
func (p *HTTPProvider) Lookup(ctx context.Context) (Identity, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, p.endpoint, nil)
	if err != nil {
		return Identity{}, fmt.Errorf("criando consulta de IP público: %w", err)
	}
	req.Header.Set("Accept", "application/json")

	resp, err := p.client.Do(req)
	if err != nil {
		return Identity{}, fmt.Errorf("consultando identificação da WAN: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxResponseSize))
		return Identity{}, fmt.Errorf("provedor de IP respondeu HTTP %d", resp.StatusCode)
	}

	var body struct {
		Success bool   `json:"success"`
		Message string `json:"message"`
		IP      string `json:"ip"`
		Network struct {
			ISP          string `json:"isp"`
			Organization string `json:"org"`
			ASN          int64  `json:"asn"`
		} `json:"connection"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxResponseSize)).Decode(&body); err != nil {
		return Identity{}, fmt.Errorf("lendo identificação da WAN: %w", err)
	}
	if !body.Success {
		if strings.TrimSpace(body.Message) == "" {
			return Identity{}, errors.New("provedor não identificou o IP público")
		}
		return Identity{}, fmt.Errorf("provedor não identificou o IP público: %s", body.Message)
	}
	if net.ParseIP(body.IP) == nil {
		return Identity{}, errors.New("provedor retornou um IP público inválido")
	}

	return Identity{
		IP:           body.IP,
		ISP:          strings.TrimSpace(body.Network.ISP),
		Organization: strings.TrimSpace(body.Network.Organization),
		ASN:          body.Network.ASN,
	}, nil
}

// Monitor verifica periodicamente a identificação pública, sem persistí-la.
type Monitor struct {
	lookup   Lookup
	interval time.Duration
	log      *slog.Logger

	mu       sync.RWMutex
	snapshot Snapshot

	// refreshMu serializa as atualizações manuais e guarda o instante da
	// última delas para aplicar o intervalo mínimo.
	refreshMu   sync.Mutex
	lastRefresh time.Time

	lifeMu sync.Mutex
	cancel context.CancelFunc
	wg     sync.WaitGroup
}

// NewMonitor cria um monitor que atualiza a consulta no intervalo informado.
func NewMonitor(lookup Lookup, interval time.Duration, log *slog.Logger) *Monitor {
	if interval <= 0 {
		interval = DefaultInterval
	}
	return &Monitor{lookup: lookup, interval: interval, log: log}
}

// Start consulta imediatamente e depois atualiza no intervalo configurado.
func (m *Monitor) Start() {
	m.lifeMu.Lock()
	defer m.lifeMu.Unlock()
	if m.cancel != nil {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	m.cancel = cancel
	m.wg.Add(1)
	go m.run(ctx)
}

// Stop cancela o ciclo de consultas e aguarda a requisição em andamento.
func (m *Monitor) Stop() {
	m.lifeMu.Lock()
	cancel := m.cancel
	m.cancel = nil
	m.lifeMu.Unlock()
	if cancel == nil {
		return
	}
	cancel()
	m.wg.Wait()
}

// Snapshot devolve uma cópia do último resultado da consulta.
func (m *Monitor) Snapshot() Snapshot {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.snapshot
}

// Refresh força uma consulta imediata e atualiza a identificação em cache.
//
// Quando o intervalo mínimo entre atualizações manuais ainda não passou, a
// consulta não é feita e é devolvido ErrRefreshCooldown junto do tempo que
// falta esperar.
func (m *Monitor) Refresh(ctx context.Context) (time.Duration, error) {
	m.refreshMu.Lock()
	defer m.refreshMu.Unlock()

	if remaining := RefreshCooldown - time.Since(m.lastRefresh); remaining > 0 {
		return remaining, ErrRefreshCooldown
	}
	m.lastRefresh = time.Now()
	m.Check(ctx)
	return 0, nil
}

// Check atualiza a identificação em cache e preserva o último resultado válido.
func (m *Monitor) Check(ctx context.Context) {
	identity, err := m.lookup.Lookup(ctx)
	m.mu.Lock()
	defer m.mu.Unlock()

	if err != nil {
		m.snapshot.Stale = true
		if m.log != nil {
			m.log.Warn("falha ao identificar a saída da WAN", "err", err)
		}
		return
	}

	previous := m.snapshot
	m.snapshot = Snapshot{
		IP:           identity.IP,
		ISP:          identity.ISP,
		Organization: identity.Organization,
		ASN:          identity.ASN,
		CheckedAt:    time.Now(),
		Available:    true,
	}
	if previous.Available && (previous.IP != identity.IP || previous.ISP != identity.ISP) && m.log != nil {
		m.log.Info("origem da WAN alterada",
			"ip_anterior", previous.IP,
			"ip_atual", identity.IP,
			"isp_anterior", previous.ISP,
			"isp_atual", identity.ISP,
		)
	}
}

func (m *Monitor) run(ctx context.Context) {
	defer m.wg.Done()
	ticker := time.NewTicker(m.interval)
	defer ticker.Stop()

	m.Check(ctx)
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			m.Check(ctx)
		}
	}
}
