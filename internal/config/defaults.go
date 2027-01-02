package config

import "time"

// AGENT.md §8 を既定値の唯一の出典とする。
const (
	ResultRelayHeadroom    = 1024
	MaxURLBytes            = 8192
	MaxCanonicalURLBytes   = 3 * MaxURLBytes
	MaxTitleBytes          = 4096
	MaxDescriptionBytes    = 65536
	MaxLanguageBytes       = 512
	RejectLogInterval      = time.Second
	RefusalLogInterval     = time.Minute
	RefusalLogBurst        = 5
	PolicyCloseTimeout     = time.Second
	MaxPendingHandshakes   = 32
	MaxPendingPerIP        = 4
	RateViolationLimit     = 8
	TrustedRateMultiplier  = 4
	InboundFrameRate       = 512
	InboundFrameBurst      = 2048
	InboundByteRate        = 8 << 20
	InboundByteBurst       = 16 << 20
	MaxOutboundConnections = 16
	ReservedTrusted        = 16
	MaxPeerConcurrent      = 4
	HandshakeRate          = 5
	HandshakeBurst         = 10
	ControlQueue           = 32
	ControlQueueBytes      = 64 << 10
	ChildEventQueue        = 64
	DefaultTopK            = 20
	MaxTopK                = 50
	DefaultHops            = 2
	MaxHops                = 3
	QueryTimeout           = 3 * time.Second
	MaxForward             = 3
	MaxPushDown            = 20
	QueryRate              = 5
	QueryBurst             = 10
	MaxConcurrent          = 32
	MaxResultHits          = 50
	MaxResultBytes         = 256 << 10
	CacheGrace             = 30 * time.Second
	CacheCapacity          = 10000
	MaxFrameBytes          = 1 << 20
	ReconnectMin           = time.Second
	ReconnectMax           = 60 * time.Second
	MinRemaining           = 50 * time.Millisecond
	WriteTimeout           = 5 * time.Second
	HandshakeTimeout       = 5 * time.Second
	PingInterval           = 20 * time.Second
	PingTimeout            = 10 * time.Second
	StableConnection       = 30 * time.Second
	WriterQueue            = 64
	WriterQueueBytes       = 1 << 20
	EventQueue             = 64
	MaxConnections         = 128
	MaxConnectionsPerIP    = 16
	ReservedLocal          = 4
	RateTTL                = time.Minute
	RateCapacity           = 4096
	MaxQueryResultMessages = 512
	MaxQueryResultBytes    = 8 << 20
	MaxQueryResultHits     = 4096
	MaxQueryResultSources  = 128
	IndexLockTimeout       = time.Second
	MaxRecordLineBytes     = 1 << 20
	MaxQueryTextBytes      = 4096
	MaxFilterItems         = 50
	MaxFilterBytes         = 512
	RRFConstant            = 60
	MaxStat                = 1000000
	InvalidResultLimit     = 3
	MaxFeatures            = 32
	MaxFeatureBytes        = 64
	HTTPHeaderTimeout      = 5 * time.Second
	HTTPIdleTimeout        = 30 * time.Second
	ShutdownTimeout        = time.Second
	DrainTimeout           = 5 * time.Second
	CacheSweepInterval     = time.Second
)

// 新しい参加者の制限と、配下ピアの手元の記録（ADR-0007）。
const (
	NewcomerPushDown        = 5
	PushDownPerRange        = 4
	AddressRateMultiplier   = 4
	NewcomerPeriod          = 24 * time.Hour
	NewcomerSuccesses       = 20
	StandingHalfLife        = time.Hour
	StandingMinFailures     = 3
	StandingFailureRatio    = 0.25
	StandingMinTimeout      = time.Second
	StandingCapacity        = 4096
	StandingTTL             = 30 * 24 * time.Hour
	StandingSaveInterval    = time.Minute
	AdmissionReloadInterval = 10 * time.Second
	MaxAdmissionFileBytes   = 8 << 20
)

// 除外リスト（ADR-0010）。除外した分を補う検索は、候補を広げながらこの件数まで調べる。
const (
	ExclusionReloadInterval = 10 * time.Second
	MaxExclusionFileBytes   = 16 << 20
	MaxConfigFileBytes      = 1 << 20
	ExclusionSearchLimit    = 2000
	ExclusionSearchGrowth   = 4
)

// 検索した側での順位の統合（ADR-0009）。数値は暫定。
const (
	UntrustedWeight    = 0.9
	UntrustedShare     = 0.5
	UntrustedPeerShare = 0.25
)

const EarlyFinishMax = 50 * time.Millisecond
const EarlyFinishFraction = 10

// 検索の期限と残り時間の差のうち、通信の遅れとみなす上限。これを超える分は時計のずれとして扱う（ADR-0013）。
const MaxQueryTransit = 500 * time.Millisecond

// 受信した残り時間を時間の型に直すときの上限。実際の期限はLimits.Timeoutで抑える。
const MaxQueryRemaining = time.Hour

// 外部で更新された証明書ファイルを確認する最短間隔。
const CertificateReloadInterval = time.Minute

// 証明書の監視と通知（ADR-0011）。
const (
	// 警告を始める残り期間の既定は、有効期間のこの分の1。上限はCertificateWarnMax。
	CertificateWarnFraction = 4
	CertificateWarnMax      = 14 * 24 * time.Hour
	// 証明書と鍵の置き換え途中を失敗と通知しないための猶予。
	CertificateReloadGrace  = 5 * time.Minute
	CertificateStartupRetry = time.Second
	AlertLogInterval        = time.Hour
	AlertResendInterval     = 24 * time.Hour
	AlertRetryInterval      = 5 * time.Minute
	AlertTimeout            = 10 * time.Second
	ReadyCheckTimeout       = time.Second
)

// 稼働中の索引の追加・削除（ADR-0011）。
const (
	MaxAdminBodyBytes = 32 << 20
	AdminTimeout      = 5 * time.Minute
)

// 検索語の保護（ADR-0020）。
const (
	MaxQueryGuardWords     = 1000
	MaxQueryGuardWordBytes = 256
	MaxQueryGuardFileBytes = 1 << 20
	// 1つの検索語から取り除く回数。超えたら検索を止める。
	MaxQueryGuardRemovals = 5
)

// 画面で変える設定と、再起動しない接続の切り替え（ADR-0021）。
const (
	MaxSettingsFileBytes = 1 << 20
	// 新しい接続を待って古い接続を残しておく、最長の時間。
	PeerSwapTimeout   = 10 * time.Second
	MaxCrawlSeeds     = 200
	MaxCrawlWikipedia = 10
	MaxCrawlPages     = 5000
	// 確認待ちがこの件数を超えたら、次の巡回を始めない。
	MaxPendingRecords = 20000
	CrawlStopTimeout  = 5 * time.Second
	CrawlCheckEvery   = time.Minute
	// 画面を開くリンクの期限と、画面を閉じたままにしたときの期限。
	UILinkTimeout     = 5 * time.Minute
	StartPollInterval = 250 * time.Millisecond // fws startが、fwsdの起動を待つ間隔
	StartLinkTimeout  = 15 * time.Second       // 受け付けを始めたfwsdから、画面のリンクをもらえるまで待つ時間
	StartPortTries    = 20                     // fws startが、空いている番号を探す数
	UISessionTimeout  = 12 * time.Hour
	MaxUISessions     = 16
	// 検索と、分類サービスの試験が終わるまで待てる長さ。
	UIRequestTimeout = 45 * time.Second
	MaxUIBodyBytes   = 2 << 20
	MaxAPIKeyBytes   = 4096
)
