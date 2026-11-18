// Package icmp implementa a medição de latência via ICMP utilizando um único
// socket para todos os destinos.
//
// No Linux, abrir um socket ICMP cru ("ip4:icmp") exige a capability
// CAP_NET_RAW (ou execução como root). O serviço systemd concede essa
// capability a um usuário dedicado, sem escalar privilégios.
package icmp

import (
	"context"
	"errors"
	"fmt"
	"math/rand"
	"net"
	"sync"
	"sync/atomic"
	"time"

	xnet "golang.org/x/net/icmp"
	"golang.org/x/net/ipv4"
)

// protocolICMP é o número de protocolo do ICMPv4.
const protocolICMP = 1

// ErrTimeout indica que nenhuma resposta chegou dentro do prazo.
var ErrTimeout = errors.New("icmp: tempo esgotado sem resposta")

// ErrClosed indica que o prober foi encerrado.
var ErrClosed = errors.New("icmp: prober encerrado")

// payload é o conteúdo enviado no echo request (56 bytes, igual ao ping padrão).
var payload = make([]byte, 56)

// Prober envia echo requests e correlaciona as respostas em um único socket.
// É seguro para uso concorrente.
type Prober struct {
	conn *xnet.PacketConn
	id   uint16
	seq  atomic.Uint32

	mu      sync.Mutex
	waiters map[uint32]chan time.Time

	closeOnce sync.Once
	done      chan struct{}
	loopDone  chan struct{}
}

// NewProber abre o socket ICMP e inicia o laço de leitura das respostas.
func NewProber() (*Prober, error) {
	conn, err := xnet.ListenPacket("ip4:icmp", "0.0.0.0")
	if err != nil {
		return nil, fmt.Errorf("abrindo socket ICMP (requer CAP_NET_RAW ou root): %w", err)
	}

	p := &Prober{
		conn:     conn,
		id:       uint16(rand.Intn(0xffff)),
		waiters:  make(map[uint32]chan time.Time),
		done:     make(chan struct{}),
		loopDone: make(chan struct{}),
	}
	go p.readLoop()
	return p, nil
}

// Ping envia um echo request para addr e devolve o RTT medido.
func (p *Prober) Ping(ctx context.Context, addr string, timeout time.Duration) (time.Duration, error) {
	dst, err := net.ResolveIPAddr("ip4", addr)
	if err != nil {
		return 0, fmt.Errorf("resolvendo %q: %w", addr, err)
	}

	// A chave combina o identificador do prober com a sequência, garantindo
	// correlação única entre requisição e resposta.
	seq := uint16(p.seq.Add(1))
	key := uint32(p.id)<<16 | uint32(seq)

	reply := make(chan time.Time, 1)
	p.mu.Lock()
	p.waiters[key] = reply
	p.mu.Unlock()
	defer func() {
		p.mu.Lock()
		delete(p.waiters, key)
		p.mu.Unlock()
	}()

	msg := xnet.Message{
		Type: ipv4.ICMPTypeEcho,
		Code: 0,
		Body: &xnet.Echo{ID: int(p.id), Seq: int(seq), Data: payload},
	}
	raw, err := msg.Marshal(nil)
	if err != nil {
		return 0, fmt.Errorf("montando pacote ICMP: %w", err)
	}

	start := time.Now()
	if _, err := p.conn.WriteTo(raw, dst); err != nil {
		return 0, fmt.Errorf("enviando echo request: %w", err)
	}

	timer := time.NewTimer(timeout)
	defer timer.Stop()

	select {
	case received := <-reply:
		if rtt := received.Sub(start); rtt > 0 {
			return rtt, nil
		}
		return 0, nil
	case <-timer.C:
		return 0, ErrTimeout
	case <-ctx.Done():
		return 0, ctx.Err()
	case <-p.done:
		return 0, ErrClosed
	}
}

// readLoop recebe as respostas e entrega o instante de chegada ao solicitante.
func (p *Prober) readLoop() {
	defer close(p.loopDone)

	buf := make([]byte, 1500)
	for {
		select {
		case <-p.done:
			return
		default:
		}

		// O deadline curto permite verificar o encerramento periodicamente.
		_ = p.conn.SetReadDeadline(time.Now().Add(time.Second))

		n, _, err := p.conn.ReadFrom(buf)
		if err != nil {
			select {
			case <-p.done:
				return
			default:
			}
			var netErr net.Error
			if errors.As(err, &netErr) && netErr.Timeout() {
				continue
			}
			// Erro inesperado: evitar laço ocupado antes de tentar novamente.
			time.Sleep(50 * time.Millisecond)
			continue
		}

		msg, err := xnet.ParseMessage(protocolICMP, buf[:n])
		if err != nil {
			continue
		}
		if msg.Type != ipv4.ICMPTypeEchoReply {
			continue
		}
		echo, ok := msg.Body.(*xnet.Echo)
		if !ok {
			continue
		}

		key := uint32(echo.ID)<<16 | uint32(echo.Seq)

		p.mu.Lock()
		ch := p.waiters[key]
		p.mu.Unlock()
		if ch == nil {
			continue
		}
		select {
		case ch <- time.Now():
		default:
		}
	}
}

// Close encerra o socket e o laço de leitura.
func (p *Prober) Close() error {
	p.closeOnce.Do(func() {
		close(p.done)
		_ = p.conn.Close()
	})
	<-p.loopDone
	return nil
}
