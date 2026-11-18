package database

import (
	"context"
	"errors"
	"fmt"
	"time"
)

// Target é um destino de monitoramento ICMP persistido.
//
// O identificador é usado pela área administrativa para editar e remover
// destinos; a coleta em si trabalha apenas com nome, endereço e tipo.
type Target struct {
	ID      int64
	Name    string
	Address string
	Kind    string
}

// Targets devolve todos os destinos, na ordem de cadastro.
func (db *DB) Targets(ctx context.Context) ([]Target, error) {
	rows, err := db.sql.QueryContext(ctx,
		`SELECT id, name, address, kind FROM targets ORDER BY id`)
	if err != nil {
		return nil, fmt.Errorf("consultando destinos: %w", err)
	}
	defer rows.Close()

	var out []Target
	for rows.Next() {
		var t Target
		if err := rows.Scan(&t.ID, &t.Name, &t.Address, &t.Kind); err != nil {
			return nil, fmt.Errorf("lendo destino: %w", err)
		}
		out = append(out, t)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("percorrendo destinos: %w", err)
	}
	return out, nil
}

// CreateTarget cadastra um destino e devolve o seu identificador.
func (db *DB) CreateTarget(ctx context.Context, name, address, kind string, now time.Time) (int64, error) {
	db.writeMu.Lock()
	defer db.writeMu.Unlock()

	res, err := db.sql.ExecContext(ctx,
		`INSERT INTO targets (name, address, kind, created_at, updated_at)
		 VALUES (?, ?, ?, ?, ?)`,
		name, address, kind, now.UnixMilli(), now.UnixMilli())
	if err != nil {
		return 0, fmt.Errorf("cadastrando destino: %w", err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return 0, fmt.Errorf("obtendo id do destino: %w", err)
	}
	return id, nil
}

// UpdateTarget substitui os dados de um destino existente.
func (db *DB) UpdateTarget(ctx context.Context, id int64, name, address, kind string, now time.Time) error {
	db.writeMu.Lock()
	defer db.writeMu.Unlock()

	res, err := db.sql.ExecContext(ctx,
		`UPDATE targets SET name = ?, address = ?, kind = ?, updated_at = ? WHERE id = ?`,
		name, address, kind, now.UnixMilli(), id)
	if err != nil {
		return fmt.Errorf("atualizando destino: %w", err)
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

// DeleteTarget remove um destino.
func (db *DB) DeleteTarget(ctx context.Context, id int64) error {
	db.writeMu.Lock()
	defer db.writeMu.Unlock()

	res, err := db.sql.ExecContext(ctx, `DELETE FROM targets WHERE id = ?`, id)
	if err != nil {
		return fmt.Errorf("removendo destino: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("contando linhas removidas: %w", err)
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

// ErrNotFound indica que o registro procurado não existe.
var ErrNotFound = errors.New("registro não encontrado")
