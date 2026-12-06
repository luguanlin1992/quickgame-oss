// Package framesync 管理两席房间与输入广播，不依赖游戏状态。
package framesync

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"net"
	"sort"
	"sync"
	"time"
	"unicode/utf8"
)

const (
	tickInterval   = 50 * time.Millisecond
	inputLead      = 3
	inputWindow    = 8
	maxFrames      = 12000
	maxConnections = 256
	maxPasswordLen = 24
	waitTimeout    = 2 * time.Minute
	pongTimeout    = 45 * time.Second
	writeTimeout   = 3 * time.Second
	maxRequestSize = 512
	shutdownReason = "service_shutdown"
)

var errInvalidMessage = errors.New("invalid frame sync request")

type request struct {
	Type      string  `json:"type"`
	Selection string  `json:"selection"`
	Code      string  `json:"code"`
	Password  string  `json:"password"`
	Frame     uint32  `json:"frame"`
	Input     *uint16 `json:"input"`
}

type event struct {
	Type      string        `json:"type"`
	Selection string        `json:"selection,omitempty"`
	Code      string        `json:"code,omitempty"`
	Slot      *int          `json:"slot,omitempty"`
	Lead      uint32        `json:"lead,omitempty"`
	Frame     uint32        `json:"frame,omitempty"`
	Inputs    *[2]uint16    `json:"inputs,omitempty"`
	Reason    string        `json:"reason,omitempty"`
	Rooms     *[]listedRoom `json:"rooms,omitempty"`
}

type listedRoom struct {
	Code             string `json:"code"`
	Selection        string `json:"selection"`
	RequiresPassword bool   `json:"requiresPassword"`
	expires          time.Time
}

type messageConn interface {
	read(time.Duration) ([]byte, error)
	write(event) error
	keepalive() error
	finish(<-chan struct{})
	Close() error
}

type peer struct {
	conn      messageConn
	transport string
	out       chan event
	written   chan struct{}
	room      *room
	slot      int
	// 只保存可接受窗口内每帧的第一份输入。
	inputs map[uint32]uint16
	budget int
	ready  bool
}

type room struct {
	code         string
	selection    string
	passwordHash [sha256.Size]byte
	players      [2]*peer
	started      bool
	expires      time.Time
	next         uint32
}

func (r *room) joinable(now time.Time) bool {
	return r != nil && !r.started && r.players[1] == nil && now.Before(r.expires)
}

func (r *room) requiresPassword() bool {
	return r.passwordHash != [sha256.Size]byte{}
}

type Service struct {
	mu          sync.Mutex
	peers       map[*peer]struct{}
	rooms       map[string]*room
	connections chan struct{}
	stop        chan struct{}
	done        chan struct{}
}

func New() *Service {
	s := &Service{
		peers: make(map[*peer]struct{}), rooms: make(map[string]*room),
		connections: make(chan struct{}, maxConnections), stop: make(chan struct{}), done: make(chan struct{}),
	}
	go s.run()
	return s
}

func (s *Service) run() {
	defer close(s.done)
	ticker := time.NewTicker(tickInterval)
	defer ticker.Stop()
	for {
		select {
		case <-s.stop:
			return
		case now := <-ticker.C:
			s.tick(now)
		}
	}
}

// Close 终止房间服务和当前的 WebSocket、KCP 会话。
func (s *Service) Close() {
	s.mu.Lock()
	select {
	case <-s.stop:
	default:
		close(s.stop)
		for _, r := range s.rooms {
			s.end(r, nil, shutdownReason)
		}
		for p := range s.peers {
			_ = p.conn.Close()
		}
	}
	s.mu.Unlock()
	<-s.done
}

