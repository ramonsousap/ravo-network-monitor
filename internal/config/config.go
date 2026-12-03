// Package config carrega e valida a configuração do RAVO NETWORK MONITOR.
package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"
)

// TargetKind indica o papel de um destino no diagnóstico da rede.
type TargetKind string

const (
	// KindExternal representa um destino externo (ex.: 1.1.1.1).
	// A qualidade da WAN é calculada apenas com estes destinos.
	KindExternal TargetKind = "external"

	// KindGateway representa o gateway LAN do pfSense.
	// Serve apenas para verificar a comunicação com o firewall, nunca
	// para representar, sozinho, a qualidade da internet.
	KindGateway TargetKind = "gateway"
)

// Target é um destino de monitoramento ICMP.
type Target struct {
	Name    string     `json:"name"`
	Address string     `json:"address"`
	Kind    TargetKind `json:"kind"`
}

// ServiceKind identifica como um serviço monitorado é verificado.
type ServiceKind string

const (
	// ServiceHTTP verifica uma URL por HTTP.
	ServiceHTTP ServiceKind = "http"
	// ServiceHTTPS verifica uma URL por HTTPS.
	ServiceHTTPS ServiceKind = "https"
	// ServiceICMP verifica a resposta a um echo request ICMP.
	ServiceICMP ServiceKind = "icmp"
	// ServiceTCP verifica se uma porta TCP aceita conexão.
	ServiceTCP ServiceKind = "tcp"
)

// Service é um site ou serviço monitorado de forma independente do link.
//
// Ao contrário dos destinos, os serviços não participam do cálculo da
// qualidade da WAN nem do quórum de incidentes: servem para responder se uma
// ferramenta específica (portal, sistema interno, site de terceiros) está
// respondendo como o esperado.
type Service struct {
	Name string `json:"name"`
	// Target é a URL (http/https), o host (icmp) ou o endereço host:porta (tcp).
	Target   string      `json:"target"`
	Kind     ServiceKind `json:"kind"`
	Interval Duration    `json:"interval"`
	Timeout  Duration    `json:"timeout"`
	// ExpectStatus é o código HTTP esperado; 0 aceita qualquer resposta 2xx/3xx.
	// Não se aplica aos tipos icmp e tcp.
	ExpectStatus int `json:"expect_status"`
	// Enabled indica se o serviço está sendo verificado. Ausente equivale a ativo.
	Enabled *bool `json:"enabled"`
}

// IsEnabled informa se o serviço está ativo. Um serviço sem o campo preenchido
// é considerado ativo.
func (s Service) IsEnabled() bool { return s.Enabled == nil || *s.Enabled }

// Bool devolve um ponteiro para o valor informado, usado ao montar serviços.
func Bool(v bool) *bool { return &v }

// DefaultServiceInterval é o intervalo padrão entre verificações de um serviço.
const DefaultServiceInterval = 60 * time.Second

// DefaultServiceTimeout é o tempo limite padrão de cada verificação.
const DefaultServiceTimeout = 10 * time.Second

// DefaultServiceStatus é o código HTTP esperado por padrão em serviços web.
const DefaultServiceStatus = 200

// Valores padrão da avaliação da qualidade atual.
const (
	// DefaultQualityWindow é a janela móvel usada para medir a qualidade.
	DefaultQualityWindow = 60 * time.Second
	// DefaultQualityMinSamples é o mínimo de medições para classificar.
	DefaultQualityMinSamples = 10
	// DefaultQualityDegradeAfter é o tempo de evidência para piorar o estado.
	DefaultQualityDegradeAfter = 20 * time.Second
	// DefaultQualityRecoverAfter é o tempo de estabilidade para melhorar.
	DefaultQualityRecoverAfter = 60 * time.Second
)

