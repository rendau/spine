<script setup lang="ts">
import { computed, nextTick, onMounted, onUnmounted, reactive, ref } from 'vue'
import { apiFetch } from '../api'
import {
  ApiError,
  type LatencyMode,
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
const latencyMode = ref<LatencyMode>('ttfb')
const colorMode = ref<ColorMode>('health')

const latencyShortLabel = computed(() => (latencyMode.value === 'total' ? 'Total' : 'TTFB'))
const labelMode = ref<LabelMode>('auto')
const layoutMode = ref<LayoutMode>('flow')
const hideLowTraffic = ref(false)
const onlyProblems = ref(false)
const egoFocusNode = ref('')
const egoHops = ref<1 | 2>(1)
const flowPaused = ref(false)
const graphExpanded = ref(false)

// Поиск сервиса на панели графа
const graphSearch = ref('')
const graphSearchOpen = ref(false)
const graphSearchIdx = ref(0)
const graphSearchWrapRef = ref<HTMLDivElement | null>(null)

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

// Pan / Zoom в координатах корневого viewBox и ручное перетаскивание узлов
const zoom = ref(1)
const cam = reactive({ x: 0, y: 0 })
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
  badgeClass: string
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
  badgeClass: 'badge-blue',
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
  const lm = sp.get('latency')
  if (lm === 'ttfb' || lm === 'total') {
    latencyMode.value = lm
  }
  const lay = sp.get('layout')
  if (lay === 'flow' || lay === 'hubs' || lay === 'ego') {
    layoutMode.value = lay
  }
  if (sp.get('problems') === '1') {
    onlyProblems.value = true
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
  if (latencyMode.value !== 'ttfb') sp.set('latency', latencyMode.value)
  if (layoutMode.value !== 'flow') sp.set('layout', layoutMode.value)
  if (onlyProblems.value) sp.set('problems', '1')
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
  const sp = new URLSearchParams({
    window: windowVal.value,
    latency_mode: latencyMode.value,
  })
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
      latency_mode: latencyMode.value,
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
    const topoSp = new URLSearchParams({
      window: windowVal.value,
      latency_mode: latencyMode.value,
    })
    const topo = await apiFetch<MonitoringTopologyRep>(`/monitoring/topology?${topoSp.toString()}`)
    topology.value = topo
    loadError.value = ''

    if (topo.prometheus_configured && topo.prometheus_available) {
      const seriesSp = resolveSeriesParams()
      const methodsSp = new URLSearchParams({
        window: windowVal.value,
        latency_mode: latencyMode.value,
      })
      const [mRep, sRep] = await Promise.all([
        apiFetch<MonitoringMethodsRep>(`/monitoring/method?${methodsSp.toString()}`),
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

function pollIntervalMs(w: WindowKey): number {
  switch (w) {
    case '5m':
    case '15m':
      return 15000
    case '24h':
      return 60000
    default:
      return 30000
  }
}

function restartPollTimer() {
  if (timer) clearInterval(timer)
  timer = setInterval(() => {
    if (!document.hidden && !loadInFlight) {
      void loadAll()
    }
  }, pollIntervalMs(windowVal.value))
}

function setWindow(w: WindowKey) {
  windowVal.value = w
  syncUrlState()
  restartPollTimer()
  void loadAll()
}

function setUnit(u: RateUnit) {
  rateUnit.value = u
  syncUrlState()
}

function setLatencyMode(m: LatencyMode) {
  if (latencyMode.value === m) return
  latencyMode.value = m
  syncUrlState()
  void loadAll()
}

function scrollToInspector() {
  if (graphExpanded.value) {
    graphExpanded.value = false
  }
  void nextTick(() => {
    inspectorRef.value?.scrollIntoView({ behavior: 'smooth', block: 'start' })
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

const PROTO_HTTP_COLOR = '#38bdf8'
const PROTO_HTTP_PULSE = '#bae6fd'
const PROTO_GRPC_COLOR = '#e879f9'
const PROTO_GRPC_PULSE = '#f5d0fe'

function protoBadgeClass(protocol: string): string {
  return protocol.toLowerCase() === 'grpc' ? 'badge-grpc' : 'badge-http'
}

function latencyColor(p95Ms: number): string {
  if (p95Ms >= 1000) return '#ef4444'
  if (p95Ms >= 250) return '#f59e0b'
  return '#10b981'
}

function resolveEdgePalette(e: MonitoringEdge): {
  color: string
  pulseColor: string
  protoColor: string
} {
  const isGrpc = e.protocol === 'grpc'
  const protoColor = isGrpc ? PROTO_GRPC_COLOR : PROTO_HTTP_COLOR
  const protoPulse = isGrpc ? PROTO_GRPC_PULSE : PROTO_HTTP_PULSE

  if (colorMode.value === 'protocol') {
    return { color: protoColor, pulseColor: protoPulse, protoColor }
  }
  if (colorMode.value === 'latency') {
    if (e.p95_upstream_ms >= 1000) {
      return { color: '#ef4444', pulseColor: '#fecaca', protoColor }
    }
    if (e.p95_upstream_ms >= 250) {
      return { color: '#f59e0b', pulseColor: '#fde68a', protoColor }
    }
    return { color: '#10b981', pulseColor: '#a7f3d0', protoColor }
  }
  if (e.error_rate >= 0.05) {
    return { color: '#ef4444', pulseColor: '#fecaca', protoColor }
  }
  if (e.error_rate >= 0.01 || e.p95_upstream_ms >= 1000) {
    return { color: '#f59e0b', pulseColor: '#fde68a', protoColor }
  }
  return { color: protoColor, pulseColor: protoPulse, protoColor }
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
  isGrpc: boolean
  protoTag: string
  protoColor: string
  srcSide: PortSide
  dstSide: PortSide
  path: string
  labelX: number
  labelY: number
  labelW: number
  labelText: string
  errText: string
  errColor: string
  showLabel: boolean
  strokeW: number
  pulseW: number
  baseDash: string
  flowDash: string
  color: string
  pulseColor: string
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

function buildEdgeArrow(
  tipX: number,
  tipY: number,
  fromX: number,
  fromY: number,
  dstSide: PortSide,
  strokeW: number,
): { points: string; endX: number; endY: number } {
  const n = portNormal(dstSide)
  const inX = -n.nx
  const inY = -n.ny
  const tangX = -n.ny
  const tangY = n.nx

  let dx = inX
  let dy = inY
  const rawDx = tipX - fromX
  const rawDy = tipY - fromY
  const rawLen = Math.hypot(rawDx, rawDy)
  if (rawLen > 0.5) {
    const ux = rawDx / rawLen
    const uy = rawDy / rawLen
    const along = Math.max(0.5, ux * inX + uy * inY)
    const lat = ux * tangX + uy * tangY
    const clampedLat = Math.max(-along * 0.52, Math.min(along * 0.52, lat))
    const wx = inX * along + tangX * clampedLat
    const wy = inY * along + tangY * clampedLat
    const wLen = Math.max(0.001, Math.hypot(wx, wy))
    dx = wx / wLen
    dy = wy / wLen
  }

  const arrowLen = 6.2 + strokeW * 1.15
  const arrowHalfW = 3.2 + strokeW * 0.72
  const baseX = tipX - dx * arrowLen
  const baseY = tipY - dy * arrowLen
  const px = -dy * arrowHalfW
  const py = dx * arrowHalfW

  // Конец линии уводим внутрь тела стрелки, чтобы круглая шапка stroke-linecap не выступала наружу
  const endX = tipX - dx * (arrowLen * 0.76)
  const endY = tipY - dy * (arrowLen * 0.76)

  const points = `${tipX.toFixed(1)},${tipY.toFixed(1)} ${(baseX + px).toFixed(1)},${(baseY + py).toFixed(1)} ${(baseX - px).toFixed(1)},${(baseY - py).toFixed(1)}`
  return { points, endX, endY }
}

function isProblemEdge(e: MonitoringEdge): boolean {
  return e.error_rps > 0 || e.error_rate >= 0.01 || e.p95_upstream_ms >= 1000
}

const problemEdgesCount = computed<number>(() => {
  const raw = topology.value?.edges || []
  return raw.filter((e) => isProblemEdge(e)).length
})

const filteredTopologyEdges = computed<MonitoringEdge[]>(() => {
  let list = topology.value?.edges || []
  if (hideLowTraffic.value) {
    list = list.filter((e) => e.rps * 60 >= 0.1 || e.error_rate >= 0.05)
  }
  if (onlyProblems.value) {
    list = list.filter((e) => isProblemEdge(e))
  }
  return list
})

function toggleOnlyProblems() {
  onlyProblems.value = !onlyProblems.value
  fitGraphView()
  syncUrlState()
}

function resetGraphFilters() {
  onlyProblems.value = false
  hideLowTraffic.value = false
  fitGraphView()
  syncUrlState()
}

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

const activeEgoCenter = computed<string>(() => {
  const activeSet = new Set(sortedActiveServiceNames.value)
  if (egoFocusNode.value && activeSet.has(egoFocusNode.value)) {
    return egoFocusNode.value
  }
  if (selectedNode.value && activeSet.has(selectedNode.value)) {
    return selectedNode.value
  }
  return sortedActiveServiceNames.value[0] || ''
})

interface PhysColBox {
  x: number
  w: number
  cards: DagNodeView[]
}

function buildGapCorridorWaypoints(
  inputEdges: MonitoringEdge[],
  colByNode: Map<string, number>,
  physCols: PhysColBox[],
  nodeByName: Map<string, DagNodeView>,
  headerH: number,
  canvasHeight: number,
): Map<string, Array<{ x: number; y: number }>> {
  const res = new Map<string, Array<{ x: number; y: number }>>()
  if (physCols.length <= 2) return res

  const gapsByCol: number[][] = physCols.map((col) => {
    const sorted = [...col.cards].sort((a, b) => a.y - b.y)
    if (sorted.length === 0) return []
    const gaps: number[] = [Math.max(headerH + 10, sorted[0]!.y - 14)]
    for (let k = 0; k < sorted.length - 1; k++) {
      const upper = sorted[k]!
      const lower = sorted[k + 1]!
      const space = lower.y - (upper.y + upper.h)
      if (space >= 10) {
        gaps.push(upper.y + upper.h + space / 2)
      }
    }
    const last = sorted[sorted.length - 1]!
    gaps.push(Math.min(canvasHeight - 12, last.y + last.h + 14))
    return gaps
  })

  const slotUsage = new Map<string, number>()
  const sortedEdges = [...inputEdges].sort((a, b) => b.rps - a.rps)

  for (const e of sortedEdges) {
    if (e.caller === e.target) continue
    const c1 = colByNode.get(e.caller)
    const c2 = colByNode.get(e.target)
    if (c1 === undefined || c2 === undefined || c2 - c1 <= 1) continue

    const src = nodeByName.get(e.caller)
    const dst = nodeByName.get(e.target)
    if (!src || !dst) continue

    const p1x = src.x + src.w
    const p1y = src.y + src.h / 2
    const p2x = dst.x
    const p2y = dst.y + dst.h / 2
    if (p2x <= p1x + 24) continue

    let needsDetour = false
    for (let mc = c1 + 1; mc < c2; mc++) {
      const col = physCols[mc]!
      const midX = col.x + col.w / 2
      const t = (midX - p1x) / (p2x - p1x)
      const idealY = p1y + (p2y - p1y) * t
      if (col.cards.some((card) => idealY >= card.y - 8 && idealY <= card.y + card.h + 8)) {
        needsDetour = true
        break
      }
    }
    if (!needsDetour) continue

    const wps: Array<{ x: number; y: number }> = []
    let prevY = p1y
    for (let mc = c1 + 1; mc < c2; mc++) {
      const col = physCols[mc]!
      const gaps = gapsByCol[mc]!
      const midX = col.x + col.w / 2
      const t = (midX - p1x) / (p2x - p1x)
      const idealY = p1y + (p2y - p1y) * t

      let chosenY = idealY
      if (gaps.length > 0) {
        const hitsCard = col.cards.some(
          (card) => idealY >= card.y - 8 && idealY <= card.y + card.h + 8,
        )
        if (hitsCard || wps.length > 0) {
          let bestGap = gaps[0]!
          let bestScore = Number.POSITIVE_INFINITY
          for (const g of gaps) {
            const score = Math.abs(g - idealY) * 0.62 + Math.abs(g - prevY) * 0.38
            if (score < bestScore) {
              bestScore = score
              bestGap = g
            }
          }
          const slotKey = `${mc}:${Math.round(bestGap)}`
          const used = slotUsage.get(slotKey) || 0
          slotUsage.set(slotKey, used + 1)
          const laneOffset = ((used % 3) - 1) * 3.2
          chosenY = bestGap + laneOffset
        }
      }
      prevY = chosenY
      wps.push({ x: midX, y: chosenY })
    }

    if (wps.length > 0) {
      res.set(edgeKeyOf(e.caller, e.target, e.protocol), wps)
    }
  }

  return res
}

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

    interface EdgeLaneMeta {
      count: number
      idx: number
      laneSign: number
      bendX: number
      bendY: number
    }
    const laneMetaByEdge = new Map<string, EdgeLaneMeta>()
    const selfSeenByNode = new Map<string, number>()
    const pairGroups = new Map<string, MonitoringEdge[]>()

    for (const e of valid) {
      if (e.caller === e.target) continue
      const uk = e.caller < e.target ? `${e.caller}\0${e.target}` : `${e.target}\0${e.caller}`
      if (!pairGroups.has(uk)) pairGroups.set(uk, [])
      pairGroups.get(uk)!.push(e)
    }

    for (const [uk, group] of pairGroups.entries()) {
      const sep = uk.indexOf('\0')
      const uName = uk.slice(0, sep)
      const vName = uk.slice(sep + 1)
      const uNode = nodeByName.get(uName)!
      const vNode = nodeByName.get(vName)!

      group.sort((a, b) => {
        if (a.caller !== b.caller) return a.caller.localeCompare(b.caller)
        if (a.protocol !== b.protocol) {
          if (a.protocol === 'http') return -1
          if (b.protocol === 'http') return 1
          return a.protocol.localeCompare(b.protocol)
        }
        return 0
      })

      const dux = vNode.x + vNode.w / 2 - (uNode.x + uNode.w / 2)
      const duy = vNode.y + vNode.h / 2 - (uNode.y + uNode.h / 2)
      const duLen = Math.max(1, Math.hypot(dux, duy))
      const canonPerpX = -duy / duLen
      const canonPerpY = dux / duLen
      const bendStep = group.length >= 3 ? 22 : 26

      group.forEach((ge, idx) => {
        const laneSign = group.length > 1 ? idx - (group.length - 1) / 2 : 0
        laneMetaByEdge.set(edgeKeyOf(ge.caller, ge.target, ge.protocol), {
          count: group.length,
          idx,
          laneSign,
          bendX: canonPerpX * laneSign * bendStep,
          bendY: canonPerpY * laneSign * bendStep,
        })
      })
    }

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

      const lane = laneMetaByEdge.get(ek) || { count: 1, idx: 0, laneSign: 0, bendX: 0, bendY: 0 }
      const srcCx = src.x + src.w / 2
      const srcCy = src.y + src.h / 2
      const dstCx = dst.x + dst.w / 2
      const dstCy = dst.y + dst.h / 2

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
          oppX: wps[0]!.x + lane.bendX * 0.6,
          oppY: wps[0]!.y + lane.bendY * 0.8,
        })
        addFaceSlot(dst.name, 'left', {
          ek,
          role: 'dst',
          oppX: wps[wps.length - 1]!.x + lane.bendX * 0.6,
          oppY: wps[wps.length - 1]!.y + lane.bendY * 0.8,
        })
      } else {
        const chosen = chooseBestPortSides(src, dst, allNodes)
        sideDecision.set(ek, {
          srcSide: chosen.srcSide,
          dstSide: chosen.dstSide,
          isSameSideArc: chosen.isSameSideArc,
          waypoints: null,
        })
        if (chosen.isSameSideArc && lane.count > 1) {
          const pairMidX = (srcCx + dstCx) / 2
          const srcDir = srcCx <= pairMidX ? -1 : 1
          const dstDir = dstCx >= pairMidX ? 1 : -1
          addFaceSlot(src.name, chosen.srcSide, {
            ek,
            role: 'src',
            oppX: pairMidX + srcDir * lane.idx * 42,
            oppY: dstCy,
          })
          addFaceSlot(dst.name, chosen.dstSide, {
            ek,
            role: 'dst',
            oppX: pairMidX + dstDir * lane.idx * 42,
            oppY: srcCy,
          })
        } else {
          addFaceSlot(src.name, chosen.srcSide, {
            ek,
            role: 'src',
            oppX: dstCx + lane.bendX * 1.6,
            oppY: dstCy + lane.bendY * 1.6,
          })
          addFaceSlot(dst.name, chosen.dstSide, {
            ek,
            role: 'dst',
            oppX: srcCx + lane.bendX * 1.6,
            oppY: srcCy + lane.bendY * 1.6,
          })
        }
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

      const maxSpan = isVerticalFace ? Math.max(14, node.h - 18) : Math.max(28, node.w - 36)
      const step = isVerticalFace ? 10.5 : 18
      const span = Math.min(maxSpan, (list.length - 1) * step)

      list.forEach((slot, i) => {
        const off = list.length <= 1 ? 0 : -span / 2 + (i / (list.length - 1)) * span
        if (slot.role === 'src') srcOffsetMap.set(slot.ek, off)
        else dstOffsetMap.set(slot.ek, off)
      })
    }

    // Логарифмическая шкала толщины с опорными якорями, чтобы редкий шум оставался тонким,
    // а разница между слабым, рабочим и магистральным потоками читалась сразу
    const valLogRpm = (rpm: number) => Math.log10(Math.max(rpm, 0.02) / 0.02)
    const posRpms = valid.filter((e) => e.rps > 0).map((e) => e.rps * 60)
    const minPosRpm = posRpms.length > 0 ? Math.min(...posRpms) : 0.2
    const maxPosRpm = posRpms.length > 0 ? Math.max(...posRpms) : 600
    const lowLog = valLogRpm(Math.min(minPosRpm, 0.2))
    const highLog = valLogRpm(Math.max(maxPosRpm, 600))
    const logSpan = Math.max(0.8, highLog - lowLog)

    const rpsSorted = [...valid].map((e) => e.rps).sort((a, b) => b - a)
    const autoTopIdx = valid.length > 32 ? 7 : 11
    const autoRpsCutoff = valid.length > 14 ? (rpsSorted[autoTopIdx] ?? 0) : 0

    const links: DagEdgeView[] = valid.map((e) => {
      const ek = edgeKeyOf(e.caller, e.target, e.protocol)
      const pk = pairKeyOf(e.caller, e.target)
      const lane = laneMetaByEdge.get(ek) || { count: 1, idx: 0, laneSign: 0, bendX: 0, bendY: 0 }

      const rpm = Math.max(0, e.rps * 60)
      const rawT = e.rps <= 0 ? 0 : Math.min(1, Math.max(0, (valLogRpm(rpm) - lowLog) / logSpan))
      const normWeight = Math.pow(rawT, 1.12)
      const strokeW = Number((1.25 + normWeight * 4.55).toFixed(2))
      const pulseW = Number(Math.max(1.05, strokeW * 0.62).toFixed(2))
      const flowDur = `${Math.max(0.76, 2.8 - normWeight * 1.85).toFixed(2)}s`

      const isGrpc = e.protocol === 'grpc'
      let baseDash = ''
      let flowDash = ''
      if (isGrpc) {
        // Шаг штриха кратен делителям 72 (12, 18, 24), чтобы бегущий импульс (-72 в @keyframes)
        // ложился точно в фазу штрихов без рывков и без слипания от stroke-linecap="round"
        if (strokeW < 2.2) {
          baseDash = '5.5 6.5'
          flowDash = '5.5 30.5'
        } else if (strokeW < 3.8) {
          baseDash = '8 10'
          flowDash = '8 28'
        } else {
          baseDash = '10.5 13.5'
          flowDash = '10.5 61.5'
        }
      } else {
        const pDash = Number((5 + strokeW * 1.1).toFixed(1))
        flowDash = `${pDash} ${(36 - pDash).toFixed(1)}`
      }

      const src = nodeByName.get(e.caller)!
      const dst = nodeByName.get(e.target)!
      const dec = sideDecision.get(ek)!

      let path = ''
      let labelX = 0
      let labelY = 0
      let tipX = 0
      let tipY = 0
      let isBack = false
      let arrowPoints = ''

      if (e.caller === e.target) {
        const selfIdx = selfSeenByNode.get(e.caller) || 0
        selfSeenByNode.set(e.caller, selfIdx + 1)
        const x1 = src.x + src.w - 30 - selfIdx * 11
        const x2 = src.x + 30 + selfIdx * 11
        const loopY = src.y - 44 - selfIdx * 19
        tipX = x2
        tipY = src.y
        const c1x = x1 + 28
        const c2x = x2 - 28
        const arrow = buildEdgeArrow(tipX, tipY, c2x, loopY, 'top', strokeW)
        arrowPoints = arrow.points
        path = `M ${x1.toFixed(1)} ${src.y.toFixed(1)} C ${c1x.toFixed(1)} ${loopY.toFixed(1)}, ${c2x.toFixed(1)} ${loopY.toFixed(1)}, ${arrow.endX.toFixed(1)} ${arrow.endY.toFixed(1)}`
        labelX = src.x + src.w / 2
        labelY = loopY + 8
        isBack = true
      } else if (dec.waypoints && dec.waypoints.length > 0) {
        const p1 = portAnchor(src, 'right', srcOffsetMap.get(ek) || 0)
        const p2 = portAnchor(dst, 'left', dstOffsetMap.get(ek) || 0)
        tipX = p2.x
        tipY = p2.y
        const shiftedWps = dec.waypoints.map((w) => ({
          x: w.x,
          y: w.y + lane.bendY * 0.45,
        }))
        const lastWp = shiftedWps[shiftedWps.length - 1]!
        const rawC2x = tipX - (tipX - lastWp.x) * 0.46
        const arrow = buildEdgeArrow(tipX, tipY, rawC2x, tipY, 'left', strokeW)
        arrowPoints = arrow.points

        const pts = [p1, ...shiftedWps, { x: arrow.endX, y: arrow.endY }]
        let d = `M ${pts[0]!.x.toFixed(1)} ${pts[0]!.y.toFixed(1)}`
        for (let i = 0; i < pts.length - 1; i++) {
          const a = pts[i]!
          const b = pts[i + 1]!
          const dx = (b.x - a.x) * 0.46
          d += ` C ${(a.x + dx).toFixed(1)} ${a.y.toFixed(1)}, ${(b.x - dx).toFixed(1)} ${b.y.toFixed(1)}, ${b.x.toFixed(1)} ${b.y.toFixed(1)}`
        }
        path = d
        const midWp = shiftedWps[Math.floor(shiftedWps.length / 2)]!
        labelX = midWp.x + lane.laneSign * 16
        labelY = midWp.y
      } else {
        const p1 = portAnchor(src, dec.srcSide, srcOffsetMap.get(ek) || 0)
        const p2 = portAnchor(dst, dec.dstSide, dstOffsetMap.get(ek) || 0)
        const n1 = portNormal(dec.srcSide)
        const n2 = portNormal(dec.dstSide)
        tipX = p2.x
        tipY = p2.y

        const vx = tipX - p1.x
        const vy = tipY - p1.y

        let cx1 = 0
        let cy1 = 0
        let cx2 = 0
        let cy2 = 0

        if (dec.isSameSideArc) {
          isBack = true
          const arcOffset = 52 + lane.idx * 20
          const arcY =
            dec.srcSide === 'bottom'
              ? Math.max(p1.y, tipY) + arcOffset
              : Math.min(p1.y, tipY) - arcOffset
          cx1 = p1.x
          cy1 = arcY
          cx2 = tipX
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
          cx1 = p1.x + n1.nx * cLen1 + lane.bendX
          cy1 = p1.y + n1.ny * cLen1 + lane.bendY
          cx2 = tipX + n2.nx * cLen2 + lane.bendX
          cy2 = tipY + n2.ny * cLen2 + lane.bendY
        }

        const arrow = buildEdgeArrow(tipX, tipY, cx2, cy2, dec.dstSide, strokeW)
        arrowPoints = arrow.points
        path = `M ${p1.x.toFixed(1)} ${p1.y.toFixed(1)} C ${cx1.toFixed(1)} ${cy1.toFixed(1)}, ${cx2.toFixed(1)} ${cy2.toFixed(1)}, ${arrow.endX.toFixed(1)} ${arrow.endY.toFixed(1)}`

        let t = 0.5
        if (lane.count > 1) {
          t = Math.min(0.66, Math.max(0.34, 0.5 + lane.laneSign * 0.14))
        } else if (Math.abs(vy) > 80) {
          t = p1.y < tipY ? 0.44 : 0.56
        }
        labelX = cubicAt(p1.x, cx1, cx2, arrow.endX, t)
        labelY = cubicAt(p1.y, cy1, cy2, arrow.endY, t)
      }

      const palette = resolveEdgePalette(e)
      const protoTag = isGrpc ? 'gRPC' : 'HTTP'
      const latPart = e.p95_upstream_ms > 0 ? ` · ${fmtMs(e.p95_upstream_ms, true)}` : ''
      const labelText = `${fmtRate(e.rps, true)}${latPart}`
      const errText =
        e.error_rate >= 0.01
          ? `${(e.error_rate * 100).toFixed(e.error_rate >= 0.1 ? 0 : 1)}%`
          : ''
      const errColor = e.error_rate >= 0.05 ? '#f87171' : '#fbbf24'
      const totalChars = labelText.length + (errText ? errText.length + 3 : 0)
      const labelW = Math.max(84, 50 + Math.ceil(totalChars * 6.55))

      const important =
        forceShowLabels ||
        e.error_rate >= (valid.length > 32 ? 0.05 : 0.01) ||
        e.rps >= autoRpsCutoff
      const showLabel =
        labelMode.value === 'all' ? true : labelMode.value === 'none' ? false : important

      return {
        key: ek,
        pairKey: pk,
        edge: e,
        isGrpc,
        protoTag,
        protoColor: palette.protoColor,
        srcSide: dec.srcSide,
        dstSide: dec.dstSide,
        path,
        labelX,
        labelY,
        labelW,
        labelText,
        errText,
        errColor,
        showLabel,
        strokeW,
        pulseW,
        baseDash,
        flowDash,
        color: palette.color,
        pulseColor: palette.pulseColor,
        flowDur,
        isBackEdge: isBack,
        targetDotX: tipX,
        targetDotY: tipY,
        arrowPoints,
      }
    })

    // Анти-коллизия капсул подписей с карточками сервисов и между собой
    for (const lnk of links) {
      for (const nd of allNodes) {
        if (
          Math.abs(lnk.labelX - (nd.x + nd.w / 2)) < (lnk.labelW + nd.w) / 2 + 4 &&
          Math.abs(lnk.labelY - (nd.y + nd.h / 2)) < nd.h / 2 + 13
        ) {
          const toTop = Math.abs(lnk.labelY - (nd.y - 14))
          const toBot = Math.abs(nd.y + nd.h + 14 - lnk.labelY)
          lnk.labelY =
            toTop <= toBot
              ? Math.max(headerH + 13, nd.y - 14)
              : Math.min(canvasHeight - 15, nd.y + nd.h + 14)
        }
      }
    }

    for (let pass = 0; pass < 5; pass++) {
      for (let i = 0; i < links.length; i++) {
        const a = links[i]!
        if (!a.showLabel) continue
        for (let j = i + 1; j < links.length; j++) {
          const b = links[j]!
          if (!b.showLabel) continue
          if (Math.abs(a.labelX - b.labelX) < (a.labelW + b.labelW) / 2 + 6) {
            const dy = b.labelY - a.labelY
            if (Math.abs(dy) < 25) {
              const shift = (25 - Math.abs(dy)) / 2
              const dir = dy >= 0 ? 1 : -1
              a.labelY = Math.max(headerH + 13, Math.min(canvasHeight - 15, a.labelY - dir * shift))
              b.labelY = Math.max(headerH + 13, Math.min(canvasHeight - 15, b.labelY + dir * shift))
            }
          }
        }
      }
    }

    return links
  }

  const allNames = Array.from(accMap.keys())

  // ── РЕЖИМ 1: Умный Поток (Альбомная многоколоночная раскладка без вертикальных башен) ──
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
    const rawLayers: string[][] = Array.from({ length: maxLayer + 1 }, () => [])
    for (const n of mainNames) {
      const a = accMap.get(n)!
      let l = depthMemo.get(n) || 0
      if (isHubSet.has(n) && a.outCount === 0) {
        l = maxLayer
      }
      rawLayers[l]!.push(n)
    }

    // Целевая высота колонки под альбомную пропорцию (~1.9 : 1)
    const maxRowsPerCol = Math.max(
      7,
      Math.min(13, Math.round(Math.sqrt(Math.max(mainNames.length, 1) * 2.15))),
    )

    interface LogicalGroup {
      role: 'entry' | 'mid' | 'sink'
      nodes: string[]
    }
    const logicalGroups: LogicalGroup[] = []
    if (maxLayer === 0) {
      logicalGroups.push({ role: 'mid', nodes: rawLayers[0] || [] })
    } else {
      if ((rawLayers[0] || []).length > 0) {
        logicalGroups.push({ role: 'entry', nodes: rawLayers[0]! })
      }
      // Уплотняем соседние малочисленные промежуточные слои (по 1–4 сервиса), чтобы не плодить пустые столбцы
      let midBuf: string[] = []
      const mergeCap = Math.max(6, maxRowsPerCol - 2)
      for (let l = 1; l < maxLayer; l++) {
        const cur = rawLayers[l] || []
        if (cur.length === 0) continue
        if (midBuf.length > 0 && midBuf.length + cur.length <= mergeCap) {
          midBuf.push(...cur)
        } else {
          if (midBuf.length > 0) logicalGroups.push({ role: 'mid', nodes: midBuf })
          midBuf = [...cur]
        }
      }
      if (midBuf.length > 0) logicalGroups.push({ role: 'mid', nodes: midBuf })
      if ((rawLayers[maxLayer] || []).length > 0) {
        logicalGroups.push({ role: 'sink', nodes: rawLayers[maxLayer]! })
      }
    }

    interface FlowPhysCol {
      groupIdx: number
      subIdx: number
      subCnt: number
      role: 'entry' | 'mid' | 'sink'
      nodes: string[]
    }
    const physCols: FlowPhysCol[] = []
    logicalGroups.forEach((grp, gi) => {
      const subCnt = Math.max(1, Math.ceil(grp.nodes.length / maxRowsPerCol))
      const sorted = [...grp.nodes].sort((a, b) => {
        // Тупиковые листья ставим в левые подколонки слоя, транзитные сервисы — в правые (ближе к следующему слою)
        const outA = forwardAdj.get(a)?.size || 0
        const outB = forwardAdj.get(b)?.size || 0
        if (subCnt > 1 && (outA > 0) !== (outB > 0)) {
          return outA > 0 ? 1 : -1
        }
        const ha = isHubSet.has(a) ? 1 : 0
        const hb = isHubSet.has(b) ? 1 : 0
        if (ha !== hb) return hb - ha
        const na = accMap.get(a)!
        const nb = accMap.get(b)!
        return outA - outB || nb.inRps + nb.outRps - (na.inRps + na.outRps) || a.localeCompare(b)
      })
      const perSub = Math.ceil(sorted.length / subCnt)
      for (let s = 0; s < subCnt; s++) {
        const chunk = sorted.slice(s * perSub, (s + 1) * perSub)
        if (chunk.length > 0) {
          physCols.push({ groupIdx: gi, subIdx: s, subCnt, role: grp.role, nodes: chunk })
        }
      }
    })

    // Барицентрическая сортировка по вертикали внутри каждой физической колонки для минимизации перехлёстов дуг
    const adjWeights = new Map<string, Array<{ nb: string; w: number }>>()
    const addWeight = (u: string, v: string, w: number) => {
      if (!adjWeights.has(u)) adjWeights.set(u, [])
      adjWeights.get(u)!.push({ nb: v, w })
    }
    for (const e of mainEdges) {
      if (e.caller === e.target || backPairs.has(pairKeyOf(e.caller, e.target))) continue
      const w = 1 + Math.log1p(e.rps * 60)
      addWeight(e.caller, e.target, w)
      addWeight(e.target, e.caller, w)
    }

    const normY = new Map<string, number>()
    const refreshNormY = () => {
      for (const col of physCols) {
        const denom = Math.max(col.nodes.length - 1, 1)
        col.nodes.forEach((n, idx) => {
          normY.set(n, col.nodes.length === 1 ? 0.5 : idx / denom)
        })
      }
    }
    refreshNormY()

    for (let sw = 0; sw < 6; sw++) {
      const ltr = sw % 2 === 0
      const startC = ltr ? 1 : physCols.length - 2
      const endC = ltr ? physCols.length - 1 : 0
      const stepC = ltr ? 1 : -1
      for (let ci = startC; ltr ? ci <= endC : ci >= endC; ci += stepC) {
        const col = physCols[ci]
        if (!col) continue
        const bary = new Map<string, number>()
        col.nodes.forEach((n, idx) => {
          const nbs = adjWeights.get(n) || []
          let ws = 0
          let wt = 0
          for (const seg of nbs) {
            const p = normY.get(seg.nb)
            if (p !== undefined) {
              ws += p * seg.w
              wt += seg.w
            }
          }
          bary.set(n, wt > 0 ? ws / wt : idx / Math.max(col.nodes.length, 1))
        })
        col.nodes.sort((a, b) => (bary.get(a) || 0) - (bary.get(b) || 0))
        refreshNormY()
      }
    }

    const padX = 36
    const headerH = 48
    const rowGap = 16
    const subColGap = 86
    const interLayerGap =
      physCols.length <= 2 ? 220 : physCols.length <= 4 ? 160 : physCols.length <= 6 ? 132 : 118

    const colXList: number[] = []
    const colWList: number[] = []
    let runX = padX
    physCols.forEach((col, ci) => {
      if (ci > 0) {
        const prev = physCols[ci - 1]!
        runX += prev.groupIdx === col.groupIdx ? subColGap : interLayerGap
      }
      const hasHub = col.nodes.some((n) => isHubSet.has(n))
      const cw = hasHub ? HUB_W : NODE_W
      colXList.push(runX)
      colWList.push(cw)
      runX += cw
    })

    const staggerStep = Math.round((NODE_H + rowGap) * 0.48)
    const colHeights = physCols.map((col) => {
      let h = 0
      col.nodes.forEach((n, idx) => {
        if (idx > 0) h += rowGap
        h += isHubSet.has(n) ? HUB_H : NODE_H
      })
      const stagger = col.subCnt > 1 && col.subIdx % 2 === 1 ? staggerStep : 0
      return h + stagger
    })

    const mainBodyH = Math.max(240, Math.max(...colHeights, 180) + 44)
    const width = Math.max(840, runX + padX)

    // Единый заголовок по центру каждой логической группы колонок
    const midGroupIndices = logicalGroups
      .map((g, gi) => (g.role === 'mid' ? gi : -1))
      .filter((gi) => gi >= 0)

    const layerHeaders = logicalGroups
      .map((grp, gi) => {
        const matchingIndices = physCols
          .map((c, ci) => (c.groupIdx === gi ? ci : -1))
          .filter((ci) => ci >= 0)
        if (matchingIndices.length === 0) return null
        const firstCi = matchingIndices[0]!
        const lastCi = matchingIndices[matchingIndices.length - 1]!
        const leftEdge = colXList[firstCi]!
        const rightEdge = colXList[lastCi]! + colWList[lastCi]!
        const cx = (leftEdge + rightEdge) / 2

        let label = 'СЕРВИСЫ'
        if (logicalGroups.length === 1) {
          label = 'СЕРВИСЫ'
        } else if (grp.role === 'entry') {
          label = 'ТОЧКИ ВХОДА / ИНИЦИАТОРЫ'
        } else if (grp.role === 'sink') {
          label = 'ЦЕНТРАЛЬНЫЕ ХАБЫ И СТОКИ'
        } else if (midGroupIndices.length === 1) {
          label = 'БИЗНЕС-СЕРВИСЫ'
        } else {
          label = `БИЗНЕС-СЛОЙ ${midGroupIndices.indexOf(gi) + 1}`
        }
        return { x: cx, y: 22, label }
      })
      .filter((x): x is { x: number; y: number; label: string } => x !== null)

    const nodeViews: DagNodeView[] = []
    const nodeByName = new Map<string, DagNodeView>()
    const colByNode = new Map<string, number>()
    const physColBoxes: PhysColBox[] = []
    const zones: DagZoneView[] = []
    const rightHubBaseBoxes: Array<{ x: number; y: number; w: number; h: number }> = []

    physCols.forEach((col, ci) => {
      const stagger = col.subCnt > 1 && col.subIdx % 2 === 1 ? staggerStep : 0
      const rawH = colHeights[ci]! - stagger
      let curY = headerH + (mainBodyH - rawH) / 2 + (col.subCnt > 1 ? (stagger - staggerStep / 2) : 0)
      curY = Math.max(headerH + 14, curY)
      const baseX = colXList[ci]!
      const colW = colWList[ci]!
      const cardsInCol: DagNodeView[] = []

      col.nodes.forEach((id, idx) => {
        if (idx > 0) curY += rowGap
        const hub = isHubSet.has(id)
        const acc = accMap.get(id)!
        const cardX = hub ? baseX : baseX + (colW - NODE_W) / 2
        const nv = makeNodeView(
          id,
          cardX,
          curY,
          ci,
          hub,
          hub ? `HUB · ${acc.callers.size}` : '',
        )
        if (hub && col.role === 'sink') {
          rightHubBaseBoxes.push({ x: cardX, y: curY, w: nv.w, h: nv.h })
        }
        nodeViews.push(nv)
        cardsInCol.push(nv)
        nodeByName.set(id, nv)
        colByNode.set(id, ci)
        curY += nv.h
      })

      physColBoxes.push({ x: baseX, w: colW, cards: cardsInCol })
    })

    if (rightHubBaseBoxes.length > 0) {
      const minY = Math.min(...rightHubBaseBoxes.map((b) => b.y)) - 26
      const maxY = Math.max(...rightHubBaseBoxes.map((b) => b.y + b.h)) + 11
      const minX = Math.min(...rightHubBaseBoxes.map((b) => b.x)) - 11
      const maxX = Math.max(...rightHubBaseBoxes.map((b) => b.x + b.w)) + 11
      zones.push({
        x: minX,
        y: minY,
        w: maxX - minX,
        h: maxY - minY,
        label: 'ЯДРО (ОБЩИЕ СЕРВИСЫ)',
        color: '#f59e0b',
      })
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

    const waypointsByEdge = buildGapCorridorWaypoints(
      mainEdges,
      colByNode,
      physColBoxes,
      nodeByName,
      headerH,
      headerH + mainBodyH,
    )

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

  // ── РЕЖИМ 2: Хабы в центре («Созвездия» без наложений карточек) ──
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

    const baseW = mainNames.length > 25 ? 1480 : 1160
    const baseH = mainNames.length > 25 ? 880 : 640
    const cx = baseW / 2
    const cy = baseH / 2

    const coords = new Map<string, { x: number; y: number }>()
    const scaleK = Math.max(1, Math.sqrt(mainNames.length / 18))

    if (hubs.length === 1) {
      coords.set(hubs[0]!.name, { x: cx, y: cy })
    } else if (hubs.length <= 3) {
      const rx = 250 * scaleK
      hubs.forEach((h, i) => {
        const t = i / (hubs.length - 1) - 0.5
        const hy = hubs.length === 3 ? cy + (i === 1 ? 125 : -65) : cy
        coords.set(h.name, { x: cx + t * rx * 2, y: hy })
      })
    } else {
      // Двухрядная сетка созвездий под альбомный экран 16:10
      const cols = Math.ceil(hubs.length / 2)
      const stepX = 275 * scaleK
      const rowOffset = 175 * scaleK
      hubs.forEach((h, i) => {
        const row = i % 2
        const col = Math.floor(i / 2)
        const hx = cx + (col - (cols - 1) / 2) * stepX + (row === 1 ? 52 : -52)
        const hy = cy + (row === 0 ? -rowOffset : rowOffset)
        coords.set(h.name, { x: hx, y: hy })
      })
    }

    const bridges = mainNames.filter((n) => !hubSet.has(n) && (undir.get(n)?.size || 0) >= 2)
    const leaves = mainNames.filter((n) => !hubSet.has(n) && (undir.get(n)?.size || 0) <= 1)

    for (let pass = 0; pass < 3; pass++) {
      bridges.forEach((n, idx) => {
        const nbs = Array.from(undir.get(n) || []).filter((nb) => coords.has(nb))
        if (nbs.length > 0) {
          const mx = nbs.reduce((s, nb) => s + coords.get(nb)!.x, 0) / nbs.length
          const my = nbs.reduce((s, nb) => s + coords.get(nb)!.y, 0) / nbs.length
          const goldenAng = idx * 2.39996
          const rad = nbs.length === 1 ? 195 : 78 + (idx % 3) * 42
          coords.set(n, {
            x: mx + Math.cos(goldenAng) * rad,
            y: my + Math.sin(goldenAng) * rad * 0.74,
          })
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

    // Концентрические веерные ярусы вокруг каждого ядра, чтобы десятки спутников не слипались на одной дуге
    for (const [parent, list] of leavesByParent.entries()) {
      const p = coords.get(parent) || { x: cx, y: cy }
      let vx = p.x - cx
      let vy = p.y - cy
      if (Math.hypot(vx, vy) < 20) {
        vx = -1
        vy = 0
      }
      const baseAngle = Math.atan2(vy, vx)
      const perRing = 7
      list.forEach((ln, idx) => {
        const ring = Math.floor(idx / perRing)
        const inRingIdx = idx % perRing
        const ringLen = Math.min(perRing, list.length - ring * perRing)
        const spread = Math.min(Math.PI * 0.92, Math.max(0.42, (ringLen - 1) * 0.31))
        const ang =
          ringLen === 1
            ? baseAngle
            : baseAngle -
              spread / 2 +
              (inRingIdx / (ringLen - 1)) * spread +
              (ring % 2 === 1 ? 0.14 : 0)
        const dist = 225 + ring * 132
        coords.set(ln, {
          x: p.x + Math.cos(ang) * dist,
          y: p.y + Math.sin(ang) * (dist * 0.76),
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

    // Нормализованное AABB-разведение карточек до полного отсутствия наложений
    for (let iter = 0; iter < 260; iter++) {
      if (iter < 72) {
        const decay = 1 - iter / 72
        for (const a of activeList) {
          const k = (a.isHub ? 0.09 : 0.04) * decay
          a.x += (a.tx - a.x) * k
          a.y += (a.ty - a.y) * k
        }
      }
      let moved = false
      for (let i = 0; i < activeList.length; i++) {
        for (let j = i + 1; j < activeList.length; j++) {
          const a = activeList[i]!
          const b = activeList[j]!
          const minDx = (a.w + b.w) / 2 + 22
          const minDy = (a.h + b.h) / 2 + 15
          const dx = b.x - a.x
          const dy = b.y - a.y
          if (Math.abs(dx) < minDx && Math.abs(dy) < minDy) {
            moved = true
            const overlapX = minDx - Math.abs(dx)
            const overlapY = minDy - Math.abs(dy)
            const normX = overlapX / minDx
            const normY = overlapY / minDy
            const dirX = dx === 0 ? (i % 2 === 0 ? 1 : -1) : dx > 0 ? 1 : -1
            const dirY = dy === 0 ? (j % 2 === 0 ? 1 : -1) : dy > 0 ? 1 : -1
            const wa = a.isHub && !b.isHub ? 0.22 : !a.isHub && b.isHub ? 0.78 : 0.5
            const wb = 1 - wa

            if (normX < normY * 1.14) {
              a.x -= dirX * overlapX * wa * 1.02
              b.x += dirX * overlapX * wb * 1.02
              a.y -= dirY * overlapY * wa * 0.16
              b.y += dirY * overlapY * wb * 0.16
            } else {
              a.y -= dirY * overlapY * wa * 1.02
              b.y += dirY * overlapY * wb * 1.02
              a.x -= dirX * overlapX * wa * 0.2
              b.x += dirX * overlapX * wb * 0.2
            }
          }
        }
      }
      if (iter >= 72 && !moved) break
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

  // ── РЕЖИМ 3: Фокус на сервисе (Ego-граф на 1–2 шага с подколонками для крупных хабов) ──
  const center = activeEgoCenter.value || allNames[0] || ''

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
    { list: Array.from(hop2In), title: `ВХОД · 2 ШАГА (${hop2In.size})`, isCenter: false },
    { list: Array.from(hop1In), title: `КТО ВЫЗЫВАЕТ (${hop1In.size})`, isCenter: false },
    { list: center ? [center] : [], title: 'ФОКУС-СЕРВИС', isCenter: true },
    { list: Array.from(hop1Out), title: `КОГО ВЫЗЫВАЕТ (${hop1Out.size})`, isCenter: false },
    { list: Array.from(hop2Out), title: `ДАЛЬШЕ · 2 ШАГА (${hop2Out.size})`, isCenter: false },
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
  const totalEgoNodes = Math.max(keepSet.size, 1)
  const maxEgoRows = Math.max(8, Math.min(12, Math.round(Math.sqrt(totalEgoNodes * 2.05))))

  interface EgoPhysCol {
    groupIdx: number
    subIdx: number
    subCnt: number
    isCenter: boolean
    nodes: string[]
  }
  const egoPhysCols: EgoPhysCol[] = []
  egoCols.forEach((c, gi) => {
    const subCnt = c.isCenter ? 1 : Math.min(4, Math.max(1, Math.ceil(c.list.length / maxEgoRows)))
    const perSub = Math.ceil(c.list.length / subCnt)
    for (let s = 0; s < subCnt; s++) {
      const chunk = c.list.slice(s * perSub, (s + 1) * perSub)
      if (chunk.length > 0) {
        egoPhysCols.push({
          groupIdx: gi,
          subIdx: s,
          subCnt,
          isCenter: c.isCenter,
          nodes: chunk,
        })
      }
    }
  })

  const padX = 42
  const headerH = 44
  const rowGap = 16
  const subColGap = 84
  const colGap = 158
  const staggerStep = Math.round((NODE_H + rowGap) * 0.48)

  const colXList: number[] = []
  const colWList: number[] = []
  let runX = padX
  egoPhysCols.forEach((col, ci) => {
    if (ci > 0) {
      const prev = egoPhysCols[ci - 1]!
      runX += prev.groupIdx === col.groupIdx ? subColGap : colGap
    }
    const cw = col.isCenter ? HUB_W + 8 : NODE_W
    colXList.push(runX)
    colWList.push(cw)
    runX += cw
  })

  const maxPhysicalRows = Math.max(...egoPhysCols.map((c) => c.nodes.length), 1)
  const hasStagger = egoPhysCols.some((c) => c.subCnt > 1)
  const bodyH = Math.max(
    250,
    maxPhysicalRows * NODE_H +
      Math.max(0, maxPhysicalRows - 1) * rowGap +
      (hasStagger ? staggerStep : 0) +
      42,
  )
  const width = Math.max(860, runX + padX)
  const height = headerH + bodyH

  const layerHeaders = egoCols
    .map((c, gi) => {
      const indices = egoPhysCols
        .map((pc, ci) => (pc.groupIdx === gi ? ci : -1))
        .filter((ci) => ci >= 0)
      if (indices.length === 0) return null
      const firstCi = indices[0]!
      const lastCi = indices[indices.length - 1]!
      const cx = (colXList[firstCi]! + colXList[lastCi]! + colWList[lastCi]!) / 2
      return { x: cx, y: 22, label: c.title }
    })
    .filter((x): x is { x: number; y: number; label: string } => x !== null)

  const nodeViews: DagNodeView[] = []
  const nodeByName = new Map<string, DagNodeView>()
  const colByNode = new Map<string, number>()
  const physColBoxes: PhysColBox[] = []
  const halos: DagHaloView[] = []

  egoPhysCols.forEach((col, ci) => {
    const cardH = col.isCenter ? HUB_H + 4 : NODE_H
    const stagger = col.subCnt > 1 && col.subIdx % 2 === 1 ? staggerStep : 0
    const totalH = col.nodes.length * cardH + Math.max(0, col.nodes.length - 1) * rowGap
    let startY =
      headerH + (bodyH - totalH) / 2 + (col.subCnt > 1 ? stagger - staggerStep / 2 : 0)
    startY = Math.max(headerH + 14, startY)
    const baseX = colXList[ci]!
    const colW = colWList[ci]!
    const cardsInCol: DagNodeView[] = []

    col.nodes.forEach((name, ri) => {
      const baseY = startY + ri * (cardH + rowGap)
      const nv = makeNodeView(
        name,
        baseX,
        baseY,
        ci,
        col.isCenter,
        col.isCenter ? 'ФОКУС' : '',
        col.isCenter ? 8 : 0,
        col.isCenter ? 4 : 0,
      )
      if (col.isCenter) {
        halos.push({ cx: nv.x + nv.w / 2, cy: nv.y + nv.h / 2, r: 92 })
      }
      nodeViews.push(nv)
      cardsInCol.push(nv)
      nodeByName.set(name, nv)
      colByNode.set(name, ci)
    })

    physColBoxes.push({ x: baseX, w: colW, cards: cardsInCol })
  })

  const waypointsByEdge = buildGapCorridorWaypoints(
    subEdges,
    colByNode,
    physColBoxes,
    nodeByName,
    headerH,
    height,
  )

  const links = buildDynamicLinks(
    subEdges,
    nodeByName,
    nodeViews,
    waypointsByEdge,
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

// ── Поиск по сервисам на панели графа ─────────────────────

const graphSearchQuery = computed(() => graphSearch.value.trim().toLowerCase())

const graphSearchMatches = computed<DagNodeView[]>(() => {
  const nodes = dagLayout.value.nodes
  const q = graphSearchQuery.value
  const filtered = q
    ? nodes.filter(
        (n) => n.name.toLowerCase().includes(q) || n.title.toLowerCase().includes(q),
      )
    : nodes
  return [...filtered]
    .sort((a, b) => {
      if (q) {
        const aStarts = a.name.toLowerCase().startsWith(q) ? 1 : 0
        const bStarts = b.name.toLowerCase().startsWith(q) ? 1 : 0
        if (aStarts !== bStarts) return bStarts - aStarts
      }
      return b.inRps + b.outRps - (a.inRps + a.outRps) || a.name.localeCompare(b.name)
    })
    .slice(0, 10)
})

const matchedSearchSet = computed<Set<string> | null>(() => {
  const q = graphSearchQuery.value
  if (!q) return null
  const set = new Set<string>()
  for (const n of dagLayout.value.nodes) {
    if (n.name.toLowerCase().includes(q) || n.title.toLowerCase().includes(q)) {
      set.add(n.name)
    }
  }
  return set
})

function onGraphSearchInput() {
  graphSearchOpen.value = true
  graphSearchIdx.value = 0
}

function selectGraphSearchMatch(nodeName: string, openEgo = false) {
  graphSearchOpen.value = false
  graphSearch.value = ''
  if (openEgo) {
    egoFocusNode.value = nodeName
    setLayoutMode('ego')
    if (selectedNode.value !== nodeName) {
      selectNode(nodeName, false)
    }
    return
  }
  if (selectedNode.value !== nodeName || selectedMethod.value) {
    selectNode(nodeName, false)
  }
  void nextTick(() => {
    focusCameraOnNode(nodeName)
  })
}

function onGraphSearchKeyDown(ev: KeyboardEvent) {
  const list = graphSearchMatches.value
  if (ev.key === 'Escape') {
    graphSearchOpen.value = false
    graphSearch.value = ''
    ;(ev.target as HTMLInputElement)?.blur()
    ev.stopPropagation()
    return
  }
  if (ev.key === 'ArrowDown') {
    ev.preventDefault()
    graphSearchOpen.value = true
    if (list.length > 0) {
      graphSearchIdx.value = (graphSearchIdx.value + 1) % list.length
    }
    return
  }
  if (ev.key === 'ArrowUp') {
    ev.preventDefault()
    graphSearchOpen.value = true
    if (list.length > 0) {
      graphSearchIdx.value = (graphSearchIdx.value - 1 + list.length) % list.length
    }
    return
  }
  if (ev.key === 'Enter') {
    ev.preventDefault()
    const picked = list[graphSearchIdx.value] || list[0]
    if (picked) {
      selectGraphSearchMatch(picked.name, ev.metaKey || ev.ctrlKey)
    }
  }
}

// Подсветка и фокус элементов на графе
function isLinkFocused(lnk: DagEdgeView): boolean {
  if (hoveredEdgeKey.value) {
    return lnk.key === hoveredEdgeKey.value || lnk.pairKey === hoveredEdgeKey.value
  }
  if (hoveredNode.value) {
    return lnk.edge.caller === hoveredNode.value || lnk.edge.target === hoveredNode.value
  }
  if (matchedSearchSet.value) {
    return (
      matchedSearchSet.value.has(lnk.edge.caller) || matchedSearchSet.value.has(lnk.edge.target)
    )
  }
  if (selectedCaller.value && selectedTarget.value) {
    return (
      lnk.edge.caller === selectedCaller.value &&
      lnk.edge.target === selectedTarget.value &&
      (!selectedProtocol.value || lnk.edge.protocol === selectedProtocol.value)
    )
  }
  if (selectedNode.value) {
    // В режиме «Фокус», когда выбран сам центральный узел, не тушим связи 2-го шага
    if (layoutMode.value === 'ego' && selectedNode.value === activeEgoCenter.value) {
      return true
    }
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

function isLinkHovered(lnk: DagEdgeView): boolean {
  return Boolean(hoveredEdgeKey.value) && lnk.key === hoveredEdgeKey.value
}

function isLinkHighlighted(lnk: DagEdgeView): boolean {
  return isLinkSelected(lnk) || isLinkHovered(lnk)
}

function shouldRenderEdgeLabel(lnk: DagEdgeView): boolean {
  if (isLinkHighlighted(lnk)) return true
  if (labelMode.value === 'none') return false
  if (labelMode.value === 'all') return true
  if (hoveredNode.value) {
    return lnk.edge.caller === hoveredNode.value || lnk.edge.target === hoveredNode.value
  }
  if (
    selectedNode.value &&
    !(layoutMode.value === 'ego' && selectedNode.value === activeEgoCenter.value)
  ) {
    return lnk.edge.caller === selectedNode.value || lnk.edge.target === selectedNode.value
  }
  return lnk.showLabel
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
  if (matchedSearchSet.value) {
    return matchedSearchSet.value.has(nodeName)
  }
  if (selectedCaller.value && selectedTarget.value) {
    return nodeName === selectedCaller.value || nodeName === selectedTarget.value
  }
  if (selectedNode.value) {
    if (selectedNode.value === nodeName) return true
    // В режиме «Фокус» при выбранном центре показываем ярко все видимые шаги (включая 2-й шаг)
    if (layoutMode.value === 'ego' && selectedNode.value === activeEgoCenter.value) {
      return true
    }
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
    const scoreA =
      (isLinkHovered(a) ? 8 : 0) + (isLinkSelected(a) ? 4 : 0) + (isLinkFocused(a) ? 2 : 0)
    const scoreB =
      (isLinkHovered(b) ? 8 : 0) + (isLinkSelected(b) ? 4 : 0) + (isLinkFocused(b) ? 2 : 0)
    return scoreA - scoreB
  })
})

// ── Интерактив графа: Камера (Pan, Zoom к курсору), Drag узлов и Тултипы ───

const MIN_ZOOM = 0.45
const MAX_ZOOM = 6.5

let dragState:
  | {
      mode: 'pan'
      startX: number
      startY: number
      origCamX: number
      origCamY: number
      rootScale: number
    }
  | {
      mode: 'node'
      nodeName: string
      startX: number
      startY: number
      origDx: number
      origDy: number
      moved: boolean
      worldScale: number
    }
  | null = null

function rootSvgPxRatio(): number {
  const ctm = svgRef.value?.getScreenCTM()
  return ctm?.a ? 1 / ctm.a : 1
}

function clientPointToRootSvg(clientX: number, clientY: number): { x: number; y: number } {
  const svg = svgRef.value
  if (!svg) return { x: dagLayout.value.width / 2, y: dagLayout.value.height / 2 }
  const ctm = svg.getScreenCTM()
  if (!ctm) return { x: dagLayout.value.width / 2, y: dagLayout.value.height / 2 }
  const pt = svg.createSVGPoint()
  pt.x = clientX
  pt.y = clientY
  const res = pt.matrixTransform(ctm.inverse())
  return { x: res.x, y: res.y }
}

function zoomAtClientPoint(factor: number, clientX?: number, clientY?: number) {
  const svg = svgRef.value
  let cx = clientX
  let cy = clientY
  if (cx === undefined || cy === undefined) {
    if (svg) {
      const rect = svg.getBoundingClientRect()
      cx = rect.left + rect.width / 2
      cy = rect.top + rect.height / 2
    } else {
      cx = 0
      cy = 0
    }
  }

  const anchor = clientPointToRootSvg(cx, cy)
  const prevZoom = zoom.value
  const nextZoom = Math.min(MAX_ZOOM, Math.max(MIN_ZOOM, Number((prevZoom * factor).toFixed(3))))
  if (nextZoom === prevZoom) return

  const worldX = (anchor.x - cam.x) / prevZoom
  const worldY = (anchor.y - cam.y) / prevZoom
  zoom.value = nextZoom
  cam.x = anchor.x - worldX * nextZoom
  cam.y = anchor.y - worldY * nextZoom
}

function focusCameraOnNode(nodeName: string) {
  const node = dagLayout.value.nodes.find((n) => n.name === nodeName)
  const svg = svgRef.value
  if (!node || !svg) return

  const ctm = svg.getScreenCTM()
  const baseScale = ctm?.a || 1
  const targetCardPx = 210
  const targetZoom = Math.min(
    5.2,
    Math.max(1.15, Number((targetCardPx / Math.max(node.w * baseScale, 1)).toFixed(3))),
  )

  const rect = svg.getBoundingClientRect()
  const centerSvg = clientPointToRootSvg(rect.left + rect.width / 2, rect.top + rect.height / 2)
  zoom.value = targetZoom
  cam.x = centerSvg.x - (node.x + node.w / 2) * targetZoom
  cam.y = centerSvg.y - (node.y + node.h / 2) * targetZoom
}

function onCanvasMouseDown(ev: MouseEvent) {
  if (ev.button !== 0) return
  dragState = {
    mode: 'pan',
    startX: ev.clientX,
    startY: ev.clientY,
    origCamX: cam.x,
    origCamY: cam.y,
    rootScale: rootSvgPxRatio(),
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
    worldScale: rootSvgPxRatio() / zoom.value,
  }
}

function onWindowMouseMove(ev: MouseEvent) {
  if (!dragState) return
  const dxPx = ev.clientX - dragState.startX
  const dyPx = ev.clientY - dragState.startY

  if (dragState.mode === 'pan') {
    cam.x = dragState.origCamX + dxPx * dragState.rootScale
    cam.y = dragState.origCamY + dyPx * dragState.rootScale
    return
  }

  if (Math.hypot(dxPx, dyPx) > 4) {
    dragState.moved = true
    tooltip.visible = false
  }
  if (dragState.moved) {
    nodeOffsets[dragState.nodeName] = {
      dx: dragState.origDx + dxPx * dragState.worldScale,
      dy: dragState.origDy + dyPx * dragState.worldScale,
    }
  }
}

function onWindowMouseUp() {
  if (dragState && dragState.mode === 'node' && !dragState.moved) {
    selectNode(dragState.nodeName, false)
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

function openNodeInEgo(name: string) {
  if (!name) return
  egoFocusNode.value = name
  if (layoutMode.value !== 'ego') {
    setLayoutMode('ego')
  } else {
    resetGraphView()
    syncUrlState()
  }
  if (selectedNode.value !== name) {
    selectNode(name, false)
  }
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
  ev.preventDefault()
  const factor =
    Math.abs(ev.deltaY) < 45
      ? Math.exp(-ev.deltaY * 0.0045)
      : ev.deltaY < 0
        ? 1.16
        : 1 / 1.16
  zoomAtClientPoint(factor, ev.clientX, ev.clientY)
}

function adjustZoom(factor: number) {
  zoomAtClientPoint(factor)
}

function fitGraphView() {
  zoom.value = 1
  cam.x = 0
  cam.y = 0
}

function resetGraphView() {
  fitGraphView()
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
  tooltip.protocol = lnk.protoTag
  tooltip.badgeClass = protoBadgeClass(e.protocol)
  tooltip.lines = [
    { label: 'Поток', value: fmtBothRates(e.rps) },
    {
      label: 'Ошибки',
      value: `${(e.error_rate * 100).toFixed(2)}% (${fmtRate(e.error_rps, true)})`,
      tone: e.error_rate >= 0.01 ? 'var(--red)' : 'var(--green)',
    },
    {
      label: `${latencyShortLabel.value} p50 / p95 / p99`,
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
  tooltip.badgeClass =
    n.badgeTone === 'hub' || n.badgeTone === 'ext'
      ? 'badge-amber'
      : n.badgeTone === 'k8s'
        ? 'badge-blue'
        : 'badge-muted'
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
      label: `Доля ошибок / макс p95 (${latencyShortLabel.value})`,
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

function onWindowMouseDown(ev: MouseEvent) {
  if (!graphSearchOpen.value) return
  const wrap = graphSearchWrapRef.value
  if (wrap && ev.target instanceof Node && !wrap.contains(ev.target)) {
    graphSearchOpen.value = false
  }
}

function onKeyDown(ev: KeyboardEvent) {
  if (ev.key === 'Escape') {
    if (graphSearchOpen.value) {
      graphSearchOpen.value = false
      return
    }
    if (graphExpanded.value) {
      graphExpanded.value = false
    }
  }
}

function onVisibilityChange() {
  if (!document.hidden) {
    void loadAll()
  }
}

onMounted(() => {
  readUrlState()
  window.addEventListener('mousedown', onWindowMouseDown)
  window.addEventListener('mousemove', onWindowMouseMove)
  window.addEventListener('mouseup', onWindowMouseUp)
  window.addEventListener('keydown', onKeyDown)
  document.addEventListener('visibilitychange', onVisibilityChange)
  void loadAll()
  restartPollTimer()
})

onUnmounted(() => {
  window.removeEventListener('mousedown', onWindowMouseDown)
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
        <!-- Режим расчёта задержки: чистый TTFB или общее время ответа -->
        <div
          class="seg-group"
          title="Режим задержки: чистый TTFB (до первого байта ответа) или общее время со скачиванием тела"
        >
          <button
            type="button"
            :class="['seg-btn', latencyMode === 'ttfb' ? 'active' : '']"
            @click="setLatencyMode('ttfb')"
          >
            TTFB
          </button>
          <button
            type="button"
            :class="['seg-btn', latencyMode === 'total' ? 'active' : '']"
            @click="setLatencyMode('total')"
          >
            Общее
          </button>
        </div>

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

        <button
          type="button"
          class="btn btn-icon"
          title="Обновить"
          aria-label="Обновить"
          @click="loadAll"
        >
          <svg
            :class="{ 'icon-spin': loading }"
            width="15"
            height="15"
            viewBox="0 0 24 24"
            fill="none"
            stroke="currentColor"
            stroke-width="2"
            stroke-linecap="round"
            stroke-linejoin="round"
          >
            <path d="M3 12a9 9 0 0 1 9-9 9.75 9.75 0 0 1 6.74 2.74L21 8" />
            <path d="M21 3v5h-5" />
            <path d="M21 12a9 9 0 0 1-9 9 9.75 9.75 0 0 1-6.74-2.74L3 16" />
            <path d="M3 21v-5h5" />
          </svg>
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
          <div class="kpi-label">
            {{
              latencyMode === 'total'
                ? 'Общее время ответа (сервисы)'
                : 'Upstream TTFB (сервисы)'
            }}
          </div>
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

            <!-- Поиск сервиса с автонаведением камеры -->
            <div
              v-if="topology.edges.length > 0"
              ref="graphSearchWrapRef"
              class="graph-search-wrap"
            >
              <input
                v-model="graphSearch"
                type="text"
                class="graph-search-input mono"
                placeholder="Найти сервис..."
                @focus="graphSearchOpen = true"
                @input="onGraphSearchInput"
                @keydown="onGraphSearchKeyDown"
              />
              <button
                v-if="graphSearch"
                type="button"
                class="graph-search-clear"
                title="Очистить поиск"
                @click="
                  graphSearch = '';
                  graphSearchOpen = false
                "
              >
                ✕
              </button>

              <div
                v-if="graphSearchOpen && dagLayout.nodes.length > 0"
                class="graph-search-dropdown"
              >
                <div v-if="graphSearchMatches.length === 0" class="graph-search-empty">
                  Сервис не найден на текущем графе
                </div>
                <div
                  v-for="(m, mIdx) in graphSearchMatches"
                  :key="`gs-${m.name}`"
                  :class="['graph-search-item', mIdx === graphSearchIdx ? 'is-active' : '']"
                  @mouseenter="graphSearchIdx = mIdx"
                  @mousedown.prevent="selectGraphSearchMatch(m.name, false)"
                >
                  <div class="graph-search-item-main">
                    <i class="graph-search-dot" :style="{ background: m.statusColor }"></i>
                    <span class="mono graph-search-name">{{ m.name }}</span>
                  </div>
                  <div class="graph-search-item-right">
                    <span class="mono graph-search-meta">{{ m.subText }}</span>
                    <span
                      v-if="m.errText"
                      class="mono graph-search-err"
                      :style="{ color: m.statusColor }"
                    >
                      {{ m.errText }}
                    </span>
                    <button
                      type="button"
                      class="graph-search-ego-btn"
                      title="Открыть режим «Фокус» вокруг этого сервиса"
                      @mousedown.stop.prevent="selectGraphSearchMatch(m.name, true)"
                    >
                      Фокус
                    </button>
                  </div>
                </div>
              </div>
            </div>

            <template v-if="selectedCaller && selectedTarget">
              <span
                :class="[
                  'badge mono',
                  selectedProtocol ? protoBadgeClass(selectedProtocol) : 'badge-blue',
                ]"
              >
                {{ selectedCaller }} → {{ selectedTarget }}
                <template v-if="selectedProtocol">
                  ({{ selectedProtocol === 'grpc' ? 'gRPC' : selectedProtocol.toUpperCase() }})
                </template>
              </span>
              <button type="button" class="btn btn-sm" @click="scrollToInspector">
                Методы ↓
              </button>
              <button type="button" class="btn btn-sm" @click="clearSelection">Сбросить ✕</button>
            </template>
            <template v-else-if="selectedNode">
              <span class="badge badge-blue mono">Сервис: {{ selectedNode }}</span>
              <button
                v-if="layoutMode !== 'ego' || activeEgoCenter !== selectedNode"
                type="button"
                class="btn btn-sm"
                title="Построить граф окружения вокруг выбранного сервиса"
                @click="openNodeInEgo(selectedNode)"
              >
                В фокус
              </button>
              <button type="button" class="btn btn-sm" @click="scrollToInspector">
                Методы ↓
              </button>
              <button type="button" class="btn btn-sm" @click="clearSelection">Сбросить ✕</button>
            </template>
          </div>

          <div class="toolbar-group">
            <!-- Быстрый фильтр проблемных связей -->
            <button
              type="button"
              :class="['btn btn-sm mono', onlyProblems ? 'btn-problem-toggle' : '']"
              title="Оставить только маршруты со сбоями или задержкой p95 ≥ 1 s"
              @click="toggleOnlyProblems"
            >
              Проблемы{{ problemEdgesCount > 0 ? ` · ${problemEdgesCount}` : '' }}
            </button>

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
              <button type="button" class="seg-btn mono" title="Отдалить" @click="adjustZoom(0.82)">
                −
              </button>
              <button
                type="button"
                class="seg-btn mono"
                title="Вписать граф в окно (100%)"
                @click="fitGraphView"
              >
                {{ Math.round(zoom * 100) }}%
              </button>
              <button
                type="button"
                class="seg-btn mono"
                title="Приблизить"
                @click="adjustZoom(1.22)"
              >
                +
              </button>
            </div>

            <button
              type="button"
              class="btn btn-sm"
              title="Вписать весь граф в экран и сбросить ручные сдвиги карточек"
              @click="resetGraphView"
            >
              Вписать
            </button>

            <button
              type="button"
              class="btn btn-sm"
              @click="
                graphExpanded = !graphExpanded;
                fitGraphView()
              "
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
              :value="activeEgoCenter"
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
              :class="['ego-pill mono', activeEgoCenter === sn ? 'active' : '']"
              @click="setEgoCenter(sn)"
            >
              {{ sn }}
            </button>
          </div>
          <div class="seg-group seg-xs" title="Глубина окружения выбранного сервиса">
            <button
              type="button"
              :class="['seg-btn', egoHops === 1 ? 'active' : '']"
              @click="
                egoHops = 1;
                fitGraphView()
              "
            >
              1 шаг
            </button>
            <button
              type="button"
              :class="['seg-btn', egoHops === 2 ? 'active' : '']"
              @click="
                egoHops = 2;
                fitGraphView()
              "
            >
              2 шага
            </button>
          </div>
        </div>

        <div v-if="topology.edges.length === 0" class="empty-state">
          За выбранное окно ({{ windowVal }}) вызовов через роутер не зафиксировано.
        </div>

        <div v-else-if="filteredTopologyEdges.length === 0" class="empty-state">
          <template v-if="onlyProblems">
            За окно ({{ windowVal }}) проблемных маршрутов (сбоев или <code class="mono">p95 &ge; 1 s</code>) не найдено.
          </template>
          <template v-else>
            Все вызовы за окно ({{ windowVal }}) ниже порога <code class="mono">0.1 rpm</code>.
          </template>
          <button
            type="button"
            class="btn btn-sm"
            style="margin-left: 10px"
            @click="resetGraphFilters"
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
              x="-8000"
              y="-8000"
              :width="dagLayout.width + 16000"
              :height="dagLayout.height + 16000"
              fill="url(#spineDotGrid)"
            />
            <rect x="0" y="0" :width="dagLayout.width" :height="dagLayout.height" fill="url(#spineAmbientGlow)" />

            <g :transform="`translate(${cam.x.toFixed(2)}, ${cam.y.toFixed(2)}) scale(${zoom.toFixed(4)})`">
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
                <path :d="lnk.path" fill="none" stroke="transparent" stroke-width="20" />

                <!-- Мягкий ореол выбранной, наведённой или аварийной дуги -->
                <path
                  v-if="isLinkHighlighted(lnk) || lnk.edge.error_rate >= 0.05"
                  :d="lnk.path"
                  fill="none"
                  :stroke="lnk.color"
                  :stroke-width="lnk.strokeW + 6"
                  :stroke-opacity="isLinkHighlighted(lnk) ? 0.25 : 0.16"
                  stroke-linecap="round"
                />

                <!-- Базовая линия (HTTP — сплошная, gRPC — штриховая) -->
                <path
                  :d="lnk.path"
                  fill="none"
                  :stroke="lnk.color"
                  :stroke-width="lnk.strokeW"
                  :stroke-dasharray="lnk.baseDash || undefined"
                  :stroke-opacity="isLinkHighlighted(lnk) ? 0.96 : 0.68"
                  stroke-linecap="round"
                  class="dag-edge-line"
                />

                <!-- Бегущие светлые импульсы живого трафика -->
                <path
                  v-if="isLinkFocused(lnk) && lnk.edge.rps > 0"
                  :d="lnk.path"
                  fill="none"
                  :stroke="lnk.pulseColor"
                  :stroke-width="lnk.pulseW"
                  :stroke-dasharray="lnk.flowDash"
                  stroke-opacity="0.92"
                  stroke-linecap="round"
                  class="edge-flow-anim"
                  :style="{ '--flow-dur': lnk.flowDur }"
                />

                <!-- Направленный наконечник-стрелка по касательной и толщине линии -->
                <polygon
                  :points="lnk.arrowPoints"
                  :fill="lnk.color"
                  class="dag-edge-dot"
                />

                <!-- Чистая капсула с мини-бейджем протокола и метриками на дуге -->
                <g
                  v-if="shouldRenderEdgeLabel(lnk)"
                  :transform="`translate(${lnk.labelX}, ${lnk.labelY})`"
                >
                  <rect
                    :x="-lnk.labelW / 2"
                    y="-11"
                    :width="lnk.labelW"
                    height="22"
                    rx="11"
                    fill="#0b0f17"
                    fill-opacity="0.93"
                    :stroke="lnk.color"
                    :stroke-opacity="isLinkHighlighted(lnk) ? 0.95 : 0.45"
                    :stroke-width="isLinkHighlighted(lnk) ? 1.6 : 1.1"
                  />
                  <rect
                    :x="-lnk.labelW / 2 + 4"
                    y="-7"
                    width="31"
                    height="14"
                    rx="7"
                    :fill="lnk.protoColor"
                    fill-opacity="0.18"
                  />
                  <text
                    :x="-lnk.labelW / 2 + 19.5"
                    y="0.5"
                    text-anchor="middle"
                    dominant-baseline="central"
                    :fill="lnk.protoColor"
                    font-size="9"
                    font-weight="700"
                    font-family="ui-monospace, SFMono-Regular, Menlo, monospace"
                  >
                    {{ lnk.protoTag }}
                  </text>
                  <text
                    :x="-lnk.labelW / 2 + 41"
                    y="0.5"
                    text-anchor="start"
                    dominant-baseline="central"
                    fill="#e2ebf8"
                    font-size="10.8"
                    font-family="ui-monospace, SFMono-Regular, Menlo, monospace"
                  >
                    {{ lnk.labelText }}<tspan
                      v-if="lnk.errText"
                      :fill="lnk.errColor"
                      font-weight="700"
                    > · {{ lnk.errText }}</tspan>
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
                <span :class="['badge mono', tooltip.badgeClass]">{{ tooltip.protocol }}</span>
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
                <span><i class="legend-line-http" style="background: #38bdf8"></i>HTTP</span>
                <span><i class="legend-line-grpc" style="--line-c: #e879f9"></i>gRPC</span>
              </template>
              <template v-else-if="colorMode === 'latency'">
                <span><i style="background: #10b981"></i>&lt; 250 ms</span>
                <span><i style="background: #f59e0b"></i>250 ms – 1 s</span>
                <span><i style="background: #ef4444"></i>&ge; 1 s</span>
                <span><i class="legend-line-http" style="background: #94a3b8"></i>HTTP</span>
                <span><i class="legend-line-grpc" style="--line-c: #94a3b8"></i>gRPC</span>
              </template>
              <template v-else>
                <span><i class="legend-line-http" style="background: #38bdf8"></i>HTTP OK</span>
                <span><i class="legend-line-grpc" style="--line-c: #e879f9"></i>gRPC OK</span>
                <span><i style="background: #f59e0b"></i>&ge;1% err / &ge;1s</span>
                <span><i style="background: #ef4444"></i>&ge;5% ошибок</span>
              </template>
              <span title="Толщина линии зависит от интенсивности потока (RPM/RPS)">
                <span class="legend-weight-bars" aria-hidden="true">
                  <b></b><b></b><b></b>
                </span>
                Толщина = поток
              </span>
              <span><i class="legend-hub-box"></i>Хаб (HUB)</span>
            </div>
            <div class="graph-hint-text">
              Колесо — зум к курсору · Клик — методы · Двойной клик — Фокус · Перетаскивание — панорама / узлы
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
                    ? `Ранжирование методов по ${latencyShortLabel} p95`
                    : 'По маршрутам (ожидание бакетов методов)'
                }}
              </div>
            </div>
            <span class="badge badge-amber mono">{{ latencyShortLabel }} p95 / p99</span>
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
              {{ latencyShortLabel }} p95:
              <strong>{{ fmtMs(inspectorSummary.p95, true) }}</strong>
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
              <span style="font-weight: 600">
                Задержки: Upstream {{ latencyShortLabel }} vs Spine Overhead
              </span>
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
                  {{ latencyShortLabel }} p50
                  <span v-if="methodSortCol === 'p50'">{{ methodSortAsc ? '↑' : '↓' }}</span>
                </th>
                <th class="sortable-th" @click="toggleMethodSort('p95')">
                  {{ latencyShortLabel }} p95
                  <span v-if="methodSortCol === 'p95'">{{ methodSortAsc ? '↑' : '↓' }}</span>
                </th>
                <th class="sortable-th" @click="toggleMethodSort('p99')">
                  {{ latencyShortLabel }} p99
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
                    <span :class="['badge', protoBadgeClass(m.protocol)]">
                      {{ m.protocol === 'grpc' ? 'gRPC' : m.protocol.toUpperCase() }}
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
                <th>{{ latencyShortLabel }} p50</th>
                <th>{{ latencyShortLabel }} p95</th>
                <th>{{ latencyShortLabel }} p99</th>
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
                  <span :class="['badge', protoBadgeClass(e.protocol)]">
                    {{ e.protocol === 'grpc' ? 'gRPC' : e.protocol.toUpperCase() }}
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

.btn-problem-toggle {
  background: rgba(245, 158, 11, 0.18);
  border-color: #f59e0b;
  color: #fcd34d;
}

.graph-search-wrap {
  position: relative;
  display: inline-flex;
  align-items: center;
}

.graph-search-input {
  height: 28px;
  width: 196px;
  padding: 0 26px 0 9px;
  border-radius: var(--radius-sm);
  border: 1px solid var(--border-strong);
  background: var(--bg);
  color: var(--text);
  font-size: 12px;
  outline: none;
  transition:
    border-color 0.14s ease,
    box-shadow 0.14s ease,
    width 0.16s var(--ease-out);
}

.graph-search-input::placeholder {
  color: var(--text-dim);
}

.graph-search-input:focus {
  width: 230px;
  border-color: var(--accent);
  box-shadow: 0 0 0 2px rgba(59, 130, 246, 0.18);
}

.graph-search-clear {
  position: absolute;
  right: 5px;
  border: none;
  background: transparent;
  color: var(--text-muted);
  font-size: 11px;
  cursor: pointer;
  padding: 2px 4px;
  line-height: 1;
}

.graph-search-clear:hover {
  color: var(--text);
}

.graph-search-dropdown {
  position: absolute;
  top: calc(100% + 5px);
  left: 0;
  width: 340px;
  max-width: 88vw;
  max-height: 310px;
  overflow-y: auto;
  background: #111827;
  border: 1px solid var(--border-strong);
  border-radius: 8px;
  padding: 5px;
  box-shadow: 0 16px 40px rgba(0, 0, 0, 0.65);
  z-index: 45;
}

.graph-search-empty {
  padding: 10px 10px;
  font-size: 12px;
  color: var(--text-muted);
  text-align: center;
}

.graph-search-item {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  padding: 6px 8px;
  border-radius: 6px;
  cursor: pointer;
  transition: background 0.12s ease;
}

.graph-search-item:hover,
.graph-search-item.is-active {
  background: rgba(59, 130, 246, 0.15);
}

.graph-search-item-main {
  display: flex;
  align-items: center;
  gap: 7px;
  min-width: 0;
}

.graph-search-dot {
  width: 7px;
  height: 7px;
  border-radius: 999px;
  flex-shrink: 0;
}

.graph-search-name {
  font-size: 12px;
  font-weight: 600;
  color: var(--text);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.graph-search-item-right {
  display: flex;
  align-items: center;
  gap: 6px;
  flex-shrink: 0;
}

.graph-search-meta {
  font-size: 11px;
  color: var(--text-muted);
}

.graph-search-err {
  font-size: 11px;
  font-weight: 700;
}

.graph-search-ego-btn {
  border: 1px solid var(--border-strong);
  background: var(--bg-card);
  color: #93c5fd;
  border-radius: 4px;
  padding: 1px 6px;
  font-size: 10.5px;
  font-weight: 600;
  cursor: pointer;
}

.graph-search-ego-btn:hover {
  border-color: var(--accent);
  background: rgba(59, 130, 246, 0.22);
  color: #fff;
}

.graph-canvas-wrap {
  position: relative;
  border: 1px solid var(--border);
  border-radius: 9px;
  background: #0a0e17;
  overflow: hidden;
  cursor: grab;
  user-select: none;
  height: clamp(560px, 68vh, 800px);
  display: flex;
  flex-direction: column;
}

.graph-canvas-wrap:active {
  cursor: grabbing;
}

.graph-expanded .graph-canvas-wrap {
  flex: 1;
  height: auto;
  min-height: 0;
}

.dag-svg {
  width: 100%;
  flex: 1;
  min-height: 0;
  height: 100%;
  display: block;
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

.graph-legend i.legend-line-http {
  width: 20px;
  height: 3px;
  border-radius: 999px;
}

.graph-legend i.legend-line-grpc {
  width: 20px;
  height: 3px;
  border-radius: 0;
  background: repeating-linear-gradient(
    90deg,
    var(--line-c, #e879f9) 0 5.5px,
    transparent 5.5px 9.5px
  );
}

.legend-weight-bars {
  display: inline-flex;
  flex-direction: column;
  justify-content: center;
  gap: 2px;
  width: 16px;
}

.legend-weight-bars b {
  display: block;
  width: 100%;
  border-radius: 999px;
  background: #94a3b8;
}

.legend-weight-bars b:nth-child(1) {
  height: 1.2px;
  opacity: 0.65;
}

.legend-weight-bars b:nth-child(2) {
  height: 2.4px;
  opacity: 0.82;
}

.legend-weight-bars b:nth-child(3) {
  height: 4px;
}

@keyframes spineFlowDash {
  to {
    stroke-dashoffset: -72;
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
  background: rgba(56, 189, 248, 0.15);
  color: #38bdf8;
}

.proto-mini.grpc {
  background: rgba(232, 121, 249, 0.16);
  color: #f0abfc;
}

.badge-http {
  background: rgba(56, 189, 248, 0.15);
  color: #38bdf8;
}

.badge-grpc {
  background: rgba(232, 121, 249, 0.16);
  color: #f0abfc;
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
