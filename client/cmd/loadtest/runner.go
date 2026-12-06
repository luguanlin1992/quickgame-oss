package main

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	frameworkv1 "github.com/luguanlin1992/quickgame-oss/QuickGameCore/gen/framework/v1"
	"io"
	"net"
	"os"
	"sync"
	"time"

	gamev1 "example.local/demo/gen/client/v1"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/protocol/wire"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/protocol/wire/clientwire"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/server/auth"
	"google.golang.org/protobuf/proto"
)

// options 描述单次负载；玩家区间必须独占，避免不同压测进程互相接管会话。
type options struct {
	addr, key, scenario, ca, serverName      string
	realm                                    uint32
	startPlayer                              int64
	clients, ramp                            int // ramp 为每秒发起的客户端数，不保证登录成功速率。
	duration, interval, timeout, reportEvery time.Duration
	useTLS                                   bool
}

func (o options) validate() error {
	if o.clients <= 0 || o.ramp <= 0 || o.ramp > 1000000 || o.duration <= 0 || o.interval <= 0 || o.timeout <= 0 || o.reportEvery <= 0 {
		return errors.New("客户端数、速率及时间必须为正；每秒新增连接数最多 1000000")
	}
	if o.startPlayer <= 0 || int64(o.clients-1) > int64(^uint64(0)>>1)-o.startPlayer {
		return errors.New("玩家 ID 区间无效或溢出")
	}
	if o.scenario != "ping" && o.scenario != "counter" {
		return errors.New("scenario 必须是 ping 或 counter")
	}
	if _, err := auth.New([]byte(o.key), o.realm); err != nil {
		return err
	}
	host, _, err := net.SplitHostPort(o.addr)
	if err != nil {
		return err
	}
	if !o.useTLS {
		if ip := net.ParseIP(host); ip == nil || !ip.IsLoopback() {
			return errors.New("非回环地址必须使用 -tls")
		}
	}
	if !o.useTLS && (o.ca != "" || o.serverName != "") {
		return errors.New("-ca 和 -server-name 需要 -tls")
	}
	return nil
}

func (o options) tlsConfig() (*tls.Config, error) {
	if !o.useTLS {
		return nil, nil
	}
	cfg := &tls.Config{MinVersion: tls.VersionTLS12, ServerName: o.serverName}
	if o.ca != "" {
		data, err := os.ReadFile(o.ca)
		if err != nil {
			return nil, err
		}
		cfg.RootCAs = x509.NewCertPool()
		if !cfg.RootCAs.AppendCertsFromPEM(data) {
			return nil, errors.New("无有效 CA 证书")
		}
	}
	return cfg, nil
}

// runLoad 在所有登录尝试结束后开始保压计时；早登录的客户端在加压期也持续请求。
// 每连接最多一个在途请求，不自动重连或重试；取消关闭所有自有连接并等待工作协程退出。
// onReport 在调用协程同步执行，应快速返回；统计包含加压期与保压期。
func runLoad(parent context.Context, o options, onReport func(report)) (report, error) {
	if err := o.validate(); err != nil {
		return report{}, err
	}
	tlsCfg, err := o.tlsConfig()
	if err != nil {
		return report{}, err
	}
	signer, err := auth.New([]byte(o.key), o.realm)
	if err != nil {
		return report{}, err
	}
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	s := newMetrics()
	start := time.Now()
	var workers sync.WaitGroup
	rampDone := make(chan struct{})
	go func() {
		defer close(rampDone)
		var logins sync.WaitGroup
		// 不追赶调度延误，避免客户端短暂卡顿后集中补发建连请求。
		for i := 0; i < o.clients && ctx.Err() == nil; i++ {
			if i > 0 && !pause(ctx, time.Second/time.Duration(o.ramp)) {
				break
			}
			s.mu.Lock()
			s.r.Attempted++
			s.mu.Unlock()
			workers.Add(1)
			logins.Add(1)
			go func(player int64) { defer workers.Done(); client(ctx, o, tlsCfg, signer, player, s, logins.Done) }(o.startPlayer + int64(i))
		}
		logins.Wait()
	}()
	ticker := time.NewTicker(o.reportEvery)
	defer ticker.Stop()
	var holdStart time.Time
	var hold <-chan time.Time
	var timer *time.Timer
	done := rampDone
loop:
	for {
		select {
		case <-ctx.Done():
			break loop
		case <-done:
			done = nil
			holdStart = time.Now()
			timer = time.NewTimer(o.duration)
			hold = timer.C
		case <-hold:
			break loop
		case <-ticker.C:
			if onReport != nil {
				r := s.snapshot(time.Since(start))
				if !holdStart.IsZero() {
					r.HoldSeconds = time.Since(holdStart).Seconds()
				}
				onReport(r)
			}
		}
	}
	if timer != nil {
		timer.Stop()
	}
	elapsed := time.Since(start)
	before := s.snapshot(elapsed)
	cancel()
	<-rampDone // 调度器退出后才 Wait，保证不再有并发 Add。
	workers.Wait()
	r := s.snapshot(elapsed)
	r.OnlineAtStop = before.Online
	if !holdStart.IsZero() {
		r.HoldSeconds = max(0, elapsed.Seconds()-holdStart.Sub(start).Seconds())
	}
	return r, nil
}

