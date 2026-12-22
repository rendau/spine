package mcp

import (
	"cmp"
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/samber/lo"

	"github.com/rendau/spine/internal/constant"
	commonModel "github.com/rendau/spine/internal/domain/common/model"
	routerModel "github.com/rendau/spine/internal/domain/routerstate/model"
	svcModel "github.com/rendau/spine/internal/domain/svc/model"
	k8sModel "github.com/rendau/spine/internal/service/k8s/model"
	promModel "github.com/rendau/spine/internal/service/prometheus/model"
	usecaseK8ssvc "github.com/rendau/spine/internal/usecase/k8ssvc"
)

func (s *sessionServer) registerTools(srv *mcpsdk.Server) {
	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        "list_svcs",
		Description: "List registered routes/services in spine with their targets, ports, status, and ready-to-use client addresses (spine_http_url and spine_grpc_addr).",
	}, s.listSvcs)

	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        "get_svc",
		Description: "Get a registered service in spine by its numeric id or alias.",
	}, s.getSvc)

	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        "list_k8s_svcs",
		Description: "Discover live Kubernetes Services in the cluster with their ports, suggested alias/ports, and whether each service is already registered in spine.",
	}, s.listK8sSvcs)

	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        "create_svc",
		Description: "Register a new service route in spine and immediately publish a new Snapshot to all spine-router pods. For kind='k8s' (default), k8s_namespace defaults to 'default', and if http_port and grpc_port are omitted (0), they are inferred from the live Kubernetes Service when available.",
	}, s.createSvc)

	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        "create_svc_batch",
		Description: "Register multiple service routes in spine in one call (idempotent: existing aliases are reported as skipped without failing the rest).",
	}, s.createSvcBatch)

	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        "update_svc",
		Description: "Update an existing service route in spine (identified by numeric id or current alias) and immediately publish a new Snapshot. Only provided fields are modified.",
	}, s.updateSvc)

	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        "delete_svc",
		Description: "Delete a service route from spine (by numeric id or alias) and immediately publish a new Snapshot.",
	}, s.deleteSvc)

	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        "get_status",
		Description: "Get current Snapshot version/hash, spine_domain, and live status of all connected spine-router data-plane pods.",
	}, s.getStatus)

	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        "get_topology",
		Description: "Get live caller -> target traffic graph and summary metrics from Prometheus (RPS, error rate, p50/p95/p99 upstream latency, and router proxy overhead).",
	}, s.getTopology)

	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        "get_traffic_series",
		Description: "Get RPS and latency time series from Prometheus, optionally filtered by caller and/or target service alias.",
	}, s.getTrafficSeries)
}

// ── Services (svc) ──────────────────────────────────────

type SvcOut struct {
	Id            int64  `json:"id"`
	Alias         string `json:"alias"`
	Title         string `json:"title"`
	Description   string `json:"description,omitempty"`
	Kind          string `json:"kind"`
	K8sNamespace  string `json:"k8s_namespace,omitempty"`
	K8sService    string `json:"k8s_service,omitempty"`
	UpstreamHost  string `json:"upstream_host,omitempty"`
	HttpPort      int32  `json:"http_port,omitempty"`
	GrpcPort      int32  `json:"grpc_port,omitempty"`
	TlsEnabled    bool   `json:"tls_enabled,omitempty"`
	Enabled       bool   `json:"enabled"`
	SpineHttpUrl  string `json:"spine_http_url,omitempty"`
	SpineGrpcAddr string `json:"spine_grpc_addr,omitempty"`
	CreatedAt     string `json:"created_at"`
	ModifiedAt    string `json:"modified_at"`
}

func encodeSvcOut(v *svcModel.Main, domain string) SvcOut {
	out := SvcOut{
		Id:           v.Id,
		Alias:        v.Alias,
		Title:        v.Title,
		Description:  v.Description,
		Kind:         v.Kind,
		K8sNamespace: v.K8sNamespace,
		K8sService:   v.K8sService,
		UpstreamHost: v.UpstreamHost,
		HttpPort:     v.HttpPort,
		GrpcPort:     v.GrpcPort,
		TlsEnabled:   v.TlsEnabled,
		Enabled:      v.Enabled,
		CreatedAt:    v.CreatedAt.Format(time.RFC3339),
		ModifiedAt:   v.ModifiedAt.Format(time.RFC3339),
	}
	if v.HttpPort > 0 {
		out.SpineHttpUrl = fmt.Sprintf("http://%s.%s", v.Alias, domain)
	}
	if v.GrpcPort > 0 {
		out.SpineGrpcAddr = fmt.Sprintf("%s.%s:5050", v.Alias, domain)
	}
	return out
}

