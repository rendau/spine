package monitoring

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/rendau/spine/internal/constant"
	commonModel "github.com/rendau/spine/internal/domain/common/model"
	svcModel "github.com/rendau/spine/internal/domain/svc/model"
	"github.com/rendau/spine/internal/errs"
	promModel "github.com/rendau/spine/internal/service/prometheus/model"
)

type Usecase struct {
	prom       PrometheusClientI
	svcSvc     SvcServiceI
	sessionSvc SessionServiceI
}

func New(prom PrometheusClientI, svcSvc SvcServiceI, sessionSvc SessionServiceI) *Usecase {
	return &Usecase{
		prom:       prom,
		svcSvc:     svcSvc,
		sessionSvc: sessionSvc,
	}
}

func (u *Usecase) GetTopology(ctx context.Context, window, latencyMode string) (*promModel.Topology, error) {
	if !u.sessionSvc.CtxIsAuthed(ctx) {
		return nil, errs.NotAuthorized
	}
	res, err := u.prom.GetTopology(ctx, window, latencyMode)
	if err != nil {
		return nil, fmt.Errorf("prom.GetTopology: %w", err)
	}

	u.enrichTopologyNodes(ctx, res)
	return res, nil
}

func (u *Usecase) GetSeries(ctx context.Context, filter promModel.SeriesFilter) (*promModel.Series, error) {
	if !u.sessionSvc.CtxIsAuthed(ctx) {
		return nil, errs.NotAuthorized
	}
	res, err := u.prom.GetSeries(ctx, filter)
	if err != nil {
		return nil, fmt.Errorf("prom.GetSeries: %w", err)
	}
	return res, nil
}

func (u *Usecase) GetMethods(ctx context.Context, filter promModel.MethodsFilter) (*promModel.MethodsOverview, error) {
	if !u.sessionSvc.CtxIsAuthed(ctx) {
		return nil, errs.NotAuthorized
	}
	res, err := u.prom.GetMethods(ctx, filter)
	if err != nil {
		return nil, fmt.Errorf("prom.GetMethods: %w", err)
	}
	return res, nil
}

func (u *Usecase) enrichTopologyNodes(ctx context.Context, topo *promModel.Topology) {
	if topo == nil || len(topo.Edges) == 0 {
		return
	}

	nodeSet := make(map[string]struct{}, len(topo.Edges)*2)
	for _, e := range topo.Edges {
		if e.Caller != "" {
			nodeSet[e.Caller] = struct{}{}
		}
		if e.Target != "" {
			nodeSet[e.Target] = struct{}{}
		}
	}

	var svcByAlias map[string]*svcModel.Main
	if u.svcSvc != nil {
		svcs, _, err := u.svcSvc.List(ctx, &svcModel.ListReq{
			ListParams: commonModel.ListParams{
				PageSize: constant.MaxPageSize,
				Sort:     []string{"alias"},
			},
		})
		if err == nil && len(svcs) > 0 {
			svcByAlias = make(map[string]*svcModel.Main, len(svcs))
			for _, s := range svcs {
				svcByAlias[strings.ToLower(s.Alias)] = s
			}
		}
	}

	nodes := make([]promModel.Node, 0, len(nodeSet))
	for _, name := range slices.Sorted(maps.Keys(nodeSet)) {
		n := promModel.Node{Name: name}
		if s, ok := svcByAlias[strings.ToLower(name)]; ok {
			n.Title = s.Title
			n.Kind = s.Kind
			n.Registered = true
		}
		nodes = append(nodes, n)
	}
	topo.Nodes = nodes
}
