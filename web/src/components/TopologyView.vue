<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref } from 'vue'
import { apiFetch } from '../api'
import {
  type MonitoringEdge,
  type MonitoringSeriesRep,
  type MonitoringTopologyRep,
  toNum,
} from '../types'

const windowVal = ref<'5m' | '15m' | '1h' | '24h'>('5m')
const loading = ref(false)
const topology = ref<MonitoringTopologyRep | null>(null)
const series = ref<MonitoringSeriesRep | null>(null)
const selectedCaller = ref('')
const selectedTarget = ref('')

let timer: ReturnType<typeof setInterval> | null = null

async function loadAll() {
  loading.value = true
  try {
    const topo = await apiFetch<MonitoringTopologyRep>(
      `/monitoring/topology?window=${windowVal.value}`,
    )
    topology.value = topo

    if (topo.prometheus_configured && topo.prometheus_available) {
      const sp = new URLSearchParams({ window: windowVal.value })
      if (selectedCaller.value) sp.set('caller', selectedCaller.value)
      if (selectedTarget.value) sp.set('target', selectedTarget.value)
      series.value = await apiFetch<MonitoringSeriesRep>(`/monitoring/series?${sp.toString()}`)
    } else {
      series.value = null
    }
  } finally {
    loading.value = false
  }
}

function selectEdge(edge: MonitoringEdge) {
  if (selectedCaller.value === edge.caller && selectedTarget.value === edge.target) {
    selectedCaller.value = ''
    selectedTarget.value = ''
  } else {
    selectedCaller.value = edge.caller
    selectedTarget.value = edge.target
  }
  void loadAll()
}

function clearFilter() {
  selectedCaller.value = ''
  selectedTarget.value = ''
  void loadAll()
}

// Координаты узлов интерактивного SVG-графа связей caller -> target
const graphLayout = computed(() => {
  const edges = topology.value?.edges || []
  const callers = Array.from(new Set(edges.map((e) => e.caller)))
  const targets = Array.from(new Set(edges.map((e) => e.target)))

  const maxRows = Math.max(callers.length, targets.length, 1)
  const height = Math.max(220, maxRows * 64 + 40)
  const width = 860

  const callerPos = new Map<string, number>()
  callers.forEach((c, i) => {
    const step = height / (callers.length + 1)
    callerPos.set(c, Math.round(step * (i + 1)))
  })

  const targetPos = new Map<string, number>()
  targets.forEach((t, i) => {
    const step = height / (targets.length + 1)
    targetPos.set(t, Math.round(step * (i + 1)))
  })

  const maxRps = Math.max(...edges.map((e) => e.rps), 0.001)

  const links = edges.map((e) => {
    const y1 = callerPos.get(e.caller) || 60
    const y2 = targetPos.get(e.target) || 60
    const x1 = 210
    const x2 = 650
    const strokeW = 1.6 + (e.rps / maxRps) * 4.5
    const active =
      (!selectedCaller.value && !selectedTarget.value) ||
      (selectedCaller.value === e.caller && selectedTarget.value === e.target)

    const color = e.error_rate > 0.05 ? '#ef4444' : e.protocol === 'grpc' ? '#8b5cf6' : '#3b82f6'
    return {
      edge: e,
      path: `M ${x1} ${y1} C ${x1 + 170} ${y1}, ${x2 - 170} ${y2}, ${x2} ${y2}`,
      midX: (x1 + x2) / 2,
      midY: (y1 + y2) / 2 - 6,
      strokeW,
      color,
      opacity: active ? 0.9 : 0.22,
    }
  })

  return {
    width,
    height,
    callers: callers.map((name) => ({ name, y: callerPos.get(name) || 60 })),
    targets: targets.map((name) => ({ name, y: targetPos.get(name) || 60 })),
    links,
  }
})

function buildPolyline(vals: number[], width: number, height: number, maxVal: number): string {
  if (vals.length === 0) return ''
  const denom = maxVal > 0 ? maxVal : 1
  return vals
    .map((v, idx) => {
      const x = vals.length === 1 ? width / 2 : (idx / (vals.length - 1)) * width
      const y = height - Math.min(v / denom, 1) * (height - 12) - 6
      return `${x.toFixed(1)},${y.toFixed(1)}`
    })
    .join(' ')
}

