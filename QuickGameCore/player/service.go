// Package player 提供与业务状态解耦的单玩家串行执行、认证和生命周期管理。
package player

import (
	"context"
	"errors"
	frameworkv1 "github.com/luguanlin1992/quickgame-oss/QuickGameCore/gen/framework/v1"
	"log/slog"
	"sync"
	"time"

	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/cluster/notification"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/player/actor"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/player/admission"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/player/dispatch"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/player/ownership"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/player/playercmd"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/server/session"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/storage/persistence"
	"google.golang.org/protobuf/proto"
)

// Key 使用区服和玩家 ID 作为 actor 的隔离键。
type Key = ownership.Key
type command struct {
	flush            bool                                       // 仅框架维护入口设置，网络请求不能构造。
	activate         bool                                       // 仅受控离线激活入口设置；在 actor 内获取已有玩家的空闲归属。
	verified         bool                                       // 仅可信服务端调用设置；客户端无法构造。
	verifiedComplete func(context.Context, any) ([]byte, error) // 在 Store 工作副本中读取登录响应。
	verifiedAttempt  *verifiedAttempt                           // 调用方取消与 actor 最终提交之间的线性化状态。
	internal         bool                                       // 内部命令独立于客户端 session/generation 校验。
	activationOwner  ownership.Token                            // 内部恢复已有本地归属时必须与投递预期代次一致。
	delivery         playercmd.Delivery                         // 已认证 RPC 携带的信封及预期 owner。
	session          *session.Session                           // 登录携带连接事实；即便绑定失败也能观察关闭。
	kind             uint32                                     // 业务命令类型；登录命令走可信身份处理路径。
	// sessionID 与 generation 一起拒绝已被新连接替换的旧会话请求。
	sessionID, generation uint64
	body                  []byte // 原始请求载荷在提交前复制，避免调用者后续修改。
}
type result struct {
	effects     []notification.Effect // 成功执行后转交，取消导致结果无人领取时允许丢弃。
	submissions []playercmd.Message   // handler 成功后由 Handle 在 actor 外真实入队。
	generation  uint64                // 登录成功时返回给连接绑定的会话代次。
	body        []byte                // handler 序列化后的响应正文。
	code        uint32                // 供外层映射为协议响应码。
	owner       ownership.Token       // 离线激活/内部恢复确认的归属代次。
}

// verifiedAttempt 将调用方取消与会话绑定/actor 发布串行化；锁只覆盖最终短提交，不覆盖外部回调。
type verifiedAttempt struct {
	mu        sync.Mutex
	canceled  bool
	committed bool
	body      []byte
}

// abort 阻止尚未提交的登录；如果 actor 已提交，则其响应胜过随后观察到的 Call 错误。
func (a *verifiedAttempt) abort() ([]byte, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.committed {
		return append([]byte(nil), a.body...), true
	}
	a.canceled = true
	return nil, false
}

var (
	// ErrInvalidVerifiedKey 表示可信登录没有提供完整的玩家身份键。
	ErrInvalidVerifiedKey = errors.New("verified player key must be nonzero")
	// ErrVerifiedLoginUnsupported 表示启用多实例归属时不能使用单实例可信绑定。
	ErrVerifiedLoginUnsupported = errors.New("verified login is unsupported with ownership configured")
)

// Service 验证连接会话并将玩家命令提交到单写者运行时。
type Service[S any] struct {
	flushMu               sync.Mutex // 串行化写回扫描和停服保存，不与生命周期锁嵌套 I/O。
	writeback             *WritebackOptions
	writeStore            persistence.WritebackStore[S]
	notifications         *NotificationOptions
	submissions           *SubmissionOptions
	submissionState       *submissionState
	push                  *PushOptions
	internal              *playercmd.Registry[S]
	idleOwnership         ownership.IdleAcquirer
	idleActivationAllowed func() bool
	nodeID                string
	prepareContext        func(context.Context, Key) (CommandContext, error)
	maxFrameBytes         uint32
	newState              func(Key) *S
	routeMu               sync.Mutex // 串行化目录修复游标，不与生命周期锁嵌套执行 I/O。
	routeCursor           uint64

	lifecycleMu                sync.Mutex // 保护 records、实例/会话序号和记录字段；持有时禁止调用 runtime。
	sweepMu                    sync.Mutex // 串行化维护轮次与 cursor。
	records                    map[Key]*lifecycleRecord
	serial, generation, cursor uint64
	lifecycle                  LifecycleOptions
	owners                     ownership.Coordinator
	gate                       *admission.Gate

	signer                Authenticator                        // 验证登录票据并确认可信玩家身份。
	runtime               *actor.Runtime[Key, command, result] // 按玩家隔离并串行执行命令。
	allowClientCode       func(uint32) bool
	log                   *slog.Logger
	verifiedBeforePublish func() // 仅用于 player 包测试同步最终提交边界；生产配置保持 nil。
}

