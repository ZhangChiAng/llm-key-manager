import { computed, nextTick, ref } from 'vue'
import {
  CopyKey,
  DeleteKey,
  ExportVault,
  GetVaultStatus,
  ImportVault,
  ListKeys,
  ListProviderPresets,
  ProbeKey,
  SaveKey,
  SetupVault,
  UnlockVault,
  UpdateKey,
} from '../../wailsjs/go/main/App'
import type { main } from '../../wailsjs/go/models'

import type { ProbeDisplayState, ProbeStatus } from '../probeStatus'

type VaultState = 'loading' | 'uninitialized' | 'locked' | 'unlocked' | 'legacy' | 'invalid'
type VaultAction = '' | 'checking' | 'setup' | 'unlock' | 'import' | 'export'

let shared: ReturnType<typeof createKeyManager> | undefined

/** Returns the single key-manager state shared by this application's window. */
export function useKeyManager() {
  return (shared ??= createKeyManager())
}

/** Owns vault/session metadata, never passwords or plaintext saved key values. */
function createKeyManager() {
  const vaultState = ref<VaultState>('loading')
  const vaultFilePath = ref('')
  const vaultReason = ref('')
  const vaultError = ref('')
  const vaultSuccess = ref('')
  const vaultAction = ref<VaultAction>('')
  const vaultReasonMessage = computed(() =>
    vaultReason.value ? getVaultReasonMessage(vaultReason.value) : '',
  )
  const isVaultBusy = computed(() => vaultAction.value !== '')
  const isExporting = computed(() => vaultAction.value === 'export')

  const providerPresets = ref<string[]>([])
  const presetsLoaded = ref(false)
  const keys = ref<main.KeyRecord[]>([])
  const errorMessage = ref('')
  const successMessage = ref('')
  const isSaving = ref(false)
  const isUpdating = ref(false)
  const isLoading = ref(false)
  const copyingKeyId = ref('')
  const deletingKeyId = ref('')
  const isProbing = ref(false)
  const probeStates = ref(new Map<string, ProbeStatus | 'probing'>())
  const canProbe = computed(() => keys.value.some(isProbeSupported))
  const isBusy = computed(
    () =>
      vaultState.value !== 'unlocked' ||
      isVaultBusy.value ||
      isLoading.value ||
      isSaving.value ||
      isUpdating.value ||
      !!copyingKeyId.value ||
      !!deletingKeyId.value ||
      isProbing.value,
  )

  // Every asynchronous continuation belongs to one generation. A relock invalidates
  // all outstanding reads, writes and probes before any status request is awaited.
  let generation = 0

  function isCurrentSession(epoch: number) {
    return epoch === generation && vaultState.value === 'unlocked'
  }

  function clearMessages() {
    errorMessage.value = ''
    successMessage.value = ''
  }

  function clearVaultMessages() {
    vaultError.value = ''
    vaultSuccess.value = ''
  }

  function resetSession() {
    generation += 1
    vaultState.value = 'loading'
    keys.value = []
    providerPresets.value = []
    presetsLoaded.value = false
    probeStates.value = new Map()
    isProbing.value = false
    isSaving.value = false
    isUpdating.value = false
    isLoading.value = false
    copyingKeyId.value = ''
    deletingKeyId.value = ''
    vaultReason.value = ''
    clearMessages()
    return generation
  }

  /** Only an explicit unlocked status permits reading records or provider presets. */
  async function detectVault(epoch: number) {
    try {
      const status = await GetVaultStatus()
      if (epoch !== generation) return
      vaultFilePath.value = status.filePath
      vaultReason.value = status.reason ?? ''
      switch (status.state) {
        case 'uninitialized':
        case 'locked':
        case 'unlocked':
        case 'legacy':
        case 'invalid':
          vaultState.value = status.state
          break
        default:
          throw new Error('Unknown vault state')
      }
    } catch (error) {
      if (epoch !== generation) return
      // A failed bridge/I/O request must leave a visible Recheck button, not a spinner.
      vaultState.value = 'invalid'
      vaultReason.value = 'unavailable'
      vaultError.value = getErrorMessage(error, '无法检查保管库，请重新检查；若仍失败，请重启应用')
      return
    }

    if (isCurrentSession(epoch)) await loadKeys(epoch)
  }

  /** Hides the main screen and drops drafts before redetecting a lost session. */
  async function recheckVault(message = '') {
    const epoch = resetSession()
    vaultAction.value = 'checking'
    clearVaultMessages()
    vaultError.value = message
    // Ensure conditional components really unmount even if the next status is unlocked.
    await nextTick()
    try {
      await detectVault(epoch)
    } finally {
      if (epoch === generation) vaultAction.value = ''
    }
  }

  async function initVault() {
    if (isVaultBusy.value) return
    await recheckVault()
  }

  /** Keeps passwords only in the pending bridge call, never in shared reactive state. */
  async function openVault(action: 'setup' | 'unlock', password: string) {
    if (isVaultBusy.value || vaultState.value !== (action === 'setup' ? 'uninitialized' : 'locked'))
      return
    const epoch = generation
    vaultAction.value = action
    clearVaultMessages()
    try {
      const request = action === 'setup' ? SetupVault(password) : UnlockVault(password)
      password = ''
      await request
    } catch (error) {
      if (epoch === generation) {
        vaultError.value = getErrorMessage(error, '打开保管库失败，请重试；若仍失败，请重新检查')
      }
    } finally {
      // eslint-disable-next-line no-useless-assignment -- Release this reference before the status await, including synchronous bridge failures.
      password = ''
    }
    if (epoch !== generation) return
    // Recheck even on failure: setup can lose a creation race, or the file can change.
    vaultState.value = 'loading'
    await nextTick()
    try {
      await detectVault(epoch)
    } finally {
      if (epoch === generation) vaultAction.value = ''
    }
  }

  function setupVault(password: string) {
    return openVault('setup', password)
  }

  function unlockVault(password: string) {
    return openVault('unlock', password)
  }

  async function importVault() {
    if (isVaultBusy.value || vaultState.value !== 'uninitialized') return
    const epoch = generation
    vaultAction.value = 'import'
    clearVaultMessages()
    try {
      if (await ImportVault()) {
        if (epoch !== generation) return
        vaultSuccess.value = '加密保管库已导入，请使用原文件的主密码解锁。源文件未修改。'
      }
    } catch (error) {
      if (epoch === generation) {
        vaultError.value = getErrorMessage(error, '导入保管库失败，请重新选择文件后重试')
      }
    }
    if (epoch !== generation) return
    // A cancelled dialog is quiet, but still recheck for external file changes.
    vaultState.value = 'loading'
    await nextTick()
    try {
      await detectVault(epoch)
    } finally {
      if (epoch === generation) vaultAction.value = ''
    }
  }

  async function exportVault() {
    if (isBusy.value) return
    const epoch = generation
    vaultAction.value = 'export'
    clearMessages()
    try {
      const exported = await ExportVault()
      if (exported && isCurrentSession(epoch)) {
        successMessage.value = '加密保管库已导出，导入时仍需原主密码'
      }
    } catch (error) {
      await reportOperationError(error, '导出保管库失败，请重新选择保存位置后重试', epoch)
    } finally {
      if (isCurrentSession(epoch)) vaultAction.value = ''
    }
  }

  /** Handles locked errors from every record operation, including individual probes. */
  async function reportOperationError(
    error: unknown,
    fallback: string,
    epoch: number,
    showOnPage = true,
  ) {
    const message = getErrorMessage(error, fallback)
    if (isCurrentSession(epoch)) {
      if (errorText(error).includes('ERR_VAULT_LOCKED')) {
        await recheckVault(message)
      } else if (showOnPage) {
        errorMessage.value = message
      }
    }
    return message
  }

  function isProbeSupported(record: main.KeyRecord) {
    return providerPresets.value.includes(record.provider.trim())
  }

  /** Keeps transient conclusions in memory; custom providers never send requests. */
  async function probeKeys() {
    if (isBusy.value || !canProbe.value) return
    const epoch = generation
    clearMessages()
    isProbing.value = true
    const records = keys.value.filter(isProbeSupported)
    for (const record of records) probeStates.value.set(record.id, 'probing')
    try {
      await Promise.allSettled(
        records.map(async (record) => {
          if (!isCurrentSession(epoch)) return
          try {
            const result = await ProbeKey(record.id)
            if (!isCurrentSession(epoch)) return
            /** The backend returns only the closed set of internal/probe Status values. */
            probeStates.value.set(record.id, result.status as ProbeStatus)
          } catch (error) {
            await reportOperationError(error, '读取或解密 Key 失败，请重试检测', epoch)
            if (isCurrentSession(epoch)) probeStates.value.set(record.id, 'failed')
          }
        }),
      )
    } finally {
      if (isCurrentSession(epoch)) isProbing.value = false
    }
  }

  function probeState(record: main.KeyRecord): ProbeDisplayState {
    if (presetsLoaded.value && !isProbeSupported(record)) return 'unsupported'
    return probeStates.value.get(record.id) ?? ''
  }

  /** Internal reload, also used while a write or initial unlock is busy. */
  async function loadKeys(epoch: number): Promise<boolean> {
    if (!isCurrentSession(epoch)) return false
    clearMessages()
    isLoading.value = true

    try {
      // Sequential awaits ensure each rejection (especially a lock) is handled,
      // rather than hidden by an earlier rejection of a parallel Promise.all.
      const records = await ListKeys()
      if (!isCurrentSession(epoch)) return false
      const presets = await ListProviderPresets()
      if (!isCurrentSession(epoch)) return false
      /** Keeps a probe result only if its record is identical to the one shown before. */
      const previous = new Map(keys.value.map((record) => [record.id, JSON.stringify(record)]))
      probeStates.value = new Map(
        records.flatMap((record) => {
          const state = probeStates.value.get(record.id)
          return state && previous.get(record.id) === JSON.stringify(record)
            ? [[record.id, state]]
            : []
        }),
      )
      keys.value = records
      providerPresets.value = presets
      presetsLoaded.value = true
      return true
    } catch (error) {
      await reportOperationError(error, '读取 Key 列表失败，请重试刷新', epoch)
      return false
    } finally {
      if (isCurrentSession(epoch)) isLoading.value = false
    }
  }

  async function refreshKeys(): Promise<boolean> {
    if (isBusy.value) return false
    return loadKeys(generation)
  }

  /** Distinguishes a successful write from a failure to reload its result. */
  async function refreshAfterWrite(operation: string, epoch: number) {
    const refreshed = await loadKeys(epoch)
    if (!isCurrentSession(epoch)) return
    if (refreshed) {
      successMessage.value = `Key 已${operation}`
    } else {
      errorMessage.value = `Key 已${operation}，但列表刷新失败。${errorMessage.value}`
    }
  }

  /** Returns write success so the caller can clear a persisted draft. */
  async function saveKey(provider: string, name: string, value: string): Promise<boolean> {
    if (isBusy.value) return false
    const epoch = generation
    clearMessages()
    isSaving.value = true

    try {
      const request = SaveKey(provider, name, value)
      value = ''
      await request
      if (!isCurrentSession(epoch)) return false
      await refreshAfterWrite('保存', epoch)
      return isCurrentSession(epoch)
    } catch (error) {
      await reportOperationError(error, '保存 Key 失败，请重试', epoch)
      return false
    } finally {
      // eslint-disable-next-line no-useless-assignment -- Best-effort release, not guaranteed string erasure.
      value = ''
      if (isCurrentSession(epoch)) isSaving.value = false
    }
  }

  /** Rejects failed/stale writes with a localized error for the edit dialog. */
  async function updateKey(
    id: string,
    provider: string,
    name: string,
    value: string,
  ): Promise<void> {
    if (isBusy.value) throw new Error('当前操作尚未完成，请稍后重试')
    const epoch = generation
    clearMessages()
    isUpdating.value = true

    try {
      const request = UpdateKey(id, provider, name, value)
      value = ''
      await request
      if (!isCurrentSession(epoch)) throw new Error('保管库会话已变更，请重新解锁后重试')
      probeStates.value.delete(id)
      await refreshAfterWrite('更新', epoch)
    } catch (error) {
      const message = await reportOperationError(error, '更新 Key 失败，请刷新后重试', epoch, false)
      throw new Error(message, { cause: error })
    } finally {
      // eslint-disable-next-line no-useless-assignment -- Best-effort release, not guaranteed string erasure.
      value = ''
      if (isCurrentSession(epoch)) isUpdating.value = false
    }
  }

  /** Copies through the backend without returning plaintext key material. */
  async function copyKey(record: main.KeyRecord) {
    // Copy remains available during probes, as before, but duplicate copies are blocked.
    if (vaultState.value !== 'unlocked' || isVaultBusy.value || copyingKeyId.value) return
    const epoch = generation
    clearMessages()
    copyingKeyId.value = record.id

    try {
      await CopyKey(record.id)
      if (isCurrentSession(epoch)) successMessage.value = 'Key 已复制到剪贴板'
    } catch (error) {
      await reportOperationError(error, '复制 Key 失败，请重试', epoch)
    } finally {
      if (isCurrentSession(epoch)) copyingKeyId.value = ''
    }
  }

  /** Deletes the confirmed record and reloads the saved list. */
  async function deleteKey(record: main.KeyRecord) {
    if (isBusy.value) return
    const epoch = generation
    clearMessages()
    deletingKeyId.value = record.id

    try {
      await DeleteKey(record.id)
      if (!isCurrentSession(epoch)) return
      probeStates.value.delete(record.id)
      await refreshAfterWrite('删除', epoch)
    } catch (error) {
      await reportOperationError(error, '删除 Key 失败，请重试', epoch)
    } finally {
      if (isCurrentSession(epoch)) deletingKeyId.value = ''
    }
  }

  return {
    vaultState,
    vaultFilePath,
    vaultReason,
    vaultReasonMessage,
    vaultError,
    vaultSuccess,
    vaultAction,
    isVaultBusy,
    isExporting,
    initVault,
    setupVault,
    unlockVault,
    importVault,
    exportVault,
    clearVaultMessages,
    providerPresets,
    isBusy,
    isProbing,
    canProbe,
    probeKeys,
    probeState,
    keys,
    errorMessage,
    successMessage,
    isSaving,
    isLoading,
    copyingKeyId,
    deletingKeyId,
    clearMessages,
    refreshKeys,
    saveKey,
    updateKey,
    copyKey,
    deleteKey,
  }
}

