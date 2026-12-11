package usr

import (
	"context"
	"crypto/subtle"
	"errors"
	"fmt"
	"strings"

	sessionModel "github.com/rendau/spine/internal/domain/session/model"
	"github.com/rendau/spine/internal/domain/usr/model"
	"github.com/rendau/spine/internal/errs"
	"github.com/rendau/spine/internal/util"
)

type UpdateProfileReq struct {
	Name            *string
	Password        *string
	CurrentPassword *string
}

type Usecase struct {
	svc        ServiceI
	sessionSvc SessionServiceI
}

func New(svc ServiceI, sessionSvc SessionServiceI) *Usecase {
	return &Usecase{
		svc:        svc,
		sessionSvc: sessionSvc,
	}
}

func (u *Usecase) ResolveSessionContext(ctx context.Context, rawToken string) context.Context {
	if rawToken == "" {
		return u.sessionSvc.WithContext(ctx, nil)
	}
	usrId, pwdVer, err := u.sessionSvc.ParseToken(rawToken)
	if err != nil {
		return u.sessionSvc.WithContext(ctx, nil)
	}
	item, found, err := u.svc.Get(ctx, usrId, false)
	if err != nil || !found || !item.Active {
		return u.sessionSvc.WithContext(ctx, nil)
	}
	if subtle.ConstantTimeCompare([]byte(u.svc.PasswordVersion(item)), []byte(pwdVer)) != 1 {
		return u.sessionSvc.WithContext(ctx, nil)
	}
	return u.sessionSvc.WithContext(ctx, &sessionModel.Session{
		Id:      item.Id,
		IsAdmin: item.IsAdmin,
	})
}

func (u *Usecase) Login(ctx context.Context, username, password string) (string, error) {
	username = strings.TrimSpace(username)
	if username == "" || password == "" {
		return "", errs.NotAuthorized
	}
	item, found, err := u.svc.AuthByUsernamePassword(ctx, username, password)
	if err != nil {
		return "", fmt.Errorf("svc.AuthByUsernamePassword: %w", err)
	}
	if !found || !item.Active {
		return "", errs.NotAuthorized
	}
	tok, err := u.sessionSvc.CreateToken(item.Id, u.svc.PasswordVersion(item))
	if err != nil {
		return "", fmt.Errorf("sessionSvc.CreateToken: %w", err)
	}
	return tok, nil
}

func (u *Usecase) BootstrapStatus(ctx context.Context) (bool, error) {
	hasAny, err := u.svc.HasAny(ctx)
	if err != nil {
		return false, fmt.Errorf("svc.HasAny: %w", err)
	}
	return !hasAny, nil
}

func (u *Usecase) GetProfile(ctx context.Context) (*model.Main, error) {
	if !u.sessionSvc.CtxIsAuthed(ctx) {
		return nil, errs.NotAuthorized
	}
	item, _, err := u.svc.Get(ctx, u.sessionSvc.CtxGetId(ctx), true)
	if err != nil {
		return nil, fmt.Errorf("svc.Get: %w", err)
	}
	if !item.Active {
		return nil, errs.NotAuthorized
	}
	item.PasswordHash = ""
	return item, nil
}

func (u *Usecase) UpdateProfile(ctx context.Context, req *UpdateProfileReq) error {
	if !u.sessionSvc.CtxIsAuthed(ctx) {
		return errs.NotAuthorized
	}
	if req == nil || (req.Name == nil && req.Password == nil) {
		return errs.InvalidRequest
	}
	usrId := u.sessionSvc.CtxGetId(ctx)
	item, _, err := u.svc.Get(ctx, usrId, true)
	if err != nil {
		return fmt.Errorf("svc.Get: %w", err)
	}
	if !item.Active {
		return errs.NotAuthorized
	}

	edit := &model.Edit{
		Name:     req.Name,
		Password: req.Password,
	}
	if err = u.validateEdit(edit, false); err != nil {
		return err
	}

	if edit.Password != nil {
		if req.CurrentPassword == nil || *req.CurrentPassword == "" {
			return errs.ErrFull{
				Err:    errs.PasswordRequired,
				Desc:   "current password is required",
				Fields: map[string]string{"current_password": "required"},
			}
		}
		if !u.svc.PasswordMatches(item, *req.CurrentPassword) {
			return errs.ErrFull{
				Err:    errs.PasswordMismatch,
				Desc:   "current password is incorrect",
				Fields: map[string]string{"current_password": "incorrect"},
			}
		}
	}

	if err = u.svc.Update(ctx, usrId, edit); err != nil {
		return fmt.Errorf("svc.Update: %w", err)
	}
	return nil
}

