// Package database é responsável pela persistência em SQLite.
//
// Todas as escritas passam por um único caminho serializado, evitando
// concorrência de escrita no SQLite, e as medições são gravadas em lote para
// reduzir o desgaste do armazenamento (eMMC).
package database

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"time"

	_ "modernc.org/sqlite" // driver SQLite puro em Go, sem CGO
)

const schema = `
CREATE TABLE IF NOT EXISTS ping_measurements (
    id      INTEGER PRIMARY KEY AUTOINCREMENT,
    target  TEXT    NOT NULL,
    ts      INTEGER NOT NULL, -- epoch UTC em milissegundos
    rtt_us  INTEGER NOT NULL, -- microssegundos; 0 quando não houve resposta
    success INTEGER NOT NULL  -- 0 ou 1
);

CREATE INDEX IF NOT EXISTS idx_ping_target_ts ON ping_measurements (target, ts);
CREATE INDEX IF NOT EXISTS idx_ping_ts        ON ping_measurements (ts);

CREATE TABLE IF NOT EXISTS incidents (
    id         INTEGER PRIMARY KEY AUTOINCREMENT,
    kind       TEXT    NOT NULL, -- ex.: 'wan'
    started_at INTEGER NOT NULL, -- epoch UTC em milissegundos
    ended_at   INTEGER           -- NULL enquanto o incidente está aberto
);

CREATE INDEX IF NOT EXISTS idx_incidents_started ON incidents (started_at);
CREATE INDEX IF NOT EXISTS idx_incidents_open    ON incidents (kind, ended_at);

CREATE TABLE IF NOT EXISTS admin_users (
    id            INTEGER PRIMARY KEY AUTOINCREMENT,
    username      TEXT    NOT NULL UNIQUE,
    password_hash TEXT    NOT NULL, -- PBKDF2-SHA256 com salt; nunca a senha
    created_at    INTEGER NOT NULL,
    updated_at    INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS admin_sessions (
    token_hash TEXT    PRIMARY KEY, -- SHA-256 do token entregue ao navegador
    username   TEXT    NOT NULL,
    csrf_token TEXT    NOT NULL,
    created_at INTEGER NOT NULL,
    expires_at INTEGER NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_admin_sessions_expires ON admin_sessions (expires_at);

CREATE TABLE IF NOT EXISTS settings (
    id         INTEGER PRIMARY KEY CHECK (id = 1),
    data       TEXT    NOT NULL, -- documento JSON das configurações editáveis
    updated_at INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS targets (
    id         INTEGER PRIMARY KEY AUTOINCREMENT,
    name       TEXT    NOT NULL UNIQUE,
    address    TEXT    NOT NULL,
    kind       TEXT    NOT NULL, -- 'external' ou 'gateway'
    created_at INTEGER NOT NULL,
    updated_at INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS services (
    id            INTEGER PRIMARY KEY AUTOINCREMENT,
    name          TEXT    NOT NULL UNIQUE,
    target        TEXT    NOT NULL,
    kind          TEXT    NOT NULL, -- 'http', 'https', 'icmp' ou 'tcp'
    interval_ms   INTEGER NOT NULL,
    timeout_ms    INTEGER NOT NULL,
    expect_status INTEGER NOT NULL, -- código HTTP esperado (0 quando não se aplica)
    enabled       INTEGER NOT NULL, -- 0 ou 1
    created_at    INTEGER NOT NULL,
    updated_at    INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS service_measurements (
    id          INTEGER PRIMARY KEY AUTOINCREMENT,
    service     TEXT    NOT NULL, -- nome do serviço
    ts          INTEGER NOT NULL, -- epoch UTC em milissegundos
    latency_us  INTEGER NOT NULL, -- microssegundos; 0 quando não houve resposta
    status_code INTEGER NOT NULL, -- código HTTP observado (0 quando não se aplica)
    success     INTEGER NOT NULL  -- 0 ou 1
);

CREATE INDEX IF NOT EXISTS idx_service_measurements_service_ts ON service_measurements (service, ts);
CREATE INDEX IF NOT EXISTS idx_service_measurements_ts         ON service_measurements (ts);
`

