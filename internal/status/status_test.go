package status

import (
	"testing"
	"time"

	"ravo-monitor/internal/config"
	"ravo-monitor/internal/metrics"
)

func testThresholds() config.Thresholds {
	return config.Thresholds{
		LatencyMs:   config.Tier{Excellent: 30, Good: 80, Unstable: 150},
		JitterMs:    config.Tier{Excellent: 5, Good: 20, Unstable: 50},
		LossPercent: config.Tier{Excellent: 0, Good: 1, Unstable: 5},
	}
}

func TestClassifySummary(t *testing.T) {
	th := testThresholds()

	cases := []struct {
		name string
		s    metrics.Summary
		want Quality
	}{
		{
			name: "sem dados",
			s:    metrics.Summary{},
			want: Quality{LevelNoData, LevelNoData, LevelNoData, LevelNoData},
		},
		{
			name: "tudo excelente",
			s:    metrics.Summary{HasData: true, Sent: 10, Received: 10, AvgMs: 10, JitterMs: 1, LossPercent: 0},
			want: Quality{LevelExcellent, LevelExcellent, LevelExcellent, LevelExcellent},
		},
		{
			name: "perda domina",
			s:    metrics.Summary{HasData: true, Sent: 10, Received: 9, AvgMs: 10, JitterMs: 1, LossPercent: 10},
			want: Quality{LevelExcellent, LevelExcellent, LevelBad, LevelBad},
		},
		{
			name: "latência instável",
			s:    metrics.Summary{HasData: true, Sent: 10, Received: 10, AvgMs: 120, JitterMs: 1, LossPercent: 0},
			want: Quality{LevelUnstable, LevelExcellent, LevelExcellent, LevelUnstable},
		},
		{
			name: "todas as respostas perdidas",
			s:    metrics.Summary{HasData: true, Sent: 10, Received: 0, LossPercent: 100},
			want: Quality{LevelNoData, LevelNoData, LevelBad, LevelOffline},
		},
		{
			name: "single resposta não tem jitter",
			s:    metrics.Summary{HasData: true, Sent: 1, Received: 1, AvgMs: 10, LossPercent: 0},
			want: Quality{LevelExcellent, LevelNoData, LevelExcellent, LevelExcellent},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := Classify(tc.s, th); got != tc.want {
				t.Fatalf("Classify = %+v, esperado %+v", got, tc.want)
			}
		})
	}
}

func TestStateFor(t *testing.T) {
	cases := []struct {
		name    string
		q       Quality
		wanDown bool
		want    State
	}{
		{"sem classificação", Quality{}, false, StateNoData},
		{"saudável", Quality{LevelExcellent, LevelExcellent, LevelExcellent, LevelExcellent}, false, StateOnline},
		{"bom", Quality{LevelGood, LevelGood, LevelGood, LevelGood}, false, StateOnline},
		{"instável", Quality{LevelUnstable, LevelGood, LevelGood, LevelUnstable}, false, StateInstability},
		{"degradado", Quality{LevelBad, LevelBad, LevelBad, LevelBad}, false, StateInstability},
		{"wan confirmada offline ignora a qualidade", Quality{LevelExcellent, LevelExcellent, LevelExcellent, LevelExcellent}, true, StateOffline},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := StateFor(tc.q, tc.wanDown); got != tc.want {
				t.Fatalf("StateFor = %q, esperado %q", got, tc.want)
			}
		})
	}
}

func TestClassifyWindowRequiresMinSamples(t *testing.T) {
	th := testThresholds()
	s := metrics.Summary{HasData: true, Sent: 5, Received: 5, AvgMs: 10, JitterMs: 1}

	if got := ClassifyWindow(s, th, 10); got.Overall != LevelNoData {
		t.Fatalf("com poucas amostras = %+v, esperado sem dados", got)
	}
	if got := ClassifyWindow(s, th, 5); got.Overall != LevelExcellent {
		t.Fatalf("com amostras suficientes = %+v, esperado excelente", got)
	}
	// Sem mínimo configurado, a classificação normal é aplicada.
	if got := ClassifyWindow(s, th, 0); got.Overall != LevelExcellent {
		t.Fatalf("sem mínimo = %+v, esperado excelente", got)
	}
}

