package config

import (
	"strings"
	"testing"
	"time"
)

func TestSceneConfigRejectsNonLoopbackAndIncomplete(t *testing.T) {
	t.Setenv("GAME_AUTH_KEY", strings.Repeat("a", 32))
	t.Setenv("GAME_SCENE_ADDR", "")
	t.Setenv("GAME_SCENE_RPC_KEY", "")
	if _, err := Load(); err != nil {
		t.Fatalf("disabled scene broke existing config: %v", err)
	}
	for _, tc := range []struct{ name, addr, key string }{
		{"missing key", "127.0.0.1:9020", ""},
		{"short key", "127.0.0.1:9020", "short"},
		{"same key", "127.0.0.1:9020", strings.Repeat("a", 32)},
		{"non-loopback", "0.0.0.0:9020", strings.Repeat("s", 32)},
		{"zero port", "127.0.0.1:0", strings.Repeat("s", 32)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("GAME_SCENE_ADDR", tc.addr)
			t.Setenv("GAME_SCENE_RPC_KEY", tc.key)
			if _, err := Load(); err == nil {
				t.Fatal("accepted invalid scene config")
			}
		})
	}
	t.Setenv("GAME_SCENE_ADDR", "127.0.0.1:9020")
	t.Setenv("GAME_SCENE_RPC_KEY", strings.Repeat("s", 32))
	t.Setenv("GAME_SCENE_MAX_PLAYERS", "0")
	if _, err := Load(); err == nil {
		t.Fatal("accepted zero scene capacity")
	}
}

func TestIndependentSceneConfigNeedsNoDatabaseOrPush(t *testing.T) {
	t.Setenv("GAME_SCENE_ADDR", "")
	t.Setenv("GAME_SCENE_RPC_KEY", strings.Repeat("s", 32))
	c, err := LoadSceneConfig()
	if err != nil {
		t.Fatal(err)
	}
	if c.Addr != "127.0.0.1:9020" || c.MaxPlayersPerRealm != 32 || c.MaxScenes != 16 {
		t.Fatalf("unexpected defaults: %+v", c)
	}
}

func TestIndependentSceneConfigRejectsPlayerAuthKeyReuse(t *testing.T) {
	key := strings.Repeat("s", 32)
	t.Setenv("GAME_SCENE_ADDR", "127.0.0.1:9020")
	t.Setenv("GAME_SCENE_RPC_KEY", key)
	t.Setenv("GAME_AUTH_KEY", key)
	if _, err := LoadSceneConfig(); err == nil {
		t.Fatal("accepted the player ticket key as the internal scene key")
	}
}

func TestSceneConfigBoundsSubscriptionCapacity(t *testing.T) {
	t.Setenv("GAME_SCENE_ADDR", "")
	t.Setenv("GAME_SCENE_RPC_KEY", strings.Repeat("s", 32))
	t.Setenv("GAME_SCENE_MAX_PLAYERS", "1025")
	if _, err := LoadSceneConfig(); err == nil {
		t.Fatal("accepted unreasonable players per realm")
	}
	t.Setenv("GAME_SCENE_MAX_PLAYERS", "1024")
	t.Setenv("GAME_SCENE_MAX_SCENES", "65")
	if _, err := LoadSceneConfig(); err == nil {
		t.Fatal("accepted subscription product above hard bound")
	}
}

func TestDemoSceneRequiresDatabaseAndPush(t *testing.T) {
	clearSceneDependencies(t)
	t.Setenv("GAME_AUTH_KEY", strings.Repeat("a", 32))
	t.Setenv("GAME_SCENE_ADDR", "127.0.0.1:9020")
	t.Setenv("GAME_SCENE_RPC_KEY", strings.Repeat("s", 32))
	if _, err := Load(); err == nil {
		t.Fatal("demo scene enabled without database and etcd push")
	}

	setValidDatabase(t)
	if _, err := Load(); err == nil {
		t.Fatal("demo scene enabled without etcd push")
	}

	setValidPush(t)
	if _, err := Load(); err != nil {
		t.Fatalf("complete scene dependencies rejected: %v", err)
	}
}

func clearSceneDependencies(t *testing.T) {
	t.Helper()
	t.Setenv("GAME_DATABASE_URL", "")
	t.Setenv("GAME_ETCD_ENDPOINTS", "")
	t.Setenv("GAME_PUSH_RPC_ADDR", "")
	t.Setenv("GAME_PUSH_RPC_ADVERTISE", "")
	t.Setenv("GAME_PUSH_RPC_KEY", "")
}

func setValidDatabase(t *testing.T) {
	t.Helper()
	t.Setenv("GAME_DATABASE_URL", "postgres://user:pass@127.0.0.1:5432/game?sslmode=disable")
}

func setValidPush(t *testing.T) {
	t.Helper()
	t.Setenv("GAME_ETCD_ENDPOINTS", "http://127.0.0.1:2379")
	t.Setenv("GAME_PUSH_RPC_ADDR", "127.0.0.1:9002")
	t.Setenv("GAME_PUSH_RPC_ADVERTISE", "http://127.0.0.1:9002")
	t.Setenv("GAME_PUSH_RPC_KEY", strings.Repeat("p", 32))
}

