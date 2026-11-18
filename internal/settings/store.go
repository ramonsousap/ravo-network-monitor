// Package settings mantém a configuração em execução e a sua persistência.
//
// A configuração parte do arquivo JSON, mas a área administrativa pode alterar
// os parâmetros editáveis e a lista de destinos monitorados. As alterações são
// gravadas no banco de dados e aplicadas imediatamente, sem reiniciar o
// serviço.
package settings

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"strings"
	"sync"
	"time"

	"ravo-monitor/internal/config"
	"ravo-monitor/internal/database"
)

// Store guarda a configuração corrente.
//
// Cada alteração produz uma configuração nova: o ponteiro devolvido por Config
// é imutável e pode ser lido por várias goroutines em paralelo.
type Store struct {
	db  *database.DB
	log *slog.Logger

	mu        sync.RWMutex
	cfg       *config.Config
	listeners []func(*config.Config)
}

// New carrega a configuração persistida, usando cfg como ponto de partida.
//
// Na primeira execução, os destinos e os parâmetros editáveis do arquivo de
// configuração são gravados no banco e passam a ser a fonte de verdade.
func New(ctx context.Context, cfg *config.Config, db *database.DB, log *slog.Logger) (*Store, error) {
	s := &Store{cfg: cfg, db: db, log: log}
	if err := s.load(ctx); err != nil {
		return nil, err
	}
	return s, nil
}

// Config devolve a configuração corrente. O ponteiro devolvido é somente
// leitura.
func (s *Store) Config() *config.Config {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.cfg
}

// Subscribe registra um observador chamado a cada alteração da configuração.
func (s *Store) Subscribe(fn func(*config.Config)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.listeners = append(s.listeners, fn)
}

// UpdateSettings valida e aplica os parâmetros editáveis.
func (s *Store) UpdateSettings(ctx context.Context, e config.Editable) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	next := *s.cfg
	if err := next.ApplyEditable(e); err != nil {
		return err
	}
	if err := s.persistLocked(ctx, next.Editable()); err != nil {
		return err
	}
	s.cfg = &next
	s.notifyLocked()
	return nil
}

// StoredTargets devolve os destinos cadastrados, com os identificadores
// usados pela área administrativa.
func (s *Store) StoredTargets(ctx context.Context) ([]database.Target, error) {
	return s.db.Targets(ctx)
}

// AddTarget cadastra um destino e devolve o seu identificador.
func (s *Store) AddTarget(ctx context.Context, name, address string, kind config.TargetKind) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	target := normalizeTarget(name, address, kind)
	candidate := append(append([]config.Target(nil), s.cfg.Targets...), target)
	if err := config.ValidateTargets(candidate); err != nil {
		return 0, err
	}

	id, err := s.db.CreateTarget(ctx, target.Name, target.Address, string(target.Kind), time.Now())
	if err != nil {
		return 0, err
	}
	if err := s.reloadTargetsLocked(ctx); err != nil {
		return 0, err
	}
	return id, nil
}

// UpdateTarget substitui os dados de um destino existente.
func (s *Store) UpdateTarget(ctx context.Context, id int64, name, address string, kind config.TargetKind) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	rows, err := s.db.Targets(ctx)
	if err != nil {
		return err
	}

	target := normalizeTarget(name, address, kind)
	candidate := make([]config.Target, 0, len(rows))
	found := false
	for _, row := range rows {
		if row.ID == id {
			found = true
			candidate = append(candidate, target)
			continue
		}
		candidate = append(candidate, config.Target{
			Name:    row.Name,
			Address: row.Address,
			Kind:    config.TargetKind(row.Kind),
		})
	}
	if !found {
		return database.ErrNotFound
	}
	if err := config.ValidateTargets(candidate); err != nil {
		return err
	}

	if err := s.db.UpdateTarget(ctx, id, target.Name, target.Address, string(target.Kind), time.Now()); err != nil {
		return err
	}
	return s.reloadTargetsLocked(ctx)
}

