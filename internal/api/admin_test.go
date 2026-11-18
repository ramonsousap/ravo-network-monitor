package api

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
)

// adminClient mantém o cookie de sessão e o token CSRF obtidos no login.
type adminClient struct {
	server *Server
	cookie *http.Cookie
	csrf   string
}

// loginAdmin autentica o administrador de teste e devolve o cliente da sessão.
func loginAdmin(t *testing.T, s *Server) *adminClient {
	t.Helper()

	body := strings.NewReader(`{"username":"` + testAdminUser + `","password":"` + testAdminPassword + `"}`)
	req := httptest.NewRequest(http.MethodPost, "/api/admin/login", body)
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("login: status = %d, esperado 200 (%s)", rec.Code, rec.Body.String())
	}

	var session adminSessionView
	if err := json.Unmarshal(rec.Body.Bytes(), &session); err != nil {
		t.Fatalf("login: resposta inválida: %v", err)
	}
	if session.CSRFToken == "" {
		t.Fatal("login: token CSRF ausente")
	}

	var cookie *http.Cookie
	for _, c := range rec.Result().Cookies() {
		if c.Name == adminCookieName {
			cookie = c
		}
	}
	if cookie == nil || cookie.Value == "" {
		t.Fatal("login: cookie de sessão ausente")
	}
	if !cookie.HttpOnly {
		t.Fatal("login: o cookie de sessão deve ser HttpOnly")
	}

	return &adminClient{server: s, cookie: cookie, csrf: session.CSRFToken}
}

// do executa uma requisição autenticada; withCSRF acrescenta o token CSRF.
func (c *adminClient) do(t *testing.T, method, target string, body any, withCSRF bool) *httptest.ResponseRecorder {
	t.Helper()

	var reader io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("codificando corpo: %v", err)
		}
		reader = bytes.NewReader(data)
	}

	req := httptest.NewRequest(method, target, reader)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.AddCookie(c.cookie)
	if withCSRF {
		req.Header.Set(csrfHeaderName, c.csrf)
	}

	rec := httptest.NewRecorder()
	c.server.Handler().ServeHTTP(rec, req)
	return rec
}

func TestAdminRoutesRequireAuthentication(t *testing.T) {
	s, _ := newTestServer(t)

	for _, target := range []string{
		"/api/admin/session",
		"/api/admin/settings",
		"/api/admin/targets",
	} {
		rec := doRequest(t, s, target)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("%s: status = %d, esperado 401", target, rec.Code)
		}
	}
}

func TestAdminLoginRejectsInvalidPassword(t *testing.T) {
	s, _ := newTestServer(t)

	body := strings.NewReader(`{"username":"` + testAdminUser + `","password":"senha-errada-123"}`)
	req := httptest.NewRequest(http.MethodPost, "/api/admin/login", body)
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)

	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, esperado 401 (%s)", rec.Code, rec.Body.String())
	}
	if len(rec.Result().Cookies()) != 0 {
		t.Fatal("credenciais inválidas não devem abrir sessão")
	}
}

func TestAdminSessionAfterLogin(t *testing.T) {
	s, _ := newTestServer(t)
	client := loginAdmin(t, s)

	rec := client.do(t, http.MethodGet, "/api/admin/session", nil, false)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, esperado 200 (%s)", rec.Code, rec.Body.String())
	}

	var session adminSessionView
	if err := json.Unmarshal(rec.Body.Bytes(), &session); err != nil {
		t.Fatalf("resposta inválida: %v", err)
	}
	if session.Username != testAdminUser {
		t.Fatalf("usuário = %q, esperado %q", session.Username, testAdminUser)
	}
	if session.CSRFToken != client.csrf {
		t.Fatal("o token CSRF da sessão não corresponde ao devolvido no login")
	}
}

func TestAdminWritesRequireCSRF(t *testing.T) {
	s, _ := newTestServer(t)
	client := loginAdmin(t, s)

	rec := client.do(t, http.MethodPut, "/api/admin/settings", client.settingsPayload(), false)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("status = %d, esperado 403 (%s)", rec.Code, rec.Body.String())
	}
}

// settingsPayload devolve uma configuração editável válida.
func (c *adminClient) settingsPayload() map[string]any {
	return map[string]any{
		"company_name":       "RAVO TESTE",
		"portal_name":        "PORTAL TESTE",
		"timezone":           "America/Sao_Paulo",
		"ping_interval":      "1s",
		"ping_timeout":       "800ms",
		"raw_retention":      "1h",
		"incident_retention": "720h",
		"thresholds": map[string]any{
			"latency_ms":   map[string]any{"excellent": 30.0, "good": 80.0, "unstable": 150.0},
			"jitter_ms":    map[string]any{"excellent": 5.0, "good": 20.0, "unstable": 50.0},
			"loss_percent": map[string]any{"excellent": 0.0, "good": 1.0, "unstable": 5.0},
		},
		"quality": map[string]any{
			"window":        "45s",
			"min_samples":   8,
			"degrade_after": "15s",
			"recover_after": "45s",
		},
		"incident_policy": map[string]any{
			"confirm_failures":  3,
			"wan_quorum":        2,
			"recover_successes": 2,
		},
		"dashboard": map[string]any{"refresh_cards": "3s", "refresh_charts": "15s"},
	}
}

