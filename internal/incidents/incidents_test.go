package incidents

import (
	"context"
	"io"
	"log/slog"
	"path/filepath"
	"testing"
	"time"

	"ravo-monitor/internal/config"
	"ravo-monitor/internal/database"
)

func newTracker(t *testing.T) (*Tracker, *database.DB) {
	t.Helper()

	cfg := config.Default()
	cfg.DatabasePath = filepath.Join(t.TempDir(), "incidents.db")
	cfg.IncidentPolicy = config.IncidentPolicy{ConfirmFailures: 3, WanQuorum: 2, RecoverSuccesses: 2}

	db, err := database.Open(cfg.DatabasePath)
	if err != nil {
		t.Fatalf("abrindo banco: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	return New(cfg, db, logger), db
}

func TestTrackerOpensAndClosesIncident(t *testing.T) {
	tr, db := newTracker(t)
	ctx := context.Background()
	base := time.Now().Truncate(time.Second)

	// Duas falhas consecutivas por destino ainda não confirmam indisponibilidade.
	for i := 0; i < 2; i++ {
		tr.Observe("Cloudflare", config.KindExternal, base.Add(time.Duration(i)*time.Second), false)
		tr.Observe("Google", config.KindExternal, base.Add(time.Duration(i)*time.Second), false)
	}
	if tr.Status().WANDown {
		t.Fatal("WAN não deveria estar em falha antes da confirmação")
	}

	// A terceira falha de cada destino confirma o quórum e abre o incidente.
	for i := 2; i < 3; i++ {
		tr.Observe("Cloudflare", config.KindExternal, base.Add(time.Duration(i)*time.Second), false)
		tr.Observe("Google", config.KindExternal, base.Add(time.Duration(i)*time.Second), false)
	}
	st := tr.Status()
	if !st.WANDown || st.DownSince == nil {
		t.Fatalf("WAN deveria estar em falha, obtido %+v", st)
	}

	// A recuperação exige sucessos consecutivos; após recuperar um destino do
	// quórum, a WAN deixa de ser considerada em falha.
	recover := base.Add(10 * time.Second)
	tr.Observe("Cloudflare", config.KindExternal, recover, true)
	tr.Observe("Cloudflare", config.KindExternal, recover.Add(time.Second), true)
	if tr.Status().WANDown {
		t.Fatal("um destino recuperado abaixo do quórum não deve manter a WAN em falha")
	}

	st = tr.Status()
	if st.WANDown {
		t.Fatal("WAN deveria estar operacional após a recuperação")
	}
	if st.LastOutageEndedAt == nil {
		t.Fatal("esperado registro do fim da última interrupção")
	}

	items, err := db.Incidents(ctx, KindWAN, base.Add(-time.Hour), base.Add(time.Hour), 10)
	if err != nil {
		t.Fatalf("Incidents: %v", err)
	}
	if len(items) != 1 {
		t.Fatalf("esperado 1 incidente, obtido %d", len(items))
	}
	if items[0].EndedAt == nil {
		t.Fatal("incidente deveria estar encerrado")
	}
}

func TestTrackerGatewayDoesNotAffectWAN(t *testing.T) {
	tr, _ := newTracker(t)
	base := time.Now().Truncate(time.Second)

	for i := 0; i < 10; i++ {
		tr.Observe("Gateway", config.KindGateway, base.Add(time.Duration(i)*time.Second), false)
		tr.Observe("Cloudflare", config.KindExternal, base.Add(time.Duration(i)*time.Second), true)
		tr.Observe("Google", config.KindExternal, base.Add(time.Duration(i)*time.Second), true)
	}
	if tr.Status().WANDown {
		t.Fatal("a indisponibilidade do gateway não deve derrubar a classificação da WAN")
	}
}

func TestTrackerAdoptsOpenIncident(t *testing.T) {
	tr, db := newTracker(t)
	ctx := context.Background()
	started := time.Now().Add(-5 * time.Minute).Truncate(time.Second)

	if _, err := db.OpenIncident(ctx, KindWAN, started); err != nil {
		t.Fatalf("OpenIncident: %v", err)
	}

	tr.Start(ctx)
	st := tr.Status()
	if !st.WANDown {
		t.Fatal("esperado que o incidente aberto fosse adotado")
	}
	if st.DownSince == nil || !st.DownSince.Equal(started) {
		t.Fatalf("DownSince = %v, esperado %v", st.DownSince, started)
	}
}