// normalizeService aplica os valores padrão a um serviço incompleto.
func normalizeService(s Service) Service {
	s.Name = strings.TrimSpace(s.Name)
	s.Target = strings.TrimSpace(s.Target)
	s.Kind = ServiceKind(strings.ToLower(strings.TrimSpace(string(s.Kind))))
	if s.Kind == "" {
		s.Kind = ServiceHTTPS
	}
	if s.Interval <= 0 {
		s.Interval = Duration(DefaultServiceInterval)
	}
	if s.Timeout <= 0 {
		s.Timeout = Duration(DefaultServiceTimeout)
	}
	if s.Timeout > s.Interval {
		s.Timeout = s.Interval
	}
	switch s.Kind {
	case ServiceHTTP, ServiceHTTPS:
		if s.ExpectStatus == 0 {
			s.ExpectStatus = DefaultServiceStatus
		}
	default:
		// Código esperado não se aplica a verificação de ping ou de porta.
		s.ExpectStatus = 0
	}
	return s
}

// Duration permite ler e escrever durações no formato "1s", "500ms", "15m".
type Duration time.Duration

// Std devolve a duração no tipo padrão da biblioteca time.
func (d Duration) Std() time.Duration { return time.Duration(d) }

func (d Duration) MarshalJSON() ([]byte, error) {
	return json.Marshal(time.Duration(d).String())
}

func (d *Duration) UnmarshalJSON(b []byte) error {
	var s string
	if err := json.Unmarshal(b, &s); err != nil {
		return errors.New(`duração deve ser uma string, por exemplo "1s"`)
	}
	v, err := time.ParseDuration(s)
	if err != nil {
		return fmt.Errorf("duração inválida %q: %w", s, err)
	}
	*d = Duration(v)
	return nil
}

// Tier define os limites de uma dimensão de qualidade. Valores menores
// indicam melhor qualidade. São pontos de partida ajustáveis pelo
// administrador, não padrões universais.
type Tier struct {
	Excellent float64 `json:"excellent"`
	Good      float64 `json:"good"`
	Unstable  float64 `json:"unstable"`
}

// Thresholds reúne os limiares de classificação de qualidade.
type Thresholds struct {
	LatencyMs   Tier `json:"latency_ms"`
	JitterMs    Tier `json:"jitter_ms"`
	LossPercent Tier `json:"loss_percent"`
}

// QualityConfig reúne os parâmetros da avaliação da qualidade atual do link.
//
// A qualidade é avaliada sobre uma janela móvel recente, e não sobre a última
// medição nem sobre o acumulado de toda a execução. A transição de estado
// possui histerese: piorar exige evidência consistente durante DegradeAfter e
// melhorar exige estabilidade durante RecoverAfter.
type QualityConfig struct {
	// Window é a janela móvel usada para avaliar a qualidade atual.
	Window Duration `json:"window"`
	// MinSamples é a quantidade mínima de medições na janela para classificar.
	// Abaixo disso, a qualidade é reportada como "sem dados".
	MinSamples int `json:"min_samples"`
	// DegradeAfter é o tempo mínimo com evidência de piora para rebaixar o
	// estado exibido.
	DegradeAfter Duration `json:"degrade_after"`
	// RecoverAfter é o tempo mínimo de estabilidade para elevar o estado.
	RecoverAfter Duration `json:"recover_after"`
}

// IncidentPolicy define quando uma falha passa a ser considerada um incidente.
type IncidentPolicy struct {
	// ConfirmFailures é a quantidade de falhas consecutivas de um destino
	// necessária para considerar aquele destino indisponível.
	ConfirmFailures int `json:"confirm_failures"`
	// WanQuorum é a quantidade de destinos externos simultaneamente
	// indisponíveis necessária para declarar a WAN em falha.
	WanQuorum int `json:"wan_quorum"`
	// RecoverSuccesses é a quantidade de sucessos consecutivos necessária
	// para encerrar um incidente.
	RecoverSuccesses int `json:"recover_successes"`
}

// Dashboard controla os intervalos de atualização da interface.
type Dashboard struct {
	RefreshCards  Duration `json:"refresh_cards"`
	RefreshCharts Duration `json:"refresh_charts"`
}

