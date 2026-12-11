package model

import (
	"time"

	domainModel "github.com/rendau/spine/internal/domain/usr/model"
)

type Upsert struct {
	PKId  int64
	NewId int64

	CreatedAt    *time.Time
	ModifiedAt   *time.Time
	Active       *bool
	IsAdmin      *bool
	Name         *string
	Username     *string
	PasswordHash *string
}

func (m *Upsert) CreateColumnMap() map[string]any {
	result := make(map[string]any, 7)
	if m.CreatedAt != nil {
		result["created_at"] = *m.CreatedAt
	}
	if m.ModifiedAt != nil {
		result["modified_at"] = *m.ModifiedAt
	}
	if m.Active != nil {
		result["active"] = *m.Active
	}
	if m.IsAdmin != nil {
		result["is_admin"] = *m.IsAdmin
	}
	if m.Name != nil {
		result["name"] = *m.Name
	}
	if m.Username != nil {
		result["username"] = *m.Username
	}
	if m.PasswordHash != nil {
		result["password_hash"] = *m.PasswordHash
	}
	return result
}

func (m *Upsert) UpdateColumnMap() map[string]any {
	return m.CreateColumnMap()
}

func (m *Upsert) PKColumnMap() map[string]any {
	return map[string]any{"id": m.PKId}
}

func (m *Upsert) ReturningColumnMap() map[string]any {
	return map[string]any{"id": &m.NewId}
}

func DecodeUpsert(v *domainModel.Edit) *Upsert {
	return &Upsert{
		CreatedAt:    v.CreatedAt,
		ModifiedAt:   v.ModifiedAt,
		Active:       v.Active,
		IsAdmin:      v.IsAdmin,
		Name:         v.Name,
		Username:     v.Username,
		PasswordHash: v.PasswordHash,
	}
}