type ListSvcsIn struct {
	Search  string `json:"search,omitempty" jsonschema:"substring filter across alias, title, k8s_service, upstream_host"`
	Kind    string `json:"kind,omitempty" jsonschema:"filter by kind: k8s | external"`
	Enabled *bool  `json:"enabled,omitempty" jsonschema:"filter by enabled state"`
}

type ListSvcsOut struct {
	SpineDomain string   `json:"spine_domain"`
	TotalCount  int64    `json:"total_count"`
	Services    []SvcOut `json:"services"`
}

func (s *sessionServer) listSvcs(ctx context.Context, req *mcpsdk.CallToolRequest, in ListSvcsIn) (*mcpsdk.CallToolResult, ListSvcsOut, error) {
	ctx, err := s.toolCtx(ctx, req)
	if err != nil {
		return nil, ListSvcsOut{}, err
	}

	listReq := &svcModel.ListReq{
		ListParams: commonModel.ListParams{
			Page:           0,
			PageSize:       constant.MaxPageSize,
			WithTotalCount: true,
			Sort:           []string{"alias"},
		},
		Enabled: in.Enabled,
	}
	if q := strings.TrimSpace(in.Search); q != "" {
		listReq.Search = &q
	}
	if k := strings.TrimSpace(in.Kind); k != "" {
		listReq.Kind = &k
	}

	items, total, err := s.h.svcUc.List(ctx, listReq)
	if err != nil {
		return nil, ListSvcsOut{}, toolErr(err)
	}

	domain := s.h.svcUc.SpineDomain()
	return nil, ListSvcsOut{
		SpineDomain: domain,
		TotalCount:  total,
		Services: lo.Map(items, func(v *svcModel.Main, _ int) SvcOut {
			return encodeSvcOut(v, domain)
		}),
	}, nil
}

type GetSvcIn struct {
	Svc string `json:"svc" jsonschema:"service numeric id or exact alias"`
}

func (s *sessionServer) getSvc(ctx context.Context, req *mcpsdk.CallToolRequest, in GetSvcIn) (*mcpsdk.CallToolResult, SvcOut, error) {
	ctx, err := s.toolCtx(ctx, req)
	if err != nil {
		return nil, SvcOut{}, err
	}

	item, err := s.resolveSvc(ctx, in.Svc)
	if err != nil {
		return nil, SvcOut{}, toolErr(err)
	}

	return nil, encodeSvcOut(item, s.h.svcUc.SpineDomain()), nil
}

func (s *sessionServer) resolveSvc(ctx context.Context, ref string) (*svcModel.Main, error) {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return nil, fmt.Errorf("svc (id or alias) is required")
	}

	if id, err := strconv.ParseInt(ref, 10, 64); err == nil && id > 0 {
		item, getErr := s.h.svcUc.Get(ctx, id)
		if getErr == nil {
			return item, nil
		}
	}

	low := strings.ToLower(ref)
	items, _, err := s.h.svcUc.List(ctx, &svcModel.ListReq{
		ListParams: commonModel.ListParams{PageSize: constant.MaxPageSize},
		Search:     &low,
	})
	if err != nil {
		return nil, err
	}
	for _, it := range items {
		if strings.EqualFold(it.Alias, low) {
			return it, nil
		}
	}

	return nil, fmt.Errorf("service %q not found in spine", ref)
}

type CreateSvcIn struct {
	Alias        string `json:"alias" jsonschema:"subdomain alias in spine (e.g. 'notifire' -> notifire.spine.internal)"`
	Title        string `json:"title,omitempty" jsonschema:"human-readable title (defaults to alias)"`
	Description  string `json:"description,omitempty" jsonschema:"optional description"`
	Kind         string `json:"kind,omitempty" jsonschema:"'k8s' (default) or 'external'"`
	K8sNamespace string `json:"k8s_namespace,omitempty" jsonschema:"Kubernetes namespace for kind='k8s' (defaults to 'default')"`
	K8sService   string `json:"k8s_service,omitempty" jsonschema:"Kubernetes Service name for kind='k8s' (defaults to alias)"`
	UpstreamHost string `json:"upstream_host,omitempty" jsonschema:"host or host:port for kind='external'"`
	HttpPort     int32  `json:"http_port,omitempty" jsonschema:"target HTTP port (0 = none; for kind='k8s' inferred from k8s Service if both ports are 0)"`
	GrpcPort     int32  `json:"grpc_port,omitempty" jsonschema:"target gRPC port (0 = none; for kind='k8s' inferred from k8s Service if both ports are 0)"`
	TlsEnabled   bool   `json:"tls_enabled,omitempty" jsonschema:"use HTTPS/TLS to upstream (typically for external services)"`
	Enabled      *bool  `json:"enabled,omitempty" jsonschema:"whether the route is active (default true)"`
}