// Measurement é uma medição ICMP pronta para persistência.
type Measurement struct {
	Target  string
	TS      time.Time
	RTT     time.Duration
	Success bool
}

// Bucket é um ponto agregado do histórico.
type Bucket struct {
	TS       time.Time     // início do intervalo
	Samples  int           // total de medições no intervalo
	Received int           // medições com resposta
	MinRTT   time.Duration // menor RTT (zero quando não houve resposta)
	MaxRTT   time.Duration
	AvgRTT   time.Duration
}

// DB encapsula a conexão com o banco.
type DB struct {
	sql     *sql.DB
	writeMu sync.Mutex
}

// Open abre (ou cria) o banco no caminho informado e aplica o schema.
func Open(path string) (*DB, error) {
	dsn, err := buildDSN(path)
	if err != nil {
		return nil, err
	}

	sqlDB, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("abrindo banco: %w", err)
	}

	// O SQLite possui um único escritor. Mantendo uma única conexão, tanto a
	// leitura quanto a escrita ficam serializadas e não há SQLITE_BUSY.
	sqlDB.SetMaxOpenConns(1)
	sqlDB.SetMaxIdleConns(1)
	sqlDB.SetConnMaxLifetime(0)

	if err := sqlDB.Ping(); err != nil {
		sqlDB.Close()
		return nil, fmt.Errorf("conectando ao banco: %w", err)
	}
	if _, err := sqlDB.Exec(schema); err != nil {
		sqlDB.Close()
		return nil, fmt.Errorf("aplicando schema: %w", err)
	}
	return &DB{sql: sqlDB}, nil
}

// buildDSN monta a string de conexão com os PRAGMAs aplicados por conexão.
func buildDSN(path string) (string, error) {
	if strings.TrimSpace(path) == "" {
		return "", fmt.Errorf("caminho do banco vazio")
	}
	// O driver usa caminhos no estilo URI; normalizar separadores auxilia no
	// Windows e não altera nada no Linux.
	clean := filepath.ToSlash(path)

	pragmas := []string{
		"busy_timeout(5000)",
		"journal_mode(WAL)",
		"synchronous(NORMAL)",
		"cache_size(-2000)", // ~2 MB de cache
		"temp_store(MEMORY)",
		"foreign_keys(1)",
	}
	parts := make([]string, 0, len(pragmas))
	for _, p := range pragmas {
		parts = append(parts, "_pragma="+url.QueryEscape(p))
	}

	base := clean
	if !strings.HasPrefix(clean, "file:") {
		base = "file:" + clean
	}
	sep := "?"
	if strings.Contains(base, "?") {
		sep = "&"
	}
	return base + sep + strings.Join(parts, "&"), nil
}

// Close encerra a conexão com o banco.
func (db *DB) Close() error { return db.sql.Close() }

