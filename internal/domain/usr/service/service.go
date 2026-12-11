package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"time"

	"golang.org/x/crypto/bcrypt"

	"github.com/rendau/spine/internal/domain/usr/model"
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

func (s *Service) HasAny(ctx context.Context) (bool, error) {
	has, err := s.repoDb.HasAny(ctx)
	if err != nil {
		return false, fmt.Errorf("repoDb.HasAny: %w", err)
	}
	return has, nil
}

func (s *Service) CreateFirstAdmin(ctx context.Context, obj *model.Edit) (int64, error) {
	if obj.Password != nil {
		hash, err := hashPassword(*obj.Password)
		if err != nil {
			return 0, fmt.Errorf("hashPassword: %w", err)
		}
		obj.PasswordHash = &hash
	}
	newId, err := s.repoDb.CreateFirstAdmin(ctx, obj)
	if err != nil {
		return 0, fmt.Errorf("repoDb.CreateFirstAdmin: %w", err)
	}
	return newId, nil
}

func (s *Service) Create(ctx context.Context, obj *model.Edit) (int64, error) {
	obj.ModifiedAt = nil
	if obj.Password != nil {
		hash, err := hashPassword(*obj.Password)
		if err != nil {
			return 0, fmt.Errorf("hashPassword: %w", err)
		}
		obj.PasswordHash = &hash
	}

	newId, err := s.repoDb.Create(ctx, obj)
	if err != nil {
		return 0, fmt.Errorf("repoDb.Create: %w", err)
	}
	return newId, nil
}

func (s *Service) Update(ctx context.Context, id int64, obj *model.Edit) error {
	obj.ModifiedAt = new(time.Now())
	if obj.Password != nil {
		hash, err := hashPassword(*obj.Password)
		if err != nil {
			return fmt.Errorf("hashPassword: %w", err)
		}
		obj.PasswordHash = &hash
	}

	if err := s.repoDb.Update(ctx, id, obj); err != nil {
		return fmt.Errorf("repoDb.Update: %w", err)
	}
	return nil
}

func (s *Service) Delete(ctx context.Context, id int64) error {
	if err := s.repoDb.Delete(ctx, id); err != nil {
		return fmt.Errorf("repoDb.Delete: %w", err)
	}
	return nil
}

func (s *Service) AuthByUsernamePassword(ctx context.Context, username, password string) (*model.Main, bool, error) {
	item, found, err := s.repoDb.GetByUsername(ctx, username)
	if err != nil {
		return nil, false, fmt.Errorf("repoDb.GetByUsername: %w", err)
	}
	if !found {
		return nil, false, nil
	}
	if !s.PasswordMatches(item, password) {
		return nil, false, nil
	}
	return item, true, nil
}

func (s *Service) PasswordMatches(item *model.Main, plainPassword string) bool {
	if item == nil || item.PasswordHash == "" || plainPassword == "" {
		return false
	}
	return bcrypt.CompareHashAndPassword([]byte(item.PasswordHash), []byte(plainPassword)) == nil
}

func (s *Service) PasswordVersion(item *model.Main) string {
	if item == nil || item.PasswordHash == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(item.PasswordHash))
	return hex.EncodeToString(sum[:8])
}

func hashPassword(plain string) (string, error) {
	b, err := bcrypt.GenerateFromPassword([]byte(plain), bcrypt.DefaultCost)
	if err != nil {
		return "", err
	}
	return string(b), nil
}