// New 校验调用方依赖并冻结路由；每个玩家的状态仅在所属 actor 中访问。
func New[S any](cfg Options[S]) (*Service[S], error) {
	// 构造阶段只检查依赖和规范化配置；真正的外部 I/O 由命令执行或维护流程完成。
	if cfg.Authenticator == nil || cfg.Router == nil || cfg.NewState == nil || cfg.Logger == nil {
		return nil, errors.New("authenticator, router, state factory and logger are required")
	}
	if cfg.Lifecycle.IdleTimeout == 0 {
		cfg.Lifecycle.IdleTimeout = 5 * time.Minute
	}
	if cfg.Lifecycle.IdleTimeout < 0 {
		return nil, errors.New("player idle timeout must be positive")
	}
	if cfg.Admission == nil {
		cfg.Admission, _ = admission.New(12)
	}
	if cfg.Store != nil && cfg.MaxFrameBytes <= 64 {
		return nil, errors.New("persistent frame budget must exceed 64 bytes")
	}
	// Push 和通知配置会被 actor/后台流程长期借用，因此复制可变选项并冻结注册表，
	// 使构造返回后调用方不能再通过注册表改变已运行服务的协议视图。
	if cfg.Push != nil {
		if cfg.Ownership == nil || cfg.Push.Registry == nil || cfg.Push.Guard == nil || cfg.Push.NodeID == "" || cfg.Push.Send == nil || cfg.Push.Healthy == nil {
			return nil, errors.New("incomplete push options")
		}
		copyOptions := *cfg.Push
		cfg.Push = &copyOptions
		cfg.Push.Registry.Freeze()
		if cfg.NodeID == "" {
			cfg.NodeID = cfg.Push.NodeID
		}
	}
	if cfg.Internal != nil {
		if cfg.Ownership == nil || cfg.Store == nil {
			return nil, errors.New("internal commands require ownership and writeback store")
		}
		if cfg.NodeID == "" {
			return nil, errors.New("node id is required for internal commands")
		}
		cfg.Internal.Freeze()
	}
	if cfg.Notifications != nil {
		n := *cfg.Notifications
		if n.Registry == nil || n.Send == nil {
			return nil, errors.New("incomplete notification options")
		}
		if n.Context == nil {
			n.Context = context.Background()
		}
		if n.Timeout == 0 {
			n.Timeout = 2 * time.Second
		}
		if n.MaxMessages == 0 {
			n.MaxMessages = 16
		}
		if n.MaxBytes == 0 {
			n.MaxBytes = 256 << 10
		}
		if n.Timeout < 0 || n.MaxMessages < 0 || n.MaxBytes < 0 {
			return nil, errors.New("invalid notification limits")
		}
		n.Registry.Freeze()
		cfg.Notifications = &n
	}
	if cfg.Submissions != nil {
		submissions := *cfg.Submissions
		if submissions.Sender == nil {
			return nil, errors.New("incomplete player command submission options")
		}
		if submissions.Context == nil {
			submissions.Context = context.Background()
		}
		if submissions.Timeout == 0 {
			submissions.Timeout = 2 * time.Second
		}
		if submissions.MaxBodyBytes == 0 {
			submissions.MaxBodyBytes = 16 << 10
		}
		if submissions.Timeout < 0 || submissions.MaxBodyBytes < 0 {
			return nil, errors.New("invalid player command submission limits")
		}
		cfg.Submissions = &submissions
	}
	writeStore, managed := cfg.Store.(persistence.WritebackStore[S])
	if cfg.Internal != nil && !managed {
		return nil, persistence.ErrWritebackUnsupported
	}
	// 有缓存的存储始终需要维护，包括只执行 Durable/Read 的调用者。
	if managed && cfg.Writeback == nil {
		cfg.Writeback = &WritebackOptions{}
	}
	if cfg.Writeback != nil {
		normalized, err := cfg.Writeback.normalized()
		if err != nil {
			return nil, err
		}
		cfg.Writeback = &normalized
		var ok bool
		writeStore, ok = cfg.Store.(persistence.WritebackStore[S])
		if !ok {
			return nil, persistence.ErrWritebackUnsupported
		}
	}
	// 路由在服务启动前固定；命令 1 由本服务负责认证和建立会话，不能交给业务路由覆盖。
	routes, logger, opts := cfg.Router, cfg.Logger, cfg.Runtime
	routes.Freeze()
	if routes.Has(1) {
		return nil, errors.New("login command is reserved")
	}
	svc := &Service[S]{writeback: cfg.Writeback, writeStore: writeStore, notifications: cfg.Notifications, submissions: cfg.Submissions, push: cfg.Push, internal: cfg.Internal, idleOwnership: cfg.IdleOwnership, idleActivationAllowed: cfg.IdleActivationAllowed, nodeID: cfg.NodeID, prepareContext: cfg.PrepareContext, maxFrameBytes: cfg.MaxFrameBytes, newState: cfg.NewState, signer: cfg.Authenticator, log: logger, allowClientCode: cfg.AllowClientCode, records: make(map[Key]*lifecycleRecord), lifecycle: cfg.Lifecycle, owners: cfg.Ownership, gate: cfg.Admission}
	if cfg.Submissions != nil {
		svc.submissionState = newSubmissionState()
	}
	// 每个 actor 只创建一次状态和生命周期记录；后续命令在同一 actor 内串行执行，
	// 因而业务状态无需额外锁。服务级生命周期锁只保护记录元数据，不能在持锁时调用 runtime。
	r, err := actor.New(opts, func(key Key) actor.Handler[command, result] {
		p := newState(cfg.NewState, key)
		rec := svc.newRecord(key)
		var generation, sessionID uint64
		var owner ownership.Token
		return func(ctx context.Context, cmd command) (result, error) {
			defer func() {
				if value := recover(); value != nil {
					svc.lifecycleMu.Lock()
					rec.poisoned = true
					svc.lifecycleMu.Unlock()
					panic(value)
				}
			}()
			if cmd.flush {
				return result{}, svc.flushPlayer(ctx, key, owner)
			}
			if cmd.activate {
				oldOwner := owner
				token, err := svc.activateActor(ctx, key, rec, &owner, &p, cmd.activationOwner)
				if oldOwner != owner {
					generation, sessionID, err = svc.invalidateOldSession(err)
					svc.lifecycleMu.Lock()
					rec.generation = generation
					svc.lifecycleMu.Unlock()
				}
				return result{owner: token}, err
			}
			if cmd.internal {
				oldOwner := owner
				res, err := svc.executeInternalActor(ctx, key, &p, rec, &owner, cmd.delivery)
				if oldOwner != owner {
					generation, sessionID, err = svc.invalidateOldSession(err)
					svc.lifecycleMu.Lock()
					rec.generation = generation
					svc.lifecycleMu.Unlock()
				}
				return res, err
			}
			if cmd.kind == uint32(1) {
				// 登录是唯一允许替换当前会话的路径。先确认连接仍有效，再申请代次和归属，
				// 避免已关闭连接或无法完成初始化的请求污染生命周期状态。
				if cmd.session == nil {
					return result{}, session.ErrClosed
				}
				if _, closed := cmd.session.ClosedAt(); closed {
					return result{}, session.ErrClosed
				}
				var completionBody []byte
				var err error
				if cmd.verified && (cfg.Ownership != nil || cfg.IdleOwnership != nil) {
					return result{}, ErrVerifiedLoginUnsupported
				}
				// 显式启用按需建档时，票据和可信登录都必须先确保玩家主键存在。
				if cfg.EnsurePlayer != nil {
					if err := cfg.EnsurePlayer(ctx, key); err != nil {
						return result{}, err
					}
				}
				if cmd.verified {
					if cmd.verifiedComplete != nil {
						if cfg.Store == nil {
							return result{}, persistence.ErrUnavailable
						}
						prepared := CommandContext{Context: ctx}
						if cfg.PrepareContext != nil {
							var err error
							prepared, err = cfg.PrepareContext(ctx, key)
							if err != nil {
								return result{}, err
							}
							if prepared.Context == nil {
								return result{}, errors.New("nil prepared context")
							}
						}
						op := persistence.Operation{Command: uint32(1), ReadOnly: true, MaxResponseBytes: int(cfg.MaxFrameBytes) - 64, ConfigVersion: prepared.ConfigVersion}
						completionBody, err = cfg.Store.Execute(prepared.Context, key, op, func(working *S) ([]byte, error) {
							return cmd.verifiedComplete(prepared.Context, working)
						})
						if err != nil {
							return result{}, err
						}
					}
					// 确保慢速建档或只读补全期间取消/关闭的新连接不会换掉当前有效会话。
					if err := ctx.Err(); err != nil {
						return result{}, err
					}
					if _, closed := cmd.session.ClosedAt(); closed {
						return result{}, session.ErrClosed
					}
				}
				if cfg.Ownership != nil {
					// 归属接管属于有限资源操作，使用进程内准入预算避免大量登录同时冲击权威存储。
					release, ok := cfg.Admission.TryAcquire()
					if !ok {
						return result{}, actor.ErrBusy
					}
					defer release()
				}
				next, err := svc.nextGeneration()
				if err != nil {
					return result{}, err
				}
				if cfg.Ownership != nil {
					// 先准备工作状态，避免用户工厂失败后已夺取归属却无法绑定会话。
					nextState := newState(cfg.NewState, key)
					if svc.writeStore != nil && owner.Epoch > 0 {
						// 登录已经持有 admission 槽位，不重复申请。
						if err := svc.writeStore.Flush(ctx, key, owner); err != nil && !errors.Is(err, ownership.ErrLost) {
							return result{}, err
						}
						// Claim 会增加 epoch；即使新连接从未执行业务，也不能留下旧代缓存。
						if err := svc.writeStore.Evict(key, owner); err != nil && !errors.Is(err, ownership.ErrLost) {
							return result{}, err
						}
					}
					claimed, err := cfg.Ownership.Claim(ctx, ownership.Key{RealmID: key.RealmID, PlayerID: key.PlayerID})
					if err != nil {
						if claimed.Epoch > 0 {
							svc.rememberUncertain(rec, claimed)
						}
						return result{}, err
					}
					owner = claimed
					p = nextState
				}
				if cmd.verified {
					attempt := cmd.verifiedAttempt
					if attempt == nil {
						return result{}, errors.New("verified login attempt state is missing")
					}
					if svc.verifiedBeforePublish != nil {
						svc.verifiedBeforePublish()
					}
					attempt.mu.Lock()
					if attempt.canceled {
						attempt.mu.Unlock()
						if err := ctx.Err(); err != nil {
							return result{}, err
						}
						return result{}, context.Canceled
					}
					if err := ctx.Err(); err != nil {
						attempt.canceled = true
						attempt.mu.Unlock()
						return result{}, err
					}
					identity := session.Identity{RealmID: key.RealmID, PlayerID: key.PlayerID, Generation: next}
					if err := cmd.session.TryBind(identity); err != nil {
						attempt.mu.Unlock()
						return result{}, err
					}
					generation = next
					sessionID = cmd.sessionID
					svc.lifecycleMu.Lock()
					rec.session = cmd.session
					rec.generation = generation
					rec.pushReady = false
					rec.pushEnabled = false
					rec.poisoned = false
					rec.owner = owner
					rec.uncertain = nil
					svc.lifecycleMu.Unlock()
					attempt.body = append([]byte(nil), completionBody...)
					attempt.committed = true
					attempt.mu.Unlock()
					return result{generation: generation, body: completionBody}, nil
				}
				generation = next
				sessionID = cmd.sessionID
				svc.lifecycleMu.Lock()
				rec.session = cmd.session
				rec.generation = generation
				rec.pushReady = false
				rec.pushEnabled = false
				rec.poisoned = false
				rec.owner = owner
				rec.uncertain = nil // 成功接管使所有之前的候选 epoch 失效。
				if cfg.Ownership != nil {
					rec.retained = false
				}
				svc.lifecycleMu.Unlock()
				return result{generation: generation, body: completionBody}, nil
			}
			// generation 和 sessionID 一起构成旧连接屏障：新连接替换旧连接后，
			// 已经排队但尚未执行的旧命令只能返回 SESSION_REPLACED，不能触碰玩家状态。
			if cmd.generation != generation || cmd.sessionID != sessionID {
				return result{code: uint32(frameworkv1.Code_CODE_SESSION_REPLACED)}, nil
			}
			ctx = notification.WithPlayer(ctx, key)
			identity := RequestIdentity{Key: key, Owner: owner, SessionID: cmd.sessionID, Generation: generation}
			ctx = withRequestIdentity(ctx, identity)
			commandCtx := CommandContext{Context: ctx}
			if cfg.PrepareContext != nil {
				preparedContext, prepareErr := cfg.PrepareContext(ctx, key)
				if prepareErr != nil {
					return result{}, prepareErr
				}
				if preparedContext.Context == nil {
					return result{}, errors.New("nil prepared context")
				}
				commandCtx = preparedContext
			}
			// 重申经会话校验的身份快照，并把 PrepareContext 派生上下文的取消链保留给后续 handler。
			ctx = withRequestIdentity(commandCtx.Context, identity)
			// 来源身份仅由已认证会话注入；它本身不授予提交能力。
			ctx = playercmd.WithSource(ctx, ownership.Key{RealmID: key.RealmID, PlayerID: key.PlayerID})
			prepared, err := routes.Prepare(uint32(cmd.kind), cmd.body)
			if err != nil {
				return result{}, err
			}
			if cfg.Ownership != nil || (prepared.Mode != dispatch.Transient && cfg.Store != nil) {
				// 归属操作和持久化命令共享同一个进程内预算；Transient 且无归属时不额外占用数据库槽位。
				release, ok := cfg.Admission.TryAcquire()
				if !ok {
					return result{}, actor.ErrBusy
				}
				defer release()
			}
			if cfg.Ownership != nil {
				// Touch 必须发生在执行前，确保租约覆盖整个后续业务操作；失败时不运行 handler。
				if err := cfg.Ownership.Touch(ctx, ownership.Key{RealmID: key.RealmID, PlayerID: key.PlayerID}, owner); err != nil {
					return result{}, err
				}
			}
			if prepared.RetainsState {
				svc.lifecycleMu.Lock()
				rec.retained = true
				svc.lifecycleMu.Unlock()
			}

			logger.Info("玩家命令已准备", "realm_id", key.RealmID, "player_id", key.PlayerID, "command", cmd.kind, "mode", prepared.Mode, "operation_id", prepared.OperationID)
			var registry *notification.Registry
			maxMessages, maxBytes := 0, 0
			if cfg.Notifications != nil {
				registry = cfg.Notifications.Registry
				maxMessages = cfg.Notifications.MaxMessages
				maxBytes = cfg.Notifications.MaxBytes
			}
			ctx, scope := notification.NewScope(ctx, registry, maxMessages, maxBytes)
			defer scope.Seal(false)
			var submissionScope *playercmd.Scope
			if cfg.Submissions != nil && prepared.Mode == dispatch.Transient && !prepared.RetainsState {
				ctx, submissionScope = playercmd.NewScope(ctx, ownership.Key{RealmID: key.RealmID, PlayerID: key.PlayerID}, cfg.Submissions.MaxBodyBytes)
			}
			defer submissionScope.Seal(false)
			var body []byte
			if prepared.Mode == dispatch.Transient {
				// Transient 命令直接作用于 actor 状态；有归属时由 Guard 再次约束执行期间的所有权。
				if cfg.Ownership != nil {
					body, err = cfg.Ownership.Guard(ctx, ownership.Key{RealmID: key.RealmID, PlayerID: key.PlayerID}, owner, func() ([]byte, error) { return prepared.Run(ctx, p) })
				} else {
					body, err = prepared.Run(ctx, p)
				}
			} else {
				// Read/Write 命令交给 Store 管理快照、幂等和提交边界，handler 只操作 Store 提供的工作状态。
				if cfg.Store == nil {
					return result{}, persistence.ErrUnavailable
				}
				op := persistence.Operation{Command: uint32(cmd.kind), ID: prepared.OperationID, Digest: prepared.Digest, ReadOnly: prepared.Mode == dispatch.Read, MaxResponseBytes: int(cfg.MaxFrameBytes) - 64, ConfigVersion: commandCtx.ConfigVersion}
				op.Owner = owner
				logger.Info("进入持久化执行", "realm_id", key.RealmID, "player_id", key.PlayerID, "command", cmd.kind, "operation_id", prepared.OperationID, "read_only", op.ReadOnly)
				policy := persistence.Durable
				if !op.ReadOnly && cfg.WritePolicy != nil {
					policy = cfg.WritePolicy(op.Command)
				}
				run := func(working *S) ([]byte, error) { return prepared.Run(ctx, working) }
				if policy != persistence.Durable && policy != persistence.Deferred {
					err = errors.New("invalid persistence policy")
				} else if managed, ok := cfg.Store.(persistence.WritebackStore[S]); ok {
					body, err = managed.ExecuteWithPolicy(ctx, key, op, policy, run)
				} else if policy == persistence.Deferred {
					err = persistence.ErrWritebackUnsupported
				} else {
					body, err = cfg.Store.Execute(ctx, key, op, run)
				}
			}
			if err != nil {
				logger.Error("玩家命令执行失败", "realm_id", key.RealmID, "player_id", key.PlayerID, "command", cmd.kind, "operation_id", prepared.OperationID, "error", err)
			} else {
				logger.Info("玩家命令执行成功", "realm_id", key.RealmID, "player_id", key.PlayerID, "command", cmd.kind, "operation_id", prepared.OperationID)
			}
			return result{body: body, effects: scope.Seal(err == nil), submissions: submissionScope.Seal(err == nil)}, err
		}
	})
	if err != nil {
		return nil, err
	}
	svc.runtime = r
	return svc, nil
}

