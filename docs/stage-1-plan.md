# План реализации Этапа 1 — Синхронный роутер и наблюдаемость

> Детализация 1-го этапа из [стратегии развития Spine](strategy.md).
> Главный приоритет этапа: **Zero-code подключение существующих сервисов** (только через `env` + CoreDNS) и **максимальный Zero-Downtime** (шина не должна ухудшать связь или становиться точкой отказа).

---

## 1. Границы Этапа 1

### Что входит
1. **`spine-sync-router` (Data Plane)** — отдельный лёгкий процесс/Deployment без доступа к PostgreSQL:
   - единый потоковый `HTTP/1.1 + HTTP/2 (h2c)` прокси без чтения тел в память;
   - маршрутизация по домену из `Host` (HTTP) и `:authority` (gRPC) вида `<target>.<spine_domain>` (по умолчанию `*.spine.internal`) при поддержке wildcard-зоны в CoreDNS;
   - определение вызывающего сервиса (`caller`) по `Source Pod IP` через k8s `Watch Pods`;
   - `round-robin` балансировка HTTP и gRPC напрямую по `Ready` подам целевого сервиса через k8s `Watch EndpointSlices` + мгновенный TCP-connect failover и короткий карантин недоступных подов;
   - полная автономность от `spine-core` (lock-free `Snapshot` в памяти + локальный файловый/`ConfigMap` кэш для холодного старта при лежащем `spine-core`);
   - переносимость (vendor-agnostic): одинаково работает в управляемых облаках (Yandex Cloud и др.), bare-metal / `k3s`, локальном Kubernetes (`docker-desktop`) и вне k8s в обычном Docker (автоматический fallback на прямые `host:port`);
   - метрики Prometheus в разрезе `caller → target` (с разделением `upstream_duration` и `proxy_overhead`) и проброс заголовков трассировки (`uber-trace-id`, `traceparent`).
2. **`spine-core` + `web/` (Control Plane)** — процесс/Deployment управления с PostgreSQL:
   - реестр сервисов в БД, выбор сервиса при регистрации из живого списка k8s `Services` с автоподстановкой портов и готовой строкой адреса для `kusec` (+ ручной ввод для внешних хостов);
   - сборка версионированного `Snapshot`, push/pull доставка в поды роутера, приём `heartbeat` от подов роутера;
   - веб-админка (`web/`): реестр сервисов, статус подов роутера, живая таблица/карта вызовов `caller → target` и графики метрик из Prometheus.
3. **Инфраструктура и проверка Zero-Downtime:**
   - конфигурация wildcard-зоны CoreDNS (`spine.internal`);
   - Helm-чарт с двумя независимыми Deployment'ами (`spine-core` и `spine-sync-router`);
   - интеграционные и нагрузочные тесты Zero-Downtime (в том числе на локальном Kubernetes в Docker Desktop).

### Что сознательно НЕ входит в Этап 1 (отложено на Этап 2+)
- Клиентский пакет `spine-client` и токены сервисов `SPINE_TOKEN` (Этап 2).
- Блокирующие ACL (`403`) и rate-limits (`429`) — на 1-м этапе собираем реальную карту связей без риска отбить легитимный трафик.
- Автоматические ретраи уже отправленных запросов (чтобы не задвоить неидемпотентные вызовы) и агрессивные circuit breaker'ы.
- Kafka (`spine-async-router`), Temporal (`spine-workflow-worker`), `spine-aggregator`, MCP.

---

## 2. Раскладка процессов в репозитории

Один репозиторий `github.com/rendau/spine` собирает два независимых процесса (или режима запуска):
- `cmd/core` — Control Plane (`spine-core`: PostgreSQL, gRPC + HTTP-gateway `/api/*`, раздача статики `web/`, системный сервер `:3003`).
- `cmd/router` — Data Plane (`spine-sync-router`: прокси-сервер для трафика сервисов + системный сервер `:3003` с `/healthcheck` и `/metrics`, без зависимости от `pgx` и миграций).
- Общий внутренний контракт `Snapshot` и `Heartbeat` переиспользуется обоими процессами напрямую в Go-коде без рассинхронизации версий.

---

## 3. Технический дизайн `spine-sync-router`

### 3.1. Сетевой движок и протоколы
- **Единый входной порт (`HTTP/1.1` + `Unencrypted HTTP/2 / h2c`):**
  - принимает и обычные HTTP-запросы, и нативные gRPC-вызовы (`Content-Type: application/grpc*`);
  - в k8s `Service` роутера можно пробросить на него стандартные порты `80` (чтобы HTTP URL в `env` писались без порта: `http://billing.spine.internal`) и `5050` (привычный порт gRPC: `order.spine.internal:5050`).