func TestSteadyHysteresis(t *testing.T) {
	base := time.Unix(0, 0)
	const degrade, recover = 20 * time.Second, 60 * time.Second

	excellent := Quality{LevelExcellent, LevelExcellent, LevelExcellent, LevelExcellent}
	unstable := Quality{LevelUnstable, LevelUnstable, LevelUnstable, LevelUnstable}

	var s Steady
	if got := s.Observe(excellent, base, degrade, recover); got != excellent {
		t.Fatalf("estado inicial = %+v, esperado %+v", got, excellent)
	}

	// Uma única janela pior não rebaixa de imediato.
	if got := s.Observe(unstable, base.Add(time.Second), degrade, recover); got != excellent {
		t.Fatalf("piora isolada rebaixou o estado: %+v", got)
	}
	// Evidência mantida por menos que o tempo exigido também não rebaixa.
	if got := s.Observe(unstable, base.Add(10*time.Second), degrade, recover); got != excellent {
		t.Fatalf("evidência insuficiente rebaixou o estado: %+v", got)
	}
	// Persistindo pelo tempo de degradação, o estado é rebaixado.
	if got := s.Observe(unstable, base.Add(21*time.Second), degrade, recover); got != unstable {
		t.Fatalf("piora persistente não rebaixou o estado: %+v", got)
	}

	// A recuperação exige estabilidade pelo tempo configurado.
	if got := s.Observe(excellent, base.Add(30*time.Second), degrade, recover); got != unstable {
		t.Fatalf("recuperação imediata não deveria ocorrer: %+v", got)
	}
	if got := s.Observe(excellent, base.Add(60*time.Second), degrade, recover); got != unstable {
		t.Fatalf("recuperação antes do tempo não deveria ocorrer: %+v", got)
	}
	if got := s.Observe(excellent, base.Add(91*time.Second), degrade, recover); got != excellent {
		t.Fatalf("recuperação estável não ocorreu: %+v", got)
	}
}

func TestSteadyOfflineAppliesImmediately(t *testing.T) {
	base := time.Unix(0, 0)
	excellent := Quality{LevelExcellent, LevelExcellent, LevelExcellent, LevelExcellent}
	// Janela inteira sem respostas: evidência forte de queda.
	offline := Quality{LevelNoData, LevelNoData, LevelBad, LevelOffline}

	var s Steady
	s.Observe(excellent, base, 20*time.Second, 60*time.Second)
	if got := s.Observe(offline, base.Add(time.Second), 20*time.Second, 60*time.Second); got != offline {
		t.Fatalf("janela sem respostas deveria aplicar de imediato: %+v", got)
	}
}

func TestSteadyIgnoresEmptyWindow(t *testing.T) {
	base := time.Unix(0, 0)
	excellent := Quality{LevelExcellent, LevelExcellent, LevelExcellent, LevelExcellent}

	var s Steady
	s.Observe(excellent, base, 20*time.Second, 60*time.Second)
	if got := s.Observe(noData(), base.Add(time.Minute), 20*time.Second, 60*time.Second); got != excellent {
		t.Fatalf("janela sem dados não deveria alterar o estado: %+v", got)
	}
}

func TestClassifyBoundsAreInclusive(t *testing.T) {
	tier := config.Tier{Excellent: 30, Good: 80, Unstable: 150}

	cases := map[float64]Level{
		30:   LevelExcellent,
		30.1: LevelGood,
		80:   LevelGood,
		150:  LevelUnstable,
		151:  LevelBad,
	}
	for value, want := range cases {
		if got := Latency(value, tier); got != want {
			t.Fatalf("Latency(%v) = %q, esperado %q", value, got, want)
		}
	}
}
