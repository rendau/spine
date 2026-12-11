package usr

import (
	"context"

	sessionModel "github.com/rendau/spine/internal/domain/session/model"
	"github.com/rendau/spine/internal/domain/usr/model"
)

type ServiceI interface {
	List(ctx context.Context, pars *model.ListReq) ([]*model.Main, int64, error)
	Get(ctx context.Context, id int64, errNE bool) (*model.Main, bool, error)
	HasAny(ctx context.Context) (bool, error)
	CreateFirstAdmin(ctx context.Context, obj *model.Edit) (int64, error)
	Create(ctx context.Context, obj *model.Edit) (int64, error)
	Update(ctx context.Context, id int64, obj *model.Edit) error
	Delete(ctx context.Context, id int64) error
	AuthByUsernamePassword(ctx context.Context, username, password string) (*model.Main, bool, error)
	PasswordMatches(item *model.Main, plainPassword string) bool
	PasswordVersion(item *model.Main) string
}

type SessionServiceI interface {
	CreateToken(usrId int64, pwdVersion string) (string, error)
	ParseToken(rawToken string) (int64, string, error)
	WithContext(ctx context.Context, sess *sessionModel.Session) context.Context
	FromContext(ctx context.Context) *sessionModel.Session
	CtxIsAuthed(ctx context.Context) bool
	CtxIsAdmin(ctx context.Context) bool
	CtxGetId(ctx context.Context) int64
}
