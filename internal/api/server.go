// Package api expõe a API HTTP REST do RAVO NETWORK MONITOR.
package api

import (
	"context"
	"encoding/json"
	"log/slog"
	"math"
	"net/http"
	"runtime/debug"
	"strconv"
	"strings"
	"time"

	"ravo-monitor/internal/auth"
	"ravo-monitor/internal/config"
	"ravo-monitor/internal/database"
	"ravo-monitor/internal/incidents"
	"ravo-monitor/internal/metrics"
	"ravo-monitor/internal/monitor"
	"ravo-monitor/internal/settings"
	"ravo-monitor/internal/status"
	"ravo-monitor/internal/waninfo"
	"ravo-monitor/web"
)

// Snapshotter fornece o estado atual do monitoramento.
type Snapshotter interface {
	Snapshot() monitor.Snapshot
}

// ServiceSnapshotter fornece o estado atual dos serviços monitorados.
type ServiceSnapshotter interface {
	SnapshotServices() monitor.ServiceSnapshot
}

// WANOrigin fornece a identidade pública da saída e permite atualizá-la.
type WANOrigin interface {
	Snapshot() waninfo.Snapshot
	Refresh(context.Context) (time.Duration, error)
}

// Server agrupa as dependências da camada HTTP.
type Server struct {
	store  *settings.Store
	col    Snapshotter
	svc    ServiceSnapshotter
	origin WANOrigin
	db     *database.DB
	auth   *auth.Service
	log    *slog.Logger
	mux    *http.ServeMux
}

// New registra as rotas da API.
func New(store *settings.Store, col Snapshotter, svc ServiceSnapshotter, origin WANOrigin, db *database.DB, authSvc *auth.Service, log *slog.Logger) *Server {
	s := &Server{
		store:  store,
		col:    col,
		svc:    svc,
		origin: origin,
		db:     db,
		auth:   authSvc,
		log:    log,
		mux:    http.NewServeMux(),
	}

	s.mux.HandleFunc("GET /api/health", s.handleHealth)
	s.mux.HandleFunc("GET /api/metrics/current", s.handleCurrent)
	s.mux.HandleFunc("GET /api/metrics/history", s.handleHistory)
	s.mux.HandleFunc("GET /api/incidents", s.handleIncidents)
	s.mux.HandleFunc("GET /api/services", s.handleServices)
	s.mux.HandleFunc("GET /api/services/history", s.handleServiceHistory)
	s.mux.HandleFunc("POST /api/wan-origin/refresh", s.handleWANOriginRefresh)

	s.registerAdminRoutes()

	// As rotas da API têm precedência por serem mais específicas; a raiz
	// serve o dashboard embutido no binário.
	s.mux.Handle("GET /", s.staticHandler())
	s.mux.HandleFunc("GET /admin", s.handleAdminPage)
	s.mux.HandleFunc("GET /admin/", s.handleAdminPage)
	return s
}

// handleAdminPage entrega a interface administrativa.
func (s *Server) handleAdminPage(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-cache")
	http.ServeFileFS(w, r, web.Files, "admin.html")
}

// staticHandler serve o dashboard embutido.
//
// O HTML não é armazenado em cache para que uma nova versão seja
// imediatamente visível, enquanto CSS e JavaScript podem ser revalidados.
func (s *Server) staticHandler() http.Handler {
	files := http.FileServerFS(web.Files)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/" || strings.HasSuffix(r.URL.Path, ".html") {
			w.Header().Set("Cache-Control", "no-cache")
		}
		files.ServeHTTP(w, r)
	})
}

// Handler devolve o handler HTTP com os middlewares aplicados.
func (s *Server) Handler() http.Handler {
	return s.recoverer(s.securityHeaders(s.mux))
}

func (s *Server) handleHealth(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"status": "ok",
		"now":    time.Now(),
	})
}

func (s *Server) handleCurrent(w http.ResponseWriter, _ *http.Request) {
	snap := s.col.Snapshot()
	writeJSON(w, http.StatusOK, s.buildCurrent(snap, time.Now()))
}

