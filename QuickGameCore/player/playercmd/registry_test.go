package playercmd

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/player/dispatch"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/player/ownership"
	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/types/known/emptypb"
	"google.golang.org/protobuf/types/known/structpb"
	"google.golang.org/protobuf/types/known/wrapperspb"
)

type registryState struct{ called int }

func TestRegistryRejectsInvalid(t *testing.T) {
	handler := func(context.Context, *registryState, *wrapperspb.StringValue) error { return nil }
	for _, tc := range []struct {
		name      string
		msg       Message
		bodyLimit int
	}{
		{name: "zero source", msg: Message{Version: Version, Target: ownership.Key{RealmID: 1, PlayerID: 1}, Command: InternalCommandMin, OperationID: "op", Body: []byte{10, 1, 'x'}}},
		{name: "zero target", msg: Message{Version: Version, Source: ownership.Key{RealmID: 1, PlayerID: 1}, Command: InternalCommandMin, OperationID: "op", Body: []byte{10, 1, 'x'}}},
		{name: "client command", msg: Message{Version: Version, Source: ownership.Key{RealmID: 1, PlayerID: 1}, Target: ownership.Key{RealmID: 1, PlayerID: 2}, Command: InternalCommandMin - 1, OperationID: "op", Body: []byte{10, 1, 'x'}}},
		{name: "unknown version", msg: Message{Version: Version + 1, Source: ownership.Key{RealmID: 1, PlayerID: 1}, Target: ownership.Key{RealmID: 1, PlayerID: 2}, Command: InternalCommandMin, OperationID: "op", Body: []byte{10, 1, 'x'}}},
		{name: "wrong payload", msg: Message{Version: Version, Source: ownership.Key{RealmID: 1, PlayerID: 1}, Target: ownership.Key{RealmID: 1, PlayerID: 2}, Command: InternalCommandMin + 1, OperationID: "op", Body: []byte{10, 1, 0xff}}},
		{name: "oversized", msg: Message{Version: Version, Source: ownership.Key{RealmID: 1, PlayerID: 1}, Target: ownership.Key{RealmID: 1, PlayerID: 2}, Command: InternalCommandMin, OperationID: "op", Body: []byte{10, 4, 't', 'e', 's', 't'}}, bodyLimit: 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := NewRegistry[registryState](4)
			if err := Register(r, InternalCommandMin, &emptypb.Empty{}, func(context.Context, *registryState, *emptypb.Empty) error { return nil }); err != nil {
				t.Fatal(err)
			}
			if err := Register(r, InternalCommandMin+1, &wrapperspb.StringValue{}, handler); err != nil {
				t.Fatal(err)
			}
			r.Freeze()
			if tc.bodyLimit != 0 {
				r = NewRegistry[registryState](tc.bodyLimit)
				if err := Register(r, InternalCommandMin, &wrapperspb.StringValue{}, handler); err != nil {
					t.Fatal(err)
				}
				r.Freeze()
			}
			if tc.msg.CreatedAt.IsZero() {
				tc.msg.CreatedAt = time.Now()
			}
			_, err := r.Prepare(tc.msg)
			if err == nil {
				t.Fatal("invalid message accepted")
			}
		})
	}
	for _, command := range []uint32{InternalCommandMin - 1, InternalCommandMax + 1, ^uint32(0)} {
		r := NewRegistry[registryState](8)
		if err := Register(r, command, &wrapperspb.StringValue{}, func(context.Context, *registryState, *wrapperspb.StringValue) error { return nil }); err == nil {
			t.Fatalf("out-of-range command %08x accepted", command)
		}
	}
}

