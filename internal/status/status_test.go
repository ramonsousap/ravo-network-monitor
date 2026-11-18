package status

import (
	"testing"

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

func TestOverallState(t *testing.T) {
	th := testThresholds()

	cases := []struct {
		name    string
		s       metrics.Summary
		wanDown bool
		want    State
	}{
		{"sem dados", metrics.Summary{}, false, StateNoData},
		{"saudável", metrics.Summary{HasData: true, Sent: 10, Received: 10, AvgMs: 12, JitterMs: 1}, false, StateOnline},
		{"degradado", metrics.Summary{HasData: true, Sent: 10, Received: 10, AvgMs: 200, JitterMs: 80}, false, StateInstability},
		{"wan confirmada offline", metrics.Summary{HasData: true, Sent: 10, Received: 10, AvgMs: 12}, true, StateOffline},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := OverallState(tc.s, tc.wanDown, th); got != tc.want {
				t.Fatalf("OverallState = %q, esperado %q", got, tc.want)
			}
		})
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