type MutateSvcOut struct {
	SnapshotVersion int64  `json:"snapshot_version"`
	Service         SvcOut `json:"service"`
}

func (s *sessionServer) prepareCreateEdit(ctx context.Context, in CreateSvcIn, k8sLookup map[string]usecaseK8ssvc.DiscoveredService) *svcModel.Edit {
	kind := strings.ToLower(strings.TrimSpace(cmp.Or(in.Kind, constant.SvcKindK8s)))
	alias := strings.ToLower(strings.TrimSpace(in.Alias))
	ns := strings.TrimSpace(in.K8sNamespace)
	k8sSvc := strings.TrimSpace(in.K8sService)
	httpPort := in.HttpPort
	grpcPort := in.GrpcPort

	if kind == constant.SvcKindK8s {
		if ns == "" {
			ns = "default"
		}
		if k8sSvc == "" {
			k8sSvc = alias
		}
		if httpPort == 0 && grpcPort == 0 && k8sLookup != nil {
			if disc, ok := k8sLookup[strings.ToLower(ns+"/"+k8sSvc)]; ok {
				httpPort = disc.SuggestedHttpPort
				grpcPort = disc.SuggestedGrpcPort
			}
		}
	}

	enabled := true
	if in.Enabled != nil {
		enabled = *in.Enabled
	}

	return &svcModel.Edit{
		Alias:        &alias,
		Title:        new(strings.TrimSpace(in.Title)),
		Description:  new(strings.TrimSpace(in.Description)),
		Kind:         &kind,
		K8sNamespace: &ns,
		K8sService:   &k8sSvc,
		UpstreamHost: new(strings.TrimSpace(in.UpstreamHost)),
		HttpPort:     &httpPort,
		GrpcPort:     &grpcPort,
		TlsEnabled:   new(in.TlsEnabled),
		Enabled:      &enabled,
	}
}

func (s *sessionServer) loadK8sLookup(ctx context.Context) map[string]usecaseK8ssvc.DiscoveredService {
	avail, list, err := s.h.k8sSvcUc.List(ctx, "", "")
	if err != nil || !avail {
		return nil
	}
	m := make(map[string]usecaseK8ssvc.DiscoveredService, len(list))
	for _, it := range list {
		m[strings.ToLower(it.Namespace+"/"+it.Name)] = it
	}
	return m
}

func (s *sessionServer) createSvc(ctx context.Context, req *mcpsdk.CallToolRequest, in CreateSvcIn) (*mcpsdk.CallToolResult, MutateSvcOut, error) {
	ctx, err := s.toolCtx(ctx, req)
	if err != nil {
		return nil, MutateSvcOut{}, err
	}

	var k8sLookup map[string]usecaseK8ssvc.DiscoveredService
	if in.HttpPort == 0 && in.GrpcPort == 0 && strings.ToLower(strings.TrimSpace(cmp.Or(in.Kind, constant.SvcKindK8s))) == constant.SvcKindK8s {
		k8sLookup = s.loadK8sLookup(ctx)
	}

	edit := s.prepareCreateEdit(ctx, in, k8sLookup)
	newId, err := s.h.svcUc.Create(ctx, edit)
	if err != nil {
		return nil, MutateSvcOut{}, toolErr(err)
	}

	created, err := s.h.svcUc.Get(ctx, newId)
	if err != nil {
		return nil, MutateSvcOut{}, toolErr(err)
	}

	var snapVer int64
	if snap, snapErr := s.h.snapshotUc.Get(ctx); snapErr == nil && snap != nil {
		snapVer = snap.Version
	}

	return nil, MutateSvcOut{
		SnapshotVersion: snapVer,
		Service:         encodeSvcOut(created, s.h.svcUc.SpineDomain()),
	}, nil
}

