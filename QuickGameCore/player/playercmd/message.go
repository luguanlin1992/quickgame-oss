package playercmd

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"time"

	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/player/ownership"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/storage/persistence"
)

const (
	// Version 是当前内部命令信封协议版本。
	Version uint32 = 1
	// InternalCommandMin 是持久化命令编号保留区间的起点。
	InternalCommandMin uint32 = 0x70000000
	// InternalCommandMax 是持久化命令编号保留区间的终点。
	InternalCommandMax uint32 = 0x7fffffff
)

// Message 描述一条从可信来源发往目标玩家的内部业务命令。
// Body 应由确定性 protobuf 编码生成；传递后调用方不得修改其内容。
type Message struct {
	Version     uint32
	Source      ownership.Key
	Target      ownership.Key
	Command     uint32
	OperationID string
	CreatedAt   time.Time
	Body        []byte
}

// Delivery 将命令与投递时观察到的目标归属绑定；接收方必须再次校验 Owner。
type Delivery struct {
	Message Message
	Owner   ownership.Token
}

// Receipt 表示队列接纳命令后的传输票据，不代表业务命令已 Applied。
type Receipt struct{ EntryID string }

// Sender 是接纳内部命令的边界；模糊写入错误不能自动换用新的操作 ID。
type Sender interface {
	Submit(context.Context, Message) (Receipt, error)
}

// Receiver 在目标玩家的串行运行时中执行已通过归属校验的命令。
type Receiver interface {
	ExecuteInternal(context.Context, Delivery) error
}

// Operation 从原始操作 ID 派生存储键，并计算覆盖稳定身份和载荷的请求摘要。
// 调用前必须确保 Body 已按其 protobuf 类型规范化；Registry.Prepare 会完成此步骤。
// CreatedAt 被排除，因此同一请求重试时可使用新的服务端接收时间。
func Operation(m Message) (id string, digest [32]byte, err error) {
	if err = validateIdentity(m); err != nil {
		return "", digest, err
	}
	keyHash := sha256.New()
	writeKey(keyHash, m.Source)
	writeKey(keyHash, m.Target)
	writeUint32(keyHash, m.Command)
	writeString(keyHash, m.OperationID)
	id = hex.EncodeToString(keyHash.Sum(nil))

	requestHash := sha256.New()
	writeUint32(requestHash, m.Version)
	writeKey(requestHash, m.Source)
	writeKey(requestHash, m.Target)
	writeUint32(requestHash, m.Command)
	writeString(requestHash, id)
	writeBytes(requestHash, m.Body)
	copy(digest[:], requestHash.Sum(nil))
	return id, digest, nil
}

func validateIdentity(m Message) error {
	if m.Version != Version || !validKey(m.Source) || !validKey(m.Target) || m.Command < InternalCommandMin || m.Command > InternalCommandMax || !persistence.ValidOperationID(m.OperationID) || m.CreatedAt.IsZero() {
		return ErrInvalid
	}
	return nil
}

// ValidateMessage 检查队列信封及正文大小，不解码业务正文；protobuf 类型和业务语义由 Registry 负责。
func ValidateMessage(message Message, maxBodyBytes int) error {
	if maxBodyBytes <= 0 || len(message.Body) > maxBodyBytes {
		return ErrInvalid
	}
	return validateIdentity(message)
}

func validKey(key ownership.Key) bool { return key.RealmID != 0 && key.PlayerID != 0 }

type byteWriter interface{ Write([]byte) (int, error) }

func writeUint32(w byteWriter, value uint32) {
	var b [4]byte
	binary.BigEndian.PutUint32(b[:], value)
	_, _ = w.Write(b[:])
}

func writeUint64(w byteWriter, value uint64) {
	var b [8]byte
	binary.BigEndian.PutUint64(b[:], value)
	_, _ = w.Write(b[:])
}

func writeBytes(w byteWriter, value []byte) {
	writeUint64(w, uint64(len(value)))
	_, _ = w.Write(value)
}

func writeString(w byteWriter, value string) { writeBytes(w, []byte(value)) }

func writeKey(w byteWriter, key ownership.Key) {
	writeUint32(w, key.RealmID)
	writeUint64(w, uint64(key.PlayerID))
}