// qualityView expõe a classificação das dimensões de qualidade.
type qualityView struct {
	Latency status.Level `json:"latency"`
	Jitter  status.Level `json:"jitter"`
	Loss    status.Level `json:"loss"`
	Overall status.Level `json:"overall"`
}

// availabilityView resume a disponibilidade da WAN e o histórico recente de
// interrupções.
type availabilityView struct {
	WANDown             bool       `json:"wan_down"`
	DownSince           *time.Time `json:"down_since,omitempty"`
	UpSince             *time.Time `json:"up_since,omitempty"`
	CurrentOutageSecs   int64      `json:"current_outage_seconds"`
	LastOutageEndedAt   *time.Time `json:"last_outage_ended_at,omitempty"`
	SinceLastOutageSecs *int64     `json:"since_last_outage_seconds,omitempty"`
	AvailabilityPercent float64    `json:"availability_percent"`
}

// dashboardView informa ao frontend os intervalos de atualização.
type dashboardView struct {
	RefreshCardsMs  int64 `json:"refresh_cards_ms"`
	RefreshChartsMs int64 `json:"refresh_charts_ms"`
}

// currentResponse é o estado completo exibido pelo dashboard.
type currentResponse struct {
	monitor.Snapshot
	State        status.State     `json:"state"`
	Quality      qualityView      `json:"quality"`
	Availability availabilityView `json:"availability"`
	Dashboard    dashboardView    `json:"dashboard"`
	Company      string           `json:"company"`
	Portal       string           `json:"portal"`
	Timezone     string           `json:"timezone"`
	WANOrigin    waninfo.Snapshot `json:"wan_origin"`
}

func (s *Server) buildCurrent(snap monitor.Snapshot, now time.Time) currentResponse {
	cfg := s.store.Config()
	var origin waninfo.Snapshot
	if s.origin != nil {
		origin = s.origin.Snapshot()
	}

	// A classificação exibida é a estável (com histerese), calculada pelo
	// coletor sobre a janela móvel. Os indicadores individuais e o estado geral
	// derivam dela, permanecendo coerentes entre si.
	q := snap.Stable

	avail := availabilityView{
		WANDown:           snap.WAN.WANDown,
		DownSince:         snap.WAN.DownSince,
		UpSince:           snap.WAN.UpSince,
		LastOutageEndedAt: snap.WAN.LastOutageEndedAt,
	}
	if snap.External.HasData {
		avail.AvailabilityPercent = 100 - snap.External.LossPercent
	}
	if avail.WANDown && avail.DownSince != nil {
		avail.CurrentOutageSecs = int64(now.Sub(*avail.DownSince).Seconds())
	}

	// O tempo desde a última interrupção usa o fim do último incidente; quando
	// não houve nenhuma interrupção, usa o início do próprio monitoramento.
	ref := snap.StartedAt
	if avail.LastOutageEndedAt != nil {
		ref = *avail.LastOutageEndedAt
	}
	if !ref.IsZero() {
		secs := int64(now.Sub(ref).Seconds())
		if secs < 0 {
			secs = 0
		}
		avail.SinceLastOutageSecs = &secs
	}

	return currentResponse{
		Snapshot: snap,
		State:    status.StateFor(q, snap.WAN.WANDown),
		Quality: qualityView{
			Latency: q.Latency,
			Jitter:  q.Jitter,
			Loss:    q.Loss,
			Overall: q.Overall,
		},
		Availability: avail,
		Dashboard: dashboardView{
			RefreshCardsMs:  cfg.Dashboard.RefreshCards.Std().Milliseconds(),
			RefreshChartsMs: cfg.Dashboard.RefreshCharts.Std().Milliseconds(),
		},
		Company:   cfg.CompanyName,
		Portal:    cfg.PortalName,
		Timezone:  cfg.Timezone,
		WANOrigin: origin,
	}
}

