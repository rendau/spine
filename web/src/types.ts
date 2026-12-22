export interface ApiErrorPayload {
  code?: string
  message?: string
  fields?: Record<string, string>
}

export class ApiError extends Error {
  status: number
  code: string
  fields: Record<string, string>

  constructor(status: number, payload: ApiErrorPayload) {
    super(payload.message || payload.code || `HTTP ${status}`)
    this.status = status
    this.code = payload.code || 'error'
    this.fields = payload.fields || {}
  }
}

export interface PaginationInfo {
  page: string | number
  page_size: string | number
  total_count: string | number
}

export interface UsrMain {
  id: string | number
  created_at: string
  modified_at: string
  active: boolean
  is_admin: boolean
  name: string
  username: string
}

export interface SvcMain {
  id: string | number
  created_at: string
  modified_at: string
  alias: string
  title: string
  description: string
  kind: 'k8s' | 'external'
  k8s_namespace: string
  k8s_service: string
  upstream_host: string
  http_port: number
  grpc_port: number
  tls_enabled: boolean
  enabled: boolean
}

export interface SvcListRep {
  pagination_info: PaginationInfo
  results: SvcMain[]
  spine_domain: string
}

export interface K8sSvcPort {
  name: string
  port: number
  protocol: string
  app_protocol: string
}

export interface K8sSvcItem {
  namespace: string
  name: string
  suggested_alias: string
  suggested_http_port: number
  suggested_grpc_port: number
  ports: K8sSvcPort[]
  registered: boolean
  registered_svc_id: string | number
  registered_alias: string
}

export interface K8sSvcListRep {
  k8s_available: boolean
  results: K8sSvcItem[]
}

export interface SnapshotVersionRep {
  version: string | number
  hash: string
  spine_domain: string
  generated_at: string
}

export interface RouterStateItem {
  router_id: string
  host_name: string
  pod_ip: string
  snapshot_version: string | number
  snapshot_hash: string
  last_apply_at?: string
  started_at?: string
  last_seen_at?: string
  last_error: string
  memory_alloc_bytes: string | number
  goroutines_count: number
  k8s_connected: boolean
  version: string
  status: string
  in_sync: boolean
}

export interface RouterListRep {
  current_snapshot_version: string | number
  current_snapshot_hash: string
  results: RouterStateItem[]
}

export type LatencyMode = 'ttfb' | 'total'

export interface MonitoringSummary {
  total_rps: number
  error_rps: number
  error_rate: number
  p50_upstream_ms: number
  p95_upstream_ms: number
  p99_upstream_ms: number
  p50_overhead_ms: number
  p95_overhead_ms: number
  p99_overhead_ms: number
  active_requests: number
}

export interface MonitoringEdge {
  caller: string
  target: string
  protocol: string
  rps: number
  error_rps: number
  error_rate: number
  p50_upstream_ms: number
  p95_upstream_ms: number
  p99_upstream_ms: number
}

export interface MonitoringNode {
  name: string
  title: string
  kind: string
  registered: boolean
}

export interface MonitoringTopologyRep {
  prometheus_configured: boolean
  prometheus_available: boolean
  error_message: string
  window: string
  latency_mode?: string
  summary: MonitoringSummary
  edges: MonitoringEdge[]
  nodes?: MonitoringNode[]
}

export interface MonitoringRpsPoint {
  ts_unix: string | number
  ok_rps: number
  err_rps: number
}

export interface MonitoringLatencyPoint {
  ts_unix: string | number
  p50_upstream_ms: number
  p95_upstream_ms: number
  p99_upstream_ms?: number
  p95_overhead_ms: number
}

export interface MonitoringSeriesRep {
  prometheus_available: boolean
  rps_points: MonitoringRpsPoint[]
  latency_points: MonitoringLatencyPoint[]
}

export interface MonitoringCodeStat {
  code: string
  status: string
  rps: number
  share: number
}

export interface MonitoringMethodStat {
  caller: string
  target: string
  protocol: string
  method: string
  rps: number
  error_rps: number
  error_rate: number
  p50_upstream_ms: number
  p95_upstream_ms: number
  p99_upstream_ms: number
  codes?: MonitoringCodeStat[]
}

export interface MonitoringMethodsRep {
  prometheus_configured: boolean
  prometheus_available: boolean
  error_message: string
  window: string
  latency_mode?: string
  methods: MonitoringMethodStat[]
  top_rps: MonitoringMethodStat[]
  top_slow: MonitoringMethodStat[]
  top_errors: MonitoringMethodStat[]
}

export interface ApiKeyMain {
  id: string
  name: string
  key_prefix: string
  created_at?: string
  last_used_at?: string
}

export interface ApiKeyListRep {
  results: ApiKeyMain[]
}

export interface ApiKeyCreateRep {
  id: string
  key: string
}

export interface OAuthAuthorizeReq {
  response_type: string
  client_id: string
  redirect_uri: string
  state: string
  code_challenge: string
  code_challenge_method: string
  scope: string
  resource: string
  approve?: boolean
}

export interface OAuthAuthorizeInfoRep {
  client_name: string
  redirect_uri: string
  redirect_host: string
}

export interface OAuthAuthorizeRep {
  redirect_url: string
}

export interface OAuthGrantMain {
  id: string
  client_name: string
  redirect_host: string
  created_at?: string
  connected_at?: string
  last_used_at?: string
}

export interface OAuthGrantListRep {
  results: OAuthGrantMain[]
}

export function toNum(val: string | number | undefined | null): number {
  if (val === undefined || val === null || val === '') return 0
  return typeof val === 'number' ? val : Number(val) || 0
}