// invalidateOldSession 在 owner 已切代后立即关闭旧客户端屏障，即使同一内部命令稍后失败也不能复用旧会话。
func (s *Service[S]) invalidateOldSession(commandErr error) (uint64, uint64, error) {
	generation, err := s.nextGeneration()
	if err != nil {
		// generation=0 必然与已认证的旧会话代次不同；同时清空 sessionID 作为第二道屏障。
		generation = 0
		if commandErr == nil {
			commandErr = err
		} else {
			commandErr = errors.Join(commandErr, err)
		}
	}
	return generation, 0, commandErr
}

func (s *Service[S]) Handle(ctx context.Context, sess *session.Session, req *frameworkv1.Envelope) *frameworkv1.Envelope {
	if req == nil || sess == nil || req.ProtocolVersion != 1 || req.Kind != frameworkv1.Kind_KIND_REQUEST || req.RequestId == 0 {
		return reply(req, uint32(frameworkv1.Code_CODE_BAD_REQUEST), nil)
	}
	if _, closed := sess.ClosedAt(); closed {
		return reply(req, uint32(frameworkv1.Code_CODE_SESSION_REPLACED), nil)
	}
	if req.Command == uint32(1) {
		return s.login(ctx, sess, req)
	}
	identity, ok := sess.Identity()
	if !ok {
		return reply(req, uint32(frameworkv1.Code_CODE_UNAUTHENTICATED), nil)
	}
	// 拷贝载荷所有权：Call 取消返回后 actor 可能仍在执行。
	cmd := command{kind: req.Command, sessionID: sess.ID(), generation: identity.Generation, body: append([]byte(nil), req.Body...)}
	res, err := s.runtime.CallExisting(ctx, Key{RealmID: identity.RealmID, PlayerID: identity.PlayerID}, cmd, len(req.Body)+32)
	if err != nil {
		return reply(req, s.errorCode(err), nil)
	}
	if res.code != uint32(frameworkv1.Code_CODE_OK) {
		return reply(req, res.code, nil)
	}
	// 通知仍沿用原来的 actor 返回后尽力发送流程；真实入队也只能在 actor 已释放后进行。
	s.sendEffects(res.effects)
	for _, message := range res.submissions {
		if err := s.submit(message); err != nil {
			return reply(req, s.submissionErrorCode(err), nil)
		}
	}
	response := reply(req, uint32(frameworkv1.Code_CODE_OK), nil)
	response.Body = res.body
	return response
}

