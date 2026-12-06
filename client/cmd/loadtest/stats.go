package main

import (
	"math"
	"sync"
	"time"
)

// report 是累计压测快照。延迟仅统计成功的业务请求，不含建连和登录。
type report struct {
	Pushes                uint64            `json:"pushes"`    // 接收到的主动推送，不计入请求成功数。
	Attempted             int               `json:"attempted"` // 已发起的客户端数，取消时可能少于目标。
	LoggedIn              int               `json:"logged_in"`
	LoginFailed           int               `json:"login_failed"`
	Online                int               `json:"online"`         // 当前已登录且尚未退出的客户端数。
	OnlineAtStop          int               `json:"online_at_stop"` // 主动清理连接之前的在线数，仅最终报告有效。
	PeakOnline            int               `json:"peak_online"`
	Disconnected          int               `json:"disconnected"` // 登录后意外退出，不含测试结束时主动关闭。
	Succeeded             uint64            `json:"succeeded"`
	Failed                uint64            `json:"failed"`
	Canceled              uint64            `json:"canceled"` // 测试结束时取消的在途业务请求，不计入失败率。
	Errors                map[string]uint64 `json:"errors"`   // 按阶段和稳定错误类别聚合，不保留票据或服务端错误文本。
	ElapsedSeconds        float64           `json:"elapsed_seconds"`
	HoldSeconds           float64           `json:"hold_seconds"`            // 全部登录尝试结束后的实际保压时间。
	SuccessRPS            float64           `json:"success_rps"`             // 从开始加压到采样时刻的累计成功吞吐量。
	LoginSuccessPercent   float64           `json:"login_success_percent"`   // 分母是已完成的登录尝试。
	RequestSuccessPercent float64           `json:"request_success_percent"` // 分母不含主动取消。
	P95Millis             int64             `json:"p95_ms"`                  // 1ms 桶上界；超过 60s 的尾桶用观测最大值表示。
	P99Millis             int64             `json:"p99_ms"`
	MaxMillis             int64             `json:"max_ms"`
}

// metrics 使用固定大小延迟直方图，避免长时间压测保存每条延迟导致内存增长。
type metrics struct {
	mu      sync.Mutex // 保护快照、错误计数与延迟桶；回调与网络 I/O 不持有此锁。
	r       report
	buckets [60002]uint64
}

func newMetrics() *metrics { return &metrics{r: report{Errors: make(map[string]uint64)}} }

func (s *metrics) request(d time.Duration, err error, canceled bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if canceled {
		s.r.Canceled++
		return
	}
	if err != nil {
		s.r.Failed++
		s.r.Errors["request:"+errorKey(err)]++
		return
	}
	s.r.Succeeded++
	ms := max(int64(1), int64(math.Ceil(float64(d)/float64(time.Millisecond))))
	s.r.MaxMillis = max(s.r.MaxMillis, ms)
	s.buckets[min(ms, 60001)]++
}

func (s *metrics) snapshot(elapsed time.Duration) report {
	s.mu.Lock()
	defer s.mu.Unlock()
	r := s.r
	r.Errors = make(map[string]uint64, len(s.r.Errors))
	for k, v := range s.r.Errors {
		r.Errors[k] = v
	}
	r.ElapsedSeconds = elapsed.Seconds()
	if elapsed > 0 {
		r.SuccessRPS = float64(r.Succeeded) / elapsed.Seconds()
	}
	if n := r.LoggedIn + r.LoginFailed; n > 0 {
		r.LoginSuccessPercent = 100 * float64(r.LoggedIn) / float64(n)
	}
	if n := r.Succeeded + r.Failed; n > 0 {
		r.RequestSuccessPercent = 100 * float64(r.Succeeded) / float64(n)
	}
	percentile := func(p uint64) int64 {
		if r.Succeeded == 0 {
			return 0
		}
		rank := (r.Succeeded*p + 99) / 100
		var count uint64
		for i, n := range s.buckets {
			count += n
			if count >= rank {
				if i == 60001 {
					return r.MaxMillis
				}
				return int64(i)
			}
		}
		return 0
	}
	r.P95Millis = percentile(95)
	r.P99Millis = percentile(99)
	return r
}
