package monitor

import (
	"time"

	"ravo-monitor/internal/metrics"
)

// Ring é um buffer circular de amostras mantido em memória para consultas
// rápidas do estado recente, sem tocar no banco.
type Ring struct {
	buf  []metrics.Sample
	next int
	size int
}

// NewRing cria um buffer circular com a capacidade informada.
func NewRing(capacity int) *Ring {
	if capacity < 1 {
		capacity = 1
	}
	return &Ring{buf: make([]metrics.Sample, capacity)}
}

// Add insere uma amostra, descartando a mais antiga quando cheio.
func (r *Ring) Add(s metrics.Sample) {
	r.buf[r.next] = s
	r.next = (r.next + 1) % len(r.buf)
	if r.size < len(r.buf) {
		r.size++
	}
}

// Snapshot devolve as amostras em ordem cronológica (mais antiga → mais recente).
func (r *Ring) Snapshot() []metrics.Sample {
	out := make([]metrics.Sample, 0, r.size)
	start := (r.next - r.size + len(r.buf)) % len(r.buf)
	for i := 0; i < r.size; i++ {
		out = append(out, r.buf[(start+i)%len(r.buf)])
	}
	return out
}

// Since devolve as amostras com carimbo igual ou posterior ao instante
// informado, em ordem cronológica. É a base da janela móvel de avaliação: o
// histórico bruto permanece no buffer e apenas as amostras antigas são
// descartadas do cálculo.
func (r *Ring) Since(cutoff time.Time) []metrics.Sample {
	out := make([]metrics.Sample, 0, r.size)
	start := (r.next - r.size + len(r.buf)) % len(r.buf)
	for i := 0; i < r.size; i++ {
		sample := r.buf[(start+i)%len(r.buf)]
		if sample.TS.Before(cutoff) {
			continue
		}
		out = append(out, sample)
	}
	return out
}
