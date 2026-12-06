package playercmd

import (
	"testing"
	"time"

	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/player/ownership"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/wrapperspb"
)

func TestOperationIdentity(t *testing.T) {
	base := Message{
		Version:     Version,
		Source:      ownership.Key{RealmID: 1, PlayerID: 10},
		Target:      ownership.Key{RealmID: 2, PlayerID: 20},
		Command:     InternalCommandMin,
		OperationID: "request-1",
		CreatedAt:   time.Date(2026, 10, 17, 1, 2, 3, 0, time.UTC),
		Body:        mustMarshal(t, wrapperspb.String("like")),
	}
	id, digest, err := Operation(base)
	if err != nil {
		t.Fatal(err)
	}
	later := base
	later.CreatedAt = base.CreatedAt.Add(time.Hour)
	idLater, digestLater, err := Operation(later)
	if err != nil || idLater != id || digestLater != digest {
		t.Fatalf("timestamp changed identity: id %q/%q digest %x/%x err %v", id, idLater, digest, digestLater, err)
	}
	otherSource := base
	otherSource.Source.PlayerID++
	idOther, _, err := Operation(otherSource)
	if err != nil || idOther == id {
		t.Fatalf("source must scope the derived operation id: got %q err %v", idOther, err)
	}
	otherBody := base
	otherBody.Body = mustMarshal(t, wrapperspb.String("unlike"))
	idBody, digestBody, err := Operation(otherBody)
	if err != nil || idBody != id || digestBody == digest {
		t.Fatalf("same operation scope with different body must conflict: id %q/%q digest %x/%x err %v", id, idBody, digest, digestBody, err)
	}
}

func TestValidateMessageDoesNotDecodeBody(t *testing.T) {
	message := Message{
		Version:     Version,
		Source:      ownership.Key{RealmID: 1, PlayerID: 2},
		Target:      ownership.Key{RealmID: 1, PlayerID: 3},
		Command:     InternalCommandMin,
		OperationID: "operation-raw-body",
		CreatedAt:   time.Now().UTC(),
		Body:        []byte{0xff},
	}
	if err := ValidateMessage(message, 1); err != nil {
		t.Fatalf("queue envelope validation must not decode business body: %v", err)
	}
	if err := ValidateMessage(message, 0); err == nil {
		t.Fatal("nonpositive body limit must be rejected")
	}
}

func mustMarshal(t *testing.T, msg *wrapperspb.StringValue) []byte {
	t.Helper()
	b, err := proto.MarshalOptions{Deterministic: true}.Marshal(msg)
	if err != nil {
		t.Fatal(err)
	}
	return b
}
