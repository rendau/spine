#!/usr/bin/env bash
set -euo pipefail

CTX="${KUBE_CONTEXT:-docker-desktop}"
REPO_ROOT="$(cd "$(dirname "$0")/../.." && pwd)"
cd "$REPO_ROOT"

LOCAL_TAG="local-$(date +%s)"
echo "==> [1/6] Сборка локальных Linux-образов spine-core:$LOCAL_TAG и spine-router:$LOCAL_TAG..."
make build-web build-linux
docker build -f docker/Dockerfile.core -t "spine-core:$LOCAL_TAG" -t spine-core:local .
docker build -f docker/Dockerfile.router -t "spine-router:$LOCAL_TAG" -t spine-router:local .
make build

echo "==> [2/6] Настройка зоны spine.internal в CoreDNS ($CTX)..."
kubectl --context="$CTX" apply -f deploy/testbed/coredns-docker-desktop.yaml
kubectl --context="$CTX" -n kube-system rollout restart deployment/coredns
kubectl --context="$CTX" -n kube-system rollout status deployment/coredns --timeout=60s

echo "==> [3/6] Деплой чарта spine и тестового сервиса echo-target..."
helm --kube-context="$CTX" upgrade --install spine ./deploy/helm/spine \
  --namespace spine --create-namespace \
  -f deploy/testbed/values-docker-desktop.yaml \
  --set "core.image.tag=$LOCAL_TAG" \
  --set "router.image.tag=$LOCAL_TAG" \
  --wait --timeout=120s

kubectl --context="$CTX" apply -f deploy/testbed/demo-services.yaml
kubectl --context="$CTX" -n spine-demo rollout status deployment/echo-target --timeout=60s

echo "==> [4/6] Регистрация администратора и маршрута echo.spine.internal в spine-core..."
kubectl --context="$CTX" -n spine port-forward svc/spine-core 19090:80 >/tmp/spine-pf.log 2>&1 &
PF_PID=$!
trap 'kill $PF_PID >/dev/null 2>&1 || true; rm -f /tmp/spine-cookies.txt' EXIT
sleep 2

curl -fsS -X POST http://127.0.0.1:19090/api/usr \
  -H 'Content-Type: application/json' \
  -d '{"name":"Admin","username":"admin","password":"spine-local-admin"}' >/dev/null 2>&1 || true

curl -fsS -c /tmp/spine-cookies.txt -X POST http://127.0.0.1:19090/api/usr/login \
  -H 'Content-Type: application/json' \
  -d '{"username":"admin","password":"spine-local-admin"}' >/dev/null

curl -fsS -b /tmp/spine-cookies.txt -X POST http://127.0.0.1:19090/api/svc \
  -H 'Content-Type: application/json' \
  -d '{"alias":"echo","title":"Echo Demo","kind":"k8s","k8s_namespace":"spine-demo","k8s_service":"echo-target","http_port":80,"enabled":true}' >/dev/null 2>&1 || true

sleep 2

echo "==> [5/6] Запуск непрерывного нагрузочного потока из пода caller-loadgen на http://echo.spine.internal..."
kubectl --context="$CTX" -n spine-demo delete pod caller-loadgen --ignore-not-found >/dev/null
kubectl --context="$CTX" -n spine-demo run caller-loadgen \
  --image=alpine/curl:8.12.1 \
  --labels="app=caller-loadgen" \
  --restart=Never \
  -- sh -c '
    ok=0; fail=0; i=0
    while [ ! -f /tmp/stop ]; do
      code=$(curl -s -o /dev/null -w "%{http_code}" --max-time 3 http://echo.spine.internal/ping || echo "000")
      if [ "$code" = "200" ]; then ok=$((ok+1)); else fail=$((fail+1)); echo "FAIL iter=$i code=$code"; fi
      i=$((i+1))
      usleep 25000 2>/dev/null || sleep 0.03 2>/dev/null || true
    done
    echo "RESULT ok=$ok fail=$fail"
    [ "$fail" -eq 0 ]
  '

kubectl --context="$CTX" -n spine-demo wait --for=condition=Ready pod/caller-loadgen --timeout=60s
sleep 2
echo "    -> Rolling restart spine-router (2 реплики)..."
kubectl --context="$CTX" -n spine rollout restart deployment/spine-router
kubectl --context="$CTX" -n spine rollout status deployment/spine-router --timeout=90s

echo "    -> Rolling restart целевого сервиса echo-target..."
kubectl --context="$CTX" -n spine-demo rollout restart deployment/echo-target
kubectl --context="$CTX" -n spine-demo rollout status deployment/echo-target --timeout=60s

echo "    -> Временная остановка spine-core (проверка автономности data plane)..."
kubectl --context="$CTX" -n spine scale deployment/spine-core --replicas=0
sleep 3
kubectl --context="$CTX" -n spine scale deployment/spine-core --replicas=1
kubectl --context="$CTX" -n spine rollout status deployment/spine-core --timeout=60s

echo "==> [6/6] Остановка генератора нагрузки и вывод результата..."
kubectl --context="$CTX" -n spine-demo exec caller-loadgen -- touch /tmp/stop
sleep 2
kubectl --context="$CTX" -n spine-demo logs caller-loadgen