// Config reúne todos os parâmetros da aplicação.
type Config struct {
	// ListenAddr é o endereço de escuta da API HTTP (ex.: ":8081").
	ListenAddr string `json:"listen_addr"`
	// DatabasePath é o caminho do arquivo SQLite.
	DatabasePath string `json:"database_path"`

	// Targets são os destinos ICMP monitorados continuamente.
	Targets []Target `json:"targets"`
	// Services são os sites e serviços monitorados separadamente dos destinos.
	Services []Service `json:"services"`

	// PingInterval é o intervalo entre medições de um mesmo destino.
	PingInterval Duration `json:"ping_interval"`
	// PingTimeout é o tempo máximo de espera por cada resposta.
	PingTimeout Duration `json:"ping_timeout"`

	// LiveWindow é a janela mantida em memória com resolução total.
	LiveWindow Duration `json:"live_window"`
	// RawRetention é o tempo de retenção das medições brutas (1 Hz) no banco.
	RawRetention Duration `json:"raw_retention"`

	// WriteBatchSize e WriteFlushInterval controlam a gravação em lote,
	// reduzindo o número de escritas no armazenamento (relevante para eMMC).
	WriteBatchSize     int      `json:"write_batch_size"`
	WriteFlushInterval Duration `json:"write_flush_interval"`
	// PruneInterval é a frequência da limpeza de dados antigos.
	PruneInterval Duration `json:"prune_interval"`

	// HistoryMaxPoints limita o número de pontos devolvidos pela API de histórico.
	HistoryMaxPoints int `json:"history_max_points"`

	// IncidentRetention é o tempo de retenção do histórico de incidentes.
	IncidentRetention Duration `json:"incident_retention"`

	// CompanyName e PortalName identificam a aplicação no dashboard.
	CompanyName string `json:"company_name"`
	PortalName  string `json:"portal_name"`
	// Timezone é o fuso usado para apresentar os horários na interface.
	Timezone string `json:"timezone"`

	// Thresholds são os limiares de classificação de qualidade.
	Thresholds Thresholds `json:"thresholds"`
	// Quality define como a qualidade atual do link é avaliada.
	Quality QualityConfig `json:"quality"`
	// IncidentPolicy define quando um incidente é aberto e encerrado.
	IncidentPolicy IncidentPolicy `json:"incident_policy"`
	// Dashboard controla os intervalos de atualização da interface.
	Dashboard Dashboard `json:"dashboard"`
}

