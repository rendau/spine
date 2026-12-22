<script setup lang="ts">
import { onMounted, ref } from 'vue'
import { apiFetch } from '../api'
import {
  ApiError,
  type ApiKeyCreateRep,
  type ApiKeyListRep,
  type ApiKeyMain,
  type OAuthGrantListRep,
  type OAuthGrantMain,
  type UsrMain,
} from '../types'

const props = defineProps<{
  currentUser: UsrMain
}>()

const emit = defineEmits<{
  (e: 'toast', msg: string): void
}>()

const apiKeys = ref<ApiKeyMain[]>([])
const oauthGrants = ref<OAuthGrantMain[]>([])
const mcpLoading = ref(false)
const loadError = ref('')
const newKeyName = ref('')
const keyCreating = ref(false)
const keyErr = ref('')
const createdSecretKey = ref('')

function formatDateTime(iso?: string): string {
  if (!iso) return '—'
  const d = new Date(iso)
  if (Number.isNaN(d.getTime()) || d.getFullYear() <= 1971) return '—'
  return d.toLocaleString('ru-RU')
}

async function copyText(val: string, label: string) {
  try {
    await navigator.clipboard.writeText(val)
    emit('toast', `${label} скопирован`)
  } catch {
    emit('toast', 'Не удалось скопировать')
  }
}

async function loadMcpCredentials() {
  if (!props.currentUser.is_admin) return
  mcpLoading.value = true
  loadError.value = ''
  try {
    const [keysRep, grantsRep] = await Promise.all([
      apiFetch<ApiKeyListRep>('/api-key'),
      apiFetch<OAuthGrantListRep>('/oauth/grant'),
    ])
    apiKeys.value = keysRep.results || []
    oauthGrants.value = grantsRep.results || []
  } catch (err) {
    loadError.value = err instanceof ApiError ? err.message : 'Не удалось загрузить данные MCP'
  } finally {
    mcpLoading.value = false
  }
}

async function createApiKey() {
  const name = newKeyName.value.trim()
  if (!name) return
  keyErr.value = ''
  keyCreating.value = true
  try {
    const rep = await apiFetch<ApiKeyCreateRep>('/api-key', {
      method: 'POST',
      body: JSON.stringify({ name }),
    })
    createdSecretKey.value = rep.key
    newKeyName.value = ''
    emit('toast', 'API-ключ выпущен')
    await loadMcpCredentials()
  } catch (err) {
    keyErr.value = err instanceof ApiError ? err.message : 'Не удалось создать ключ'
  } finally {
    keyCreating.value = false
  }
}

async function deleteApiKey(k: ApiKeyMain) {
  if (!confirm(`Удалить API-ключ «${k.name}» (${k.key_prefix}…)?`)) return
  try {
    await apiFetch(`/api-key/${encodeURIComponent(k.id)}`, { method: 'DELETE' })
    emit('toast', 'API-ключ удалён')
    await loadMcpCredentials()
  } catch (err) {
    emit('toast', err instanceof ApiError ? err.message : 'Ошибка удаления ключа')
  }
}

async function disconnectOAuthGrant(g: OAuthGrantMain) {
  if (!confirm(`Отключить приложение «${g.client_name}»?`)) return
  try {
    await apiFetch(`/oauth/grant/${encodeURIComponent(g.id)}`, { method: 'DELETE' })
    emit('toast', 'Приложение отключено')
    await loadMcpCredentials()
  } catch (err) {
    emit('toast', err instanceof ApiError ? err.message : 'Ошибка отключения')
  }
}

onMounted(() => {
  void loadMcpCredentials()
})
</script>

