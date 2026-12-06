// Package dispatch 将强类型业务函数适配为原始协议载荷处理器。
// 不负责认证、玩家调度或持久化；调用者必须保证状态的串行访问。
package dispatch

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/storage/persistence"
	"sync"

	"google.golang.org/protobuf/proto"
)

var (
	ErrBadRequest      = errors.New("invalid request body")
	ErrUnknownCommand  = errors.New("unknown command")
	ErrInvalidResponse = errors.New("invalid handler response")
	ErrDuplicate       = errors.New("duplicate command")
	ErrMessageReused   = errors.New("request or response type already belongs to another command")
	ErrFrozen          = errors.New("router is frozen")
	ErrNotFrozen       = errors.New("router is not frozen")
	ErrReservedCommand = errors.New("command number is reserved for internal commands")
)

// Mode 指示 handler 是否为内存操作、持久化读取或持久化写入。
type Mode uint8

const (
	// Transient 表示只修改进程内状态，不使用持久化事务。
	Transient Mode = iota
	// Read 表示通过持久化读取边界访问状态。
	Read
	// Write 表示通过事务和操作 ID 执行持久化写入。
	Write
)

// Prepared 保存已解码命令及其一次性执行闭包。
type Prepared[S any] struct {
	RetainsState bool                                      // 普通内存 handler 可能保留状态；执行失败也不能据此假定状态未修改。
	Mode         Mode                                      // 执行时使用的状态及持久化边界。
	OperationID  string                                    // Write handler 的幂等键；其他模式为空。
	Digest       [32]byte                                  // 确认相同操作 ID 重放的是同一请求内容。
	Run          func(context.Context, *S) ([]byte, error) // 仅可在所属玩家串行范围内调用一次。
}
type handler[S any] func([]byte) (Prepared[S], error)

type MessagePointer[T any] interface {
	*T
	proto.Message
}

// RegisterRead 注册只读 handler；handler 不应修改持久化状态。
func RegisterRead[S, Req, Resp any, PReq MessagePointer[Req], PResp MessagePointer[Resp]](r *Router[S], id uint32, fn func(context.Context, *S, PReq) (PResp, error)) error {
	return register(r, id, fn, Read, (func(PReq) string)(nil), false)
}

// RegisterWrite 注册持久化 handler，并从请求提取幂等操作 ID。
func RegisterWrite[S, Req, Resp any, PReq MessagePointer[Req], PResp MessagePointer[Resp]](r *Router[S], id uint32, fn func(context.Context, *S, PReq) (PResp, error), operationID func(PReq) string) error {
	if operationID == nil {
		return errors.New("operation id extractor is required")
	}
	return register(r, id, fn, Write, operationID, false)
}

// Router 的零值可用。启动前注册，Freeze 后可以并发读取；不能复制已使用的 Router。
// S 由调用方持有，Router 不共享或锁定不同玩家的状态。
type Router[S any] struct {
	mu        sync.RWMutex // 注册写锁与冻结后查询读锁。
	frozen    bool         // 冻结后拒绝注册，保证并发读取稳定。
	routes    map[uint32]handler[S]
	requests  map[string]uint32 // 防止同一请求消息类型绑定多个命令。
	responses map[string]uint32 // 防止同一响应消息类型绑定多个命令。
}

// Register 从 handler 推导请求和响应类型，每次执行创建独立请求。
// 业务错误原样向上返回；panic 留给玩家运行时隔离，不能在此吞掉。
func Register[S, Req, Resp any, PReq interface {
	*Req
	proto.Message
}, PResp interface {
	*Resp
	proto.Message
}](
	r *Router[S], id uint32, fn func(context.Context, *S, PReq) (PResp, error),
) error {
	return register(r, id, fn, Transient, (func(PReq) string)(nil), true)
}

