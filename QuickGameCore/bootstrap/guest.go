package bootstrap

import (
	"context"
	"errors"
	fw "github.com/luguanlin1992/quickgame-oss/QuickGameCore/gen/framework/v1"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/player/dispatch"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/server/session"
	"google.golang.org/protobuf/proto"
	"sync"
)

type guestHandler func(context.Context, *fw.Envelope) *fw.Envelope

// CommandRegistry 保存公开无状态命令及仅在登录前处理的命令。
type CommandRegistry struct {
	mu        sync.RWMutex
	frozen    bool
	commands  map[uint32]guestHandler
	stateless map[uint32]guestHandler
}

// RegisterStateless 注册无玩家状态的 N 命令；handler 不得执行持久化或修改玩家数据。
func RegisterStateless[Req, Resp any, PReq interface {
	*Req
	proto.Message
}, PResp interface {
	*Resp
	proto.Message
}](r *CommandRegistry, id uint32, handle func(context.Context, PReq) (PResp, error)) error {
	return registerGuest(r, id, handle, true)
}

// RegisterGuest 注册仅在会话绑定身份前处理的命令。
func RegisterGuest[Req, Resp any, PReq interface {
	*Req
	proto.Message
}, PResp interface {
	*Resp
	proto.Message
}](r *CommandRegistry, id uint32, handle func(context.Context, PReq) (PResp, error)) error {
	return registerGuest(r, id, handle, false)
}
func registerGuest[Req, Resp any, PReq interface {
	*Req
	proto.Message
}, PResp interface {
	*Resp
	proto.Message
}](r *CommandRegistry, id uint32, fn func(context.Context, PReq) (PResp, error), stateless bool) error {
	if r == nil || id == 0 || id == 1 || id >= 0x70000000 || fn == nil {
		return errors.New("registry, public command and handler are required")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.frozen {
		return errors.New("command registry frozen")
	}
	if r.commands == nil {
		r.commands = map[uint32]guestHandler{}
		r.stateless = map[uint32]guestHandler{}
	}
	target := r.commands
	if stateless {
		target = r.stateless
	}
	if _, ok := r.commands[id]; ok {
		return errors.New("duplicate public command")
	}
	if _, ok := r.stateless[id]; ok {
		return errors.New("duplicate public command")
	}
	target[id] = func(ctx context.Context, e *fw.Envelope) *fw.Envelope {
		req := PReq(new(Req))
		if err := (proto.UnmarshalOptions{RecursionLimit: 32}).Unmarshal(e.Body, req); err != nil {
			return loginReply(e, uint32(fw.Code_CODE_BAD_REQUEST), nil)
		}
		res, err := fn(ctx, req)
		if err != nil {
			return loginReply(e, businessCode(err), nil)
		}
		body, err := (proto.MarshalOptions{Deterministic: true}).Marshal(res)
		if err != nil {
			return loginReply(e, uint32(fw.Code_CODE_INTERNAL), nil)
		}
		return loginReply(e, uint32(fw.Code_CODE_OK), body)
	}
	return nil
}
func (r *CommandRegistry) handle(ctx context.Context, s *session.Session, e *fw.Envelope) *fw.Envelope {
	if r == nil {
		return nil
	}
	r.mu.RLock()
	h := r.stateless[e.Command]
	if h == nil {
		if _, bound := s.Identity(); !bound {
			h = r.commands[e.Command]
		}
	}
	r.mu.RUnlock()
	if h == nil {
		return nil
	}
	return h(ctx, e)
}

func (r *CommandRegistry) commandIDs() []uint32 {
	if r == nil {
		return nil
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]uint32, 0, len(r.commands)+len(r.stateless))
	for id := range r.commands {
		out = append(out, id)
	}
	for id := range r.stateless {
		out = append(out, id)
	}
	return out
}

func businessCode(err error) uint32 {
	var c *dispatch.ClientError
	if errors.As(err, &c) && c.Code > 0 {
		return c.Code
	}
	return uint32(fw.Code_CODE_INTERNAL)
}