// handleWANOriginRefresh força uma nova consulta da origem da WAN.
//
// A rota é pública como o restante do dashboard, mas o monitor aplica um
// intervalo mínimo entre atualizações manuais para não sobrecarregar o
// provedor externo. Enquanto o intervalo não passa, responde 429 com o tempo
// de espera.
func (s *Server) handleWANOriginRefresh(w http.ResponseWriter, r *http.Request) {
	if s.origin == nil {
		writeError(w, http.StatusServiceUnavailable, "identificação da operadora indisponível")
		return
	}

	// O único erro possível aqui é o intervalo mínimo ainda em vigor.
	remaining, err := s.origin.Refresh(r.Context())
	if err != nil {
		seconds := int(math.Ceil(remaining.Seconds()))
		if seconds < 1 {
			seconds = 1
		}
		w.Header().Set("Retry-After", strconv.Itoa(seconds))
		writeJSON(w, http.StatusTooManyRequests, map[string]any{
			"error":               "aguarde antes de atualizar novamente",
			"retry_after_seconds": seconds,
		})
		return
	}

	writeJSON(w, http.StatusOK, s.origin.Snapshot())
}

// rangeDurations são as janelas aceitas pelo endpoint de histórico.
var rangeDurations = map[string]time.Duration{
	"15m": 15 * time.Minute,
	"1h":  time.Hour,
	"6h":  6 * time.Hour,
	"24h": 24 * time.Hour,
	"7d":  7 * 24 * time.Hour,
}

type historyPoint struct {
	TS          time.Time `json:"ts"`
	Samples     int       `json:"samples"`
	Received    int       `json:"received"`
	Lost        int       `json:"lost"`
	MinMs       float64   `json:"min_ms"`
	MaxMs       float64   `json:"max_ms"`
	AvgMs       float64   `json:"avg_ms"`
	LossPercent float64   `json:"loss_percent"`
}

type historyResponse struct {
	Target string         `json:"target"`
	Range  string         `json:"range"`
	From   time.Time      `json:"from"`
	To     time.Time      `json:"to"`
	Points []historyPoint `json:"points"`
}

func (s *Server) handleHistory(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	cfg := s.store.Config()

	rangeKey := query.Get("range")
	if rangeKey == "" {
		rangeKey = "1h"
	}
	duration, ok := rangeDurations[rangeKey]
	if !ok {
		writeError(w, http.StatusBadRequest, "intervalo inválido; use 15m, 1h, 6h, 24h ou 7d")
		return
	}

	// A visão consolidada considera apenas os destinos externos, que
	// representam a qualidade da WAN.
	known := make(map[string]bool, len(cfg.Targets))
	externals := make([]string, 0, len(cfg.Targets))
	for _, t := range cfg.Targets {
		known[t.Name] = true
		if t.Kind == config.KindExternal {
			externals = append(externals, t.Name)
		}
	}

	// Quando 'target' é omitido (ou igual a "external"), devolve a série
	// consolidada dos destinos externos, que representa a qualidade da WAN.
	target := query.Get("target")
	var (
		targets []string
		label   string
	)
	switch {
	case target == "" || target == "external":
		if len(externals) == 0 {
			writeError(w, http.StatusBadRequest, "nenhum destino externo configurado")
			return
		}
		targets = externals
		label = "external"
	case known[target]:
		targets = []string{target}
		label = target
	default:
		writeError(w, http.StatusBadRequest, "destino desconhecido: "+target)
		return
	}

	to := time.Now()
	from := to.Add(-duration)

	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()

	buckets, err := s.db.HistoryBucketsMulti(ctx, targets, from, to, cfg.HistoryMaxPoints)
	if err != nil {
		s.log.Error("falha ao consultar histórico", "err", err, "target", label)
		writeError(w, http.StatusInternalServerError, "falha ao consultar o histórico")
		return
	}

	resp := historyResponse{
		Target: label,
		Range:  rangeKey,
		From:   from,
		To:     to,
		Points: make([]historyPoint, 0, len(buckets)),
	}
	for _, b := range buckets {
		point := historyPoint{
			TS:       b.TS,
			Samples:  b.Samples,
			Received: b.Received,
			Lost:     b.Samples - b.Received,
			MinMs:    metrics.Millis(b.MinRTT),
			MaxMs:    metrics.Millis(b.MaxRTT),
			AvgMs:    metrics.Millis(b.AvgRTT),
		}
		if b.Samples > 0 {
			point.LossPercent = float64(b.Samples-b.Received) / float64(b.Samples) * 100
		}
		resp.Points = append(resp.Points, point)
	}

	writeJSON(w, http.StatusOK, resp)
}