func register[S, Req, Resp any, PReq MessagePointer[Req], PResp MessagePointer[Resp]](r *Router[S], id uint32, fn func(context.Context, *S, PReq) (PResp, error), mode Mode, operationID func(PReq) string, retainsState bool) error {
	if r == nil || id == 0 || fn == nil {
		return errors.New("router, nonzero command and handler are required")
	}
	if id >= 0x70000000 {
		return ErrReservedCommand
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.frozen {
		return ErrFrozen
	}
	if _, exists := r.routes[id]; exists {
		return fmt.Errorf("%w: %d", ErrDuplicate, id)
	}
	requestName := string(PReq(new(Req)).ProtoReflect().Descriptor().FullName())
	responseName := string(PResp(new(Resp)).ProtoReflect().Descriptor().FullName())
	if owner, exists := r.requests[requestName]; exists {
		return fmt.Errorf("%w: request %s, command %d", ErrMessageReused, requestName, owner)
	}
	if owner, exists := r.responses[responseName]; exists {
		return fmt.Errorf("%w: response %s, command %d", ErrMessageReused, responseName, owner)
	}
	if r.routes == nil {
		r.routes = make(map[uint32]handler[S])
		r.requests = make(map[string]uint32)
		r.responses = make(map[string]uint32)
	}
	r.requests[requestName] = id
	r.responses[responseName] = id
	r.routes[id] = func(body []byte) (Prepared[S], error) {
		var prepared Prepared[S]
		req := PReq(new(Req))
		if err := (proto.UnmarshalOptions{RecursionLimit: 32}).Unmarshal(body, req); err != nil {
			return prepared, fmt.Errorf("%w: %v", ErrBadRequest, err)
		}
		prepared.Mode = mode
		prepared.RetainsState = retainsState
		if mode == Write {
			prepared.OperationID = operationID(req)
			if !persistence.ValidOperationID(prepared.OperationID) {
				return prepared, ErrBadRequest
			}
			canonical, err := (proto.MarshalOptions{Deterministic: true}).Marshal(req)
			if err != nil {
				return prepared, ErrBadRequest
			}
			prepared.Digest = sha256.Sum256(canonical)
		}
		prepared.Run = func(ctx context.Context, s *S) ([]byte, error) {
			res, err := fn(ctx, s, req)
			if err != nil {
				return nil, err
			}
			var msg proto.Message = res
			if msg == nil || !msg.ProtoReflect().IsValid() {
				return nil, ErrInvalidResponse
			}
			data, err := proto.Marshal(msg)
			if err != nil {
				return nil, fmt.Errorf("%w: %v", ErrInvalidResponse, err)
			}
			return data, nil
		}
		return prepared, nil
	}
	return nil
}

// Freeze 结束注册；之后可并发查询和执行路由。
func (r *Router[S]) Freeze() { r.mu.Lock(); r.frozen = true; r.mu.Unlock() }

// Has 报告路由是否注册了指定命令编号。
func (r *Router[S]) Has(id uint32) bool {
	r.mu.RLock()
	defer r.mu.RUnlock()
	_, ok := r.routes[id]
	return ok
}

// Execute 返回独立序列化结果。handler 不得保留状态或请求用于后台写入。
func (r *Router[S]) Execute(ctx context.Context, s *S, id uint32, body []byte) ([]byte, error) {
	if s == nil {
		return nil, errors.New("state is required")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	p, err := r.Prepare(id, body)
	if err != nil {
		return nil, err
	}
	return p.Run(ctx, s)
}

// Prepare 必须在玩家串行范围内调用，生成的请求闭包只允许执行一次。
func (r *Router[S]) Prepare(id uint32, body []byte) (Prepared[S], error) {
	r.mu.RLock()
	frozen := r.frozen
	fn := r.routes[id]
	r.mu.RUnlock()
	if !frozen {
		return Prepared[S]{}, ErrNotFrozen
	}
	if fn == nil {
		return Prepared[S]{}, ErrUnknownCommand
	}
	return fn(body)
}

// ClientError 是允许公开给客户端的业务错误码，不承载内部错误详情。
// 应用层负责校验 code 是否属于其协议定义。
type ClientError struct{ Code uint32 }

func (e *ClientError) Error() string { return fmt.Sprintf("business error %d", e.Code) }

// RegisterStateless 注册不保留、不依赖玩家临时状态的内存 handler。
// 注册者负责该承诺；框架不能从指针或执行结果自动判断状态是否修改。
func RegisterStateless[S, Req, Resp any, PReq MessagePointer[Req], PResp MessagePointer[Resp]](r *Router[S], id uint32, fn func(context.Context, *S, PReq) (PResp, error)) error {
	return register(r, id, fn, Transient, (func(PReq) string)(nil), false)
}
