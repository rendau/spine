package service

import (
	"cmp"
	"slices"
	"sync"
	"time"

	"github.com/rendau/spine/internal/constant"
	routerModel "github.com/rendau/spine/internal/domain/routerstate/model"
)

const (
	onlineThreshold = 35 * time.Second
	evictThreshold  = 5 * time.Minute
)

type storedRouter struct {
	hb         routerModel.Heartbeat
	lastSeenAt time.Time
}

type Service struct {
	mu      sync.Mutex
	nowFn   func() time.Time
	routers map[string]storedRouter
}

func New() *Service {
	return &Service{
		nowFn:   time.Now,
		routers: make(map[string]storedRouter),
	}
}

func (s *Service) RecordHeartbeat(hb routerModel.Heartbeat) {
	if hb.RouterId == "" {
		return
	}
	now := s.nowFn()
	s.mu.Lock()
	defer s.mu.Unlock()

	s.routers[hb.RouterId] = storedRouter{
		hb:         hb,
		lastSeenAt: now,
	}
}

func (s *Service) List(currentSnapshotVer int64, currentSnapshotHash string) []routerModel.RouterInstance {
	now := s.nowFn()

	s.mu.Lock()
	out := make([]routerModel.RouterInstance, 0, len(s.routers))
	for id, item := range s.routers {
		age := now.Sub(item.lastSeenAt)
		if age > evictThreshold {
			delete(s.routers, id)
			continue
		}
		status := constant.RouterStatusOnline
		if age > onlineThreshold {
			status = constant.RouterStatusStale
		}
		inSync := status == constant.RouterStatusOnline &&
			item.hb.SnapshotVersion == currentSnapshotVer &&
			(currentSnapshotHash == "" || item.hb.SnapshotHash == currentSnapshotHash)

		out = append(out, routerModel.RouterInstance{
			Heartbeat:  item.hb,
			LastSeenAt: item.lastSeenAt,
			Status:     status,
			InSync:     inSync,
		})
	}
	s.mu.Unlock()

	slices.SortFunc(out, func(a, b routerModel.RouterInstance) int {
		return cmp.Compare(a.RouterId, b.RouterId)
	})
	return out
}