func TestRegistryPrepareRunsInCallerAndReturnsEmptyResult(t *testing.T) {
	r := NewRegistry[registryState](16)
	if err := Register(r, InternalCommandMin, &wrapperspb.StringValue{}, func(_ context.Context, s *registryState, req *wrapperspb.StringValue) error {
		s.called += len(req.Value)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	r.Freeze()
	msg := validStringMessage(t, "abc")
	prepared, err := r.Prepare(msg)
	if err != nil {
		t.Fatal(err)
	}
	s := new(registryState)
	result, err := prepared.Run(context.Background(), s)
	if err != nil || s.called != 3 || len(result) != 0 {
		t.Fatalf("called=%d result=%x err=%v", s.called, result, err)
	}
	if prepared.RetainsState {
		t.Fatal("internal work copy must not retain actor-local transient state")
	}
}

func TestRegistryPrepareNormalizesEquivalentProtoEncoding(t *testing.T) {
	r := NewRegistry[registryState](64)
	if err := Register(r, InternalCommandMin, &structpb.Struct{}, func(context.Context, *registryState, *structpb.Struct) error { return nil }); err != nil {
		t.Fatal(err)
	}
	r.Freeze()
	message := validStringMessage(t, "placeholder")
	message.Body = structBodyWithEntryOrder("a", "b")
	first, err := r.Prepare(message)
	if err != nil {
		t.Fatal(err)
	}
	message.Body = structBodyWithEntryOrder("b", "a")
	second, err := r.Prepare(message)
	if err != nil {
		t.Fatal(err)
	}
	if first.OperationID != second.OperationID || first.Digest != second.Digest {
		t.Fatalf("equivalent map encodings produced different identity: %+v / %+v", first, second)
	}
}

func structBodyWithEntryOrder(first, second string) []byte {
	var body []byte
	for _, key := range []string{first, second} {
		entry := protowire.AppendTag(nil, 1, protowire.BytesType)
		entry = protowire.AppendString(entry, key)
		value := protowire.AppendTag(nil, 3, protowire.BytesType)
		value = protowire.AppendString(value, key)
		entry = protowire.AppendTag(entry, 2, protowire.BytesType)
		entry = protowire.AppendBytes(entry, value)
		body = protowire.AppendTag(body, 1, protowire.BytesType)
		body = protowire.AppendBytes(body, entry)
	}
	return body
}

func TestRegistryRejectsUnknownAndUnfrozen(t *testing.T) {
	r := NewRegistry[registryState](16)
	msg := validStringMessage(t, "x")
	if _, err := r.Prepare(msg); !errors.Is(err, dispatch.ErrNotFrozen) {
		t.Fatalf("got %v", err)
	}
	r.Freeze()
	if _, err := r.Prepare(msg); !errors.Is(err, dispatch.ErrUnknownCommand) {
		t.Fatalf("got %v", err)
	}
}

func TestRegistryAcceptsInternalCommandBounds(t *testing.T) {
	r := NewRegistry[registryState](16)
	if err := Register(r, InternalCommandMin, &wrapperspb.StringValue{}, func(context.Context, *registryState, *wrapperspb.StringValue) error { return nil }); err != nil {
		t.Fatalf("minimum internal number rejected: %v", err)
	}
	if err := Register(r, InternalCommandMax, &emptypb.Empty{}, func(context.Context, *registryState, *emptypb.Empty) error { return nil }); err != nil {
		t.Fatalf("maximum internal number rejected: %v", err)
	}
	r.Freeze()
	message := validStringMessage(t, "x")
	message.Command = InternalCommandMax
	message.Body = nil
	if _, err := r.Prepare(message); err != nil {
		t.Fatalf("maximum internal number cannot be prepared: %v", err)
	}
}

func validStringMessage(t *testing.T, value string) Message {
	t.Helper()
	return Message{Version: Version, Source: ownership.Key{RealmID: 1, PlayerID: 2}, Target: ownership.Key{RealmID: 1, PlayerID: 3}, Command: InternalCommandMin, OperationID: "valid-op", CreatedAt: time.Now(), Body: mustMarshal(t, wrapperspb.String(value))}
}
