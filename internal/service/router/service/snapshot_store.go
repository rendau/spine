package service

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"

	"github.com/rendau/spine/internal/constant"
	snapshotModel "github.com/rendau/spine/internal/domain/snapshot/model"
	localModel "github.com/rendau/spine/internal/service/router/service/model"
)

type compiledRoute struct {
	route     snapshotModel.ServiceRoute
	rrCounter atomic.Uint64
}

func (r *compiledRoute) selectPort(isGRPC bool) int32 {
	if isGRPC {
		if r.route.GrpcPort > 0 {
			return r.route.GrpcPort
		}
		return r.route.HttpPort
	}
	if r.route.HttpPort > 0 {
		return r.route.HttpPort
	}
	return r.route.GrpcPort
}

func (r *compiledRoute) fallbackHost() string {
	if r.route.Kind == constant.SvcKindExternal {
		return r.route.UpstreamHost
	}
	if r.route.K8sService != "" && r.route.K8sNamespace != "" {
		return r.route.K8sService + "." + r.route.K8sNamespace + ".svc.cluster.local"
	}
	return r.route.UpstreamHost
}

type compiledSnapshot struct {
	raw      *snapshotModel.Snapshot
	byAlias  map[string]*compiledRoute
	byK8sKey map[string]*compiledRoute // "namespace/service" -> route
}

func compileSnapshot(snap *snapshotModel.Snapshot) *compiledSnapshot {
	if snap == nil {
		snap = &snapshotModel.Snapshot{}
	}
	cs := &compiledSnapshot{
		raw:      snap,
		byAlias:  make(map[string]*compiledRoute, len(snap.Services)),
		byK8sKey: make(map[string]*compiledRoute, len(snap.Services)),
	}
	for _, svc := range snap.Services {
		alias := strings.ToLower(strings.TrimSpace(svc.Alias))
		if alias == "" || !svc.Enabled {
			continue
		}
		cr := &compiledRoute{route: svc}
		cs.byAlias[alias] = cr
		if svc.Kind == constant.SvcKindK8s && svc.K8sNamespace != "" && svc.K8sService != "" {
			key := strings.ToLower(svc.K8sNamespace + "/" + svc.K8sService)
			if _, exists := cs.byK8sKey[key]; !exists {
				cs.byK8sKey[key] = cr
			}
		}
	}
	return cs
}

func loadSnapshotFromDisk(cachePath string) (*snapshotModel.Snapshot, error) {
	if cachePath == "" {
		return nil, nil
	}
	data, err := os.ReadFile(cachePath)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil
		}
		return nil, fmt.Errorf("read snapshot cache %s: %w", cachePath, err)
	}
	var sf localModel.SnapshotFile
	if err = json.Unmarshal(data, &sf); err != nil {
		return nil, fmt.Errorf("unmarshal snapshot cache %s: %w", cachePath, err)
	}
	return localModel.DecodeSnapshotFile(&sf), nil
}

func saveSnapshotToDisk(cachePath string, snap *snapshotModel.Snapshot) error {
	if cachePath == "" || snap == nil {
		return nil
	}
	dir := filepath.Dir(cachePath)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("mkdir snapshot cache dir %s: %w", dir, err)
	}
	data, err := json.MarshalIndent(localModel.EncodeSnapshotFile(snap), "", "  ")
	if err != nil {
		return fmt.Errorf("marshal snapshot cache: %w", err)
	}
	tmpPath := fmt.Sprintf("%s.tmp.%d", cachePath, os.Getpid())
	if err = os.WriteFile(tmpPath, data, 0o600); err != nil {
		return fmt.Errorf("write snapshot tmp %s: %w", tmpPath, err)
	}
	if err = os.Rename(tmpPath, cachePath); err != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("rename snapshot cache %s: %w", cachePath, err)
	}
	return nil
}

func (s *Service) ApplySnapshot(snap *snapshotModel.Snapshot, persist bool) error {
	if snap == nil {
		return nil
	}
	cs := compileSnapshot(snap)
	s.snapshot.Store(cs)
	if snap.Version > 0 {
		s.hasInitialConfig.Store(true)
	}
	s.lastApplyUnix.Store(s.nowFn().UnixNano())
	s.metrics.snapshotVersion.Set(float64(snap.Version))

	if persist && s.cfg.SnapshotCachePath != "" {
		if err := saveSnapshotToDisk(s.cfg.SnapshotCachePath, snap); err != nil {
			// Может быть read-only ConfigMap volume — снапшот в памяти уже применён.
			slog.Warn("failed to persist snapshot cache to disk", "path", s.cfg.SnapshotCachePath, "error", err)
		}
	}
	return nil
}

func (s *Service) CurrentSnapshot() *snapshotModel.Snapshot {
	cs := s.snapshot.Load()
	if cs == nil {
		return nil
	}
	return cs.raw
}