type CreateSvcBatchIn struct {
	Services []CreateSvcIn `json:"services" jsonschema:"list of services to register in spine"`
}

type BatchItemOut struct {
	Alias   string  `json:"alias"`
	Created bool    `json:"created"`
	Skipped bool    `json:"skipped,omitempty"`
	Error   string  `json:"error,omitempty"`
	Service *SvcOut `json:"service,omitempty"`
}

type CreateSvcBatchOut struct {
	SnapshotVersion int64          `json:"snapshot_version"`
	CreatedCount    int            `json:"created_count"`
	SkippedCount    int            `json:"skipped_count"`
	FailedCount     int            `json:"failed_count"`
	Results         []BatchItemOut `json:"results"`
}

func (s *sessionServer) createSvcBatch(ctx context.Context, req *mcpsdk.CallToolRequest, in CreateSvcBatchIn) (*mcpsdk.CallToolResult, CreateSvcBatchOut, error) {
	ctx, err := s.toolCtx(ctx, req)
	if err != nil {
		return nil, CreateSvcBatchOut{}, err
	}
	if len(in.Services) == 0 {
		return nil, CreateSvcBatchOut{}, fmt.Errorf("services list must not be empty")
	}

	existing, _, err := s.h.svcUc.List(ctx, &svcModel.ListReq{
		ListParams: commonModel.ListParams{PageSize: constant.MaxPageSize},
	})
	if err != nil {
		return nil, CreateSvcBatchOut{}, toolErr(err)
	}
	existingByAlias := make(map[string]*svcModel.Main, len(existing))
	for _, it := range existing {
		existingByAlias[strings.ToLower(it.Alias)] = it
	}

	k8sLookup := s.loadK8sLookup(ctx)
	domain := s.h.svcUc.SpineDomain()

	out := CreateSvcBatchOut{
		Results: make([]BatchItemOut, 0, len(in.Services)),
	}

	for _, item := range in.Services {
		alias := strings.ToLower(strings.TrimSpace(item.Alias))
		if cur, exists := existingByAlias[alias]; exists && alias != "" {
			encoded := encodeSvcOut(cur, domain)
			out.SkippedCount++
			out.Results = append(out.Results, BatchItemOut{
				Alias:   alias,
				Skipped: true,
				Service: &encoded,
			})
			continue
		}

		edit := s.prepareCreateEdit(ctx, item, k8sLookup)
		newId, createErr := s.h.svcUc.Create(ctx, edit)
		if createErr != nil {
			out.FailedCount++
			out.Results = append(out.Results, BatchItemOut{
				Alias: alias,
				Error: toolErr(createErr).Error(),
			})
			continue
		}

		created, getErr := s.h.svcUc.Get(ctx, newId)
		if getErr != nil {
			out.FailedCount++
			out.Results = append(out.Results, BatchItemOut{
				Alias: alias,
				Error: toolErr(getErr).Error(),
			})
			continue
		}

		existingByAlias[strings.ToLower(created.Alias)] = created
		encoded := encodeSvcOut(created, domain)
		out.CreatedCount++
		out.Results = append(out.Results, BatchItemOut{
			Alias:   created.Alias,
			Created: true,
			Service: &encoded,
		})
	}

	if snap, snapErr := s.h.snapshotUc.Get(ctx); snapErr == nil && snap != nil {
		out.SnapshotVersion = snap.Version
	}

	return nil, out, nil
}

type UpdateSvcIn struct {
	Svc          string  `json:"svc" jsonschema:"service numeric id or current alias"`
	Alias        *string `json:"alias,omitempty" jsonschema:"new subdomain alias"`
	Title        *string `json:"title,omitempty" jsonschema:"new human-readable title"`
	Description  *string `json:"description,omitempty" jsonschema:"new description"`
	Kind         *string `json:"kind,omitempty" jsonschema:"'k8s' or 'external'"`
	K8sNamespace *string `json:"k8s_namespace,omitempty" jsonschema:"Kubernetes namespace"`
	K8sService   *string `json:"k8s_service,omitempty" jsonschema:"Kubernetes Service name"`
	UpstreamHost *string `json:"upstream_host,omitempty" jsonschema:"external upstream host"`
	HttpPort     *int32  `json:"http_port,omitempty" jsonschema:"target HTTP port (0 to disable HTTP)"`
	GrpcPort     *int32  `json:"grpc_port,omitempty" jsonschema:"target gRPC port (0 to disable gRPC)"`
	TlsEnabled   *bool   `json:"tls_enabled,omitempty" jsonschema:"use HTTPS/TLS to upstream"`
	Enabled      *bool   `json:"enabled,omitempty" jsonschema:"enable or disable the route"`
}

