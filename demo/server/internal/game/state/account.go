package state

import (
	"context"
	"log/slog"
	"sync"

	"golang.org/x/crypto/bcrypt"
)

// AccountKey 将同名的快捷登录账号与密码登录账号分开。
type AccountKey struct {
	Username      string
	PasswordLogin bool
}

// Account 保存认证需要的数据及稳定玩家 ID。
type Account struct {
	PlayerID     int64
	PasswordHash []byte
}

// AccountStore 只管理 pj0 自有账号，不负责玩家实体和幂等操作。
type AccountStore interface {
	Find(context.Context, AccountKey) (Account, bool, error)
	GetOrCreate(context.Context, AccountKey, []byte) (Account, bool, error)
	FindByPlayerID(context.Context, int64) (AccountKey, bool, error)
}

// Accounts 提供快捷登录和密码认证。
type Accounts struct{ store AccountStore }

func NewAccounts(store AccountStore) *Accounts { return &Accounts{store: store} }
func (s *Accounts) QuickLogin(ctx context.Context, username string) (Account, bool, error) {
	return s.store.GetOrCreate(ctx, AccountKey{Username: username}, nil)
}
func (s *Accounts) PasswordLogin(ctx context.Context, username, password string) (Account, bool, error) {
	key := AccountKey{Username: username, PasswordLogin: true}
	account, exists, err := s.store.Find(ctx, key)
	if err != nil {
		return Account{}, false, err
	}
	created := false
	if !exists {
		hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
		if err != nil {
			return Account{}, false, err
		}
		account, created, err = s.store.GetOrCreate(ctx, key, hash)
		if err != nil {
			return Account{}, false, err
		}
	}
	if err := bcrypt.CompareHashAndPassword(account.PasswordHash, []byte(password)); err != nil {
		return Account{}, false, err
	}
	return account, created, nil
}
func (s *Accounts) FindByPlayerID(ctx context.Context, id int64) (AccountKey, bool, error) {
	return s.store.FindByPlayerID(ctx, id)
}

// NewMemoryAccounts 创建仅保存认证账号的开发期存储。
func NewMemoryAccounts() AccountStore {
	return &memoryAccounts{byKey: map[AccountKey]Account{}, byID: map[int64]AccountKey{}}
}

type memoryAccounts struct {
	mu    sync.Mutex
	byKey map[AccountKey]Account
	byID  map[int64]AccountKey
}

func (s *memoryAccounts) Find(_ context.Context, key AccountKey) (Account, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	v, ok := s.byKey[key]
	return v, ok, nil
}
func (s *memoryAccounts) GetOrCreate(_ context.Context, key AccountKey, passwordHash []byte) (Account, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if account, ok := s.byKey[key]; ok {
		return account, false, nil
	}
	id := int64(len(s.byKey)) + 1
	account := Account{PlayerID: id, PasswordHash: append([]byte(nil), passwordHash...)}
	s.byKey[key] = account
	s.byID[id] = key
	return account, true, nil
}
func (s *memoryAccounts) FindByPlayerID(_ context.Context, id int64) (AccountKey, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	key, ok := s.byID[id]
	return key, ok, nil
}

// LogRoleCreated 记录已提交的新角色；调用位置为事务后通知接收器。
func LogRoleCreated(ctx context.Context, key AccountKey, name string) {
	method := "quick"
	if key.PasswordLogin {
		method = "password"
	}
	slog.InfoContext(ctx, "角色创建成功", "username", key.Username, "login_method", method, "role_name", name)
}
