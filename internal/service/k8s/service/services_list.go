package service

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	k8sModel "github.com/rendau/spine/internal/service/k8s/model"
	localConstant "github.com/rendau/spine/internal/service/k8s/service/constant"
	localModel "github.com/rendau/spine/internal/service/k8s/service/model"
)

// servicesIndex хранит маппинг портов Service (servicePort -> portName) по ключу "namespace/service",
// чтобы корректно сопоставлять Service.spec.ports[].port (напр. 80) с EndpointSlice.ports[].port (напр. 8080) по имени порта.
type servicesIndex struct {
	mu    sync.Mutex
	byKey map[string]map[int32]string // "namespace/service" -> map[servicePort]portName
}

func newServicesIndex() *servicesIndex {
	return &servicesIndex{
		byKey: make(map[string]map[int32]string),
	}
}

func (idx *servicesIndex) Reset(items []localModel.ServiceItemRep) map[string]map[int32]string {
	idx.mu.Lock()
	defer idx.mu.Unlock()

	clear(idx.byKey)
	for i := range items {
		idx.upsertLocked(&items[i])
	}
	return idx.snapshotLocked()
}

func (idx *servicesIndex) Upsert(item *localModel.ServiceItemRep) map[string]map[int32]string {
	idx.mu.Lock()
	defer idx.mu.Unlock()

	idx.upsertLocked(item)
	return idx.snapshotLocked()
}

func (idx *servicesIndex) Delete(item *localModel.ServiceItemRep) map[string]map[int32]string {
	idx.mu.Lock()
	defer idx.mu.Unlock()

	if item != nil && item.Metadata.Namespace != "" && item.Metadata.Name != "" {
		delete(idx.byKey, strings.ToLower(item.Metadata.Namespace+"/"+item.Metadata.Name))
	}
	return idx.snapshotLocked()
}

func (idx *servicesIndex) upsertLocked(item *localModel.ServiceItemRep) {
	if item == nil || item.Metadata.Namespace == "" || item.Metadata.Name == "" {
		return
	}
	key := strings.ToLower(item.Metadata.Namespace + "/" + item.Metadata.Name)
	ports := make(map[int32]string, len(item.Spec.Ports))
	for _, p := range item.Spec.Ports {
		if p.Port <= 0 {
			continue
		}
		if p.Protocol != "" && !strings.EqualFold(p.Protocol, "TCP") {
			continue
		}
		ports[p.Port] = strings.ToLower(strings.TrimSpace(p.Name))
	}
	if len(ports) == 0 {
		delete(idx.byKey, key)
		return
	}
	idx.byKey[key] = ports
}

func (idx *servicesIndex) snapshotLocked() map[string]map[int32]string {
	out := make(map[string]map[int32]string, len(idx.byKey))
	for k, pm := range idx.byKey {
		cp := make(map[int32]string, len(pm))
		for p, n := range pm {
			cp[p] = n
		}
		out[k] = cp
	}
	return out
}

func (s *Service) watchServicesLoop(ctx context.Context) {
	backoff := time.Second
	for {
		if ctx.Err() != nil {
			return
		}
		var rep localModel.ServiceListRep
		if _, err := s.sendRequest(ctx, http.MethodGet, "/api/v1/services", nil, &rep); err != nil {
			if ctx.Err() != nil {
				return
			}
			slog.Debug("k8s list services for port index failed", "error", err)
			if !sleepWithCtx(ctx, backoff) {
				return
			}
			backoff = min(backoff*2, 15*time.Second)
			continue
		}

		backoff = time.Second
		snap := s.servicesIdx.Reset(rep.Items)
		s.servicePorts.Store(&snap)

		path := "/api/v1/services?watch=true&allowWatchBookmarks=true&timeoutSeconds=300"
		if rep.Metadata.ResourceVersion != "" {
			path += "&resourceVersion=" + rep.Metadata.ResourceVersion
		}
		body, err := s.openWatchStream(ctx, path)
		if err == nil {
			dec := json.NewDecoder(body)
			for dec.More() {
				var ev localModel.WatchEventRep
				if decErr := dec.Decode(&ev); decErr != nil {
					break
				}
				switch ev.Type {
				case "ADDED", "MODIFIED":
					var svc localModel.ServiceItemRep
					if json.Unmarshal(ev.Object, &svc) == nil {
						next := s.servicesIdx.Upsert(&svc)
						s.servicePorts.Store(&next)
					}
				case "DELETED":
					var svc localModel.ServiceItemRep
					if json.Unmarshal(ev.Object, &svc) == nil {
						next := s.servicesIdx.Delete(&svc)
						s.servicePorts.Store(&next)
					}
				case "ERROR":
					break
				}
			}
			_ = body.Close()
		}
		if !sleepWithCtx(ctx, 500*time.Millisecond) {
			return
		}
	}
}

func (s *Service) ListServices(ctx context.Context) ([]k8sModel.ClusterService, error) {
	if s.auth == nil {
		return nil, nil
	}

	var rep localModel.ServiceListRep
	if _, err := s.sendRequest(ctx, http.MethodGet, "/api/v1/services", nil, &rep); err != nil {
		return nil, fmt.Errorf("k8s list services: %w", err)
	}

	out := make([]k8sModel.ClusterService, 0, len(rep.Items))
	for _, item := range rep.Items {
		ns := item.Metadata.Namespace
		name := item.Metadata.Name
		if localConstant.IgnoredSystemNamespaces[ns] {
			continue
		}
		if ns == "default" && name == "kubernetes" {
			continue
		}
		if item.Spec.Type == "ExternalName" {
			continue
		}
		out = append(out, localModel.DecodeClusterService(item))
	}

	slices.SortFunc(out, func(a, b k8sModel.ClusterService) int {
		if c := cmp.Compare(a.Namespace, b.Namespace); c != 0 {
			return c
		}
		return cmp.Compare(a.Name, b.Name)
	})

	return out, nil
}
