package metrics

import (
	"math"
	"testing"
	"time"
)

func approx(a, b float64) bool { return math.Abs(a-b) < 1e-6 }

func TestSummarizeEmpty(t *testing.T) {
	s := Summarize(nil)
	if s.HasData {
		t.Fatalf("esperado HasData=false para janela vazia")
	}
	if s.Sent != 0 || s.Received != 0 || s.Lost != 0 {
		t.Fatalf("janela vazia deve ter contadores zerados, obtido %+v", s)
	}
}

func TestSummarizeBasic(t *testing.T) {
	ms := time.Millisecond
	base := time.Unix(1_700_000_000, 0)

	samples := []Sample{
		{TS: base, RTT: 10 * ms, Success: true},
		{TS: base.Add(1 * time.Second), RTT: 20 * ms, Success: true},
		{TS: base.Add(2 * time.Second), RTT: 0, Success: false},
		{TS: base.Add(3 * time.Second), RTT: 30 * ms, Success: true},
	}

	s := Summarize(samples)

	if !s.HasData {
		t.Fatal("esperado HasData=true")
	}
	if s.Sent != 4 || s.Received != 3 || s.Lost != 1 {
		t.Fatalf("contadores incorretos: %+v", s)
	}
	if !approx(s.LossPercent, 25) {
		t.Fatalf("perda esperada 25%%, obtido %v", s.LossPercent)
	}
	if !approx(s.MinMs, 10) || !approx(s.MaxMs, 30) {
		t.Fatalf("min/max incorretos: min=%v max=%v", s.MinMs, s.MaxMs)
	}
	if !approx(s.AvgMs, 20) {
		t.Fatalf("média esperada 20ms, obtido %v", s.AvgMs)
	}
	// |20-10| + |30-20| = 20, média = 10ms
	if !approx(s.JitterMs, 10) {
		t.Fatalf("jitter esperado 10ms, obtido %v", s.JitterMs)
	}
}

func TestSummarizeAllLost(t *testing.T) {
	s := Summarize([]Sample{
		{Success: false}, {Success: false},
	})
	if !s.HasData {
		t.Fatal("houve envio, logo HasData deve ser true")
	}
	if s.Received != 0 {
		t.Fatalf("nenhuma resposta esperada, obtido %d", s.Received)
	}
	if !approx(s.LossPercent, 100) {
		t.Fatalf("perda esperada 100%%, obtido %v", s.LossPercent)
	}
	if s.MinMs != 0 || s.MaxMs != 0 || s.AvgMs != 0 || s.JitterMs != 0 {
		t.Fatalf("sem respostas, latências devem ser zero: %+v", s)
	}
}

func TestSummarizeSingleSuccessHasNoJitter(t *testing.T) {
	s := Summarize([]Sample{{RTT: 15 * time.Millisecond, Success: true}})
	if !approx(s.JitterMs, 0) {
		t.Fatalf("jitter precisa de duas respostas, obtido %v", s.JitterMs)
	}
	if !approx(s.AvgMs, 15) || !approx(s.MinMs, 15) || !approx(s.MaxMs, 15) {
		t.Fatalf("estatísticas de amostra única incorretas: %+v", s)
	}
}

func TestMerge(t *testing.T) {
	ms := time.Millisecond
	a := Summarize([]Sample{
		{RTT: 10 * ms, Success: true},
		{RTT: 20 * ms, Success: true},
		{Success: false},
	})
	b := Summarize([]Sample{
		{RTT: 100 * ms, Success: true},
	})

	m := Merge(a, b)

	if !m.HasData {
		t.Fatal("esperado HasData=true")
	}
	if m.Sent != 4 || m.Received != 3 || m.Lost != 1 {
		t.Fatalf("contadores agregados incorretos: %+v", m)
	}
	if !approx(m.LossPercent, 25) {
		t.Fatalf("perda agregada esperada 25%%, obtido %v", m.LossPercent)
	}
	if !approx(m.MinMs, 10) || !approx(m.MaxMs, 100) {
		t.Fatalf("min/max agregados incorretos: min=%v max=%v", m.MinMs, m.MaxMs)
	}
	// (10+20+100)/3 = 43.333...
	if !approx(m.AvgMs, 130.0/3.0) {
		t.Fatalf("média agregada incorreta: %v", m.AvgMs)
	}
}

func TestMergeIgnoresEmpty(t *testing.T) {
	m := Merge(Summary{}, Summary{})
	if m.HasData {
		t.Fatal("resumos sem dados não devem produzir HasData=true")
	}
}