// DeleteTarget remove um destino.
func (s *Store) DeleteTarget(ctx context.Context, id int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	rows, err := s.db.Targets(ctx)
	if err != nil {
		return err
	}

	candidate := make([]config.Target, 0, len(rows))
	found := false
	for _, row := range rows {
		if row.ID == id {
			found = true
			continue
		}
		candidate = append(candidate, config.Target{
			Name:    row.Name,
			Address: row.Address,
			Kind:    config.TargetKind(row.Kind),
		})
	}
	if !found {
		return database.ErrNotFound
	}
	// A validação impede, por exemplo, remover o último destino externo.
	if err := config.ValidateTargets(candidate); err != nil {
		return err
	}

	if err := s.db.DeleteTarget(ctx, id); err != nil {
		return err
	}
	return s.reloadTargetsLocked(ctx)
}

// StoredServices devolve os serviços cadastrados, com os identificadores
// usados pela área administrativa.
func (s *Store) StoredServices(ctx context.Context) ([]database.Service, error) {
	return s.db.Services(ctx)
}

// AddService cadastra um serviço e devolve o seu identificador.
func (s *Store) AddService(ctx context.Context, svc config.Service) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	candidate := append(append([]config.Service(nil), s.cfg.Services...), svc)
	next, err := s.cfg.WithServices(candidate)
	if err != nil {
		return 0, err
	}

	// WithServices normaliza os valores; o serviço cadastrado é o último.
	stored := next.Services[len(next.Services)-1]
	id, err := s.db.CreateService(ctx, toDatabaseService(stored), time.Now())
	if err != nil {
		return 0, err
	}
	s.cfg = next
	s.notifyLocked()
	return id, nil
}

// UpdateService substitui os dados de um serviço existente.
func (s *Store) UpdateService(ctx context.Context, id int64, svc config.Service) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	rows, err := s.db.Services(ctx)
	if err != nil {
		return err
	}

	candidate := make([]config.Service, 0, len(rows))
	position := -1
	for _, row := range rows {
		if row.ID == id {
			position = len(candidate)
			candidate = append(candidate, svc)
			continue
		}
		candidate = append(candidate, fromDatabaseService(row))
	}
	if position < 0 {
		return database.ErrNotFound
	}

	next, err := s.cfg.WithServices(candidate)
	if err != nil {
		return err
	}

	stored := next.Services[position]
	if err := s.db.UpdateService(ctx, id, toDatabaseService(stored), time.Now()); err != nil {
		return err
	}
	s.cfg = next
	s.notifyLocked()
	return nil
}

// DeleteService remove um serviço.
func (s *Store) DeleteService(ctx context.Context, id int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	rows, err := s.db.Services(ctx)
	if err != nil {
		return err
	}

	candidate := make([]config.Service, 0, len(rows))
	found := false
	for _, row := range rows {
		if row.ID == id {
			found = true
			continue
		}
		candidate = append(candidate, fromDatabaseService(row))
	}
	if !found {
		return database.ErrNotFound
	}

	next, err := s.cfg.WithServices(candidate)
	if err != nil {
		return err
	}
	if err := s.db.DeleteService(ctx, id); err != nil {
		return err
	}
	s.cfg = next
	s.notifyLocked()
	return nil
}

// load aplica ao estado corrente o que está persistido no banco.
func (s *Store) load(ctx context.Context) error {
	if err := s.loadTargets(ctx); err != nil {
		return err
	}
	if err := s.loadServices(ctx); err != nil {
		return err
	}

	data, err := s.db.LoadSettings(ctx)
	if err != nil {
		return err
	}
	if len(data) == 0 {
		return s.persist(ctx, s.cfg.Editable())
	}

	var e config.Editable
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&e); err != nil {
		s.log.Error("configuração persistida ilegível; mantendo os valores iniciais", "err", err)
		return nil
	}
	next := *s.cfg
	if err := next.ApplyEditable(e); err != nil {
		s.log.Error("configuração persistida inválida; mantendo os valores iniciais", "err", err)
		return nil
	}
	s.cfg = &next
	return nil
}