// BindVerified 将服务端已验证的玩家身份绑定到会话；所有创建、读取和换代步骤在玩家 actor 内串行完成。
// 此入口只支持单实例配置；带 Ownership 或 IdleOwnership 的服务必须继续使用票据登录流程。
func (s *Service[S]) BindVerified(ctx context.Context, sess *session.Session, key Key, complete func(context.Context, *S) ([]byte, error)) ([]byte, error) {
	if key.RealmID == 0 || key.PlayerID == 0 {
		return nil, ErrInvalidVerifiedKey
	}
	if s.owners != nil || s.idleOwnership != nil {
		return nil, ErrVerifiedLoginUnsupported
	}
	if sess == nil {
		return nil, session.ErrClosed
	}
	if _, bound := sess.Identity(); bound {
		return nil, session.ErrAlreadyBound
	}
	attempt := new(verifiedAttempt)
	cmd := command{kind: 1, verified: true, sessionID: sess.ID(), session: sess, verifiedAttempt: attempt}
	if complete != nil {
		cmd.verifiedComplete = func(ctx context.Context, state any) ([]byte, error) {
			working, ok := state.(*S)
			if !ok {
				return nil, errors.New("verified completion received invalid state")
			}
			return complete(ctx, working)
		}
	}
	res, callErr := s.runtime.Call(ctx, key, cmd, 32)
	if callErr != nil {
		if body, committed := attempt.abort(); committed {
			return body, nil
		}
		return nil, callErr
	}
	if res.generation == 0 {
		attempt.abort()
		return nil, errors.New("verified login did not produce a generation")
	}
	// actor 提交之后即使连接随即关闭，绑定也已成功；关闭只表示正常断开。
	return append([]byte(nil), res.body...), nil
}