const rpsChart = computed(() => {
  const pts = series.value?.rps_points || []
  const okVals = pts.map((p) => p.ok_rps)
  const errVals = pts.map((p) => p.err_rps)
  const maxVal = Math.max(...okVals, ...errVals, 0.1) * 1.15
  return {
    hasData: pts.length > 1,
    maxLabel: maxVal.toFixed(2) + ' rps',
    okLine: buildPolyline(okVals, 560, 140, maxVal),
    errLine: buildPolyline(errVals, 560, 140, maxVal),
    firstTime: pts.length ? formatTs(toNum(pts[0].ts_unix)) : '',
    lastTime: pts.length ? formatTs(toNum(pts[pts.length - 1].ts_unix)) : '',
  }
})

const latencyChart = computed(() => {
  const pts = series.value?.latency_points || []
  const p95Up = pts.map((p) => p.p95_upstream_ms)
  const p50Up = pts.map((p) => p.p50_upstream_ms)
  const p95Ov = pts.map((p) => p.p95_overhead_ms)
  const maxVal = Math.max(...p95Up, ...p50Up, ...p95Ov, 0.5) * 1.15
  return {
    hasData: pts.length > 1,
    maxLabel: maxVal.toFixed(2) + ' ms',
    p95UpLine: buildPolyline(p95Up, 560, 140, maxVal),
    p50UpLine: buildPolyline(p50Up, 560, 140, maxVal),
    p95OvLine: buildPolyline(p95Ov, 560, 140, maxVal),
  }
})

function formatTs(unixSec: number): string {
  if (!unixSec) return ''
  const d = new Date(unixSec * 1000)
  return d.toLocaleTimeString('ru-RU', { hour: '2-digit', minute: '2-digit', second: '2-digit' })
}

function fmtMs(v: number | undefined): string {
  if (!v) return '0.00 ms'
  return v < 1 ? `${v.toFixed(3)} ms` : `${v.toFixed(2)} ms`
}

onMounted(() => {
  void loadAll()
  timer = setInterval(() => {
    void loadAll()
  }, 10000)
})

onUnmounted(() => {
  if (timer) clearInterval(timer)
})
</script>

