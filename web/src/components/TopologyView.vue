<script setup lang="ts">
import { computed, nextTick, onMounted, onUnmounted, reactive, ref } from 'vue'
import { apiFetch } from '../api'
import {
  ApiError,
  type MonitoringCodeStat,
  type MonitoringEdge,
  type MonitoringMethodStat,
  type MonitoringMethodsRep,
  type MonitoringNode,
  type MonitoringSeriesRep,
  type MonitoringTopologyRep,
  toNum,
} from '../types'

type WindowKey = '5m' | '15m' | '1h' | '24h'
type RateUnit = 'rpm' | 'rps'
type ColorMode = 'health' | 'latency' | 'protocol'
type LabelMode = 'auto' | 'all' | 'none'
type LayoutMode = 'flow' | 'hubs' | 'ego'
type PortSide = 'right' | 'left' | 'bottom' | 'top'
type ErrSortMode = 'count' | 'rate'
type NodeDirMode = 'all' | 'in' | 'out'
type MethodSortCol = 'rps' | 'error_rate' | 'p50' | 'p95' | 'p99'
type InspectorTab = 'methods' | 'edges'

const NODE_W = 208
const NODE_H = 64
const HUB_W = 224
const HUB_H = 68
const LAYOUT_STORAGE_KEY = 'spine_topology_layout'

const windowVal = ref<WindowKey>('1h')
const rateUnit = ref<RateUnit>('rpm')
const colorMode = ref<ColorMode>('health')
const labelMode = ref<LabelMode>('auto')
const layoutMode = ref<LayoutMode>('flow')
const hideLowTraffic = ref(false)
const egoFocusNode = ref('')
const egoHops = ref<1 | 2>(1)
const flowPaused = ref(false)
const graphExpanded = ref(false)

const loading = ref(false)
const loadError = ref('')

const topology = ref<MonitoringTopologyRep | null>(null)
const globalMethods = ref<MonitoringMethodsRep | null>(null)
const scopedMethods = ref<MonitoringMethodStat[] | null>(null)
const series = ref<MonitoringSeriesRep | null>(null)

// Текущий фокус drill-down
const selectedCaller = ref('')
const selectedTarget = ref('')
const selectedProtocol = ref('')
const selectedNode = ref('')
const selectedNodeDir = ref<NodeDirMode>('all')
const selectedMethod = ref<MonitoringMethodStat | null>(null)

// Hover-состояния для синхронной подсветки графа и топов
const hoveredNode = ref('')
const hoveredEdgeKey = ref('')

// Pan / Zoom и ручное перетаскивание узлов на графе
const zoom = ref(1)
const pan = reactive({ x: 0, y: 0 })
const nodeOffsets = reactive<Record<string, { dx: number; dy: number }>>({})

const svgRef = ref<SVGSVGElement | null>(null)
const graphWrapRef = ref<HTMLDivElement | null>(null)
const inspectorRef = ref<HTMLDivElement | null>(null)

const tooltip = reactive<{
  visible: boolean
  x: number
  y: number
  kind: 'node' | 'edge'
  title: string
  subtitle: string
  protocol: string
  lines: Array<{ label: string; value: string; tone?: string }>
  hint: string
}>({
  visible: false,
  x: 0,
  y: 0,
  kind: 'edge',
  title: '',
  subtitle: '',
  protocol: '',
  lines: [],
  hint: '',
})

// Сортировки и фильтры инспектора и топов
const errSortMode = ref<ErrSortMode>('count')
const inspectorTab = ref<InspectorTab>('methods')
const methodSearch = ref('')
const methodSortCol = ref<MethodSortCol>('rps')
const methodSortAsc = ref(false)

// Индексы наведения на графиках временных рядов
const rpsHoverIdx = ref<number | null>(null)
const latHoverIdx = ref<number | null>(null)

let timer: ReturnType<typeof setInterval> | null = null
let loadInFlight = false
let loadQueued = false

function edgeKeyOf(caller: string, target: string, protocol: string): string {
  return `${caller}\0${target}\0${protocol}`
}

function pairKeyOf(caller: string, target: string): string {
  return `${caller}\0${target}`
}

function methodKeyOf(m: MonitoringMethodStat): string {
  return `${m.caller}\0${m.target}\0${m.protocol}\0${m.method}`
}

function readUrlState() {
  try {
    const savedLayout = window.localStorage.getItem(LAYOUT_STORAGE_KEY)
    if (savedLayout === 'flow' || savedLayout === 'hubs' || savedLayout === 'ego') {
      layoutMode.value = savedLayout
    }
  } catch {
    // игнорируем ограничения доступа к localStorage
  }

  const sp = new URLSearchParams(window.location.search)
  const w = sp.get('window')
  if (w === '5m' || w === '15m' || w === '1h' || w === '24h') {
    windowVal.value = w
  }
  const u = sp.get('unit')
  if (u === 'rpm' || u === 'rps') {
    rateUnit.value = u
  }
  const lay = sp.get('layout')
  if (lay === 'flow' || lay === 'hubs' || lay === 'ego') {
    layoutMode.value = lay
  }
  const c = sp.get('caller') || ''
  const t = sp.get('target') || ''
  const p = sp.get('protocol') || ''
  const n = sp.get('node') || ''
  const m = sp.get('method') || ''

  if (c && t) {
    selectedCaller.value = c
    selectedTarget.value = t
    selectedProtocol.value = p
    if (m) {
      selectedMethod.value = {
        caller: c,
        target: t,
        protocol: p,
        method: m,
        rps: 0,
        error_rps: 0,
        error_rate: 0,
        p50_upstream_ms: 0,
        p95_upstream_ms: 0,
        p99_upstream_ms: 0,
      }
    }
  } else if (n) {
    selectedNode.value = n
    egoFocusNode.value = n
  }
}

function syncUrlState() {
  if (!window.location.pathname.startsWith('/topology')) return
  const sp = new URLSearchParams()
  if (windowVal.value !== '1h') sp.set('window', windowVal.value)
  if (rateUnit.value !== 'rpm') sp.set('unit', rateUnit.value)
  if (layoutMode.value !== 'flow') sp.set('layout', layoutMode.value)
  if (selectedCaller.value && selectedTarget.value) {
    sp.set('caller', selectedCaller.value)
    sp.set('target', selectedTarget.value)
    if (selectedProtocol.value) sp.set('protocol', selectedProtocol.value)
    if (selectedMethod.value) sp.set('method', selectedMethod.value.method)
  } else if (selectedNode.value) {
    sp.set('node', selectedNode.value)
  }
  const qs = sp.toString()
  const nextUrl = qs ? `/topology?${qs}` : '/topology'
  if (window.location.pathname + window.location.search !== nextUrl) {
    window.history.replaceState({}, '', nextUrl)
  }
}

function setLayoutMode(mode: LayoutMode) {
  if (layoutMode.value === mode) return
  layoutMode.value = mode
  if (mode === 'ego' && selectedNode.value) {
    egoFocusNode.value = selectedNode.value
  }
  resetGraphView()
  try {
    window.localStorage.setItem(LAYOUT_STORAGE_KEY, mode)
  } catch {
    // игнорируем ограничения доступа к localStorage
  }
  syncUrlState()
}

function resolveSeriesParams(): URLSearchParams {
  const sp = new URLSearchParams({ window: windowVal.value })
  if (selectedMethod.value) {
    sp.set('caller', selectedMethod.value.caller)
    sp.set('target', selectedMethod.value.target)
    if (selectedMethod.value.protocol) sp.set('protocol', selectedMethod.value.protocol)
    sp.set('method', selectedMethod.value.method)
    return sp
  }
  if (selectedCaller.value && selectedTarget.value) {
    sp.set('caller', selectedCaller.value)
    sp.set('target', selectedTarget.value)
    if (selectedProtocol.value) sp.set('protocol', selectedProtocol.value)
    return sp
  }
  if (selectedNode.value) {
    const edges = topology.value?.edges || []
    const hasIn = edges.some((e) => e.target === selectedNode.value)
    const hasOut = edges.some((e) => e.caller === selectedNode.value)
    if (selectedNodeDir.value === 'out' || (!hasIn && hasOut)) {
      sp.set('caller', selectedNode.value)
    } else {
      sp.set('target', selectedNode.value)
    }
  }
  return sp
}

async function loadSeriesOnly() {
  if (!topology.value?.prometheus_configured || !topology.value?.prometheus_available) {
    series.value = null
    return
  }
  try {
    const sp = resolveSeriesParams()
    series.value = await apiFetch<MonitoringSeriesRep>(`/monitoring/series?${sp.toString()}`)
  } catch {
    // сохраняем предыдущий график при одиночном сетевом сбое
  }
}

async function loadScopedMethodsIfNeeded() {
  if (!topology.value?.prometheus_configured || !topology.value?.prometheus_available) {
    scopedMethods.value = null
    return
  }
  if (!selectedCaller.value || !selectedTarget.value) {
    scopedMethods.value = null
    return
  }
  try {
    const sp = new URLSearchParams({
      window: windowVal.value,
      caller: selectedCaller.value,
      target: selectedTarget.value,
    })
    if (selectedProtocol.value) sp.set('protocol', selectedProtocol.value)
    const rep = await apiFetch<MonitoringMethodsRep>(`/monitoring/method?${sp.toString()}`)
    scopedMethods.value = rep.methods || []
    if (selectedMethod.value) {
      const refreshed = (rep.methods || []).find(
        (m) =>
          m.method === selectedMethod.value?.method &&
          (!selectedMethod.value?.protocol || m.protocol === selectedMethod.value.protocol),
      )
      if (refreshed) selectedMethod.value = refreshed
    }
  } catch {
    scopedMethods.value = null
  }
}

async function loadAll() {
  if (loadInFlight) {
    loadQueued = true
    return
  }
  loadInFlight = true
  loading.value = true
  try {
    const topo = await apiFetch<MonitoringTopologyRep>(
      `/monitoring/topology?window=${windowVal.value}`,
    )
    topology.value = topo
    loadError.value = ''

    if (topo.prometheus_configured && topo.prometheus_available) {
      const seriesSp = resolveSeriesParams()
      const [mRep, sRep] = await Promise.all([
        apiFetch<MonitoringMethodsRep>(`/monitoring/method?window=${windowVal.value}`),
        apiFetch<MonitoringSeriesRep>(`/monitoring/series?${seriesSp.toString()}`),
      ])
      globalMethods.value = mRep
      series.value = sRep

      if (selectedMethod.value && mRep.methods) {
        const match = mRep.methods.find(
          (m) =>
            m.caller === selectedMethod.value?.caller &&
            m.target === selectedMethod.value?.target &&
            m.method === selectedMethod.value?.method &&
            (!selectedMethod.value?.protocol || m.protocol === selectedMethod.value.protocol),
        )
        if (match) selectedMethod.value = match
      }

      if (selectedCaller.value && selectedTarget.value) {
        await loadScopedMethodsIfNeeded()
      } else {
        scopedMethods.value = null
      }
    } else {
      globalMethods.value = null
      scopedMethods.value = null
      series.value = null
    }
  } catch (err) {
    loadError.value =
      err instanceof ApiError ? err.message : 'Не удалось загрузить данные мониторинга'
  } finally {
    loading.value = false
    loadInFlight = false
    if (loadQueued) {
      loadQueued = false
      void loadAll()
    }
  }
}

function setWindow(w: WindowKey) {
  windowVal.value = w
  syncUrlState()
  void loadAll()
}

function setUnit(u: RateUnit) {
  rateUnit.value = u
  syncUrlState()
}

function scrollToInspector() {
  void nextTick(() => {
    inspectorRef.value?.scrollIntoView({ behavior: 'smooth', block: 'nearest' })
  })
}

function selectEdge(edge: MonitoringEdge, scroll = false) {
  const isSame =
    selectedCaller.value === edge.caller &&
    selectedTarget.value === edge.target &&
    selectedProtocol.value === edge.protocol &&
    !selectedMethod.value
  if (isSame) {
    clearSelection()
    return
  }
  selectedNode.value = ''
  selectedCaller.value = edge.caller
  selectedTarget.value = edge.target
  selectedProtocol.value = edge.protocol
  selectedMethod.value = null
  inspectorTab.value = 'methods'
  syncUrlState()
  void Promise.all([loadScopedMethodsIfNeeded(), loadSeriesOnly()])
  if (scroll) scrollToInspector()
}

function selectNode(nodeName: string, scroll = false) {
  if (selectedNode.value === nodeName && !selectedMethod.value) {
    clearSelection()
    return
  }
  selectedCaller.value = ''
  selectedTarget.value = ''
  selectedProtocol.value = ''
  selectedMethod.value = null
  scopedMethods.value = null
  selectedNode.value = nodeName
  selectedNodeDir.value = 'all'
  inspectorTab.value = 'methods'
  syncUrlState()
  void loadSeriesOnly()
  if (scroll) scrollToInspector()
}

function selectMethodRow(m: MonitoringMethodStat, fromLeaderboard = false) {
  const cur = selectedMethod.value
  if (
    !fromLeaderboard &&
    cur &&
    cur.caller === m.caller &&
    cur.target === m.target &&
    cur.protocol === m.protocol &&
    cur.method === m.method
  ) {
    selectedMethod.value = null
    syncUrlState()
    void loadSeriesOnly()
    return
  }

  if (fromLeaderboard || (!selectedCaller.value && !selectedNode.value)) {
    selectedNode.value = ''
    selectedCaller.value = m.caller
    selectedTarget.value = m.target
    selectedProtocol.value = m.protocol
    void loadScopedMethodsIfNeeded()
  }
  selectedMethod.value = m
  inspectorTab.value = 'methods'
  syncUrlState()
  void loadSeriesOnly()
  if (fromLeaderboard) scrollToInspector()
}

function clearMethodFocus() {
  selectedMethod.value = null
  syncUrlState()
  void loadSeriesOnly()
}

function clearSelection() {
  selectedCaller.value = ''
  selectedTarget.value = ''
  selectedProtocol.value = ''
  selectedNode.value = ''
  selectedMethod.value = null
  scopedMethods.value = null
  syncUrlState()
  void loadSeriesOnly()
}

// ── Форматирование единиц ───────────────────────────────

function fmtRate(rps: number | undefined, compact = false): string {
  const val = rps || 0
  const suffix = rateUnit.value === 'rpm' ? (compact ? 'rpm' : 'req/m') : compact ? 'rps' : 'req/s'
  if (val <= 0) return `0 ${suffix}`

  if (rateUnit.value === 'rpm') {
    const rpm = val * 60
    if (rpm >= 1000) return `${(rpm / 1000).toFixed(1)}k ${suffix}`
    if (rpm >= 100) return `${Math.round(rpm)} ${suffix}`
    if (rpm >= 10) return `${rpm.toFixed(1)} ${suffix}`
    if (rpm >= 0.1) return `${rpm.toFixed(2)} ${suffix}`
    if (rpm >= 0.01) return `${rpm.toFixed(2)} ${suffix}`
    return `<0.01 ${suffix}`
  }

  if (val >= 100) return `${val.toFixed(1)} ${suffix}`
  if (val >= 1) return `${val.toFixed(2)} ${suffix}`
  if (val >= 0.01) return `${val.toFixed(3)} ${suffix}`
  return `${val.toFixed(4)} ${suffix}`
}

function fmtBothRates(rps: number): string {
  const rpm = rps * 60
  const rpmStr = rpm >= 10 ? `${rpm.toFixed(1)} rpm` : `${rpm.toFixed(2)} rpm`
  const rpsStr = rps >= 1 ? `${rps.toFixed(2)} rps` : `${rps.toFixed(4)} rps`
  return `${rpmStr} (${rpsStr})`
}

function fmtMs(v: number | undefined, compact = false): string {
  if (!v || v <= 0) return '—'
  if (v >= 1000) return `${(v / 1000).toFixed(compact ? 1 : 2)} s`
  if (v >= 100) return `${Math.round(v)} ms`
  if (v >= 1) return `${v.toFixed(compact ? 1 : 2)} ms`
  return `${v.toFixed(3)} ms`
}

function fmtZeroMs(v: number | undefined): string {
  if (!v || v <= 0) return '0.00 ms'
  if (v >= 1000) return `${(v / 1000).toFixed(2)} s`
  return v < 1 ? `${v.toFixed(3)} ms` : `${v.toFixed(2)} ms`
}

function truncateText(s: string, maxLen: number): string {
  return s.length > maxLen ? `${s.slice(0, maxLen - 1)}…` : s
}

function formatTs(unixSec: number): string {
  if (!unixSec) return ''
  const d = new Date(unixSec * 1000)
  return d.toLocaleTimeString('ru-RU', { hour: '2-digit', minute: '2-digit', second: '2-digit' })
}

// ── Цветовая семантика ──────────────────────────────────

function latencyColor(p95Ms: number): string {
  if (p95Ms >= 1000) return '#ef4444'
  if (p95Ms >= 250) return '#f59e0b'
  return '#10b981'
}

function resolveEdgeColor(e: MonitoringEdge): string {
  if (colorMode.value === 'protocol') {
    return e.protocol === 'grpc' ? '#8b5cf6' : '#3b82f6'
  }
  if (colorMode.value === 'latency') {
    return latencyColor(e.p95_upstream_ms)
  }
  if (e.error_rate >= 0.05) return '#ef4444'
  if (e.error_rate >= 0.01 || e.p95_upstream_ms >= 1000) return '#f59e0b'
  return e.protocol === 'grpc' ? '#8b5cf6' : '#3b82f6'
}

// ── Раскладки графа и динамическая 4-сторонняя трассировка дуг ──────

interface DagZoneView {
  x: number
  y: number
  w: number
  h: number
  label: string
  color: string
}

interface DagHaloView {
  cx: number
  cy: number
  r: number
}

interface DagNodeView {
  name: string
  shortName: string
  title: string
  badge: string
  badgeW: number
  badgeTone: 'k8s' | 'ext' | 'caller' | 'hub'
  layer: number
  x: number
  y: number
  w: number
  h: number
  inRps: number
  outRps: number
  errRate: number
  p95Ms: number
  inCount: number
  outCount: number
  callerCount: number
  targetCount: number
  statusColor: string
  critical: boolean
  isHub: boolean
  subText: string
  errText: string
}

interface DagEdgeView {
  key: string
  pairKey: string
  edge: MonitoringEdge
  srcSide: PortSide
  dstSide: PortSide
  path: string
  labelX: number
  labelY: number
  labelW: number
  labelText: string
  showLabel: boolean
  strokeW: number
  color: string
  flowDur: string
  isBackEdge: boolean
  targetDotX: number
  targetDotY: number
  arrowPoints: string
}

interface NodeAcc {
  name: string
  inRps: number
  outRps: number
  inErrRps: number
  outErrRps: number
  maxInP95: number
  maxOutP95: number
  inCount: number
  outCount: number
  callers: Set<string>
  targets: Set<string>
}

function portNormal(side: PortSide): { nx: number; ny: number } {
  switch (side) {
    case 'right':
      return { nx: 1, ny: 0 }
    case 'left':
      return { nx: -1, ny: 0 }
    case 'bottom':
      return { nx: 0, ny: 1 }
    case 'top':
      return { nx: 0, ny: -1 }
  }
}