// InsertBatch grava um lote de medições em uma única transação.
func (db *DB) InsertBatch(ctx context.Context, items []Measurement) error {
	if len(items) == 0 {
		return nil
	}

	db.writeMu.Lock()
	defer db.writeMu.Unlock()

	tx, err := db.sql.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("iniciando transação: %w", err)
	}
	defer tx.Rollback() //nolint:errcheck // rollback é ignorado após commit bem-sucedido

	stmt, err := tx.PrepareContext(ctx,
		`INSERT INTO ping_measurements (target, ts, rtt_us, success) VALUES (?, ?, ?, ?)`)
	if err != nil {
		return fmt.Errorf("preparando inserção: %w", err)
	}
	defer stmt.Close()

	for _, m := range items {
		success := 0
		if m.Success {
			success = 1
		}
		if _, err := stmt.ExecContext(ctx, m.Target, m.TS.UnixMilli(), m.RTT.Microseconds(), success); err != nil {
			return fmt.Errorf("inserindo medição: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("efetivando transação: %w", err)
	}
	return nil
}

// bucketQuery é a expressão de agregação compartilhada pelas consultas de
// histórico. O filtro de destinos é concatenado antes do trecho de tempo.
const bucketAggregation = `
SELECT (ts - ?) / ?                                        AS bucket,
       COUNT(*)                                            AS samples,
       COALESCE(SUM(success), 0)                           AS received,
       COALESCE(MIN(CASE WHEN success = 1 THEN rtt_us END), 0) AS min_us,
       COALESCE(MAX(CASE WHEN success = 1 THEN rtt_us END), 0) AS max_us,
       COALESCE(CAST(AVG(CASE WHEN success = 1 THEN rtt_us END) AS INTEGER), 0) AS avg_us
FROM ping_measurements
WHERE %s AND ts >= ? AND ts < ?
GROUP BY bucket
ORDER BY bucket`

// HistoryBuckets devolve o histórico de um destino agregado em, no máximo,
// buckets intervalos igualmente espaçados entre from e to.
func (db *DB) HistoryBuckets(ctx context.Context, target string, from, to time.Time, buckets int) ([]Bucket, error) {
	return db.historyBuckets(ctx, []string{target}, from, to, buckets)
}

// HistoryBucketsMulti agrega o histórico de vários destinos em um único
// conjunto de buckets. É usado para a visão consolidada da WAN, na qual as
// medições de todos os destinos externos são combinadas em uma única série.
func (db *DB) HistoryBucketsMulti(ctx context.Context, targets []string, from, to time.Time, buckets int) ([]Bucket, error) {
	if len(targets) == 0 {
		return nil, nil
	}
	return db.historyBuckets(ctx, targets, from, to, buckets)
}

func (db *DB) historyBuckets(ctx context.Context, targets []string, from, to time.Time, buckets int) ([]Bucket, error) {
	if buckets < 1 {
		buckets = 1
	}
	fromMs := from.UnixMilli()
	span := to.UnixMilli() - fromMs
	if span <= 0 {
		return nil, nil
	}
	width := span / int64(buckets)
	if width < 1 {
		width = 1
	}

	placeholders := make([]string, len(targets))
	args := make([]any, 0, len(targets)+3)
	args = append(args, fromMs, width)
	for i, t := range targets {
		placeholders[i] = "?"
		args = append(args, t)
	}
	args = append(args, fromMs, to.UnixMilli())

	query := fmt.Sprintf(bucketAggregation, "target IN ("+strings.Join(placeholders, ", ")+")")

	rows, err := db.sql.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("consultando histórico: %w", err)
	}
	defer rows.Close()

	var out []Bucket
	for rows.Next() {
		var (
			idx                 int64
			samples, received   int
			minUs, maxUs, avgUs int64
		)
		if err := rows.Scan(&idx, &samples, &received, &minUs, &maxUs, &avgUs); err != nil {
			return nil, fmt.Errorf("lendo histórico: %w", err)
		}
		out = append(out, Bucket{
			TS:       time.UnixMilli(fromMs + idx*width),
			Samples:  samples,
			Received: received,
			MinRTT:   time.Duration(minUs) * time.Microsecond,
			MaxRTT:   time.Duration(maxUs) * time.Microsecond,
			AvgRTT:   time.Duration(avgUs) * time.Microsecond,
		})
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("percorrendo histórico: %w", err)
	}
	return out, nil
}

