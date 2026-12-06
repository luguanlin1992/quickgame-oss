package dispatch

import (
	"context"
	frameworkv1 "github.com/luguanlin1992/quickgame-oss/QuickGameCore/gen/framework/v1"
	"testing"
)

const testCommand uint32 = 9001001

func TestPersistentCommandPreparation(t *testing.T) {
	r := new(Router[state])
	fn := func(context.Context, *state, *frameworkv1.LoginRequest) (*frameworkv1.LoginResponse, error) {
		return &frameworkv1.LoginResponse{}, nil
	}
	if err := RegisterWrite(r, testCommand, fn, func(req *frameworkv1.LoginRequest) string { return req.Ticket }); err != nil {
		t.Fatal(err)
	}
	r.Freeze()
	if _, err := r.Prepare(testCommand, nil); err == nil {
		t.Fatal("empty operation id accepted")
	}
	a, err := r.Prepare(testCommand, []byte{10, 3, 'a', 'b', 'c'})
	if err != nil {
		t.Fatal(err)
	}
	b, err := r.Prepare(testCommand, []byte{10, 3, 'a', 'b', 'd'})
	if err != nil {
		t.Fatal(err)
	}
	if a.Mode != Write || a.OperationID != "abc" || a.Digest == b.Digest {
		t.Fatal("wrong persistent metadata")
	}
	if _, err := a.Run(context.Background(), new(state)); err != nil {
		t.Fatal(err)
	}
}