// loadTargets carrega os destinos do banco, gravando os do arquivo de
// configuração quando ainda não há nenhum cadastro.
func (s *Store) loadTargets(ctx context.Context) error {
	rows, err := s.db.Targets(ctx)
	if err != nil {
		return err
	}
	if len(rows) == 0 {
		now := time.Now()
		for _, t := range s.cfg.Targets {
			if _, err := s.db.CreateTarget(ctx, t.Name, t.Address, string(t.Kind), now); err != nil {
				return err
			}
		}
		return nil
	}

	targets := make([]config.Target, 0, len(rows))
	for _, row := range rows {
		targets = append(targets, config.Target{
			Name:    row.Name,
			Address: row.Address,
			Kind:    config.TargetKind(row.Kind),
		})
	}
	next, err := s.cfg.WithTargets(targets)
	if err != nil {
		return err
	}
	s.cfg = next
	return nil
}

// reloadTargetsLocked relê os destinos do banco e os aplica à configuração.
// Deve ser chamado com o mutex mantido.
func (s *Store) reloadTargetsLocked(ctx context.Context) error {
	rows, err := s.db.Targets(ctx)
	if err != nil {
		return err
	}

	targets := make([]config.Target, 0, len(rows))
	for _, row := range rows {
		targets = append(targets, config.Target{
			Name:    row.Name,
			Address: row.Address,
			Kind:    config.TargetKind(row.Kind),
		})
	}
	next, err := s.cfg.WithTargets(targets)
	if err != nil {
		return err
	}
	s.cfg = next
	s.notifyLocked()
	return nil
}

// loadServices carrega os serviços do banco, gravando os do arquivo de
// configuração quando ainda não há nenhum cadastro.
func (s *Store) loadServices(ctx context.Context) error {
	rows, err := s.db.Services(ctx)
	if err != nil {
		return err
	}
	if len(rows) == 0 {
		now := time.Now()
		for _, svc := range s.cfg.Services {
			if _, err := s.db.CreateService(ctx, toDatabaseService(svc), now); err != nil {
				return err
			}
		}
		return nil
	}

	services := make([]config.Service, 0, len(rows))
	for _, row := range rows {
		services = append(services, fromDatabaseService(row))
	}
	next, err := s.cfg.WithServices(services)
	if err != nil {
		return err
	}
	s.cfg = next
	return nil
}

// toDatabaseService converte um serviço da configuração para persistência.
func toDatabaseService(svc config.Service) database.Service {
	return database.Service{
		Name:         svc.Name,
		Target:       svc.Target,
		Kind:         string(svc.Kind),
		Interval:     svc.Interval.Std(),
		Timeout:      svc.Timeout.Std(),
		ExpectStatus: svc.ExpectStatus,
		Enabled:      svc.IsEnabled(),
	}
}

// fromDatabaseService converte um serviço persistido para a configuração.
func fromDatabaseService(row database.Service) config.Service {
	return config.Service{
		Name:         row.Name,
		Target:       row.Target,
		Kind:         config.ServiceKind(row.Kind),
		Interval:     config.Duration(row.Interval),
		Timeout:      config.Duration(row.Timeout),
		ExpectStatus: row.ExpectStatus,
		Enabled:      config.Bool(row.Enabled),
	}
}

// persist grava a visão editável da configuração.
func (s *Store) persist(ctx context.Context, e config.Editable) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.persistLocked(ctx, e)
}

// persistLocked grava a visão editável da configuração.
// Deve ser chamado com o mutex mantido.
func (s *Store) persistLocked(ctx context.Context, e config.Editable) error {
	data, err := json.Marshal(e)
	if err != nil {
		return err
	}
	return s.db.SaveSettings(ctx, data, time.Now())
}

// notifyLocked avisa os observadores registrados.
// Deve ser chamado com o mutex mantido.
func (s *Store) notifyLocked() {
	cfg := s.cfg
	for _, fn := range s.listeners {
		fn(cfg)
	}
}

// normalizeTarget remove espaços supérfluos dos dados informados.
func normalizeTarget(name, address string, kind config.TargetKind) config.Target {
	return config.Target{
		Name:    strings.TrimSpace(name),
		Address: strings.TrimSpace(address),
		Kind:    kind,
	}
}
