<script lang="ts" setup>
import { onMounted } from 'vue'
import AddKeyPanel from './components/AddKeyPanel.vue'
import KeyListPanel from './components/KeyListPanel.vue'
import VaultGatePanel from './components/VaultGatePanel.vue'
import { useKeyManager } from './composables/useKeyManager'

const { vaultState, initVault } = useKeyManager()

onMounted(initVault)
</script>

<template>
  <main class="app-shell">
    <VaultGatePanel v-if="vaultState !== 'unlocked'" />
    <template v-else>
      <AddKeyPanel />
      <KeyListPanel />
    </template>
  </main>
</template>