function portAnchor(box: { x: number; y: number; w: number; h: number }, side: PortSide, offset = 0): { x: number; y: number } {
  switch (side) {
    case 'right':
      return { x: box.x + box.w, y: box.y + box.h / 2 + offset }
    case 'left':
      return { x: box.x, y: box.y + box.h / 2 + offset }
    case 'bottom':
      return { x: box.x + box.w / 2 + offset, y: box.y + box.h }
    case 'top':
      return { x: box.x + box.w / 2 + offset, y: box.y }
  }
}

function cubicAt(p0: number, p1: number, p2: number, p3: number, t: number): number {
  const mt = 1 - t
  return mt * mt * mt * p0 + 3 * mt * mt * t * p1 + 3 * mt * t * t * p2 + t * t * t * p3
}

function pointHitsBox(
  px: number,
  py: number,
  box: { x: number; y: number; w: number; h: number },
  pad: number,
): boolean {
  return (
    px >= box.x - pad &&
    px <= box.x + box.w + pad &&
    py >= box.y - pad &&
    py <= box.y + box.h + pad
  )
}

function chooseBestPortSides(
  src: DagNodeView,
  dst: DagNodeView,
  allNodes: DagNodeView[],
): { srcSide: PortSide; dstSide: PortSide; isSameSideArc: boolean } {
  const sides: PortSide[] = ['right', 'left', 'bottom', 'top']
  const sampleTs = [0.18, 0.36, 0.5, 0.64, 0.82]

  let bestSrc: PortSide = 'right'
  let bestDst: PortSide = 'left'
  let bestSameArc = false
  let bestCost = Number.POSITIVE_INFINITY

  for (const s1 of sides) {
    for (const s2 of sides) {
      if (s1 === s2 && s1 !== 'bottom' && s1 !== 'top') continue

      const p1 = portAnchor(src, s1, 0)
      const p2 = portAnchor(dst, s2, 0)
      const n1 = portNormal(s1)
      const n2 = portNormal(s2)
      const vx = p2.x - p1.x
      const vy = p2.y - p1.y
      const dist = Math.max(1, Math.hypot(vx, vy))

      let c1x = 0
      let c1y = 0
      let c2x = 0
      let c2y = 0
      let cost = 0
      const sameArc = s1 === s2

      if (sameArc) {
        const arcOffset = s1 === 'bottom' ? 56 : -56
        const arcY =
          s1 === 'bottom'
            ? Math.max(p1.y, p2.y) + arcOffset
            : Math.min(p1.y, p2.y) + arcOffset
        c1x = p1.x
        c1y = arcY
        c2x = p2.x
        c2y = arcY
        cost = dist * 1.15 + (s1 === 'bottom' ? 165 : 175)
      } else {
        const ux = vx / dist
        const uy = vy / dist
        const align1 = n1.nx * ux + n1.ny * uy
        const align2 = -(n2.nx * ux + n2.ny * uy)

        let cLen1 = 44
        let cLen2 = 44
        if (n1.nx !== 0 && n2.nx !== 0) {
          cLen1 = Math.min(180, Math.max(44, Math.abs(vx) * 0.46))
          cLen2 = cLen1
        } else if (n1.ny !== 0 && n2.ny !== 0) {
          cLen1 = Math.min(165, Math.max(40, Math.abs(vy) * 0.46))
          cLen2 = cLen1
        } else {
          cLen1 = Math.min(155, Math.max(38, Math.abs(n1.nx !== 0 ? vx : vy) * 0.55))
          cLen2 = Math.min(155, Math.max(38, Math.abs(n2.nx !== 0 ? vx : vy) * 0.55))
        }

        c1x = p1.x + n1.nx * cLen1
        c1y = p1.y + n1.ny * cLen1
        c2x = p2.x + n2.nx * cLen2
        c2y = p2.y + n2.ny * cLen2

        cost =
          dist +
          (1 - align1) * 145 +
          (1 - align2) * 145 +
          (align1 < 0.08 ? (0.08 - align1) * 560 : 0) +
          (align2 < 0.08 ? (0.08 - align2) * 560 : 0) +
          (s1 === 'top' || s1 === 'bottom' ? 16 : 0) +
          (s2 === 'top' || s2 === 'bottom' ? 16 : 0)
      }

      // Проверяем самопересечение с карточками источника/получателя и пересечение чужих карточек
      let hitSelf = false
      const hitOthers = new Set<string>()
      for (const t of sampleTs) {
        const sx = cubicAt(p1.x, c1x, c2x, p2.x, t)
        const sy = cubicAt(p1.y, c1y, c2y, p2.y, t)
        if (pointHitsBox(sx, sy, src, -3) || pointHitsBox(sx, sy, dst, -3)) {
          hitSelf = true
        }
        for (const other of allNodes) {
          if (other.name === src.name || other.name === dst.name) continue
          if (pointHitsBox(sx, sy, other, 4)) {
            hitOthers.add(other.name)
          }
        }
      }

      if (hitSelf) cost += 960
      cost += hitOthers.size * 230

      if (cost < bestCost) {
        bestCost = cost
        bestSrc = s1
        bestDst = s2
        bestSameArc = sameArc
      }
    }
  }

  return { srcSide: bestSrc, dstSide: bestDst, isSameSideArc: bestSameArc }
}

function buildArrowPolygon(tipX: number, tipY: number, dstSide: PortSide): string {
  const n = portNormal(dstSide)
  const baseX = tipX + n.nx * 7
  const baseY = tipY + n.ny * 7
  const px = -n.ny * 3.9
  const py = n.nx * 3.9
  return `${tipX.toFixed(1)},${tipY.toFixed(1)} ${(baseX + px).toFixed(1)},${(baseY + py).toFixed(1)} ${(baseX - px).toFixed(1)},${(baseY - py).toFixed(1)}`
}

const filteredTopologyEdges = computed<MonitoringEdge[]>(() => {
  const raw = topology.value?.edges || []
  if (!hideLowTraffic.value) return raw
  return raw.filter((e) => e.rps * 60 >= 0.1 || e.error_rate >= 0.05)
})

const sortedActiveServiceNames = computed<string[]>(() => {
  const counts = new Map<string, { deg: number; rps: number }>()
  for (const e of filteredTopologyEdges.value) {
    const a = counts.get(e.caller) || { deg: 0, rps: 0 }
    a.deg += 1
    a.rps += e.rps
    counts.set(e.caller, a)

    const b = counts.get(e.target) || { deg: 0, rps: 0 }
    b.deg += 1
    b.rps += e.rps
    counts.set(e.target, b)
  }
  return Array.from(counts.keys()).sort((x, y) => {
    const cx = counts.get(x)!
    const cy = counts.get(y)!
    return cy.deg - cx.deg || cy.rps - cx.rps || x.localeCompare(y)
  })
})