func TestSceneConfigRejectsMorePlayersThanBattleSpawnGrid(t *testing.T) {
	c := SceneConfig{Addr: "127.0.0.1:9020", Key: strings.Repeat("s", 32), Timeout: time.Second, MaxInFlight: 1, MaxBytes: 1024, MaxPlayersPerRealm: 193, MaxScenes: 1, MaxReplayRecords: 1}
	if err := c.Validate(true, ""); err == nil {
		t.Fatal("accepted 193 player slots for 192 spawn cells")
	}
}

func TestDynamicSceneConfigRequiresValidRoomIdentityAndEtcd(t *testing.T) {
	base := map[string]string{
		"GAME_SCENE_ROOM_ID": "room-a", "GAME_SCENE_ROOM_NAME": "房间 A", "GAME_SCENE_REALM_ID": "7",
		"GAME_SCENE_ADDR": "127.0.0.1:9021", "GAME_SCENE_RPC_KEY": strings.Repeat("s", 32),
		"GAME_ETCD_ENDPOINTS": "http://127.0.0.1:2379", "GAME_ETCD_NAMESPACE": "game/dev",
	}
	for key, value := range base {
		t.Setenv(key, value)
	}
	for _, tc := range []struct{ name, key, value string }{
		{"empty room id", "GAME_SCENE_ROOM_ID", ""},
		{"invalid room id", "GAME_SCENE_ROOM_ID", "../room"},
		{"empty name", "GAME_SCENE_ROOM_NAME", " "},
		{"zero realm", "GAME_SCENE_REALM_ID", "0"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(tc.key, tc.value)
			if _, err := LoadSceneConfig(); err == nil {
				t.Fatal("accepted invalid dynamic room identity")
			}
		})
	}
	t.Setenv("GAME_SCENE_ROOM_ID", "room-a")
	t.Setenv("GAME_SCENE_ROOM_NAME", "房间 A")
	t.Setenv("GAME_SCENE_REALM_ID", "7")
	if c, err := LoadSceneConfig(); err != nil || c.RoomID != "room-a" || c.RealmID != 7 {
		t.Fatalf("valid dynamic config rejected or lost identity: cfg=%+v err=%v", c, err)
	}
	t.Setenv("GAME_ETCD_ENDPOINTS", "http://192.0.2.1:2379")
	if _, err := LoadSceneConfig(); err == nil {
		t.Fatal("accepted non-loopback etcd without TLS")
	}
}

func TestDemoDiscoveryConfigAllowsRoomDirectoryWithoutSingleAddress(t *testing.T) {
	t.Setenv("GAME_SCENE_DISCOVERY", "true")
	t.Setenv("GAME_SCENE_ADDR", "")
	t.Setenv("GAME_SCENE_RPC_KEY", strings.Repeat("s", 32))
	t.Setenv("GAME_ETCD_ENDPOINTS", "http://127.0.0.1:2379")
	t.Setenv("GAME_ETCD_NAMESPACE", "game/dev")
	t.Setenv("GAME_ETCD_LEASE_TTL", "5")
	t.Setenv("GAME_ETCD_TIMEOUT", "1s")
	c, err := loadSceneConfig()
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Validate(false, "auth-key-not-same"); err != nil {
		t.Fatalf("discovery-only config rejected: %v", err)
	}
}

func TestScenePProfConfigRequiresLoopbackAddressOnlyForEnabledStandaloneServer(t *testing.T) {
	t.Setenv("GAME_PPROF", "true")
	t.Setenv("GAME_SCENE_RPC_KEY", strings.Repeat("s", 32))
	t.Setenv("GAME_AUTH_KEY", strings.Repeat("a", 32))
	t.Setenv("GAME_SCENE_PPROF_ADDR", "")
	if _, err := LoadSceneConfig(); err == nil {
		t.Fatal("enabled standalone pprof without address")
	}
	for _, addr := range []string{"0.0.0.0:6060", "127.0.0.1:0", "localhost:6060", "127.0.0.1:nope"} {
		t.Setenv("GAME_SCENE_PPROF_ADDR", addr)
		if _, err := LoadSceneConfig(); err == nil {
			t.Fatalf("accepted pprof address %q", addr)
		}
	}
	t.Setenv("GAME_SCENE_PPROF_ADDR", "127.0.0.1:6061")
	if c, err := LoadSceneConfig(); err != nil || c.PProfAddr != "127.0.0.1:6061" {
		t.Fatalf("valid pprof config: cfg=%+v err=%v", c, err)
	}
}

func TestDemoPProfDoesNotRequireScenePProfAddress(t *testing.T) {
	clearSceneDependencies(t)
	t.Setenv("GAME_PPROF", "true")
	t.Setenv("GAME_SCENE_PPROF_ADDR", "")
	if _, err := loadSceneConfig(); err != nil {
		t.Fatalf("demo pprof should not require a scene address: %v", err)
	}
}

func TestSceneMapFileConfig(t *testing.T) {
	t.Setenv("GAME_SCENE_MAP_FILE", "instances/scene-server/room-a.json")
	t.Setenv("GAME_SCENE_RPC_KEY", strings.Repeat("s", 32))
	c, err := LoadSceneConfig()
	if err != nil {
		t.Fatal(err)
	}
	if c.MapFile != "instances/scene-server/room-a.json" {
		t.Fatalf("MapFile = %q", c.MapFile)
	}
}