func (s *Service) servePeer(conn messageConn, transport string, idleTimeout time.Duration) {
	defer conn.Close()
	p := &peer{conn: conn, transport: transport, out: make(chan event, 16), written: make(chan struct{}), inputs: make(map[uint32]uint16)}
	s.mu.Lock()
	select {
	case <-s.stop:
		s.mu.Unlock()
		return
	default:
		s.peers[p] = struct{}{}
		s.mu.Unlock()
	}
	go p.write(s.stop)
	reason := "connection_closed"
	defer func() {
		s.mu.Lock()
		if p.room != nil {
			s.end(p.room, p, reason)
		}
		s.remove(p)
		s.mu.Unlock()
		<-p.written
	}()

	first, err := p.read(5 * time.Second)
	if err != nil || !s.enter(p, first) {
		return
	}
	for {
		msg, err := p.read(idleTimeout)
		if err != nil {
			var timeout net.Error
			if errors.Is(err, errInvalidMessage) {
				reason = "invalid_request"
			} else if errors.As(err, &timeout) && timeout.Timeout() {
				reason = "idle_timeout"
			}
			return
		}
		switch msg.Type {
		case "ready":
			if s.ready(p) {
				continue
			}
		case "input":
			if msg.Frame != 0 && msg.Input != nil && s.input(p, msg.Frame, *msg.Input) {
				continue
			}
		case "ping":
			// KCP 客户端在等待期间发送心跳。
			continue
		case "leave":
			reason = "voluntary_leave"
			return
		}
		reason = "invalid_request"
		return
	}
}

func (p *peer) read(timeout time.Duration) (request, error) {
	data, err := p.conn.read(timeout)
	var msg request
	if err != nil {
		return msg, err
	}
	if json.Unmarshal(data, &msg) != nil {
		return msg, errInvalidMessage
	}
	return msg, nil
}

func (p *peer) write(stop <-chan struct{}) {
	defer close(p.written)
	defer p.conn.Close()
	keepalive := time.NewTicker(15 * time.Second)
	defer keepalive.Stop()
	for {
		select {
		case msg, ok := <-p.out:
			if !ok {
				p.conn.finish(stop)
				return
			}
			if p.conn.write(msg) != nil {
				return
			}
		case <-keepalive.C:
			if p.conn.keepalive() != nil {
				return
			}
		}
	}
}

func (s *Service) enter(p *peer, msg request) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	switch msg.Type {
	case "list":
		rooms := s.listRooms(time.Now())
		p.out <- event{Type: "rooms", Rooms: &rooms}
		return false
	case "create":
		if len(msg.Selection) == 0 {
			p.out <- event{Type: "error", Reason: "invalid_request"}
			return false
		}
		if utf8.RuneCountInString(msg.Password) > maxPasswordLen {
			p.out <- event{Type: "error", Reason: "invalid_password"}
			return false
		}
		var secret [6]byte
		_, _ = rand.Read(secret[:])
		code := hex.EncodeToString(secret[:])
		for s.rooms[code] != nil {
			_, _ = rand.Read(secret[:])
			code = hex.EncodeToString(secret[:])
		}
		r := &room{code: code, selection: msg.Selection, players: [2]*peer{p, nil}, expires: time.Now().Add(waitTimeout), next: 1}
		if msg.Password != "" {
			r.passwordHash = sha256.Sum256([]byte(msg.Password))
		}
		s.rooms[code], p.room = r, r
		slog.Info("帧同步房间创建", "event", "room_created", "room_code", code,
			"slot", p.slot, "transport", p.transport, "password_protected", r.requiresPassword())
		p.out <- event{Type: "waiting", Code: code}
	case "join":
		r := s.rooms[msg.Code]
		if !r.joinable(time.Now()) {
			p.out <- event{Type: "error", Reason: "room_unavailable"}
			return false
		}
		if r.requiresPassword() {
			hash := sha256.Sum256([]byte(msg.Password))
			if subtle.ConstantTimeCompare(hash[:], r.passwordHash[:]) != 1 {
				p.out <- event{Type: "error", Reason: "incorrect_password"}
				return false
			}
		}
		r.players[1], p.room, p.slot = p, r, 1
		r.expires = time.Now().Add(15 * time.Second)
		slog.Info("玩家加入帧同步房间", "event", "player_joined", "room_code", r.code, "slot", p.slot, "transport", p.transport)
		for _, member := range r.players {
			member.out <- event{Type: "prepare", Selection: r.selection}
		}
	default:
		p.out <- event{Type: "error", Reason: "invalid_request"}
		return false
	}
	return true
}