- **Потоковое проксирование без буферизации тел:**
  - `httputil.ReverseProxy` с `FlushInterval: -1` и `BufferPool` (`sync.Pool` буферов по 32 КБ);
  - `io.ReadAll` на телах запросов/ответов запрещён — память роутера остаётся плоской независимо от размера payload'ов и стримов, собственный оверхед `< 0.5 мс`;
  - полное сохранение HTTP/2 `Trailer`-заголовков gRPC (`Grpc-Status`, `Grpc-Message`, `Grpc-Status-Details-Bin` — сохраняет кастомные ошибки `common.ErrorRep` из шаблона `gotemplate`);
  - сквозной проброс заголовков трассировки (`uber-trace-id`, `traceparent`, `tracestate`).
- **Определение `target` и выбор порта назначения:**
  - из `req.Host` (в HTTP/2 это `:authority`) отбрасывается порт и базовый суффикс домена шины (`SPINE_DOMAIN`, по умолчанию `spine.internal`):
    - `<alias>.spine.internal` → поиск сервиса по уникальному `alias` в `Snapshot`;
    - при необходимости поддержка `<service>.<namespace>.spine.internal`;
  - выбор целевого порта сервиса определяется автоматически по типу входящего запроса: `Content-Type: application/grpc*` → `grpc_port` сервиса, иначе → `http_port` сервиса (с фолбэком на единственный указанный порт).

### 3.2. Kubernetes Discovery и Caller Identity
При наличии окружения k8s роутер запускает легковесный read-only клиент к k8s API (только `list` + стриминговый `watch`, без тяжёлого хранения полных манифестов в памяти). Если k8s API недоступен (локальный запуск в Docker) — watcher отключается, роутер работает по прямым `upstream_host:port` из `Snapshot`, а `caller = "unknown"`.

1. **Определение `caller` (`Watch v1/Pod`):**
   - в памяти хранится компактная таблица `PodIP → {UID, Namespace, ServiceName}` (имя берётся по приоритету из лейблов `app.kubernetes.io/name`, `app`, либо имени владельца `ReplicaSet`/`StatefulSet` без хэш-суффикса);
   - **защита от ложных срабатываний:**
     - поды со `spec.hostNetwork == true` игнорируются (чтобы IP ноды не приписывался одному демону);
     - при событии `DELETED` запись удаляется из таблицы **только если `UID` совпадает** (защита от гонки, когда освободившийся IP за секунду выдали новому поду);
     - если на момент первого запроса IP вызывающего пода ещё не доехал по `watch` (`unknown`), результат **`unknown` не кэшируется на соединении** — следующие запросы перепроверяют таблицу в памяти.
2. **Балансировка по подам `target` (`Watch discovery.k8s.io/v1/EndpointSlice`):**
   - для каждого зарегистрированного k8s-сервиса роутер держит список `Ready` (и не `Terminating`) `PodIP`;
   - запросы (включая gRPC!) распределяются `round-robin` напрямую по живым `PodIP:targetPort` — это устраняет перекос стандартных `pick_first` gRPC-клиентов на `ClusterIP`;
   - **локальный карантин и TCP failover:** клиентский транспорт настраивается с `DialTimeout: 2s` и `TLSHandshakeTimeout: 2s`. Если при установке TCP-соединения к выбранному `PodIP` получен отказ (`connection refused` / dial timeout до отправки запроса — типично в первые 5–10 секунд деплоя сервиса без `preStop`), этот `PodIP` отправляется в локальный карантин на `10–15s`, а роутер прозрачно для клиента тут же коннектится к следующему живому поду `target` (если все поды в карантине или `EndpointSlice` пуст — фолбэк на `ClusterIP` / DNS сервиса).

### 3.3. Механика Zero-Downtime самого роутера
1. **Совместимость с HTTP/2 Keepalive шаблона `gotemplate`:**
   - gRPC-клиенты шаблона шлют HTTP/2 `PING` каждые `10s` даже без активных запросов (`PermitWithoutStream: true`). Входной HTTP/2 сервер роутера обязан принимать такие пинги без разрыва соединения (`ENHANCE_YOUR_CALM`).
2. **Плавная ротация коннектов (`MaxConnectionAge`):**
   - чтобы существующие gRPC-клиенты с `pick_first` не залипали навечно на одной реплике роутера после рестартов или автоскейлинга, роутер раз в `~3 минуты` (с рандомным `±10%` джиттером) инициирует мягкий HTTP/2 `GOAWAY`: текущие запросы спокойно завершаются, а клиент открывает новое соединение через `ClusterIP` роутера.
