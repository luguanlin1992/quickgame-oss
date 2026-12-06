package protocolgen

import (
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/descriptorpb"
	"strings"
	"testing"
)

func fixture(name, request, response string) *descriptorpb.FileDescriptorSet {
	return &descriptorpb.FileDescriptorSet{File: []*descriptorpb.FileDescriptorProto{{Name: proto.String(name), Package: proto.String("test.v1"), Syntax: proto.String("proto3"), Options: &descriptorpb.FileOptions{GoPackage: proto.String("test.local/game/gen/api;api")}, MessageType: []*descriptorpb.DescriptorProto{{Name: proto.String("TestRequest")}, {Name: proto.String("TestResponse")}}, SourceCodeInfo: &descriptorpb.SourceCodeInfo{Location: []*descriptorpb.SourceCodeInfo_Location{{Path: []int32{4, 0}, Span: []int32{3, 0, 8}, LeadingComments: proto.String(request)}, {Path: []int32{4, 1}, Span: []int32{5, 0, 8}, LeadingComments: proto.String(response)}}}}}}
}
func TestParseProtocols(t *testing.T) {
	s := fixture("foo.proto", " 1001001_N_请求_说明\n", " 1001001_N_响应\n")
	s.File[0].MessageType = append(s.File[0].MessageType, &descriptorpb.DescriptorProto{Name: proto.String("Item")})
	dep := fixture("common.proto", "", "").File[0]
	dep.Package = proto.String("common.v1")
	s.File = append([]*descriptorpb.FileDescriptorProto{dep}, s.File...)
	cfg := testConfig()
	cfg.Exclude = []string{"common.proto"}
	ms, e := Parse(s, []string{"foo.proto", "common.proto"}, cfg)
	if e != nil || len(ms) != 1 {
		t.Fatalf("%v %v", ms, e)
	}
	p := ms[0].Protocols[0]
	if p.ID != 1001001 || p.Description != "请求_说明" || p.RequestGo != "TestRequest" || ms[0].RelativeDir != "foo" {
		t.Fatalf("%+v %+v", ms[0], p)
	}
	cfg.Exclude = nil
	if _, e = Parse(s, []string{"foo.proto"}, cfg); e != nil {
		t.Fatal("import unexpectedly registered", e)
	}
}
func TestRejectInvalidProtocols(t *testing.T) {
	for _, tc := range []struct{ name, req, resp string }{
		{"zero", "0_N_x", "0_N_x"}, {"login", "1_N_x", "1_N_x"}, {"overflow", "4294967296_N_x", "4294967296_N_x"},
		{"missing", "", "1001001_N_x"}, {"duplicate", "1001001_N_x\n1001001_N_y", "1001001_N_x"}, {"mode", "1001001_R_x", "1001001_N_x"},
		{"unknown", "1001001_X_x", "1001001_X_x"}, {"empty", "1001001_N_", "1001001_N_"}, {"id", "1001001_N_x", "101_N_x"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, e := Parse(fixture("foo.proto", tc.req, tc.resp), []string{"foo.proto"}, testConfig())
			if e == nil || !strings.Contains(e.Error(), "foo.proto") {
				t.Fatalf("%v", e)
			}
		})
	}
	t.Run("unpaired", func(t *testing.T) {
		s := fixture("foo.proto", "1001001_N_x", "1001001_N_x")
		s.File[0].MessageType = s.File[0].MessageType[:1]
		if _, e := Parse(s, []string{"foo.proto"}, testConfig()); e == nil {
			t.Fatal("missing response")
		}
	})
	t.Run("nested", func(t *testing.T) {
		s := fixture("foo.proto", "1001001_N_x", "1001001_N_x")
		s.File[0].MessageType[0].NestedType = []*descriptorpb.DescriptorProto{{Name: proto.String("InnerRequest")}}
		if _, e := Parse(s, []string{"foo.proto"}, testConfig()); e == nil {
			t.Fatal("nested request")
		}
	})
	t.Run("duplicate id", func(t *testing.T) {
		s := fixture("foo.proto", "1001001_N_x", "1001001_N_x")
		f := fixture("bar.proto", "1001001_N_x", "1001001_N_x").File[0]
		f.Package = proto.String("other.v1")
		f.Options.GoPackage = proto.String("test.local/game/gen/other;other")
		s.File = append(s.File, f)
		if _, e := Parse(s, []string{"foo.proto", "bar.proto"}, testConfig()); e == nil {
			t.Fatal("duplicate id")
		}
	})
}
func operationField() *descriptorpb.FieldDescriptorProto {
	return &descriptorpb.FieldDescriptorProto{Name: proto.String("operation_id"), Number: proto.Int32(1), Label: descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(), Type: descriptorpb.FieldDescriptorProto_TYPE_STRING.Enum()}
}
func TestWriteOperationID(t *testing.T) {
	for _, tc := range []struct {
		name  string
		alter func(*descriptorpb.DescriptorProto)
		ok    bool
	}{
		{"string", func(m *descriptorpb.DescriptorProto) {}, true},
		{"missing", func(m *descriptorpb.DescriptorProto) { m.Field = nil }, false},
		{"bytes", func(m *descriptorpb.DescriptorProto) {
			m.Field[0].Type = descriptorpb.FieldDescriptorProto_TYPE_BYTES.Enum()
		}, false},
		{"repeated", func(m *descriptorpb.DescriptorProto) {
			m.Field[0].Label = descriptorpb.FieldDescriptorProto_LABEL_REPEATED.Enum()
		}, false},
		{"oneof", func(m *descriptorpb.DescriptorProto) {
			m.OneofDecl = []*descriptorpb.OneofDescriptorProto{{Name: proto.String("op")}}
			m.Field[0].OneofIndex = proto.Int32(0)
		}, false},
		{"optional", func(m *descriptorpb.DescriptorProto) {
			m.OneofDecl = []*descriptorpb.OneofDescriptorProto{{Name: proto.String("_operation_id")}}
			m.Field[0].OneofIndex = proto.Int32(0)
			m.Field[0].Proto3Optional = proto.Bool(true)
		}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := fixture("foo.proto", "1001001_W_x", "1001001_W_x")
			m := s.File[0].MessageType[0]
			m.Field = []*descriptorpb.FieldDescriptorProto{operationField()}
			tc.alter(m)
			_, e := Parse(s, []string{"foo.proto"}, testConfig())
			if (e == nil) != tc.ok {
				t.Fatalf("%v", e)
			}
		})
	}
}
func TestStatelessAnnotation(t *testing.T) {
	for _, tc := range []struct {
		req, resp string
		ok        bool
	}{
		{"1001001_N_x\n@stateless", "1001001_N_x", true}, {"1001001_R_x\n@stateless", "1001001_R_x", false},
		{"1001001_N_x", "1001001_N_x\n@stateless", false}, {"1001001_N_x\n@stateles", "1001001_N_x", false},
		{"1001001_N_x\n@stateless\n@stateless", "1001001_N_x", false},
	} {
		s := fixture("foo.proto", tc.req, tc.resp)
		m, e := Parse(s, []string{"foo.proto"}, testConfig())
		if (e == nil) != tc.ok {
			t.Fatalf("%q: %v", tc.req, e)
		}
		if tc.ok && !m[0].Protocols[0].Stateless {
			t.Fatal("stateless lost")
		}
	}
}

func TestParseNameEndsWithResponse(t *testing.T) {
	s := fixture("foo.proto", "1001001_N_x", "1001001_N_x")
	s.File[0].MessageType[0].Name = proto.String("FooResponseRequest")
	s.File[0].MessageType[1].Name = proto.String("FooResponseResponse")
	m, e := Parse(s, []string{"foo.proto"}, testConfig())
	if e != nil || len(m) != 1 || m[0].Protocols[0].Name != "FooResponse" {
		t.Fatalf("合法前缀被截断: %v %v", m, e)
	}
}
