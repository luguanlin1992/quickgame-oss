package guiprotocol

import (
	gamev1 "example.local/demo/gen/client/v1"
	"strings"
	"testing"

	"google.golang.org/protobuf/reflect/protoreflect"
)

func TestDefinitionsHaveUniqueCommandsAndConstructMessages(t *testing.T) {
	defs := Definitions()
	if len(defs) < 8 {
		t.Fatalf("协议数量 = %d，至少应包含当前 demo 的业务协议", len(defs))
	}
	seen := make(map[uint32]bool)
	for _, def := range defs {
		if seen[def.Command] {
			t.Fatalf("命令号重复：%d", def.Command)
		}
		seen[def.Command] = true
		if def.NewRequest() == nil || def.NewResponse() == nil {
			t.Fatalf("协议 %d 未提供请求或响应构造器", def.Command)
		}
	}
}

func TestBuildRequestConvertsScalarFields(t *testing.T) {
	request := new(gamev1.ShopBuyRequest)
	fields := request.ProtoReflect().Descriptor().Fields()
	values := map[protoreflect.FieldNumber]string{
		fields.ByName("operation_id").Number(): "buy-001",
		fields.ByName("offer_id").Number():     "1001",
		fields.ByName("quantity").Number():     "2",
	}
	if err := BuildRequest(request, values); err != nil {
		t.Fatalf("BuildRequest() error = %v", err)
	}
	if request.GetOperationId() != "buy-001" || request.GetOfferId() != 1001 || request.GetQuantity() != 2 {
		t.Fatalf("请求值未正确转换：%s", request)
	}
}

func TestBuildRequestRejectsInvalidValue(t *testing.T) {
	request := new(gamev1.ShopGetRequest)
	field := request.ProtoReflect().Descriptor().Fields().ByName("offer_id")
	if err := BuildRequest(request, map[protoreflect.FieldNumber]string{field.Number(): "not-a-number"}); err == nil {
		t.Fatal("非法数值未返回错误")
	}
}

func TestBuildRequestRejectsUnsupportedRepeatedField(t *testing.T) {
	response := new(gamev1.AssetsGetResponse)
	field := response.ProtoReflect().Descriptor().Fields().ByName("items")
	if err := BuildRequest(response, map[protoreflect.FieldNumber]string{field.Number(): "[]"}); err == nil || !strings.Contains(err.Error(), "repeated") {
		t.Fatalf("repeated 字段错误 = %v", err)
	}
}

func TestFormatMessageUsesProtoJSON(t *testing.T) {
	text, err := FormatMessage(&gamev1.ShopGetResponse{OfferId: 1001, ItemName: "药水"})
	if err != nil {
		t.Fatalf("FormatMessage() error = %v", err)
	}
	if !strings.Contains(text, `"offerId": "1001"`) || !strings.Contains(text, `"itemName": "药水"`) {
		t.Fatalf("JSON 输出不符合预期：%s", text)
	}
}