const dagLayout = computed(() => {
  const edges = filteredTopologyEdges.value
  if (edges.length === 0) {
    return {
      width: 960,
      height: 280,
      layerHeaders: [] as Array<{ x: number; y?: number; label: string }>,
      zones: [] as DagZoneView[],
      halos: [] as DagHaloView[],
      nodes: [] as DagNodeView[],
      links: [] as DagEdgeView[],
    }
  }

  const metaByName = new Map<string, MonitoringNode>()
  for (const n of topology.value?.nodes || []) {
    metaByName.set(n.name, n)
  }

  const accMap = new Map<string, NodeAcc>()
  const ensureAcc = (name: string): NodeAcc => {
    let a = accMap.get(name)
    if (!a) {
      a = {
        name,
        inRps: 0,
        outRps: 0,
        inErrRps: 0,
        outErrRps: 0,
        maxInP95: 0,
        maxOutP95: 0,
        inCount: 0,
        outCount: 0,
        callers: new Set<string>(),
        targets: new Set<string>(),
      }
      accMap.set(name, a)
    }
    return a
  }

  for (const e of edges) {
    const src = ensureAcc(e.caller)
    const dst = ensureAcc(e.target)
    src.outRps += e.rps
    src.outErrRps += e.error_rps
    src.maxOutP95 = Math.max(src.maxOutP95, e.p95_upstream_ms)
    src.outCount += 1
    if (e.target !== e.caller) src.targets.add(e.target)

    dst.inRps += e.rps
    dst.inErrRps += e.error_rps
    dst.maxInP95 = Math.max(dst.maxInP95, e.p95_upstream_ms)
    dst.inCount += 1
    if (e.caller !== e.target) dst.callers.add(e.caller)
  }

  const makeNodeView = (
    name: string,
    baseX: number,
    baseY: number,
    layer: number,
    isHub = false,
    hubLabel = '',
    extraW = 0,
    extraH = 0,
  ): DagNodeView => {
    const acc = accMap.get(name)!
    const meta = metaByName.get(name)
    const off = nodeOffsets[name]
    const w = (isHub ? HUB_W : NODE_W) + extraW
    const h = (isHub ? HUB_H : NODE_H) + extraH
    const x = baseX + (off?.dx || 0)
    const y = baseY + (off?.dy || 0)

    const isPureCaller = acc.inCount === 0
    const primaryRps = isPureCaller ? acc.outRps : acc.inRps
    const primaryErr = isPureCaller ? acc.outErrRps : acc.inErrRps
    const errRate = primaryRps > 0 ? Math.min(primaryErr / primaryRps, 1) : 0
    const p95Ms = isPureCaller ? acc.maxOutP95 : acc.maxInP95

    let statusColor = '#10b981'
    let critical = false
    if (errRate >= 0.05) {
      statusColor = '#ef4444'
      critical = !isPureCaller
    } else if (errRate >= 0.01 || (!isPureCaller && p95Ms >= 1000)) {
      statusColor = '#f59e0b'
    } else if (isPureCaller) {
      statusColor = '#3b82f6'
    }

    let badge = 'SRC'
    let badgeTone: 'k8s' | 'ext' | 'caller' | 'hub' = 'caller'
    if (hubLabel) {
      badge = hubLabel
      badgeTone = 'hub'
    } else if (meta?.registered) {
      if (meta.kind === 'external') {
        badge = 'EXT'
        badgeTone = 'ext'
      } else {
        badge = 'K8S'
        badgeTone = 'k8s'
      }
    } else if (!isPureCaller) {
      badge = 'SVC'
      badgeTone = 'k8s'
    }

    const badgeW = Math.max(34, Math.round(badge.length * 6.5 + 12))
    const maxChars = hubLabel ? 15 : 19
    const subText = isPureCaller
      ? `out ${fmtRate(primaryRps, true)}`
      : `${fmtRate(primaryRps, true)} · ${fmtMs(p95Ms, true)}`
    const errText = errRate >= 0.001 ? `${(errRate * 100).toFixed(errRate >= 0.1 ? 0 : 1)}%` : ''

    return {
      name,
      shortName: truncateText(name, maxChars),
      title: meta?.title || name,
      badge,
      badgeW,
      badgeTone,
      layer,
      x,
      y,
      w,
      h,
      inRps: acc.inRps,
      outRps: acc.outRps,
      errRate,
      p95Ms,
      inCount: acc.inCount,
      outCount: acc.outCount,
      callerCount: acc.callers.size,
      targetCount: acc.targets.size,
      statusColor,
      critical,
      isHub,
      subText,
      errText,
    }
  }

  const buildAcyclicForSet = (names: string[], subEdges: MonitoringEdge[]) => {
    const ordered = [...names].sort((a, b) => {
      const na = accMap.get(a)!
      const nb = accMap.get(b)!
      const scoreA = (na.inCount === 0 ? 1000 : 0) + (na.outRps - na.inRps)
      const scoreB = (nb.inCount === 0 ? 1000 : 0) + (nb.outRps - nb.inRps)
      return scoreB - scoreA || a.localeCompare(b)
    })

    const forwardAdj = new Map<string, Set<string>>()
    for (const n of names) forwardAdj.set(n, new Set())

    const canReach = (from: string, goal: string): boolean => {
      if (from === goal) return true
      const vis = new Set<string>([from])
      const q = [from]
      while (q.length > 0) {
        const cur = q.shift()!
        for (const nxt of forwardAdj.get(cur) || []) {
          if (nxt === goal) return true
          if (!vis.has(nxt)) {
            vis.add(nxt)
            q.push(nxt)
          }
        }
      }
      return false
    }

    const sortedE = [...subEdges].sort((a, b) => {
      const rankDiff = ordered.indexOf(b.target) - ordered.indexOf(a.target)
      return b.rps - a.rps || rankDiff
    })

    const backPairs = new Set<string>()
    for (const e of sortedE) {
      if (e.caller === e.target || canReach(e.target, e.caller)) {
        backPairs.add(pairKeyOf(e.caller, e.target))
      } else {
        forwardAdj.get(e.caller)!.add(e.target)
      }
    }
    return { forwardAdj, backPairs }
  }

  const splitConnectedComponents = (names: string[], subEdges: MonitoringEdge[]) => {
    const undir = new Map<string, Set<string>>()
    for (const n of names) undir.set(n, new Set())
    for (const e of subEdges) {
      if (undir.has(e.caller) && undir.has(e.target)) {
        undir.get(e.caller)!.add(e.target)
        undir.get(e.target)!.add(e.caller)
      }
    }
    const vis = new Set<string>()
    const comps: string[][] = []
    for (const n of names) {
      if (vis.has(n)) continue
      const comp: string[] = []
      const q = [n]
      vis.add(n)
      while (q.length > 0) {
        const cur = q.shift()!
        comp.push(cur)
        for (const nx of undir.get(cur) || []) {
          if (!vis.has(nx)) {
            vis.add(nx)
            q.push(nx)
          }
        }
      }
      comps.push(comp)
    }
    comps.sort((a, b) => b.length - a.length)
    return { comps, undir }
  }

  const buildDynamicLinks = (
    inputEdges: MonitoringEdge[],
    nodeByName: Map<string, DagNodeView>,
    allNodes: DagNodeView[],
    corridorWaypoints: Map<string, Array<{ x: number; y: number }>> | null,
    headerH: number,
    canvasHeight: number,
    forceShowLabels = false,
  ): DagEdgeView[] => {
    const valid = inputEdges.filter(
      (e) => nodeByName.has(e.caller) && nodeByName.has(e.target),
    )
    if (valid.length === 0) return []

    // 1. Выбираем оптимальные грани подключения (right / left / bottom / top) для каждой связи
    interface ChosenSides {
      srcSide: PortSide
      dstSide: PortSide
      isSameSideArc: boolean
      waypoints: Array<{ x: number; y: number }> | null
    }
    const sideDecision = new Map<string, ChosenSides>()

    interface PortSlot {
      ek: string
      role: 'src' | 'dst'
      oppX: number
      oppY: number
    }
    const slotsByFace = new Map<string, PortSlot[]>()
    const addFaceSlot = (nodeName: string, side: PortSide, slot: PortSlot) => {
      const fk = `${nodeName}\0${side}`
      if (!slotsByFace.has(fk)) slotsByFace.set(fk, [])
      slotsByFace.get(fk)!.push(slot)
    }

    for (const e of valid) {
      const ek = edgeKeyOf(e.caller, e.target, e.protocol)
      const src = nodeByName.get(e.caller)!
      const dst = nodeByName.get(e.target)!

      if (e.caller === e.target) {
        sideDecision.set(ek, {
          srcSide: 'top',
          dstSide: 'top',
          isSameSideArc: true,
          waypoints: null,
        })
        continue
      }

      const offSrc = nodeOffsets[e.caller]
      const offDst = nodeOffsets[e.target]
      const manuallyMoved =
        (offSrc ? Math.hypot(offSrc.dx, offSrc.dy) > 8 : false) ||
        (offDst ? Math.hypot(offDst.dx, offDst.dy) > 8 : false)

      const wps = !manuallyMoved && corridorWaypoints ? corridorWaypoints.get(ek) || null : null
      if (wps && wps.length > 0 && src.x + src.w < wps[0]!.x && wps[wps.length - 1]!.x < dst.x) {
        sideDecision.set(ek, {
          srcSide: 'right',
          dstSide: 'left',
          isSameSideArc: false,
          waypoints: wps,
        })
        addFaceSlot(src.name, 'right', {
          ek,
          role: 'src',
          oppX: wps[0]!.x,
          oppY: wps[0]!.y,
        })
        addFaceSlot(dst.name, 'left', {
          ek,
          role: 'dst',
          oppX: wps[wps.length - 1]!.x,
          oppY: wps[wps.length - 1]!.y,
        })
      } else {
        const chosen = chooseBestPortSides(src, dst, allNodes)
        sideDecision.set(ek, {
          srcSide: chosen.srcSide,
          dstSide: chosen.dstSide,
          isSameSideArc: chosen.isSameSideArc,
          waypoints: null,
        })
        addFaceSlot(src.name, chosen.srcSide, {
          ek,
          role: 'src',
          oppX: dst.x + dst.w / 2,
          oppY: dst.y + dst.h / 2,
        })
        addFaceSlot(dst.name, chosen.dstSide, {
          ek,
          role: 'dst',
          oppX: src.x + src.w / 2,
          oppY: src.y + src.h / 2,
        })
      }
    }

    // 2. Равномерно распределяем точки крепления вдоль каждой из 4 сторон карточки
    const srcOffsetMap = new Map<string, number>()
    const dstOffsetMap = new Map<string, number>()

    for (const [fk, list] of slotsByFace.entries()) {
      const sepIdx = fk.indexOf('\0')
      const nodeName = fk.slice(0, sepIdx)
      const side = fk.slice(sepIdx + 1) as PortSide
      const node = nodeByName.get(nodeName)!
      const isVerticalFace = side === 'left' || side === 'right'

      list.sort((a, b) => {
        if (isVerticalFace) {
          return a.oppY - b.oppY || a.oppX - b.oppX || a.ek.localeCompare(b.ek)
        }
        return a.oppX - b.oppX || a.oppY - b.oppY || a.ek.localeCompare(b.ek)
      })

      const maxSpan = isVerticalFace ? Math.max(12, node.h - 22) : Math.max(24, node.w - 40)
      const step = isVerticalFace ? 7.5 : 15
      const span = Math.min(maxSpan, (list.length - 1) * step)

      list.forEach((slot, i) => {
        const off = list.length <= 1 ? 0 : -span / 2 + (i / (list.length - 1)) * span
        if (slot.role === 'src') srcOffsetMap.set(slot.ek, off)
        else dstOffsetMap.set(slot.ek, off)
      })
    }

    // Считаем параллельные и встречные рёбра между одной неупорядоченной парой узлов
    const unordCounts = new Map<string, number>()
    for (const e of valid) {
      const uk = e.caller < e.target ? `${e.caller}\0${e.target}` : `${e.target}\0${e.caller}`
      unordCounts.set(uk, (unordCounts.get(uk) || 0) + 1)
    }
    const unordSeen = new Map<string, number>()

    const maxRps = Math.max(...valid.map((e) => e.rps), 0.0001)
    const logMax = Math.log1p(maxRps * 3600)
    const rpsSorted = [...valid].map((e) => e.rps).sort((a, b) => b - a)
    const autoRpsCutoff = valid.length > 16 ? (rpsSorted[11] ?? 0) : 0

    const links: DagEdgeView[] = valid.map((e) => {
      const ek = edgeKeyOf(e.caller, e.target, e.protocol)
      const pk = pairKeyOf(e.caller, e.target)
      const uk = e.caller < e.target ? `${e.caller}\0${e.target}` : `${e.target}\0${e.caller}`
      const countInPair = unordCounts.get(uk) || 1
      const idxInPair = unordSeen.get(uk) || 0
      unordSeen.set(uk, idxInPair + 1)

      const src = nodeByName.get(e.caller)!
      const dst = nodeByName.get(e.target)!
      const dec = sideDecision.get(ek)!
      const multiBend = countInPair > 1 ? (idxInPair - (countInPair - 1) / 2) * 24 : 0

      let path = ''
      let labelX = 0
      let labelY = 0
      let tipX = 0
      let tipY = 0
      let isBack = false

      if (e.caller === e.target) {
        const x1 = src.x + src.w - 30
        const x2 = src.x + 30
        const loopY = src.y - 44
        tipX = x2
        tipY = src.y
        path = `M ${x1.toFixed(1)} ${src.y.toFixed(1)} C ${(x1 + 28).toFixed(1)} ${loopY.toFixed(1)}, ${(x2 - 28).toFixed(1)} ${loopY.toFixed(1)}, ${x2.toFixed(1)} ${(src.y - 2.5).toFixed(1)}`
        labelX = src.x + src.w / 2
        labelY = loopY + 8
        isBack = true
      } else if (dec.waypoints && dec.waypoints.length > 0) {
        const p1 = portAnchor(src, 'right', srcOffsetMap.get(ek) || 0)
        const p2 = portAnchor(dst, 'left', dstOffsetMap.get(ek) || 0)
        tipX = p2.x
        tipY = p2.y
        const endLine = { x: p2.x - 3, y: p2.y }
        const pts = [p1, ...dec.waypoints, endLine]
        let d = `M ${pts[0]!.x.toFixed(1)} ${pts[0]!.y.toFixed(1)}`
        for (let i = 0; i < pts.length - 1; i++) {
          const a = pts[i]!
          const b = pts[i + 1]!
          const dx = (b.x - a.x) * 0.46
          d += ` C ${(a.x + dx).toFixed(1)} ${(a.y + multiBend * 0.4).toFixed(1)}, ${(b.x - dx).toFixed(1)} ${(b.y + multiBend * 0.4).toFixed(1)}, ${b.x.toFixed(1)} ${b.y.toFixed(1)}`
        }
        path = d
        const midWp = dec.waypoints[Math.floor(dec.waypoints.length / 2)]!
        labelX = midWp.x
        labelY = midWp.y
      } else {
        const p1 = portAnchor(src, dec.srcSide, srcOffsetMap.get(ek) || 0)
        const p2 = portAnchor(dst, dec.dstSide, dstOffsetMap.get(ek) || 0)
        const n1 = portNormal(dec.srcSide)
        const n2 = portNormal(dec.dstSide)
        tipX = p2.x
        tipY = p2.y

        // Отступаем 3px по внешней нормали, чтобы линия заканчивалась ровно в основании стрелки
        const endX = p2.x + n2.nx * 3
        const endY = p2.y + n2.ny * 3
        const vx = endX - p1.x
        const vy = endY - p1.y
        const dist = Math.max(1, Math.hypot(vx, vy))

        let cx1 = 0
        let cy1 = 0
        let cx2 = 0
        let cy2 = 0

        if (dec.isSameSideArc) {
          isBack = true
          const dir = dec.srcSide === 'bottom' ? 1 : -1
          const arcY =
            dec.srcSide === 'bottom'
              ? Math.max(p1.y, endY) + 56 + Math.abs(multiBend)
              : Math.min(p1.y, endY) - 56 - Math.abs(multiBend)
          cx1 = p1.x + dir * 6
          cy1 = arcY
          cx2 = endX - dir * 6
          cy2 = arcY
        } else {
          let cLen1 = 44
          let cLen2 = 44
          if (n1.nx !== 0 && n2.nx !== 0) {
            cLen1 = Math.min(185, Math.max(44, Math.abs(vx) * 0.46))
            cLen2 = cLen1
          } else if (n1.ny !== 0 && n2.ny !== 0) {
            cLen1 = Math.min(165, Math.max(40, Math.abs(vy) * 0.46))
            cLen2 = cLen1
          } else {
            cLen1 = Math.min(155, Math.max(38, Math.abs(n1.nx !== 0 ? vx : vy) * 0.55))
            cLen2 = Math.min(155, Math.max(38, Math.abs(n2.nx !== 0 ? vx : vy) * 0.55))
          }
          const perpX = -vy / dist
          const perpY = vx / dist
          cx1 = p1.x + n1.nx * cLen1 + perpX * multiBend
          cy1 = p1.y + n1.ny * cLen1 + perpY * multiBend
          cx2 = endX + n2.nx * cLen2 + perpX * multiBend
          cy2 = endY + n2.ny * cLen2 + perpY * multiBend
        }

        path = `M ${p1.x.toFixed(1)} ${p1.y.toFixed(1)} C ${cx1.toFixed(1)} ${cy1.toFixed(1)}, ${cx2.toFixed(1)} ${cy2.toFixed(1)}, ${endX.toFixed(1)} ${endY.toFixed(1)}`

        let t = 0.5
        if (countInPair > 1) {
          t = idxInPair % 2 === 0 ? 0.42 : 0.58
        } else if (Math.abs(vy) > 80) {
          t = p1.y < endY ? 0.44 : 0.56
        }
        labelX = cubicAt(p1.x, cx1, cx2, endX, t)
        labelY = cubicAt(p1.y, cy1, cy2, endY, t)
      }

      const normWeight = logMax > 0 ? Math.log1p(e.rps * 3600) / logMax : 0.3
      const strokeW = Number((1.7 + normWeight * 3.6).toFixed(2))
      const flowDur = `${Math.max(0.75, 2.7 - normWeight * 1.75).toFixed(2)}s`

      const latPart = e.p95_upstream_ms > 0 ? ` · ${fmtMs(e.p95_upstream_ms, true)}` : ''
      const labelText = `${fmtRate(e.rps, true)}${latPart}`
      const labelW = Math.max(Math.round(labelText.length * 6.5 + 18), 78)

      const important = forceShowLabels || e.error_rate >= 0.01 || e.rps >= autoRpsCutoff
      const showLabel =
        labelMode.value === 'all' ? true : labelMode.value === 'none' ? false : important

      return {
        key: ek,
        pairKey: pk,
        edge: e,
        srcSide: dec.srcSide,
        dstSide: dec.dstSide,
        path,
        labelX,
        labelY,
        labelW,
        labelText,
        showLabel,
        strokeW,
        color: resolveEdgeColor(e),
        flowDur,
        isBackEdge: isBack,
        targetDotX: tipX,
        targetDotY: tipY,
        arrowPoints: buildArrowPolygon(tipX, tipY, dec.dstSide),
      }
    })

    // Анти-коллизия капсул подписей на дугах
    for (let pass = 0; pass < 4; pass++) {
      for (let i = 0; i < links.length; i++) {
        const a = links[i]!
        if (!a.showLabel) continue
        for (let j = i + 1; j < links.length; j++) {
          const b = links[j]!
          if (!b.showLabel) continue
          if (Math.abs(a.labelX - b.labelX) < (a.labelW + b.labelW) / 2 + 6) {
            const dy = b.labelY - a.labelY
            if (Math.abs(dy) < 23) {
              const shift = (23 - Math.abs(dy)) / 2
              const dir = dy >= 0 ? 1 : -1
              a.labelY = Math.max(headerH + 12, Math.min(canvasHeight - 14, a.labelY - dir * shift))
              b.labelY = Math.max(headerH + 12, Math.min(canvasHeight - 14, b.labelY + dir * shift))
            }
          }
        }
      }
    }

    return links
  }

  const allNames = Array.from(accMap.keys())

  // ── РЕЖИМ 1: Умный Поток (Ролевой DAG + Зона Хабов + Коридоры + Островки) ──
  if (layoutMode.value === 'flow') {
    const { comps } = splitConnectedComponents(allNames, edges)
    const mainNames: string[] = []
    const islandComps: string[][] = []
    comps.forEach((c, idx) => {
      if (idx === 0 || c.length >= 4) mainNames.push(...c)
      else islandComps.push(c)
    })

    const mainSet = new Set(mainNames)
    const mainEdges = edges.filter((e) => mainSet.has(e.caller) && mainSet.has(e.target))
    const { forwardAdj, backPairs } = buildAcyclicForSet(mainNames, mainEdges)

    const hubThreshold = mainNames.length > 22 ? 3 : 2
    const isHubSet = new Set<string>()
    for (const n of mainNames) {
      const a = accMap.get(n)!
      if (a.callers.size >= hubThreshold && (a.outCount === 0 || a.callers.size >= 3)) {
        isHubSet.add(n)
      }
    }

    const inAdj = new Map<string, string[]>()
    for (const n of mainNames) inAdj.set(n, [])
    for (const [u, outs] of forwardAdj.entries()) {
      for (const v of outs) inAdj.get(v)!.push(u)
    }

    const depthMemo = new Map<string, number>()
    const calcDepth = (u: string): number => {
      const cached = depthMemo.get(u)
      if (cached !== undefined) return cached
      const ins = inAdj.get(u) || []
      if (ins.length === 0) {
        depthMemo.set(u, 0)
        return 0
      }
      let best = 0
      for (const p of ins) best = Math.max(best, calcDepth(p) + 1)
      depthMemo.set(u, best)
      return best
    }
    for (const n of mainNames) calcDepth(n)

    const maxLayer = Math.max(...Array.from(depthMemo.values()), mainNames.length > 1 ? 1 : 0)
    const layerBy = new Map<string, number>()
    for (const n of mainNames) {
      const a = accMap.get(n)!
      let l = depthMemo.get(n) || 0
      if (isHubSet.has(n) && a.outCount === 0) {
        l = maxLayer
      }
      layerBy.set(n, l)
    }

    interface ColSlot {
      kind: 'node' | 'dummy'
      id: string
    }
    const colItems: ColSlot[][] = Array.from({ length: maxLayer + 1 }, () => [])
    for (const n of mainNames) {
      colItems[layerBy.get(n)!]!.push({ kind: 'node', id: n })
    }

    const dummyChainByEdge = new Map<string, string[]>()
    for (const e of mainEdges) {
      if (e.caller === e.target || backPairs.has(pairKeyOf(e.caller, e.target))) continue
      const ek = edgeKeyOf(e.caller, e.target, e.protocol)
      const l1 = layerBy.get(e.caller)!
      const l2 = layerBy.get(e.target)!
      if (l2 - l1 > 1) {
        const chain: string[] = []
        for (let ml = l1 + 1; ml < l2; ml++) {
          const did = `dummy:${ek}:${ml}`
          colItems[ml]!.push({ kind: 'dummy', id: did })
          chain.push(did)
        }
        dummyChainByEdge.set(ek, chain)
      }
    }

    for (const col of colItems) {
      col.sort((a, b) => {
        if (a.kind !== b.kind) return a.kind === 'node' ? -1 : 1
        if (a.kind === 'node' && b.kind === 'node') {
          const ha = isHubSet.has(a.id) ? 1 : 0
          const hb = isHubSet.has(b.id) ? 1 : 0
          if (ha !== hb) return hb - ha
          const na = accMap.get(a.id)!
          const nb = accMap.get(b.id)!
          return nb.inRps + nb.outRps - (na.inRps + na.outRps) || a.id.localeCompare(b.id)
        }
        return 0
      })
    }

    const segNeighbors = new Map<string, Array<{ nb: string; w: number }>>()
    const addSeg = (u: string, v: string, w: number) => {
      if (!segNeighbors.has(u)) segNeighbors.set(u, [])
      if (!segNeighbors.has(v)) segNeighbors.set(v, [])
      segNeighbors.get(u)!.push({ nb: v, w })
      segNeighbors.get(v)!.push({ nb: u, w })
    }
    for (const e of mainEdges) {
      if (e.caller === e.target || backPairs.has(pairKeyOf(e.caller, e.target))) continue
      const ek = edgeKeyOf(e.caller, e.target, e.protocol)
      const w = 1 + Math.log1p(e.rps * 60)
      const chain = dummyChainByEdge.get(ek)
      if (!chain) {
        addSeg(e.caller, e.target, w)
      } else {
        let prev = e.caller
        for (const did of chain) {
          addSeg(prev, did, w * 1.4)
          prev = did
        }
        addSeg(prev, e.target, w * 1.4)
      }
    }

    const itemPos = new Map<string, number>()
    const refreshPos = () => {
      for (const col of colItems) {
        const denom = Math.max(col.length - 1, 1)
        col.forEach((it, idx) => {
          itemPos.set(it.id, col.length === 1 ? 0.5 : idx / denom)
        })
      }
    }
    refreshPos()

    for (let sw = 0; sw < 8; sw++) {
      const ltr = sw % 2 === 0
      const startL = ltr ? 1 : maxLayer - 1
      const endL = ltr ? maxLayer : 0
      const stepL = ltr ? 1 : -1
      for (let l = startL; ltr ? l <= endL : l >= endL; l += stepL) {
        const col = colItems[l]!
        const bary = new Map<string, number>()
        col.forEach((it, idx) => {
          const nbs = segNeighbors.get(it.id) || []
          let ws = 0
          let wt = 0
          for (const seg of nbs) {
            const p = itemPos.get(seg.nb)
            if (p !== undefined) {
              ws += p * seg.w
              wt += seg.w
            }
          }
          bary.set(it.id, wt > 0 ? ws / wt : idx / Math.max(col.length, 1))
        })
        col.sort((a, b) => (bary.get(a.id) || 0) - (bary.get(b.id) || 0))
        refreshPos()
      }
    }

    const numCols = colItems.length
    const colGap = numCols <= 2 ? 230 : numCols === 3 ? 170 : 140
    const padX = 34
    const headerH = 48
    const rowGap = 16
    const dummyH = 18

    const colHeights = colItems.map((col) => {
      let h = 0
      col.forEach((it, idx) => {
        if (idx > 0) h += it.kind === 'dummy' ? 8 : rowGap
        h += it.kind === 'dummy' ? dummyH : isHubSet.has(it.id) ? HUB_H : NODE_H
      })
      return h
    })

    const mainBodyH = Math.max(240, Math.max(...colHeights, 180) + 40)
    const width = Math.max(840, padX * 2 + numCols * HUB_W + Math.max(0, numCols - 1) * colGap)

    const layerHeaders = colItems.map((_, idx) => {
      const cx = padX + idx * (HUB_W + colGap) + NODE_W / 2
      let label = `БИЗНЕС-СЛОЙ ${idx}`
      if (numCols === 1) label = 'СЕРВИСЫ'
      else if (idx === 0) label = 'ТОЧКИ ВХОДА / ИНИЦИАТОРЫ'
      else if (idx === numCols - 1) label = 'ЦЕНТРАЛЬНЫЕ ХАБЫ И СТОКИ'
      else if (numCols === 3) label = 'БИЗНЕС-СЕРВИСЫ'
      return { x: cx, y: 22, label }
    })

    const nodeViews: DagNodeView[] = []
    const nodeByName = new Map<string, DagNodeView>()
    const dummyCoords = new Map<string, { x: number; y: number }>()
    const zones: DagZoneView[] = []
    const rightHubBaseBoxes: Array<{ x: number; y: number; h: number }> = []

    colItems.forEach((col, ci) => {
      const totalH = colHeights[ci]!
      let curY = headerH + (mainBodyH - totalH) / 2
      const baseX = padX + ci * (HUB_W + colGap)

      col.forEach((it, idx) => {
        if (idx > 0) curY += it.kind === 'dummy' ? 8 : rowGap
        if (it.kind === 'dummy') {
          dummyCoords.set(it.id, { x: baseX + NODE_W / 2, y: curY + dummyH / 2 })
          curY += dummyH
        } else {
          const hub = isHubSet.has(it.id)
          const acc = accMap.get(it.id)!
          const nv = makeNodeView(
            it.id,
            baseX,
            curY,
            ci,
            hub,
            hub ? `HUB · ${acc.callers.size}` : '',
          )
          if (hub && ci === numCols - 1) {
            rightHubBaseBoxes.push({ x: baseX, y: curY, h: nv.h })
          }
          nodeViews.push(nv)
          nodeByName.set(it.id, nv)
          curY += nv.h
        }
      })
    })

    if (rightHubBaseBoxes.length > 0) {
      const minY = Math.min(...rightHubBaseBoxes.map((b) => b.y)) - 26
      const maxY = Math.max(...rightHubBaseBoxes.map((b) => b.y + b.h)) + 11
      const minX = Math.min(...rightHubBaseBoxes.map((b) => b.x)) - 11
      zones.push({
        x: minX,
        y: minY,
        w: HUB_W + 22,
        h: maxY - minY,
        label: 'ЯДРО (ОБЩИЕ СЕРВИСЫ)',
        color: '#f59e0b',
      })
    }

    const waypointsByEdge = new Map<string, Array<{ x: number; y: number }>>()
    for (const [ek, chain] of dummyChainByEdge.entries()) {
      waypointsByEdge.set(
        ek,
        chain.map((did) => dummyCoords.get(did)!),
      )
    }

    let totalHeight = headerH + mainBodyH
    if (islandComps.length > 0) {
      const islandTop = totalHeight + 14
      let curX = padX + 14
      let curRowY = islandTop + 32

      for (const comp of islandComps) {
        comp.sort((a, b) => accMap.get(a)!.inCount - accMap.get(b)!.inCount || a.localeCompare(b))
        const compW = comp.length * NODE_W + (comp.length - 1) * 115
        if (curX + compW > width - padX && curX > padX + 20) {
          curX = padX + 14
          curRowY += NODE_H + 22
        }
        comp.forEach((name, idx) => {
          const nv = makeNodeView(name, curX + idx * (NODE_W + 115), curRowY, idx, false, '')
          nodeViews.push(nv)
          nodeByName.set(name, nv)
        })
        curX += compW + 52
      }

      const zoneH = curRowY - islandTop + NODE_H + 14
      zones.push({
        x: padX,
        y: islandTop,
        w: width - padX * 2,
        h: zoneH,
        label: 'ЛОКАЛЬНЫЕ ИЗОЛИРОВАННЫЕ СВЯЗКИ',
        color: '#64748b',
      })
      totalHeight = islandTop + zoneH + 18
    }

    const links = buildDynamicLinks(
      edges,
      nodeByName,
      nodeViews,
      waypointsByEdge,
      headerH,
      totalHeight,
    )

    return {
      width,
      height: totalHeight,
      layerHeaders,
      zones,
      halos: [] as DagHaloView[],
      nodes: nodeViews,
      links,
    }
  }

  // ── РЕЖИМ 2: Хабы в центре («Созвездия» / Hub-and-Spoke) ──
  if (layoutMode.value === 'hubs') {
    const { comps, undir } = splitConnectedComponents(allNames, edges)
    const mainNames: string[] = []
    const islands: string[][] = []
    comps.forEach((c, idx) => {
      if (idx === 0 || c.length >= 4) mainNames.push(...c)
      else islands.push(c)
    })

    const scored = mainNames
      .map((n) => {
        const a = accMap.get(n)!
        const deg = undir.get(n)?.size || 0
        const score = deg * 3 + Math.log1p((a.inRps + a.outRps) * 60)
        return {
          name: n,
          deg,
          score,
          flowDir: (a.inCount - a.outCount) / Math.max(deg, 1),
        }
      })
      .sort((a, b) => b.score - a.score)

    const maxHubs = mainNames.length > 25 ? 6 : 4
    const hubs = scored.filter((s) => s.deg >= 3).slice(0, maxHubs)
    if (hubs.length === 0 && scored.length > 0) hubs.push(scored[0]!)
    const hubSet = new Set(hubs.map((h) => h.name))
    hubs.sort((a, b) => a.flowDir - b.flowDir)

    const baseW = mainNames.length > 25 ? 1340 : 1140
    const baseH = mainNames.length > 25 ? 800 : 620
    const cx = baseW / 2
    const cy = baseH / 2

    const coords = new Map<string, { x: number; y: number }>()
    const scaleK = Math.max(1, Math.sqrt(mainNames.length / 15))
    const rx = (hubs.length <= 2 ? 210 : 255) * scaleK
    const ry = (hubs.length <= 2 ? 50 : 155) * scaleK

    hubs.forEach((h, i) => {
      let hx = cx
      let hy = cy
      if (hubs.length === 2) {
        hx = cx + (i === 0 ? -rx : rx)
      } else if (hubs.length === 3) {
        const pts: Array<[number, number]> = [
          [cx - rx, cy - 55],
          [cx - rx * 0.4, cy + 120],
          [cx + rx * 0.95, cy - 10],
        ]
        hx = pts[i]![0]
        hy = pts[i]![1]
      } else if (hubs.length > 3) {
        const t = i / (hubs.length - 1)
        hx = cx + (t - 0.5) * rx * 2.15
        const alt = (i % 2 === 0 ? -1 : 1) * (i === 0 || i === hubs.length - 1 ? 0.55 : 1)
        hy = cy + alt * ry
      }
      coords.set(h.name, { x: hx, y: hy })
    })

    const bridges = mainNames.filter((n) => !hubSet.has(n) && (undir.get(n)?.size || 0) >= 2)
    const leaves = mainNames.filter((n) => !hubSet.has(n) && (undir.get(n)?.size || 0) <= 1)

    for (let pass = 0; pass < 3; pass++) {
      bridges.forEach((n, idx) => {
        const nbs = Array.from(undir.get(n) || []).filter((nb) => coords.has(nb))
        if (nbs.length > 0) {
          const mx = nbs.reduce((s, nb) => s + coords.get(nb)!.x, 0) / nbs.length
          const my = nbs.reduce((s, nb) => s + coords.get(nb)!.y, 0) / nbs.length
          const jitterY = ((idx % 3) - 1) * 68
          const pushOut = nbs.length === 1 ? 190 : 0
          const dirX = mx >= cx ? 1 : -1
          coords.set(n, { x: mx + pushOut * dirX, y: my + jitterY })
        }
      })
    }
    bridges
      .filter((n) => !coords.has(n))
      .forEach((n, i) => {
        coords.set(n, { x: cx, y: cy + (i - 1) * 90 })
      })

    const leavesByParent = new Map<string, string[]>()
    for (const n of leaves) {
      const parent = Array.from(undir.get(n) || [])[0] || hubs[0]?.name || n
      if (!leavesByParent.has(parent)) leavesByParent.set(parent, [])
      leavesByParent.get(parent)!.push(n)
    }

    for (const [parent, list] of leavesByParent.entries()) {
      const p = coords.get(parent) || { x: cx, y: cy }
      let vx = p.x - cx
      let vy = p.y - cy
      if (Math.hypot(vx, vy) < 20) {
        vx = -1
        vy = 0
      }
      const baseAngle = Math.atan2(vy, vx)
      const spread = Math.min(Math.PI * 0.78, Math.max(0.42, (list.length - 1) * 0.34))
      const dist = 250
      list.forEach((ln, idx) => {
        const ang =
          list.length === 1 ? baseAngle : baseAngle - spread / 2 + (idx / (list.length - 1)) * spread
        coords.set(ln, {
          x: p.x + Math.cos(ang) * dist,
          y: p.y + Math.sin(ang) * (dist * 0.78),
        })
      })
    }

    const activeList = mainNames.map((n) => {
      const hub = hubSet.has(n)
      const pt = coords.get(n) || { x: cx, y: cy }
      return {
        name: n,
        isHub: hub,
        w: hub ? HUB_W : NODE_W,
        h: hub ? HUB_H : NODE_H,
        tx: pt.x,
        ty: pt.y,
        x: pt.x,
        y: pt.y,
      }
    })

    for (let iter = 0; iter < 110; iter++) {
      if (iter < 55) {
        const decay = 1 - iter / 55
        for (const a of activeList) {
          const k = (a.isHub ? 0.12 : 0.04) * decay
          a.x += (a.tx - a.x) * k
          a.y += (a.ty - a.y) * k
        }
      }
      let moved = false
      for (let i = 0; i < activeList.length; i++) {
        for (let j = i + 1; j < activeList.length; j++) {
          const a = activeList[i]!
          const b = activeList[j]!
          const minDx = (a.w + b.w) / 2 + 28
          const minDy = (a.h + b.h) / 2 + 20
          const dx = b.x - a.x
          const dy = b.y - a.y
          if (Math.abs(dx) < minDx && Math.abs(dy) < minDy) {
            moved = true
            const overlapX = minDx - Math.abs(dx)
            const overlapY = minDy - Math.abs(dy)
            const dirX = dx === 0 ? (i % 2 === 0 ? 1 : -1) : dx > 0 ? 1 : -1
            const dirY = dy === 0 ? (i % 2 === 0 ? 1 : -1) : dy > 0 ? 1 : -1
            if (overlapX < overlapY) {
              if (a.isHub && !b.isHub) b.x += dirX * overlapX
              else if (!a.isHub && b.isHub) a.x -= dirX * overlapX
              else {
                a.x -= dirX * overlapX * 0.52
                b.x += dirX * overlapX * 0.52
              }
            } else {
              if (a.isHub && !b.isHub) b.y += dirY * overlapY
              else if (!a.isHub && b.isHub) a.y -= dirY * overlapY
              else {
                a.y -= dirY * overlapY * 0.52
                b.y += dirY * overlapY * 0.52
              }
            }
          }
        }
      }
      if (iter >= 55 && !moved) break
    }

    let minX = Number.POSITIVE_INFINITY
    let minY = Number.POSITIVE_INFINITY
    let maxX = Number.NEGATIVE_INFINITY
    let maxY = Number.NEGATIVE_INFINITY
    for (const a of activeList) {
      minX = Math.min(minX, a.x - a.w / 2)
      maxX = Math.max(maxX, a.x + a.w / 2)
      minY = Math.min(minY, a.y - a.h / 2)
      maxY = Math.max(maxY, a.y + a.h / 2)
    }

    const pad = 42
    const shiftX = pad - minX
    const shiftY = pad + 18 - minY
    const width = Math.max(920, maxX - minX + pad * 2)
    let totalHeight = Math.max(320, maxY - minY + pad * 2 + 24)

    const nodeViews: DagNodeView[] = []
    const nodeByName = new Map<string, DagNodeView>()
    const halos: DagHaloView[] = []
    const zones: DagZoneView[] = []

    for (const a of activeList) {
      const deg = undir.get(a.name)?.size || 0
      const baseX = a.x + shiftX - a.w / 2
      const baseY = a.y + shiftY - a.h / 2
      const nv = makeNodeView(
        a.name,
        baseX,
        baseY,
        0,
        a.isHub,
        a.isHub ? `ЯДРО · ${deg}` : '',
      )
      if (a.isHub) {
        halos.push({
          cx: nv.x + nv.w / 2,
          cy: nv.y + nv.h / 2,
          r: Math.max(nv.w, nv.h) * 0.68,
        })
      }
      nodeViews.push(nv)
      nodeByName.set(a.name, nv)
    }

    if (islands.length > 0) {
      const topY = totalHeight + 6
      let curX = pad + 14
      let curRowY = topY + 32
      for (const comp of islands) {
        comp.sort((a, b) => accMap.get(a)!.inCount - accMap.get(b)!.inCount || a.localeCompare(b))
        const compW = comp.length * NODE_W + (comp.length - 1) * 110
        if (curX + compW > width - pad && curX > pad + 20) {
          curX = pad + 14
          curRowY += NODE_H + 20
        }
        comp.forEach((name, idx) => {
          const nv = makeNodeView(name, curX + idx * (NODE_W + 110), curRowY, idx, false, '')
          nodeViews.push(nv)
          nodeByName.set(name, nv)
        })
        curX += compW + 44
      }
      const zoneH = curRowY - topY + NODE_H + 14
      zones.push({
        x: pad,
        y: topY,
        w: width - pad * 2,
        h: zoneH,
        label: 'ИЗОЛИРОВАННЫЕ ПАРЫ НА ПЕРИФЕРИИ',
        color: '#64748b',
      })
      totalHeight = topY + zoneH + 18
    }

    const links = buildDynamicLinks(edges, nodeByName, nodeViews, null, 38, totalHeight)

    return {
      width,
      height: totalHeight,
      layerHeaders: [
        {
          x: width / 2,
          y: 22,
          label: 'ЦЕНТРАЛЬНЫЕ СЕРВИСЫ-ЯДРА В ЦЕНТРЕ · СПУТНИКИ НА ОРБИТАХ',
        },
      ],
      zones,
      halos,
      nodes: nodeViews,
      links,
    }
  }

  // ── РЕЖИМ 3: Фокус на сервисе (Ego-граф на 1–2 шага) ──
  let center = egoFocusNode.value
  if (!center || !accMap.has(center)) {
    if (selectedNode.value && accMap.has(selectedNode.value)) {
      center = selectedNode.value
    } else {
      center = sortedActiveServiceNames.value[0] || allNames[0] || ''
    }
  }

  const hop1In = new Set<string>()
  const hop1Out = new Set<string>()
  const hop2In = new Set<string>()
  const hop2Out = new Set<string>()

  for (const e of edges) {
    if (e.target === center && e.caller !== center) hop1In.add(e.caller)
    if (e.caller === center && e.target !== center) hop1Out.add(e.target)
  }

  if (egoHops.value === 2) {
    for (const e of edges) {
      if (
        hop1In.has(e.target) &&
        e.caller !== center &&
        !hop1In.has(e.caller) &&
        !hop1Out.has(e.caller)
      ) {
        hop2In.add(e.caller)
      }
      if (
        hop1Out.has(e.caller) &&
        e.target !== center &&
        !hop1Out.has(e.target) &&
        !hop1In.has(e.target)
      ) {
        hop2Out.add(e.target)
      }
    }
  }

  const egoCols = [
    { list: Array.from(hop2In), title: 'ВХОД (2 ШАГА)', isCenter: false },
    { list: Array.from(hop1In), title: `КТО ВЫЗЫВАЕТ (${hop1In.size})`, isCenter: false },
    { list: center ? [center] : [], title: 'ФОКУС-СЕРВИС', isCenter: true },
    { list: Array.from(hop1Out), title: `КОГО ВЫЗЫВАЕТ (${hop1Out.size})`, isCenter: false },
    { list: Array.from(hop2Out), title: 'ДАЛЬШЕ (2 ШАГА)', isCenter: false },
  ].filter((c) => c.list.length > 0)

  const keepSet = new Set<string>()
  for (const c of egoCols) {
    for (const n of c.list) keepSet.add(n)
    c.list.sort((a, b) => {
      const na = accMap.get(a)!
      const nb = accMap.get(b)!
      return nb.inRps + nb.outRps - (na.inRps + na.outRps) || a.localeCompare(b)
    })
  }

  const subEdges = edges.filter((e) => keepSet.has(e.caller) && keepSet.has(e.target))
  const numCols = Math.max(egoCols.length, 1)
  const colGap = 175
  const padX = 42
  const headerH = 42
  const rowGap = 18
  const maxRows = Math.max(...egoCols.map((c) => c.list.length), 1)
  const bodyH = Math.max(250, maxRows * (NODE_H + rowGap) + 32)
  const width = Math.max(860, padX * 2 + numCols * HUB_W + Math.max(0, numCols - 1) * colGap)
  const height = headerH + bodyH

  const layerHeaders = egoCols.map((c, idx) => ({
    x: padX + idx * (HUB_W + colGap) + HUB_W / 2,
    y: 22,
    label: c.title,
  }))

  const nodeViews: DagNodeView[] = []
  const nodeByName = new Map<string, DagNodeView>()
  const halos: DagHaloView[] = []

  egoCols.forEach((c, ci) => {
    const cardH = c.isCenter ? HUB_H + 4 : NODE_H
    const totalH = c.list.length * cardH + Math.max(0, c.list.length - 1) * rowGap
    const startY = headerH + (bodyH - totalH) / 2
    const colX = padX + ci * (HUB_W + colGap)

    c.list.forEach((name, ri) => {
      const baseX = c.isCenter ? colX - 4 : colX + (HUB_W - NODE_W) / 2
      const baseY = startY + ri * (cardH + rowGap)
      const nv = makeNodeView(
        name,
        baseX,
        baseY,
        ci,
        c.isCenter,
        c.isCenter ? 'ФОКУС' : '',
        c.isCenter ? 8 : 0,
        c.isCenter ? 4 : 0,
      )
      if (c.isCenter) {
        halos.push({ cx: nv.x + nv.w / 2, cy: nv.y + nv.h / 2, r: 92 })
      }
      nodeViews.push(nv)
      nodeByName.set(name, nv)
    })
  })

  const links = buildDynamicLinks(
    subEdges,
    nodeByName,
    nodeViews,
    null,
    headerH,
    height,
    subEdges.length <= 14,
  )

  return {
    width,
    height,
    layerHeaders,
    zones: [] as DagZoneView[],
    halos,
    nodes: nodeViews,
    links,
  }
})