const vaultReasonMessages: Record<string, string> = {
  malformed: '保管库文件结构不完整或 JSON 格式异常。请保留原文件，检查可信的加密备份后重新检查。',
  unsupported_version: '不支持此保管库版本。请使用与文件兼容的应用版本，不要直接修改文件。',
  unsupported_kdf: '不支持此保管库的密码派生算法。请使用与文件兼容的应用版本。',
  unsupported_cipher: '不支持此保管库的加密算法。请使用与文件兼容的应用版本。',
  invalid_iterations: '密码派生次数超出支持范围。请保留文件，并检查文件来源或兼容的应用版本。',
  invalid_salt: '保管库的密码派生盐值格式异常。请保留原文件并检查可信的加密备份。',
  invalid_nonce: '保管库的加密随机数格式异常。请保留原文件并检查可信的加密备份。',
  invalid_payload: '保管库的加密内容格式异常或超出大小限制。请保留原文件并检查可信的加密备份。',
  too_large:
    '保管库超过大小限制（加密文件 16 MiB、解密内容 8 MiB）。请减少内容或选用符合限制的备份。',
  not_regular_file: '保管库路径不是普通文件（可能是目录或符号链接）。请检查路径，勿覆盖现有数据。',
  legacy_format:
    '这是旧版设备绑定格式，本版本不迁移或覆盖。请用旧版应用在原设备 / 账户取回 Key，再重新录入。',
  unavailable: '暂时无法访问保管库。请检查文件路径、访问权限和磁盘状态后重新检查。',
  file_missing: '本次会话的保管库文件已丢失，现已锁定，不会自动新建。请恢复原文件后重新检查。',
  file_changed:
    '保管库文件已在外部更改，会话已锁定。请确认文件来源后重新解锁，勿编辑正在使用的保管库。',
  invalid_records:
    '记录格式不符合要求（ID 不得重复，字段须非空、合法 UTF-8 且不超过 64 KiB）。请检查输入；若解锁时出现，请保留文件并检查可信备份。',
  too_many_records: '保管库记录超过 10000 条。请减少记录或选用符合限制的备份。',
}

