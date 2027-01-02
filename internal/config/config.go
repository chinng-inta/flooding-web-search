package config

import (
	"bytes"
	"fmt"
	"github.com/chinng-inta/flooding-web-search/internal/dictionary"
	"github.com/chinng-inta/flooding-web-search/internal/identity"
	"io"
	"math"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"gopkg.in/yaml.v3"
)

type Peer struct {
	URL        string  `yaml:"url"`
	PeerID     string  `yaml:"peer_id"`
	AuthMode   string  `yaml:"auth_mode"`
	QueryRate  float64 `yaml:"query_rate"`
	QueryBurst int     `yaml:"query_burst"`
}

const AdmissionOpen = "open"
const AdmissionAllowlist = "allowlist"

// Admissionは、公開ピアへの参加の受け付け方。
type Admission struct {
	Mode              string        `yaml:"mode"`
	ListFile          string        `yaml:"list_file"`
	StateFile         string        `yaml:"state_file"`
	NewcomerPeriod    time.Duration `yaml:"newcomer_period"`
	NewcomerSuccesses int           `yaml:"newcomer_successes"`
}

// Rankingは、検索した側が結果を統合するときの信頼設定。他のピアへは送らない。
type Ranking struct {
	TrustedPeers       []string `yaml:"trusted_peers"`
	UntrustedWeight    float64  `yaml:"untrusted_weight"`
	UntrustedShare     float64  `yaml:"max_untrusted_share"`
	UntrustedPeerShare float64  `yaml:"max_untrusted_peer_share"`
}

// Adminは稼働中のピアを操作する手元専用の口。
type Admin struct {
	TokenFile string `yaml:"token_file"`
}

// MCPは、AIエージェントがHTTPで使う窓口。listenが空なら待ち受けない。
type MCP struct {
	Listen    string `yaml:"listen"`
	TokenFile string `yaml:"token_file"`
}

// UIは、ブラウザーで開く画面。listenが空なら待ち受けない。
type UI struct {
	Listen string `yaml:"listen"`
	// AllowNonLoopbackは、コンテナの中のように、外側でこのPCだけに絞っている場合に使う。
	AllowNonLoopback bool `yaml:"allow_non_loopback"`
}

// Alertsは運用上の警告の扱い。webhook_urlが空なら外部へ何も送らない。
type Alerts struct {
	WebhookURL string `yaml:"webhook_url"`
	// CertificateWarnBeforeは警告を始める残り期間。0なら証明書の有効期間から決める。
	CertificateWarnBefore time.Duration `yaml:"certificate_warn_before"`
}

func (a Alerts) validate() error {
	if a.CertificateWarnBefore < 0 {
		return fmt.Errorf("alerts.certificate_warn_beforeは0以上です")
	}
	if a.WebhookURL == "" {
		return nil
	}
	// URLには通知先の秘密が含まれることがあるため、エラーに載せない。
	u, e := url.Parse(a.WebhookURL)
	if e != nil || u.Hostname() == "" {
		return fmt.Errorf("alerts.webhook_urlが不正です")
	}
	ip := net.ParseIP(u.Hostname())
	if u.Scheme != "https" && !(u.Scheme == "http" && ip != nil && ip.IsLoopback()) {
		return fmt.Errorf("alerts.webhook_urlはhttps、またはループバックIPのhttpに限ります")
	}
	return nil
}

// Exclusionは、投入・検索・中継・表示しないURLとドメインの設定。他のピアへは送らない。
type Exclusion struct {
	ListFile string `yaml:"list_file"`
}

const AuthTLS = "tls_exporter"
const AuthProxy = "trusted_proxy"
const AuthDevelopment = "development"