func (u *Usecase) List(ctx context.Context, pars *model.ListReq) ([]*model.Main, int64, error) {
	if !u.sessionSvc.CtxIsAuthed(ctx) {
		return nil, 0, errs.NotAuthorized
	}
	if err := util.RequirePageSize(pars.ListParams, 0); err != nil {
		return nil, 0, err
	}
	items, tCount, err := u.svc.List(ctx, pars)
	if err != nil {
		return nil, 0, fmt.Errorf("svc.List: %w", err)
	}
	for _, it := range items {
		it.PasswordHash = ""
	}
	return items, tCount, nil
}

func (u *Usecase) Get(ctx context.Context, id int64) (*model.Main, error) {
	if !u.sessionSvc.CtxIsAuthed(ctx) {
		return nil, errs.NotAuthorized
	}
	if id == 0 {
		return nil, errs.IdRequired
	}
	result, _, err := u.svc.Get(ctx, id, true)
	if err != nil {
		return nil, fmt.Errorf("svc.Get: %w", err)
	}
	result.PasswordHash = ""
	return result, nil
}

func (u *Usecase) Create(ctx context.Context, obj *model.Edit) (int64, error) {
	if obj == nil {
		obj = &model.Edit{}
	}

	if !u.sessionSvc.CtxIsAuthed(ctx) {
		hasAny, err := u.svc.HasAny(ctx)
		if err != nil {
			return 0, fmt.Errorf("svc.HasAny: %w", err)
		}
		if hasAny {
			return 0, errs.NotAuthorized
		}
		obj.IsAdmin = new(true)
		obj.Active = new(true)
		if err = u.validateEdit(obj, true); err != nil {
			return 0, err
		}
		newId, err := u.svc.CreateFirstAdmin(ctx, obj)
		if err != nil {
			if errors.Is(err, errs.NotAuthorized) {
				return 0, errs.NotAuthorized
			}
			if errors.Is(err, errs.UsernameExists) {
				return 0, usernameExistsErr()
			}
			return 0, fmt.Errorf("svc.CreateFirstAdmin: %w", err)
		}
		return newId, nil
	}

	if !u.sessionSvc.CtxIsAdmin(ctx) {
		return 0, errs.NoPermission
	}

	if err := u.validateEdit(obj, true); err != nil {
		return 0, err
	}

	newId, err := u.svc.Create(ctx, obj)
	if err != nil {
		if errors.Is(err, errs.UsernameExists) {
			return 0, usernameExistsErr()
		}
		return 0, fmt.Errorf("svc.Create: %w", err)
	}
	return newId, nil
}

func (u *Usecase) Update(ctx context.Context, id int64, obj *model.Edit) error {
	if !u.sessionSvc.CtxIsAuthed(ctx) {
		return errs.NotAuthorized
	}
	if !u.sessionSvc.CtxIsAdmin(ctx) {
		return errs.NoPermission
	}
	if id == 0 {
		return errs.IdRequired
	}
	if obj == nil {
		return errs.InvalidRequest
	}
	if err := u.validateEdit(obj, false); err != nil {
		return err
	}
	if err := u.svc.Update(ctx, id, obj); err != nil {
		if errors.Is(err, errs.UsernameExists) {
			return usernameExistsErr()
		}
		return fmt.Errorf("svc.Update: %w", err)
	}
	return nil
}

func (u *Usecase) Delete(ctx context.Context, id int64) error {
	if !u.sessionSvc.CtxIsAuthed(ctx) {
		return errs.NotAuthorized
	}
	if !u.sessionSvc.CtxIsAdmin(ctx) {
		return errs.NoPermission
	}
	if id == 0 {
		return errs.IdRequired
	}
	if id == u.sessionSvc.CtxGetId(ctx) {
		return errs.CannotDeleteSelf
	}
	if err := u.svc.Delete(ctx, id); err != nil {
		return fmt.Errorf("svc.Delete: %w", err)
	}
	return nil
}

func (u *Usecase) validateEdit(obj *model.Edit, forCreate bool) error {
	if obj.Username != nil {
		trimmed := strings.TrimSpace(*obj.Username)
		obj.Username = &trimmed
	}
	if obj.Name != nil {
		trimmed := strings.TrimSpace(*obj.Name)
		obj.Name = &trimmed
	}

	if forCreate || obj.Username != nil {
		if obj.Username == nil || *obj.Username == "" {
			return errs.ErrFull{
				Err:    errs.InvalidRequest,
				Desc:   "username is required",
				Fields: map[string]string{"username": "required"},
			}
		}
	}
	if forCreate || obj.Password != nil {
		if obj.Password == nil || len(*obj.Password) < 6 {
			return errs.ErrFull{
				Err:    errs.InvalidRequest,
				Desc:   "password must be at least 6 characters",
				Fields: map[string]string{"password": "min 6 characters"},
			}
		}
	}
	return nil
}

func usernameExistsErr() error {
	return errs.ErrFull{
		Err:    errs.UsernameExists,
		Desc:   "username is already taken",
		Fields: map[string]string{"username": "already exists"},
	}
}
