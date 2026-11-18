package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"ravo-monitor/internal/auth"
	"ravo-monitor/internal/config"
	"ravo-monitor/internal/database"
)

const (
	// adminCookieName é o cookie que carrega o token da sessão administrativa.
	adminCookieName = "ravo_admin"
	// csrfHeaderName é o cabeçalho com o token CSRF da sessão.
	csrfHeaderName = "X-CSRF-Token"
	// adminBodyLimit limita o tamanho dos corpos aceitos pela área administrativa.
	adminBodyLimit = 64 << 10
)

// sessionContextKey identifica a sessão autenticada no contexto da requisição.
type sessionContextKey struct{}

// adminSessionView é a sessão entregue ao navegador.
type adminSessionView struct {
	Username  string    `json:"username"`
	CSRFToken string    `json:"csrf_token"`
	ExpiresAt time.Time `json:"expires_at"`
}

// adminTargetView é um destino no formato exposto à área administrativa.
type adminTargetView struct {
	ID      int64  `json:"id"`
	Name    string `json:"name"`
	Address string `json:"address"`
	Kind    string `json:"kind"`
}

// adminSettingsResponse reúne os parâmetros editáveis e os destinos.
type adminSettingsResponse struct {
	Settings config.Editable   `json:"settings"`
	Targets  []adminTargetView `json:"targets"`
}

// adminTargetsResponse é devolvida por toda operação sobre destinos.
type adminTargetsResponse struct {
	Targets []adminTargetView `json:"targets"`
}

// registerAdminRoutes registra as rotas da área administrativa.
//
// O login é a única rota pública; todas as demais exigem sessão válida e, nas
// requisições que alteram estado, o token CSRF da sessão.
func (s *Server) registerAdminRoutes() {
	s.mux.HandleFunc("POST /api/admin/login", s.handleAdminLogin)

	s.mux.HandleFunc("POST /api/admin/logout", s.requireAdmin(s.handleAdminLogout))
	s.mux.HandleFunc("GET /api/admin/session", s.requireAdmin(s.handleAdminSession))
	s.mux.HandleFunc("POST /api/admin/password", s.requireAdmin(s.handleAdminPassword))

	s.mux.HandleFunc("GET /api/admin/settings", s.requireAdmin(s.handleAdminGetSettings))
	s.mux.HandleFunc("PUT /api/admin/settings", s.requireAdmin(s.handleAdminUpdateSettings))

	s.mux.HandleFunc("GET /api/admin/targets", s.requireAdmin(s.handleAdminListTargets))
	s.mux.HandleFunc("POST /api/admin/targets", s.requireAdmin(s.handleAdminCreateTarget))
	s.mux.HandleFunc("PUT /api/admin/targets/{id}", s.requireAdmin(s.handleAdminUpdateTarget))
	s.mux.HandleFunc("DELETE /api/admin/targets/{id}", s.requireAdmin(s.handleAdminDeleteTarget))

	s.mux.HandleFunc("GET /api/admin/services", s.requireAdmin(s.handleAdminListServices))
	s.mux.HandleFunc("POST /api/admin/services", s.requireAdmin(s.handleAdminCreateService))
	s.mux.HandleFunc("PUT /api/admin/services/{id}", s.requireAdmin(s.handleAdminUpdateService))
	s.mux.HandleFunc("DELETE /api/admin/services/{id}", s.requireAdmin(s.handleAdminDeleteService))
}

// requireAdmin exige uma sessão administrativa válida.
func (s *Server) requireAdmin(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		cookie, err := r.Cookie(adminCookieName)
		if err != nil || cookie.Value == "" {
			writeError(w, http.StatusUnauthorized, "autenticação necessária")
			return
		}

		session, err := s.auth.Authenticate(r.Context(), cookie.Value)
		if err != nil {
			if errors.Is(err, auth.ErrUnauthorized) {
				s.clearAdminCookie(w)
				writeError(w, http.StatusUnauthorized, "sessão inválida ou expirada")
				return
			}
			s.log.Error("falha ao validar a sessão administrativa", "err", err)
			writeError(w, http.StatusInternalServerError, "falha ao validar a sessão")
			return
		}

		if altersState(r.Method) && !session.CheckCSRF(r.Header.Get(csrfHeaderName)) {
			writeError(w, http.StatusForbidden, "token CSRF ausente ou inválido")
			return
		}

		next(w, r.WithContext(context.WithValue(r.Context(), sessionContextKey{}, session)))
	}
}