type Limits struct {
	OutboundConnections int           `yaml:"max_outbound_connections"`
	ReservedTrusted     int           `yaml:"reserved_trusted_connections"`
	PeerConcurrent      int           `yaml:"max_peer_concurrent"`
	HandshakeRate       float64       `yaml:"handshake_rate"`
	HandshakeBurst      int           `yaml:"handshake_burst"`
	TopK                int           `yaml:"top_k"`
	Hops                int           `yaml:"hops_remaining"`
	Timeout             time.Duration `yaml:"timeout"`
	Forward             int           `yaml:"max_forward"`
	PushDown            int           `yaml:"max_push_down"`
	NewcomerPushDown    int           `yaml:"max_newcomer_push_down"`
	PushDownPerRange    int           `yaml:"max_push_down_per_range"`
	AddressRate         float64       `yaml:"address_query_rate"`
	AddressBurst        int           `yaml:"address_query_burst"`
	Rate                float64       `yaml:"query_rate"`
	Burst               int           `yaml:"query_burst"`
	Concurrent          int           `yaml:"max_concurrent"`
	ResultHits          int           `yaml:"max_result_hits"`
	ResultBytes         int           `yaml:"max_result_bytes"`
	CacheGrace          time.Duration `yaml:"cache_grace"`
	CacheCapacity       int           `yaml:"cache_capacity"`
	FrameBytes          int64         `yaml:"max_frame_bytes"`
	ReconnectMin        time.Duration `yaml:"reconnect_min"`
	ReconnectMax        time.Duration `yaml:"reconnect_max"`
	MinRemaining        time.Duration `yaml:"min_remaining"`
	WriteTimeout        time.Duration `yaml:"write_timeout"`
	PingInterval        time.Duration `yaml:"ping_interval"`
	PingTimeout         time.Duration `yaml:"ping_timeout"`
	WriterQueue         int           `yaml:"writer_queue"`
	WriterQueueBytes    int           `yaml:"writer_queue_bytes"`
	Connections         int           `yaml:"max_connections"`
	ConnectionsPerIP    int           `yaml:"max_connections_per_ip"`
	ReservedLocal       int           `yaml:"reserved_local"`
	RateTTL             time.Duration `yaml:"rate_ttl"`
	RateCapacity        int           `yaml:"rate_capacity"`
	ResultMessages      int           `yaml:"max_query_result_messages"`
	QueryResultBytes    int           `yaml:"max_query_result_bytes"`
	QueryResultHits     int           `yaml:"max_query_result_hits"`
	ResultSources       int           `yaml:"max_query_result_sources"`
	DrainTimeout        time.Duration `yaml:"drain_timeout"`
}
type Config struct {
	ProxyAllowWildcard  bool      `yaml:"proxy_allow_wildcard"`
	ProxyAllowTailnet   bool      `yaml:"proxy_allow_tailnet"`
	AuthMode            string    `yaml:"auth_mode"`
	TrustedProxies      []string  `yaml:"trusted_proxies"`
	ProxyClientIPHeader string    `yaml:"proxy_client_ip_header"`
	Public              bool      `yaml:"public"`
	Serve               bool      `yaml:"serve"`
	Crawl               bool      `yaml:"crawl"`
	Listen              string    `yaml:"listen"`
	APIListen           string    `yaml:"api_listen"`
	PublicURL           string    `yaml:"public_url"`
	KeyPath             string    `yaml:"key_path"`
	IndexPath           string    `yaml:"index_path"`
	DictionaryFile      string    `yaml:"dictionary_file"`
	SeedFile            string    `yaml:"seed_file"`
	TLSCert             string    `yaml:"tls_cert"`
	TLSKey              string    `yaml:"tls_key"`
	AllowInsecureWS     bool      `yaml:"allow_insecure_ws"`
	AllowUnlistedRelays bool      `yaml:"allow_unlisted_relays"`
	TrustedRelays       []string  `yaml:"trusted_relays"`
	Peers               []Peer    `yaml:"peers"`
	Limits              Limits    `yaml:"limits"`
	Admission           Admission `yaml:"admission"`
	Ranking             Ranking   `yaml:"ranking"`
	Alerts              Alerts    `yaml:"alerts"`
	Admin               Admin     `yaml:"admin"`
	Exclusion           Exclusion `yaml:"exclusion"`
	MCP                 MCP       `yaml:"mcp"`
	UI                  UI        `yaml:"ui"`
}