// Подсветка и фокус элементов на графе
function isLinkFocused(lnk: DagEdgeView): boolean {
  if (hoveredEdgeKey.value) {
    return lnk.key === hoveredEdgeKey.value || lnk.pairKey === hoveredEdgeKey.value
  }
  if (hoveredNode.value) {
    return lnk.edge.caller === hoveredNode.value || lnk.edge.target === hoveredNode.value
  }
  if (selectedCaller.value && selectedTarget.value) {
    return (
      lnk.edge.caller === selectedCaller.value &&
      lnk.edge.target === selectedTarget.value &&
      (!selectedProtocol.value || lnk.edge.protocol === selectedProtocol.value)
    )
  }
  if (selectedNode.value) {
    return lnk.edge.caller === selectedNode.value || lnk.edge.target === selectedNode.value
  }
  return true
}

function isLinkSelected(lnk: DagEdgeView): boolean {
  return (
    Boolean(selectedCaller.value && selectedTarget.value) &&
    lnk.edge.caller === selectedCaller.value &&
    lnk.edge.target === selectedTarget.value &&
    (!selectedProtocol.value || lnk.edge.protocol === selectedProtocol.value)
  )
}

function isNodeFocused(nodeName: string): boolean {
  const links = dagLayout.value.links
  if (hoveredEdgeKey.value) {
    return links.some(
      (l) =>
        (l.key === hoveredEdgeKey.value || l.pairKey === hoveredEdgeKey.value) &&
        (l.edge.caller === nodeName || l.edge.target === nodeName),
    )
  }
  if (hoveredNode.value) {
    if (hoveredNode.value === nodeName) return true
    return links.some(
      (l) =>
        (l.edge.caller === hoveredNode.value && l.edge.target === nodeName) ||
        (l.edge.target === hoveredNode.value && l.edge.caller === nodeName),
    )
  }
  if (selectedCaller.value && selectedTarget.value) {
    return nodeName === selectedCaller.value || nodeName === selectedTarget.value
  }
  if (selectedNode.value) {
    if (selectedNode.value === nodeName) return true
    const edges = topology.value?.edges || []
    return edges.some(
      (e) =>
        (e.caller === selectedNode.value && e.target === nodeName) ||
        (e.target === selectedNode.value && e.caller === nodeName),
    )
  }
  return true
}

const orderedLinks = computed(() => {
  return [...dagLayout.value.links].sort((a, b) => {
    const scoreA = (isLinkSelected(a) ? 4 : 0) + (isLinkFocused(a) ? 2 : 0)
    const scoreB = (isLinkSelected(b) ? 4 : 0) + (isLinkFocused(b) ? 2 : 0)
    return scoreA - scoreB
  })
})

// ── Интерактив графа: Pan, Zoom, Drag узлов и Тултипы ───

let dragState:
  | {
      mode: 'pan'
      startX: number
      startY: number
      origPanX: number
      origPanY: number
    }
  | {
      mode: 'node'
      nodeName: string
      startX: number
      startY: number
      origDx: number
      origDy: number
      moved: boolean
      scaleRatio: number
    }
  | null = null

function clientToSvgScale(): number {
  // CTM, а не ширина: при max-height граф вписывается по высоте, и масштаб по ширине неверен.
  const ctm = svgRef.value?.getScreenCTM()
  return ctm?.a ? 1 / ctm.a / zoom.value : 1
}

function onCanvasMouseDown(ev: MouseEvent) {
  if (ev.button !== 0) return
  dragState = {
    mode: 'pan',
    startX: ev.clientX,
    startY: ev.clientY,
    origPanX: pan.x,
    origPanY: pan.y,
  }
}

function onNodeMouseDown(ev: MouseEvent, node: DagNodeView) {
  if (ev.button !== 0) return
  ev.stopPropagation()
  const cur = nodeOffsets[node.name] || { dx: 0, dy: 0 }
  dragState = {
    mode: 'node',
    nodeName: node.name,
    startX: ev.clientX,
    startY: ev.clientY,
    origDx: cur.dx,
    origDy: cur.dy,
    moved: false,
    scaleRatio: clientToSvgScale(),
  }
}

function onWindowMouseMove(ev: MouseEvent) {
  if (!dragState) return
  const dxPx = ev.clientX - dragState.startX
  const dyPx = ev.clientY - dragState.startY

  if (dragState.mode === 'pan') {
    const ratio = clientToSvgScale() * zoom.value
    pan.x = dragState.origPanX + dxPx * ratio
    pan.y = dragState.origPanY + dyPx * ratio
    return
  }

  if (Math.hypot(dxPx, dyPx) > 4) {
    dragState.moved = true
    tooltip.visible = false
  }
  if (dragState.moved) {
    nodeOffsets[dragState.nodeName] = {
      dx: dragState.origDx + dxPx * dragState.scaleRatio,
      dy: dragState.origDy + dyPx * dragState.scaleRatio,
    }
  }
}

function onWindowMouseUp() {
  if (dragState && dragState.mode === 'node' && !dragState.moved) {
    const targetName = dragState.nodeName
    if (layoutMode.value === 'ego') {
      egoFocusNode.value = targetName
      if (selectedNode.value !== targetName) {
        selectNode(targetName, false)
      }
    } else {
      selectNode(targetName, false)
    }
  }
  dragState = null
}

function onNodeDblClick(node: DagNodeView) {
  egoFocusNode.value = node.name
  setLayoutMode('ego')
  if (selectedNode.value !== node.name) {
    selectNode(node.name, false)
  }
  tooltip.visible = false
}

function setEgoCenter(name: string) {
  if (!name) return
  egoFocusNode.value = name
  resetGraphView()
  if (selectedNode.value !== name) {
    selectNode(name, false)
  }
}

function onGraphWheel(ev: WheelEvent) {
  if (!ev.ctrlKey && !ev.metaKey && !graphExpanded.value) return
  ev.preventDefault()
  const delta = ev.deltaY < 0 ? 1.12 : 0.89
  zoom.value = Math.min(2.4, Math.max(0.55, Number((zoom.value * delta).toFixed(2))))
}

