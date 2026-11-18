package database

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// AdminUser é um usuário da área administrativa.
type AdminUser struct {
	Username     string
	PasswordHash string
}

// AdminSession é uma sessão autenticada da área administrativa.
//
// O token entregue ao navegador nunca é gravado: apenas o seu hash é mantido
// no banco, de modo que um acesso ao arquivo do banco não permita reutilizar
// sessões em andamento.
type AdminSession struct {
	TokenHash string
	Username  string
	CSRFToken string
	CreatedAt time.Time
	ExpiresAt time.Time
}

// CountAdminUsers devolve quantos usuários administrativos existem.
func (db *DB) CountAdminUsers(ctx context.Context) (int, error) {
	var n int
	if err := db.sql.QueryRowContext(ctx, `SELECT COUNT(*) FROM admin_users`).Scan(&n); err != nil {
		return 0, fmt.Errorf("contando usuários administrativos: %w", err)
	}
	return n, nil
}

// CreateAdminUser cadastra um usuário administrativo.
func (db *DB) CreateAdminUser(ctx context.Context, username, passwordHash string, now time.Time) error {
	db.writeMu.Lock()
	defer db.writeMu.Unlock()

	_, err := db.sql.ExecContext(ctx,
		`INSERT INTO admin_users (username, password_hash, created_at, updated_at)
		 VALUES (?, ?, ?, ?)`,
		username, passwordHash, now.UnixMilli(), now.UnixMilli())
	if err != nil {
		return fmt.Errorf("cadastrando usuário administrativo: %w", err)
	}
	return nil
}

// AdminUser devolve o usuário informado, ou nil quando ele não existe.
func (db *DB) AdminUser(ctx context.Context, username string) (*AdminUser, error) {
	row := db.sql.QueryRowContext(ctx,
		`SELECT username, password_hash FROM admin_users WHERE username = ?`, username)

	var u AdminUser
	if err := row.Scan(&u.Username, &u.PasswordHash); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		return nil, fmt.Errorf("consultando usuário administrativo: %w", err)
	}
	return &u, nil
}

// UpdateAdminPassword substitui o hash da senha do usuário.
func (db *DB) UpdateAdminPassword(ctx context.Context, username, passwordHash string, now time.Time) error {
	db.writeMu.Lock()
	defer db.writeMu.Unlock()

	res, err := db.sql.ExecContext(ctx,
		`UPDATE admin_users SET password_hash = ?, updated_at = ? WHERE username = ?`,
		passwordHash, now.UnixMilli(), username)
	if err != nil {
		return fmt.Errorf("atualizando senha administrativa: %w", err)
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

// CreateSession grava uma sessão autenticada.
func (db *DB) CreateSession(ctx context.Context, s AdminSession) error {
	db.writeMu.Lock()
	defer db.writeMu.Unlock()

	_, err := db.sql.ExecContext(ctx,
		`INSERT INTO admin_sessions (token_hash, username, csrf_token, created_at, expires_at)
		 VALUES (?, ?, ?, ?, ?)`,
		s.TokenHash, s.Username, s.CSRFToken, s.CreatedAt.UnixMilli(), s.ExpiresAt.UnixMilli())
	if err != nil {
		return fmt.Errorf("gravando sessão: %w", err)
	}
	return nil
}

// Session devolve a sessão identificada pelo hash do token, ou nil quando ela
// não existe.
func (db *DB) Session(ctx context.Context, tokenHash string) (*AdminSession, error) {
	row := db.sql.QueryRowContext(ctx,
		`SELECT token_hash, username, csrf_token, created_at, expires_at
		 FROM admin_sessions WHERE token_hash = ?`, tokenHash)

	var (
		s       AdminSession
		created int64
		expires int64
	)
	if err := row.Scan(&s.TokenHash, &s.Username, &s.CSRFToken, &created, &expires); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		return nil, fmt.Errorf("consultando sessão: %w", err)
	}
	s.CreatedAt = time.UnixMilli(created)
	s.ExpiresAt = time.UnixMilli(expires)
	return &s, nil
}

// DeleteSession remove a sessão identificada pelo hash do token.
func (db *DB) DeleteSession(ctx context.Context, tokenHash string) error {
	db.writeMu.Lock()
	defer db.writeMu.Unlock()

	if _, err := db.sql.ExecContext(ctx,
		`DELETE FROM admin_sessions WHERE token_hash = ?`, tokenHash); err != nil {
		return fmt.Errorf("removendo sessão: %w", err)
	}
	return nil
}

// DeleteSessionsFor remove todas as sessões de um usuário, exceto a informada.
// Usada ao trocar a senha, para invalidar acessos anteriores.
func (db *DB) DeleteSessionsFor(ctx context.Context, username, keepTokenHash string) error {
	db.writeMu.Lock()
	defer db.writeMu.Unlock()

	if _, err := db.sql.ExecContext(ctx,
		`DELETE FROM admin_sessions WHERE username = ? AND token_hash <> ?`,
		username, keepTokenHash); err != nil {
		return fmt.Errorf("removendo sessões do usuário: %w", err)
	}
	return nil
}

// DeleteExpiredSessions remove as sessões vencidas. Devolve a quantidade
// removida.
func (db *DB) DeleteExpiredSessions(ctx context.Context, now time.Time) (int64, error) {
	db.writeMu.Lock()
	defer db.writeMu.Unlock()

	res, err := db.sql.ExecContext(ctx,
		`DELETE FROM admin_sessions WHERE expires_at <= ?`, now.UnixMilli())
	if err != nil {
		return 0, fmt.Errorf("removendo sessões vencidas: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("contando sessões removidas: %w", err)
	}
	return n, nil
}
