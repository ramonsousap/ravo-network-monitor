// Package metrics calcula os indicadores de qualidade a partir das medições ICMP.
//
// Todas as funções trabalham sobre medições reais. Quando não há amostras
// suficientes, o resultado é marcado com HasData = false, e nenhum valor é
// inventado.
package metrics

import "time"

// Sample é uma medição ICMP individual.
type Sample struct {
	TS      time.Time
	RTT     time.Duration // zero quando não houve resposta
	Success bool
}

// Millis converte uma duração para milissegundos como número fracionário.
func Millis(d time.Duration) float64 {
	return float64(d) / float64(time.Millisecond)
}

// Summary agrega uma janela de amostras.
//
// Os campos não exportados guardam os acumuladores usados por Merge e são
// ignorados na serialização JSON.
type Summary struct {
	Sent        int     `json:"sent"`
	Received    int     `json:"received"`
	Lost        int     `json:"lost"`
	LossPercent float64 `json:"loss_percent"`
	MinMs       float64 `json:"min_ms"`
	MaxMs       float64 `json:"max_ms"`
	AvgMs       float64 `json:"avg_ms"`
	JitterMs    float64 `json:"jitter_ms"`
	HasData     bool    `json:"has_data"`

	sumNs    int64 // soma dos RTTs bem-sucedidos, em nanossegundos
	jitterNs int64 // soma das variações absolutas, em nanossegundos
	jitterN  int   // quantidade de variações consideradas
}

// Summarize calcula os indicadores de uma janela de amostras.
//
// Jitter: média de |RTT atual - RTT anterior| entre respostas consecutivas.
// Perdas não possuem RTT e por isso quebram a série: a variação é calculada
// entre duas respostas bem-sucedidas consecutivas. Trata-se de uma estimativa
// de variação de latência baseada em ICMP, e não do jitter RTP da RFC 3550.
func Summarize(samples []Sample) Summary {
	var s Summary
	if len(samples) == 0 {
		return s
	}
	s.HasData = true
	s.Sent = len(samples)

	havePrev := false
	var prev time.Duration

	for _, sm := range samples {
		if !sm.Success {
			s.Lost++
			continue
		}

		s.Received++
		if s.Received == 1 {
			s.MinMs = Millis(sm.RTT)
			s.MaxMs = Millis(sm.RTT)
		} else {
			if m := Millis(sm.RTT); m < s.MinMs {
				s.MinMs = m
			} else if m > s.MaxMs {
				s.MaxMs = m
			}
		}
		s.sumNs += int64(sm.RTT)

		if havePrev {
			d := sm.RTT - prev
			if d < 0 {
				d = -d
			}
			s.jitterNs += int64(d)
			s.jitterN++
		}
		prev = sm.RTT
		havePrev = true
	}

	if s.Sent > 0 {
		s.LossPercent = float64(s.Lost) / float64(s.Sent) * 100
	}
	if s.Received > 0 {
		s.AvgMs = float64(s.sumNs) / float64(s.Received) / float64(time.Millisecond)
	}
	if s.jitterN > 0 {
		s.JitterMs = float64(s.jitterNs) / float64(s.jitterN) / float64(time.Millisecond)
	}
	return s
}

// Merge combina resumos já calculados de vários destinos em um único resumo.
//
// Usado para produzir o indicador agregado da WAN a partir dos destinos
// externos. Perda, média e jitter são ponderados pelo volume real de amostras;
// mínimo e máximo são os extremos entre os resumos informados.
func Merge(list ...Summary) Summary {
	var out Summary
	haveMinMax := false

	for _, s := range list {
		if !s.HasData {
			continue
		}
		out.HasData = true
		out.Sent += s.Sent
		out.Received += s.Received
		out.Lost += s.Lost
		out.sumNs += s.sumNs
		out.jitterNs += s.jitterNs
		out.jitterN += s.jitterN

		if s.Received > 0 {
			if !haveMinMax {
				out.MinMs, out.MaxMs = s.MinMs, s.MaxMs
				haveMinMax = true
			}
			if s.MinMs < out.MinMs {
				out.MinMs = s.MinMs
			}
			if s.MaxMs > out.MaxMs {
				out.MaxMs = s.MaxMs
			}
		}
	}

	if out.Sent > 0 {
		out.LossPercent = float64(out.Lost) / float64(out.Sent) * 100
	}
	if out.Received > 0 {
		out.AvgMs = float64(out.sumNs) / float64(out.Received) / float64(time.Millisecond)
	}
	if out.jitterN > 0 {
		out.JitterMs = float64(out.jitterNs) / float64(out.jitterN) / float64(time.Millisecond)
	}
	return out
}