// handleAdminLogin valida as credenciais e abre uma sessão.
func (s *Server) handleAdminLogin(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}

	token, session, err := s.auth.Login(r.Context(), req.Username, req.Password)
	if err != nil {
		switch {
		case errors.Is(err, auth.ErrInvalidCredentials):
			writeError(w, http.StatusUnauthorized, "usuário ou senha inválidos")
		case errors.Is(err, auth.ErrTooManyAttempts):
			writeError(w, http.StatusTooManyRequests, err.Error())
		default:
			s.log.Error("falha no login administrativo", "err", err)
			writeError(w, http.StatusInternalServerError, "falha ao autenticar")
		}
		return
	}

	s.setAdminCookie(w, token)
	writeJSON(w, http.StatusOK, sessionView(session))
}

// handleAdminSession devolve a sessão corrente.
func (s *Server) handleAdminSession(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, sessionView(sessionFrom(r)))
}

// handleAdminLogout encerra a sessão corrente.
func (s *Server) handleAdminLogout(w http.ResponseWriter, r *http.Request) {
	if cookie, err := r.Cookie(adminCookieName); err == nil && cookie.Value != "" {
		if err := s.auth.Logout(r.Context(), cookie.Value); err != nil {
			s.log.Warn("falha ao encerrar a sessão administrativa", "err", err)
		}
	}
	s.clearAdminCookie(w)
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// handleAdminPassword troca a senha do administrador autenticado.
func (s *Server) handleAdminPassword(w http.ResponseWriter, r *http.Request) {
	var req struct {
		CurrentPassword string `json:"current_password"`
		NewPassword     string `json:"new_password"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}

	session := sessionFrom(r)
	if session == nil {
		writeError(w, http.StatusUnauthorized, "autenticação necessária")
		return
	}
	// A sessão corrente permanece válida após a troca para não derrubar quem
	// acabou de alterar a senha; as demais sessões do usuário são encerradas.
	keep := ""
	if cookie, err := r.Cookie(adminCookieName); err == nil {
		keep = auth.HashToken(cookie.Value)
	}
	err := s.auth.ChangePassword(r.Context(), session.Username, req.CurrentPassword, req.NewPassword, keep)
	switch {
	case err == nil:
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	case errors.Is(err, auth.ErrInvalidCredentials):
		writeError(w, http.StatusBadRequest, "a senha atual está incorreta")
	case errors.Is(err, auth.ErrNotFound):
		writeError(w, http.StatusNotFound, "usuário administrativo não encontrado")
	default:
		writeError(w, http.StatusBadRequest, err.Error())
	}
}

// handleAdminGetSettings devolve os parâmetros editáveis e os destinos.
func (s *Server) handleAdminGetSettings(w http.ResponseWriter, r *http.Request) {
	rows, err := s.store.StoredTargets(r.Context())
	if err != nil {
		s.log.Error("falha ao listar destinos", "err", err)
		writeError(w, http.StatusInternalServerError, "falha ao consultar os destinos")
		return
	}
	writeJSON(w, http.StatusOK, adminSettingsResponse{
		Settings: s.store.Config().Editable(),
		Targets:  targetViews(rows),
	})
}

// handleAdminUpdateSettings aplica os parâmetros editáveis em execução.
func (s *Server) handleAdminUpdateSettings(w http.ResponseWriter, r *http.Request) {
	var e config.Editable
	if !decodeJSON(w, r, &e) {
		return
	}
	if err := s.store.UpdateSettings(r.Context(), e); err != nil {
		s.log.Warn("configuração rejeitada", "err", err)
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// handleAdminListTargets lista os destinos cadastrados.
func (s *Server) handleAdminListTargets(w http.ResponseWriter, r *http.Request) {
	s.respondTargets(w, r, http.StatusOK)
}

// handleAdminCreateTarget cadastra um destino.
func (s *Server) handleAdminCreateTarget(w http.ResponseWriter, r *http.Request) {
	req, ok := decodeTarget(w, r)
	if !ok {
		return
	}
	kind, err := parseKind(req.Kind)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if _, err := s.store.AddTarget(r.Context(), req.Name, req.Address, kind); err != nil {
		writeError(w, statusFor(err), err.Error())
		return
	}
	s.respondTargets(w, r, http.StatusCreated)
}

// handleAdminUpdateTarget substitui os dados de um destino existente.
func (s *Server) handleAdminUpdateTarget(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	req, ok := decodeTarget(w, r)
	if !ok {
		return
	}
	kind, err := parseKind(req.Kind)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := s.store.UpdateTarget(r.Context(), id, req.Name, req.Address, kind); err != nil {
		writeError(w, statusFor(err), err.Error())
		return
	}
	s.respondTargets(w, r, http.StatusOK)
}

// handleAdminDeleteTarget remove um destino.
func (s *Server) handleAdminDeleteTarget(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := s.store.DeleteTarget(r.Context(), id); err != nil {
		writeError(w, statusFor(err), err.Error())
		return
	}
	s.respondTargets(w, r, http.StatusOK)
}

// targetRequest é o corpo aceito ao cadastrar ou editar um destino.
type targetRequest struct {
	Name    string `json:"name"`
	Address string `json:"address"`
	Kind    string `json:"kind"`
}

// decodeTarget lê e valida a estrutura do corpo de uma operação sobre destino.
func decodeTarget(w http.ResponseWriter, r *http.Request) (targetRequest, bool) {
	var req targetRequest
	if !decodeJSON(w, r, &req) {
		return req, false
	}
	if strings.TrimSpace(req.Name) == "" || strings.TrimSpace(req.Address) == "" {
		writeError(w, http.StatusBadRequest, "nome e endereço do destino são obrigatórios")
		return req, false
	}
	return req, true
}

// respondTargets devolve a lista atualizada de destinos.
func (s *Server) respondTargets(w http.ResponseWriter, r *http.Request, status int) {
	rows, err := s.store.StoredTargets(r.Context())
	if err != nil {
		s.log.Error("falha ao listar destinos", "err", err)
		writeError(w, http.StatusInternalServerError, "falha ao consultar os destinos")
		return
	}
	writeJSON(w, status, adminTargetsResponse{Targets: targetViews(rows)})
}

func targetViews(rows []database.Target) []adminTargetView {
	out := make([]adminTargetView, 0, len(rows))
	for _, row := range rows {
		out = append(out, adminTargetView{
			ID:      row.ID,
			Name:    row.Name,
			Address: row.Address,
			Kind:    row.Kind,
		})
	}
	return out
}

// serviceViews converte serviços persistidos no formato da área administrativa.
func serviceViews(rows []database.Service) []adminServiceView {
	out := make([]adminServiceView, 0, len(rows))
	for _, row := range rows {
		out = append(out, adminServiceView{
			ID:           row.ID,
			Name:         row.Name,
			Target:       row.Target,
			Kind:         row.Kind,
			Interval:     config.Duration(row.Interval),
			Timeout:      config.Duration(row.Timeout),
			ExpectStatus: row.ExpectStatus,
			Enabled:      row.Enabled,
		})
	}
	return out
}

// parseKind converte o tipo informado no papel de um destino.
func parseKind(raw string) (config.TargetKind, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case string(config.KindExternal):
		return config.KindExternal, nil
	case string(config.KindGateway):
		return config.KindGateway, nil
	default:
		return "", errors.New(`tipo de destino inválido: use "external" ou "gateway"`)
	}
}

// statusFor traduz um erro de domínio no código HTTP correspondente.
func statusFor(err error) int {
	if errors.Is(err, database.ErrNotFound) {
		return http.StatusNotFound
	}
	return http.StatusBadRequest
}

// pathID lê o identificador numérico presente na rota.
func pathID(r *http.Request) (int64, error) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id < 1 {
		return 0, errors.New("identificador de destino inválido")
	}
	return id, nil
}

// altersState informa se o método altera o estado do servidor.
func altersState(method string) bool {
	switch method {
	case http.MethodGet, http.MethodHead, http.MethodOptions:
		return false
	}
	return true
}

// sessionFrom recupera a sessão autenticada do contexto da requisição.
func sessionFrom(r *http.Request) *auth.Session {
	session, _ := r.Context().Value(sessionContextKey{}).(*auth.Session)
	return session
}

func sessionView(s *auth.Session) adminSessionView {
	if s == nil {
		return adminSessionView{}
	}
	return adminSessionView{
		Username:  s.Username,
		CSRFToken: s.CSRFToken,
		ExpiresAt: s.ExpiresAt,
	}
}

// setAdminCookie entrega o token da sessão ao navegador.
func (s *Server) setAdminCookie(w http.ResponseWriter, token string) {
	http.SetCookie(w, &http.Cookie{
		Name:     adminCookieName,
		Value:    token,
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteStrictMode,
		MaxAge:   int(auth.SessionTTL.Seconds()),
	})
}

// clearAdminCookie invalida o cookie no navegador.
func (s *Server) clearAdminCookie(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{
		Name:     adminCookieName,
		Value:    "",
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteStrictMode,
		MaxAge:   -1,
	})
}

// decodeJSON lê um único objeto JSON do corpo da requisição.
func decodeJSON(w http.ResponseWriter, r *http.Request, dst any) bool {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, adminBodyLimit))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		writeError(w, http.StatusBadRequest, "corpo da requisição inválido: "+err.Error())
		return false
	}
	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		writeError(w, http.StatusBadRequest, "corpo da requisição deve conter um único objeto JSON")
		return false
	}
	return true
}