func (s *Service[S]) login(ctx context.Context, sess *session.Session, req *frameworkv1.Envelope) *frameworkv1.Envelope {
	if _, bound := sess.Identity(); bound {
		return reply(req, uint32(frameworkv1.Code_CODE_BAD_REQUEST), nil)
	}
	body := new(frameworkv1.LoginRequest)
	if err := decode(req.Body, body); err != nil {
		return reply(req, uint32(frameworkv1.Code_CODE_BAD_REQUEST), nil)
	}
	claims, err := s.signer.Authenticate(ctx, body.Ticket)
	if err != nil || claims.RealmID == 0 || claims.PlayerID == 0 {
		return reply(req, uint32(frameworkv1.Code_CODE_UNAUTHENTICATED), nil)
	}
	var id session.Identity
	err = sess.Authenticate(func() (session.Identity, error) {
		res, callErr := s.runtime.Call(ctx, Key{RealmID: claims.RealmID, PlayerID: claims.PlayerID}, command{kind: uint32(1), sessionID: sess.ID(), session: sess}, len(req.Body)+32)
		if callErr != nil {
			sess.Close() // 已受理登录可能继续完成；关闭事实让它最终可回收。
			return session.Identity{}, callErr
		}
		if res.code != uint32(frameworkv1.Code_CODE_OK) {
			return session.Identity{}, errors.New("session generation exhausted")
		}
		id = session.Identity{RealmID: claims.RealmID, PlayerID: claims.PlayerID, Generation: res.generation}
		return id, nil
	})
	if errors.Is(err, session.ErrAlreadyBound) {
		return reply(req, uint32(frameworkv1.Code_CODE_BAD_REQUEST), nil)
	}
	if err != nil {
		return reply(req, s.errorCode(err), nil)
	}
	sess.SetPushEnabled(body.AcceptPush && s.push != nil)
	return reply(req, uint32(frameworkv1.Code_CODE_OK), &frameworkv1.LoginResponse{PushEnabled: sess.PushEnabled(), RealmId: id.RealmID, PlayerId: id.PlayerID, SessionGeneration: id.Generation})
}

