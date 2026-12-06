package playercmd

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"sync"

	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/player/dispatch"
	"google.golang.org/protobuf/proto"
)

type commandHandler[S any] struct {
	typeName string
	new      func() proto.Message
	run      func(context.Context, *S, proto.Message) error
}

// Registry 是启动期可变、冻结后并发只读的强类型内部命令白名单。
type Registry[S any] struct {
	mu      sync.RWMutex // 保护注册映射和冻结状态。
	frozen  bool         // 冻结后不能更改命令到类型和处理器的绑定。
	maxBody int
	byID    map[uint32]commandHandler[S]
	byType  map[string]uint32
}

// NewRegistry 创建内部命令注册表；maxBodyBytes 非正数会使注册和准备失败。
func NewRegistry[S any](maxBodyBytes int) *Registry[S] {
	return &Registry[S]{maxBody: maxBodyBytes, byID: make(map[uint32]commandHandler[S]), byType: make(map[string]uint32)}
}

// Register 将内部编号绑定到唯一 protobuf 类型与强类型业务处理器。
// handler 只有在确定请求因业务规则不可执行时才应返回包装了 ErrBusinessRejected 的错误；
// 未标记的错误会保留为可重试错误，以涵盖数据库、缓存等依赖的暂时性故障。
func Register[S any, P proto.Message](r *Registry[S], id uint32, prototype P, handler func(context.Context, *S, P) error) error {
	if r == nil || id < InternalCommandMin || id > InternalCommandMax || handler == nil || r.maxBody <= 0 || nilProto(prototype) {
		return ErrInvalid
	}
	name := string(prototype.ProtoReflect().Descriptor().FullName())
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.frozen {
		return dispatch.ErrFrozen
	}
	if _, exists := r.byID[id]; exists {
		return fmt.Errorf("%w: command %d", dispatch.ErrDuplicate, id)
	}
	if owner, exists := r.byType[name]; exists {
		return fmt.Errorf("%w: protobuf %s is registered as %d", dispatch.ErrMessageReused, name, owner)
	}
	messageType := prototype.ProtoReflect().Type()
	messagePointerType := reflect.TypeOf(prototype)
	newMessage := messageType.New().Interface()
	if !reflect.TypeOf(newMessage).AssignableTo(messagePointerType) {
		return ErrInvalid
	}
	r.byID[id] = commandHandler[S]{
		typeName: name,
		new: func() proto.Message {
			return messageType.New().Interface()
		},
		run: func(ctx context.Context, state *S, msg proto.Message) error {
			return handler(ctx, state, msg.(P))
		},
	}
	r.byType[name] = id
	return nil
}

// Freeze 结束注册，之后可并发调用 Prepare。
func (r *Registry[S]) Freeze() {
	if r == nil {
		return
	}
	r.mu.Lock()
	r.frozen = true
	r.mu.Unlock()
}

// Prepare 校验信封和 protobuf，仅生成供玩家 actor 内执行的一次性工作闭包。
func (r *Registry[S]) Prepare(m Message) (dispatch.Prepared[S], error) {
	if r == nil {
		return dispatch.Prepared[S]{}, ErrInvalid
	}
	r.mu.RLock()
	if !r.frozen {
		r.mu.RUnlock()
		return dispatch.Prepared[S]{}, dispatch.ErrNotFrozen
	}
	h, ok := r.byID[m.Command]
	maxBody := r.maxBody
	r.mu.RUnlock()
	if !ok {
		return dispatch.Prepared[S]{}, dispatch.ErrUnknownCommand
	}
	if err := validateIdentity(m); err != nil || len(m.Body) > maxBody {
		return dispatch.Prepared[S]{}, ErrInvalid
	}
	request := h.new()
	if err := (proto.UnmarshalOptions{RecursionLimit: 32}).Unmarshal(m.Body, request); err != nil || !request.ProtoReflect().IsValid() || string(request.ProtoReflect().Descriptor().FullName()) != h.typeName {
		return dispatch.Prepared[S]{}, ErrInvalid
	}
	canonical, err := (proto.MarshalOptions{Deterministic: true}).Marshal(request)
	if err != nil || len(canonical) > maxBody {
		return dispatch.Prepared[S]{}, ErrInvalid
	}
	m.Body = canonical
	id, digest, err := Operation(m)
	if err != nil {
		return dispatch.Prepared[S]{}, err
	}
	return dispatch.Prepared[S]{
		Mode:         dispatch.Write,
		RetainsState: false,
		OperationID:  id,
		Digest:       digest,
		Run: func(ctx context.Context, state *S) ([]byte, error) {
			if state == nil {
				return nil, errors.New("player state is required")
			}
			if err := h.run(ctx, state, request); err != nil {
				return nil, err
			}
			return []byte{}, nil
		},
	}, nil
}

func nilProto(message proto.Message) bool {
	if message == nil {
		return true
	}
	v := reflect.ValueOf(message)
	return (v.Kind() == reflect.Pointer || v.Kind() == reflect.Interface) && v.IsNil()
}
