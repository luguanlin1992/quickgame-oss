package config

import "testing"

func TestPushConfigurationValidation(t *testing.T) {
	valid := PushConfig{Endpoints: []string{"http://127.0.0.1:2379"}, Namespace: "game/dev", RPCAddr: "127.0.0.1:9002", RPCAdvertise: "http://127.0.0.1:9002", RPCKey: "01234567890123456789012345678901", LeaseTTL: 30, MaxInFlight: 64, MaxMessages: 16, MaxBytes: 256 << 10, Timeout: 2_000_000_000}
	if err := valid.Validate(true); err != nil {
		t.Fatal(err)
	}
	if err := valid.Validate(false); err == nil {
		t.Fatal("accepted without database")
	}
	bad := valid
	bad.RPCAdvertise = "http://10.0.0.1:9002"
	if err := bad.Validate(true); err == nil {
		t.Fatal("accepted plaintext remote")
	}
	bad = valid
	bad.RPCKey = "short"
	if err := bad.Validate(true); err == nil {
		t.Fatal("accepted short key")
	}
	bad = valid
	bad.MaxMessages = -1
	if err := bad.Validate(true); err == nil {
		t.Fatal("negative limit")
	}
	if err := (PushConfig{}).Validate(false); err != nil {
		t.Fatal("disabled requires dependencies", err)
	}
}