function adjustZoom(factor: number) {
  zoom.value = Math.min(2.4, Math.max(0.55, Number((zoom.value * factor).toFixed(2))))
}

function resetGraphView() {
  zoom.value = 1
  pan.x = 0
  pan.y = 0
  for (const k of Object.keys(nodeOffsets)) {
    delete nodeOffsets[k]
  }
}

function updateTooltipPos(ev: MouseEvent) {
  const wrap = graphWrapRef.value
  if (!wrap) return
  const rect = wrap.getBoundingClientRect()
  const relX = ev.clientX - rect.left
  const relY = ev.clientY - rect.top
  tooltip.x = Math.min(Math.max(relX + 14, 12), Math.max(rect.width - 270, 12))
  tooltip.y = Math.max(relY - 12, 12)
}

function onEdgeEnter(ev: MouseEvent, lnk: DagEdgeView) {
  hoveredEdgeKey.value = lnk.key
  const e = lnk.edge
  tooltip.kind = 'edge'
  tooltip.title = `${e.caller} → ${e.target}`
  tooltip.subtitle = ''
  tooltip.protocol = e.protocol.toUpperCase()
  tooltip.lines = [
    { label: 'Поток', value: fmtBothRates(e.rps) },
    {
      label: 'Ошибки',
      value: `${(e.error_rate * 100).toFixed(2)}% (${fmtRate(e.error_rps, true)})`,
      tone: e.error_rate >= 0.01 ? 'var(--red)' : 'var(--green)',
    },
    {
      label: 'Upstream p50 / p95 / p99',
      value: `${fmtMs(e.p50_upstream_ms, true)} / ${fmtMs(e.p95_upstream_ms, true)} / ${fmtMs(e.p99_upstream_ms, true)}`,
    },
  ]
  tooltip.hint = 'Кликните для просмотра методов маршрута'
  tooltip.visible = true
  updateTooltipPos(ev)
}

function onNodeEnter(ev: MouseEvent, n: DagNodeView) {
  if (dragState) return
  hoveredNode.value = n.name
  tooltip.kind = 'node'
  tooltip.title = n.name
  tooltip.subtitle = n.title && n.title !== n.name ? n.title : ''
  tooltip.protocol = n.badge
  tooltip.lines = [
    {
      label: 'Входящий поток',
      value: n.inCount > 0 ? `${fmtBothRates(n.inRps)} (${n.callerCount} вх.)` : '— (источник)',
    },
    {
      label: 'Исходящий поток',
      value: n.outCount > 0 ? `${fmtBothRates(n.outRps)} (${n.targetCount} исх.)` : '— (конечный)',
    },
    {
      label: 'Доля ошибок / макс p95',
      value: `${(n.errRate * 100).toFixed(2)}% · ${fmtMs(n.p95Ms, true)}`,
      tone: n.errRate >= 0.01 ? 'var(--red)' : 'var(--green)',
    },
  ]
  tooltip.hint = 'Клик — методы · Двойной клик — Фокус · Перетаскивание — динамические связи'
  tooltip.visible = true
  updateTooltipPos(ev)
}

function onGraphElemLeave() {
  hoveredEdgeKey.value = ''
  hoveredNode.value = ''
  tooltip.visible = false
}

// ── Лидерборды (Топ нагрузки, Топ медленных, Топ ошибок) ─

const topLoadItems = computed(() => {
  return (globalMethods.value?.top_rps || []).slice(0, 6)
})

const topSlowItems = computed(() => {
  const fromMethods = (globalMethods.value?.top_slow || []).slice(0, 6)
  if (fromMethods.length > 0) {
    return { mode: 'methods' as const, items: fromMethods }
  }
  // Фолбэк на маршруты для исторических окон, где у бакетов ещё нет лейбла method
  const fromEdges: MonitoringMethodStat[] = [...(topology.value?.edges || [])]
    .filter((e) => e.p95_upstream_ms > 0)
    .sort((a, b) => b.p95_upstream_ms - a.p95_upstream_ms)
    .slice(0, 6)
    .map((e) => ({
      caller: e.caller,
      target: e.target,
      protocol: e.protocol,
      method: 'все методы маршрута',
      rps: e.rps,
      error_rps: e.error_rps,
      error_rate: e.error_rate,
      p50_upstream_ms: e.p50_upstream_ms,
      p95_upstream_ms: e.p95_upstream_ms,
      p99_upstream_ms: e.p99_upstream_ms,
    }))
  return { mode: 'edges' as const, items: fromEdges }
})

const topErrorItems = computed(() => {
  const allWithErr = (globalMethods.value?.methods || []).filter((m) => m.error_rps > 0)
  const base = allWithErr.length > 0 ? [...allWithErr] : [...(globalMethods.value?.top_errors || [])]
  base.sort((a, b) => {
    if (errSortMode.value === 'rate') {
      return b.error_rate - a.error_rate || b.error_rps - a.error_rps
    }
    return b.error_rps - a.error_rps || b.error_rate - a.error_rate
  })
  return base.slice(0, 6)
})

function primaryErrorCode(m: MonitoringMethodStat): string {
  const bad = (m.codes || []).find((c) => c.status === 'error')
  return bad ? bad.code : ''
}

function onTopItemClick(m: MonitoringMethodStat, isEdgeFallback = false) {
  if (isEdgeFallback) {
    const edge = (topology.value?.edges || []).find(
      (e) => e.caller === m.caller && e.target === m.target && e.protocol === m.protocol,
    )
    if (edge) selectEdge(edge, true)
    return
  }
  selectMethodRow(m, true)
}

// ── Инспектор маршрута, методы и таблицы ────────────────

const activeScopeMethods = computed<MonitoringMethodStat[]>(() => {
  if (selectedCaller.value && selectedTarget.value && scopedMethods.value) {
    return scopedMethods.value
  }
  const all = globalMethods.value?.methods || []
  if (selectedCaller.value && selectedTarget.value) {
    return all.filter(
      (m) =>
        m.caller === selectedCaller.value &&
        m.target === selectedTarget.value &&
        (!selectedProtocol.value || m.protocol === selectedProtocol.value),
    )
  }
  if (selectedNode.value) {
    return all.filter((m) => {
      if (selectedNodeDir.value === 'in') return m.target === selectedNode.value
      if (selectedNodeDir.value === 'out') return m.caller === selectedNode.value
      return m.caller === selectedNode.value || m.target === selectedNode.value
    })
  }
  return all
})

const filteredSortedMethods = computed(() => {
  const q = methodSearch.value.trim().toLowerCase()
  const filtered = activeScopeMethods.value.filter(
    (m) =>
      !q ||
      m.method.toLowerCase().includes(q) ||
      m.caller.toLowerCase().includes(q) ||
      m.target.toLowerCase().includes(q) ||
      m.protocol.toLowerCase().includes(q),
  )

  const dir = methodSortAsc.value ? 1 : -1
  return [...filtered].sort((a, b) => {
    let diff = 0
    switch (methodSortCol.value) {
      case 'error_rate':
        diff = a.error_rate - b.error_rate || a.error_rps - b.error_rps
        break
      case 'p50':
        diff = a.p50_upstream_ms - b.p50_upstream_ms
        break
      case 'p95':
        diff = a.p95_upstream_ms - b.p95_upstream_ms
        break
      case 'p99':
        diff = a.p99_upstream_ms - b.p99_upstream_ms
        break
      default:
        diff = a.rps - b.rps
    }
    if (diff !== 0) return diff * dir
    return b.rps - a.rps || a.method.localeCompare(b.method)
  })
})

const maxScopeMethodRps = computed(() => {
  return Math.max(...activeScopeMethods.value.map((m) => m.rps), 0.0001)
})

const filteredEdges = computed(() => {
  const all = topology.value?.edges || []
  const q = methodSearch.value.trim().toLowerCase()
  return all.filter((e) => {
    if (selectedCaller.value && selectedTarget.value) {
      if (e.caller !== selectedCaller.value || e.target !== selectedTarget.value) return false
      if (selectedProtocol.value && e.protocol !== selectedProtocol.value) return false
    } else if (selectedNode.value) {
      if (selectedNodeDir.value === 'in' && e.target !== selectedNode.value) return false
      if (selectedNodeDir.value === 'out' && e.caller !== selectedNode.value) return false
      if (e.caller !== selectedNode.value && e.target !== selectedNode.value) return false
    }
    if (!q) return true
    return (
      e.caller.toLowerCase().includes(q) ||
      e.target.toLowerCase().includes(q) ||
      e.protocol.toLowerCase().includes(q)
    )
  })
})

function toggleMethodSort(col: MethodSortCol) {
  if (methodSortCol.value === col) {
    methodSortAsc.value = !methodSortAsc.value
  } else {
    methodSortCol.value = col
    methodSortAsc.value = false
  }
}

const inspectorSummary = computed(() => {
  if (selectedMethod.value) {
    const m = selectedMethod.value
    return {
      rps: m.rps,
      errRps: m.error_rps,
      errRate: m.error_rate,
      p95: m.p95_upstream_ms,
      p99: m.p99_upstream_ms,
    }
  }
  const edges = filteredEdges.value
  if (selectedCaller.value || selectedTarget.value || selectedNode.value) {
    const rps = edges.reduce((s, e) => s + e.rps, 0)
    const errRps = edges.reduce((s, e) => s + e.error_rps, 0)
    const errRate = rps > 0 ? Math.min(errRps / rps, 1) : 0
    const p95 = edges.length ? Math.max(...edges.map((e) => e.p95_upstream_ms)) : 0
    const p99 = edges.length ? Math.max(...edges.map((e) => e.p99_upstream_ms)) : 0
    return { rps, errRps, errRate, p95, p99 }
  }
  const sum = topology.value?.summary
  return {
    rps: sum?.total_rps || 0,
    errRps: sum?.error_rps || 0,
    errRate: sum?.error_rate || 0,
    p95: sum?.p95_upstream_ms || 0,
    p99: sum?.p99_upstream_ms || 0,
  }
})

// ── Графики временных рядов с area-заливкой и hover ─────

function buildChartCoords(
  vals: number[],
  width: number,
  height: number,
  maxVal: number,
): Array<{ x: number; y: number }> {
  if (vals.length === 0) return []
  const denom = maxVal > 0 ? maxVal : 1
  return vals.map((v, idx) => {
    const x = vals.length === 1 ? width / 2 : (idx / (vals.length - 1)) * width
    const y = height - Math.min(Math.max(v, 0) / denom, 1) * (height - 16) - 7
    return { x, y }
  })
}

function coordsToPolyline(pts: Array<{ x: number; y: number }>): string {
  return pts.map((p) => `${p.x.toFixed(1)},${p.y.toFixed(1)}`).join(' ')
}

function coordsToArea(pts: Array<{ x: number; y: number }>, height: number): string {
  if (pts.length < 2) return ''
  const first = pts[0]!
  const last = pts[pts.length - 1]!
  const line = pts.map((p) => `L ${p.x.toFixed(1)} ${p.y.toFixed(1)}`).join(' ')
  return `M ${first.x.toFixed(1)} ${height - 4} ${line} L ${last.x.toFixed(1)} ${height - 4} Z`
}

const rpsChart = computed(() => {
  const pts = series.value?.rps_points || []
  const mult = rateUnit.value === 'rpm' ? 60 : 1
  const okRaw = pts.map((p) => p.ok_rps)
  const errRaw = pts.map((p) => p.err_rps)
  const maxRaw = Math.max(...okRaw, ...errRaw, 0.0001) * 1.16

  const okCoords = buildChartCoords(okRaw, 560, 145, maxRaw)
  const errCoords = buildChartCoords(errRaw, 560, 145, maxRaw)

  const hIdx =
    rpsHoverIdx.value !== null && rpsHoverIdx.value >= 0 && rpsHoverIdx.value < pts.length
      ? rpsHoverIdx.value
      : null
  const hPt = hIdx !== null ? pts[hIdx]! : null

  return {
    hasData: pts.length > 1,
    count: pts.length,
    maxLabel: fmtRate(maxRaw, true),
    unitMult: mult,
    okLine: coordsToPolyline(okCoords),
    okArea: coordsToArea(okCoords, 145),
    errLine: coordsToPolyline(errCoords),
    errArea: coordsToArea(errCoords, 145),
    firstTime: pts.length ? formatTs(toNum(pts[0]!.ts_unix)) : '',
    lastTime: pts.length ? formatTs(toNum(pts[pts.length - 1]!.ts_unix)) : '',
    hoverX: hIdx !== null ? (okCoords[hIdx]?.x ?? 0) : null,
    hoverText: hPt
      ? `${formatTs(toNum(hPt.ts_unix))} · OK ${fmtRate(hPt.ok_rps, true)} · Err ${fmtRate(hPt.err_rps, true)}`
      : '',
  }
})

const latencyChart = computed(() => {
  const pts = series.value?.latency_points || []
  const p99Up = pts.map((p) => p.p99_upstream_ms || 0)
  const p95Up = pts.map((p) => p.p95_upstream_ms)
  const p50Up = pts.map((p) => p.p50_upstream_ms)
  const p95Ov = pts.map((p) => p.p95_overhead_ms)
  const maxVal = Math.max(...p99Up, ...p95Up, ...p50Up, ...p95Ov, 0.5) * 1.15

  const p99Coords = buildChartCoords(p99Up, 560, 145, maxVal)
  const p95Coords = buildChartCoords(p95Up, 560, 145, maxVal)
  const p50Coords = buildChartCoords(p50Up, 560, 145, maxVal)
  const ovCoords = buildChartCoords(p95Ov, 560, 145, maxVal)

  const hIdx =
    latHoverIdx.value !== null && latHoverIdx.value >= 0 && latHoverIdx.value < pts.length
      ? latHoverIdx.value
      : null
  const hPt = hIdx !== null ? pts[hIdx]! : null

  return {
    hasData: pts.length > 1,
    count: pts.length,
    maxLabel: fmtMs(maxVal, true),
    p99UpLine: coordsToPolyline(p99Coords),
    p95UpLine: coordsToPolyline(p95Coords),
    p95UpArea: coordsToArea(p95Coords, 145),
    p50UpLine: coordsToPolyline(p50Coords),
    p95OvLine: coordsToPolyline(ovCoords),
    firstTime: pts.length ? formatTs(toNum(pts[0]!.ts_unix)) : '',
    lastTime: pts.length ? formatTs(toNum(pts[pts.length - 1]!.ts_unix)) : '',
    hoverX: hIdx !== null ? (p95Coords[hIdx]?.x ?? 0) : null,
    hoverText: hPt
      ? `${formatTs(toNum(hPt.ts_unix))} · p95 ${fmtZeroMs(hPt.p95_upstream_ms)} · p50 ${fmtZeroMs(hPt.p50_upstream_ms)} · Spine ${fmtZeroMs(hPt.p95_overhead_ms)}`
      : '',
  }
})

function onChartMouseMove(ev: MouseEvent, totalPts: number, target: 'rps' | 'lat') {
  if (totalPts <= 1) return
  const el = ev.currentTarget as SVGSVGElement
  const rect = el.getBoundingClientRect()
  if (!rect.width) return
  const ratio = Math.min(1, Math.max(0, (ev.clientX - rect.left) / rect.width))
  const idx = Math.round(ratio * (totalPts - 1))
  if (target === 'rps') rpsHoverIdx.value = idx
  else latHoverIdx.value = idx
}

function codeBadgeClass(c: MonitoringCodeStat): string {
  if (c.status === 'error') return 'badge-red'
  return 'badge-muted'
}

function onKeyDown(ev: KeyboardEvent) {
  if (ev.key === 'Escape' && graphExpanded.value) {
    graphExpanded.value = false
  }
}

function onVisibilityChange() {
  if (!document.hidden) {
    void loadAll()
  }
}

onMounted(() => {
  readUrlState()
  window.addEventListener('mousemove', onWindowMouseMove)
  window.addEventListener('mouseup', onWindowMouseUp)
  window.addEventListener('keydown', onKeyDown)
  document.addEventListener('visibilitychange', onVisibilityChange)
  void loadAll()
  timer = setInterval(() => {
    if (!document.hidden && !loadInFlight) {
      void loadAll()
    }
  }, 12000)
})

onUnmounted(() => {
  window.removeEventListener('mousemove', onWindowMouseMove)
  window.removeEventListener('mouseup', onWindowMouseUp)
  window.removeEventListener('keydown', onKeyDown)
  document.removeEventListener('visibilitychange', onVisibilityChange)
  if (timer) clearInterval(timer)
})
</script>

