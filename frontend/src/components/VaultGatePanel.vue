<script lang="ts" setup>
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import { Loading } from 'tdesign-vue-next'
import { useKeyManager } from '../composables/useKeyManager'

const {
  vaultState,
  vaultFilePath,
  vaultReasonMessage,
  vaultError,
  vaultSuccess,
  vaultAction,
  isVaultBusy,
  clearVaultMessages,
  initVault,
  setupVault,
  unlockVault,
  importVault,
} = useKeyManager()

// Passwords belong only to this mounted form, never to the shared manager.
const password = ref('')
const confirmation = ref('')
const validationError = ref('')
const isSetup = computed(() => vaultState.value === 'uninitialized')
const title = computed(() => {
  switch (vaultState.value) {
    case 'uninitialized':
      return '创建加密保管库'
    case 'locked':
      return '解锁保管库'
    case 'legacy':
      return '检测到旧版保管库'
    case 'invalid':
      return '保管库暂时不可用'
    default:
      return '检查保管库'
  }
})

function clearPasswords() {
  password.value = ''
  confirmation.value = ''
}

watch(
  vaultState,
  () => {
    clearPasswords()
    validationError.value = ''
  },
  { flush: 'sync' },
)
onBeforeUnmount(clearPasswords)

/** Validates without trimming/normalizing; clear both fields even after failure. */
function submitPassword() {
  if (isVaultBusy.value) return
  clearVaultMessages()
  validationError.value = ''
  const passwordBytes = new globalThis.TextEncoder().encode(password.value)
  const tooLong = passwordBytes.length > 4096
  passwordBytes.fill(0)
  if (tooLong) {
    validationError.value = '主密码不能超过 4096 个 UTF-8 字节，请缩短后重新输入。'
  } else if (
    isSetup.value &&
    (Array.from(password.value).length < 8 || /^\p{White_Space}*$/u.test(password.value))
  ) {
    validationError.value = '主密码须至少 8 个 Unicode 字符，且不能全为空白。请重新输入两次。'
  } else if (isSetup.value && password.value !== confirmation.value) {
    validationError.value = '两次输入的主密码不一致（包括首尾空格），请重新输入。'
  } else if (password.value === '') {
    validationError.value = '请输入此保管库的主密码。'
  }

  if (!validationError.value) {
    // The manager consumes the exact text synchronously before its first await.
    void (isSetup.value ? setupVault(password.value) : unlockVault(password.value))
  }
  clearPasswords()
}

function importExisting() {
  if (isVaultBusy.value) return
  clearPasswords()
  validationError.value = ''
  void importVault()
}

function recheck() {
  if (isVaultBusy.value) return
  clearPasswords()
  validationError.value = ''
  void initVault()
}
</script>

