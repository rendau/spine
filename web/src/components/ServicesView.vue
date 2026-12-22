<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref, watch } from 'vue'
import { apiFetch } from '../api'
import {
  ApiError,
  type K8sSvcItem,
  type K8sSvcListRep,
  type SvcListRep,
  type SvcMain,
  toNum,
} from '../types'

const props = defineProps<{
  isAdmin: boolean
  defaultDomain: string
}>()

const emit = defineEmits<{
  (e: 'toast', msg: string): void
  (e: 'changed'): void
}>()

const items = ref<SvcMain[]>([])
const spineDomain = ref(props.defaultDomain || 'spine.internal')
const loading = ref(false)
const listError = ref('')
const search = ref('')
const kindFilter = ref<'' | 'k8s' | 'external'>('')
let searchTimer: ReturnType<typeof setTimeout> | null = null

const showModal = ref(false)
const editingId = ref<number | null>(null)
const saving = ref(false)
const formError = ref('')
const copiedVal = ref('')
let copiedTimer: ReturnType<typeof setTimeout> | null = null

// Kubernetes discovery state
const k8sLoading = ref(false)
const k8sAvailable = ref(false)
const k8sItems = ref<K8sSvcItem[]>([])
const k8sSearch = ref('')

const form = ref({
  kind: 'k8s' as 'k8s' | 'external',
  alias: '',
  title: '',
  description: '',
  k8s_namespace: '',
  k8s_service: '',
  upstream_host: '',
  http_port: 80,
  grpc_port: 0,
  tls_enabled: false,
  enabled: true,
})

const filteredK8s = computed(() => {
  const q = k8sSearch.value.trim().toLowerCase()
  if (!q) return k8sItems.value
  return k8sItems.value.filter((it) =>
    `${it.namespace}/${it.name}`.toLowerCase().includes(q),
  )
})

const hasActiveFilter = computed(() => Boolean(search.value.trim() || kindFilter.value))

const previewHttpUrl = computed(() => {
  const a = form.value.alias.trim().toLowerCase() || '<alias>'
  return `http://${a}.${spineDomain.value}`
})

const previewGrpcAddr = computed(() => {
  const a = form.value.alias.trim().toLowerCase() || '<alias>'
  return `${a}.${spineDomain.value}:5050`
})

async function loadServices() {
  if (searchTimer) {
    clearTimeout(searchTimer)
    searchTimer = null
  }
  loading.value = true
  listError.value = ''
  try {
    const params = new URLSearchParams()
    params.set('list_params.page', '0')
    params.set('list_params.page_size', '500')
    params.set('list_params.with_total_count', 'true')
    if (search.value.trim()) params.set('search', search.value.trim())
    if (kindFilter.value) params.set('kind', kindFilter.value)

    const rep = await apiFetch<SvcListRep>(`/svc?${params.toString()}`)
    items.value = rep.results || []
    if (rep.spine_domain) spineDomain.value = rep.spine_domain
  } catch (err) {
    listError.value = err instanceof ApiError ? err.message : 'Не удалось загрузить список сервисов'
  } finally {
    loading.value = false
  }
}

function resetFilters() {
  search.value = ''
  kindFilter.value = ''
  void loadServices()
}

watch(search, () => {
  if (searchTimer) clearTimeout(searchTimer)
  searchTimer = setTimeout(() => {
    void loadServices()
  }, 250)
})

async function loadK8sServices() {
  k8sLoading.value = true
  try {
    const rep = await apiFetch<K8sSvcListRep>('/k8s-svc')
    k8sAvailable.value = !!rep.k8s_available
    k8sItems.value = rep.results || []
  } catch {
    k8sAvailable.value = false
  } finally {
    k8sLoading.value = false
  }
}

function openCreate(initialKind: 'k8s' | 'external') {
  editingId.value = null
  formError.value = ''
  k8sSearch.value = ''
  form.value = {
    kind: initialKind,
    alias: '',
    title: '',
    description: '',
    k8s_namespace: 'default',
    k8s_service: '',
    upstream_host: '',
    http_port: 80,
    grpc_port: 0,
    tls_enabled: false,
    enabled: true,
  }
  showModal.value = true
  if (initialKind === 'k8s') {
    void loadK8sServices()
  }
}