func (s *sessionServer) updateSvc(ctx context.Context, req *mcpsdk.CallToolRequest, in UpdateSvcIn) (*mcpsdk.CallToolResult, MutateSvcOut, error) {
	ctx, err := s.toolCtx(ctx, req)
	if err != nil {
		return nil, MutateSvcOut{}, err
	}

	target, err := s.resolveSvc(ctx, in.Svc)
	if err != nil {
		return nil, MutateSvcOut{}, toolErr(err)
	}

	edit := &svcModel.Edit{
		Alias:        in.Alias,
		Title:        in.Title,
		Description:  in.Description,
		Kind:         in.Kind,
		K8sNamespace: in.K8sNamespace,
		K8sService:   in.K8sService,
		UpstreamHost: in.UpstreamHost,
		HttpPort:     in.HttpPort,
		GrpcPort:     in.GrpcPort,
		TlsEnabled:   in.TlsEnabled,
		Enabled:      in.Enabled,
	}

	if err = s.h.svcUc.Update(ctx, target.Id, edit); err != nil {
		return nil, MutateSvcOut{}, toolErr(err)
	}

	updated, err := s.h.svcUc.Get(ctx, target.Id)
	if err != nil {
		return nil, MutateSvcOut{}, toolErr(err)
	}

	var snapVer int64
	if snap, snapErr := s.h.snapshotUc.Get(ctx); snapErr == nil && snap != nil {
		snapVer = snap.Version
	}

	return nil, MutateSvcOut{
		SnapshotVersion: snapVer,
		Service:         encodeSvcOut(updated, s.h.svcUc.SpineDomain()),
	}, nil
}

type DeleteSvcIn struct {
	Svc string `json:"svc" jsonschema:"service numeric id or alias to delete"`
}

type DeleteSvcOut struct {
	DeletedId       int64  `json:"deleted_id"`
	DeletedAlias    string `json:"deleted_alias"`
	SnapshotVersion int64  `json:"snapshot_version"`
}

func (s *sessionServer) deleteSvc(ctx context.Context, req *mcpsdk.CallToolRequest, in DeleteSvcIn) (*mcpsdk.CallToolResult, DeleteSvcOut, error) {
	ctx, err := s.toolCtx(ctx, req)
	if err != nil {
		return nil, DeleteSvcOut{}, err
	}

	target, err := s.resolveSvc(ctx, in.Svc)
	if err != nil {
		return nil, DeleteSvcOut{}, toolErr(err)
	}

	if err = s.h.svcUc.Delete(ctx, target.Id); err != nil {
		return nil, DeleteSvcOut{}, toolErr(err)
	}

	var snapVer int64
	if snap, snapErr := s.h.snapshotUc.Get(ctx); snapErr == nil && snap != nil {
		snapVer = snap.Version
	}

	return nil, DeleteSvcOut{
		DeletedId:       target.Id,
		DeletedAlias:    target.Alias,
		SnapshotVersion: snapVer,
	}, nil
}

// ── Kubernetes discovery ────────────────────────────────

type ListK8sSvcsIn struct {
	Search           string `json:"search,omitempty" jsonschema:"substring filter by namespace/name"`
	Namespace        string `json:"namespace,omitempty" jsonschema:"filter by exact Kubernetes namespace (e.g. 'default')"`
	UnregisteredOnly bool   `json:"unregistered_only,omitempty" jsonschema:"return only Kubernetes Services not yet registered in spine"`
}

type K8sPortOut struct {
	Name        string `json:"name,omitempty"`
	Port        int32  `json:"port"`
	Protocol    string `json:"protocol"`
	AppProtocol string `json:"app_protocol,omitempty"`
}

type K8sSvcOut struct {
	Namespace         string       `json:"namespace"`
	Name              string       `json:"name"`
	SuggestedAlias    string       `json:"suggested_alias"`
	SuggestedHttpPort int32        `json:"suggested_http_port,omitempty"`
	SuggestedGrpcPort int32        `json:"suggested_grpc_port,omitempty"`
	Ports             []K8sPortOut `json:"ports"`
	Registered        bool         `json:"registered"`
	RegisteredSvcId   int64        `json:"registered_svc_id,omitempty"`
	RegisteredAlias   string       `json:"registered_alias,omitempty"`
}

