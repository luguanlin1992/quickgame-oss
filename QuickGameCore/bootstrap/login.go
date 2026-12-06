package bootstrap

import (
	"context"
	"errors"
	fw "github.com/luguanlin1992/quickgame-oss/QuickGameCore/gen/framework/v1"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/player"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/player/dispatch"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/server/session"
	"google.golang.org/protobuf/proto"
	"sync"
)

type binderFunc func(context.Context, *session.Session, player.Key, func(context.Context, any) ([]byte, error)) ([]byte, error)
type loginHandler func(context.Context, *session.Session, *fw.Envelope, binderFunc, func(error) uint32) *fw.Envelope

// LoginRegistry 保存多个强类型项目登录命令。
type LoginRegistry[S any] struct {
	mu                  sync.RWMutex
	frozen              bool
	handlers            map[uint32]loginHandler
	AlreadyLoggedInCode uint32
}

// RegisterLogin 注册强类型认证函数和可选的玩家串行响应补全函数。
func RegisterLogin[S, Req, Resp any, PReq interface {
	*Req
	proto.Message
}, PResp interface {
	*Resp
	proto.Message
}](r *LoginRegistry[S], command uint32, authenticate func(context.Context, PReq) (player.Key, PResp, error), complete func(context.Context, *S, PResp) error, alreadyBound ...func() PResp) error {
	if r == nil || command == 0 || command == 1 || command >= 0x70000000 || authenticate == nil {
		return errors.New("login registry, command and authenticator are required")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.frozen {
		return errors.New("login registry frozen")
	}
	if r.handlers == nil {
		r.handlers = map[uint32]loginHandler{}
	}
	if _, ok := r.handlers[command]; ok {
		return errors.New("duplicate login command")
	}
	r.handlers[command] = func(ctx context.Context, sess *session.Session, e *fw.Envelope, bind binderFunc, codeFor func(error) uint32) *fw.Envelope {
		if _, ok := sess.Identity(); ok {
			if len(alreadyBound) > 0 && alreadyBound[0] != nil {
				body, err := (proto.MarshalOptions{Deterministic: true}).Marshal(alreadyBound[0]())
				if err != nil {
					return loginReply(e, uint32(fw.Code_CODE_INTERNAL), nil)
				}
				return loginReply(e, uint32(fw.Code_CODE_OK), body)
			}
			code := r.AlreadyLoggedInCode
			if code == 0 {
				code = uint32(fw.Code_CODE_BAD_REQUEST)
			}
			return loginReply(e, code, nil)
		}
		req := PReq(new(Req))
		if err := (proto.UnmarshalOptions{RecursionLimit: 32}).Unmarshal(e.Body, req); err != nil {
			return loginReply(e, uint32(fw.Code_CODE_BAD_REQUEST), nil)
		}
		key, res, err := authenticate(ctx, req)
		if err != nil {
			var clientErr *dispatch.ClientError
			if errors.As(err, &clientErr) {
				return loginReply(e, codeFor(err), nil)
			}
			return loginReply(e, uint32(fw.Code_CODE_UNAUTHENTICATED), nil)
		}
		if key.RealmID == 0 && key.PlayerID == 0 {
			body, err := (proto.MarshalOptions{Deterministic: true}).Marshal(res)
			if err != nil {
				return loginReply(e, uint32(fw.Code_CODE_INTERNAL), nil)
			}
			return loginReply(e, uint32(fw.Code_CODE_OK), body)
		}
		body, err := bind(ctx, sess, key, func(ctx context.Context, state any) ([]byte, error) {
			s, ok := state.(*S)
			if !ok {
				return nil, errors.New("invalid login state")
			}
			if complete != nil {
				if err := complete(ctx, s, res); err != nil {
					return nil, err
				}
			}
			return (proto.MarshalOptions{Deterministic: true}).Marshal(res)
		})
		if err != nil {
			return loginReply(e, codeFor(err), nil)
		}
		return loginReply(e, uint32(fw.Code_CODE_OK), body)
	}
	return nil
}
func (r *LoginRegistry[S]) handle(ctx context.Context, s *session.Session, e *fw.Envelope, b binderFunc, codeFor func(error) uint32) *fw.Envelope {
	if r == nil {
		return nil
	}
	r.mu.RLock()
	h := r.handlers[e.Command]
	r.mu.RUnlock()
	if h == nil {
		return nil
	}
	return h(ctx, s, e, b, codeFor)
}
func loginReply(req *fw.Envelope, code uint32, body []byte) *fw.Envelope {
	return &fw.Envelope{ProtocolVersion: 1, Command: req.Command, RequestId: req.RequestId, Kind: fw.Kind_KIND_RESPONSE, Code: code, Body: body}
}

func (r *LoginRegistry[S]) commandIDs() []uint32 {
	if r == nil {
		return nil
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]uint32, 0, len(r.handlers))
	for id := range r.handlers {
		out = append(out, id)
	}
	return out
}