function openEdit(item: SvcMain) {
  editingId.value = toNum(item.id)
  formError.value = ''
  form.value = {
    kind: item.kind === 'external' ? 'external' : 'k8s',
    alias: item.alias,
    title: item.title,
    description: item.description,
    k8s_namespace: item.k8s_namespace,
    k8s_service: item.k8s_service,
    upstream_host: item.upstream_host,
    http_port: item.http_port || 0,
    grpc_port: item.grpc_port || 0,
    tls_enabled: item.tls_enabled,
    enabled: item.enabled,
  }
  showModal.value = true
}

function pickK8sService(it: K8sSvcItem) {
  form.value.kind = 'k8s'
  form.value.k8s_namespace = it.namespace
  form.value.k8s_service = it.name
  form.value.alias = it.suggested_alias || it.name
  form.value.title = `${it.name} (${it.namespace})`
  form.value.http_port = it.suggested_http_port || 0
  form.value.grpc_port = it.suggested_grpc_port || 0
}

async function saveForm() {
  formError.value = ''
  saving.value = true
  try {
    const payload = {
      alias: form.value.alias.trim().toLowerCase(),
      title: form.value.title.trim(),
      description: form.value.description.trim(),
      kind: form.value.kind,
      k8s_namespace: form.value.kind === 'k8s' ? form.value.k8s_namespace.trim() : '',
      k8s_service: form.value.kind === 'k8s' ? form.value.k8s_service.trim() : '',
      upstream_host: form.value.kind === 'external' ? form.value.upstream_host.trim() : '',
      http_port: Number(form.value.http_port) || 0,
      grpc_port: Number(form.value.grpc_port) || 0,
      tls_enabled: form.value.kind === 'external' ? form.value.tls_enabled : false,
      enabled: form.value.enabled,
    }

    if (editingId.value) {
      await apiFetch(`/svc/${editingId.value}`, {
        method: 'PUT',
        body: JSON.stringify(payload),
      })
      emit('toast', `Сервис ${payload.alias} обновлён и доставлен в роутеры`)
    } else {
      await apiFetch('/svc', {
        method: 'POST',
        body: JSON.stringify(payload),
      })
      emit('toast', `Сервис ${payload.alias} добавлен в шину`)
    }

    showModal.value = false
    await loadServices()
    emit('changed')
  } catch (err) {
    formError.value = err instanceof ApiError ? err.message : 'Ошибка сохранения сервиса'
  } finally {
    saving.value = false
  }
}

async function toggleEnabled(item: SvcMain) {
  if (!props.isAdmin) return
  try {
    await apiFetch(`/svc/${toNum(item.id)}`, {
      method: 'PUT',
      body: JSON.stringify({ enabled: !item.enabled }),
    })
    item.enabled = !item.enabled
    emit('toast', `${item.alias}: ${item.enabled ? 'включён' : 'выключен'}`)
    emit('changed')
  } catch (err) {
    emit('toast', err instanceof ApiError ? err.message : 'Ошибка обновления')
  }
}

async function removeService(item: SvcMain) {
  if (!confirm(`Удалить сервис "${item.alias}" из маршрутизации Spine?`)) return
  try {
    await apiFetch(`/svc/${toNum(item.id)}`, { method: 'DELETE' })
    emit('toast', `Сервис ${item.alias} удалён`)
    await loadServices()
    emit('changed')
  } catch (err) {
    emit('toast', err instanceof ApiError ? err.message : 'Ошибка удаления')
  }
}

async function copyText(val: string) {
  copiedVal.value = val
  if (copiedTimer) clearTimeout(copiedTimer)
  copiedTimer = setTimeout(() => {
    copiedVal.value = ''
  }, 1200)
  try {
    await navigator.clipboard.writeText(val)
    emit('toast', `Скопировано: ${val}`)
  } catch {
    emit('toast', val)
  }
}

function onKeyDown(ev: KeyboardEvent) {
  if (ev.key === 'Escape' && showModal.value && !saving.value) {
    showModal.value = false
  }
}

onMounted(() => {
  document.addEventListener('keydown', onKeyDown)
  void loadServices()
})

onUnmounted(() => {
  document.removeEventListener('keydown', onKeyDown)
  if (searchTimer) clearTimeout(searchTimer)
  if (copiedTimer) clearTimeout(copiedTimer)
})
</script>

