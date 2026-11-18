// Package status classifica a qualidade do link e determina o estado geral
// exibido no dashboard.
//
// A qualidade da internet é avaliada exclusivamente a partir dos destinos
// externos. O gateway do pfSense serve apenas para verificar a comunicação com
// o firewall e nunca é usado, sozinho, para classificar a WAN.
package status

import (
	"time"

	"ravo-monitor/internal/config"
	"ravo-monitor/internal/metrics"
)

// Level é o grau de qualidade de uma dimensão (latência, jitter ou perda).
type Level string

const (
	// LevelNoData indica que não há medições suficientes para classificar.
	LevelNoData Level = "no_data"
	// LevelExcellent indica qualidade ótima.
	LevelExcellent Level = "excellent"
	// LevelGood indica qualidade adequada.
	LevelGood Level = "good"
	// LevelUnstable indica degradação perceptível.
	LevelUnstable Level = "unstable"
	// LevelBad indica qualidade ruim.
	LevelBad Level = "bad"
	// LevelOffline indica ausência total de respostas.
	LevelOffline Level = "offline"
)

// severity ordena os níveis do melhor (1) para o pior (5). Níveis sem dados
// têm severidade zero e não influenciam uma classificação agregada.
func severity(l Level) int {
	switch l {
	case LevelExcellent:
		return 1
	case LevelGood:
		return 2
	case LevelUnstable:
		return 3
	case LevelBad:
		return 4
	case LevelOffline:
		return 5
	default:
		return 0
	}
}

// worst devolve o mais grave entre dois níveis.
func worst(a, b Level) Level {
	if severity(a) >= severity(b) {
		return a
	}
	return b
}

// classify aplica os limites de um tier: valores menores indicam melhor
// qualidade e cada limite é inclusivo.
func classify(value float64, t config.Tier) Level {
	switch {
	case value <= t.Excellent:
		return LevelExcellent
	case value <= t.Good:
		return LevelGood
	case value <= t.Unstable:
		return LevelUnstable
	default:
		return LevelBad
	}
}

// Latency classifica a latência média, em milissegundos.
func Latency(avgMs float64, t config.Tier) Level { return classify(avgMs, t) }

// Jitter classifica o jitter, em milissegundos.
func Jitter(ms float64, t config.Tier) Level { return classify(ms, t) }

// Loss classifica a perda de pacotes, em percentual.
func Loss(percent float64, t config.Tier) Level { return classify(percent, t) }

// Quality reúne a classificação das três dimensões e a geral.
type Quality struct {
	Latency Level `json:"latency"`
	Jitter  Level `json:"jitter"`
	Loss    Level `json:"loss"`
	Overall Level `json:"overall"`
}

// noData é a classificação devolvida quando não há medições suficientes.
func noData() Quality {
	return Quality{LevelNoData, LevelNoData, LevelNoData, LevelNoData}
}

// Classify avalia um resumo agregado conforme os limiares configurados.
//
// A classificação geral é a pior entre as dimensões disponíveis. Quando há
// medições, mas nenhuma resposta, o resultado é offline.
func Classify(s metrics.Summary, th config.Thresholds) Quality {
	if !s.HasData {
		return noData()
	}

	var q Quality

	if s.Received > 0 {
		q.Latency = Latency(s.AvgMs, th.LatencyMs)
	} else {
		q.Latency = LevelNoData
	}

	// O jitter exige ao menos duas respostas para existir.
	if s.Received >= 2 {
		q.Jitter = Jitter(s.JitterMs, th.JitterMs)
	} else {
		q.Jitter = LevelNoData
	}

	q.Loss = Loss(s.LossPercent, th.LossPercent)

	q.Overall = LevelNoData
	for _, l := range []Level{q.Latency, q.Jitter, q.Loss} {
		q.Overall = worst(q.Overall, l)
	}
	if s.Received == 0 {
		q.Overall = LevelOffline
	}
	return q
}

