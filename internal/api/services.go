package api

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"ravo-monitor/internal/config"
	"ravo-monitor/internal/metrics"
	"ravo-monitor/internal/monitor"
)

// handleServices devolve o estado atual dos serviços monitorados.
func (s *Server) handleServices(w http.ResponseWriter, _ *http.Request) {
	if s.svc == nil {
		writeJSON(w, http.StatusOK, monitor.ServiceSnapshot{Now: time.Now(), Services: []monitor.ServiceView{}})
		return
	}
	writeJSON(w, http.StatusOK, s.svc.SnapshotServices())
}

// handleServiceHistory devolve o histórico de um serviço em intervalos.
func (s *Server) handleServiceHistory(w http.ResponseWriter, r *http.Request) {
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

	name := strings.TrimSpace(query.Get("service"))
	if name == "" {
		writeError(w, http.StatusBadRequest, "o parâmetro 'service' é obrigatório")
		return
	}
	if !s.serviceExists(cfg, name) {
		writeError(w, http.StatusBadRequest, "serviço desconhecido: "+name)
		return
	}

	to := time.Now()
	from := to.Add(-duration)

	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()

	buckets, err := s.db.ServiceBuckets(ctx, name, from, to, cfg.HistoryMaxPoints)
	if err != nil {
		s.log.Error("falha ao consultar histórico do serviço", "err", err, "servico", name)
		writeError(w, http.StatusInternalServerError, "falha ao consultar o histórico do serviço")
		return
	}

	resp := historyResponse{
		Target: name,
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

// serviceExists informa se o nome corresponde a um serviço cadastrado.
func (s *Server) serviceExists(cfg *config.Config, name string) bool {
	for _, svc := range cfg.Services {
		if svc.Name == name {
			return true
		}
	}
	return false
}

// adminServiceView é um serviço no formato exposto à área administrativa.
type adminServiceView struct {
	ID           int64           `json:"id"`
	Name         string          `json:"name"`
	Target       string          `json:"target"`
	Kind         string          `json:"kind"`
	Interval     config.Duration `json:"interval"`
	Timeout      config.Duration `json:"timeout"`
	ExpectStatus int             `json:"expect_status"`
	Enabled      bool            `json:"enabled"`
}

// adminServicesResponse é devolvida por toda operação sobre serviços.
type adminServicesResponse struct {
	Services []adminServiceView `json:"services"`
}

// serviceRequest é o corpo aceito ao cadastrar ou editar um serviço.
type serviceRequest struct {
	Name         string          `json:"name"`
	Target       string          `json:"target"`
	Kind         string          `json:"kind"`
	Interval     config.Duration `json:"interval"`
	Timeout      config.Duration `json:"timeout"`
	ExpectStatus int             `json:"expect_status"`
	Enabled      bool            `json:"enabled"`
}

// handleAdminListServices lista os serviços cadastrados.
func (s *Server) handleAdminListServices(w http.ResponseWriter, r *http.Request) {
	s.respondServices(w, r, http.StatusOK)
}

// handleAdminCreateService cadastra um serviço.
func (s *Server) handleAdminCreateService(w http.ResponseWriter, r *http.Request) {
	svc, ok := decodeService(w, r)
	if !ok {
		return
	}
	if _, err := s.store.AddService(r.Context(), svc); err != nil {
		writeError(w, statusFor(err), err.Error())
		return
	}
	s.respondServices(w, r, http.StatusCreated)
}

// handleAdminUpdateService substitui os dados de um serviço existente.
func (s *Server) handleAdminUpdateService(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	svc, ok := decodeService(w, r)
	if !ok {
		return
	}
	if err := s.store.UpdateService(r.Context(), id, svc); err != nil {
		writeError(w, statusFor(err), err.Error())
		return
	}
	s.respondServices(w, r, http.StatusOK)
}

// handleAdminDeleteService remove um serviço.
func (s *Server) handleAdminDeleteService(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := s.store.DeleteService(r.Context(), id); err != nil {
		writeError(w, statusFor(err), err.Error())
		return
	}
	s.respondServices(w, r, http.StatusOK)
}

// decodeService lê e valida o corpo de uma operação sobre serviço.
func decodeService(w http.ResponseWriter, r *http.Request) (config.Service, bool) {
	var req serviceRequest
	if !decodeJSON(w, r, &req) {
		return config.Service{}, false
	}
	if strings.TrimSpace(req.Name) == "" || strings.TrimSpace(req.Target) == "" {
		writeError(w, http.StatusBadRequest, "nome e endereço do serviço são obrigatórios")
		return config.Service{}, false
	}
	kind, err := parseServiceKind(req.Kind)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return config.Service{}, false
	}
	return config.Service{
		Name:         req.Name,
		Target:       req.Target,
		Kind:         kind,
		Interval:     req.Interval,
		Timeout:      req.Timeout,
		ExpectStatus: req.ExpectStatus,
		Enabled:      config.Bool(req.Enabled),
	}, true
}

// respondServices devolve a lista atualizada de serviços.
func (s *Server) respondServices(w http.ResponseWriter, r *http.Request, status int) {
	rows, err := s.store.StoredServices(r.Context())
	if err != nil {
		s.log.Error("falha ao listar serviços", "err", err)
		writeError(w, http.StatusInternalServerError, "falha ao consultar os serviços")
		return
	}
	writeJSON(w, status, adminServicesResponse{Services: serviceViews(rows)})
}

// parseServiceKind converte o tipo informado no tipo de verificação.
func parseServiceKind(raw string) (config.ServiceKind, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case string(config.ServiceHTTP):
		return config.ServiceHTTP, nil
	case string(config.ServiceHTTPS):
		return config.ServiceHTTPS, nil
	case string(config.ServiceICMP):
		return config.ServiceICMP, nil
	case string(config.ServiceTCP):
		return config.ServiceTCP, nil
	default:
		return "", errors.New(`tipo de serviço inválido: use "http", "https", "icmp" ou "tcp"`)
	}
}