// Default devolve a configuração padrão da aplicação.
func Default() *Config {
	return &Config{
		ListenAddr:   ":8081",
		DatabasePath: "ravo.db",
		Targets: []Target{
			{Name: "Cloudflare", Address: "1.1.1.1", Kind: KindExternal},
			{Name: "Google", Address: "8.8.8.8", Kind: KindExternal},
			{Name: "Quad9", Address: "9.9.9.9", Kind: KindExternal},
			{Name: "Gateway", Address: "192.168.90.1", Kind: KindGateway},
		},
		// Serviços de exemplo: verificam ferramentas específicas, sem relação
		// com a qualidade do link. Podem ser editados ou removidos na
		// administração.
		Services: []Service{
			{Name: "Google", Target: "https://www.google.com", Kind: ServiceHTTPS, Interval: Duration(DefaultServiceInterval), Timeout: Duration(DefaultServiceTimeout), ExpectStatus: DefaultServiceStatus},
			{Name: "G1", Target: "https://g1.globo.com", Kind: ServiceHTTPS, Interval: Duration(DefaultServiceInterval), Timeout: Duration(DefaultServiceTimeout), ExpectStatus: DefaultServiceStatus},
			{Name: "Microsoft 365", Target: "https://www.office.com", Kind: ServiceHTTPS, Interval: Duration(DefaultServiceInterval), Timeout: Duration(DefaultServiceTimeout), ExpectStatus: DefaultServiceStatus},
		},
		PingInterval:       Duration(3 * time.Second),
		PingTimeout:        Duration(2 * time.Second),
		LiveWindow:         Duration(15 * time.Minute),
		RawRetention:       Duration(time.Hour),
		WriteBatchSize:     200,
		WriteFlushInterval: Duration(time.Second),
		PruneInterval:      Duration(10 * time.Minute),
		HistoryMaxPoints:   600,
		IncidentRetention:  Duration(30 * 24 * time.Hour),

		CompanyName: "RAVO",
		PortalName:  "RAVO NETWORK MONITOR",
		Timezone:    DefaultTimezone,

		Thresholds: Thresholds{
			LatencyMs:   Tier{Excellent: 50, Good: 100, Unstable: 180},
			JitterMs:    Tier{Excellent: 10, Good: 30, Unstable: 60},
			LossPercent: Tier{Excellent: 2, Good: 3, Unstable: 5},
		},
		Quality: QualityConfig{
			Window:       Duration(DefaultQualityWindow),
			MinSamples:   DefaultQualityMinSamples,
			DegradeAfter: Duration(DefaultQualityDegradeAfter),
			RecoverAfter: Duration(DefaultQualityRecoverAfter),
		},
		IncidentPolicy: IncidentPolicy{
			ConfirmFailures:  3,
			WanQuorum:        2,
			RecoverSuccesses: 3,
		},
		Dashboard: Dashboard{
			RefreshCards:  Duration(3 * time.Second),
			RefreshCharts: Duration(15 * time.Second),
		},
	}
}

// Load carrega a configuração a partir de um arquivo JSON.
// Quando path é vazio, apenas os valores padrão são usados.
// Campos ausentes no arquivo herdam os valores padrão.
func Load(path string) (*Config, error) {
	cfg := Default()

	if path != "" {
		data, err := os.ReadFile(path)
		if err != nil {
			return nil, fmt.Errorf("lendo arquivo de configuração: %w", err)
		}
		dec := json.NewDecoder(strings.NewReader(string(data)))
		dec.DisallowUnknownFields()
		if err := dec.Decode(cfg); err != nil {
			return nil, fmt.Errorf("interpretando %s: %w", path, err)
		}
	}

	cfg.normalize()
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	return cfg, nil
}

func (c *Config) normalize() {
	if c.ListenAddr == "" {
		c.ListenAddr = ":8081"
	}
	if c.DatabasePath == "" {
		c.DatabasePath = "ravo.db"
	}
	if c.CompanyName == "" {
		c.CompanyName = "RAVO"
	}
	if c.PortalName == "" {
		c.PortalName = "RAVO NETWORK MONITOR"
	}
	if c.Timezone == "" {
		c.Timezone = DefaultTimezone
	}
	if c.Quality.Window <= 0 {
		c.Quality.Window = Duration(DefaultQualityWindow)
	}
	if c.Quality.MinSamples < 1 {
		c.Quality.MinSamples = DefaultQualityMinSamples
	}
	if c.Quality.DegradeAfter <= 0 {
		c.Quality.DegradeAfter = Duration(DefaultQualityDegradeAfter)
	}
	if c.Quality.RecoverAfter <= 0 {
		c.Quality.RecoverAfter = Duration(DefaultQualityRecoverAfter)
	}
	for i := range c.Targets {
		if c.Targets[i].Kind == "" {
			c.Targets[i].Kind = KindExternal
		}
	}
	for i := range c.Services {
		c.Services[i] = normalizeService(c.Services[i])
	}
}