type ListK8sSvcsOut struct {
	K8sAvailable bool        `json:"k8s_available"`
	Services     []K8sSvcOut `json:"services"`
}

func (s *sessionServer) listK8sSvcs(ctx context.Context, req *mcpsdk.CallToolRequest, in ListK8sSvcsIn) (*mcpsdk.CallToolResult, ListK8sSvcsOut, error) {
	ctx, err := s.toolCtx(ctx, req)
	if err != nil {
		return nil, ListK8sSvcsOut{}, err
	}

	avail, items, err := s.h.k8sSvcUc.List(ctx, in.Search, in.Namespace)
	if err != nil {
		return nil, ListK8sSvcsOut{}, toolErr(err)
	}

	if in.UnregisteredOnly {
		items = lo.Filter(items, func(v usecaseK8ssvc.DiscoveredService, _ int) bool {
			return !v.Registered
		})
	}

	return nil, ListK8sSvcsOut{
		K8sAvailable: avail,
		Services: lo.Map(items, func(v usecaseK8ssvc.DiscoveredService, _ int) K8sSvcOut {
			return K8sSvcOut{
				Namespace:         v.Namespace,
				Name:              v.Name,
				SuggestedAlias:    v.SuggestedAlias,
				SuggestedHttpPort: v.SuggestedHttpPort,
				SuggestedGrpcPort: v.SuggestedGrpcPort,
				Ports: lo.Map(v.Ports, func(p k8sModel.ClusterServicePort, _ int) K8sPortOut {
					return K8sPortOut{
						Name:        p.Name,
						Port:        p.Port,
						Protocol:    p.Protocol,
						AppProtocol: p.AppProtocol,
					}
				}),
				Registered:      v.Registered,
				RegisteredSvcId: v.RegisteredSvcId,
				RegisteredAlias: v.RegisteredAlias,
			}
		}),
	}, nil
}

// ── Snapshot & Router pods status ───────────────────────

type EmptyIn struct{}

type RouterOut struct {
	RouterId         string `json:"router_id"`
	HostName         string `json:"host_name"`
	PodIp            string `json:"pod_ip"`
	Status           string `json:"status"`
	InSync           bool   `json:"in_sync"`
	SnapshotVersion  int64  `json:"snapshot_version"`
	SnapshotHash     string `json:"snapshot_hash"`
	K8sConnected     bool   `json:"k8s_connected"`
	Version          string `json:"version,omitempty"`
	LastError        string `json:"last_error,omitempty"`
	MemoryAllocBytes uint64 `json:"memory_alloc_bytes"`
	GoroutinesCount  uint32 `json:"goroutines_count"`
	StartedAt        string `json:"started_at,omitempty"`
	LastApplyAt      string `json:"last_apply_at,omitempty"`
	LastSeenAt       string `json:"last_seen_at,omitempty"`
}

type StatusOut struct {
	SpineDomain         string      `json:"spine_domain"`
	SnapshotVersion     int64       `json:"snapshot_version"`
	SnapshotHash        string      `json:"snapshot_hash"`
	SnapshotGeneratedAt string      `json:"snapshot_generated_at,omitempty"`
	ActiveServicesCount int         `json:"active_services_count"`
	ConnectedRouters    int         `json:"connected_routers"`
	InSyncRouters       int         `json:"in_sync_routers"`
	Routers             []RouterOut `json:"routers"`
}

func formatOptTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.Format(time.RFC3339)
}

