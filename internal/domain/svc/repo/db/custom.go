package db

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/rendau/spine/internal/domain/svc/model"
	"github.com/rendau/spine/internal/errs"
)

var allowedSortFields = map[string]string{
	"id":            "id",
	"created_at":    "created_at",
	"modified_at":   "modified_at",
	"alias":         "alias",
	"title":         "title",
	"kind":          "kind",
	"k8s_namespace": "k8s_namespace",
	"k8s_service":   "k8s_service",
}

func (r *Repo) getConditions(pars *model.ListReq) (map[string]any, map[string][]any) {
	conditions := make(map[string]any, 4)
	conditionExps := make(map[string][]any, 2)

	if pars == nil {
		return conditions, conditionExps
	}

	if pars.Enabled != nil {
		conditions["enabled"] = *pars.Enabled
	}
	if pars.Kind != nil && *pars.Kind != "" {
		conditions["kind"] = *pars.Kind
	}
	if pars.Search != nil && *pars.Search != "" {
		like := "%" + *pars.Search + "%"
		conditionExps["(alias ILIKE ? OR title ILIKE ? OR k8s_service ILIKE ? OR k8s_namespace ILIKE ? OR upstream_host ILIKE ?)"] = []any{
			like, like, like, like, like,
		}
	}
	if pars.IDs != nil {
		conditions["id"] = *pars.IDs
	}

	return conditions, conditionExps
}

func (r *Repo) BumpSnapshotVersion(ctx context.Context) (int64, error) {
	var ver int64
	err := r.Con.QueryRow(
		ctx,
		`insert into snapshot_meta (id, version, modified_at)
		 values (1, 2, now())
		 on conflict (id) do update set version = snapshot_meta.version + 1, modified_at = now()
		 returning version`,
	).Scan(&ver)
	if err != nil {
		return 0, fmt.Errorf("bump snapshot_meta version: %w", err)
	}
	return ver, nil
}

func (r *Repo) GetSnapshotVersion(ctx context.Context) (int64, error) {
	var ver int64
	err := r.Con.QueryRow(ctx, `select version from snapshot_meta where id = 1`).Scan(&ver)
	if err != nil {
		return 1, fmt.Errorf("get snapshot_meta version: %w", err)
	}
	return ver, nil
}

func mapSvcPgErr(err error, prefix string) error {
	if pgErr, ok := errors.AsType[*pgconn.PgError](err); ok && pgErr.Code == "23505" {
		return errs.AliasExists
	}
	return fmt.Errorf("%s: %w", prefix, err)
}
