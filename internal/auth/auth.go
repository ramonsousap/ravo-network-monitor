// Package auth implementa a autenticação da área administrativa.
//
// As senhas nunca são armazenadas em texto puro: o banco guarda apenas um hash
// PBKDF2-HMAC-SHA256 com salt aleatório por usuário. As sessões são
// identificadas por um token aleatório entregue ao navegador em cookie
// HttpOnly; o banco guarda somente o hash desse token. Cada sessão possui
// também um token CSRF, exigido em toda requisição que altere estado.
package auth

import (
	"context"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"sync"
	"time"

	"ravo-monitor/internal/database"
)

const (
	// SessionTTL é o tempo de validade de uma sessão administrativa.
	SessionTTL = 12 * time.Hour
	// MinPasswordLength é o tamanho mínimo aceito para a senha administrativa.
	MinPasswordLength = 10

	hashScheme     = "pbkdf2-sha256"
	hashIterations = 210_000
	saltBytes      = 16
	keyBytes       = 32
	tokenBytes     = 32

	// maxAttempts é a quantidade de falhas consecutivas que provoca bloqueio.
	maxAttempts = 5
	// lockDuration é o tempo de bloqueio após exceder as tentativas.
	lockDuration = 2 * time.Minute
	// failuresCap limita o tamanho da tabela de tentativas em memória.
	failuresCap = 64
)

var b64 = base64.RawStdEncoding

var (
	// ErrInvalidCredentials indica usuário ou senha incorretos.
	ErrInvalidCredentials = errors.New("usuário ou senha inválidos")
	// ErrUnauthorized indica sessão ausente, inválida ou vencida.
	ErrUnauthorized = errors.New("sessão inválida ou expirada")
	// ErrTooManyAttempts indica bloqueio temporário por tentativas repetidas.
	ErrTooManyAttempts = errors.New("tentativas excessivas; aguarde alguns minutos")
	// ErrNotFound indica que o usuário administrativo não existe.
	ErrNotFound = errors.New("usuário administrativo não encontrado")
)

// Session é uma sessão autenticada, sem o token em claro.
type Session struct {
	Username  string    `json:"username"`
	CSRFToken string    `json:"csrf_token"`
	ExpiresAt time.Time `json:"expires_at"`
}

// CheckCSRF compara o token recebido com o da sessão em tempo constante.
func (s *Session) CheckCSRF(received string) bool {
	return subtle.ConstantTimeCompare([]byte(received), []byte(s.CSRFToken)) == 1
}

// HashToken devolve o hash usado para localizar a sessão no banco.
func HashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// HashPassword gera um hash PBKDF2-HMAC-SHA256 com salt aleatório.
//
// O formato gravado é "pbkdf2-sha256$iterações$salt$hash", o que permite
// elevar o custo do algoritmo no futuro sem invalidar hashes existentes.
func HashPassword(password string) (string, error) {
	salt := make([]byte, saltBytes)
	if _, err := rand.Read(salt); err != nil {
		return "", fmt.Errorf("gerando salt: %w", err)
	}
	key, err := pbkdf2.Key(sha256.New, password, salt, hashIterations, keyBytes)
	if err != nil {
		return "", fmt.Errorf("derivando a chave da senha: %w", err)
	}
	return strings.Join([]string{
		hashScheme,
		strconv.Itoa(hashIterations),
		b64.EncodeToString(salt),
		b64.EncodeToString(key),
	}, "$"), nil
}

// VerifyPassword compara uma senha com o hash armazenado, em tempo constante.
func VerifyPassword(encoded, password string) bool {
	parts := strings.Split(encoded, "$")
	if len(parts) != 4 || parts[0] != hashScheme {
		return false
	}
	iterations, err := strconv.Atoi(parts[1])
	if err != nil || iterations < 1 {
		return false
	}
	salt, err := b64.DecodeString(parts[2])
	if err != nil {
		return false
	}
	want, err := b64.DecodeString(parts[3])
	if err != nil || len(want) == 0 {
		return false
	}
	got, err := pbkdf2.Key(sha256.New, password, salt, iterations, len(want))
	if err != nil {
		return false
	}
	return subtle.ConstantTimeCompare(got, want) == 1
}