func TestAdminUpdateSettings(t *testing.T) {
	s, _ := newTestServer(t)
	client := loginAdmin(t, s)

	rec := client.do(t, http.MethodPut, "/api/admin/settings", client.settingsPayload(), true)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, esperado 200 (%s)", rec.Code, rec.Body.String())
	}

	rec = client.do(t, http.MethodGet, "/api/admin/settings", nil, false)
	if rec.Code != http.StatusOK {
		t.Fatalf("leitura: status = %d, esperado 200", rec.Code)
	}

	var resp adminSettingsResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("resposta inválida: %v", err)
	}
	if resp.Settings.CompanyName != "RAVO TESTE" {
		t.Fatalf("company_name = %q, esperado %q", resp.Settings.CompanyName, "RAVO TESTE")
	}
	if got := resp.Settings.PingTimeout.Std().String(); got != "800ms" {
		t.Fatalf("ping_timeout = %q, esperado 800ms", got)
	}
	if got := resp.Settings.Quality.Window.Std().String(); got != "45s" {
		t.Fatalf("quality.window = %q, esperado 45s", got)
	}
	if got := resp.Settings.Quality.MinSamples; got != 8 {
		t.Fatalf("quality.min_samples = %d, esperado 8", got)
	}
	// A configuração em execução também deve refletir a alteração.
	if got := s.store.Config().PortalName; got != "PORTAL TESTE" {
		t.Fatalf("portal_name em execução = %q, esperado %q", got, "PORTAL TESTE")
	}
}

func TestAdminUpdateSettingsRejectsInvalid(t *testing.T) {
	s, _ := newTestServer(t)
	client := loginAdmin(t, s)

	payload := client.settingsPayload()
	payload["ping_timeout"] = "5s" // maior que ping_interval

	rec := client.do(t, http.MethodPut, "/api/admin/settings", payload, true)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, esperado 400 (%s)", rec.Code, rec.Body.String())
	}
}

func TestAdminTargetCRUD(t *testing.T) {
	s, _ := newTestServer(t)
	client := loginAdmin(t, s)

	// Cadastro.
	create := client.do(t, http.MethodPost, "/api/admin/targets", map[string]any{
		"name":    "OpenDNS",
		"address": "208.67.222.222",
		"kind":    "external",
	}, true)
	if create.Code != http.StatusCreated {
		t.Fatalf("cadastro: status = %d, esperado 201 (%s)", create.Code, create.Body.String())
	}

	var list adminTargetsResponse
	if err := json.Unmarshal(create.Body.Bytes(), &list); err != nil {
		t.Fatalf("cadastro: resposta inválida: %v", err)
	}
	if !hasTarget(list.Targets, "OpenDNS") {
		t.Fatal("o destino cadastrado não aparece na listagem")
	}

	// Endereço inválido deve ser recusado.
	invalid := client.do(t, http.MethodPost, "/api/admin/targets", map[string]any{
		"name":    "Invalido",
		"address": "nao-e-ip",
		"kind":    "external",
	}, true)
	if invalid.Code != http.StatusBadRequest {
		t.Fatalf("endereço inválido: status = %d, esperado 400", invalid.Code)
	}

	// Nome duplicado deve ser recusado.
	duplicated := client.do(t, http.MethodPost, "/api/admin/targets", map[string]any{
		"name":    "OpenDNS",
		"address": "208.67.220.220",
		"kind":    "external",
	}, true)
	if duplicated.Code != http.StatusBadRequest {
		t.Fatalf("nome duplicado: status = %d, esperado 400", duplicated.Code)
	}

	// Edição.
	id := strconv.FormatInt(targetID(t, list.Targets, "OpenDNS"), 10)
	update := client.do(t, http.MethodPut, "/api/admin/targets/"+id, map[string]any{
		"name":    "OpenDNS",
		"address": "208.67.220.220",
		"kind":    "external",
	}, true)
	if update.Code != http.StatusOK {
		t.Fatalf("edição: status = %d, esperado 200 (%s)", update.Code, update.Body.String())
	}
	if err := json.Unmarshal(update.Body.Bytes(), &list); err != nil {
		t.Fatalf("edição: resposta inválida: %v", err)
	}
	if addr := targetAddress(list.Targets, "OpenDNS"); addr != "208.67.220.220" {
		t.Fatalf("endereço após edição = %q, esperado 208.67.220.220", addr)
	}

	// Remoção.
	remove := client.do(t, http.MethodDelete, "/api/admin/targets/"+id, nil, true)
	if remove.Code != http.StatusOK {
		t.Fatalf("remoção: status = %d, esperado 200 (%s)", remove.Code, remove.Body.String())
	}
	if err := json.Unmarshal(remove.Body.Bytes(), &list); err != nil {
		t.Fatalf("remoção: resposta inválida: %v", err)
	}
	if hasTarget(list.Targets, "OpenDNS") {
		t.Fatal("o destino removido ainda aparece na listagem")
	}

	// Remover um destino inexistente devolve 404.
	missing := client.do(t, http.MethodDelete, "/api/admin/targets/"+id, nil, true)
	if missing.Code != http.StatusNotFound {
		t.Fatalf("remoção inexistente: status = %d, esperado 404", missing.Code)
	}
}

