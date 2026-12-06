package notification

import (
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"sync"
)

// Registry 绑定推送编号和消息类型；启动前注册，冻结后并发读取。
type Registry struct {
	mu     sync.RWMutex // 保护注册表和冻结状态。
	frozen bool
	max    int
	types  map[uint32]protoreflect.MessageType
	names  map[protoreflect.FullName]bool
}

// NewRegistry 指定编码后正文上限；非正上限使所有注册失败。
func NewRegistry(maxBytes int) *Registry {
	return &Registry{max: maxBytes, types: make(map[uint32]protoreflect.MessageType), names: make(map[protoreflect.FullName]bool)}
}

// Register 注册独立推送消息类型，编号 0/1 保留，重复类型或冻结后拒绝。
func (r *Registry) Register(command uint32, p proto.Message) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.frozen || r.max <= 0 || command <= 1 || p == nil || !p.ProtoReflect().IsValid() {
		return ErrInvalidMessage
	}
	name := p.ProtoReflect().Descriptor().FullName()
	if r.types[command] != nil || r.names[name] {
		return ErrInvalidMessage
	}
	r.types[command] = p.ProtoReflect().Type()
	r.names[name] = true
	return nil
}

// Freeze 结束注册，之后允许验证消息。
func (r *Registry) Freeze() { r.mu.Lock(); r.frozen = true; r.mu.Unlock() }

// Encode 同步复制消息；调用期间调用方不得并发修改 protobuf 对象。
func (r *Registry) Encode(command uint32, p proto.Message) (Message, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	mt := r.types[command]
	if !r.frozen || mt == nil || p == nil || !p.ProtoReflect().IsValid() || p.ProtoReflect().Descriptor().FullName() != mt.Descriptor().FullName() || proto.Size(p) > r.max {
		return Message{}, ErrInvalidMessage
	}
	b, err := proto.Marshal(p)
	if err != nil {
		return Message{}, ErrInvalidMessage
	}
	return Message{Command: command, Body: b}, nil
}

// Validate 校验内部节点收到的正文，避免未注册类型、超限和坏 protobuf 入队。
func (r *Registry) Validate(m Message) error {
	r.mu.RLock()
	defer r.mu.RUnlock()
	mt := r.types[m.Command]
	if !r.frozen || mt == nil || len(m.Body) > r.max {
		return ErrInvalidMessage
	}
	if err := (proto.UnmarshalOptions{RecursionLimit: 32}).Unmarshal(m.Body, mt.New().Interface()); err != nil {
		return ErrInvalidMessage
	}
	return nil
}
