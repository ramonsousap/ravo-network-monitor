package config

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// DefaultTimezone é o fuso usado quando nenhum outro é configurado.
const DefaultTimezone = "America/Sao_Paulo"

// Editable reúne os parâmetros que o administrador pode alterar em execução
// pela área administrativa.
//
// Os demais parâmetros (endereço de escuta, caminho do banco, tamanho do lote
// de gravação e intervalo de limpeza) fazem parte da configuração do sistema e
// são definidos no arquivo de configuração.
type Editable struct {
	CompanyName       string         `json:"company_name"`
	PortalName        string         `json:"portal_name"`
	Timezone          string         `json:"timezone"`
	PingInterval      Duration       `json:"ping_interval"`
	PingTimeout       Duration       `json:"ping_timeout"`
	RawRetention      Duration       `json:"raw_retention"`
	IncidentRetention Duration       `json:"incident_retention"`
	Thresholds        Thresholds     `json:"thresholds"`
	Quality           QualityConfig  `json:"quality"`
	IncidentPolicy    IncidentPolicy `json:"incident_policy"`
	Dashboard         Dashboard      `json:"dashboard"`
}

// Editable devolve a visão editável da configuração corrente.
func (c *Config) Editable() Editable {
	return Editable{
		CompanyName:       c.CompanyName,
		PortalName:        c.PortalName,
		Timezone:          c.Timezone,
		PingInterval:      c.PingInterval,
		PingTimeout:       c.PingTimeout,
		RawRetention:      c.RawRetention,
		IncidentRetention: c.IncidentRetention,
		Thresholds:        c.Thresholds,
		Quality:           c.Quality,
		IncidentPolicy:    c.IncidentPolicy,
		Dashboard:         c.Dashboard,
	}
}

// ApplyEditable valida e aplica os parâmetros editáveis.
//
// A validação é feita sobre uma cópia: quando há erro, a configuração corrente
// permanece exatamente como estava.
func (c *Config) ApplyEditable(e Editable) error {
	next := *c
	next.CompanyName = strings.TrimSpace(e.CompanyName)
	next.PortalName = strings.TrimSpace(e.PortalName)
	next.Timezone = strings.TrimSpace(e.Timezone)
	next.PingInterval = e.PingInterval
	next.PingTimeout = e.PingTimeout
	next.RawRetention = e.RawRetention
	next.IncidentRetention = e.IncidentRetention
	next.Thresholds = e.Thresholds
	next.Quality = e.Quality
	next.IncidentPolicy = e.IncidentPolicy
	next.Dashboard = e.Dashboard

	next.normalize()
	if err := next.Validate(); err != nil {
		return err
	}
	*c = next
	return nil
}

// WithTargets devolve uma cópia da configuração com outra lista de destinos.
func (c *Config) WithTargets(targets []Target) (*Config, error) {
	next := *c
	next.Targets = append([]Target(nil), targets...)
	next.normalize()
	if err := next.Validate(); err != nil {
		return nil, err
	}
	return &next, nil
}

// WithServices devolve uma cópia da configuração com outra lista de serviços.
func (c *Config) WithServices(services []Service) (*Config, error) {
	next := *c
	next.Services = append([]Service(nil), services...)
	next.normalize()
	if err := next.Validate(); err != nil {
		return nil, err
	}
	return &next, nil
}

// ValidateServices confere a lista de serviços monitorados.
//
// Diferente dos destinos, a lista pode ser vazia: um cliente pode não ter
// nenhum serviço específico para acompanhar.
func ValidateServices(services []Service) error {
	names := make(map[string]bool, len(services))
	for _, s := range services {
		name := strings.TrimSpace(s.Name)
		if name == "" {
			return errors.New("config: existe um serviço sem nome")
		}
		key := strings.ToLower(name)
		if names[key] {
			return fmt.Errorf("config: nome de serviço duplicado: %q", name)
		}
		names[key] = true

		if s.Interval <= 0 {
			return fmt.Errorf("config: o intervalo do serviço %q deve ser maior que zero", name)
		}
		if s.Timeout <= 0 {
			return fmt.Errorf("config: o tempo limite do serviço %q deve ser maior que zero", name)
		}
		if s.Timeout > s.Interval {
			return fmt.Errorf("config: o tempo limite do serviço %q não pode ser maior que o intervalo", name)
		}
		if s.ExpectStatus != 0 && (s.ExpectStatus < 100 || s.ExpectStatus > 599) {
			return fmt.Errorf("config: código HTTP esperado inválido no serviço %q: %d", name, s.ExpectStatus)
		}

		target := strings.TrimSpace(s.Target)
		if target == "" {
			return fmt.Errorf("config: o serviço %q não possui endereço", name)
		}
		if err := validateServiceTarget(name, target, s.Kind); err != nil {
			return err
		}
	}
	return nil
}