3. **Двухфазный Graceful Shutdown по `SIGTERM`:**
   - **Фаза 1 (вывод из балансировки k8s):** при получении `SIGTERM` роутер переключает `/healthcheck` (readiness) в `503 Service Unavailable`, но **не закрывает** входной сокет и продолжает штатно обрабатывать новые и текущие запросы в течение `drain_delay` (`12s` — перекрывает лаг обновления `Endpoints` / `kube-proxy` / Cilium в управляемых облаках вроде Yandex Cloud).
   - **Фаза 2 (завершение активных запросов):** вызывает `Shutdown` / `GOAWAY` на входном сервере и ждёт завершения текущих in-flight запросов.
4. **Автономность от Control Plane (`spine-core` / БД):**
   - горячий путь читает конфигурацию только через `atomic.Pointer[CompiledSnapshot]` (0 аллокаций и 0 блокировок мьютексов на запрос);
   - роутер сохраняет/читает последний валидный `Snapshot` с локального пути (или примонтированного `ConfigMap`). При рестарте или скейлинге пода роутер мгновенно стартует с локального снапшота, даже если `spine-core` и PostgreSQL полностью недоступны, а затем фоново синхронизируется с `spine-core`.

---

## 4. Технический дизайн `spine-core` и админки (`web/`)

### 4.1. Хранилище (PostgreSQL, миграция `000001_init`)
Имена таблиц — строго в единственном числе:
- `svc` — зарегистрированный целевой сервис в шине:
  - `id`, `alias` (уникальное имя поддомена в шине, напр. `order` → `order.spine.internal`), `title` / `description`;
  - `kind` (`k8s` | `external`);
  - для `k8s`: `k8s_namespace`, `k8s_service`, `http_port`, `grpc_port`;
  - для `external`: `upstream_host`, `http_port`, `grpc_port`, `tls_enabled`;
  - `enabled` (bool), `created_at`, `updated_at`.
- *(Состояние живых подов `spine-sync-router` по их `heartbeat` можно хранить в памяти `spine-core` с TTL, без лишней записи в Postgres каждые несколько секунд).*

### 4.2. API `spine-core` (REST в единственном числе под `/api/`)
- Управление сервисами: `GET /svc` (пагинация с `page = 0`), `GET /svc/{id}`, `POST /svc`, `PUT /svc/{id}`, `DELETE /svc/{id}`.
- Discovery для удобства админа: `GET /k8s-svc` — список найденных в кластере Kubernetes `Services` (исключая `kube-system`, `kube-public`, `kube-node-lease` и т.п.) с их `namespace`, `ports` и флагом, добавлен ли уже сервис в `spine`.
- Внутренний контур синхронизации роутеров:
  - получение актуального `Snapshot` с монотонной версией/хэшем (поддержка long-polling или периодического лёгкого опроса по `version` + мгновенное уведомление при изменении `svc`);
  - приём `heartbeat` от подов `spine-sync-router` (имя пода, IP, применённая версия `Snapshot`, uptime).
- Наблюдаемость для UI: прокси-ручки к Prometheus для получения графа связей `caller → target`, RPS, p50/p95/p99 latency, доли ошибок и `proxy_overhead`.

### 4.3. Веб-админка (`web/`)
По стандарту `golang-frontend` (Vite, единый бандл без lazy-чанков, сжатие `.br`/`.gz`, раздача с диска из `spine-core`):
1. **Сервисы:** таблица зарегистрированных сервисов, кнопка «Добавить из Kubernetes» (выпадающий список с поиском по `namespace/name` → автозаполнение портов и `alias`) + вкладка «Внешний хост», быстрый копипаст готовых значений `http://<alias>.<domain>` и `<alias>.<domain>:<grpc_port>` для `kusec`.
2. **Карта вызовов и метрики:** таблица/граф реальных связей `caller → target` из метрик роутера с RPS, ошибками, временем ответа сервиса и отдельно накладными расходами шины (`proxy_overhead`).
3. **Статус роутеров:** список живых подов `spine-sync-router`, версия их `Snapshot` и статус синхронизации.

---

## 5. Метрики наблюдаемости (`spine-sync-router`)

На системном порту `:3003/metrics`:
- `spine_request_total{protocol, caller, target, method, status, code}` — счётчик вызовов (`protocol`: `http`|`grpc`; `status`: `ok`|`error`; `code`: HTTP-код или имя `grpc-status`).
- `spine_upstream_duration_seconds{protocol, caller, target}` — чистое время ожидания ответа от целевого сервиса.
- `spine_proxy_overhead_seconds{protocol}` — собственные накладные расходы `spine-sync-router` (`total_duration - upstream_duration`), главный индикатор того, что шина не тормозит трафик.
- `spine_active_requests{protocol, target}` — текущие in-flight запросы.
- `spine_snapshot_version` — текущая версия применённого конфига.

---

## 6. CoreDNS для wildcard-зоны шины

