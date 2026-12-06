package dispatch

import (
	"context"
	"errors"
	"testing"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/emptypb"
	"google.golang.org/protobuf/types/known/wrapperspb"
)

type state struct{ value int64 }

func add(_ context.Context, s *state, req *wrapperspb.Int64Value) (*wrapperspb.Int64Value, error) {
	s.value += req.Value
	return &wrapperspb.Int64Value{Value: s.value}, nil
}

func TestTypedDispatchAndRequestIsolation(t *testing.T) {
	r := new(Router[state])
	var previous *wrapperspb.Int64Value
	if err := Register(r, 1001, func(ctx context.Context, s *state, req *wrapperspb.Int64Value) (*wrapperspb.Int64Value, error) {
		if previous == req {
			t.Error("request object reused across calls")
		}
		previous = req
		return add(ctx, s, req)
	}); err != nil {
		t.Fatal(err)
	}
	r.Freeze()
	s := new(state)
	for _, payload := range [][]byte{{8, 7}, {}} {
		body, err := r.Execute(context.Background(), s, 1001, payload)
		var result wrapperspb.Int64Value
		if err != nil || proto.Unmarshal(body, &result) != nil || result.Value != 7 {
			t.Fatalf("result=%v err=%v", &result, err)
		}
	}
	if _, err := r.Execute(context.Background(), s, 1001, []byte{255}); !errors.Is(err, ErrBadRequest) {
		t.Fatal(err)
	}
	if s.value != 7 {
		t.Fatal("invalid input mutated state")
	}
	if _, err := r.Execute(context.Background(), s, 999, nil); !errors.Is(err, ErrUnknownCommand) {
		t.Fatal(err)
	}
}

func TestRegistrationLifecycle(t *testing.T) {
	r := new(Router[state])
	if _, err := r.Execute(context.Background(), new(state), 1, nil); !errors.Is(err, ErrNotFrozen) {
		t.Fatal(err)
	}
	if err := Register(r, 0, add); err == nil {
		t.Fatal("zero accepted")
	}
	var missing func(context.Context, *state, *wrapperspb.Int64Value) (*wrapperspb.Int64Value, error)
	if err := Register(r, 1, missing); err == nil {
		t.Fatal("nil handler accepted")
	}
	if err := Register(r, 1001, add); err != nil {
		t.Fatal(err)
	}
	if err := Register(r, 1001, add); !errors.Is(err, ErrDuplicate) {
		t.Fatal(err)
	}
	r.Freeze()
	if err := Register(r, 1002, add); !errors.Is(err, ErrFrozen) {
		t.Fatal(err)
	}
}

func TestClientRouterRejectsInternalCommandRange(t *testing.T) {
	r := new(Router[state])
	if err := Register(r, 0x6fffffff, add); err != nil {
		t.Fatalf("last client command number should remain available: %v", err)
	}
	if err := Register(r, 0x70000000, add); err == nil {
		t.Fatal("internal command number accepted by client router")
	}
	if err := RegisterRead(r, 0xffffffff, add); err == nil {
		t.Fatal("internal command number accepted by read router")
	}
	if err := RegisterWrite(r, 0x70000000, add, func(*wrapperspb.Int64Value) string { return "write-1" }); err == nil {
		t.Fatal("internal command number accepted by write router")
	}
}

func TestHandlerErrorAndNilResponse(t *testing.T) {
	sentinel := errors.New("business failure")
	for _, tt := range []struct {
		name    string
		failure error
		want    error
	}{
		{"business", sentinel, sentinel}, {"nil", nil, ErrInvalidResponse},
	} {
		t.Run(tt.name, func(t *testing.T) {
			r := new(Router[state])
			err := Register(r, 1, func(context.Context, *state, *emptypb.Empty) (*wrapperspb.StringValue, error) {
				return nil, tt.failure
			})
			if err != nil {
				t.Fatal(err)
			}
			r.Freeze()
			body, err := r.Execute(context.Background(), new(state), 1, nil)
			if !errors.Is(err, tt.want) || body != nil {
				t.Fatalf("body=%v err=%v", body, err)
			}
		})
	}
}

func TestRejectReusedRequestOrResponse(t *testing.T) {
	r := new(Router[state])
	if err := Register(r, 1001, add); err != nil {
		t.Fatal(err)
	}
	if err := Register(r, 1002, func(context.Context, *state, *emptypb.Empty) (*wrapperspb.Int64Value, error) {
		return &wrapperspb.Int64Value{}, nil
	}); err == nil {
		t.Fatal("response type reused by two commands")
	}
	if err := Register(r, 1003, func(context.Context, *state, *wrapperspb.Int64Value) (*wrapperspb.StringValue, error) {
		return &wrapperspb.StringValue{}, nil
	}); err == nil {
		t.Fatal("request type reused by two commands")
	}
	// 失败的注册不能占用编号或请求类型。
	if err := Register(r, 1002, func(context.Context, *state, *emptypb.Empty) (*wrapperspb.StringValue, error) {
		return &wrapperspb.StringValue{}, nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestRetentionMetadata(t *testing.T) {
	for _, kind := range []string{"transient", "stateless", "read", "write"} {
		r := new(Router[state])
		var err error
		switch kind {
		case "transient":
			err = Register(r, 1, add)
		case "stateless":
			err = RegisterStateless(r, 1, add)
		case "read":
			err = RegisterRead(r, 1, add)
		case "write":
			err = RegisterWrite(r, 1, add, func(*wrapperspb.Int64Value) string { return "operation-1" })
		}
		if err != nil {
			t.Fatal(err)
		}
		r.Freeze()
		p, err := r.Prepare(1, nil)
		if err != nil {
			t.Fatal(err)
		}
		if p.RetainsState != (kind == "transient") {
			t.Fatal(kind, p.RetainsState)
		}
		if _, err = r.Prepare(1, []byte{255}); !errors.Is(err, ErrBadRequest) {
			t.Fatal(err)
		}
	}
}
