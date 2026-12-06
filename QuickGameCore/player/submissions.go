package player

import (
	"context"
	"errors"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/player/playercmd"
	"sync"
	"time"
)

// SubmissionOptions 配置客户端 handler 成功后提交内部命令的服务级依赖。
// Context 与客户端请求独立，客户端断开后已经开始的 Sender 调用仍使用此生命周期。
type SubmissionOptions struct {
	Sender playercmd.Sender // 将封存的内部命令写入实际队列；成功表示已接纳。
	// Context 是服务生命周期，必须独立于单个客户端请求。
	Context context.Context
	// Timeout 限制每次真实队列提交；超时时结果按未知处理。
	Timeout time.Duration
	// MaxBodyBytes 限制客户端 handler 可收集的单条内部命令载荷。
	MaxBodyBytes int
}

// submissionState 用一把锁串行化停止接纳与 WaitGroup.Add，避免 Drain 与 Add 竞态。
type submissionState struct {
	mu      sync.Mutex
	stopped bool
	wg      sync.WaitGroup
	done    chan struct{}
	start   sync.Once
}

func newSubmissionState() *submissionState {
	return &submissionState{done: make(chan struct{})}
}

// begin 在停止检查与计数增加之间保持同一把锁，成功后调用方必须恰好调用 end。
func (s *submissionState) begin() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stopped {
		return false
	}
	s.wg.Add(1)
	return true
}

func (s *submissionState) end() { s.wg.Done() }

func (s *submissionState) stop() {
	s.mu.Lock()
	s.stopped = true
	s.mu.Unlock()
	s.start.Do(func() {
		go func() {
			s.wg.Wait()
			close(s.done)
		}()
	})
}

// submit 执行一次已离开玩家 actor 的真实入队，并保守分类无法确认的结果。
func (s *Service[S]) submit(message playercmd.Message) error {
	if s.submissionState == nil || !s.submissionState.begin() {
		return playercmd.ErrDraining
	}
	defer s.submissionState.end()
	ctx, cancel := context.WithTimeout(s.submissions.Context, s.submissions.Timeout)
	defer cancel()
	_, err := s.submissions.Sender.Submit(ctx, message)
	if err == nil {
		return nil
	}
	// 超时或生命周期取消可能发生在队列写入之后，不能向客户端声称明确未接收。
	if errors.Is(ctx.Err(), context.Canceled) || errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return playercmd.ErrResultUnknown
	}
	return err
}

// StopSubmissions 关闭真实入队准入；重复调用安全。
func (s *Service[S]) StopSubmissions() {
	if s.submissionState != nil {
		s.submissionState.stop()
	}
}

// DrainSubmissions 停止接纳新入队并等待已开始的 Sender 调用实际返回。
func (s *Service[S]) DrainSubmissions(ctx context.Context) error {
	if s.submissionState == nil {
		return nil
	}
	s.submissionState.stop()
	if ctx == nil {
		ctx = context.Background()
	}
	select {
	case <-s.submissionState.done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