func (s *sessionServer) getStatus(ctx context.Context, req *mcpsdk.CallToolRequest, _ EmptyIn) (*mcpsdk.CallToolResult, StatusOut, error) {
	ctx, err := s.toolCtx(ctx, req)
	if err != nil {
		return nil, StatusOut{}, err
	}

	snap, err := s.h.snapshotUc.Get(ctx)
	if err != nil {
		return nil, StatusOut{}, toolErr(err)
	}

	_, _, routers, err := s.h.routerUc.List(ctx)
	if err != nil {
		return nil, StatusOut{}, toolErr(err)
	}

	inSync := lo.CountBy(routers, func(r routerModel.RouterInstance) bool { return r.InSync })

	return nil, StatusOut{
		SpineDomain:         s.h.snapshotUc.SpineDomain(),
		SnapshotVersion:     snap.Version,
		SnapshotHash:        snap.Hash,
		SnapshotGeneratedAt: formatOptTime(snap.GeneratedAt),
		ActiveServicesCount: len(snap.Services),
		ConnectedRouters:    len(routers),
		InSyncRouters:       inSync,
		Routers: lo.Map(routers, func(r routerModel.RouterInstance, _ int) RouterOut {
			return RouterOut{
				RouterId:         r.RouterId,
				HostName:         r.HostName,
				PodIp:            r.PodIp,
				Status:           r.Status,
				InSync:           r.InSync,
				SnapshotVersion:  r.SnapshotVersion,
				SnapshotHash:     r.SnapshotHash,
				K8sConnected:     r.K8sConnected,
				Version:          r.Version,
				LastError:        r.LastError,
				MemoryAllocBytes: r.MemoryAllocBytes,
				GoroutinesCount:  r.GoroutinesCount,
				StartedAt:        formatOptTime(r.StartedAt),
				LastApplyAt:      formatOptTime(r.LastApplyAt),
				LastSeenAt:       formatOptTime(r.LastSeenAt),
			}
		}),
	}, nil
}

// ── Monitoring / Prometheus ─────────────────────────────

type TopologyIn struct {
	Window      string `json:"window,omitempty" jsonschema:"time window: '5m' | '15m' (default) | '1h' | '24h'"`
	LatencyMode string `json:"latency_mode,omitempty" jsonschema:"latency metric: 'ttfb' (default, pure time-to-first-byte) | 'total' (full response including body download)"`
}

type TopologySummaryOut struct {
	TotalRps       float64 `json:"total_rps"`
	ErrorRps       float64 `json:"error_rps"`
	ErrorRate      float64 `json:"error_rate"`
	P50UpstreamMs  float64 `json:"p50_upstream_ms"`
	P95UpstreamMs  float64 `json:"p95_upstream_ms"`
	P99UpstreamMs  float64 `json:"p99_upstream_ms"`
	P50OverheadMs  float64 `json:"p50_overhead_ms"`
	P95OverheadMs  float64 `json:"p95_overhead_ms"`
	P99OverheadMs  float64 `json:"p99_overhead_ms"`
	ActiveRequests float64 `json:"active_requests"`
}

type TopologyEdgeOut struct {
	Caller        string  `json:"caller"`
	Target        string  `json:"target"`
	Protocol      string  `json:"protocol"`
	Rps           float64 `json:"rps"`
	ErrorRps      float64 `json:"error_rps"`
	ErrorRate     float64 `json:"error_rate"`
	P50UpstreamMs float64 `json:"p50_upstream_ms"`
	P95UpstreamMs float64 `json:"p95_upstream_ms"`
	P99UpstreamMs float64 `json:"p99_upstream_ms"`
}

type TopologyOut struct {
	PrometheusConfigured bool               `json:"prometheus_configured"`
	PrometheusAvailable  bool               `json:"prometheus_available"`
	ErrorMessage         string             `json:"error_message,omitempty"`
	Window               string             `json:"window"`
	LatencyMode          string             `json:"latency_mode"`
	Summary              TopologySummaryOut `json:"summary"`
	Edges                []TopologyEdgeOut  `json:"edges"`
}

func (s *sessionServer) getTopology(ctx context.Context, req *mcpsdk.CallToolRequest, in TopologyIn) (*mcpsdk.CallToolResult, TopologyOut, error) {
	ctx, err := s.toolCtx(ctx, req)
	if err != nil {
		return nil, TopologyOut{}, err
	}

	win := cmp.Or(strings.TrimSpace(in.Window), "15m")
	res, err := s.h.monitoringUc.GetTopology(ctx, win, in.LatencyMode)
	if err != nil {
		return nil, TopologyOut{}, toolErr(err)
	}

	return nil, TopologyOut{
		PrometheusConfigured: res.Configured,
		PrometheusAvailable:  res.Available,
		ErrorMessage:         res.ErrorMessage,
		Window:               res.Window,
		LatencyMode:          res.LatencyMode,
		Summary: TopologySummaryOut{
			TotalRps:       res.Summary.TotalRPS,
			ErrorRps:       res.Summary.ErrorRPS,
			ErrorRate:      res.Summary.ErrorRate,
			P50UpstreamMs:  res.Summary.P50UpstreamMs,
			P95UpstreamMs:  res.Summary.P95UpstreamMs,
			P99UpstreamMs:  res.Summary.P99UpstreamMs,
			P50OverheadMs:  res.Summary.P50OverheadMs,
			P95OverheadMs:  res.Summary.P95OverheadMs,
			P99OverheadMs:  res.Summary.P99OverheadMs,
			ActiveRequests: res.Summary.ActiveRequests,
		},
		Edges: lo.Map(res.Edges, func(e promModel.Edge, _ int) TopologyEdgeOut {
			return TopologyEdgeOut{
				Caller:        e.Caller,
				Target:        e.Target,
				Protocol:      e.Protocol,
				Rps:           e.RPS,
				ErrorRps:      e.ErrorRPS,
				ErrorRate:     e.ErrorRate,
				P50UpstreamMs: e.P50UpstreamMs,
				P95UpstreamMs: e.P95UpstreamMs,
				P99UpstreamMs: e.P99UpstreamMs,
			}
		}),
	}, nil
}