// ValidatePassword aplica a política mínima de senha.
func ValidatePassword(username, password string) error {
	if len([]rune(password)) < MinPasswordLength {
		return fmt.Errorf("a senha deve ter pelo menos %d caracteres", MinPasswordLength)
	}
	if strings.EqualFold(strings.TrimSpace(password), strings.TrimSpace(username)) {
		return errors.New("a senha não pode ser igual ao nome de usuário")
	}
	return nil
}

// failureRecord acompanha as tentativas de login de um usuário.
type failureRecord struct {
	count int
	until time.Time
}

// Service concentra as operações de autenticação.
type Service struct {
	db  *database.DB
	log *slog.Logger

	mu       sync.Mutex
	failures map[string]*failureRecord
}

// New cria o serviço de autenticação.
func New(db *database.DB, log *slog.Logger) *Service {
	return &Service{
		db:       db,
		log:      log,
		failures: make(map[string]*failureRecord),
	}
}

// EnsureAdmin cria o usuário administrativo inicial quando ainda não existe
// nenhum cadastro.
//
// Quando a senha não é informada, uma senha aleatória é gerada e devolvida
// para que o operador possa registrá-la; ela deve ser trocada no primeiro
// acesso. Devolve string vazia quando nenhum usuário precisou ser criado.
func (s *Service) EnsureAdmin(ctx context.Context, username, password string) (string, error) {
	username = strings.TrimSpace(username)
	if username == "" {
		username = "admin"
	}

	existing, err := s.db.CountAdminUsers(ctx)
	if err != nil {
		return "", err
	}
	if existing > 0 {
		return "", nil
	}

	generated := ""
	if password == "" {
		password, err = randomPassword()
		if err != nil {
			return "", err
		}
		generated = password
	}
	if err := ValidatePassword(username, password); err != nil {
		return "", err
	}

	hash, err := HashPassword(password)
	if err != nil {
		return "", err
	}
	if err := s.db.CreateAdminUser(ctx, username, hash, time.Now()); err != nil {
		return "", err
	}
	s.log.Info("usuário administrativo inicial criado", "usuario", username)
	return generated, nil
}

// Login valida as credenciais e cria uma sessão nova.
//
// Devolve o token que deve ser entregue ao navegador; ele não é recuperável
// a partir do banco.
func (s *Service) Login(ctx context.Context, username, password string) (string, *Session, error) {
	username = strings.TrimSpace(username)
	if username == "" || password == "" {
		return "", nil, ErrInvalidCredentials
	}
	if s.blocked(username) {
		return "", nil, ErrTooManyAttempts
	}

	user, err := s.db.AdminUser(ctx, username)
	if err != nil {
		return "", nil, err
	}
	if user == nil {
		// Executa a derivação mesmo sem usuário para que o tempo de resposta
		// não revele se o nome informado existe.
		_, _ = pbkdf2.Key(sha256.New, password, []byte("ravo-timing"), hashIterations, keyBytes)
		s.registerFailure(username)
		return "", nil, ErrInvalidCredentials
	}
	if !VerifyPassword(user.PasswordHash, password) {
		s.registerFailure(username)
		return "", nil, ErrInvalidCredentials
	}
	s.clearFailures(username)

	token, err := randomToken()
	if err != nil {
		return "", nil, err
	}
	csrf, err := randomToken()
	if err != nil {
		return "", nil, err
	}

	now := time.Now()
	record := database.AdminSession{
		TokenHash: HashToken(token),
		Username:  user.Username,
		CSRFToken: csrf,
		CreatedAt: now,
		ExpiresAt: now.Add(SessionTTL),
	}
	if err := s.db.CreateSession(ctx, record); err != nil {
		return "", nil, err
	}
	if removed, err := s.db.DeleteExpiredSessions(ctx, now); err != nil {
		s.log.Warn("falha ao limpar sessões vencidas", "err", err)
	} else if removed > 0 {
		s.log.Debug("sessões vencidas removidas", "quantidade", removed)
	}

	s.log.Info("login administrativo", "usuario", user.Username)
	return token, &Session{Username: user.Username, CSRFToken: csrf, ExpiresAt: record.ExpiresAt}, nil
}