// incidentView é um incidente no formato exposto pela API.
type incidentView struct {
	ID              int64      `json:"id"`
	StartedAt       time.Time  `json:"started_at"`
	EndedAt         *time.Time `json:"ended_at,omitempty"`
	DurationSeconds float64    `json:"duration_seconds"`
	Ongoing         bool       `json:"ongoing"`
}

type incidentsResponse struct {
	Range                string         `json:"range"`
	From                 time.Time      `json:"from"`
	To                   time.Time      `json:"to"`
	Count                int            `json:"count"`
	TotalDowntimeSeconds float64        `json:"total_downtime_seconds"`
	LastEndedAt          *time.Time     `json:"last_ended_at,omitempty"`
	Items                []incidentView `json:"items"`
}

func (s *Server) handleIncidents(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()

	rangeKey := query.Get("range")
	if rangeKey == "" {
		rangeKey = "24h"
	}
	duration, ok := rangeDurations[rangeKey]
	if !ok {
		writeError(w, http.StatusBadRequest, "intervalo inválido; use 15m, 1h, 6h, 24h ou 7d")
		return
	}

	limit := 100
	if raw := query.Get("limit"); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed < 1 {
			writeError(w, http.StatusBadRequest, "o parâmetro 'limit' deve ser um inteiro positivo")
			return
		}
		limit = parsed
	}
	if limit > 500 {
		limit = 500
	}

	to := time.Now()
	from := to.Add(-duration)

	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()

	rows, err := s.db.Incidents(ctx, incidents.KindWAN, from, to, limit)
	if err != nil {
		s.log.Error("falha ao consultar incidentes", "err", err)
		writeError(w, http.StatusInternalServerError, "falha ao consultar os incidentes")
		return
	}

	resp := incidentsResponse{
		Range: rangeKey,
		From:  from,
		To:    to,
		Count: len(rows),
		Items: make([]incidentView, 0, len(rows)),
	}
	for _, inc := range rows {
		item := incidentView{ID: inc.ID, StartedAt: inc.StartedAt, EndedAt: inc.EndedAt}

		end := to
		if inc.EndedAt != nil {
			end = *inc.EndedAt
			last := *inc.EndedAt
			if resp.LastEndedAt == nil || last.After(*resp.LastEndedAt) {
				resp.LastEndedAt = &last
			}
		} else {
			item.Ongoing = true
		}
		item.DurationSeconds = end.Sub(inc.StartedAt).Seconds()
		if item.DurationSeconds < 0 {
			item.DurationSeconds = 0
		}
		resp.TotalDowntimeSeconds += item.DurationSeconds
		resp.Items = append(resp.Items, item)
	}

	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		next.ServeHTTP(w, r)
	})
}

func (s *Server) recoverer(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if rec := recover(); rec != nil {
				s.log.Error("pânico durante a requisição",
					"err", rec,
					"metodo", r.Method,
					"rota", r.URL.Path,
					"stack", string(debug.Stack()))
				writeError(w, http.StatusInternalServerError, "erro interno")
			}
		}()
		next.ServeHTTP(w, r)
	})
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	// O cabeçalho já foi enviado neste ponto; não há como recuperar a resposta.
	_ = json.NewEncoder(w).Encode(payload)
}

func writeError(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, map[string]string{"error": message})
}