type SeriesIn struct {
	Window      string `json:"window,omitempty" jsonschema:"time window: '5m' | '15m' (default) | '1h' | '24h'"`
	LatencyMode string `json:"latency_mode,omitempty" jsonschema:"latency metric: 'ttfb' (default, pure time-to-first-byte) | 'total' (full response including body download)"`
	Caller      string `json:"caller,omitempty" jsonschema:"optional caller pod/service filter"`
	Target      string `json:"target,omitempty" jsonschema:"optional target service alias filter"`
	Protocol    string `json:"protocol,omitempty" jsonschema:"optional protocol filter: 'http' | 'grpc'"`
	Method      string `json:"method,omitempty" jsonschema:"optional normalized method/route filter"`
}

type RpsPointOut struct {
	Ts     string  `json:"ts"`
	OkRps  float64 `json:"ok_rps"`
	ErrRps float64 `json:"err_rps"`
}

type LatencyPointOut struct {
	Ts            string  `json:"ts"`
	P50UpstreamMs float64 `json:"p50_upstream_ms"`
	P95UpstreamMs float64 `json:"p95_upstream_ms"`
	P99UpstreamMs float64 `json:"p99_upstream_ms"`
	P95OverheadMs float64 `json:"p95_overhead_ms"`
}

type SeriesOut struct {
	PrometheusAvailable bool              `json:"prometheus_available"`
	RpsPoints           []RpsPointOut     `json:"rps_points"`
	LatencyPoints       []LatencyPointOut `json:"latency_points"`
}

func (s *sessionServer) getTrafficSeries(ctx context.Context, req *mcpsdk.CallToolRequest, in SeriesIn) (*mcpsdk.CallToolResult, SeriesOut, error) {
	ctx, err := s.toolCtx(ctx, req)
	if err != nil {
		return nil, SeriesOut{}, err
	}

	win := cmp.Or(strings.TrimSpace(in.Window), "15m")
	res, err := s.h.monitoringUc.GetSeries(ctx, promModel.SeriesFilter{
		Window:      win,
		LatencyMode: strings.TrimSpace(in.LatencyMode),
		Caller:      strings.TrimSpace(in.Caller),
		Target:      strings.TrimSpace(in.Target),
		Protocol:    strings.TrimSpace(in.Protocol),
		Method:      strings.TrimSpace(in.Method),
	})
	if err != nil {
		return nil, SeriesOut{}, toolErr(err)
	}

	return nil, SeriesOut{
		PrometheusAvailable: res.Available,
		RpsPoints: lo.Map(res.RPSPoints, func(p promModel.RPSPoint, _ int) RpsPointOut {
			return RpsPointOut{
				Ts:     time.Unix(p.TsUnix, 0).Format(time.RFC3339),
				OkRps:  p.OkRPS,
				ErrRps: p.ErrRPS,
			}
		}),
		LatencyPoints: lo.Map(res.LatencyPoints, func(p promModel.LatencyPoint, _ int) LatencyPointOut {
			return LatencyPointOut{
				Ts:            time.Unix(p.TsUnix, 0).Format(time.RFC3339),
				P50UpstreamMs: p.P50UpstreamMs,
				P95UpstreamMs: p.P95UpstreamMs,
				P99UpstreamMs: p.P99UpstreamMs,
				P95OverheadMs: p.P95OverheadMs,
			}
		}),
	}, nil
}
