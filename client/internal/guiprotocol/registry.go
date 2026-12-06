// Package guiprotocol 提供 GUI 客户端使用的协议元数据和动态请求构造能力。
package guiprotocol

import (
	"encoding/base64"
	gamev1 "example.local/demo/gen/client/v1"
	"fmt"
	"math"
	"strconv"
	"strings"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
)

// Definition 描述一个可从 GUI 发起的业务协议。
// 构造器必须返回全新的消息，避免协议切换或并发请求复用消息状态。
type Definition struct {
	Command     uint32
	Name        string
	NewRequest  func() proto.Message
	NewResponse func() proto.Message
}

// Definitions 返回当前 demo 支持的业务协议，顺序也是下拉框展示顺序。
func Definitions() []Definition {
	return []Definition{
		{uint32(gamev1.CommandCounterAdd), "1001001 增加内存计数", func() proto.Message { return new(gamev1.CounterAddRequest) }, func() proto.Message { return new(gamev1.CounterAddResponse) }},
		{uint32(gamev1.CommandCounterGet), "1001002 查询内存计数", func() proto.Message { return new(gamev1.CounterGetRequest) }, func() proto.Message { return new(gamev1.CounterGetResponse) }},
		{uint32(gamev1.CommandCounterReset), "1001003 重置内存计数", func() proto.Message { return new(gamev1.CounterResetRequest) }, func() proto.Message { return new(gamev1.CounterResetResponse) }},
		{uint32(gamev1.CommandShopGet), "1002001 查询商品配置", func() proto.Message { return new(gamev1.ShopGetRequest) }, func() proto.Message { return new(gamev1.ShopGetResponse) }},
		{uint32(gamev1.CommandShopBuy), "1002002 购买商品", func() proto.Message { return new(gamev1.ShopBuyRequest) }, func() proto.Message { return new(gamev1.ShopBuyResponse) }},
		{uint32(gamev1.CommandAssetsGet), "1003001 查询持久化资产", func() proto.Message { return new(gamev1.AssetsGetRequest) }, func() proto.Message { return new(gamev1.AssetsGetResponse) }},
		{uint32(gamev1.CommandProfileGet), "1004001 查询玩家资料", func() proto.Message { return new(gamev1.ProfileGetRequest) }, func() proto.Message { return new(gamev1.ProfileGetResponse) }},
		{uint32(gamev1.CommandProfileRename), "1004002 修改玩家昵称", func() proto.Message { return new(gamev1.ProfileRenameRequest) }, func() proto.Message { return new(gamev1.ProfileRenameResponse) }},
		{uint32(gamev1.CommandNotifySend), "1005001 发送在线通知", func() proto.Message { return new(gamev1.NotifySendRequest) }, func() proto.Message { return new(gamev1.NotifySendResponse) }},
		{uint32(gamev1.CommandPing), "1006001 心跳", func() proto.Message { return new(gamev1.PingRequest) }, func() proto.Message { return new(gamev1.PingResponse) }},
		{uint32(gamev1.CommandTest), "1006002 test", func() proto.Message { return new(gamev1.TestRequest) }, func() proto.Message { return new(gamev1.TestResponse) }},
		{uint32(gamev1.CommandGMExecute), "1007001 GM执行调试命令", func() proto.Message { return new(gamev1.GMExecuteRequest) }, func() proto.Message { return new(gamev1.GMExecuteResponse) }},
	}
}

// BuildRequest 将表单文本按 protobuf 字段描述写入请求消息。
// 字段号不在请求描述中时返回错误；空文本写入 protobuf 默认值，便于清空可选标量。
func BuildRequest(message proto.Message, values map[protoreflect.FieldNumber]string) error {
	if message == nil {
		return fmt.Errorf("请求消息不能为空")
	}
	reflectMessage := message.ProtoReflect()
	fields := reflectMessage.Descriptor().Fields()
	for number, raw := range values {
		field := fields.ByNumber(number)
		if field == nil {
			return fmt.Errorf("未知字段号 %d", number)
		}
		if field.IsMap() || field.Cardinality() == protoreflect.Repeated {
			return fmt.Errorf("字段 %s 是 repeated，当前界面暂不支持", field.Name())
		}
		value, err := parseValue(field, raw)
		if err != nil {
			return fmt.Errorf("字段 %s: %w", field.Name(), err)
		}
		reflectMessage.Set(field, value)
	}
	return nil
}

