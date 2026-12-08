# spine

Внутренняя ESB-шина для межсервисного (`east-west`) взаимодействия и интеграций в Kubernetes (`ruto` остаётся на периметре для внешнего трафика).

- [Стратегия и целевая архитектура](docs/strategy.md)

### DB dump:

```
pg_dump --no-owner -Fc -U postgres spine -f ./spine.custom
```

### DB restore:

```
dropdb -U postgres spine
createdb -U postgres spine
pg_restore --no-owner -d spine -U postgres ./spine.custom
```

### Install `migrate` command-tool:

https://github.com/golang-migrate/migrate/tree/master/cmd/migrate

### Create new migration:

```
migrate create -ext sql -dir migrations mg_name
```

### Apply migration:

```
migrate -path migrations -database "postgres://localhost:5432/db_name?sslmode=disable" up
```

### Proto generation:

```
make generate-proto
```

The proto toolchain lives in `bin/` (git-ignored) and is installed by `make proto-tools`, which
`generate-proto` runs first: `protoc` of the version pinned in the Makefile (`PROTOC_VERSION`) and
plugins of the versions from `go.mod`. Global `protoc` and plugins are not used. Installed versions:

```
make proto-tools-version
```
