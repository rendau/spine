# spine

Внутренняя ESB-шина для межсервисного (`east-west`) взаимодействия и интеграций в Kubernetes (`ruto` остаётся на периметре для внешнего трафика).

- [Стратегия и целевая архитектура](docs/strategy.md)
- [План реализации Этапа 1 (Sync Router & Core)](docs/stage-1-plan.md)

## Тестовый стенд

- **Тестовая БД (Docker, одноразовый `postgres:17`):**
  ```bash
  docker run --rm -d --name spine-test-pg \
    -e POSTGRES_USER=spine -e POSTGRES_PASSWORD=spine -e POSTGRES_DB=spine \
    -p 55433:5432 postgres:17
  TEST_PG_DSN="postgres://spine:spine@localhost:55433/spine?sslmode=disable" go test -race ./...
  docker stop spine-test-pg
  ```
- **Локальный wildcard DNS (macOS):** зона `*.dev.local` (в т.ч. `*.spine.dev.local`) через `/etc/resolver/dev.local` + `dnsmasq` уже резолвится на хосте в `127.0.0.1` — можно использовать `SPINE_DOMAIN=spine.dev.local` для локального запуска и тестов с хоста (на свободном порту, не пересекаясь с локальным прокси на `80`/`443`).
- **Локальный Kubernetes (`docker-desktop`):**
  - Helm-чарт: `deploy/helm/spine`, конфигурация CoreDNS: `deploy/coredns/spine-zone.coredns`.
  - Автоматический сценарий деплоя и полевого теста Zero-Downtime в `docker-desktop`:
    ```bash
    ./deploy/testbed/run-k8s-zerodowntime.sh
    ```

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