// Prune remove as medições anteriores ao instante informado.
// Devolve a quantidade de linhas removidas.
func (db *DB) Prune(ctx context.Context, olderThan time.Time) (int64, error) {
	db.writeMu.Lock()
	defer db.writeMu.Unlock()

	res, err := db.sql.ExecContext(ctx,
		`DELETE FROM ping_measurements WHERE ts < ?`, olderThan.UnixMilli())
	if err != nil {
		return 0, fmt.Errorf("removendo medições antigas: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("contando linhas removidas: %w", err)
	}
	return n, nil
}

// Incident representa um período de indisponibilidade.
type Incident struct {
	ID        int64
	Kind      string
	StartedAt time.Time
	// EndedAt é nulo enquanto o incidente segue em andamento.
	EndedAt *time.Time
}

// OpenIncident registra a abertura de um incidente e devolve o seu identificador.
func (db *DB) OpenIncident(ctx context.Context, kind string, startedAt time.Time) (int64, error) {
	db.writeMu.Lock()
	defer db.writeMu.Unlock()

	res, err := db.sql.ExecContext(ctx,
		`INSERT INTO incidents (kind, started_at) VALUES (?, ?)`, kind, startedAt.UnixMilli())
	if err != nil {
		return 0, fmt.Errorf("abrindo incidente: %w", err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return 0, fmt.Errorf("obtendo id do incidente: %w", err)
	}
	return id, nil
}

// CloseIncident encerra um incidente aberto. É idempotente: encerrar um
// incidente já fechado não altera nada.
func (db *DB) CloseIncident(ctx context.Context, id int64, endedAt time.Time) error {
	db.writeMu.Lock()
	defer db.writeMu.Unlock()

	_, err := db.sql.ExecContext(ctx,
		`UPDATE incidents SET ended_at = ? WHERE id = ? AND ended_at IS NULL`,
		endedAt.UnixMilli(), id)
	if err != nil {
		return fmt.Errorf("encerrando incidente: %w", err)
	}
	return nil
}

// CurrentIncident devolve o incidente aberto do tipo informado, se existir.
func (db *DB) CurrentIncident(ctx context.Context, kind string) (*Incident, error) {
	row := db.sql.QueryRowContext(ctx,
		`SELECT id, kind, started_at FROM incidents
		 WHERE kind = ? AND ended_at IS NULL
		 ORDER BY started_at DESC LIMIT 1`, kind)

	var (
		id      int64
		k       string
		started int64
	)
	if err := row.Scan(&id, &k, &started); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		return nil, fmt.Errorf("consultando incidente aberto: %w", err)
	}
	return &Incident{ID: id, Kind: k, StartedAt: time.UnixMilli(started)}, nil
}

// Incidents devolve os incidentes iniciados no intervalo informado, do mais
// recente para o mais antigo. Incidentes ainda abertos são incluídos.
func (db *DB) Incidents(ctx context.Context, kind string, from, to time.Time, limit int) ([]Incident, error) {
	if limit < 1 {
		limit = 100
	}
	rows, err := db.sql.QueryContext(ctx,
		`SELECT id, kind, started_at, ended_at FROM incidents
		 WHERE kind = ? AND started_at >= ? AND started_at < ?
		 ORDER BY started_at DESC LIMIT ?`,
		kind, from.UnixMilli(), to.UnixMilli(), limit)
	if err != nil {
		return nil, fmt.Errorf("consultando incidentes: %w", err)
	}
	defer rows.Close()

	var out []Incident
	for rows.Next() {
		var (
			id       int64
			k        string
			started  int64
			ended    sql.NullInt64
			incident Incident
		)
		if err := rows.Scan(&id, &k, &started, &ended); err != nil {
			return nil, fmt.Errorf("lendo incidentes: %w", err)
		}
		incident.ID = id
		incident.Kind = k
		incident.StartedAt = time.UnixMilli(started)
		if ended.Valid {
			at := time.UnixMilli(ended.Int64)
			incident.EndedAt = &at
		}
		out = append(out, incident)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("percorrendo incidentes: %w", err)
	}
	return out, nil
}

// PruneIncidents remove os incidentes encerrados antes do instante informado.
// Devolve a quantidade de linhas removidas.
func (db *DB) PruneIncidents(ctx context.Context, olderThan time.Time) (int64, error) {
	db.writeMu.Lock()
	defer db.writeMu.Unlock()

	res, err := db.sql.ExecContext(ctx,
		`DELETE FROM incidents WHERE ended_at IS NOT NULL AND ended_at < ?`, olderThan.UnixMilli())
	if err != nil {
		return 0, fmt.Errorf("removendo incidentes antigos: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("contando incidentes removidos: %w", err)
	}
	return n, nil
}