// validateServiceTarget confere o endereço de um serviço conforme o seu tipo.
//
// Restringir os esquemas aceitos a http e https evita que o cadastro de um
// serviço seja usado para acessar recursos locais do próprio servidor.
func validateServiceTarget(name, target string, kind ServiceKind) error {
	switch kind {
	case ServiceHTTP, ServiceHTTPS:
		u, err := url.Parse(target)
		if err != nil || u.Host == "" {
			return fmt.Errorf("config: endereço inválido no serviço %q: %q (esperado uma URL)", name, target)
		}
		if u.Scheme != string(kind) {
			return fmt.Errorf("config: o serviço %q é do tipo %s, mas o endereço usa o esquema %q",
				name, kind, u.Scheme)
		}
	case ServiceICMP:
		if net.ParseIP(target) == nil && !validHostname(target) {
			return fmt.Errorf("config: endereço inválido no serviço %q: %q (esperado um IP ou nome de host)", name, target)
		}
	case ServiceTCP:
		host, port, err := net.SplitHostPort(target)
		if err != nil || strings.TrimSpace(host) == "" {
			return fmt.Errorf("config: endereço inválido no serviço %q: %q (esperado host:porta)", name, target)
		}
		p, err := strconv.Atoi(port)
		if err != nil || p < 1 || p > 65535 {
			return fmt.Errorf("config: porta inválida no serviço %q: %q", name, port)
		}
	default:
		return fmt.Errorf("config: tipo inválido no serviço %q: %q (use http, https, icmp ou tcp)", name, kind)
	}
	return nil
}

// validHostname confere um nome de host no estilo DNS (rótulos alfanuméricos
// separados por ponto).
func validHostname(host string) bool {
	if host == "" || len(host) > 253 {
		return false
	}
	for _, label := range strings.Split(host, ".") {
		if label == "" || len(label) > 63 {
			return false
		}
		for i := 0; i < len(label); i++ {
			c := label[i]
			ok := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')
			if !ok && c != '-' {
				return false
			}
			if c == '-' && (i == 0 || i == len(label)-1) {
				return false
			}
		}
	}
	return true
}

// ValidateTargets confere a lista de destinos de monitoramento.
func ValidateTargets(targets []Target) error {
	if len(targets) == 0 {
		return errors.New("config: nenhum destino de monitoramento configurado")
	}

	names := make(map[string]bool, len(targets))
	addresses := make(map[string]bool, len(targets))
	externals, gateways := 0, 0

	for _, t := range targets {
		name := strings.TrimSpace(t.Name)
		if name == "" {
			return errors.New("config: existe um destino sem nome")
		}
		key := strings.ToLower(name)
		if names[key] {
			return fmt.Errorf("config: nome de destino duplicado: %q", name)
		}
		names[key] = true

		if net.ParseIP(t.Address) == nil {
			return fmt.Errorf("config: endereço inválido no destino %q: %q (esperado IPv4)", name, t.Address)
		}
		if addresses[t.Address] {
			return fmt.Errorf("config: endereço repetido em mais de um destino: %q", t.Address)
		}
		addresses[t.Address] = true

		switch t.Kind {
		case KindExternal:
			externals++
		case KindGateway:
			gateways++
		default:
			return fmt.Errorf("config: tipo inválido no destino %q: %q (use %q ou %q)",
				name, t.Kind, KindExternal, KindGateway)
		}
	}

	// A qualidade da WAN é calculada a partir dos destinos externos: sem ao
	// menos um deles não há como avaliar a internet.
	if externals == 0 {
		return errors.New("config: é necessário ao menos um destino externo para avaliar a qualidade da WAN")
	}
	if gateways > 1 {
		return errors.New("config: apenas um gateway LAN pode ser monitorado")
	}
	return nil
}

// validateTimezone confere se o fuso informado é reconhecido.
func validateTimezone(name string) error {
	if name == "" {
		return errors.New("config: o fuso horário não pode ser vazio")
	}
	if _, err := time.LoadLocation(name); err != nil {
		return fmt.Errorf("config: fuso horário inválido %q: %w", name, err)
	}
	return nil
}
