# spine

Внутренняя ESB-шина для межсервисного (`east-west`) взаимодействия и интеграций в Kubernetes (`ruto` остаётся на периметре для внешнего трафика).

- [Стратегия и целевая архитектура](docs/strategy.md)
- [План реализации Этапа 1 (Sync Router & Core)](docs/stage-1-plan.md)

## Тестовый стенд

- **Локальный wildcard DNS (macOS):** зона `*.dev.local` (в т.ч. `*.spine.dev.local`) через `/etc/resolver/dev.local` + `dnsmasq` уже резолвится на хосте в `127.0.0.1` — можно использовать `SPINE_DOMAIN=spine.dev.local` для локального запуска и тестов с хоста (на свободном порту, не пересекаясь с локальным прокси на `80`/`443`).
- **Локальный Kubernetes:** в **Docker Desktop** на ноутбуке настроен локальный кластер Kubernetes (контекст `docker-desktop`). Его можно использовать для интеграционного тестирования k8s-дискавери (`Pods`, `EndpointSlices`, `Services`), правил CoreDNS (для трафика внутри подов зона добавляется в `kube-system/coredns`) и сценариев Zero-Downtime.
- **Тестовая БД:** одноразовый контейнер `postgres:17` в Docker.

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
