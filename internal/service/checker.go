// Package service verifica sites e serviços monitorados por HTTP, HTTPS,
// ICMP ou conexão TCP.
//
// Diferente da medição dos destinos, que avalia a qualidade do link, estas
// verificações respondem se uma ferramenta específica está respondendo como o
// esperado. Por isso não influenciam a classificação da WAN nem os incidentes.
package service

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"time"

	"ravo-monitor/internal/config"
	"ravo-monitor/internal/icmp"
)

// maxBodyBytes limita a leitura do corpo das respostas HTTP.
const maxBodyBytes = 32 << 10

// maxRedirects limita o número de redirecionamentos seguidos em uma verificação.
const maxRedirects = 5

// Result é o resultado de uma verificação.
type Result struct {
	Success    bool
	Latency    time.Duration
	StatusCode int
	Detail     string
}

// Checker executa as verificações de serviços.
type Checker struct {
	icmp *icmp.Prober
	http *http.Client
}

// NewChecker cria um verificador. O prober ICMP pode ser nulo, caso em que
// apenas as verificações do tipo icmp ficam indisponíveis.
func NewChecker(prober *icmp.Prober) *Checker {
	return &Checker{
		icmp: prober,
		http: &http.Client{
			Transport: &http.Transport{
				DialContext:         (&net.Dialer{Timeout: 5 * time.Second}).DialContext,
				DisableKeepAlives:   true,
				MaxIdleConns:        2,
				TLSHandshakeTimeout: 10 * time.Second,
			},
			CheckRedirect: func(_ *http.Request, via []*http.Request) error {
				if len(via) >= maxRedirects {
					return errors.New("redirecionamentos em excesso")
				}
				return nil
			},
		},
	}
}

// Check executa a verificação do serviço informado.
func (c *Checker) Check(ctx context.Context, svc config.Service) Result {
	timeout := svc.Timeout.Std()
	if timeout <= 0 {
		timeout = config.DefaultServiceTimeout
	}

	switch svc.Kind {
	case config.ServiceHTTP, config.ServiceHTTPS:
		return c.checkHTTP(ctx, svc, timeout)
	case config.ServiceICMP:
		return c.checkICMP(ctx, svc, timeout)
	case config.ServiceTCP:
		return c.checkTCP(ctx, svc, timeout)
	default:
		return Result{Detail: "tipo de serviço não suportado"}
	}
}

// checkHTTP confirma que a URL responde com o código esperado.
func (c *Checker) checkHTTP(ctx context.Context, svc config.Service, timeout time.Duration) Result {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, svc.Target, nil)
	if err != nil {
		return Result{Detail: shortErr(err)}
	}
	req.Header.Set("User-Agent", "RavoMonitor/1.0")
	req.Header.Set("Accept", "*/*")

	start := time.Now()
	resp, err := c.http.Do(req)
	latency := time.Since(start)
	if err != nil {
		return Result{Latency: latency, Detail: shortErr(err)}
	}
	defer resp.Body.Close()
	// A latência mede o tempo até a resposta; o corpo é apenas descartado.
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxBodyBytes))

	result := Result{Latency: latency, StatusCode: resp.StatusCode}
	if svc.ExpectStatus > 0 {
		result.Success = resp.StatusCode == svc.ExpectStatus
	} else {
		result.Success = resp.StatusCode >= 200 && resp.StatusCode < 400
	}
	if !result.Success {
		result.Detail = fmt.Sprintf("resposta HTTP %d", resp.StatusCode)
	}
	return result
}

// checkICMP confirma que o host responde a um echo request.
func (c *Checker) checkICMP(ctx context.Context, svc config.Service, timeout time.Duration) Result {
	if c.icmp == nil {
		return Result{Detail: "medição ICMP indisponível"}
	}
	rtt, err := c.icmp.Ping(ctx, svc.Target, timeout)
	if err != nil {
		return Result{Detail: shortErr(err)}
	}
	return Result{Success: true, Latency: rtt}
}

// checkTCP confirma que a porta aceita uma conexão.
func (c *Checker) checkTCP(ctx context.Context, svc config.Service, timeout time.Duration) Result {
	start := time.Now()
	conn, err := (&net.Dialer{Timeout: timeout}).DialContext(ctx, "tcp", svc.Target)
	latency := time.Since(start)
	if err != nil {
		return Result{Latency: latency, Detail: shortErr(err)}
	}
	_ = conn.Close()
	return Result{Success: true, Latency: latency}
}

// shortErr limita o tamanho da mensagem de erro guardada como detalhe.
func shortErr(err error) string {
	const limit = 160
	msg := err.Error()
	if len(msg) > limit {
		msg = msg[:limit]
	}
	return msg
}
