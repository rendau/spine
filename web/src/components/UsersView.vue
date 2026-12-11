<script setup lang="ts">
import { onMounted, ref } from 'vue'
import { apiFetch } from '../api'
import { ApiError, type UsrMain, toNum } from '../types'

const props = defineProps<{
  currentUser: UsrMain
}>()

const emit = defineEmits<{
  (e: 'toast', msg: string): void
  (e: 'profileUpdated'): void
}>()

const users = ref<UsrMain[]>([])
const loading = ref(false)

// Смена своего профиля/пароля
const profileName = ref(props.currentUser.name)
const currentPassword = ref('')
const newPassword = ref('')
const profileSaving = ref(false)
const profileErr = ref('')

// Создание/редактирование пользователя админом
const showUserModal = ref(false)
const editingUser = ref<UsrMain | null>(null)
const uName = ref('')
const uUsername = ref('')
const uPassword = ref('')
const uIsAdmin = ref(true)
const uActive = ref(true)
const uSaving = ref(false)
const uErr = ref('')

async function loadUsers() {
  loading.value = true
  try {
    const rep = await apiFetch<{ results: UsrMain[] }>(
      '/usr?list_params.page=0&list_params.page_size=200&list_params.with_total_count=true',
    )
    users.value = rep.results || []
  } finally {
    loading.value = false
  }
}

async function saveProfile() {
  profileErr.value = ''
  profileSaving.value = true
  try {
    const body: Record<string, unknown> = {
      name: profileName.value.trim(),
    }
    if (newPassword.value) {
      body.password = newPassword.value
      body.current_password = currentPassword.value
    }
    await apiFetch('/usr/profile', {
      method: 'PUT',
      body: JSON.stringify(body),
    })
    currentPassword.value = ''
    newPassword.value = ''
    emit('toast', 'Профиль обновлён')
    emit('profileUpdated')
  } catch (err) {
    profileErr.value = err instanceof ApiError ? err.message : 'Ошибка обновления профиля'
  } finally {
    profileSaving.value = false
  }
}

function openCreateUser() {
  editingUser.value = null
  uName.value = ''
  uUsername.value = ''
  uPassword.value = ''
  uIsAdmin.value = true
  uActive.value = true
  uErr.value = ''
  showUserModal.value = true
}

function openEditUser(u: UsrMain) {
  editingUser.value = u
  uName.value = u.name
  uUsername.value = u.username
  uPassword.value = ''
  uIsAdmin.value = u.is_admin
  uActive.value = u.active
  uErr.value = ''
  showUserModal.value = true
}

async function saveUser() {
  uErr.value = ''
  uSaving.value = true
  try {
    const body: Record<string, unknown> = {
      name: uName.value.trim(),
      username: uUsername.value.trim(),
      is_admin: uIsAdmin.value,
      active: uActive.value,
    }
    if (uPassword.value) {
      body.password = uPassword.value
    }

    if (editingUser.value) {
      await apiFetch(`/usr/${toNum(editingUser.value.id)}`, {
        method: 'PUT',
        body: JSON.stringify(body),
      })
      emit('toast', 'Пользователь обновлён')
    } else {
      await apiFetch('/usr', {
        method: 'POST',
        body: JSON.stringify(body),
      })
      emit('toast', 'Пользователь создан')
    }
    showUserModal.value = false
    await loadUsers()
  } catch (err) {
    uErr.value = err instanceof ApiError ? err.message : 'Ошибка сохранения'
  } finally {
    uSaving.value = false
  }
}

async function deleteUser(u: UsrMain) {
  if (!confirm(`Удалить пользователя ${u.username}?`)) return
  try {
    await apiFetch(`/usr/${toNum(u.id)}`, { method: 'DELETE' })
    emit('toast', 'Пользователь удалён')
    await loadUsers()
  } catch (err) {
    emit('toast', err instanceof ApiError ? err.message : 'Ошибка удаления')
  }
}

onMounted(() => {
  void loadUsers()
})
</script>