func TestAdminCannotRemoveLastExternalTarget(t *testing.T) {
	s, _ := newTestServer(t)
	client := loginAdmin(t, s)

	rec := client.do(t, http.MethodGet, "/api/admin/settings", nil, false)
	var resp adminSettingsResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("resposta inválida: %v", err)
	}

	var ids []int64
	for _, target := range resp.Targets {
		if target.Kind == "external" {
			ids = append(ids, target.ID)
		}
	}
	if len(ids) < 2 {
		t.Fatalf("o teste exige ao menos dois destinos externos, obtido %d", len(ids))
	}

	for i, id := range ids {
		rec := client.do(t, http.MethodDelete, "/api/admin/targets/"+strconv.FormatInt(id, 10), nil, true)
		if i == len(ids)-1 {
			// O último destino externo não pode ser removido: sem ele não há
			// como avaliar a qualidade da WAN.
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("remoção do último externo: status = %d, esperado 400 (%s)", rec.Code, rec.Body.String())
			}
			continue
		}
		if rec.Code != http.StatusOK {
			t.Fatalf("remoção do externo %d: status = %d, esperado 200 (%s)", id, rec.Code, rec.Body.String())
		}
	}
}

func TestAdminPasswordChange(t *testing.T) {
	s, _ := newTestServer(t)
	client := loginAdmin(t, s)

	// Senha atual incorreta.
	rec := client.do(t, http.MethodPost, "/api/admin/password", map[string]any{
		"current_password": "senha-errada-123",
		"new_password":     "outra-senha-boa-456",
	}, true)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("senha atual incorreta: status = %d, esperado 400 (%s)", rec.Code, rec.Body.String())
	}

	// Nova senha curta.
	rec = client.do(t, http.MethodPost, "/api/admin/password", map[string]any{
		"current_password": testAdminPassword,
		"new_password":     "curta",
	}, true)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("senha curta: status = %d, esperado 400 (%s)", rec.Code, rec.Body.String())
	}

	// Troca válida.
	rec = client.do(t, http.MethodPost, "/api/admin/password", map[string]any{
		"current_password": testAdminPassword,
		"new_password":     "outra-senha-boa-456",
	}, true)
	if rec.Code != http.StatusOK {
		t.Fatalf("troca: status = %d, esperado 200 (%s)", rec.Code, rec.Body.String())
	}
}

func TestAdminPageIsServed(t *testing.T) {
	s, _ := newTestServer(t)

	for _, path := range []string{"/admin", "/admin/"} {
		rec := doRequest(t, s, path)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s: status = %d, esperado 200", path, rec.Code)
		}
		if ct := rec.Header().Get("Content-Type"); !strings.Contains(ct, "text/html") {
			t.Fatalf("%s: content-type = %q, esperado text/html", path, ct)
		}
		if !strings.Contains(rec.Body.String(), "Acesso administrativo") {
			t.Fatalf("%s: HTML não contém o formulário de acesso", path)
		}
	}

	rec := doRequest(t, s, "/admin.js")
	if rec.Code != http.StatusOK {
		t.Fatalf("/admin.js: status = %d, esperado 200", rec.Code)
	}
}

func hasTarget(targets []adminTargetView, name string) bool {
	for _, t := range targets {
		if t.Name == name {
			return true
		}
	}
	return false
}

func targetID(t *testing.T, targets []adminTargetView, name string) int64 {
	t.Helper()
	for _, target := range targets {
		if target.Name == name {
			return target.ID
		}
	}
	t.Fatalf("destino %q não encontrado", name)
	return 0
}

func targetAddress(targets []adminTargetView, name string) string {
	for _, target := range targets {
		if target.Name == name {
			return target.Address
		}
	}
	return ""
}
