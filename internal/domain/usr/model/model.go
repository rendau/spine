package model

import (
	"time"

	commonModel "github.com/rendau/spine/internal/domain/common/model"
)

type Main struct {
	Id           int64
	CreatedAt    time.Time
	ModifiedAt   time.Time
	Active       bool
	IsAdmin      bool
	Name         string
	Username     string
	PasswordHash string
}

type Edit struct {
	CreatedAt    *time.Time
	ModifiedAt   *time.Time
	Active       *bool
	IsAdmin      *bool
	Name         *string
	Username     *string
	Password     *string
	PasswordHash *string
}

type ListReq struct {
	commonModel.ListParams

	Active *bool
	Search *string
	IDs    *[]int64
}
