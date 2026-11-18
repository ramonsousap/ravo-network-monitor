package config

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func writeConfig(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("escrevendo configuração: %v", err)
	}
	return path
}

func TestLoadDefaultsWithoutFile(t *testing.T) {
	cfg, err := Load("")
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.PingInterval.Std() != 3*time.Second {
		t.Fatalf("ping_interval padrão incorreto: %v", cfg.PingInterval.Std())
	}
	if cfg.PingTimeout.Std() != 2*time.Second {
		t.Fatalf("ping_timeout padrão incorreto: %v", cfg.PingTimeout.Std())
	}
	if cfg.LiveWindow.Std() != 15*time.Minute {
		t.Fatalf("live_window padrão incorreto: %v", cfg.LiveWindow.Std())
	}
	if cfg.RawRetention.Std() != time.Hour {
		t.Fatalf("raw_retention padrão incorreto: %v", cfg.RawRetention.Std())
	}
	if cfg.IncidentRetention.Std() != 720*time.Hour {
		t.Fatalf("incident_retention padrão incorreto: %v", cfg.IncidentRetention.Std())
	}
	if cfg.Dashboard.RefreshCards.Std() != 3*time.Second || cfg.Dashboard.RefreshCharts.Std() != 15*time.Second {
		t.Fatalf("intervalos do dashboard padrão incorretos: %+v", cfg.Dashboard)
	}
	if len(cfg.Targets) != 4 {
		t.Fatalf("esperado 4 destinos padrão, obtido %d", len(cfg.Targets))
	}
	if cfg.Targets[3].Kind != KindGateway {
		t.Fatalf("o último destino padrão deveria ser o gateway, obtido %q", cfg.Targets[3].Kind)
	}
	if cfg.Quality.Window.Std() != DefaultQualityWindow {
		t.Fatalf("quality.window padrão incorreto: %v", cfg.Quality.Window.Std())
	}
	if cfg.Quality.MinSamples != DefaultQualityMinSamples {
		t.Fatalf("quality.min_samples padrão incorreto: %d", cfg.Quality.MinSamples)
	}
	if cfg.Thresholds.LatencyMs != (Tier{Excellent: 50, Good: 100, Unstable: 180}) {
		t.Fatalf("limiares de latência padrão incorretos: %+v", cfg.Thresholds.LatencyMs)
	}
	if cfg.Thresholds.JitterMs != (Tier{Excellent: 10, Good: 30, Unstable: 60}) {
		t.Fatalf("limiares de jitter padrão incorretos: %+v", cfg.Thresholds.JitterMs)
	}
	if cfg.Thresholds.LossPercent != (Tier{Excellent: 2, Good: 3, Unstable: 5}) {
		t.Fatalf("limiares de perda padrão incorretos: %+v", cfg.Thresholds.LossPercent)
	}
	if cfg.IncidentPolicy.ConfirmFailures != 3 || cfg.IncidentPolicy.WanQuorum != 2 || cfg.IncidentPolicy.RecoverSuccesses != 3 {
		t.Fatalf("política de incidentes padrão incorreta: %+v", cfg.IncidentPolicy)
	}
}

func TestLoadKeepsQualityDefaultsWhenOmitted(t *testing.T) {
	// Arquivos de configuração antigos, sem o bloco "quality", continuam
	// válidos e recebem os valores padrão.
	path := writeConfig(t, `{
		"thresholds": {
			"latency_ms": { "excellent": 50, "good": 100, "unstable": 180 }
		}
	}`)

	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Quality.Window.Std() != DefaultQualityWindow {
		t.Fatalf("quality.window deve assumir o padrão: %v", cfg.Quality.Window.Std())
	}
	if cfg.Quality.RecoverAfter.Std() != DefaultQualityRecoverAfter {
		t.Fatalf("quality.recover_after deve assumir o padrão: %v", cfg.Quality.RecoverAfter.Std())
	}
}

func TestQualityWindowCannotExceedLiveWindow(t *testing.T) {
	path := writeConfig(t, `{
		"live_window": "30s",
		"quality": { "window": "1m" }
	}`)

	if _, err := Load(path); err == nil {
		t.Fatal("esperado erro quando quality.window excede live_window")
	}
}

func TestLoadFileOverridesAndKeepsDefaults(t *testing.T) {
	path := writeConfig(t, `{
		"listen_addr": ":9090",
		"ping_interval": "2s",
		"targets": [
			{ "name": "Externo", "address": "10.0.0.1" }
		]
	}`)

	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.ListenAddr != ":9090" {
		t.Fatalf("listen_addr = %q", cfg.ListenAddr)
	}
	if cfg.PingInterval.Std() != 2*time.Second {
		t.Fatalf("ping_interval = %v", cfg.PingInterval.Std())
	}
	if len(cfg.Targets) != 1 {
		t.Fatalf("esperado 1 destino, obtido %d", len(cfg.Targets))
	}
	if cfg.Targets[0].Kind != KindExternal {
		t.Fatalf("tipo omitido deveria assumir external, obtido %q", cfg.Targets[0].Kind)
	}
	// Campos não informados mantêm o padrão.
	if cfg.RawRetention.Std() != time.Hour {
		t.Fatalf("raw_retention padrão não preservado: %v", cfg.RawRetention.Std())
	}
}

func TestLoadRejectsInvalid(t *testing.T) {
	cases := map[string]string{
		"campo desconhecido": `{"campo_inexistente": 1}`,
		"duração inválida":   `{"ping_interval": "abc"}`,
		"sem destinos":       `{"targets": []}`,
		"endereço inválido":  `{"targets": [{"name":"X","address":"nao-e-ip"}]}`,
		"tipo inválido":      `{"targets": [{"name":"X","address":"1.1.1.1","kind":"qualquer"}]}`,
		"timeout maior":      `{"ping_interval":"1s","ping_timeout":"2s"}`,
		"nome duplicado":     `{"targets":[{"name":"X","address":"1.1.1.1"},{"name":"X","address":"8.8.8.8"}]}`,
	}

	for name, content := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := Load(writeConfig(t, content)); err == nil {
				t.Fatalf("esperado erro para o caso %q", name)
			}
		})
	}
}