// ClassifyWindow avalia a janela móvel de qualidade.
//
// Quando a janela ainda não reúne o mínimo de medições configurado, o
// resultado é "sem dados": conclusões não devem ser tiradas de amostras
// insuficientes.
func ClassifyWindow(s metrics.Summary, th config.Thresholds, minSamples int) Quality {
	if minSamples > 0 && s.Sent < minSamples {
		return noData()
	}
	return Classify(s, th)
}

// Steady aplica histerese à classificação da qualidade.
//
// O nível exibido só é rebaixado após a janela móvel apontar uma qualidade
// pior de forma consistente durante o tempo de degradação, e só é elevado após
// a janela apontar uma qualidade melhor de forma estável durante o tempo de
// recuperação. A histerese atua apenas sobre a qualidade: uma interrupção
// confirmada da conectividade continua sendo reportada de imediato.
//
// As diferenças que não alteram a gravidade geral (por exemplo, um único
// indicador) são aplicadas na hora, para que os indicadores e o estado geral
// permaneçam coerentes entre si.
type Steady struct {
	cur       Quality
	candidate Quality
	since     time.Time
}

// Current devolve a classificação estável corrente.
func (s *Steady) Current() Quality {
	if s.cur == (Quality{}) {
		return noData()
	}
	return s.cur
}

// Observe recebe a classificação instantânea da janela móvel e devolve a
// classificação estável no instante informado. Uma janela sem dados não altera
// a referência corrente.
func (s *Steady) Observe(raw Quality, now time.Time, degradeAfter, recoverAfter time.Duration) Quality {
	if raw.Overall == LevelNoData {
		return s.Current()
	}

	// Primeira classificação: não há referência anterior a preservar.
	if s.cur == (Quality{}) {
		s.cur, s.candidate, s.since = raw, raw, time.Time{}
		return s.cur
	}

	// Mesmo nível, diferença que não muda a gravidade geral, ou uma janela
	// inteira sem nenhuma resposta (evidência forte de queda): aplica de
	// imediato. A histerese existe para filtrar oscilações pontuais, não para
	// esconder uma falha real e persistente.
	if raw == s.cur || severity(raw.Overall) == severity(s.cur.Overall) || raw.Overall == LevelOffline {
		s.cur, s.candidate, s.since = raw, raw, time.Time{}
		return s.cur
	}

	// A evidência ainda não se manteve: reinicia a contagem.
	if s.candidate != raw {
		s.candidate, s.since = raw, now
		return s.cur
	}

	need := recoverAfter
	if severity(raw.Overall) > severity(s.cur.Overall) {
		need = degradeAfter
	}
	if need <= 0 || now.Sub(s.since) >= need {
		s.cur, s.candidate, s.since = raw, raw, time.Time{}
	}
	return s.cur
}

// State é o estado geral exibido no topo do dashboard.
type State string

const (
	// StateOnline indica link saudável.
	StateOnline State = "ONLINE"
	// StateInstability indica degradação sem queda total.
	StateInstability State = "INSTABILIDADE"
	// StateOffline indica indisponibilidade confirmada da WAN.
	StateOffline State = "OFFLINE"
	// StateNoData indica que ainda não há medições.
	StateNoData State = "SEM DADOS"
)

// StateFor determina o estado geral a partir da classificação estável da
// qualidade e da conectividade confirmada pela política de incidentes.
//
// Conectividade e qualidade são independentes: o estado só é OFFLINE quando a
// indisponibilidade foi confirmada pela política de incidentes. Uma qualidade
// baixa, sem queda confirmada, resulta em INSTABILIDADE — nunca offline.
func StateFor(q Quality, wanDown bool) State {
	if wanDown {
		return StateOffline
	}
	switch {
	case severity(q.Overall) == 0:
		// Sem nível definido (inclui "sem dados"): nada a classificar.
		return StateNoData
	case severity(q.Overall) >= severity(LevelUnstable):
		return StateInstability
	default:
		return StateOnline
	}
}