// listRooms 在持有 mu 时生成等待中房间的快照。
func (s *Service) listRooms(now time.Time) []listedRoom {
	rooms := make([]listedRoom, 0, len(s.rooms))
	for _, r := range s.rooms {
		if r.joinable(now) {
			rooms = append(rooms, listedRoom{
				Code: r.code, Selection: r.selection, RequiresPassword: r.requiresPassword(), expires: r.expires,
			})
		}
	}
	sort.Slice(rooms, func(i, j int) bool {
		if rooms[i].expires.Equal(rooms[j].expires) {
			return rooms[i].Code < rooms[j].Code
		}
		return rooms[i].expires.After(rooms[j].expires)
	})
	return rooms
}

func (s *Service) ready(p *peer) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	r := p.room
	if r == nil || r.players[1] == nil || r.started || p.ready {
		return false
	}
	p.ready = true
	if r.players[0].ready && r.players[1].ready {
		r.started = true
		slog.Info("帧同步房间开战", "event", "room_started", "room_code", r.code)
		for _, member := range r.players {
			member.budget = 16
			member.out <- event{Type: "start", Slot: &member.slot, Lead: inputLead, Code: r.code}
		}
	}
	return true
}

func (s *Service) input(p *peer, frame uint32, value uint16) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	r := p.room
	if r == nil || !r.started {
		return false
	}
	// 客户端可能批量消费积压的广播。忽略过期输入，保留同一连接。
	if frame < r.next || frame >= r.next+inputWindow || p.budget == 0 {
		return true
	}
	p.budget--
	if _, exists := p.inputs[frame]; !exists {
		p.inputs[frame] = value
	}
	return true
}

func (s *Service) tick(now time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, r := range s.rooms {
		if !r.started {
			if !now.Before(r.expires) {
				reason := "waiting_timeout"
				if r.players[1] != nil {
					reason = "prepare_timeout"
				}
				s.end(r, nil, reason)
			}
			continue
		}
		// 给终止事件保留一个位置。慢连接不能拖住同房间或其它房间。
		if len(r.players[0].out) >= cap(r.players[0].out)-1 || len(r.players[1].out) >= cap(r.players[1].out)-1 {
			s.end(r, nil, "slow_connection")
			continue
		}
		var inputs [2]uint16
		for slot, p := range r.players {
			inputs[slot] = p.inputs[r.next]
			delete(p.inputs, r.next)
			p.budget = 16
		}
		msg := event{Type: "frame", Frame: r.next, Inputs: &inputs}
		for _, p := range r.players {
			p.out <- msg
		}
		if r.next == maxFrames {
			s.end(r, nil, "frame_limit")
		} else {
			r.next++
		}
	}
}

// end 和 remove 只在持有 mu 时调用。对端协议事件沿用 peer_left，日志保留具体原因。
func (s *Service) end(r *room, leaving *peer, reason string) {
	delete(s.rooms, r.code)
	for _, p := range r.players {
		if p == nil {
			continue
		}
		p.room = nil
		peerReason := reason
		if leaving != nil && p != leaving {
			peerReason = "peer_left"
		}
		slog.Info("玩家退出帧同步房间", "event", "player_left", "room_code", r.code,
			"slot", p.slot, "transport", p.transport, "reason", peerReason)
		if reason == shutdownReason {
			_ = p.conn.Close()
		} else if p != leaving {
			p.out <- event{Type: "end", Reason: peerReason}
		}
		s.remove(p)
	}
	slog.Info("帧同步房间销毁", "event", "room_destroyed", "room_code", r.code, "reason", reason, "started", r.started)
}

func (s *Service) remove(p *peer) {
	if _, exists := s.peers[p]; exists {
		delete(s.peers, p)
		close(p.out)
	}
}