// Authenticate valida um token de sessão.
func (s *Service) Authenticate(ctx context.Context, token string) (*Session, error) {
	if strings.TrimSpace(token) == "" {
		return nil, ErrUnauthorized
	}
	stored, err := s.db.Session(ctx, HashToken(token))
	if err != nil {
		return nil, err
	}
	if stored == nil {
		return nil, ErrUnauthorized
	}
	if !time.Now().Before(stored.ExpiresAt) {
		if err := s.db.DeleteSession(ctx, stored.TokenHash); err != nil {
			s.log.Warn("falha ao remover sessão vencida", "err", err)
		}
		return nil, ErrUnauthorized
	}
	return &Session{
		Username:  stored.Username,
		CSRFToken: stored.CSRFToken,
		ExpiresAt: stored.ExpiresAt,
	}, nil
}

// Logout encerra a sessão identificada pelo token.
func (s *Service) Logout(ctx context.Context, token string) error {
	if strings.TrimSpace(token) == "" {
		return nil
	}
	return s.db.DeleteSession(ctx, HashToken(token))
}

// ChangePassword troca a senha de um usuário autenticado.
//
// As demais sessões do usuário são encerradas; a sessão informada em
// keepTokenHash permanece válida para não derrubar quem acabou de trocar.
func (s *Service) ChangePassword(ctx context.Context, username, current, next, keepTokenHash string) error {
	user, err := s.db.AdminUser(ctx, username)
	if err != nil {
		return err
	}
	if user == nil {
		return ErrNotFound
	}
	if !VerifyPassword(user.PasswordHash, current) {
		s.registerFailure(username)
		return ErrInvalidCredentials
	}
	if err := ValidatePassword(username, next); err != nil {
		return err
	}
	hash, err := HashPassword(next)
	if err != nil {
		return err
	}
	if err := s.db.UpdateAdminPassword(ctx, username, hash, time.Now()); err != nil {
		return err
	}
	if err := s.db.DeleteSessionsFor(ctx, username, keepTokenHash); err != nil {
		s.log.Warn("falha ao encerrar outras sessões", "err", err, "usuario", username)
	}
	s.clearFailures(username)
	s.log.Warn("senha administrativa alterada", "usuario", username)
	return nil
}

// blocked informa se o usuário está temporariamente impedido de tentar entrar.
func (s *Service) blocked(username string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()

	rec := s.failures[username]
	if rec == nil || rec.until.IsZero() {
		return false
	}
	if time.Now().After(rec.until) {
		delete(s.failures, username)
		return false
	}
	return true
}

// registerFailure contabiliza uma tentativa malsucedida.
func (s *Service) registerFailure(username string) {
	s.mu.Lock()
	defer s.mu.Unlock()

	rec := s.failures[username]
	if rec == nil {
		rec = &failureRecord{}
		s.failures[username] = rec
	}
	rec.count++
	if rec.count >= maxAttempts {
		rec.count = 0
		rec.until = time.Now().Add(lockDuration)
		s.log.Warn("tentativas de login bloqueadas temporariamente",
			"usuario", username, "duracao", lockDuration.String())
	}
	if len(s.failures) > failuresCap {
		s.pruneFailuresLocked()
	}
}

// clearFailures limpa o histórico de tentativas de um usuário.
func (s *Service) clearFailures(username string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.failures, username)
}

// pruneFailuresLocked descarta registros já expirados. Deve ser chamado com o
// mutex mantido.
func (s *Service) pruneFailuresLocked() {
	now := time.Now()
	for name, rec := range s.failures {
		if rec.until.IsZero() || now.After(rec.until) {
			delete(s.failures, name)
		}
	}
}

// randomToken gera um token aleatório de 256 bits.
func randomToken() (string, error) {
	buf := make([]byte, tokenBytes)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("gerando token: %w", err)
	}
	return b64.EncodeToString(buf), nil
}

// randomPassword gera uma senha inicial legível e aleatória.
func randomPassword() (string, error) {
	buf := make([]byte, 15)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("gerando senha inicial: %w", err)
	}
	return b64.EncodeToString(buf), nil
}
