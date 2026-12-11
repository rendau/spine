package service

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/samber/lo"

	"github.com/rendau/spine/internal/constant"
	commonModel "github.com/rendau/spine/internal/domain/common/model"
	snapshotModel "github.com/rendau/spine/internal/domain/snapshot/model"
	svcModel "github.com/rendau/spine/internal/domain/svc/model"
	snapshotFacade "github.com/rendau/spine/internal/service/snapshot"
)

type Service struct {
	svcDom svcDomainI

	current atomic.Pointer[snapshotModel.Snapshot]

	subMu  sync.Mutex
	nextID uint64
	subs   map[uint64]chan snapshotFacade.Notification
}

func New(svcDom svcDomainI) *Service {
	return &Service{
		svcDom: svcDom,
		subs:   make(map[uint64]chan snapshotFacade.Notification),
	}
}

func (s *Service) Current(ctx context.Context) (*snapshotModel.Snapshot, error) {
	if cur := s.current.Load(); cur != nil {
		return cur, nil
	}
	return s.Rebuild(ctx)
}

func (s *Service) Rebuild(ctx context.Context) (*snapshotModel.Snapshot, error) {
	items, _, err := s.svcDom.List(ctx, &svcModel.ListReq{
		ListParams: commonModel.ListParams{
			Sort: []string{"alias"},
		},
	})
	if err != nil {
		return nil, fmt.Errorf("svcDom.List: %w", err)
	}

	ver, err := s.svcDom.GetSnapshotVersion(ctx)
	if err != nil {
		return nil, fmt.Errorf("svcDom.GetSnapshotVersion: %w", err)
	}

	routes := lo.Map(items, func(v *svcModel.Main, _ int) snapshotModel.ServiceRoute {
		return snapshotModel.ServiceRoute{
			Id:           v.Id,
			Alias:        v.Alias,
			Kind:         v.Kind,
			K8sNamespace: v.K8sNamespace,
			K8sService:   v.K8sService,
			UpstreamHost: v.UpstreamHost,
			HttpPort:     v.HttpPort,
			GrpcPort:     v.GrpcPort,
			TlsEnabled:   v.TlsEnabled,
			Enabled:      v.Enabled,
		}
	})

	slices.SortFunc(routes, func(a, b snapshotModel.ServiceRoute) int {
		return cmp.Compare(a.Alias, b.Alias)
	})

	hash := computeRoutesHash(routes)
	snap := &snapshotModel.Snapshot{
		Version:     ver,
		Hash:        hash,
		GeneratedAt: time.Now(),
		Services:    routes,
	}

	s.current.Store(snap)
	s.broadcast(snapshotFacade.Notification{
		Type:    constant.RouterNotifyCheckVersion,
		Version: snap.Version,
		Hash:    snap.Hash,
	})

	return snap, nil
}

func (s *Service) Subscribe() (<-chan snapshotFacade.Notification, func()) {
	ch := make(chan snapshotFacade.Notification, 4)

	s.subMu.Lock()
	s.nextID++
	id := s.nextID
	s.subs[id] = ch
	s.subMu.Unlock()

	if cur := s.current.Load(); cur != nil {
		ch <- snapshotFacade.Notification{
			Type:    constant.RouterNotifyCheckVersion,
			Version: cur.Version,
			Hash:    cur.Hash,
		}
	}

	unsub := func() {
		s.subMu.Lock()
		if existing, ok := s.subs[id]; ok {
			delete(s.subs, id)
			close(existing)
		}
		s.subMu.Unlock()
	}
	return ch, unsub
}

func (s *Service) broadcast(n snapshotFacade.Notification) {
	s.subMu.Lock()
	defer s.subMu.Unlock()

	for _, ch := range s.subs {
		select {
		case ch <- n:
		default:
			// Заменяем устаревшее непрочитанное уведомление свежим
			select {
			case <-ch:
			default:
			}
			select {
			case ch <- n:
			default:
			}
		}
	}
}

func computeRoutesHash(routes []snapshotModel.ServiceRoute) string {
	h := sha256.New()
	for _, r := range routes {
		_, _ = fmt.Fprintf(
			h,
			"%d|%s|%s|%s|%s|%s|%d|%d|%t|%t\n",
			r.Id, r.Alias, r.Kind, r.K8sNamespace, r.K8sService, r.UpstreamHost,
			r.HttpPort, r.GrpcPort, r.TlsEnabled, r.Enabled,
		)
	}
	sum := h.Sum(nil)
	return hex.EncodeToString(sum[:8])
}