func Defaults() Config {
	return Config{
		AuthMode: AuthTLS, ProxyClientIPHeader: "X-Forwarded-For", Serve: true, Listen: ":8443", APIListen: "127.0.0.1:8080", KeyPath: "data/identity.key", IndexPath: "data/index-v3",
		Admission: Admission{Mode: AdmissionOpen, NewcomerPeriod: NewcomerPeriod, NewcomerSuccesses: NewcomerSuccesses},
		Ranking:   Ranking{UntrustedWeight: UntrustedWeight, UntrustedShare: UntrustedShare, UntrustedPeerShare: UntrustedPeerShare},
		Limits: Limits{NewcomerPushDown: NewcomerPushDown, PushDownPerRange: PushDownPerRange, OutboundConnections: MaxOutboundConnections, ReservedTrusted: ReservedTrusted, PeerConcurrent: MaxPeerConcurrent, HandshakeRate: HandshakeRate, HandshakeBurst: HandshakeBurst, TopK: DefaultTopK, Hops: DefaultHops, Timeout: QueryTimeout, Forward: MaxForward, PushDown: MaxPushDown, Rate: QueryRate, Burst: QueryBurst, Concurrent: MaxConcurrent, ResultHits: MaxResultHits, ResultBytes: MaxResultBytes, CacheGrace: CacheGrace, CacheCapacity: CacheCapacity, FrameBytes: MaxFrameBytes, ReconnectMin: ReconnectMin, ReconnectMax: ReconnectMax,
			MinRemaining: MinRemaining, WriteTimeout: WriteTimeout, PingInterval: PingInterval, PingTimeout: PingTimeout, WriterQueue: WriterQueue, WriterQueueBytes: WriterQueueBytes, Connections: MaxConnections, ConnectionsPerIP: MaxConnectionsPerIP, ReservedLocal: ReservedLocal, RateTTL: RateTTL, RateCapacity: RateCapacity, ResultMessages: MaxQueryResultMessages, QueryResultBytes: MaxQueryResultBytes, QueryResultHits: MaxQueryResultHits, ResultSources: MaxQueryResultSources, DrainTimeout: DrainTimeout},
	}
}
func Load(path string) (Config, error) {
	c := Defaults()
	f, err := os.Open(path)
	if err != nil {
		return c, err
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, MaxConfigFileBytes+1))
	if err != nil {
		return c, err
	}
	if len(raw) > MaxConfigFileBytes {
		return c, fmt.Errorf("設定ファイルが%d bytesを超えています。-configの指定先を確認してください", MaxConfigFileBytes)
	}
	d := yaml.NewDecoder(bytes.NewReader(raw))
	d.KnownFields(true)
	if err = d.Decode(&c); err != nil {
		return c, err
	}
	var trailing any
	if err = d.Decode(&trailing); err != io.EOF {
		return c, fmt.Errorf("設定は単一のYAML documentにしてください")
	}
	if err = c.Validate(); err != nil {
		return c, err
	}
	return c, c.CheckPaths(path)
}

// StandingPathは直接つながる相手の記録の保存先。既定では鍵と同じディレクトリに置く。
func (c Config) StandingPath() string {
	if c.Admission.StateFile != "" {
		return c.Admission.StateFile
	}
	return filepath.Join(filepath.Dir(c.KeyPath), "peer-standings.json")
}

// AdminTokenPathは管理操作の合言葉の保存先。起動のたびに作り直す。
func (c Config) AdminTokenPath() string {
	if c.Admin.TokenFile != "" {
		return c.Admin.TokenFile
	}
	return filepath.Join(filepath.Dir(c.KeyPath), "admin.token")
}

// MCPTokenPathはMCPの合言葉の保存先。なければ起動時に作り、以後は変えない。
func (c Config) MCPTokenPath() string {
	if c.MCP.Listen == "" || c.MCP.TokenFile != "" {
		return c.MCP.TokenFile
	}
	return filepath.Join(filepath.Dir(c.KeyPath), "mcp.token")
}