<template>
  <section class="panel vault-panel" :aria-busy="isVaultBusy">
    <div class="vault-header">
      <h1>LLM Key Manager</h1>
      <p>用主密码加密保存 API Key，携带加密文件即可在另一台电脑导入。</p>
    </div>

    <div class="vault-content">
      <h2>{{ title }}</h2>
      <div v-if="vaultState === 'loading'" class="loading-state" role="status">
        <Loading size="small" />
        <span>正在检查本地保管库…</span>
      </div>
      <template v-else>
        <p v-if="isSetup" class="description">
          本地尚无保管库。设置主密码创建新文件，或导入已有的加密保管库。
        </p>
        <p v-else-if="vaultState === 'locked'" class="description">
          请输入创建此文件时的主密码。导入的文件也需使用原主密码。
        </p>
        <p v-else-if="vaultState === 'legacy'" class="description">
          此文件使用旧版设备绑定加密，本版本不会迁移或覆盖它。请先保留备份，再用旧版应用在原设备 /
          账户取回 Key，之后重新录入。仅备份旧文件不能让本版本解密。
        </p>
        <p v-else class="description">
          目前无法安全访问或识别保管库，不会覆盖已有文件。请先保留原文件，排查原因后重新检查。
        </p>
      </template>

      <p class="vault-path">
        <span>本地文件</span>
        <code v-if="vaultFilePath">{{ vaultFilePath }}</code>
        <span v-else-if="vaultState === 'loading'">正在确定文件路径…</span>
        <span v-else>暂时无法确定路径，请重新检查。</span>
      </p>
      <p v-if="vaultReasonMessage" class="description">{{ vaultReasonMessage }}</p>

      <form
        v-if="isSetup || vaultState === 'locked'"
        class="vault-form"
        @submit.prevent="submitPassword"
      >
        <label class="field">
          <span>主密码</span>
          <t-input
            v-model="password"
            name="vault-password"
            type="password"
            :autocomplete="isSetup ? 'new-password' : 'current-password'"
            :spell-check="false"
            :disabled="isVaultBusy"
            :placeholder="isSetup ? '至少 8 个字符，不能全为空白' : '输入原主密码'"
          />
        </label>
        <label v-if="isSetup" class="field">
          <span>再次输入主密码</span>
          <t-input
            v-model="confirmation"
            name="vault-password-confirmation"
            type="password"
            autocomplete="new-password"
            :spell-check="false"
            :disabled="isVaultBusy"
            placeholder="再次输入相同的主密码"
          />
        </label>
        <p class="password-warning">
          忘记主密码将无法恢复数据，没有找回或重置功能。请使用足够长、难以猜测的密码并妥善保管；首尾空格也属于密码。
        </p>
        <div class="vault-actions">
          <t-button
            theme="primary"
            type="submit"
            :disabled="isVaultBusy"
            :loading="vaultAction === 'setup' || vaultAction === 'unlock'"
          >
            {{ isSetup ? '创建保管库' : '解锁' }}
          </t-button>
          <t-button
            v-if="isSetup"
            theme="default"
            variant="outline"
            type="button"
            :disabled="isVaultBusy"
            :loading="vaultAction === 'import'"
            @click="importExisting"
          >
            导入已有保管库
          </t-button>
        </div>
      </form>

      <p v-if="validationError || vaultError" class="error-message" role="alert">
        {{ validationError || vaultError }}
      </p>
      <p v-else-if="vaultSuccess" class="success-message" role="status">{{ vaultSuccess }}</p>

      <t-button
        v-if="vaultState !== 'loading'"
        class="recheck-button"
        theme="default"
        variant="outline"
        type="button"
        :disabled="isVaultBusy"
        @click="recheck"
      >
        重新检查
      </t-button>
    </div>
  </section>
</template>

<style scoped>
.vault-panel {
  max-width: 720px;
  margin: 0 auto 20px;
}

.vault-header {
  padding: 24px;
  border-bottom: 1px solid #e8edf3;
}

h1 {
  font-size: 28px;
  line-height: 1.2;
  color: #111827;
}

.vault-header p {
  margin-top: 8px;
  color: #667085;
}

.vault-content,
.vault-form,
.field {
  display: flex;
  flex-direction: column;
}

.vault-content {
  padding: 24px;
  gap: 18px;
  line-height: 1.6;
}

h2 {
  font-size: 20px;
  color: #111827;
}

.description,
.vault-path {
  color: #667085;
  overflow-wrap: anywhere;
}

.vault-path {
  display: flex;
  flex-direction: column;
  gap: 4px;
  padding: 12px;
  border: 1px solid #e8edf3;
  border-radius: 6px;
  background: #f8fafc;
  font-size: 13px;
}

.vault-path code {
  color: #344054;
  white-space: pre-wrap;
}

.vault-form {
  gap: 18px;
}

.field {
  gap: 8px;
  min-width: 0;
}

.field > span {
  font-size: 14px;
  font-weight: 600;
  color: #344054;
}

.password-warning {
  padding: 12px;
  border: 1px solid #fedf89;
  border-radius: 6px;
  background: #fffaeb;
  color: #93370d;
  font-size: 14px;
}

.vault-actions,
.loading-state {
  display: flex;
  align-items: center;
  gap: 12px;
}

.recheck-button {
  align-self: flex-start;
}

@media (max-width: 760px) {
  .vault-header,
  .vault-content {
    padding: 18px;
  }

  .vault-actions {
    flex-direction: column;
    align-items: stretch;
  }

  .recheck-button {
    align-self: stretch;
  }
}
</style>
