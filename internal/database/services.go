package database

import (
	"context"
	"fmt"
	"time"
)

// Service é um site ou serviço monitorado, persistido no banco.
//
// O identificador é usado pela área administrativa para editar e remover
// serviços; a coleta trabalha com os demais campos.
type Service struct {
	ID           int64
	Name         string
	Target       string
	Kind         string
	Interval     time.Duration
	Timeout      time.Duration
	ExpectStatus int
	Enabled      bool
}

// Services devolve todos os serviços, na ordem de cadastro.
func (db *DB) Services(ctx context.Context) ([]Service, error) {
	rows, err := db.sql.QueryContext(ctx,
		`SELECT id, name, target, kind, interval_ms, timeout_ms, expect_status, enabled
		 FROM services ORDER BY id`)
	if err != nil {
		return nil, fmt.Errorf("consultando serviços: %w", err)
	}
	defer rows.Close()

	var out []Service
	for rows.Next() {
		var (
			s          Service
			intervalMs int64
			timeoutMs  int64
			enabled    int
		)
		if err := rows.Scan(&s.ID, &s.Name, &s.Target, &s.Kind,
			&intervalMs, &timeoutMs, &s.ExpectStatus, &enabled); err != nil {
			return nil, fmt.Errorf("lendo serviço: %w", err)
		}
		s.Interval = time.Duration(intervalMs) * time.Millisecond
		s.Timeout = time.Duration(timeoutMs) * time.Millisecond
		s.Enabled = enabled != 0
		out = append(out, s)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("percorrendo serviços: %w", err)
	}
	return out, nil
}

// CreateService cadastra um serviço e devolve o seu identificador.
func (db *DB) CreateService(ctx context.Context, s Service, now time.Time) (int64, error) {
	db.writeMu.Lock()
	defer db.writeMu.Unlock()

	res, err := db.sql.ExecContext(ctx,
		`INSERT INTO services (name, target, kind, interval_ms, timeout_ms, expect_status, enabled, created_at, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		s.Name, s.Target, s.Kind, s.Interval.Milliseconds(), s.Timeout.Milliseconds(),
		s.ExpectStatus, boolToInt(s.Enabled), now.UnixMilli(), now.UnixMilli())
	if err != nil {
		return 0, fmt.Errorf("cadastrando serviço: %w", err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return 0, fmt.Errorf("obtendo id do serviço: %w", err)
	}
	return id, nil
}

// UpdateService substitui os dados de um serviço existente.
func (db *DB) UpdateService(ctx context.Context, id int64, s Service, now time.Time) error {
	db.writeMu.Lock()
	defer db.writeMu.Unlock()

	res, err := db.sql.ExecContext(ctx,
		`UPDATE services
		 SET name = ?, target = ?, kind = ?, interval_ms = ?, timeout_ms = ?,
		     expect_status = ?, enabled = ?, updated_at = ?
		 WHERE id = ?`,
		s.Name, s.Target, s.Kind, s.Interval.Milliseconds(), s.Timeout.Milliseconds(),
		s.ExpectStatus, boolToInt(s.Enabled), now.UnixMilli(), id)
	if err != nil {
		return fmt.Errorf("atualizando serviço: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("contando linhas atualizadas: %w", err)
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

// DeleteService remove um serviço e as suas verificações.
func (db *DB) DeleteService(ctx context.Context, id int64) error {
	db.writeMu.Lock()
	defer db.writeMu.Unlock()

	var name string
	if err := db.sql.QueryRowContext(ctx, `SELECT name FROM services WHERE id = ?`, id).Scan(&name); err != nil {
		return ErrNotFound
	}

	if _, err := db.sql.ExecContext(ctx, `DELETE FROM service_measurements WHERE service = ?`, name); err != nil {
		return fmt.Errorf("removendo verificações do serviço: %w", err)
	}
	if _, err := db.sql.ExecContext(ctx, `DELETE FROM services WHERE id = ?`, id); err != nil {
		return fmt.Errorf("removendo serviço: %w", err)
	}
	return nil
}

// ServiceMeasurement é uma verificação de serviço pronta para persistência.
type ServiceMeasurement struct {
	Service    string
	TS         time.Time
	Latency    time.Duration
	StatusCode int
	Success    bool
}

// InsertServiceBatch grava um lote de verificações em uma única transação.
func (db *DB) InsertServiceBatch(ctx context.Context, items []ServiceMeasurement) error {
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
		`INSERT INTO service_measurements (service, ts, latency_us, status_code, success) VALUES (?, ?, ?, ?, ?)`)
	if err != nil {
		return fmt.Errorf("preparando inserção: %w", err)
	}
	defer stmt.Close()

	for _, m := range items {
		if _, err := stmt.ExecContext(ctx, m.Service, m.TS.UnixMilli(),
			m.Latency.Microseconds(), m.StatusCode, boolToInt(m.Success)); err != nil {
			return fmt.Errorf("inserindo verificação de serviço: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("efetivando transação: %w", err)
	}
	return nil
}

// serviceBucketAggregation agrega as verificações de serviço em intervalos.
const serviceBucketAggregation = `
SELECT (ts - ?) / ?                                            AS bucket,
       COUNT(*)                                                AS samples,
       COALESCE(SUM(success), 0)                               AS received,
       COALESCE(MIN(CASE WHEN success = 1 THEN latency_us END), 0) AS min_us,
       COALESCE(MAX(CASE WHEN success = 1 THEN latency_us END), 0) AS max_us,
       COALESCE(CAST(AVG(CASE WHEN success = 1 THEN latency_us END) AS INTEGER), 0) AS avg_us
FROM service_measurements
WHERE service = ? AND ts >= ? AND ts < ?
GROUP BY bucket
ORDER BY bucket`

// ServiceBuckets devolve o histórico de um serviço agregado em, no máximo,
// buckets intervalos igualmente espaçados entre from e to.
func (db *DB) ServiceBuckets(ctx context.Context, service string, from, to time.Time, buckets int) ([]Bucket, error) {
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

	rows, err := db.sql.QueryContext(ctx, serviceBucketAggregation,
		fromMs, width, service, fromMs, to.UnixMilli())
	if err != nil {
		return nil, fmt.Errorf("consultando histórico do serviço: %w", err)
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
			return nil, fmt.Errorf("lendo histórico do serviço: %w", err)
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
		return nil, fmt.Errorf("percorrendo histórico do serviço: %w", err)
	}
	return out, nil
}

// PruneServices remove as verificações anteriores ao instante informado.
// Devolve a quantidade de linhas removidas.
func (db *DB) PruneServices(ctx context.Context, olderThan time.Time) (int64, error) {
	db.writeMu.Lock()
	defer db.writeMu.Unlock()

	res, err := db.sql.ExecContext(ctx,
		`DELETE FROM service_measurements WHERE ts < ?`, olderThan.UnixMilli())
	if err != nil {
		return 0, fmt.Errorf("removendo verificações antigas: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("contando linhas removidas: %w", err)
	}
	return n, nil
}

func boolToInt(v bool) int {
	if v {
		return 1
	}
	return 0
}