func (s *Service[S]) errorCode(err error) uint32 {
	var business *dispatch.ClientError
	if errors.As(err, &business) && business != nil {
		_, reserved := frameworkv1.Code_name[int32(business.Code)]
		if business.Code > 0 && !reserved && s.allowClientCode != nil && s.allowClientCode(business.Code) {
			return business.Code
		}
	}
	switch {
	case errors.Is(err, ownership.ErrLost), errors.Is(err, session.ErrClosed), errors.Is(err, actor.ErrNotFound):
		return uint32(frameworkv1.Code_CODE_SESSION_REPLACED)
	case errors.Is(err, session.ErrAuthenticationInProgress):
		return uint32(frameworkv1.Code_CODE_OPERATION_CONFLICT)
	case errors.Is(err, persistence.ErrUnavailable):
		return uint32(frameworkv1.Code_CODE_STORAGE_UNAVAILABLE)
	case errors.Is(err, persistence.ErrConflict):
		return uint32(frameworkv1.Code_CODE_OPERATION_CONFLICT)
	case errors.Is(err, persistence.ErrResultUnknown):
		return uint32(frameworkv1.Code_CODE_RESULT_UNKNOWN)
	case errors.Is(err, dispatch.ErrBadRequest):
		return uint32(frameworkv1.Code_CODE_BAD_REQUEST)
	case errors.Is(err, dispatch.ErrUnknownCommand):
		return uint32(frameworkv1.Code_CODE_UNKNOWN_COMMAND)
	case errors.Is(err, actor.ErrResultUnknown):
		return uint32(frameworkv1.Code_CODE_RESULT_UNKNOWN)
	case errors.Is(err, playercmd.ErrResultUnknown):
		return uint32(frameworkv1.Code_CODE_RESULT_UNKNOWN)
	case errors.Is(err, actor.ErrDraining):
		return uint32(frameworkv1.Code_CODE_SHUTTING_DOWN)
	case errors.Is(err, persistence.ErrCapacity), errors.Is(err, actor.ErrBusy), errors.Is(err, actor.ErrCapacity), errors.Is(err, actor.ErrRetiring):
		return uint32(frameworkv1.Code_CODE_BUSY)
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return uint32(frameworkv1.Code_CODE_BUSY)
	default:
		var p *actor.PanicError
		if errors.As(err, &p) {
			s.log.Error("玩家运行时 panic，实体已隔离", "stack", string(p.Stack))
		} else {
			s.log.Error("玩家命令失败", "error", err)
		}
		return uint32(frameworkv1.Code_CODE_INTERNAL)
	}
}

