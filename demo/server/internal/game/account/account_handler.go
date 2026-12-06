// Package account 提供登录和创建角色的业务命令。
package account

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/cluster/notification"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/storage/entity"
	"golang.org/x/crypto/bcrypt"
	"google.golang.org/protobuf/types/known/wrapperspb"

	api "pj0.local/server/gen/game/v1"
	"pj0.local/server/internal/game/state"
	"pj0.local/server/models"
)

// PasswordLogin 验证密码账号，将可信玩家 ID 交给连接适配器。
func PasswordLogin(ctx context.Context, p *state.Player, req *api.PasswordLoginRequest) (*api.PasswordLoginResponse, error) {
	if p.PlayerID != 0 {
		return &api.PasswordLoginResponse{Result: api.AccountResult_ACCOUNT_RESULT_ALREADY_LOGGED_IN}, nil
	}
	username := strings.TrimSpace(req.GetUsername())
	if !validName(username, 32) {
		return &api.PasswordLoginResponse{Result: api.AccountResult_ACCOUNT_RESULT_INVALID_USERNAME}, nil
	}
	password := req.GetPassword()
	if strings.TrimSpace(password) == "" || len(password) > 72 {
		return &api.PasswordLoginResponse{Result: api.AccountResult_ACCOUNT_RESULT_INVALID_PASSWORD}, nil
	}
	account, created, err := p.Accounts.PasswordLogin(ctx, username, password)
	if errors.Is(err, bcrypt.ErrMismatchedHashAndPassword) {
		return &api.PasswordLoginResponse{Result: api.AccountResult_ACCOUNT_RESULT_WRONG_PASSWORD}, nil
	}
	if err != nil {
		return nil, err
	}
	p.PlayerID = account.PlayerID
	slog.InfoContext(ctx, "账号登录成功", "username", username, "login_method", "password", "account_created", created)
	return &api.PasswordLoginResponse{}, nil
}

// QuickLogin 认证快捷登录账号，将可信玩家 ID 交给连接适配器。
func QuickLogin(ctx context.Context, p *state.Player, req *api.QuickLoginRequest) (*api.QuickLoginResponse, error) {
	if p.PlayerID != 0 {
		return &api.QuickLoginResponse{Result: api.AccountResult_ACCOUNT_RESULT_ALREADY_LOGGED_IN}, nil
	}
	username := strings.TrimSpace(req.GetUsername())
	if !validName(username, 32) {
		return &api.QuickLoginResponse{Result: api.AccountResult_ACCOUNT_RESULT_INVALID_USERNAME}, nil
	}
	account, created, err := p.Accounts.QuickLogin(ctx, username)
	if err != nil {
		return nil, err
	}
	p.PlayerID = account.PlayerID
	slog.InfoContext(ctx, "账号登录成功", "username", username, "login_method", "quick", "account_created", created)
	return &api.QuickLoginResponse{}, nil
}

// CreateRole 更新玩家工作副本，框架在成功编码响应后提交事务。
func CreateRole(ctx context.Context, p *state.Player, req *api.CreateRoleRequest) (*api.CreateRoleResponse, error) {
	role, err := entity.Get[models.Role](p.Entities)
	if err != nil {
		return nil, err
	}
	name := strings.TrimSpace(req.GetName())
	if !validName(name, 24) {
		return &api.CreateRoleResponse{Result: api.AccountResult_ACCOUNT_RESULT_INVALID_ROLE_NAME}, nil
	}
	if role.RoleName != "" {
		return &api.CreateRoleResponse{Result: api.AccountResult_ACCOUNT_RESULT_ROLE_EXISTS, RoleName: role.RoleName}, nil
	}
	role.RoleName = name
	role.Level = 1
	if key, ok := notification.Player(ctx); ok {
		if err := notification.Defer(ctx, key, RoleCreatedNotification, wrapperspb.String(name)); err != nil {
			return nil, err
		}
	}
	return &api.CreateRoleResponse{RoleName: name}, nil
}

func validName(name string, maxLength int) bool {
	return name != "" && utf8.RuneCountInString(name) <= maxLength && strings.IndexFunc(name, unicode.IsControl) == -1
}