// CrawlerDirは画面から動かす巡回の作業場所、ClassifierKeyDirは分類サービスのAPIキーの保存先。
func (c Config) CrawlerDir() string { return filepath.Join(filepath.Dir(c.KeyPath), "crawler") }
func (c Config) ClassifierKeyDir() string {
	return filepath.Join(filepath.Dir(c.KeyPath), "classifier-keys")
}

// QueryGuardPathは、検索語の保護で守る語の保存先。鍵と同じディレクトリに置く。
func (c Config) QueryGuardPath() string {
	return filepath.Join(filepath.Dir(c.KeyPath), "query-guard.json")
}

// SettingsPathは、画面で変えた設定の保存先。鍵と同じディレクトリに置く。
func (c Config) SettingsPath() string {
	return filepath.Join(filepath.Dir(c.KeyPath), "settings.json")
}

// DictionaryPathは日本語の辞書の保存先。既定では、書き込める場所である索引の隣に置く。
func (c Config) DictionaryPath() string {
	if c.DictionaryFile != "" {
		return c.DictionaryFile
	}
	return filepath.Join(filepath.Dir(filepath.Clean(c.IndexPath)), dictionary.FileName)
}
func (c Config) Validate() error {
	if c.Admission.Mode != AdmissionOpen && c.Admission.Mode != AdmissionAllowlist {
		return fmt.Errorf("admission.modeはopenまたはallowlistです")
	}
	if c.Admission.NewcomerPeriod < 0 || c.Admission.NewcomerSuccesses < 0 {
		return fmt.Errorf("admissionのnewcomer_period/newcomer_successesは0以上です")
	}
	if e := c.Alerts.validate(); e != nil {
		return e
	}
	for _, peer := range c.Ranking.TrustedPeers {
		if _, e := identity.ParsePeerID(peer); e != nil {
			return fmt.Errorf("ranking.trusted_peers: %w", e)
		}
	}
	// NaNも拒否するため、範囲内であることを確かめる。
	if !(c.Ranking.UntrustedWeight > 0 && c.Ranking.UntrustedWeight < 1) {
		return fmt.Errorf("ranking.untrusted_weightは0より大きく1未満です")
	}
	for _, share := range []float64{c.Ranking.UntrustedShare, c.Ranking.UntrustedPeerShare} {
		if !(share > 0 && share <= 1) {
			return fmt.Errorf("rankingのmax_untrusted_shareとmax_untrusted_peer_shareは0より大きく1以下です")
		}
	}
	if c.AuthMode != AuthTLS && c.AuthMode != AuthProxy {
		return fmt.Errorf("auth_modeはtls_exporterまたはtrusted_proxyです")
	}
	if c.AuthMode == AuthProxy {
		if !c.Public || c.AllowInsecureWS || c.TLSCert != "" || c.TLSKey != "" {
			return fmt.Errorf("trusted_proxyは公開ピアの専用平文originです。開発WS・daemon TLSとの併用は不可です")
		}
		u, e := url.Parse(c.PublicURL)
		if e != nil || u.Scheme != "wss" || u.Hostname() == "" {
			return fmt.Errorf("trusted_proxyはwssのpublic_urlが必須です")
		}
		if len(c.TrustedProxies) == 0 {
			return fmt.Errorf("trusted_proxyはtrusted_proxiesが必須です")
		}
		if c.ProxyClientIPHeader != "X-Forwarded-For" && c.ProxyClientIPHeader != "CF-Connecting-IP" {
			return fmt.Errorf("proxy_client_ip_headerはX-Forwarded-ForまたはCF-Connecting-IPです")
		}
		for _, cidr := range c.TrustedProxies {
			if _, _, e := net.ParseCIDR(cidr); e != nil {
				return fmt.Errorf("trusted_proxies: %w", e)
			}
		}
		host, _, e := net.SplitHostPort(c.Listen)
		ip := net.ParseIP(host)
		if e != nil || ip == nil || !(ip.IsLoopback() || ip.IsPrivate() || c.ProxyAllowTailnet && tailnetIP(ip) || ip.IsUnspecified() && c.ProxyAllowWildcard) {
			return fmt.Errorf("proxy originはループバック/プライベートIPを明示してください。CGNAT帯はproxy_allow_tailnet、保護されたコンテナ網のワイルドカードはproxy_allow_wildcardが必要です")
		}
	}
	if c.Crawl {
		return fmt.Errorf("MVPではcrawl=falseを指定してください")
	}
	if c.KeyPath == "" || c.IndexPath == "" {
		return fmt.Errorf("key_pathとindex_pathは必須です")
	}
	host, _, err := net.SplitHostPort(c.APIListen)
	if err != nil {
		return fmt.Errorf("api_listen: %w", err)
	}
	ip := net.ParseIP(host)
	if ip == nil || !ip.IsLoopback() {
		return fmt.Errorf("api_listenはループバックIPに限定してください")
	}
	if c.MCP.Listen != "" {
		if _, _, e := net.SplitHostPort(c.MCP.Listen); e != nil {
			return fmt.Errorf("mcp.listen: %w", e)
		}
	}
	if c.UI.Listen != "" {
		host, port, e := net.SplitHostPort(c.UI.Listen)
		if e != nil {
			return fmt.Errorf("ui.listen: %w", e)
		}
		if n, e := strconv.Atoi(port); e != nil || n < 1 || n > 65535 {
			return fmt.Errorf("ui.listenのポートは1〜65535の数字です")
		}
		if ip := net.ParseIP(host); !c.UI.AllowNonLoopback && (ip == nil || !ip.IsLoopback()) {
			return fmt.Errorf("ui.listenはループバックIPに限定してください。コンテナの中で、外側をこのPCだけに絞っている場合はui.allow_non_loopbackを使います")
		}
	}
	if c.Public {
		if _, _, err = net.SplitHostPort(c.Listen); err != nil {
			return err
		}
		if (c.TLSCert == "") != (c.TLSKey == "") {
			return fmt.Errorf("tls_certとtls_keyを両方指定してください")
		}
		if c.TLSCert == "" && !c.AllowInsecureWS && c.AuthMode != AuthProxy {
			return fmt.Errorf("公開ピアにはTLS証明書が必要です（開発時のみallow_insecure_ws）")
		}
	}
	if c.PublicURL != "" {
		u, e := url.Parse(c.PublicURL)
		if e != nil || u.Hostname() == "" || u.User != nil || (u.Scheme != "ws" && u.Scheme != "wss") {
			return fmt.Errorf("public_urlが不正です")
		}
		if u.Scheme == "ws" && !c.AllowInsecureWS {
			return fmt.Errorf("public_urlはwssが必要です")
		}
	}
	if c.AllowUnlistedRelays && !c.AllowInsecureWS {
		return fmt.Errorf("allow_unlisted_relaysは隔離された開発WS環境専用です")
	}
	for _, peer := range c.TrustedRelays {
		if _, e := identity.ParsePeerID(peer); e != nil {
			return fmt.Errorf("trusted_relays: %w", e)
		}
	}
	if len(c.Peers) > c.Limits.OutboundConnections {
		return fmt.Errorf("peers数がmax_outbound_connectionsを超えています")
	}
	for _, p := range c.Peers {
		if math.IsNaN(p.QueryRate) || math.IsInf(p.QueryRate, 0) || p.QueryRate < 0 || p.QueryBurst < 0 || (p.QueryRate == 0) != (p.QueryBurst == 0) || p.QueryRate > c.Limits.Rate*TrustedRateMultiplier || p.QueryBurst > c.Limits.Burst*TrustedRateMultiplier || p.QueryRate > 0 && p.PeerID == "" {
			return fmt.Errorf("peersのquery_rate/query_burstは固定鍵と両方の正値が必要で、ローカル受信上限の4倍以下です")
		}
		if p.AuthMode != "" && p.AuthMode != AuthTLS && p.AuthMode != AuthProxy {
			return fmt.Errorf("peers.auth_modeが不正です")
		}
		if p.AuthMode == AuthProxy && p.PeerID == "" {
			return fmt.Errorf("trusted_proxy接続には固定peer_idが必須です")
		}
		u, e := url.Parse(p.URL)
		if e != nil || u.Hostname() == "" || u.User != nil || (u.Scheme != "wss" && u.Scheme != "ws") {
			return fmt.Errorf("接続先はuserinfoのないWS(S) URLが必要です")
		}
		if p.PeerID != "" {
			if _, e := identity.ParsePeerID(p.PeerID); e != nil {
				return fmt.Errorf("peers.peer_id: %w", e)
			}
		}
		if p.AuthMode == AuthTLS && u.Scheme != "wss" {
			return fmt.Errorf("明示的なtls_exporter接続先はwssが必須です")
		}
		if p.AuthMode == AuthProxy && u.Scheme != "wss" {
			return fmt.Errorf("trusted_proxy接続先はwssが必須です")
		}
		if u.Scheme == "ws" && !c.AllowInsecureWS {
			return fmt.Errorf("ws接続にはallow_insecure_wsが必要です")
		}
	}
	l := c.Limits
	if l.DrainTimeout < 0 {
		return fmt.Errorf("drain_timeoutは0以上です")
	}
	if l.NewcomerPushDown < 0 || l.PushDownPerRange < 1 || l.AddressRate < 0 || math.IsNaN(l.AddressRate) || math.IsInf(l.AddressRate, 0) || l.AddressBurst < 0 || (l.AddressRate == 0) != (l.AddressBurst == 0) {
		return fmt.Errorf("参加者limitsが不正です。address_query_rate/burstは両方を指定するか、両方を省略してください")
	}
	if l.OutboundConnections < 1 || l.ReservedTrusted < 0 || l.ReservedTrusted >= l.Connections || l.PeerConcurrent < 1 || l.PeerConcurrent > l.Concurrent || l.HandshakeRate <= 0 || math.IsNaN(l.HandshakeRate) || math.IsInf(l.HandshakeRate, 0) || l.HandshakeBurst < 1 {
		return fmt.Errorf("接続・ピアlimitsが不正です")
	}
	if math.IsNaN(l.Rate) || math.IsInf(l.Rate, 0) || l.MinRemaining <= 0 || l.MinRemaining >= l.Timeout || l.WriteTimeout <= 0 || l.PingInterval <= 0 || l.PingTimeout <= 0 || l.WriterQueue < 1 || l.WriterQueueBytes < 1024 || l.Connections < 1 || l.ConnectionsPerIP < 1 || l.ReservedLocal < 0 || l.ReservedLocal >= l.Concurrent || l.RateTTL <= 0 || l.RateCapacity < 1 || l.ResultMessages < 1 || l.QueryResultBytes < l.ResultBytes || l.QueryResultHits < 1 || l.ResultSources < 1 {
		return fmt.Errorf("追加limitsの値が許容範囲外です")
	}
	if l.TopK < 1 || l.TopK > MaxTopK || l.Hops < 0 || l.Hops > MaxHops || l.Timeout <= 0 || l.Forward < 0 || l.PushDown < 0 || l.Rate <= 0 || l.Burst < 1 || l.Concurrent < 1 || l.ResultHits < 1 || l.ResultHits > MaxResultHits || l.ResultBytes < 1024 || l.ResultBytes > MaxResultBytes || l.CacheGrace < 0 || l.CacheCapacity < 1 || l.FrameBytes < 1024 || l.FrameBytes > MaxFrameBytes || l.ReconnectMin <= 0 || l.ReconnectMax < l.ReconnectMin {
		return fmt.Errorf("limitsの値が許容範囲外です")
	}
	return nil
}

// 明示したtailnet originだけを許可する。CGNAT帯自体を安全な網とはみなさない。
func tailnetIP(ip net.IP) bool {
	v := ip.To4()
	return v != nil && v[0] == 100 && v[1] >= 64 && v[1] <= 127
}