function getVaultReasonMessage(reason: string) {
  return (
    vaultReasonMessages[reason] ??
    '保管库暂时不可用，请保留文件并重新检查；若仍失败，请检查应用版本。'
  )
}

function errorText(error: unknown) {
  return error instanceof Error ? error.message : typeof error === 'string' ? error : ''
}

/** Translates fixed backend codes only; raw errors can contain paths or input data. */
function getErrorMessage(error: unknown, fallback: string) {
  const message = errorText(error)
  const messages: Record<string, string> = {
    ERR_VAULT_LOCKED: '保管库已锁定或文件发生变化，请重新检查并解锁。',
    ERR_VAULT_EXISTS: '本地已有保管库或其他文件，不会覆盖。请重新检查；已有文件时不能创建或导入。',
    ERR_VAULT_EXPORT_SAME_FILE: '导出位置与当前保管库相同，请选择其他位置。',
    ERR_VAULT_UNINITIALIZED: '未找到保管库文件。请重新检查本地路径或重新选择要导入的文件。',
    ERR_VAULT_LEGACY: vaultReasonMessages.legacy_format!,
    ERR_VAULT_PASSWORD_INVALID:
      '主密码须至少 8 个 Unicode 字符、不能全为空白，且不超过 4096 个 UTF-8 字节。首尾空格也属于密码。',
    ERR_VAULT_WRONG_PASSWORD:
      '主密码不正确，或保管库文件已损坏 / 被篡改。请核对密码（包括首尾空格）后重试；若仍失败，请检查可信的加密备份。',
    ERR_VAULT_IO: '无法读写保管库文件。请检查路径、目录权限、磁盘空间及文件系统支持后重试。',
    ERR_VAULT_CRYPTO: '加解密操作未能完成，请重试；若仍失败，请保留原文件并重启应用。',
    ERR_KEY_RECORD_CHANGED: '记录已发生变化，请刷新列表后重试。',
    ERR_KEY_DUPLICATE: '已存在相同提供商、名称和内容的 Key',
  }
  for (const [code, localized] of Object.entries(messages)) {
    if (message.includes(code)) return localized
  }
  if (message.includes('ERR_VAULT_INVALID')) {
    const reason = /ERR_VAULT_INVALID:\s*([a-z_]+)/u.exec(message)?.[1] ?? ''
    return getVaultReasonMessage(reason)
  }
  if (message.includes('key record not found')) {
    return '这条记录已不存在，请刷新列表后重试。'
  }
  return fallback
}
