package waninfo

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
)

type lookupFunc func(context.Context) (Identity, error)

func (f lookupFunc) Lookup(ctx context.Context) (Identity, error) {
	return f(ctx)
}

func TestHTTPProviderLookup(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Fatalf("método = %q, esperado GET", r.Method)
		}
		if got := r.Header.Get("Accept"); got != "application/json" {
			t.Fatalf("Accept = %q, esperado application/json", got)
		}
		_, _ = io.WriteString(w, `{"success":true,"ip":"203.0.113.10","connection":{"isp":"Claro","org":"Claro S.A.","asn":12345}}`)
	}))
	defer server.Close()

	provider := &HTTPProvider{endpoint: server.URL, client: server.Client()}
	got, err := provider.Lookup(context.Background())
	if err != nil {
		t.Fatalf("Lookup retornou erro: %v", err)
	}
	if got.IP != "203.0.113.10" || got.ISP != "Claro" || got.Organization != "Claro S.A." || got.ASN != 12345 {
		t.Fatalf("identificação incorreta: %+v", got)
	}
}

func TestHTTPProviderRejectsUnsuccessfulOrInvalidResponse(t *testing.T) {
	tests := []struct {
		name string
		body string
	}{
		{name: "falha do provedor", body: `{"success":false,"message":"Reserved range"}`},
		{name: "IP inválido", body: `{"success":true,"ip":"not-an-ip","connection":{"isp":"ISP"}}`},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				_, _ = io.WriteString(w, test.body)
			}))
			defer server.Close()

			provider := &HTTPProvider{endpoint: server.URL, client: server.Client()}
			if _, err := provider.Lookup(context.Background()); err == nil {
				t.Fatal("esperado erro para resposta inválida")
			}
		})
	}
}

func TestMonitorRefreshRespectsCooldown(t *testing.T) {
	calls := 0
	lookup := lookupFunc(func(context.Context) (Identity, error) {
		calls++
		return Identity{IP: "203.0.113.10", ISP: "Claro"}, nil
	})
	monitor := NewMonitor(lookup, 0, slog.New(slog.NewTextHandler(io.Discard, nil)))

	if _, err := monitor.Refresh(context.Background()); err != nil {
		t.Fatalf("primeira atualização falhou: %v", err)
	}

	remaining, err := monitor.Refresh(context.Background())
	if !errors.Is(err, ErrRefreshCooldown) {
		t.Fatalf("erro = %v, esperado ErrRefreshCooldown", err)
	}
	if remaining <= 0 || remaining > RefreshCooldown {
		t.Fatalf("tempo restante inesperado: %v", remaining)
	}
	if calls != 1 {
		t.Fatalf("consultas = %d, esperado 1", calls)
	}
}

func TestMonitorRetainsLastGoodResultAsStale(t *testing.T) {
	fail := false
	lookup := lookupFunc(func(context.Context) (Identity, error) {
		if fail {
			return Identity{}, errors.New("consulta indisponível")
		}
		return Identity{IP: "203.0.113.10", ISP: "Claro", ASN: 12345}, nil
	})
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	monitor := NewMonitor(lookup, 0, logger)

	monitor.Check(context.Background())
	first := monitor.Snapshot()
	if !first.Available || first.Stale || first.IP != "203.0.113.10" || first.ISP != "Claro" {
		t.Fatalf("snapshot inicial incorreto: %+v", first)
	}

	fail = true
	monitor.Check(context.Background())
	stale := monitor.Snapshot()
	if !stale.Available || !stale.Stale || stale.IP != first.IP || stale.ISP != first.ISP {
		t.Fatalf("último resultado não foi preservado como desatualizado: %+v", stale)
	}
	if stale.CheckedAt.IsZero() {
		t.Fatalf("timestamp da última consulta não foi preservado: %+v", stale.CheckedAt)
	}
}
