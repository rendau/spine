<script setup lang="ts">
import { onMounted, ref } from 'vue'
import { apiFetch } from '../api'
import { ApiError } from '../types'

const emit = defineEmits<{
  (e: 'authenticated'): void
}>()

const loading = ref(true)
const submitting = ref(false)
const canBootstrap = ref(false)
const errorMsg = ref('')

const name = ref('')
const username = ref('')
const password = ref('')

onMounted(async () => {
  try {
    const rep = await apiFetch<{ can_create_first_admin: boolean }>(
      '/usr/bootstrap/status',
      {},
      true,
    )
    canBootstrap.value = !!rep.can_create_first_admin
  } catch {
    canBootstrap.value = false
  } finally {
    loading.value = false
  }
})

async function handleSubmit() {
  errorMsg.value = ''
  submitting.value = true
  try {
    if (canBootstrap.value) {
      await apiFetch(
        '/usr',
        {
          method: 'POST',
          body: JSON.stringify({
            name: name.value.trim() || username.value.trim(),
            username: username.value.trim(),
            password: password.value,
          }),
        },
        true,
      )
    }

    await apiFetch(
      '/usr/login',
      {
        method: 'POST',
        body: JSON.stringify({
          username: username.value.trim(),
          password: password.value,
        }),
      },
      true,
    )

    emit('authenticated')
  } catch (err) {
    if (err instanceof ApiError) {
      errorMsg.value =
        err.code === 'not_authorized'
          ? 'Неверный логин или пароль'
          : err.message
    } else {
      errorMsg.value = 'Ошибка соединения с сервером'
    }
  } finally {
    submitting.value = false
  }
}
</script>

<template>
  <div class="auth-wrapper">
    <div class="auth-card">
      <div class="brand" style="margin-bottom: 18px">
        <span class="brand-mark">S</span>
        <div>
          <div>Spine Control Plane</div>
          <div style="font-size: 12px; font-weight: 400; color: var(--text-muted)">
            Внутренняя межсервисная ESB-шина
          </div>
        </div>
      </div>

      <div v-if="loading" class="empty-state">Проверка состояния...</div>

      <form v-else @submit.prevent="handleSubmit">
        <div v-if="canBootstrap" class="alert-info">
          База пользователей пуста. Создайте первого администратора системы.
        </div>

        <div v-if="errorMsg" class="alert-error">{{ errorMsg }}</div>

        <div style="display: flex; flex-direction: column; gap: 13px">
          <div v-if="canBootstrap" class="form-field">
            <label>Имя администратора</label>
            <input
              v-model="name"
              class="input"
              type="text"
              placeholder="Admin"
              autocomplete="name"
            />
          </div>

          <div class="form-field">
            <label>Логин</label>
            <input
              v-model="username"
              class="input"
              type="text"
              required
              placeholder="admin"
              autocomplete="username"
            />
          </div>

          <div class="form-field">
            <label>Пароль</label>
            <input
              v-model="password"
              class="input"
              type="password"
              required
              minlength="6"
              placeholder="Минимум 6 символов"
              autocomplete="current-password"
            />
          </div>

          <button class="btn btn-primary" type="submit" :disabled="submitting" style="margin-top: 6px">
            {{
              submitting
                ? 'Подождите...'
                : canBootstrap
                  ? 'Создать администратора и войти'
                  : 'Войти в Spine'
            }}
          </button>
        </div>
      </form>
    </div>
  </div>
</template>
