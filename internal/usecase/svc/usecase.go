package svc

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/rendau/spine/internal/constant"
	"github.com/rendau/spine/internal/domain/svc/model"
	"github.com/rendau/spine/internal/errs"
	"github.com/rendau/spine/internal/util"
)

var aliasRegex = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)

type Usecase struct {
	svc         ServiceI
	sessionSvc  SessionServiceI
	snapshotPub SnapshotPublisherI
	spineDomain string
}

func New(svc ServiceI, sessionSvc SessionServiceI, snapshotPub SnapshotPublisherI, spineDomain string) *Usecase {
	return &Usecase{
		svc:         svc,
		sessionSvc:  sessionSvc,
		snapshotPub: snapshotPub,
		spineDomain: spineDomain,
	}
}

func (u *Usecase) SpineDomain() string {
	return u.spineDomain
}

func (u *Usecase) List(ctx context.Context, pars *model.ListReq) ([]*model.Main, int64, error) {
	if !u.sessionSvc.CtxIsAuthed(ctx) {
		return nil, 0, errs.NotAuthorized
	}
	if err := util.RequirePageSize(pars.ListParams, constant.MaxPageSize); err != nil {
		return nil, 0, err
	}
	items, tCount, err := u.svc.List(ctx, pars)
	if err != nil {
		return nil, 0, fmt.Errorf("svc.List: %w", err)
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
	return result, nil
}

func (u *Usecase) Create(ctx context.Context, obj *model.Edit) (int64, error) {
	if !u.sessionSvc.CtxIsAuthed(ctx) {
		return 0, errs.NotAuthorized
	}
	if !u.sessionSvc.CtxIsAdmin(ctx) {
		return 0, errs.NoPermission
	}
	if obj == nil {
		return 0, errs.InvalidRequest
	}
	if obj.Kind == nil {
		obj.Kind = new(constant.SvcKindK8s)
	}
	if obj.Enabled == nil {
		obj.Enabled = new(true)
	}
	if err := u.validateEdit(obj, nil, true); err != nil {
		return 0, err
	}

	newId, err := u.svc.Create(ctx, obj)
	if err != nil {
		if errors.Is(err, errs.AliasExists) {
			return 0, aliasExistsErr()
		}
		return 0, fmt.Errorf("svc.Create: %w", err)
	}

	if _, err = u.snapshotPub.Rebuild(ctx); err != nil {
		return 0, fmt.Errorf("snapshotPub.Rebuild: %w", err)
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

	current, _, err := u.svc.Get(ctx, id, true)
	if err != nil {
		return fmt.Errorf("svc.Get: %w", err)
	}
	if err = u.validateEdit(obj, current, false); err != nil {
		return err
	}

	if err = u.svc.Update(ctx, id, obj); err != nil {
		if errors.Is(err, errs.AliasExists) {
			return aliasExistsErr()
		}
		return fmt.Errorf("svc.Update: %w", err)
	}

	if _, err = u.snapshotPub.Rebuild(ctx); err != nil {
		return fmt.Errorf("snapshotPub.Rebuild: %w", err)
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
	if err := u.svc.Delete(ctx, id); err != nil {
		return fmt.Errorf("svc.Delete: %w", err)
	}
	if _, err := u.snapshotPub.Rebuild(ctx); err != nil {
		return fmt.Errorf("snapshotPub.Rebuild: %w", err)
	}
	return nil
}

func (u *Usecase) validateEdit(obj *model.Edit, current *model.Main, forCreate bool) error {
	if obj.Alias != nil {
		a := strings.ToLower(strings.TrimSpace(*obj.Alias))
		obj.Alias = &a
	}
	if obj.Title != nil {
		t := strings.TrimSpace(*obj.Title)
		obj.Title = &t
	}
	if obj.Description != nil {
		d := strings.TrimSpace(*obj.Description)
		obj.Description = &d
	}
	if obj.Kind != nil {
		k := strings.ToLower(strings.TrimSpace(*obj.Kind))
		obj.Kind = &k
	}
	if obj.K8sNamespace != nil {
		ns := strings.TrimSpace(*obj.K8sNamespace)
		obj.K8sNamespace = &ns
	}
	if obj.K8sService != nil {
		ks := strings.TrimSpace(*obj.K8sService)
		obj.K8sService = &ks
	}
	if obj.UpstreamHost != nil {
		uh := strings.TrimSpace(*obj.UpstreamHost)
		obj.UpstreamHost = &uh
	}

	if forCreate || obj.Alias != nil {
		if obj.Alias == nil || !aliasRegex.MatchString(*obj.Alias) {
			return errs.ErrFull{
				Err:    errs.InvalidRequest,
				Desc:   "alias must be a valid DNS subdomain label (lowercase letters, digits, hyphens)",
				Fields: map[string]string{"alias": "invalid subdomain label"},
			}
		}
	}

	effKind := constant.SvcKindK8s
	if current != nil {
		effKind = current.Kind
	}
	if obj.Kind != nil {
		effKind = *obj.Kind
	}
	if effKind != constant.SvcKindK8s && effKind != constant.SvcKindExternal {
		return errs.ErrFull{
			Err:    errs.InvalidRequest,
			Desc:   "kind must be 'k8s' or 'external'",
			Fields: map[string]string{"kind": "must be k8s or external"},
		}
	}

	effNS := ""
	effK8sSvc := ""
	effHost := ""
	var effHTTP, effGRPC int32
	if current != nil {
		effNS = current.K8sNamespace
		effK8sSvc = current.K8sService
		effHost = current.UpstreamHost
		effHTTP = current.HttpPort
		effGRPC = current.GrpcPort
	}
	if obj.K8sNamespace != nil {
		effNS = *obj.K8sNamespace
	}
	if obj.K8sService != nil {
		effK8sSvc = *obj.K8sService
	}
	if obj.UpstreamHost != nil {
		effHost = *obj.UpstreamHost
	}
	if obj.HttpPort != nil {
		effHTTP = *obj.HttpPort
	}
	if obj.GrpcPort != nil {
		effGRPC = *obj.GrpcPort
	}

	if effKind == constant.SvcKindK8s {
		if effNS == "" {
			return errs.ErrFull{
				Err:    errs.InvalidRequest,
				Desc:   "k8s_namespace is required for k8s service",
				Fields: map[string]string{"k8s_namespace": "required"},
			}
		}
		if effK8sSvc == "" {
			return errs.ErrFull{
				Err:    errs.InvalidRequest,
				Desc:   "k8s_service is required for k8s service",
				Fields: map[string]string{"k8s_service": "required"},
			}
		}
	} else {
		if effHost == "" {
			return errs.ErrFull{
				Err:    errs.InvalidRequest,
				Desc:   "upstream_host is required for external service",
				Fields: map[string]string{"upstream_host": "required"},
			}
		}
	}

	if effHTTP < 0 || effHTTP > 65535 {
		return errs.ErrFull{
			Err:    errs.InvalidRequest,
			Desc:   "http_port must be in 0..65535",
			Fields: map[string]string{"http_port": "out of range"},
		}
	}
	if effGRPC < 0 || effGRPC > 65535 {
		return errs.ErrFull{
			Err:    errs.InvalidRequest,
			Desc:   "grpc_port must be in 0..65535",
			Fields: map[string]string{"grpc_port": "out of range"},
		}
	}
	if effHTTP == 0 && effGRPC == 0 {
		return errs.ErrFull{
			Err:    errs.InvalidRequest,
			Desc:   "at least one of http_port or grpc_port must be specified",
			Fields: map[string]string{"http_port": "http_port or grpc_port required"},
		}
	}

	if forCreate && (obj.Title == nil || *obj.Title == "") && obj.Alias != nil {
		obj.Title = new(*obj.Alias)
	}

	return nil
}

func aliasExistsErr() error {
	return errs.ErrFull{
		Err:    errs.AliasExists,
		Desc:   "alias is already registered in spine",
		Fields: map[string]string{"alias": "already exists"},
	}
}
