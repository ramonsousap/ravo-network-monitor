package auth

import (
	"context"
	"io"
	"log/slog"
	"path/filepath"
	"testing"

	"ravo-monitor/internal/database"
)

func newTestService(t *testing.T) *Service {
	t.Helper()
	db, err := database.Open(filepath.Join(t.TempDir(), "auth.db"))
	if err != nil {
		t.Fatalf("abrindo banco: %v", err)
	}
	t.Cleanup(func() { db.Close() })
	return New(db, slog.New(slog.NewTextHandler(io.Discard, nil)))
}

// Em uma instalação nova, EnsureAdmin precisa criar o administrador e devolver
// a senha gerada — a mesma que será aceita no primeiro acesso.
func TestEnsureAdminGeneratesPasswordOnce(t *testing.T) {
	ctx := context.Background()
	svc := newTestService(t)

	generated, err := svc.EnsureAdmin(ctx, "", "")
	if err != nil {
		t.Fatalf("EnsureAdmin inicial: %v", err)
	}
	if generated == "" {
		t.Fatal("nenhuma senha foi gerada em instalação nova")
	}
	if _, _, err := svc.Login(ctx, "admin", generated); err != nil {
		t.Fatalf("login com a senha gerada falhou: %v", err)
	}

	// Uma segunda execução não cria usuário nem devolve senha nova.
	again, err := svc.EnsureAdmin(ctx, "admin", "")
	if err != nil {
		t.Fatalf("EnsureAdmin repetido: %v", err)
	}
	if again != "" {
		t.Fatalf("EnsureAdmin repetido devolveu senha %q; esperava vazio", again)
	}
}

// Reexecutar o instalador (reinstalação) não pode redefinir as credenciais.
func TestEnsureAdminKeepsExistingCredentials(t *testing.T) {
	ctx := context.Background()
	svc := newTestService(t)

	const senhaOriginal = "senha-original-forte"
	if _, err := svc.EnsureAdmin(ctx, "admin", senhaOriginal); err != nil {
		t.Fatalf("criando admin: %v", err)
	}

	if gerada, err := svc.EnsureAdmin(ctx, "admin", ""); err != nil {
		t.Fatalf("EnsureAdmin sobre instalação existente: %v", err)
	} else if gerada != "" {
		t.Fatalf("senha alterada em instalação existente: %q", gerada)
	}

	if _, _, err := svc.Login(ctx, "admin", senhaOriginal); err != nil {
		t.Fatalf("a senha original deixou de funcionar: %v", err)
	}
}

// Uma senha informada explicitamente não é tratada como gerada.
func TestEnsureAdminUsesProvidedPassword(t *testing.T) {
	ctx := context.Background()
	svc := newTestService(t)

	const senha = "senha-escolhida-pelo-operador"
	generated, err := svc.EnsureAdmin(ctx, "operador", senha)
	if err != nil {
		t.Fatalf("EnsureAdmin: %v", err)
	}
	if generated != "" {
		t.Fatalf("senha informada não deveria ser devolvida como gerada: %q", generated)
	}
	if _, _, err := svc.Login(ctx, "operador", senha); err != nil {
		t.Fatalf("login com a senha informada falhou: %v", err)
	}
}