<template>
  <div>
    <div class="page-header">
      <div>
        <h1 class="page-title">Карта межсервисных вызовов и наблюдаемость</h1>
        <p class="page-subtitle">
          Живой трафик <code class="mono">caller → target</code> по данным Prometheus, раздельное
          измерение задержки сервиса и накладных расходов шины
        </p>
      </div>
      <div class="toolbar-group">
        <button
          v-for="w in (['5m', '15m', '1h', '24h'] as const)"
          :key="w"
          :class="['btn', windowVal === w ? 'btn-primary' : '']"
          @click="
            windowVal = w;
            loadAll()
          "
        >
          {{ w }}
        </button>
        <button class="btn" @click="loadAll">{{ loading ? '...' : 'Обновить' }}</button>
      </div>
    </div>

    <div v-if="topology && !topology.prometheus_configured" class="alert-info">
      Переменная <code class="mono">PROMETHEUS_URL</code> не задана в <code class="mono">spine-core</code>.
      Метрики уже экспортируются каждым подом роутера на <code class="mono">:3003/metrics</code>;
      укажите <code class="mono">PROMETHEUS_URL</code> для отрисовки карты связей и графиков.
    </div>

    <div
      v-else-if="topology && !topology.prometheus_available"
      class="alert-error"
    >
      Не удалось получить метрики из Prometheus: {{ topology.error_message || 'сервер недоступен' }}
    </div>

    <template v-if="topology">
      <div class="kpi-grid">
        <div class="kpi-card">
          <div class="kpi-label">Суммарный трафик (RPS)</div>
          <div class="kpi-value">{{ (topology.summary?.total_rps || 0).toFixed(2) }} req/s</div>
          <div class="kpi-sub">
            In-flight сейчас: {{ Math.round(topology.summary?.active_requests || 0) }}
          </div>
        </div>

        <div class="kpi-card">
          <div class="kpi-label">Доля ошибок</div>
          <div
            class="kpi-value"
            :style="{
              color: (topology.summary?.error_rate || 0) > 0.01 ? 'var(--red)' : 'var(--green)',
            }"
          >
            {{ ((topology.summary?.error_rate || 0) * 100).toFixed(2) }}%
          </div>
          <div class="kpi-sub">
            Ошибок: {{ (topology.summary?.error_rps || 0).toFixed(3) }} req/s
          </div>
        </div>

        <div class="kpi-card">
          <div class="kpi-label">Upstream Duration (сервисы)</div>
          <div class="kpi-value">p95 {{ fmtMs(topology.summary?.p95_upstream_ms) }}</div>
          <div class="kpi-sub">
            p50 {{ fmtMs(topology.summary?.p50_upstream_ms) }} · p99
            {{ fmtMs(topology.summary?.p99_upstream_ms) }}
          </div>
        </div>

        <div class="kpi-card highlight">
          <div class="kpi-label">Proxy Overhead (сама шина Spine)</div>
          <div class="kpi-value" style="color: #34d399">
            p95 {{ fmtMs(topology.summary?.p95_overhead_ms) }}
          </div>
          <div class="kpi-sub">
            p50 {{ fmtMs(topology.summary?.p50_overhead_ms) }} · p99
            {{ fmtMs(topology.summary?.p99_overhead_ms) }}
          </div>
        </div>
      </div>

      <!-- Интерактивный граф связей -->
      <div class="card" style="margin-bottom: 18px">
        <div class="toolbar">
          <div style="font-weight: 600">Граф связей Caller → Target</div>
          <div v-if="selectedCaller || selectedTarget" class="toolbar-group">
            <span class="badge badge-blue mono">
              Фильтр: {{ selectedCaller }} → {{ selectedTarget }}
            </span>
            <button class="btn btn-sm" @click="clearFilter">Сбросить фильтр</button>
          </div>
        </div>

        <div v-if="topology.edges.length === 0" class="empty-state">
          За выбранное окно ({{ windowVal }}) вызовов через роутер ещё не зафиксировано.
        </div>

        <div v-else style="overflow-x: auto">
          <svg
            :viewBox="`0 0 ${graphLayout.width} ${graphLayout.height}`"
            style="width: 100%; max-height: 440px; display: block"
          >
            <g
              v-for="(lnk, idx) in graphLayout.links"
              :key="idx"
              style="cursor: pointer"
              @click="selectEdge(lnk.edge)"
            >
              <path
                :d="lnk.path"
                fill="none"
                :stroke="lnk.color"
                :stroke-width="lnk.strokeW"
                :stroke-opacity="lnk.opacity"
              />
              <text
                :x="lnk.midX"
                :y="lnk.midY"
                text-anchor="middle"
                fill="#cbd5e1"
                font-size="11"
                font-family="monospace"
              >
                {{ lnk.edge.protocol.toUpperCase() }} {{ lnk.edge.rps.toFixed(2) }} rps ({{
                  fmtMs(lnk.edge.p95_upstream_ms)
                }})
              </text>
            </g>

            <g v-for="c in graphLayout.callers" :key="`c-${c.name}`">
              <rect
                x="24"
                :y="c.y - 18"
                width="186"
                height="36"
                rx="7"
                fill="#121826"
                stroke="#3b82f6"
                stroke-width="1.4"
              />
              <text
                x="117"
                :y="c.y + 4"
                text-anchor="middle"
                fill="#e6edf7"
                font-size="12.5"
                font-family="monospace"
              >
                {{ c.name }}
              </text>
            </g>

            <g v-for="tg in graphLayout.targets" :key="`t-${tg.name}`">
              <rect
                x="650"
                :y="tg.y - 18"
                width="186"
                height="36"
                rx="7"
                fill="#121826"
                stroke="#10b981"
                stroke-width="1.4"
              />
              <text
                x="743"
                :y="tg.y + 4"
                text-anchor="middle"
                fill="#e6edf7"
                font-size="12.5"
                font-family="monospace"
              >
                {{ tg.name }}
              </text>
            </g>
          </svg>
        </div>
      </div>

      <!-- Векторные графики временных рядов -->
      <div
        v-if="series && series.prometheus_available"
        style="display: grid; grid-template-columns: repeat(auto-fit, minmax(400px, 1fr)); gap: 16px; margin-bottom: 18px"
      >
        <div class="card">
          <div style="display: flex; justify-content: space-between; margin-bottom: 8px">
            <span style="font-weight: 600">Динамика RPS (OK vs Errors)</span>
            <span class="mono" style="color: var(--text-muted); font-size: 11.5px">
              max {{ rpsChart.maxLabel }}
            </span>
          </div>
          <div v-if="!rpsChart.hasData" class="empty-state" style="padding: 24px">
            Недостаточно точек для графика
          </div>
          <template v-else>
            <svg viewBox="0 0 560 140" style="width: 100%; height: 140px; background: var(--bg); border-radius: 6px">
              <polyline
                fill="none"
                stroke="#10b981"
                stroke-width="2"
                :points="rpsChart.okLine"
              />
              <polyline
                fill="none"
                stroke="#ef4444"
                stroke-width="2"
                :points="rpsChart.errLine"
              />
            </svg>
            <div style="display: flex; justify-content: space-between; font-size: 11.5px; color: var(--text-muted); margin-top: 6px">
              <span>{{ rpsChart.firstTime }}</span>
              <span>
                <span style="color: #10b981">● OK</span> ·
                <span style="color: #ef4444">● Error</span>
              </span>
              <span>{{ rpsChart.lastTime }}</span>
            </div>
          </template>
        </div>

        <div class="card">
          <div style="display: flex; justify-content: space-between; margin-bottom: 8px">
            <span style="font-weight: 600">Задержки: Upstream vs Proxy Overhead</span>
            <span class="mono" style="color: var(--text-muted); font-size: 11.5px">
              max {{ latencyChart.maxLabel }}
            </span>
          </div>
          <div v-if="!latencyChart.hasData" class="empty-state" style="padding: 24px">
            Недостаточно точек для графика
          </div>
          <template v-else>
            <svg viewBox="0 0 560 140" style="width: 100%; height: 140px; background: var(--bg); border-radius: 6px">
              <polyline
                fill="none"
                stroke="#60a5fa"
                stroke-width="2"
                :points="latencyChart.p95UpLine"
              />
              <polyline
                fill="none"
                stroke="#94a3b8"
                stroke-width="1.5"
                stroke-dasharray="4 3"
                :points="latencyChart.p50UpLine"
              />
              <polyline
                fill="none"
                stroke="#34d399"
                stroke-width="2"
                :points="latencyChart.p95OvLine"
              />
            </svg>
            <div style="display: flex; justify-content: center; gap: 14px; font-size: 11.5px; color: var(--text-muted); margin-top: 6px">
              <span style="color: #60a5fa">● Upstream p95</span>
              <span style="color: #94a3b8">-- Upstream p50</span>
              <span style="color: #34d399">● Spine Overhead p95</span>
            </div>
          </template>
        </div>
      </div>

      <!-- Таблица связей -->
      <div v-if="topology.edges.length > 0" class="card">
        <div style="font-weight: 600; margin-bottom: 10px">Детализация связей сервисов</div>
        <div class="table-wrap">
          <table class="data-table">
            <thead>
              <tr>
                <th>Caller (источник)</th>
                <th>Target (назначение)</th>
                <th>Протокол</th>
                <th>RPS</th>
                <th>Ошибки</th>
                <th>Upstream p50</th>
                <th>Upstream p95</th>
                <th>Upstream p99</th>
              </tr>
            </thead>
            <tbody>
              <tr
                v-for="e in topology.edges"
                :key="`${e.caller}-${e.target}-${e.protocol}`"
                style="cursor: pointer"
                @click="selectEdge(e)"
              >
                <td class="mono" style="font-weight: 600">{{ e.caller }}</td>
                <td class="mono" style="font-weight: 600; color: #60a5fa">{{ e.target }}</td>
                <td>
                  <span :class="['badge', e.protocol === 'grpc' ? 'badge-purple' : 'badge-blue']">
                    {{ e.protocol.toUpperCase() }}
                  </span>
                </td>
                <td class="mono">{{ e.rps.toFixed(2) }} /s</td>
                <td class="mono">
                  <span :class="['badge', e.error_rate > 0.01 ? 'badge-red' : 'badge-green']">
                    {{ (e.error_rate * 100).toFixed(2) }}%
                  </span>
                </td>
                <td class="mono">{{ fmtMs(e.p50_upstream_ms) }}</td>
                <td class="mono">{{ fmtMs(e.p95_upstream_ms) }}</td>
                <td class="mono">{{ fmtMs(e.p99_upstream_ms) }}</td>
              </tr>
            </tbody>
          </table>
        </div>
      </div>
    </template>
  </div>
</template>