Чтобы конфигурация работала одинаково в любом кластере и не затиралась управляемыми облаками (в Yandex Managed Kubernetes системный `ConfigMap coredns` перезаписывается облаком, а кастомные зоны кладутся в `coredns-user`; в `k3s` — в `coredns-custom`; в Docker Desktop / ванильном k8s — в `Corefile`), используем выделенную зону верхнего уровня `spine.internal`:

```coredns
spine.internal:53 {
    errors
    rewrite stop {
        name regex ^(.+)\.spine\.internal\.$ spine-router.spine.svc.cluster.local.
        answer auto
    }
    forward . 127.0.0.1:53
}
```

---

## 7. Пошаговый порядок разработки и проверки

1. **Фундамент и контракт `Snapshot`:**
   - очистка шаблонной демо-сущности `city`;
   - пакет общей модели `Snapshot` / `Heartbeat` и разделение точек входа `cmd/core` и `cmd/router`.
2. **Ядро `spine-sync-router` + unit/integration тесты:**
   - потоковый `HTTP/1.1 + h2c` прокси (HTTP + gRPC unary + gRPC streaming + сохранение `common.ErrorRep` в gRPC `status.Details` + проброс трейсинга);
   - lock-free `Snapshot` store с загрузкой/сохранением локального fallback-файла;
   - метрики `upstream_duration` / `proxy_overhead` и двухфазный graceful drain;
   - автотесты с реальным `newGrpcClientConn` и `GrpcServer` из шаблона (включая проверку 10-секундных keepalive пингов, больших сообщений и ротации коннектов).
3. **K8s Discovery в роутере:**
   - легковесные watcher'ы `Pods` (`PodIP → caller`) и `EndpointSlices` (`round-robin` + карантин + TCP failover) с тестами краевых случаев (`hostNetwork`, гонка `UID`, умирающий под).
4. **`spine-core` (Backend + Postgres):**
   - миграция `000001_init` (таблица `svc`), CRUD сервисов, discovery-ручка `GET /k8s-svc`, сборка и раздача `Snapshot`, приём `heartbeat`, проксирование метрик Prometheus.
5. **Веб-админка `web/`:**
   - интерфейс регистрации сервисов из списка k8s, статус подов роутера и таблица/графики связей `caller → target`.
6. **Полевые испытания в локальном Kubernetes (`docker-desktop`):**
   - деплой `spine-core`, `spine-sync-router` (2+ реплики), тестовых `caller` и `target` сервисов и правила CoreDNS `*.spine.internal`;
   - нагрузочный тест Zero-Downtime: непрерывный поток HTTP + gRPC запросов во время `rollout restart` роутера, рестарта `target`-подов и остановки `spine-core` → критерий приёмки: **`0` потерянных запросов**.
7. **Helm-чарт для боевых кластеров:**
   - упаковка чарта (`spine-core` + `spine-sync-router`, `PDB`, `podAntiAffinity`, RBAC `get/list/watch` на `services`, `pods`, `endpointslices`, настройки `TZ=Asia/Almaty` и `kusec`).

---

## 8. Тестовый стенд

- **Локальный wildcard DNS на ноутбуке (macOS):** через `/etc/resolver/dev.local` и Homebrew `dnsmasq` (`/opt/homebrew/etc/dnsmasq.conf`: `address=/.dev.local/127.0.0.1`) вся зона **`*.dev.local`** (включая `*.spine.dev.local`) на хосте уже резолвится в `127.0.0.1`.
  - Для локального запуска на маке (`go run` без k8s) или доступа с хоста в роутер достаточно задать `SPINE_DOMAIN=spine.dev.local` (например, `http://billing.spine.dev.local:<port>` и `order.spine.dev.local:<port>`; порты `80`/`443` на `127.0.0.1` при запущенном Docker Desktop могут быть заняты локальным прокси, поэтому при запуске на хосте использовать отдельный порт роутера).
  - Внутри подов самого Kubernetes запросы идут через кластерный CoreDNS (`127.0.0.1` внутри пода — это сам под), поэтому для `pod → pod` тестов в `docker-desktop` зона (`spine.internal` или тот же `spine.dev.local`) прописывается в `ConfigMap` `kube-system/coredns`.
- **Локальный Kubernetes:** на ноутбуке в **Docker Desktop** настроен встроенный кластер Kubernetes (контекст `docker-desktop`). Используем его для полноценной проверки k8s-интеграции (`Watch Pods`, `Watch EndpointSlices`, `GET /k8s-svc`, настройки CoreDNS и тестов Zero-Downtime при `rollout restart`).
- **Локальная БД для `go test`:** одноразовый контейнер PostgreSQL 17 в Docker (`docker run --rm -d ... postgres:17`).