<template>
  <div>
    <!-- Шапка страницы -->
    <div class="page-header">
      <div>
        <h1 class="page-title">Карта межсервисных вызовов и наблюдаемость</h1>
        <p class="page-subtitle">
          Живая топология потоков <code class="mono">caller → target → method</code>, лидерборды
          узких мест и раздельное измерение накладных расходов шины
        </p>
      </div>

      <div class="toolbar-group">
        <!-- Единицы измерения RPM / RPS -->
        <div class="seg-group" title="Единицы интенсивности потока">
          <button
            type="button"
            :class="['seg-btn', rateUnit === 'rpm' ? 'active' : '']"
            @click="setUnit('rpm')"
          >
            RPM
          </button>
          <button
            type="button"
            :class="['seg-btn', rateUnit === 'rps' ? 'active' : '']"
            @click="setUnit('rps')"
          >
            RPS
          </button>
        </div>

        <!-- Временное окно -->
        <div class="seg-group">
          <button
            v-for="w in (['5m', '15m', '1h', '24h'] as const)"
            :key="w"
            type="button"
            :class="['seg-btn mono', windowVal === w ? 'active' : '']"
            @click="setWindow(w)"
          >
            {{ w }}
          </button>
        </div>

        <button type="button" class="btn" @click="loadAll">
          {{ loading ? '...' : 'Обновить' }}
        </button>
      </div>
    </div>

    <div v-if="loadError" class="alert-error">{{ loadError }}</div>

    <div v-if="loading && !topology" class="card">
      <div class="empty-state">Загрузка метрик и карты вызовов...</div>
    </div>

    <div v-else-if="topology && !topology.prometheus_configured" class="alert-info">
      Переменная <code class="mono">PROMETHEUS_URL</code> не задана в
      <code class="mono">spine-core</code>. Метрики уже экспортируются каждым подом роутера на
      <code class="mono">:3003/metrics</code>; укажите <code class="mono">PROMETHEUS_URL</code> для
      отрисовки карты связей и детализации методов.
    </div>

    <div v-else-if="topology && !topology.prometheus_available" class="alert-error">
      Не удалось получить метрики из Prometheus:
      {{ topology.error_message || 'сервер недоступен' }}
    </div>

    <template v-if="topology && topology.prometheus_configured && topology.prometheus_available">
      <!-- Верхние KPI-карточки -->
      <div class="kpi-grid">
        <div class="kpi-card">
          <div class="kpi-label">Суммарный поток ({{ rateUnit.toUpperCase() }})</div>
          <div class="kpi-value mono">{{ fmtRate(topology.summary?.total_rps) }}</div>
          <div class="kpi-sub">
            Связей: {{ topology.edges.length }} · In-flight:
            {{ Math.round(topology.summary?.active_requests || 0) }}
          </div>
        </div>

        <div class="kpi-card">
          <div class="kpi-label">Доля ошибок</div>
          <div
            class="kpi-value mono"
            :style="{
              color: (topology.summary?.error_rate || 0) > 0.01 ? 'var(--red)' : 'var(--green)',
            }"
          >
            {{ ((topology.summary?.error_rate || 0) * 100).toFixed(2) }}%
          </div>
          <div class="kpi-sub mono">
            Сбоев: {{ fmtRate(topology.summary?.error_rps) }}
          </div>
        </div>

        <div class="kpi-card">
          <div class="kpi-label">Upstream Duration (сервисы)</div>
          <div class="kpi-value mono">p95 {{ fmtZeroMs(topology.summary?.p95_upstream_ms) }}</div>
          <div class="kpi-sub mono">
            p50 {{ fmtZeroMs(topology.summary?.p50_upstream_ms) }} · p99
            {{ fmtZeroMs(topology.summary?.p99_upstream_ms) }}
          </div>
        </div>

        <div class="kpi-card highlight">
          <div class="kpi-label">Proxy Overhead (сама шина Spine)</div>
          <div class="kpi-value mono" style="color: #34d399">
            p95 {{ fmtZeroMs(topology.summary?.p95_overhead_ms) }}
          </div>
          <div class="kpi-sub mono">
            p50 {{ fmtZeroMs(topology.summary?.p50_overhead_ms) }} · p99
            {{ fmtZeroMs(topology.summary?.p99_overhead_ms) }}
          </div>
        </div>
      </div>

      <!-- Интерактивный DAG-граф потоков -->
      <div :class="['card graph-card', graphExpanded ? 'graph-expanded' : '']">
        <div class="graph-toolbar">
          <div class="toolbar-group">
            <span style="font-weight: 650; font-size: 14.5px">Топология вызовов</span>

            <!-- Переключатель режимов раскладки -->
            <div class="seg-group seg-sm" title="Режим расположения сервисов на карте">
              <button
                type="button"
                :class="['seg-btn', layoutMode === 'flow' ? 'active' : '']"
                title="Умный поток слева направо с выделением хабов и обходными коридорами"
                @click="setLayoutMode('flow')"
              >
                Поток
              </button>
              <button
                type="button"
                :class="['seg-btn', layoutMode === 'hubs' ? 'active' : '']"
                title="Центральные сервисы-ядра в центре, спутники на орбитах"
                @click="setLayoutMode('hubs')"
              >
                Хабы
              </button>
              <button
                type="button"
                :class="['seg-btn', layoutMode === 'ego' ? 'active' : '']"
                title="Фокус вокруг выбранного сервиса на 1–2 шага"
                @click="setLayoutMode('ego')"
              >
                Фокус
              </button>
            </div>

            <template v-if="selectedCaller && selectedTarget">
              <span class="badge badge-blue mono">
                {{ selectedCaller }} → {{ selectedTarget }}
                <template v-if="selectedProtocol">({{ selectedProtocol.toUpperCase() }})</template>
              </span>
              <button type="button" class="btn btn-sm" @click="scrollToInspector">
                Методы ↓
              </button>
              <button type="button" class="btn btn-sm" @click="clearSelection">Сбросить ✕</button>
            </template>
            <template v-else-if="selectedNode">
              <span class="badge badge-blue mono">Сервис: {{ selectedNode }}</span>
              <button type="button" class="btn btn-sm" @click="scrollToInspector">
                Методы ↓
              </button>
              <button type="button" class="btn btn-sm" @click="clearSelection">Сбросить ✕</button>
            </template>
          </div>

          <div class="toolbar-group">
            <!-- Фильтр фонового шума -->
            <button
              type="button"
              :class="['btn btn-sm mono', hideLowTraffic ? 'btn-active-toggle' : '']"
              title="Скрыть редкие фоновые запросы < 0.1 rpm (связи с ошибками ≥ 5% остаются)"
              @click="hideLowTraffic = !hideLowTraffic"
            >
              &ge;0.1 rpm
            </button>

            <!-- Раскраска дуг -->
            <div class="seg-group seg-sm" title="Режим раскраски связей">
              <button
                type="button"
                :class="['seg-btn', colorMode === 'health' ? 'active' : '']"
                @click="colorMode = 'health'"
              >
                Здоровье
              </button>
              <button
                type="button"
                :class="['seg-btn', colorMode === 'latency' ? 'active' : '']"
                @click="colorMode = 'latency'"
              >
                Задержки
              </button>
              <button
                type="button"
                :class="['seg-btn', colorMode === 'protocol' ? 'active' : '']"
                @click="colorMode = 'protocol'"
              >
                Протокол
              </button>
            </div>

            <!-- Подписи на дугах -->
            <div class="seg-group seg-sm" title="Метки на связях">
              <button
                type="button"
                :class="['seg-btn', labelMode === 'auto' ? 'active' : '']"
                @click="labelMode = 'auto'"
              >
                Авто
              </button>
              <button
                type="button"
                :class="['seg-btn', labelMode === 'all' ? 'active' : '']"
                @click="labelMode = 'all'"
              >
                Все
              </button>
              <button
                type="button"
                :class="['seg-btn', labelMode === 'none' ? 'active' : '']"
                @click="labelMode = 'none'"
              >
                Скрыть
              </button>
            </div>

            <!-- Управление потоком и зумом -->
            <button
              type="button"
              class="btn btn-sm"
              title="Пауза / запуск анимации трафика"
              @click="flowPaused = !flowPaused"
            >
              {{ flowPaused ? '▶ Поток' : '⏸ Поток' }}
            </button>

            <div class="seg-group seg-sm">
              <button type="button" class="seg-btn mono" title="Отдалить" @click="adjustZoom(0.85)">
                −
              </button>
              <button
                type="button"
                class="seg-btn mono"
                title="Сбросить масштаб и позиции узлов"
                @click="resetGraphView"
              >
                {{ Math.round(zoom * 100) }}%
              </button>
              <button
                type="button"
                class="seg-btn mono"
                title="Приблизить"
                @click="adjustZoom(1.18)"
              >
                +
              </button>
            </div>

            <button
              type="button"
              class="btn btn-sm"
              @click="graphExpanded = !graphExpanded"
            >
              {{ graphExpanded ? 'Свернуть' : '⛶ Развернуть' }}
            </button>
          </div>
        </div>

        <!-- Контекстная подпанель для режима «Фокус» -->
        <div
          v-if="topology.edges.length > 0 && layoutMode === 'ego'"
          class="graph-subbar"
        >
          <div class="ego-pills-row">
            <span class="graph-subbar-hint">Центр:</span>
            <select
              v-if="sortedActiveServiceNames.length > 8"
              class="ego-select mono"
              :value="egoFocusNode || selectedNode || sortedActiveServiceNames[0]"
              @change="setEgoCenter(($event.target as HTMLSelectElement).value)"
            >
              <option v-for="sn in sortedActiveServiceNames" :key="`opt-${sn}`" :value="sn">
                {{ sn }}
              </option>
            </select>
            <button
              v-for="sn in sortedActiveServiceNames.slice(0, 8)"
              :key="`ego-${sn}`"
              type="button"
              :class="[
                'ego-pill mono',
                (egoFocusNode || selectedNode || sortedActiveServiceNames[0]) === sn
                  ? 'active'
                  : '',
              ]"
              @click="setEgoCenter(sn)"
            >
              {{ sn }}
            </button>
          </div>
          <div class="seg-group seg-xs" title="Глубина окружения выбранного сервиса">
            <button
              type="button"
              :class="['seg-btn', egoHops === 1 ? 'active' : '']"
              @click="egoHops = 1"
            >
              1 шаг
            </button>
            <button
              type="button"
              :class="['seg-btn', egoHops === 2 ? 'active' : '']"
              @click="egoHops = 2"
            >
              2 шага
            </button>
          </div>
        </div>

        <div v-if="topology.edges.length === 0" class="empty-state">
          За выбранное окно ({{ windowVal }}) вызовов через роутер не зафиксировано.
        </div>

        <div v-else-if="filteredTopologyEdges.length === 0" class="empty-state">
          Все вызовы за окно ({{ windowVal }}) ниже порога <code class="mono">0.1 rpm</code>.
          <button
            type="button"
            class="btn btn-sm"
            style="margin-left: 10px"
            @click="hideLowTraffic = false"
          >
            Показать все вызовы
          </button>
        </div>

        <div
          v-else
          ref="graphWrapRef"
          class="graph-canvas-wrap"
          @mousedown="onCanvasMouseDown"
          @wheel="onGraphWheel"
        >
          <svg
            ref="svgRef"
            :viewBox="`0 0 ${dagLayout.width} ${dagLayout.height}`"
            :class="['dag-svg', flowPaused ? 'flow-paused' : '']"
          >
            <defs>
              <pattern id="spineDotGrid" width="24" height="24" patternUnits="userSpaceOnUse">
                <circle cx="2" cy="2" r="1" fill="#293752" opacity="0.55" />
              </pattern>
              <radialGradient id="spineAmbientGlow" cx="50%" cy="45%" r="55%">
                <stop offset="0%" stop-color="#3b82f6" stop-opacity="0.08" />
                <stop offset="100%" stop-color="#0b0f17" stop-opacity="0" />
              </radialGradient>
              <linearGradient id="spineNodeFill" x1="0" y1="0" x2="0" y2="1">
                <stop offset="0%" stop-color="#172033" />
                <stop offset="100%" stop-color="#0f1624" />
              </linearGradient>
              <linearGradient id="spineHubFill" x1="0" y1="0" x2="0" y2="1">
                <stop offset="0%" stop-color="#23293d" />
                <stop offset="100%" stop-color="#13192a" />
              </linearGradient>
              <linearGradient id="spineNodeSelectedFill" x1="0" y1="0" x2="0" y2="1">
                <stop offset="0%" stop-color="#1d2c4a" />
                <stop offset="100%" stop-color="#121b2e" />
              </linearGradient>
            </defs>

            <rect
              x="-2000"
              y="-2000"
              :width="dagLayout.width + 4000"
              :height="dagLayout.height + 4000"
              fill="url(#spineDotGrid)"
            />
            <rect x="0" y="0" :width="dagLayout.width" :height="dagLayout.height" fill="url(#spineAmbientGlow)" />

            <g
              :transform="`translate(${pan.x + (dagLayout.width * (1 - zoom)) / 2}, ${pan.y + (dagLayout.height * (1 - zoom)) / 2}) scale(${zoom})`"
            >
              <!-- Фоновые архитектурные зоны (ядро общих сервисов / изолированные связки) -->
              <g v-for="(zn, zIdx) in dagLayout.zones" :key="`zn-${zIdx}`">
                <rect
                  :x="zn.x"
                  :y="zn.y"
                  :width="zn.w"
                  :height="zn.h"
                  rx="13"
                  :fill="zn.color"
                  fill-opacity="0.055"
                  :stroke="zn.color"
                  stroke-opacity="0.36"
                  stroke-dasharray="6 5"
                  stroke-width="1.3"
                />
                <text
                  :x="zn.x + 13"
                  :y="zn.y + 17"
                  :fill="zn.color"
                  font-size="10"
                  font-weight="700"
                  letter-spacing="0.07em"
                >
                  {{ zn.label }}
                </text>
              </g>

              <!-- Орбиты центральных ядер (в режимах «Хабы» и «Фокус») -->
              <circle
                v-for="(hl, hIdx) in dagLayout.halos"
                :key="`hl-${hIdx}`"
                :cx="hl.cx"
                :cy="hl.cy"
                :r="hl.r"
                fill="#f59e0b"
                fill-opacity="0.04"
                stroke="#f59e0b"
                stroke-opacity="0.22"
                stroke-dasharray="4 6"
              />

              <!-- Подписи колонок слоёв -->
              <text
                v-for="(lh, idx) in dagLayout.layerHeaders"
                :key="`lh-${idx}`"
                :x="lh.x"
                :y="lh.y || 22"
                text-anchor="middle"
                fill="#64748b"
                font-size="10.5"
                font-weight="600"
                letter-spacing="0.08em"
              >
                {{ lh.label }}
              </text>

              <!-- Дуги вызовов с динамическим креплением к 4 сторонам карточек -->
              <g
                v-for="lnk in orderedLinks"
                :key="lnk.key"
                class="dag-edge-group"
                :opacity="isLinkFocused(lnk) ? 1 : 0.14"
                @mousedown.stop
                @mouseenter="onEdgeEnter($event, lnk)"
                @mousemove="updateTooltipPos"
                @mouseleave="onGraphElemLeave"
                @click.stop="selectEdge(lnk.edge, false)"
              >
                <!-- Широкая невидимая зона для удобного клика и наведения -->
                <path :d="lnk.path" fill="none" stroke="transparent" stroke-width="18" />

                <!-- Мягкий ореол выбранной или аварийной дуги -->
                <path
                  v-if="isLinkSelected(lnk) || lnk.edge.error_rate >= 0.05"
                  :d="lnk.path"
                  fill="none"
                  :stroke="lnk.color"
                  :stroke-width="lnk.strokeW + 5"
                  stroke-opacity="0.18"
                  stroke-linecap="round"
                />

                <!-- Базовая линия -->
                <path
                  :d="lnk.path"
                  fill="none"
                  :stroke="lnk.color"
                  :stroke-width="lnk.strokeW"
                  :stroke-opacity="isLinkSelected(lnk) ? 0.92 : 0.46"
                  stroke-linecap="round"
                  class="dag-edge-line"
                />

                <!-- Бегущие импульсы живого трафика -->
                <path
                  v-if="isLinkFocused(lnk)"
                  :d="lnk.path"
                  fill="none"
                  :stroke="lnk.color"
                  :stroke-width="Math.max(2, lnk.strokeW * 0.78)"
                  stroke-dasharray="6 20"
                  stroke-linecap="round"
                  class="edge-flow-anim"
                  :style="{ '--flow-dur': lnk.flowDur }"
                />

                <!-- Направленный наконечник-стрелка на выбранной грани целевого узла -->
                <polygon
                  :points="lnk.arrowPoints"
                  :fill="lnk.color"
                  class="dag-edge-dot"
                />

                <!-- Чистая капсула с метрикой на дуге -->
                <g
                  v-if="lnk.showLabel || isLinkSelected(lnk) || hoveredEdgeKey === lnk.key"
                  :transform="`translate(${lnk.labelX}, ${lnk.labelY})`"
                >
                  <rect
                    :x="-lnk.labelW / 2"
                    y="-10.5"
                    :width="lnk.labelW"
                    height="21"
                    rx="10.5"
                    fill="#0b0f17"
                    fill-opacity="0.92"
                    :stroke="isLinkSelected(lnk) ? lnk.color : '#293752'"
                    :stroke-width="isLinkSelected(lnk) ? 1.5 : 1"
                  />
                  <text
                    x="0"
                    y="0.5"
                    text-anchor="middle"
                    dominant-baseline="central"
                    fill="#dce6f5"
                    font-size="11"
                    font-family="ui-monospace, SFMono-Regular, Menlo, monospace"
                  >
                    {{ lnk.labelText }}
                  </text>
                </g>
              </g>

              <!-- Карточки узлов (сервисов) -->
              <g
                v-for="node in dagLayout.nodes"
                :key="node.name"
                class="dag-node-group"
                :transform="`translate(${node.x}, ${node.y})`"
                :opacity="isNodeFocused(node.name) ? 1 : 0.2"
                @mousedown="onNodeMouseDown($event, node)"
                @dblclick.stop="onNodeDblClick(node)"
                @mouseenter="onNodeEnter($event, node)"
                @mousemove="updateTooltipPos"
                @mouseleave="onGraphElemLeave"
              >
                <!-- Пульсирующий ореол для сервисов с высокой долей ошибок -->
                <rect
                  v-if="node.critical"
                  x="-4"
                  y="-4"
                  :width="node.w + 8"
                  :height="node.h + 8"
                  rx="14"
                  fill="none"
                  stroke="#ef4444"
                  stroke-width="1.8"
                  class="node-pulse-halo"
                />

                <!-- Основной корпус карточки -->
                <rect
                  x="0"
                  y="0"
                  :width="node.w"
                  :height="node.h"
                  rx="11"
                  :class="[
                    'dag-node-card',
                    selectedNode === node.name ? 'is-selected' : '',
                    node.critical ? 'is-critical' : '',
                    node.isHub ? 'is-hub' : '',
                  ]"
                  :fill="
                    selectedNode === node.name
                      ? 'url(#spineNodeSelectedFill)'
                      : node.isHub
                        ? 'url(#spineHubFill)'
                        : 'url(#spineNodeFill)'
                  "
                  :stroke="
                    selectedNode === node.name
                      ? '#60a5fa'
                      : node.critical
                        ? '#ef4444'
                        : node.isHub
                          ? '#f59e0b'
                          : '#2b3a55'
                  "
                  :stroke-width="
                    selectedNode === node.name || node.critical || node.isHub ? 1.9 : 1.2
                  "
                />

                <!-- Левая цветовая полоска здоровья -->
                <rect
                  x="3.5"
                  y="11"
                  width="3"
                  :height="node.h - 22"
                  rx="1.5"
                  :fill="node.statusColor"
                />

                <!-- Точка статуса и название сервиса -->
                <circle cx="17" cy="22" r="4" :fill="node.statusColor" />
                <text
                  x="27"
                  y="22.5"
                  dominant-baseline="central"
                  fill="#eef4fc"
                  font-size="12.5"
                  font-weight="600"
                  font-family="ui-monospace, SFMono-Regular, Menlo, monospace"
                >
                  {{ node.shortName }}
                </text>

                <!-- Бейдж типа узла (K8S / EXT / SRC / HUB) -->
                <rect
                  :x="node.w - node.badgeW - 9"
                  y="12.5"
                  :width="node.badgeW"
                  height="17"
                  rx="4.5"
                  :fill="
                    node.badgeTone === 'hub' || node.badgeTone === 'ext'
                      ? 'rgba(245, 158, 11, 0.18)'
                      : node.badgeTone === 'k8s'
                        ? 'rgba(59, 130, 246, 0.15)'
                        : 'rgba(148, 163, 184, 0.13)'
                  "
                />
                <text
                  :x="node.w - 9 - node.badgeW / 2"
                  y="21.5"
                  text-anchor="middle"
                  dominant-baseline="central"
                  :fill="
                    node.badgeTone === 'hub' || node.badgeTone === 'ext'
                      ? '#fbbf24'
                      : node.badgeTone === 'k8s'
                        ? '#60a5fa'
                        : '#94a3b8'
                  "
                  font-size="10"
                  font-weight="700"
                  font-family="ui-monospace, SFMono-Regular, Menlo, monospace"
                >
                  {{ node.badge }}
                </text>

                <!-- Нижняя строка мини-метрик узла -->
                <text
                  x="14"
                  :y="node.h - 17"
                  dominant-baseline="central"
                  fill="#93a3bf"
                  font-size="11.2"
                  font-family="ui-monospace, SFMono-Regular, Menlo, monospace"
                >
                  {{ node.subText }}
                </text>

                <text
                  v-if="node.errText"
                  :x="node.w - 10"
                  :y="node.h - 17"
                  text-anchor="end"
                  dominant-baseline="central"
                  :fill="node.statusColor"
                  font-size="11.2"
                  font-weight="700"
                  font-family="ui-monospace, SFMono-Regular, Menlo, monospace"
                >
                  {{ node.errText }}
                </text>
              </g>
            </g>
          </svg>

          <!-- Плавающий тултип -->
          <Transition name="tooltip-fade">
            <div
              v-if="tooltip.visible"
              class="graph-tooltip"
              :style="{ left: `${tooltip.x}px`, top: `${tooltip.y}px` }"
            >
              <div class="graph-tooltip-head">
                <div>
                  <div class="mono" style="font-weight: 650; color: #fff">{{ tooltip.title }}</div>
                  <div
                    v-if="tooltip.subtitle"
                    style="font-size: 11.5px; color: var(--text-muted); margin-top: 1px"
                  >
                    {{ tooltip.subtitle }}
                  </div>
                </div>
                <span class="badge badge-blue mono">{{ tooltip.protocol }}</span>
              </div>
              <div class="graph-tooltip-rows">
                <div v-for="(ln, idx) in tooltip.lines" :key="idx" class="graph-tooltip-row">
                  <span>{{ ln.label }}</span>
                  <span class="mono" :style="{ color: ln.tone || 'var(--text)' }">
                    {{ ln.value }}
                  </span>
                </div>
              </div>
              <div class="graph-tooltip-hint">{{ tooltip.hint }}</div>
            </div>
          </Transition>

          <!-- Нижняя строка легенды -->
          <div class="graph-footer-bar">
            <div class="graph-legend">
              <template v-if="colorMode === 'protocol'">
                <span><i style="background: #3b82f6"></i>HTTP</span>
                <span><i style="background: #8b5cf6"></i>gRPC</span>
              </template>
              <template v-else-if="colorMode === 'latency'">
                <span><i style="background: #10b981"></i>&lt; 250 ms</span>
                <span><i style="background: #f59e0b"></i>250 ms – 1 s</span>
                <span><i style="background: #ef4444"></i>&ge; 1 s</span>
              </template>
              <template v-else>
                <span><i style="background: #3b82f6"></i>HTTP OK</span>
                <span><i style="background: #8b5cf6"></i>gRPC OK</span>
                <span><i style="background: #f59e0b"></i>&ge;1% err / &ge;1s</span>
                <span><i style="background: #ef4444"></i>&ge;5% ошибок</span>
              </template>
              <span><i class="legend-hub-box"></i>Хаб (HUB)</span>
            </div>
            <div class="graph-hint-text">
              Клик — методы · Двойной клик — Фокус · Перетаскивание — динамическое переключение
              сторон связи
            </div>
          </div>
        </div>
      </div>

      <!-- 3 карточки-лидерборда (Топ нагрузки, Топ медленных, Топ ошибок) -->
      <div v-if="topology.edges.length > 0" class="tops-grid">
        <!-- 1. Топ по нагрузке -->
        <div class="card top-card">
          <div class="top-card-header">
            <div>
              <div class="top-card-title">Топ по нагрузке</div>
              <div class="top-card-sub">Самые вызываемые методы шины</div>
            </div>
            <span class="badge badge-blue mono">{{ rateUnit.toUpperCase() }}</span>
          </div>

          <div v-if="topLoadItems.length === 0" class="empty-state" style="padding: 20px 10px">
            Нет данных по методам
          </div>
          <div v-else class="top-list">
            <div
              v-for="item in topLoadItems"
              :key="`load-${methodKeyOf(item)}`"
              :class="[
                'top-row',
                selectedMethod && methodKeyOf(selectedMethod) === methodKeyOf(item)
                  ? 'active'
                  : '',
              ]"
              @mouseenter="hoveredEdgeKey = edgeKeyOf(item.caller, item.target, item.protocol)"
              @mouseleave="hoveredEdgeKey = ''"
              @click="onTopItemClick(item, false)"
            >
              <div class="top-row-top">
                <span class="mono top-route">
                  {{ item.caller }} <span class="muted-arrow">→</span>
                  <strong>{{ item.target }}</strong>
                </span>
                <span class="mono top-metric" style="color: #60a5fa">
                  {{ fmtRate(item.rps, true) }}
                </span>
              </div>
              <div class="top-row-mid mono" :title="item.method">
                <span :class="['proto-mini', item.protocol === 'grpc' ? 'grpc' : 'http']">
                  {{ item.protocol }}
                </span>
                <span class="truncate">{{ item.method }}</span>
              </div>
              <div class="mini-bar-track">
                <div
                  class="mini-bar-fill"
                  :style="{
                    width: `${Math.max(6, Math.round((item.rps / (topLoadItems[0]?.rps || 1)) * 100))}%`,
                    background: '#3b82f6',
                  }"
                ></div>
              </div>
            </div>
          </div>
        </div>

        <!-- 2. Топ медленных запросов -->
        <div class="card top-card">
          <div class="top-card-header">
            <div>
              <div class="top-card-title">Топ медленных запросов</div>
              <div class="top-card-sub">
                {{
                  topSlowItems.mode === 'methods'
                    ? 'Ранжирование методов по Upstream p95'
                    : 'По маршрутам (ожидание бакетов методов)'
                }}
              </div>
            </div>
            <span class="badge badge-amber mono">p95 / p99</span>
          </div>

          <div
            v-if="topSlowItems.items.length === 0"
            class="empty-state"
            style="padding: 20px 10px"
          >
            Нет данных о задержках
          </div>
          <div v-else class="top-list">
            <div
              v-for="item in topSlowItems.items"
              :key="`slow-${methodKeyOf(item)}`"
              :class="[
                'top-row',
                selectedMethod && methodKeyOf(selectedMethod) === methodKeyOf(item)
                  ? 'active'
                  : '',
              ]"
              @mouseenter="hoveredEdgeKey = edgeKeyOf(item.caller, item.target, item.protocol)"
              @mouseleave="hoveredEdgeKey = ''"
              @click="onTopItemClick(item, topSlowItems.mode === 'edges')"
            >
              <div class="top-row-top">
                <span class="mono top-route">
                  {{ item.caller }} <span class="muted-arrow">→</span>
                  <strong>{{ item.target }}</strong>
                </span>
                <span class="mono top-metric" :style="{ color: latencyColor(item.p95_upstream_ms) }">
                  p95 {{ fmtMs(item.p95_upstream_ms, true) }}
                </span>
              </div>
              <div class="top-row-mid mono" :title="item.method">
                <span :class="['proto-mini', item.protocol === 'grpc' ? 'grpc' : 'http']">
                  {{ item.protocol }}
                </span>
                <span class="truncate">{{ item.method }}</span>
                <span class="top-p99-tag">p99 {{ fmtMs(item.p99_upstream_ms, true) }}</span>
              </div>
              <div class="mini-bar-track">
                <div
                  class="mini-bar-fill"
                  :style="{
                    width: `${Math.max(6, Math.round((item.p95_upstream_ms / (topSlowItems.items[0]?.p95_upstream_ms || 1)) * 100))}%`,
                    background: latencyColor(item.p95_upstream_ms),
                  }"
                ></div>
              </div>
            </div>
          </div>
        </div>

        <!-- 3. Топ по ошибкам -->
        <div class="card top-card">
          <div class="top-card-header">
            <div>
              <div class="top-card-title">Топ по ошибкам</div>
              <div class="top-card-sub">Ручки со сбоями и кодами отказа</div>
            </div>
            <div class="seg-group seg-xs">
              <button
                type="button"
                :class="['seg-btn', errSortMode === 'count' ? 'active' : '']"
                @click="errSortMode = 'count'"
              >
                Поток
              </button>
              <button
                type="button"
                :class="['seg-btn', errSortMode === 'rate' ? 'active' : '']"
                @click="errSortMode = 'rate'"
              >
                %
              </button>
            </div>
          </div>

          <div v-if="topErrorItems.length === 0" class="empty-state" style="padding: 20px 10px">
            За окно {{ windowVal }} ошибок не зафиксировано
          </div>
          <div v-else class="top-list">
            <div
              v-for="item in topErrorItems"
              :key="`err-${methodKeyOf(item)}`"
              :class="[
                'top-row',
                selectedMethod && methodKeyOf(selectedMethod) === methodKeyOf(item)
                  ? 'active'
                  : '',
              ]"
              @mouseenter="hoveredEdgeKey = edgeKeyOf(item.caller, item.target, item.protocol)"
              @mouseleave="hoveredEdgeKey = ''"
              @click="onTopItemClick(item, false)"
            >
              <div class="top-row-top">
                <span class="mono top-route">
                  {{ item.caller }} <span class="muted-arrow">→</span>
                  <strong>{{ item.target }}</strong>
                </span>
                <span class="mono top-metric" style="color: #f87171">
                  {{ (item.error_rate * 100).toFixed(1) }}% · {{ fmtRate(item.error_rps, true) }}
                </span>
              </div>
              <div class="top-row-mid mono" :title="item.method">
                <span :class="['proto-mini', item.protocol === 'grpc' ? 'grpc' : 'http']">
                  {{ item.protocol }}
                </span>
                <span class="truncate">{{ item.method }}</span>
                <span v-if="primaryErrorCode(item)" class="err-code-pill">
                  {{ primaryErrorCode(item) }}
                </span>
              </div>
              <div class="mini-bar-track">
                <div
                  class="mini-bar-fill"
                  :style="{
                    width: `${Math.max(6, Math.round(item.error_rate * 100))}%`,
                    background: '#ef4444',
                  }"
                ></div>
              </div>
            </div>
          </div>
        </div>
      </div>

      <!-- Детальный Инспектор маршрута, графики временных рядов и таблица конкретных методов -->
      <div
        ref="inspectorRef"
        :class="[
          'card inspector-card',
          selectedCaller || selectedNode || selectedMethod ? 'inspector-focused' : '',
        ]"
      >
        <!-- Хлебные крошки и KPI выбранного среза -->
        <div class="inspector-header">
          <div>
            <div class="breadcrumbs mono">
              <button
                type="button"
                :class="['crumb-btn', !selectedCaller && !selectedNode ? 'current' : '']"
                @click="clearSelection"
              >
                Вся шина
              </button>

              <template v-if="selectedCaller && selectedTarget">
                <span class="crumb-sep">/</span>
                <button
                  type="button"
                  :class="['crumb-btn', !selectedMethod ? 'current' : '']"
                  @click="clearMethodFocus"
                >
                  {{ selectedCaller }} → {{ selectedTarget }}
                  <template v-if="selectedProtocol">
                    ({{ selectedProtocol.toUpperCase() }})
                  </template>
                </button>
              </template>

              <template v-else-if="selectedNode">
                <span class="crumb-sep">/</span>
                <button
                  type="button"
                  :class="['crumb-btn', !selectedMethod ? 'current' : '']"
                  @click="clearMethodFocus"
                >
                  Сервис: {{ selectedNode }}
                </button>
              </template>

              <template v-if="selectedMethod">
                <span class="crumb-sep">/</span>
                <span class="crumb-current">{{ selectedMethod.method }}</span>
              </template>
            </div>

            <div class="inspector-title-row">
              <h2 class="inspector-title">
                <template v-if="selectedMethod">
                  Метод <code class="mono">{{ selectedMethod.method }}</code> на маршруте
                  <code class="mono">{{ selectedMethod.caller }} → {{ selectedMethod.target }}</code>
                </template>
                <template v-else-if="selectedCaller && selectedTarget">
                  Детализация маршрута
                  <code class="mono">{{ selectedCaller }} → {{ selectedTarget }}</code>
                </template>
                <template v-else-if="selectedNode">
                  Вызовы сервиса <code class="mono">{{ selectedNode }}</code>
                </template>
                <template v-else>Все маршруты и методы шины</template>
              </h2>

              <!-- Фильтр направления при выборе узла -->
              <div v-if="selectedNode && !selectedMethod" class="seg-group seg-xs">
                <button
                  type="button"
                  :class="['seg-btn', selectedNodeDir === 'all' ? 'active' : '']"
                  @click="
                    selectedNodeDir = 'all';
                    loadSeriesOnly()
                  "
                >
                  Все
                </button>
                <button
                  type="button"
                  :class="['seg-btn', selectedNodeDir === 'in' ? 'active' : '']"
                  @click="
                    selectedNodeDir = 'in';
                    loadSeriesOnly()
                  "
                >
                  Входящие
                </button>
                <button
                  type="button"
                  :class="['seg-btn', selectedNodeDir === 'out' ? 'active' : '']"
                  @click="
                    selectedNodeDir = 'out';
                    loadSeriesOnly()
                  "
                >
                  Исходящие
                </button>
              </div>
            </div>
          </div>

          <div class="toolbar-group">
            <span class="stat-chip mono">
              Поток: <strong>{{ fmtRate(inspectorSummary.rps, true) }}</strong>
            </span>
            <span class="stat-chip mono">
              Ошибки:
              <strong
                :style="{
                  color: inspectorSummary.errRate >= 0.01 ? 'var(--red)' : 'var(--green)',
                }"
              >
                {{ (inspectorSummary.errRate * 100).toFixed(2) }}%
              </strong>
            </span>
            <span v-if="inspectorSummary.p95 > 0" class="stat-chip mono">
              p95: <strong>{{ fmtMs(inspectorSummary.p95, true) }}</strong>
            </span>
            <button
              v-if="selectedCaller || selectedNode || selectedMethod"
              type="button"
              class="btn btn-sm"
              @click="clearSelection"
            >
              Сбросить фильтр
            </button>
          </div>
        </div>

        <!-- Векторные графики временных рядов для текущего выбора -->
        <div v-if="series && series.prometheus_available" class="charts-grid">
          <div class="chart-box">
            <div class="chart-head">
              <span style="font-weight: 600">
                Динамика потока ({{ rateUnit.toUpperCase() }}: OK vs Ошибки)
              </span>
              <span class="mono chart-readout">
                {{ rpsChart.hoverText || `max ${rpsChart.maxLabel}` }}
              </span>
            </div>

            <div v-if="!rpsChart.hasData" class="empty-state" style="padding: 28px 12px">
              Недостаточно точек за выбранное окно
            </div>
            <template v-else>
              <svg
                viewBox="0 0 560 145"
                preserveAspectRatio="none"
                class="series-svg"
                @mousemove="onChartMouseMove($event, rpsChart.count, 'rps')"
                @mouseleave="rpsHoverIdx = null"
              >
                <defs>
                  <linearGradient id="okAreaGrad" x1="0" y1="0" x2="0" y2="1">
                    <stop offset="0%" stop-color="#10b981" stop-opacity="0.26" />
                    <stop offset="100%" stop-color="#10b981" stop-opacity="0" />
                  </linearGradient>
                  <linearGradient id="errAreaGrad" x1="0" y1="0" x2="0" y2="1">
                    <stop offset="0%" stop-color="#ef4444" stop-opacity="0.28" />
                    <stop offset="100%" stop-color="#ef4444" stop-opacity="0" />
                  </linearGradient>
                </defs>
                <line
                  x1="0"
                  y1="72"
                  x2="560"
                  y2="72"
                  stroke="#1f2a3d"
                  stroke-dasharray="4 4"
                  vector-effect="non-scaling-stroke"
                />
                <path :d="rpsChart.okArea" fill="url(#okAreaGrad)" />
                <path :d="rpsChart.errArea" fill="url(#errAreaGrad)" />
                <polyline
                  fill="none"
                  stroke="#10b981"
                  stroke-width="2"
                  vector-effect="non-scaling-stroke"
                  :points="rpsChart.okLine"
                />
                <polyline
                  fill="none"
                  stroke="#ef4444"
                  stroke-width="2"
                  vector-effect="non-scaling-stroke"
                  :points="rpsChart.errLine"
                />
                <line
                  v-if="rpsChart.hoverX !== null"
                  :x1="rpsChart.hoverX"
                  y1="0"
                  :x2="rpsChart.hoverX"
                  y2="145"
                  stroke="#94a3b8"
                  stroke-width="1"
                  stroke-dasharray="3 3"
                  vector-effect="non-scaling-stroke"
                />
              </svg>
              <div class="chart-foot">
                <span>{{ rpsChart.firstTime }}</span>
                <span>
                  <span style="color: #10b981">● OK</span> ·
                  <span style="color: #ef4444">● Ошибки</span>
                </span>
                <span>{{ rpsChart.lastTime }}</span>
              </div>
            </template>
          </div>

          <div class="chart-box">
            <div class="chart-head">
              <span style="font-weight: 600">Задержки: Upstream vs Spine Overhead</span>
              <span class="mono chart-readout">
                {{ latencyChart.hoverText || `max ${latencyChart.maxLabel}` }}
              </span>
            </div>

            <div v-if="!latencyChart.hasData" class="empty-state" style="padding: 28px 12px">
              Недостаточно точек о задержках для выбранного фильтра
            </div>
            <template v-else>
              <svg
                viewBox="0 0 560 145"
                preserveAspectRatio="none"
                class="series-svg"
                @mousemove="onChartMouseMove($event, latencyChart.count, 'lat')"
                @mouseleave="latHoverIdx = null"
              >
                <defs>
                  <linearGradient id="latAreaGrad" x1="0" y1="0" x2="0" y2="1">
                    <stop offset="0%" stop-color="#60a5fa" stop-opacity="0.22" />
                    <stop offset="100%" stop-color="#60a5fa" stop-opacity="0" />
                  </linearGradient>
                </defs>
                <line
                  x1="0"
                  y1="72"
                  x2="560"
                  y2="72"
                  stroke="#1f2a3d"
                  stroke-dasharray="4 4"
                  vector-effect="non-scaling-stroke"
                />
                <path :d="latencyChart.p95UpArea" fill="url(#latAreaGrad)" />
                <polyline
                  fill="none"
                  stroke="#f59e0b"
                  stroke-width="1.3"
                  stroke-opacity="0.7"
                  vector-effect="non-scaling-stroke"
                  :points="latencyChart.p99UpLine"
                />
                <polyline
                  fill="none"
                  stroke="#60a5fa"
                  stroke-width="2"
                  vector-effect="non-scaling-stroke"
                  :points="latencyChart.p95UpLine"
                />
                <polyline
                  fill="none"
                  stroke="#94a3b8"
                  stroke-width="1.5"
                  stroke-dasharray="4 3"
                  vector-effect="non-scaling-stroke"
                  :points="latencyChart.p50UpLine"
                />
                <polyline
                  fill="none"
                  stroke="#34d399"
                  stroke-width="2"
                  vector-effect="non-scaling-stroke"
                  :points="latencyChart.p95OvLine"
                />
                <line
                  v-if="latencyChart.hoverX !== null"
                  :x1="latencyChart.hoverX"
                  y1="0"
                  :x2="latencyChart.hoverX"
                  y2="145"
                  stroke="#94a3b8"
                  stroke-width="1"
                  stroke-dasharray="3 3"
                  vector-effect="non-scaling-stroke"
                />
              </svg>
              <div class="chart-foot">
                <span>{{ latencyChart.firstTime }}</span>
                <span class="chart-legend-inline">
                  <span style="color: #60a5fa">● p95</span>
                  <span style="color: #f59e0b">● p99</span>
                  <span style="color: #94a3b8">-- p50</span>
                  <span style="color: #34d399">● Spine p95</span>
                </span>
                <span>{{ latencyChart.lastTime }}</span>
              </div>
            </template>
          </div>
        </div>

        <!-- Переключатель вкладок таблиц (Конкретные методы / Сводка по связям) + Поиск -->
        <div class="toolbar" style="margin-top: 16px; margin-bottom: 12px">
          <div class="seg-group">
            <button
              type="button"
              :class="['seg-btn', inspectorTab === 'methods' ? 'active' : '']"
              @click="inspectorTab = 'methods'"
            >
              Конкретные методы ({{ filteredSortedMethods.length }})
            </button>
            <button
              type="button"
              :class="['seg-btn', inspectorTab === 'edges' ? 'active' : '']"
              @click="inspectorTab = 'edges'"
            >
              Связи сервисов ({{ filteredEdges.length }})
            </button>
          </div>

          <input
            v-model="methodSearch"
            type="text"
            class="input"
            style="width: 270px; max-width: 100%"
            placeholder="Поиск по методу, пути, сервису..."
          />
        </div>

        <!-- Таблица конкретных методов / эндпоинтов -->
        <Transition name="fade-fast" mode="out-in">
        <div v-if="inspectorTab === 'methods'" key="methods" class="table-wrap">
          <div v-if="filteredSortedMethods.length === 0" class="empty-state">
            Методы по заданному фильтру не найдены
          </div>
          <table v-else class="data-table">
            <thead>
              <tr>
                <th>Маршрут</th>
                <th>Протокол · Метод / Путь</th>
                <th class="sortable-th" @click="toggleMethodSort('rps')">
                  Нагрузка ({{ rateUnit.toUpperCase() }})
                  <span v-if="methodSortCol === 'rps'">{{ methodSortAsc ? '↑' : '↓' }}</span>
                </th>
                <th class="sortable-th" @click="toggleMethodSort('error_rate')">
                  Ошибки
                  <span v-if="methodSortCol === 'error_rate'">
                    {{ methodSortAsc ? '↑' : '↓' }}
                  </span>
                </th>
                <th class="sortable-th" @click="toggleMethodSort('p50')">
                  p50
                  <span v-if="methodSortCol === 'p50'">{{ methodSortAsc ? '↑' : '↓' }}</span>
                </th>
                <th class="sortable-th" @click="toggleMethodSort('p95')">
                  p95
                  <span v-if="methodSortCol === 'p95'">{{ methodSortAsc ? '↑' : '↓' }}</span>
                </th>
                <th class="sortable-th" @click="toggleMethodSort('p99')">
                  p99
                  <span v-if="methodSortCol === 'p99'">{{ methodSortAsc ? '↑' : '↓' }}</span>
                </th>
                <th>Коды ответов</th>
              </tr>
            </thead>
            <tbody>
              <tr
                v-for="m in filteredSortedMethods"
                :key="methodKeyOf(m)"
                :class="{
                  'row-selected':
                    selectedMethod !== null && methodKeyOf(selectedMethod) === methodKeyOf(m),
                }"
                style="cursor: pointer"
                @mouseenter="hoveredEdgeKey = edgeKeyOf(m.caller, m.target, m.protocol)"
                @mouseleave="hoveredEdgeKey = ''"
                @click="selectMethodRow(m, false)"
              >
                <td class="mono" style="white-space: nowrap">
                  <span style="font-weight: 600">{{ m.caller }}</span>
                  <span class="muted-arrow"> → </span>
                  <span style="font-weight: 600; color: #60a5fa">{{ m.target }}</span>
                </td>
                <td class="mono">
                  <div style="display: flex; align-items: center; gap: 7px">
                    <span
                      :class="['badge', m.protocol === 'grpc' ? 'badge-purple' : 'badge-blue']"
                    >
                      {{ m.protocol.toUpperCase() }}
                    </span>
                    <span style="word-break: break-all; font-weight: 500">{{ m.method }}</span>
                  </div>
                </td>
                <td class="mono" style="min-width: 140px; white-space: nowrap">
                  <div>{{ fmtRate(m.rps, true) }}</div>
                  <div class="mini-bar-track" style="margin-top: 5px">
                    <div
                      class="mini-bar-fill"
                      :style="{
                        width: `${Math.max(5, Math.round((m.rps / maxScopeMethodRps) * 100))}%`,
                        background: '#3b82f6',
                      }"
                    ></div>
                  </div>
                </td>
                <td class="mono" style="white-space: nowrap">
                  <span :class="['badge', m.error_rate > 0.01 ? 'badge-red' : 'badge-green']">
                    {{ (m.error_rate * 100).toFixed(2) }}%
                  </span>
                </td>
                <td class="mono" style="white-space: nowrap; color: var(--text-muted)">
                  {{ fmtMs(m.p50_upstream_ms) }}
                </td>
                <td
                  class="mono"
                  :style="{
                    whiteSpace: 'nowrap',
                    fontWeight: m.p95_upstream_ms >= 250 ? 600 : 400,
                    color:
                      m.p95_upstream_ms >= 1000
                        ? 'var(--red)'
                        : m.p95_upstream_ms >= 250
                          ? 'var(--amber)'
                          : 'var(--text)',
                  }"
                >
                  {{ fmtMs(m.p95_upstream_ms) }}
                </td>
                <td class="mono" style="white-space: nowrap; color: var(--text-muted)">
                  {{ fmtMs(m.p99_upstream_ms) }}
                </td>
                <td class="mono">
                  <div style="display: flex; flex-wrap: wrap; gap: 5px">
                    <span
                      v-for="c in m.codes || []"
                      :key="`${c.status}-${c.code}`"
                      :class="['badge', codeBadgeClass(c)]"
                    >
                      {{ c.code }}: {{ (c.share * 100).toFixed(c.share >= 0.1 ? 0 : 1) }}%
                    </span>
                  </div>
                </td>
              </tr>
            </tbody>
          </table>
        </div>

        <!-- Сводная таблица связей caller -> target -->
        <div v-else key="edges" class="table-wrap">
          <div v-if="filteredEdges.length === 0" class="empty-state">Связи не найдены</div>
          <table v-else class="data-table">
            <thead>
              <tr>
                <th>Caller (источник)</th>
                <th>Target (назначение)</th>
                <th>Протокол</th>
                <th>Поток ({{ rateUnit.toUpperCase() }})</th>
                <th>Ошибки</th>
                <th>Upstream p50</th>
                <th>Upstream p95</th>
                <th>Upstream p99</th>
              </tr>
            </thead>
            <tbody>
              <tr
                v-for="e in filteredEdges"
                :key="edgeKeyOf(e.caller, e.target, e.protocol)"
                :class="{
                  'row-selected':
                    selectedCaller === e.caller &&
                    selectedTarget === e.target &&
                    (!selectedProtocol || selectedProtocol === e.protocol),
                }"
                style="cursor: pointer"
                @mouseenter="hoveredEdgeKey = edgeKeyOf(e.caller, e.target, e.protocol)"
                @mouseleave="hoveredEdgeKey = ''"
                @click="selectEdge(e, false)"
              >
                <td class="mono" style="font-weight: 600">{{ e.caller }}</td>
                <td class="mono" style="font-weight: 600; color: #60a5fa">{{ e.target }}</td>
                <td>
                  <span :class="['badge', e.protocol === 'grpc' ? 'badge-purple' : 'badge-blue']">
                    {{ e.protocol.toUpperCase() }}
                  </span>
                </td>
                <td class="mono">{{ fmtRate(e.rps, true) }}</td>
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
        </Transition>
      </div>
    </template>
  </div>