func parseValue(field protoreflect.FieldDescriptor, raw string) (protoreflect.Value, error) {
	kind := field.Kind()
	switch kind {
	case protoreflect.BoolKind:
		value, err := strconv.ParseBool(strings.TrimSpace(raw))
		return protoreflect.ValueOfBool(value), err
	case protoreflect.StringKind:
		return protoreflect.ValueOfString(raw), nil
	case protoreflect.BytesKind:
		value, err := base64.StdEncoding.DecodeString(strings.TrimSpace(raw))
		return protoreflect.ValueOfBytes(value), err
	case protoreflect.Int32Kind, protoreflect.Sint32Kind, protoreflect.Sfixed32Kind,
		protoreflect.Int64Kind, protoreflect.Sint64Kind, protoreflect.Sfixed64Kind:
		width := 32
		value, err := strconv.ParseInt(strings.TrimSpace(raw), 10, width)
		if err != nil {
			return protoreflect.Value{}, err
		}
		if kind == protoreflect.Int64Kind || kind == protoreflect.Sint64Kind || kind == protoreflect.Sfixed64Kind {
			value, err = strconv.ParseInt(strings.TrimSpace(raw), 10, 64)
			return protoreflect.ValueOfInt64(value), err
		}
		return protoreflect.ValueOfInt32(int32(value)), nil
	case protoreflect.Uint32Kind, protoreflect.Fixed32Kind, protoreflect.Uint64Kind, protoreflect.Fixed64Kind:
		width := 32
		value, err := strconv.ParseUint(strings.TrimSpace(raw), 10, width)
		if err != nil {
			return protoreflect.Value{}, err
		}
		if kind == protoreflect.Uint64Kind || kind == protoreflect.Fixed64Kind {
			value, err = strconv.ParseUint(strings.TrimSpace(raw), 10, 64)
			return protoreflect.ValueOfUint64(value), err
		}
		return protoreflect.ValueOfUint32(uint32(value)), nil
	case protoreflect.FloatKind, protoreflect.DoubleKind:
		width := 32
		if kind == protoreflect.DoubleKind {
			width = 64
		}
		value, err := strconv.ParseFloat(strings.TrimSpace(raw), width)
		if err == nil && (math.IsNaN(value) || math.IsInf(value, 0)) {
			return protoreflect.Value{}, fmt.Errorf("不允许 NaN 或无穷大")
		}
		if kind == protoreflect.FloatKind {
			return protoreflect.ValueOfFloat32(float32(value)), err
		}
		return protoreflect.ValueOfFloat64(value), err
	case protoreflect.EnumKind, protoreflect.MessageKind, protoreflect.GroupKind:
		return protoreflect.Value{}, fmt.Errorf("字段类型 %s 当前界面暂不支持", kind)
	default:
		return protoreflect.Value{}, fmt.Errorf("字段类型 %s 当前界面暂不支持", kind)
	}
}

// FormatMessage 将 protobuf 消息格式化成适合记录区阅读的 JSON。
func FormatMessage(message proto.Message) (string, error) {
	if message == nil {
		return "", fmt.Errorf("消息不能为空")
	}
	data, err := (protojson.MarshalOptions{Multiline: true, Indent: " "}).Marshal(message)
	if err != nil {
		return "", err
	}
	// protojson 在 Multiline 模式下会为字段值对齐插入额外空格；记录区契约使用普通 JSON 的单空格形式。
	return strings.ReplaceAll(string(data), ":  ", ": "), nil
}