<template>
  <div>
    <div class="page-header">
      <div>
        <h1 class="page-title">Реестр целевых сервисов</h1>
        <p class="page-subtitle">
          Zero-code маршрутизация по зоне <code class="mono">*.{{ spineDomain }}</code> — изменения
          мгновенно уходят во все поды <code class="mono">spine-sync-router</code>
        </p>
      </div>
      <div v-if="isAdmin" class="toolbar-group">
        <button class="btn btn-primary" @click="openCreate('k8s')">
          + Добавить из Kubernetes
        </button>
        <button class="btn" @click="openCreate('external')">+ Внешний хост</button>
      </div>
    </div>

    <div class="card">
      <div class="toolbar">
        <div class="toolbar-group">
          <input
            v-model="search"
            class="input"
            style="width: 280px; max-width: 100%"
            placeholder="Поиск по alias, сервису, namespace..."
            @keyup.enter="loadServices"
          />
          <select
            v-model="kindFilter"
            class="select"
            style="min-width: 156px"
            @change="loadServices"
          >
            <option value="">Все типы</option>
            <option value="k8s">Kubernetes</option>
            <option value="external">Внешние хосты</option>
          </select>
          <button type="button" class="btn" @click="loadServices">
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
        <div style="color: var(--text-muted); font-size: 12.5px">
          Всего сервисов: <strong>{{ items.length }}</strong>
        </div>
      </div>

      <div v-if="listError" class="alert-error">{{ listError }}</div>

      <div v-if="loading && items.length === 0" class="empty-state">Загрузка сервисов...</div>
      <div v-else-if="items.length === 0 && hasActiveFilter" class="empty-state">
        <div>По заданному фильтру сервисы не найдены.</div>
        <button class="btn btn-sm" style="margin-top: 10px" @click="resetFilters">
          Сбросить фильтр
        </button>
      </div>
      <div v-else-if="items.length === 0" class="empty-state">
        В шине пока не зарегистрировано ни одного сервиса.<template v-if="isAdmin">
          Нажмите «Добавить из Kubernetes», чтобы подключить первый маршрут.
        </template>
      </div>

      <div v-else class="table-wrap">
        <table class="data-table">
          <thead>
            <tr>
              <th>Alias / Имя</th>
              <th>Тип и назначение</th>
              <th>Порты upstream</th>
              <th>Адреса в шине (клик = копировать)</th>
              <th>Статус</th>
              <th v-if="isAdmin" style="text-align: right">Действия</th>
            </tr>
          </thead>
          <tbody>
            <tr v-for="svc in items" :key="String(svc.id)">
              <td>
                <div style="font-weight: 650; color: #fff" class="mono">{{ svc.alias }}</div>
                <div v-if="svc.title && svc.title !== svc.alias" style="color: var(--text-muted); font-size: 12px">
                  {{ svc.title }}
                </div>
              </td>
              <td>
                <div style="display: flex; align-items: center; gap: 7px">
                  <span :class="['badge', svc.kind === 'k8s' ? 'badge-blue' : 'badge-purple']">
                    {{ svc.kind === 'k8s' ? 'K8s' : svc.tls_enabled ? 'External TLS' : 'External' }}
                  </span>
                  <span class="mono" style="color: var(--text)">
                    {{
                      svc.kind === 'k8s'
                        ? `${svc.k8s_namespace}/${svc.k8s_service}`
                        : svc.upstream_host
                    }}
                  </span>
                </div>
              </td>
              <td class="mono">
                <span v-if="svc.http_port > 0" class="badge badge-muted" style="margin-right: 5px">
                  HTTP :{{ svc.http_port }}
                </span>
                <span v-if="svc.grpc_port > 0" class="badge badge-muted">
                  gRPC :{{ svc.grpc_port }}
                </span>
                <span v-if="svc.http_port <= 0 && svc.grpc_port <= 0" style="color: var(--text-dim)">
                  —
                </span>
              </td>
              <td>
                <button
                  v-if="svc.http_port > 0"
                  type="button"
                  :class="[
                    'copy-pill mono',
                    copiedVal === `http://${svc.alias}.${spineDomain}` ? 'copied' : '',
                  ]"
                  title="Нажмите, чтобы скопировать HTTP URL"
                  @click="copyText(`http://${svc.alias}.${spineDomain}`)"
                >
                  <span class="copy-tag">
                    {{
                      copiedVal === `http://${svc.alias}.${spineDomain}` ? '✓ HTTP' : 'HTTP'
                    }}
                  </span>
                  <span>http://{{ svc.alias }}.{{ spineDomain }}</span>
                </button>
                <button
                  v-if="svc.grpc_port > 0"
                  type="button"
                  :class="[
                    'copy-pill mono',
                    copiedVal === `${svc.alias}.${spineDomain}:5050` ? 'copied' : '',
                  ]"
                  title="Нажмите, чтобы скопировать gRPC адрес"
                  @click="copyText(`${svc.alias}.${spineDomain}:5050`)"
                >
                  <span class="copy-tag">
                    {{
                      copiedVal === `${svc.alias}.${spineDomain}:5050` ? '✓ gRPC' : 'gRPC'
                    }}
                  </span>
                  <span>{{ svc.alias }}.{{ spineDomain }}:5050</span>
                </button>
                <span v-if="svc.http_port <= 0 && svc.grpc_port <= 0" style="color: var(--text-dim)">
                  —
                </span>
              </td>
              <td>
                <button
                  type="button"
                  class="badge"
                  :class="svc.enabled ? 'badge-green' : 'badge-amber'"
                  :disabled="!isAdmin"
                  :title="isAdmin ? 'Нажмите, чтобы переключить статус маршрута' : undefined"
                  @click="toggleEnabled(svc)"
                >
                  <span :class="['status-dot', svc.enabled ? 'pulse' : '']"></span>
                  {{ svc.enabled ? 'Активен' : 'Отключён' }}
                </button>
              </td>
              <td v-if="isAdmin" style="text-align: right; white-space: nowrap">
                <button class="btn btn-sm" style="margin-right: 6px" @click="openEdit(svc)">
                  Изменить
                </button>
                <button class="btn btn-sm btn-danger" @click="removeService(svc)">Удалить</button>
              </td>
            </tr>
          </tbody>
        </table>
      </div>
    </div>

    <!-- Модальное окно создания/редактирования -->
    <Transition name="modal">
      <div v-if="showModal" class="modal-backdrop" @mousedown.self="!saving && (showModal = false)">
        <div class="modal">
          <h2 class="modal-title">
            {{ editingId ? `Редактирование сервиса ${form.alias}` : 'Регистрация сервиса в Spine' }}
          </h2>

          <div class="toolbar-group" style="margin-bottom: 16px">
            <button
              type="button"
              :class="['btn', form.kind === 'k8s' ? 'btn-primary' : '']"
              @click="
                form.kind = 'k8s';
                if (k8sItems.length === 0) loadK8sServices()
              "
            >
              Kubernetes Service
            </button>
            <button
              type="button"
              :class="['btn', form.kind === 'external' ? 'btn-primary' : '']"
              @click="form.kind = 'external'"
            >
              Внешний хост (вне кластера)
            </button>
          </div>

          <!-- Выбор из живого списка k8s Services -->
          <Transition name="fade-slide">
            <div
              v-if="form.kind === 'k8s' && !editingId"
              style="
                margin-bottom: 16px;
                padding-bottom: 14px;
                border-bottom: 1px solid var(--border);
              "
            >
          <div style="display: flex; justify-content: space-between; align-items: center; margin-bottom: 6px">
            <span style="font-size: 12.5px; color: var(--text-muted); font-weight: 500">
              Быстрый выбор из кластера Kubernetes
            </span>
            <button type="button" class="btn btn-sm" @click="loadK8sServices">
              <svg
                :class="{ 'icon-spin': k8sLoading }"
                width="13"
                height="13"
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
              Обновить список
            </button>
          </div>

          <div
            v-if="k8sLoading && k8sItems.length === 0"
            style="font-size: 12.5px; color: var(--text-muted)"
          >
            Загрузка сервисов из кластера...
          </div>

          <div
            v-else-if="!k8sAvailable"
            style="font-size: 12.5px; color: var(--text-muted)"
          >
            Kubernetes API недоступен в текущем окружении — заполните namespace и имя сервиса вручную.
          </div>

          <div
            v-else-if="k8sItems.length === 0"
            style="font-size: 12.5px; color: var(--text-muted)"
          >
            Сервисы в кластере не найдены.
          </div>

          <template v-else>
            <input
              v-model="k8sSearch"
              class="input"
              style="width: 100%; margin-bottom: 8px"
              placeholder="Фильтр по namespace/service..."
            />
            <div class="k8s-picker-list">
              <div
                v-if="filteredK8s.length === 0"
                style="padding: 12px; font-size: 12.5px; color: var(--text-muted); text-align: center"
              >
                Ничего не найдено по запросу
              </div>
              <div
                v-for="ks in filteredK8s"
                :key="`${ks.namespace}/${ks.name}`"
                :class="[
                  'k8s-picker-item',
                  ks.namespace === form.k8s_namespace && ks.name === form.k8s_service
                    ? 'selected'
                    : '',
                ]"
                @click="pickK8sService(ks)"
              >
                <div>
                  <span class="mono" style="font-weight: 600">{{ ks.namespace }}/{{ ks.name }}</span>
                  <span
                    v-if="ks.registered"
                    class="badge badge-green"
                    style="margin-left: 8px"
                  >
                    в шине ({{ ks.registered_alias }})
                  </span>
                </div>
                <div class="mono" style="font-size: 11.5px; color: var(--text-muted)">
                  <span v-for="p in ks.ports" :key="`${p.name}-${p.port}`" style="margin-left: 8px">
                    {{ p.name || p.protocol }}:{{ p.port }}
                  </span>
                </div>
              </div>
            </div>
          </template>
            </div>
          </Transition>

          <div v-if="formError" class="alert-error">{{ formError }}</div>

        <form @submit.prevent="saveForm">
          <div class="form-grid">
            <div class="form-field">
              <label>Alias в шине (поддомен)</label>
              <input
                v-model="form.alias"
                class="input mono"
                required
                placeholder="order"
              />
            </div>

            <div class="form-field">
              <label>Название</label>
              <input v-model="form.title" class="input" placeholder="Сервис заказов" />
            </div>

            <template v-if="form.kind === 'k8s'">
              <div class="form-field">
                <label>Kubernetes Namespace</label>
                <input v-model="form.k8s_namespace" class="input mono" required placeholder="prod" />
              </div>
              <div class="form-field">
                <label>Kubernetes Service</label>
                <input v-model="form.k8s_service" class="input mono" required placeholder="order-api" />
              </div>
            </template>

            <template v-else>
              <div class="form-field full">
                <label>Upstream Host (домен или IP)</label>
                <input
                  v-model="form.upstream_host"
                  class="input mono"
                  required
                  placeholder="erp.company.internal"
                />
              </div>
            </template>

            <div class="form-field">
              <label>HTTP порт сервиса (0 — нет)</label>
              <input v-model.number="form.http_port" class="input mono" type="number" min="0" max="65535" />
            </div>

            <div class="form-field">
              <label>gRPC порт сервиса (0 — нет)</label>
              <input v-model.number="form.grpc_port" class="input mono" type="number" min="0" max="65535" />
            </div>

            <div class="form-field full">
              <label>Описание (опционально)</label>
              <input v-model="form.description" class="input" placeholder="Примечание для команды" />
            </div>

            <div class="form-field full" style="flex-direction: row; gap: 20px; align-items: center">
              <label style="display: flex; align-items: center; gap: 7px; color: var(--text); cursor: pointer">
                <input v-model="form.enabled" type="checkbox" />
                Маршрут включён
              </label>

              <label
                v-if="form.kind === 'external'"
                style="display: flex; align-items: center; gap: 7px; color: var(--text); cursor: pointer"
              >
                <input v-model="form.tls_enabled" type="checkbox" />
                Подключаться к upstream по TLS (HTTPS / gRPC TLS)
              </label>
            </div>
          </div>

          <div
            style="
              margin-top: 16px;
              padding: 10px 12px;
              background: var(--bg);
              border: 1px solid var(--border);
              border-radius: 6px;
              font-size: 12.5px;
            "
          >
            <div style="color: var(--text-muted); margin-bottom: 4px">Адреса в шине для клиентов:</div>
            <div v-if="form.http_port > 0" class="mono">HTTP: {{ previewHttpUrl }}</div>
            <div v-if="form.grpc_port > 0" class="mono">gRPC: {{ previewGrpcAddr }}</div>
            <div
              v-if="form.http_port <= 0 && form.grpc_port <= 0"
              style="color: var(--amber)"
            >
              Укажите HTTP и/или gRPC порт больше 0
            </div>
          </div>

          <div style="display: flex; justify-content: flex-end; gap: 10px; margin-top: 18px">
            <button type="button" class="btn" @click="showModal = false">Отмена</button>
            <button type="submit" class="btn btn-primary" :disabled="saving">
              {{ saving ? 'Сохранение...' : editingId ? 'Сохранить' : 'Добавить в шину' }}
            </button>
          </div>
        </form>
        </div>
      </div>
    </Transition>
  </div>
</template>