// Validate confere a consistência da configuração.
func (c *Config) Validate() error {
	if err := ValidateTargets(c.Targets); err != nil {
		return err
	}
	if err := ValidateServices(c.Services); err != nil {
		return err
	}
	if err := validateTimezone(c.Timezone); err != nil {
		return err
	}

	if c.PingInterval <= 0 {
		return errors.New("config: ping_interval deve ser maior que zero")
	}
	if c.PingTimeout <= 0 {
		return errors.New("config: ping_timeout deve ser maior que zero")
	}
	if c.PingTimeout > c.PingInterval {
		return errors.New("config: ping_timeout não pode ser maior que ping_interval")
	}
	if c.LiveWindow <= 0 {
		return errors.New("config: live_window deve ser maior que zero")
	}
	if c.RawRetention <= 0 {
		return errors.New("config: raw_retention deve ser maior que zero")
	}
	if c.WriteBatchSize < 1 {
		return errors.New("config: write_batch_size deve ser pelo menos 1")
	}
	if c.WriteFlushInterval <= 0 {
		return errors.New("config: write_flush_interval deve ser maior que zero")
	}
	if c.PruneInterval <= 0 {
		return errors.New("config: prune_interval deve ser maior que zero")
	}
	if c.HistoryMaxPoints < 10 {
		return errors.New("config: history_max_points deve ser pelo menos 10")
	}
	if c.IncidentRetention <= 0 {
		return errors.New("config: incident_retention deve ser maior que zero")
	}

	if err := validateTier("latência", c.Thresholds.LatencyMs, false, 0); err != nil {
		return err
	}
	if err := validateTier("jitter", c.Thresholds.JitterMs, false, 0); err != nil {
		return err
	}
	if err := validateTier("perda de pacotes", c.Thresholds.LossPercent, true, 100); err != nil {
		return err
	}

	if c.Quality.Window <= 0 {
		return errors.New("config: quality.window deve ser maior que zero")
	}
	if c.Quality.Window > c.LiveWindow {
		return errors.New("config: quality.window não pode exceder live_window")
	}
	if c.Quality.MinSamples < 1 {
		return errors.New("config: quality.min_samples deve ser pelo menos 1")
	}
	if c.Quality.DegradeAfter <= 0 {
		return errors.New("config: quality.degrade_after deve ser maior que zero")
	}
	if c.Quality.RecoverAfter <= 0 {
		return errors.New("config: quality.recover_after deve ser maior que zero")
	}

	if c.IncidentPolicy.ConfirmFailures < 1 {
		return errors.New("config: incident_policy.confirm_failures deve ser pelo menos 1")
	}
	if c.IncidentPolicy.WanQuorum < 1 {
		return errors.New("config: incident_policy.wan_quorum deve ser pelo menos 1")
	}
	if c.IncidentPolicy.RecoverSuccesses < 1 {
		return errors.New("config: incident_policy.recover_successes deve ser pelo menos 1")
	}

	if c.Dashboard.RefreshCards <= 0 {
		return errors.New("config: dashboard.refresh_cards deve ser maior que zero")
	}
	if c.Dashboard.RefreshCharts <= 0 {
		return errors.New("config: dashboard.refresh_charts deve ser maior que zero")
	}
	if c.Dashboard.RefreshCharts < c.Dashboard.RefreshCards {
		return errors.New("config: dashboard.refresh_charts não pode ser menor que dashboard.refresh_cards")
	}
	return nil
}

// validateTier confere se os limites de uma dimensão são coerentes.
// allowZero indica se o limite inferior pode ser zero (caso da perda);
// max, quando maior que zero, impõe um teto ao pior limite.
func validateTier(name string, t Tier, allowZero bool, max float64) error {
	if t.Excellent < 0 || t.Good < 0 || t.Unstable < 0 {
		return fmt.Errorf("config: limiares de %s não podem ser negativos", name)
	}
	if !allowZero && t.Excellent == 0 {
		return fmt.Errorf("config: o limite 'excellent' de %s deve ser maior que zero", name)
	}
	if t.Good < t.Excellent || t.Unstable < t.Good {
		return fmt.Errorf("config: limiares de %s devem ser crescentes (excellent <= good <= unstable)", name)
	}
	if max > 0 && t.Unstable > max {
		return fmt.Errorf("config: o limite 'unstable' de %s não pode exceder %g", name, max)
	}
	return nil
}
