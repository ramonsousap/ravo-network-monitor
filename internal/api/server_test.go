package api

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"ravo-monitor/internal/auth"
	"ravo-monitor/internal/config"
	"ravo-monitor/internal/database"
	"ravo-monitor/internal/metrics"
	"ravo-monitor/internal/monitor"
	"ravo-monitor/internal/settings"
	"ravo-monitor/internal/status"
	"ravo-monitor/internal/waninfo"
)

// testAdminUser e testAdminPassword identificam o administrador usado nos testes.
const (
	testAdminUser     = "admin"
	testAdminPassword = "senha-de-teste-123"
)

type fakeSnapshotter struct{ snap monitor.Snapshot }

func (f fakeSnapshotter) Snapshot() monitor.Snapshot { return f.snap }

// fakeWANOrigin simula a identificação da saída usada nos testes.
type fakeWANOrigin struct {
	snap      waninfo.Snapshot
	err       error
	remaining time.Duration
}

func (f fakeWANOrigin) Snapshot() waninfo.Snapshot { return f.snap }

func (f fakeWANOrigin) Refresh(context.Context) (time.Duration, error) {
	return f.remaining, f.err
}

func newTestServer(t *testing.T) (*Server, *database.DB) {
	t.Helper()
	return newTestServerWithOrigin(t, fakeWANOrigin{snap: waninfo.Snapshot{
		IP:        "203.0.113.10",
		ISP:       "Claro",
		ASN:       12345,
		Available: true,
	}})
}

func newTestServerWithOrigin(t *testing.T, origin WANOrigin) (*Server, *database.DB) {
	t.Helper()

	cfg := config.Default()
	cfg.DatabasePath = filepath.Join(t.TempDir(), "api.db")

	db, err := database.Open(cfg.DatabasePath)
	if err != nil {
		t.Fatalf("abrindo banco de teste: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))

	store, err := settings.New(context.Background(), cfg, db, logger)
	if err != nil {
		t.Fatalf("criando repositório de configuração: %v", err)
	}

	authSvc := auth.New(db, logger)
	if _, err := authSvc.EnsureAdmin(context.Background(), testAdminUser, testAdminPassword); err != nil {
		t.Fatalf("criando administrador de teste: %v", err)
	}

	summary := metrics.Summary{Sent: 3, Received: 3, HasData: true, AvgMs: 12.5, MinMs: 10, MaxMs: 15}
	snapshot := monitor.Snapshot{
		Now:               time.Now(),
		External:          summary,
		QualityWindow:     summary,
		QualityWindowSecs: 60,
		Stable: status.Quality{
			Latency: status.LevelExcellent,
			Jitter:  status.LevelExcellent,
			Loss:    status.LevelExcellent,
			Overall: status.LevelExcellent,
		},
		Targets: []monitor.TargetView{
			{Name: "Cloudflare", Address: "1.1.1.1", Kind: config.KindExternal, Online: true, LastRTTMs: 12.5},
		},
	}

	return New(store, fakeSnapshotter{snap: snapshot}, nil, origin, db, authSvc, logger), db
}

func doRequest(t *testing.T, s *Server, target string) *httptest.ResponseRecorder {
	t.Helper()
	return doRequestMethod(t, s, http.MethodGet, target)
}

func doRequestMethod(t *testing.T, s *Server, method, target string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, target, nil)
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	return rec
}

func TestHealth(t *testing.T) {
	s, _ := newTestServer(t)

	rec := doRequest(t, s, "/api/health")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, esperado 200", rec.Code)
	}
}

func TestCurrentMetrics(t *testing.T) {
	s, _ := newTestServer(t)

	rec := doRequest(t, s, "/api/metrics/current")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, esperado 200", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "Cloudflare") {
		t.Fatalf("resposta não contém o destino esperado: %s", rec.Body.String())
	}

	var got monitor.Snapshot
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("resposta não é JSON válido: %v", err)
	}
	if !got.External.HasData || got.External.AvgMs != 12.5 {
		t.Fatalf("resumo externo incorreto: %+v", got.External)
	}
}

func TestHistoryWithData(t *testing.T) {
	s, db := newTestServer(t)

	now := time.Now()
	items := []database.Measurement{
		{Target: "Cloudflare", TS: now.Add(-40 * time.Second), RTT: 10 * time.Millisecond, Success: true},
		{Target: "Cloudflare", TS: now.Add(-30 * time.Second), RTT: 0, Success: false},
		{Target: "Cloudflare", TS: now.Add(-20 * time.Second), RTT: 20 * time.Millisecond, Success: true},
	}
	if err := db.InsertBatch(context.Background(), items); err != nil {
		t.Fatalf("inserindo medições: %v", err)
	}

	rec := doRequest(t, s, "/api/metrics/history?range=1h&target=Cloudflare")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, esperado 200", rec.Code)
	}

	var resp historyResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("resposta não é JSON válido: %v", err)
	}
	if resp.Target != "Cloudflare" || resp.Range != "1h" {
		t.Fatalf("metadados incorretos: %+v", resp)
	}
	if len(resp.Points) == 0 {
		t.Fatal("esperado ao menos um ponto de histórico")
	}
	var total int
	for _, p := range resp.Points {
		total += p.Samples
	}
	if total != 3 {
		t.Fatalf("total de amostras = %d, esperado 3", total)
	}
}

func TestHistoryValidation(t *testing.T) {
	s, _ := newTestServer(t)

	cases := map[string]string{
		"intervalo inválido":  "/api/metrics/history?range=abc&target=Cloudflare",
		"destino inexistente": "/api/metrics/history?range=1h&target=NaoExiste",
	}
	for name, target := range cases {
		t.Run(name, func(t *testing.T) {
			rec := doRequest(t, s, target)
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, esperado 400", rec.Code)
			}
		})
	}
}

