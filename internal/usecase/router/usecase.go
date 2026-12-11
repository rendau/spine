package router

import (
	"context"
	"fmt"

	routerModel "github.com/rendau/spine/internal/domain/routerstate/model"
	"github.com/rendau/spine/internal/errs"
	snapshotFacade "github.com/rendau/spine/internal/service/snapshot"
)

type Usecase struct {
	hub        HubI
	snapPub    SnapshotPublisherI
	sessionSvc SessionServiceI
}

func New(hub HubI, snapPub SnapshotPublisherI, sessionSvc SessionServiceI) *Usecase {
	return &Usecase{
		hub:        hub,
		snapPub:    snapPub,
		sessionSvc: sessionSvc,
	}
}

func (u *Usecase) Heartbeat(_ context.Context, hb routerModel.Heartbeat) error {
	if hb.RouterId == "" {
		return errs.InvalidRequest
	}
	u.hub.RecordHeartbeat(hb)
	return nil
}

func (u *Usecase) Subscribe(_ context.Context) (<-chan snapshotFacade.Notification, func()) {
	return u.snapPub.Subscribe()
}

func (u *Usecase) List(ctx context.Context) (int64, string, []routerModel.RouterInstance, error) {
	if !u.sessionSvc.CtxIsAuthed(ctx) {
		return 0, "", nil, errs.NotAuthorized
	}
	cur, err := u.snapPub.Current(ctx)
	if err != nil {
		return 0, "", nil, fmt.Errorf("snapPub.Current: %w", err)
	}
	items := u.hub.List(cur.Version, cur.Hash)
	return cur.Version, cur.Hash, items, nil
}