func pause(ctx context.Context, d time.Duration) bool {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return ctx.Err() == nil
	}
}

func client(ctx context.Context, o options, tlsCfg *tls.Config, signer *auth.Signer, player int64, s *metrics, loginDone func()) {
	// 登录计数只完成一次；取消中的尝试不伪装成服务端登录失败。
	pending := true
	defer func() {
		if pending {
			loginDone()
		}
	}()
	failLogin := func(err error) {
		if ctx.Err() == nil {
			s.mu.Lock()
			s.r.LoginFailed++
			s.r.Errors["login:"+errorKey(err)]++
			s.mu.Unlock()
		}
	}
	token, err := signer.Sign(player, time.Now(), time.Hour)
	if err != nil {
		failLogin(err)
		return
	}
	dialCtx, cancel := context.WithTimeout(ctx, o.timeout)
	d := &net.Dialer{}
	var conn net.Conn
	if tlsCfg != nil {
		conn, err = (&tls.Dialer{NetDialer: d, Config: tlsCfg}).DialContext(dialCtx, "tcp", o.addr)
	} else {
		conn, err = d.DialContext(dialCtx, "tcp", o.addr)
	}
	cancel()
	if err != nil {
		failLogin(err)
		return
	}
	defer conn.Close()
	// 截止时间限制单次请求；父上下文取消可立即打断读取与写入。
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	stream := clientwire.New(conn, func(msg *frameworkv1.Envelope) error {
		if msg.Command == uint32(gamev1.PushCommand_PUSH_NOTICE) {
			var notice gamev1.NoticePush
			if proto.Unmarshal(msg.Body, &notice) != nil {
				return errProtocol
			}
		}
		s.mu.Lock()
		s.r.Pushes++
		s.mu.Unlock()
		return nil
	})
	defer stream.Close()
	login := new(frameworkv1.LoginResponse)
	err = stream.Exchange(1, uint32(gamev1.Command_COMMAND_LOGIN), &frameworkv1.LoginRequest{Ticket: token, AcceptPush: true}, login, o.timeout)
	if err == nil && (login.PlayerId != player || login.RealmId != o.realm) {
		err = errProtocol
	}
	if err != nil {
		failLogin(err)
		return
	}
	s.mu.Lock()
	s.r.LoggedIn++
	s.r.Online++
	s.r.PeakOnline = max(s.r.PeakOnline, s.r.Online)
	s.mu.Unlock()
	pending = false
	loginDone()
	defer func() { s.mu.Lock(); s.r.Online--; s.mu.Unlock() }()
	cmd := uint32(gamev1.CommandPing)
	var req proto.Message = &gamev1.PingRequest{}
	var resp proto.Message = new(gamev1.PingResponse)
	if o.scenario == "counter" {
		cmd = uint32(gamev1.CommandCounterAdd)
		req = &gamev1.CounterAddRequest{Delta: 1}
		resp = new(gamev1.CounterAddResponse)
	}
	for id := uint64(2); ctx.Err() == nil; id++ {
		began := time.Now()
		err := stream.Exchange(id, cmd, req, resp, o.timeout)
		s.request(time.Since(began), err, ctx.Err() != nil)
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			var code serverError
			// Busy/限流等响应不破坏协议关联；会话失效和网络错误终止该客户端。
			if !errors.As(err, &code) || code == serverError(uint32(frameworkv1.Code_CODE_SESSION_REPLACED)) || code == serverError(uint32(frameworkv1.Code_CODE_UNAUTHENTICATED)) || code == serverError(uint32(frameworkv1.Code_CODE_SHUTTING_DOWN)) {
				s.mu.Lock()
				s.r.Disconnected++
				s.mu.Unlock()
				return
			}
		}
		// interval 为请求开始时刻之间的最小间隔；慢响应时不积压、不补发。
		if err := stream.Wait(o.interval - time.Since(began)); err != nil {
			if ctx.Err() == nil {
				s.mu.Lock()
				s.r.Disconnected++
				s.r.Errors["idle:"+errorKey(err)]++
				s.mu.Unlock()
			}
			return
		}
	}
}

var errProtocol = clientwire.ErrProtocol

type serverError = clientwire.ServerError

func errorKey(err error) string {
	var code serverError
	if errors.As(err, &code) {
		return code.Error()
	}
	var ne net.Error
	if errors.As(err, &ne) && ne.Timeout() {
		return "timeout"
	}
	if errors.Is(err, errProtocol) || errors.Is(err, wire.ErrFrameSize) {
		return "protocol"
	}
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return "eof"
	}
	return "network_or_other"
}
