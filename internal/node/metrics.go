package node

import (
	"github.com/chinng-inta/flooding-web-search/internal/protocol"
	"github.com/chinng-inta/flooding-web-search/internal/transport"
	"github.com/prometheus/client_golang/prometheus"
	"time"
)

type Metrics struct {
	Registry                                                            *prometheus.Registry
	Sent, Received, Duplicates, Timeouts, Failures, Cancelled, Rejected prometheus.Counter
	OutboundRejected                                                    prometheus.Counter
	PushDownSkipped                                                     *prometheus.CounterVec
	Duration                                                            prometheus.Histogram
	QuerySent, QueryReceived                                            prometheus.Histogram
	Frames                                                              *prometheus.CounterVec
	QueryRejections, ConnectionRejections                               *prometheus.CounterVec
}

func NewMetrics() *Metrics {
	m := &Metrics{Registry: prometheus.NewRegistry()}
	counter := func(name, help string) prometheus.Counter {
		c := prometheus.NewCounter(prometheus.CounterOpts{Name: name, Help: help})
		m.Registry.MustRegister(c)
		return c
	}
	m.Sent = counter("fws_query_sent_total", "送信検索要求数")
	m.Received = counter("fws_query_received_total", "受信検索要求数")
	m.Duplicates = counter("fws_query_duplicates_total", "重複検索要求数")
	m.Timeouts = counter("fws_query_timeouts_total", "期限切れの検索処理数")
	m.Failures = counter("fws_query_failures_total", "検索経路または索引の失敗数")
	m.Cancelled = counter("fws_query_cancelled_total", "取消された検索処理数")
	m.Rejected = counter("fws_query_rejected_total", "資源制限で拒否した検索数")
	m.OutboundRejected = counter("fws_query_outbound_rate_rejected_total", "送信レート制限で省略した検索経路数")
	m.PushDownSkipped = prometheus.NewCounterVec(prometheus.CounterOpts{Name: "fws_push_down_skipped_total", Help: "押し下げ先に選ばなかった配下ピアの延べ数"}, []string{"reason"})
	m.Registry.MustRegister(m.PushDownSkipped)
	m.Frames = prometheus.NewCounterVec(prometheus.CounterOpts{Name: "fws_transport_frames_total", Help: "フレームの送受信段階と失敗・破棄理由"}, []string{"direction", "stage", "message_type", "reason"})
	m.Registry.MustRegister(m.Frames)
	m.QueryRejections = prometheus.NewCounterVec(prometheus.CounterOpts{Name: "fws_query_rejections_total", Help: "受信した検索要求を拒否した理由"}, []string{"reason"})
	m.ConnectionRejections = prometheus.NewCounterVec(prometheus.CounterOpts{Name: "fws_connection_rejections_total", Help: "接続を断った、または規則違反で切った理由"}, []string{"reason"})
	m.Registry.MustRegister(m.QueryRejections, m.ConnectionRejections)
	m.Duration = prometheus.NewHistogram(prometheus.HistogramOpts{Name: "fws_query_duration_seconds", Help: "クエリ処理時間", Buckets: prometheus.DefBuckets})
	m.QuerySent = prometheus.NewHistogram(prometheus.HistogramOpts{Name: "fws_query_sent", Help: "クエリごとのこのピアからの送信件数", Buckets: []float64{0, 1, 2, 3, 5, 10, 20, 25}})
	m.QueryReceived = prometheus.NewHistogram(prometheus.HistogramOpts{Name: "fws_query_received", Help: "クエリごとの下流を含む受信件数", Buckets: []float64{0, 1, 2, 3, 5, 10, 20, 50, 100}})
	m.Registry.MustRegister(m.Duration, m.QuerySent, m.QueryReceived)
	return m
}

func (n *Node) OnTransportEvent(event transport.FrameEvent) {
	n.Metrics.Frames.WithLabelValues(event.Direction, event.Stage, transport.FrameType(event.Type), event.Reason).Inc()
}
func (m *Metrics) Observe(start time.Time, s protocol.Stats, ownSent int) {
	m.Duration.Observe(time.Since(start).Seconds())
	m.QuerySent.Observe(float64(ownSent))
	m.QueryReceived.Observe(float64(s.Received))
}
