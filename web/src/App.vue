<script setup lang="ts">
import { onMounted, onUnmounted, ref } from 'vue'
import { apiFetch, setUnauthorizedListener } from './api'
import AuthView from './components/AuthView.vue'
import ServicesView from './components/ServicesView.vue'
import TopologyView from './components/TopologyView.vue'
import RoutersView from './components/RoutersView.vue'
import UsersView from './components/UsersView.vue'
import { type SnapshotVersionRep, type UsrMain, toNum } from './types'

type PageKey = 'services' | 'topology' | 'routers' | 'users'

function routeFromPathname(pathname: string): PageKey {
  if (pathname.startsWith('/topology')) return 'topology'
  if (pathname.startsWith('/routers')) return 'routers'
  if (pathname.startsWith('/users')) return 'users'
  return 'services'
}

const bootLoading = ref(true)
const currentUser = ref<UsrMain | null>(null)
const currentPage = ref<PageKey>(routeFromPathname(window.location.pathname))
const snapshotVersion = ref(0)
const snapshotHash = ref('')
const spineDomain = ref('spine.internal')

const toastMsg = ref('')
let toastTimer: ReturnType<typeof setTimeout> | null = null

function showToast(msg: string) {
  toastMsg.value = msg
  if (toastTimer) clearTimeout(toastTimer)
  toastTimer = setTimeout(() => {
    toastMsg.value = ''
  }, 2800)
}

function navigate(page: PageKey) {
  currentPage.value = page
  const targetPath = `/${page}`
  if (window.location.pathname !== targetPath) {
    window.history.pushState({}, '', targetPath)
  }
}

function onPopState() {
  currentPage.value = routeFromPathname(window.location.pathname)
}

async function refreshSnapshotMeta() {
  try {
    const snap = await apiFetch<SnapshotVersionRep>('/snapshot/version', {}, true)
    snapshotVersion.value = toNum(snap.version)
    snapshotHash.value = snap.hash || ''
    if (snap.spine_domain) spineDomain.value = snap.spine_domain
  } catch {
    // ignore
  }
}

async function checkSession() {
  bootLoading.value = true
  try {
    const profile = await apiFetch<UsrMain>('/usr/profile', {}, true)
    currentUser.value = profile
    await refreshSnapshotMeta()
  } catch {
    currentUser.value = null
  } finally {
    bootLoading.value = false
  }
}

async function logout() {
  try {
    await apiFetch('/usr/logout', { method: 'POST' }, true)
  } finally {
    currentUser.value = null
  }
}

onMounted(() => {
  setUnauthorizedListener(() => {
    currentUser.value = null
  })
  window.addEventListener('popstate', onPopState)
  void checkSession()
})

onUnmounted(() => {
  window.removeEventListener('popstate', onPopState)
})
</script>

<template>
  <div v-if="bootLoading" class="auth-wrapper">
    <div style="color: var(--text-muted)">Загрузка Spine Control Plane...</div>
  </div>

  <AuthView v-else-if="!currentUser" @authenticated="checkSession" />

  <div v-else class="app-shell">
    <header class="topbar">
      <div style="display: flex; align-items: center; gap: 24px">
        <div class="brand" style="cursor: pointer" @click="navigate('services')">
          <span class="brand-mark">S</span>
          <span>Spine</span>
        </div>

        <nav class="nav-tabs">
          <button
            :class="['nav-tab', currentPage === 'services' ? 'active' : '']"
            @click="navigate('services')"
          >
            Сервисы
          </button>
          <button
            :class="['nav-tab', currentPage === 'topology' ? 'active' : '']"
            @click="navigate('topology')"
          >
            Карта вызовов и метрики
          </button>
          <button
            :class="['nav-tab', currentPage === 'routers' ? 'active' : '']"
            @click="navigate('routers')"
          >
            Роутеры
          </button>
          <button
            :class="['nav-tab', currentPage === 'users' ? 'active' : '']"
            @click="navigate('users')"
          >
            Пользователи
          </button>
        </nav>
      </div>

      <div class="topbar-right">
        <span class="badge badge-blue mono" title="Текущая версия Snapshot в Control Plane">
          Snapshot v{{ snapshotVersion }}
        </span>
        <span class="mono" style="color: var(--text-muted); font-size: 12px">
          *.{{ spineDomain }}
        </span>
        <span style="color: var(--border-strong)">|</span>
        <span style="font-size: 13px; color: var(--text-muted)">
          {{ currentUser.name || currentUser.username }}
        </span>
        <button class="btn btn-sm" @click="logout">Выйти</button>
      </div>
    </header>

    <main class="main-container">
      <ServicesView
        v-if="currentPage === 'services'"
        :is-admin="currentUser.is_admin"
        :default-domain="spineDomain"
        @toast="showToast"
        @changed="refreshSnapshotMeta"
      />
      <TopologyView v-else-if="currentPage === 'topology'" />
      <RoutersView v-else-if="currentPage === 'routers'" />
      <UsersView
        v-else-if="currentPage === 'users'"
        :current-user="currentUser"
        @toast="showToast"
        @profile-updated="checkSession"
      />
    </main>

    <div v-if="toastMsg" class="toast">{{ toastMsg }}</div>
  </div>
</template>
