package db

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/rendau/mobone/v2"

	"github.com/rendau/spine/internal/domain/usr/model"
	repoModel "github.com/rendau/spine/internal/domain/usr/repo/db/model"
	"github.com/rendau/spine/internal/errs"
)

var allowedSortFields = map[string]string{
	"id":          "id",
	"created_at":  "created_at",
	"modified_at": "modified_at",
	"name":        "name",
	"username":    "username",
}

func (r *Repo) getConditions(pars *model.ListReq) (map[string]any, map[string][]any) {
	conditions := make(map[string]any, 4)
	conditionExps := make(map[string][]any, 2)

	if pars == nil {
		return conditions, conditionExps
	}

	if pars.Active != nil {
		conditions["active"] = *pars.Active
	}
	if pars.Search != nil && *pars.Search != "" {
		like := "%" + *pars.Search + "%"
		conditionExps["(username ILIKE ? OR name ILIKE ?)"] = []any{like, like}
	}
	if pars.IDs != nil {
		conditions["id"] = *pars.IDs
	}

	return conditions, conditionExps
}

func (r *Repo) GetByUsername(ctx context.Context, username string) (*model.Main, bool, error) {
	items := make([]*repoModel.Select, 0, 1)
	_, err := r.ModelStore.List(ctx, mobone.ListParams{
		Conditions: map[string]any{"username": username},
		PageSize:   1,
	}, func(add bool) mobone.ListModelI {
		it := &repoModel.Select{}
		if add {
			items = append(items, it)
		}
		return it
	})
	if err != nil {
		return nil, false, fmt.Errorf("ModelStore.List by username: %w", err)
	}
	if len(items) == 0 {
		return nil, false, nil
	}
	return repoModel.EncodeSelect(items[0], 0), true, nil
}

func (r *Repo) HasAny(ctx context.Context) (bool, error) {
	var exists bool
	err := r.Con.QueryRow(ctx, `select exists(select 1 from usr)`).Scan(&exists)
	if err != nil {
		return false, fmt.Errorf("query usr exists: %w", err)
	}
	return exists, nil
}

func (r *Repo) CreateFirstAdmin(ctx context.Context, obj *model.Edit) (int64, error) {
	tx, err := r.Con.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return 0, fmt.Errorf("BeginTx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if _, err = tx.Exec(ctx, `select pg_advisory_xact_lock(771101)`); err != nil {
		return 0, fmt.Errorf("advisory_lock: %w", err)
	}

	var exists bool
	if err = tx.QueryRow(ctx, `select exists(select 1 from usr)`).Scan(&exists); err != nil {
		return 0, fmt.Errorf("check usr exists in tx: %w", err)
	}
	if exists {
		return 0, errs.NotAuthorized
	}

	name := ""
	if obj.Name != nil {
		name = *obj.Name
	}
	username := ""
	if obj.Username != nil {
		username = *obj.Username
	}
	pwdHash := ""
	if obj.PasswordHash != nil {
		pwdHash = *obj.PasswordHash
	}

	var newId int64
	err = tx.QueryRow(
		ctx,
		`insert into usr (active, is_admin, name, username, password_hash) values (true, true, $1, $2, $3) returning id`,
		name, username, pwdHash,
	).Scan(&newId)
	if err != nil {
		return 0, mapPgErr(err, "insert first admin")
	}

	if err = tx.Commit(ctx); err != nil {
		return 0, fmt.Errorf("tx.Commit: %w", err)
	}
	return newId, nil
}

func mapPgErr(err error, prefix string) error {
	if pgErr, ok := errors.AsType[*pgconn.PgError](err); ok && pgErr.Code == "23505" {
		return errs.UsernameExists
	}
	return fmt.Errorf("%s: %w", prefix, err)
}
