package monitoring

import (
	"context"
	"fmt"

	"github.com/rendau/spine/internal/errs"
	promModel "github.com/rendau/spine/internal/service/prometheus/model"
)

type Usecase struct {
	prom       PrometheusClientI
	sessionSvc SessionServiceI
}

func New(prom PrometheusClientI, sessionSvc SessionServiceI) *Usecase {
	return &Usecase{
		prom:       prom,
		sessionSvc: sessionSvc,
	}
}

func (u *Usecase) GetTopology(ctx context.Context, window string) (*promModel.Topology, error) {
	if !u.sessionSvc.CtxIsAuthed(ctx) {
		return nil, errs.NotAuthorized
	}
	res, err := u.prom.GetTopology(ctx, window)
	if err != nil {
		return nil, fmt.Errorf("prom.GetTopology: %w", err)
	}
	return res, nil
}

func (u *Usecase) GetSeries(ctx context.Context, window, caller, target string) (*promModel.Series, error) {
	if !u.sessionSvc.CtxIsAuthed(ctx) {
		return nil, errs.NotAuthorized
	}
	res, err := u.prom.GetSeries(ctx, window, caller, target)
	if err != nil {
		return nil, fmt.Errorf("prom.GetSeries: %w", err)
	}
	return res, nil
}