</template>

<style scoped>
.seg-group {
  display: inline-flex;
  align-items: center;
  background: var(--bg);
  border: 1px solid var(--border-strong);
  border-radius: var(--radius-sm);
  padding: 2px;
  gap: 2px;
}

.seg-btn {
  border: none;
  background: transparent;
  color: var(--text-muted);
  height: 30px;
  padding: 0 11px;
  border-radius: 4px;
  font-size: 12.5px;
  font-weight: 500;
  cursor: pointer;
  white-space: nowrap;
  transition:
    background 0.14s ease,
    color 0.14s ease,
    transform 0.1s ease;
}

.seg-btn:hover {
  color: var(--text);
}

.seg-btn:active {
  transform: scale(0.96);
}

.seg-btn.active {
  background: var(--accent);
  color: #fff;
}

.seg-group.seg-sm .seg-btn {
  height: 24px;
  padding: 0 9px;
  font-size: 11.8px;
}

.seg-group.seg-xs .seg-btn {
  height: 22px;
  padding: 0 8px;
  font-size: 11px;
}

/* ── Граф ── */
.graph-card {
  margin-bottom: 16px;
  padding: 14px 16px 12px;
}

.graph-card.graph-expanded {
  position: fixed;
  inset: 14px;
  z-index: 95;
  margin: 0;
  display: flex;
  flex-direction: column;
  box-shadow: 0 28px 80px rgba(0, 0, 0, 0.78);
}

