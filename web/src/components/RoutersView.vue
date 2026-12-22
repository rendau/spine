<script setup lang="ts">
import { onMounted, onUnmounted, ref } from 'vue'
import { apiFetch } from '../api'
import { ApiError, type RouterListRep, type RouterStateItem, toNum } from '../types'

const loading = ref(false)
const listError = ref('')
const currentVersion = ref(0)
const currentHash = ref('')
const items = ref<RouterStateItem[]>([])

let timer: ReturnType<typeof setInterval> | null = null

async function loadRouters() {
  if (loading.value) return
  loading.value = true
  try {
    const rep = await apiFetch<RouterListRep>('/router')
    currentVersion.value = toNum(rep.current_snapshot_version)
    currentHash.value = rep.current_snapshot_hash || ''
    items.value = rep.results || []
    listError.value = ''
  } catch (err) {
    listError.value = err instanceof ApiError ? err.message : 'Не удалось загрузить статус роутеров'
  } finally {
    loading.value = false
  }
}

function formatMB(bytes: string | number): string {
  const b = toNum(bytes)
  return (b / (1024 * 1024)).toFixed(1) + ' MB'
}

function formatUptime(startedAt?: string): string {
  if (!startedAt) return '—'
  const diffSec = Math.max(0, Math.floor((Date.now() - new Date(startedAt).getTime()) / 1000))
  const h = Math.floor(diffSec / 3600)
  const m = Math.floor((diffSec % 3600) / 60)
  const s = diffSec % 60
  if (h > 0) return `${h}ч ${m}м`
  if (m > 0) return `${m}м ${s}с`
  return `${s}с`
}

function formatRelative(ts?: string): string {
  if (!ts) return '—'
  const sec = Math.max(0, Math.floor((Date.now() - new Date(ts).getTime()) / 1000))
  return `${sec}с назад`
}

function onVisibilityChange() {
  if (!document.hidden) {
    void loadRouters()
  }
}

onMounted(() => {
  document.addEventListener('visibilitychange', onVisibilityChange)
  void loadRouters()
  timer = setInterval(() => {
    if (!document.hidden) {
      void loadRouters()
    }
  }, 5000)
})

onUnmounted(() => {
  document.removeEventListener('visibilitychange', onVisibilityChange)
  if (timer) clearInterval(timer)
})
</script>

<template>
  <div>
    <div class="page-header">
      <div>
        <h1 class="page-title">Поды Data Plane (spine-sync-router)</h1>
        <p class="page-subtitle">
          Актуальный конфиг Control Plane:
          <code class="mono">Snapshot v{{ currentVersion }}</code>
          <span v-if="currentHash" class="mono"> ({{ currentHash }})</span>
        </p>
      </div>
      <button type="button" class="btn" @click="loadRouters">
        <svg
          :class="{ 'icon-spin': loading }"
          width="14"
          height="14"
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
        Обновить
      </button>
    </div>

    <div class="card">
      <div v-if="listError" class="alert-error">{{ listError }}</div>

      <div v-if="loading && items.length === 0" class="empty-state">Загрузка роутеров...</div>
      <div v-else-if="items.length === 0" class="empty-state">
        Пока не получено ни одного heartbeat от подов <code class="mono">spine-sync-router</code>.
        Убедитесь, что у роутеров задан <code class="mono">CORE_GRPC_ADDRESS</code>.
      </div>

      <div v-else class="table-wrap">
        <table class="data-table">
          <thead>
            <tr>
              <th>Router Pod ID</th>
              <th>Pod IP / Host</th>
              <th>Статус</th>
              <th>Версия Snapshot</th>
              <th>K8s Discovery</th>
              <th>Память / Горутины</th>
              <th>Uptime / Heartbeat</th>
              <th>Ошибки</th>
            </tr>
          </thead>
          <tbody>
            <tr v-for="r in items" :key="r.router_id">
              <td>
                <div class="mono" style="font-weight: 600; color: #fff">{{ r.router_id }}</div>
                <div style="font-size: 11.5px; color: var(--text-muted)">build {{ r.version || 'dev' }}</div>
              </td>
              <td class="mono">
                <div>{{ r.pod_ip || '—' }}</div>
                <div style="font-size: 11.5px; color: var(--text-muted)">{{ r.host_name }}</div>
              </td>
              <td>
                <span :class="['badge', r.status === 'online' ? 'badge-green' : 'badge-amber']">
                  <span :class="['status-dot', r.status === 'online' ? 'pulse' : '']"></span>
                  {{ r.status === 'online' ? 'Online' : 'Stale' }}
                </span>
              </td>
              <td>
                <span :class="['badge', r.in_sync ? 'badge-green' : 'badge-amber']" class="mono">
                  v{{ toNum(r.snapshot_version) }} · {{ r.in_sync ? 'In Sync' : 'Syncing' }}
                </span>
              </td>
              <td>
                <span :class="['badge', r.k8s_connected ? 'badge-blue' : 'badge-muted']">
                  {{ r.k8s_connected ? 'Watch Active' : 'Standalone' }}
                </span>
              </td>
              <td class="mono">
                {{ formatMB(r.memory_alloc_bytes) }} · {{ r.goroutines_count }} goroutines
              </td>
              <td>
                <div>{{ formatUptime(r.started_at) }}</div>
                <div style="font-size: 11.5px; color: var(--text-muted)">
                  seen {{ formatRelative(r.last_seen_at) }}
                </div>
              </td>
              <td>
                <span v-if="r.last_error" style="color: #f87171; font-size: 12px">
                  {{ r.last_error }}
                </span>
                <span v-else style="color: var(--text-dim)">—</span>
              </td>
            </tr>
          </tbody>
        </table>
      </div>
    </div>
  </div>
</template>
