package service

import (
	"context"
	"fmt"
	"time"

	"github.com/rendau/spine/internal/domain/svc/model"
	"github.com/rendau/spine/internal/errs"
)

type Service struct {
	repoDb RepoDbI
}

func New(repoDb RepoDbI) *Service {
	return &Service{repoDb: repoDb}
}

func (s *Service) List(ctx context.Context, pars *model.ListReq) ([]*model.Main, int64, error) {
	items, tCount, err := s.repoDb.List(ctx, pars)
	if err != nil {
		return nil, 0, fmt.Errorf("repoDb.List: %w", err)
	}
	return items, tCount, nil
}

func (s *Service) Get(ctx context.Context, id int64, errNE bool) (*model.Main, bool, error) {
	result, found, err := s.repoDb.Get(ctx, id)
	if err != nil {
		return nil, false, fmt.Errorf("repoDb.Get: %w", err)
	}
	if !found {
		if errNE {
			return nil, false, errs.ObjectNotFound
		}
		return nil, false, nil
	}
	return result, true, nil
}

func (s *Service) Create(ctx context.Context, obj *model.Edit) (int64, error) {
	obj.ModifiedAt = nil

	newId, err := s.repoDb.Create(ctx, obj)
	if err != nil {
		return 0, fmt.Errorf("repoDb.Create: %w", err)
	}
	if _, err = s.repoDb.BumpSnapshotVersion(ctx); err != nil {
		return 0, fmt.Errorf("repoDb.BumpSnapshotVersion: %w", err)
	}
	return newId, nil
}

func (s *Service) Update(ctx context.Context, id int64, obj *model.Edit) error {
	obj.ModifiedAt = new(time.Now())

	if err := s.repoDb.Update(ctx, id, obj); err != nil {
		return fmt.Errorf("repoDb.Update: %w", err)
	}
	if _, err := s.repoDb.BumpSnapshotVersion(ctx); err != nil {
		return fmt.Errorf("repoDb.BumpSnapshotVersion: %w", err)
	}
	return nil
}

func (s *Service) Delete(ctx context.Context, id int64) error {
	if err := s.repoDb.Delete(ctx, id); err != nil {
		return fmt.Errorf("repoDb.Delete: %w", err)
	}
	if _, err := s.repoDb.BumpSnapshotVersion(ctx); err != nil {
		return fmt.Errorf("repoDb.BumpSnapshotVersion: %w", err)
	}
	return nil
}

func (s *Service) GetSnapshotVersion(ctx context.Context) (int64, error) {
	ver, err := s.repoDb.GetSnapshotVersion(ctx)
	if err != nil {
		return 1, fmt.Errorf("repoDb.GetSnapshotVersion: %w", err)
	}
	return ver, nil
}