func TestHistoryAggregatesExternalTargets(t *testing.T) {
	s, db := newTestServer(t)

	now := time.Now()
	items := []database.Measurement{
		{Target: "Cloudflare", TS: now.Add(-30 * time.Second), RTT: 10 * time.Millisecond, Success: true},
		{Target: "Google", TS: now.Add(-30 * time.Second), RTT: 20 * time.Millisecond, Success: true},
		{Target: "Google", TS: now.Add(-20 * time.Second), RTT: 0, Success: false},
		// O gateway não deve entrar no agregado da WAN.
		{Target: "Gateway", TS: now.Add(-20 * time.Second), RTT: time.Millisecond, Success: true},
	}
	if err := db.InsertBatch(context.Background(), items); err != nil {
		t.Fatalf("inserindo medições: %v", err)
	}

	rec := doRequest(t, s, "/api/metrics/history?range=1h")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, esperado 200", rec.Code)
	}

	var resp historyResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("resposta não é JSON válido: %v", err)
	}
	if resp.Target != "external" {
		t.Fatalf("target = %q, esperado \"external\"", resp.Target)
	}

	var total int
	for _, p := range resp.Points {
		total += p.Samples
	}
	if total != 3 {
		t.Fatalf("total de amostras no agregado = %d, esperado 3", total)
	}
}

func TestCurrentResponseEnriched(t *testing.T) {
	s, _ := newTestServer(t)

	rec := doRequest(t, s, "/api/metrics/current")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, esperado 200", rec.Code)
	}

	var resp currentResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("resposta não é JSON válido: %v", err)
	}
	if resp.State == "" {
		t.Fatal("estado geral ausente")
	}
	if resp.Quality.Overall == "" {
		t.Fatal("classificação de qualidade ausente")
	}
	if resp.Company == "" || resp.Portal == "" {
		t.Fatalf("identificação ausente: company=%q portal=%q", resp.Company, resp.Portal)
	}
	if !resp.WANOrigin.Available || resp.WANOrigin.IP != "203.0.113.10" || resp.WANOrigin.ISP != "Claro" {
		t.Fatalf("origem WAN ausente ou incorreta: %+v", resp.WANOrigin)
	}
	if resp.Dashboard.RefreshCardsMs <= 0 {
		t.Fatalf("intervalo de atualização dos cards inválido: %d", resp.Dashboard.RefreshCardsMs)
	}
}

func TestWANOriginRefreshEndpoint(t *testing.T) {
	s, _ := newTestServer(t)

	rec := doRequestMethod(t, s, http.MethodPost, "/api/wan-origin/refresh")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, esperado 200", rec.Code)
	}

	var got waninfo.Snapshot
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("resposta não é JSON válido: %v", err)
	}
	if !got.Available || got.ISP != "Claro" {
		t.Fatalf("identificação incorreta: %+v", got)
	}
}

func TestWANOriginRefreshRespectsCooldown(t *testing.T) {
	s, _ := newTestServerWithOrigin(t, fakeWANOrigin{
		snap:      waninfo.Snapshot{IP: "203.0.113.10", ISP: "Claro", Available: true},
		err:       waninfo.ErrRefreshCooldown,
		remaining: 12 * time.Second,
	})

	rec := doRequestMethod(t, s, http.MethodPost, "/api/wan-origin/refresh")
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("status = %d, esperado 429", rec.Code)
	}
	if got := rec.Header().Get("Retry-After"); got != "12" {
		t.Fatalf("Retry-After = %q, esperado \"12\"", got)
	}

	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("resposta não é JSON válido: %v", err)
	}
	if seconds, ok := body["retry_after_seconds"].(float64); !ok || int(seconds) != 12 {
		t.Fatalf("retry_after_seconds inesperado: %v", body["retry_after_seconds"])
	}
}

func TestDashboardIsServed(t *testing.T) {
	s, _ := newTestServer(t)

	rec := doRequest(t, s, "/")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, esperado 200", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.Contains(ct, "text/html") {
		t.Fatalf("content-type = %q, esperado text/html", ct)
	}
	if !strings.Contains(rec.Body.String(), "RAVO NETWORK MONITOR") {
		t.Fatal("HTML do dashboard não contém o título esperado")
	}

	for _, asset := range []string{"/styles.css", "/app.js"} {
		rec := doRequest(t, s, asset)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s: status = %d, esperado 200", asset, rec.Code)
		}
	}
}

func TestIncidentsEndpoint(t *testing.T) {
	s, db := newTestServer(t)
	ctx := context.Background()

	started := time.Now().Add(-10 * time.Minute)
	id, err := db.OpenIncident(ctx, "wan", started)
	if err != nil {
		t.Fatalf("aberto incidente: %v", err)
	}
	if err := db.CloseIncident(ctx, id, started.Add(30*time.Second)); err != nil {
		t.Fatalf("encerrando incidente: %v", err)
	}

	rec := doRequest(t, s, "/api/incidents?range=1h")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, esperado 200", rec.Code)
	}

	var resp incidentsResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("resposta não é JSON válido: %v", err)
	}
	if resp.Count != 1 || len(resp.Items) != 1 {
		t.Fatalf("esperado 1 incidente, obtido count=%d items=%d", resp.Count, len(resp.Items))
	}
	if got := resp.Items[0].DurationSeconds; got != 30 {
		t.Fatalf("duração = %v, esperado 30", got)
	}
	if resp.Items[0].Ongoing {
		t.Fatal("incidente não deveria estar em andamento")
	}
}