<template>
  <div>
    <div class="page-header">
      <div>
        <h1 class="page-title">MCP</h1>
        <p class="page-subtitle">
          Подключённые приложения OAuth 2.1 и API-ключи для MCP-сервера Spine
        </p>
      </div>
      <button v-if="currentUser.is_admin" type="button" class="btn" @click="loadMcpCredentials">
        <svg
          :class="{ 'icon-spin': mcpLoading }"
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

    <div v-if="!currentUser.is_admin" class="card">
      <div class="empty-state">
        Управление доступом к MCP-серверу доступно только администраторам.
      </div>
    </div>

    <template v-else>
      <div v-if="loadError" class="alert-error">{{ loadError }}</div>

      <div class="card" style="margin-bottom: 18px">
        <div style="font-weight: 600; margin-bottom: 4px">Подключённые приложения MCP (OAuth)</div>
        <div style="color: var(--text-muted); font-size: 12.5px; margin-bottom: 14px">
          AI-клиенты (Claude, Antigravity и др.), авторизованные через OAuth 2.1 на MCP-порту
        </div>

        <div v-if="mcpLoading && oauthGrants.length === 0" class="empty-state" style="padding: 16px">
          Загрузка...
        </div>
        <div v-else-if="oauthGrants.length === 0" style="color: var(--text-muted); font-size: 13px">
          Нет активных OAuth-подключений.
        </div>
        <div v-else class="table-wrap">
          <table class="data-table">
            <thead>
              <tr>
                <th>Клиент</th>
                <th>Redirect Host</th>
                <th>Подключён</th>
                <th>Последний вызов</th>
                <th style="text-align: right">Действия</th>
              </tr>
            </thead>
            <tbody>
              <tr v-for="g in oauthGrants" :key="g.id">
                <td style="font-weight: 600">{{ g.client_name }}</td>
                <td class="mono">{{ g.redirect_host || '—' }}</td>
                <td>{{ formatDateTime(g.connected_at || g.created_at) }}</td>
                <td>{{ formatDateTime(g.last_used_at) }}</td>
                <td style="text-align: right; white-space: nowrap">
                  <button class="btn btn-sm btn-danger" @click="disconnectOAuthGrant(g)">
                    Отключить
                  </button>
                </td>
              </tr>
            </tbody>
          </table>
        </div>
      </div>

      <div class="card">
        <div style="font-weight: 600; margin-bottom: 4px">API-ключи MCP</div>
        <div style="color: var(--text-muted); font-size: 12.5px; margin-bottom: 14px">
          Долгоживущие ключи <code class="mono">spk_…</code> для прямого подключения к MCP-серверу
        </div>

        <div v-if="keyErr" class="alert-error">{{ keyErr }}</div>

        <Transition name="fade-slide">
          <div v-if="createdSecretKey" class="alert-info" style="margin-bottom: 14px">
            <div style="font-weight: 600; margin-bottom: 6px">
              Сохраните ключ — он показывается только один раз:
            </div>
            <div style="display: flex; align-items: center; gap: 10px; flex-wrap: wrap">
              <code class="mono" style="word-break: break-all; color: #fff">
                {{ createdSecretKey }}
              </code>
              <button
                type="button"
                class="btn btn-sm btn-primary"
                @click="copyText(createdSecretKey, 'API-ключ')"
              >
                Копировать
              </button>
              <button type="button" class="btn btn-sm" @click="createdSecretKey = ''">Скрыть</button>
            </div>
          </div>
        </Transition>

        <form
          style="display: flex; gap: 10px; align-items: center; margin-bottom: 14px; flex-wrap: wrap"
          @submit.prevent="createApiKey"
        >
          <input
            v-model="newKeyName"
            class="input"
            style="width: 280px; max-width: 100%"
            placeholder="Название ключа (напр. local-cli)"
            required
          />
          <button type="submit" class="btn btn-primary" :disabled="keyCreating">
            + Выпустить ключ
          </button>
        </form>

        <div v-if="mcpLoading && apiKeys.length === 0" class="empty-state" style="padding: 16px">
          Загрузка...
        </div>
        <div v-else-if="apiKeys.length === 0" style="color: var(--text-muted); font-size: 13px">
          API-ключи ещё не созданы.
        </div>
        <div v-else class="table-wrap">
          <table class="data-table">
            <thead>
              <tr>
                <th>Название</th>
                <th>Префикс</th>
                <th>Создан</th>
                <th>Последний вызов</th>
                <th style="text-align: right">Действия</th>
              </tr>
            </thead>
            <tbody>
              <tr v-for="k in apiKeys" :key="k.id">
                <td style="font-weight: 600">{{ k.name }}</td>
                <td class="mono">{{ k.key_prefix }}…</td>
                <td>{{ formatDateTime(k.created_at) }}</td>
                <td>{{ formatDateTime(k.last_used_at) }}</td>
                <td style="text-align: right; white-space: nowrap">
                  <button class="btn btn-sm btn-danger" @click="deleteApiKey(k)">Удалить</button>
                </td>
              </tr>
            </tbody>
          </table>
        </div>
      </div>
    </template>
  </div>
</template>
