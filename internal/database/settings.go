package database

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// SaveSettings grava (ou substitui) o documento de configurações editáveis.
//
// O documento é único (id = 1): representa o estado corrente das configurações
// alteradas pela área administrativa.
func (db *DB) SaveSettings(ctx context.Context, data []byte, now time.Time) error {
	db.writeMu.Lock()
	defer db.writeMu.Unlock()

	_, err := db.sql.ExecContext(ctx,
		`INSERT INTO settings (id, data, updated_at) VALUES (1, ?, ?)
		 ON CONFLICT(id) DO UPDATE SET data = excluded.data, updated_at = excluded.updated_at`,
		string(data), now.UnixMilli())
	if err != nil {
		return fmt.Errorf("gravando configurações: %w", err)
	}
	return nil
}

// LoadSettings devolve o documento de configurações editáveis.
// Devolve nil quando nenhuma configuração foi gravada ainda.
func (db *DB) LoadSettings(ctx context.Context) ([]byte, error) {
	var data string
	err := db.sql.QueryRowContext(ctx, `SELECT data FROM settings WHERE id = 1`).Scan(&data)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		return nil, fmt.Errorf("consultando configurações: %w", err)
	}
	return []byte(data), nil
}