<template>
  <div>
    <div class="page-header">
      <div>
        <h1 class="page-title">Пользователи и профиль</h1>
        <p class="page-subtitle">Управление доступом к Control Plane Spine</p>
      </div>
      <button v-if="currentUser.is_admin" class="btn btn-primary" @click="openCreateUser">
        + Добавить пользователя
      </button>
    </div>

    <div class="card" style="margin-bottom: 18px; max-width: 640px">
      <div style="font-weight: 600; margin-bottom: 12px">
        Мой профиль (<code class="mono">{{ currentUser.username }}</code>)
      </div>
      <div v-if="profileErr" class="alert-error">{{ profileErr }}</div>
      <form class="form-grid" @submit.prevent="saveProfile">
        <div class="form-field full">
          <label>Отображаемое имя</label>
          <input v-model="profileName" class="input" type="text" />
        </div>
        <div class="form-field">
          <label>Текущий пароль (для смены)</label>
          <input
            v-model="currentPassword"
            class="input"
            type="password"
            autocomplete="current-password"
          />
        </div>
        <div class="form-field">
          <label>Новый пароль (мин. 6 символов)</label>
          <input
            v-model="newPassword"
            class="input"
            type="password"
            minlength="6"
            autocomplete="new-password"
          />
        </div>
        <div class="form-field full" style="align-items: flex-start">
          <button type="submit" class="btn btn-primary" :disabled="profileSaving">
            Сохранить профиль
          </button>
        </div>
      </form>
    </div>

    <div class="card">
      <div style="font-weight: 600; margin-bottom: 12px">Учётные записи</div>
      <div v-if="loading" class="empty-state">Загрузка...</div>
      <div v-else class="table-wrap">
        <table class="data-table">
          <thead>
            <tr>
              <th>ID</th>
              <th>Логин</th>
              <th>Имя</th>
              <th>Роль</th>
              <th>Статус</th>
              <th v-if="currentUser.is_admin" style="text-align: right">Действия</th>
            </tr>
          </thead>
          <tbody>
            <tr v-for="u in users" :key="String(u.id)">
              <td class="mono">{{ u.id }}</td>
              <td class="mono" style="font-weight: 600">{{ u.username }}</td>
              <td>{{ u.name || '—' }}</td>
              <td>
                <span :class="['badge', u.is_admin ? 'badge-purple' : 'badge-muted']">
                  {{ u.is_admin ? 'Admin' : 'Viewer' }}
                </span>
              </td>
              <td>
                <span :class="['badge', u.active ? 'badge-green' : 'badge-red']">
                  {{ u.active ? 'Active' : 'Blocked' }}
                </span>
              </td>
              <td v-if="currentUser.is_admin" style="text-align: right">
                <button class="btn btn-sm" style="margin-right: 6px" @click="openEditUser(u)">
                  Изменить
                </button>
                <button
                  v-if="toNum(u.id) !== toNum(currentUser.id)"
                  class="btn btn-sm btn-danger"
                  @click="deleteUser(u)"
                >
                  Удалить
                </button>
              </td>
            </tr>
          </tbody>
        </table>
      </div>
    </div>

    <div v-if="showUserModal" class="modal-backdrop" @click.self="showUserModal = false">
      <div class="modal" style="max-width: 460px">
        <h2 class="modal-title">
          {{ editingUser ? `Пользователь ${editingUser.username}` : 'Новый пользователь' }}
        </h2>
        <div v-if="uErr" class="alert-error">{{ uErr }}</div>
        <form style="display: flex; flex-direction: column; gap: 13px" @submit.prevent="saveUser">
          <div class="form-field">
            <label>Логин</label>
            <input v-model="uUsername" class="input mono" required />
          </div>
          <div class="form-field">
            <label>Имя</label>
            <input v-model="uName" class="input" />
          </div>
          <div class="form-field">
            <label>{{ editingUser ? 'Новый пароль (оставьте пустым, чтобы не менять)' : 'Пароль' }}</label>
            <input
              v-model="uPassword"
              class="input"
              type="password"
              :required="!editingUser"
              minlength="6"
            />
          </div>
          <div style="display: flex; gap: 20px">
            <label style="display: flex; align-items: center; gap: 6px; cursor: pointer">
              <input v-model="uIsAdmin" type="checkbox" /> Администратор
            </label>
            <label style="display: flex; align-items: center; gap: 6px; cursor: pointer">
              <input v-model="uActive" type="checkbox" /> Активен
            </label>
          </div>
          <div style="display: flex; justify-content: flex-end; gap: 10px; margin-top: 8px">
            <button type="button" class="btn" @click="showUserModal = false">Отмена</button>
            <button type="submit" class="btn btn-primary" :disabled="uSaving">Сохранить</button>
          </div>
        </form>
      </div>
    </div>
  </div>
</template>