func (s *Service[S]) submissionErrorCode(err error) uint32 {
	switch {
	case errors.Is(err, playercmd.ErrBusy), errors.Is(err, actor.ErrBusy), errors.Is(err, actor.ErrCapacity):
		return uint32(frameworkv1.Code_CODE_BUSY)
	case errors.Is(err, playercmd.ErrDraining):
		return uint32(frameworkv1.Code_CODE_SHUTTING_DOWN)
	case errors.Is(err, playercmd.ErrInvalid):
		return uint32(frameworkv1.Code_CODE_BAD_REQUEST)
	case errors.Is(err, playercmd.ErrConflict), errors.Is(err, persistence.ErrConflict):
		return uint32(frameworkv1.Code_CODE_OPERATION_CONFLICT)
	case errors.Is(err, playercmd.ErrUnavailable), errors.Is(err, persistence.ErrUnavailable):
		return uint32(frameworkv1.Code_CODE_RESULT_UNKNOWN)
	case errors.Is(err, playercmd.ErrDisabled):
		return uint32(frameworkv1.Code_CODE_SHUTTING_DOWN)
	case errors.Is(err, playercmd.ErrNotFound):
		return uint32(frameworkv1.Code_CODE_UNKNOWN_COMMAND)
	case errors.Is(err, playercmd.ErrBusinessRejected):
		return uint32(frameworkv1.Code_CODE_BAD_REQUEST)
	case errors.Is(err, playercmd.ErrResultUnknown), errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return uint32(frameworkv1.Code_CODE_RESULT_UNKNOWN)
	default:
		return uint32(frameworkv1.Code_CODE_RESULT_UNKNOWN)
	}
}

func decode(data []byte, msg proto.Message) error {
	return (proto.UnmarshalOptions{RecursionLimit: 32}).Unmarshal(data, msg)
}
func reply(req *frameworkv1.Envelope, code uint32, body proto.Message) *frameworkv1.Envelope {
	res := &frameworkv1.Envelope{ProtocolVersion: 1, Kind: frameworkv1.Kind_KIND_RESPONSE, Code: code}
	if req != nil {
		res.Command = req.Command
		res.RequestId = req.RequestId
	}
	if body != nil {
		data, err := proto.Marshal(body)
		if err != nil {
			res.Code = uint32(frameworkv1.Code_CODE_INTERNAL)
		} else {
			res.Body = data
		}
	}
	return res
}

// Drain 停止接受玩家任务并等待已受理命令完成。
func (s *Service[S]) Drain(ctx context.Context) error { return s.runtime.Drain(ctx) }

// Stats 返回玩家运行时当前的实体和队列统计。
func (s *Service[S]) Stats() actor.Stats { return s.runtime.Stats() }