.graph-toolbar {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 10px;
  flex-wrap: wrap;
  margin-bottom: 12px;
}

.graph-subbar {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 10px;
  flex-wrap: wrap;
  padding: 7px 11px;
  margin-bottom: 10px;
  background: var(--bg);
  border: 1px solid var(--border);
  border-radius: 7px;
  font-size: 12px;
}

.graph-subbar-hint {
  color: var(--text-muted);
  font-size: 12px;
  flex-shrink: 0;
}

.ego-pills-row {
  display: flex;
  align-items: center;
  gap: 6px;
  flex-wrap: wrap;
  min-width: 0;
}

.ego-pill {
  border: 1px solid var(--border-strong);
  background: transparent;
  color: var(--text-muted);
  height: 24px;
  padding: 0 9px;
  border-radius: 5px;
  font-size: 11.5px;
  cursor: pointer;
  transition:
    background 0.14s ease,
    color 0.14s ease,
    border-color 0.14s ease;
}

.ego-pill:hover {
  color: var(--text);
  border-color: #4b6591;
}

.ego-pill.active {
  background: var(--accent);
  border-color: var(--accent);
  color: #fff;
}

.ego-select {
  height: 24px;
  padding: 0 8px;
  border-radius: 5px;
  border: 1px solid var(--border-strong);
  background: var(--card);
  color: var(--text);
  font-size: 11.5px;
}

.btn-active-toggle {
  background: rgba(59, 130, 246, 0.18);
  border-color: var(--accent);
  color: #93c5fd;
}

.graph-canvas-wrap {
  position: relative;
  border: 1px solid var(--border);
  border-radius: 9px;
  background: #0a0e17;
  overflow: hidden;
  cursor: grab;
  user-select: none;
}

.graph-canvas-wrap:active {
  cursor: grabbing;
}

.graph-expanded .graph-canvas-wrap {
  flex: 1;
  display: flex;
  flex-direction: column;
}

.dag-svg {
  width: 100%;
  max-height: 540px;
  display: block;
}

.graph-expanded .dag-svg {
  max-height: none;
  flex: 1;
  height: 100%;
}

.dag-edge-group {
  cursor: pointer;
  transition: opacity 0.16s ease;
}

.dag-node-group {
  cursor: pointer;
  transition: opacity 0.16s ease;
}

.dag-edge-line {
  transition:
    stroke 0.2s ease,
    stroke-opacity 0.16s ease;
}

.dag-edge-dot {
  transition: fill 0.2s ease;
}

.dag-node-card {
  transition:
    stroke 0.16s ease,
    stroke-width 0.16s ease;
}

.dag-node-group:hover .dag-node-card:not(.is-selected):not(.is-critical):not(.is-hub) {
  stroke: #4b6591;
}

.graph-legend i.legend-hub-box {
  border-radius: 3px;
  background: rgba(245, 158, 11, 0.25);
  border: 1px solid #f59e0b;
}

@keyframes spineFlowDash {
  to {
    stroke-dashoffset: -52;
  }
}

.edge-flow-anim {
  animation: spineFlowDash var(--flow-dur, 1.6s) linear infinite;
}

.flow-paused .edge-flow-anim {
  animation-play-state: paused;
}

@keyframes spineHaloPulse {
  0%,
  100% {
    stroke-opacity: 0.22;
  }
  50% {
    stroke-opacity: 0.72;
  }
}

.node-pulse-halo {
  animation: spineHaloPulse 2.1s ease-in-out infinite;
}

.flow-paused .node-pulse-halo {
  animation-play-state: paused;
}

.graph-tooltip {
  position: absolute;
  pointer-events: none;
  min-width: 245px;
  max-width: 310px;
  background: rgba(15, 22, 36, 0.96);
  border: 1px solid var(--border-strong);
  border-radius: 9px;
  padding: 10px 12px;
  box-shadow: 0 14px 36px rgba(0, 0, 0, 0.6);
  z-index: 25;
}

.tooltip-fade-enter-active {
  transition:
    opacity 0.12s var(--ease-out),
    transform 0.12s var(--ease-out);
}

.tooltip-fade-leave-active {
  transition:
    opacity 0.08s ease,
    transform 0.08s ease;
}

.tooltip-fade-enter-from,
.tooltip-fade-leave-to {
  opacity: 0;
  transform: translateY(3px) scale(0.98);
}

.graph-tooltip-head {
  display: flex;
  align-items: flex-start;
  justify-content: space-between;
  gap: 10px;
  padding-bottom: 7px;
  border-bottom: 1px solid var(--border);
  margin-bottom: 7px;
}

.graph-tooltip-rows {
  display: flex;
  flex-direction: column;
  gap: 5px;
  font-size: 12px;
}

.graph-tooltip-row {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 10px;
  color: var(--text-muted);
}

.graph-tooltip-hint {
  margin-top: 8px;
  padding-top: 6px;
  border-top: 1px solid var(--border);
  font-size: 11px;
  color: var(--text-dim);
}

.graph-footer-bar {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  flex-wrap: wrap;
  padding: 8px 12px;
  border-top: 1px solid var(--border);
  background: rgba(18, 24, 38, 0.85);
  font-size: 11.5px;
  color: var(--text-muted);
}

.graph-legend {
  display: flex;
  align-items: center;
  gap: 14px;
  flex-wrap: wrap;
}

.graph-legend span {
  display: inline-flex;
  align-items: center;
  gap: 6px;
}

.graph-legend i {
  width: 9px;
  height: 9px;
  border-radius: 999px;
  display: inline-block;
}

.graph-hint-text {
  color: var(--text-dim);
  font-size: 11.5px;
}

/* ── Лидерборды (Топы) ── */
.tops-grid {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(min(100%, 330px), 1fr));
  gap: 14px;
  margin-bottom: 16px;
}

.top-card {
  padding: 15px 16px;
  display: flex;
  flex-direction: column;
}

.top-card-header {
  display: flex;
  align-items: flex-start;
  justify-content: space-between;
  gap: 10px;
  padding-bottom: 10px;
  margin-bottom: 10px;
  border-bottom: 1px solid var(--border);
}

.top-card-title {
  font-weight: 650;
  font-size: 14px;
}

.top-card-sub {
  font-size: 11.8px;
  color: var(--text-muted);
  margin-top: 2px;
}

.top-list {
  display: flex;
  flex-direction: column;
  gap: 8px;
}

.top-row {
  background: var(--bg);
  border: 1px solid var(--border);
  border-radius: 7px;
  padding: 8px 10px;
  cursor: pointer;
  transition:
    border-color 0.15s ease,
    background-color 0.15s ease,
    transform 0.16s var(--ease-out),
    box-shadow 0.16s var(--ease-out);
}

.top-row:hover {
  border-color: #455c85;
  background: #101726;
  transform: translateY(-1px);
  box-shadow: 0 6px 16px rgba(0, 0, 0, 0.24);
}

.top-row.active {
  border-color: var(--accent);
  background: rgba(59, 130, 246, 0.1);
}

.top-row-top {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  font-size: 12px;
}

.top-route {
  color: var(--text-muted);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.top-route strong {
  color: var(--text);
}

.top-metric {
  font-weight: 650;
  flex-shrink: 0;
}

.top-row-mid {
  display: flex;
  align-items: center;
  gap: 6px;
  margin-top: 4px;
  font-size: 11.8px;
  color: #cbd5e1;
  min-width: 0;
}

.truncate {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  flex: 1;
  min-width: 0;
}

.proto-mini {
  font-size: 9.8px;
  font-weight: 700;
  text-transform: uppercase;
  padding: 1px 5px;
  border-radius: 4px;
  flex-shrink: 0;
}

.proto-mini.http {
  background: var(--accent-soft);
  color: #60a5fa;
}

.proto-mini.grpc {
  background: var(--purple-soft);
  color: #c4b5fd;
}

.top-p99-tag {
  color: var(--text-dim);
  font-size: 11px;
  flex-shrink: 0;
}

.err-code-pill {
  font-size: 10.5px;
  padding: 1px 6px;
  border-radius: 4px;
  background: var(--red-soft);
  color: #fca5a5;
  flex-shrink: 0;
}

.mini-bar-track {
  width: 100%;
  height: 4px;
  background: #1b2436;
  border-radius: 999px;
  margin-top: 7px;
  overflow: hidden;
}

.mini-bar-fill {
  height: 100%;
  border-radius: 999px;
  transition: width 0.25s ease;
}

.muted-arrow {
  color: var(--text-dim);
}

/* ── Инспектор маршрута и методов ── */
.inspector-card {
  transition: border-color 0.16s;
}

.inspector-card.inspector-focused {
  border-color: rgba(59, 130, 246, 0.55);
}

.inspector-header {
  display: flex;
  align-items: flex-start;
  justify-content: space-between;
  gap: 14px;
  flex-wrap: wrap;
  padding-bottom: 14px;
  margin-bottom: 14px;
  border-bottom: 1px solid var(--border);
}

.breadcrumbs {
  display: flex;
  align-items: center;
  gap: 6px;
  flex-wrap: wrap;
  font-size: 12px;
}

.crumb-btn {
  border: none;
  background: transparent;
  color: #60a5fa;
  padding: 0;
  font-family: inherit;
  font-size: 12px;
  cursor: pointer;
}

.crumb-btn:hover {
  text-decoration: underline;
}

.crumb-btn.current {
  color: var(--text-muted);
  cursor: default;
  text-decoration: none;
}

.crumb-sep {
  color: var(--text-dim);
}

.crumb-current {
  color: var(--text);
  font-weight: 600;
}

.inspector-title-row {
  display: flex;
  align-items: center;
  gap: 12px;
  flex-wrap: wrap;
  margin-top: 6px;
}

.inspector-title {
  margin: 0;
  font-size: 16px;
  font-weight: 650;
}

.stat-chip {
  display: inline-flex;
  align-items: center;
  gap: 5px;
  background: var(--bg);
  border: 1px solid var(--border);
  border-radius: 6px;
  padding: 5px 10px;
  font-size: 12px;
  color: var(--text-muted);
}

.stat-chip strong {
  color: var(--text);
}

.charts-grid {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(min(100%, 380px), 1fr));
  gap: 14px;
}

.chart-box {
  background: var(--bg);
  border: 1px solid var(--border);
  border-radius: 8px;
  padding: 12px 14px;
}

.chart-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  flex-wrap: wrap;
  margin-bottom: 8px;
  font-size: 13px;
}

.chart-readout {
  color: var(--text-muted);
  font-size: 11.5px;
}

.series-svg {
  width: 100%;
  height: 145px;
  display: block;
  cursor: crosshair;
}

.chart-foot {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  font-size: 11.5px;
  color: var(--text-muted);
  margin-top: 6px;
}

.chart-legend-inline {
  display: inline-flex;
  gap: 10px;
  flex-wrap: wrap;
  justify-content: center;
}

.sortable-th {
  cursor: pointer;
  user-select: none;
  white-space: nowrap;
}

.sortable-th:hover {
  color: var(--text);
}
</style>
