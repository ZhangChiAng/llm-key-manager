# 代码地图

本文说明每个文件做什么，以及想改某个功能时该打开哪个文件。行为细节以代码和其中的注释为准。增删、移动文件，或重命名这里提到的符号时，请在同一次改动里更新本文。

环境和命令见 [README 的开发指南](../README.md#开发指南)。

## 一次操作怎么走

```text
frontend/src/App.vue             启动检查，按保管库状态挂载入口或主界面
  → components/*.vue            界面、本地表单草稿（密码不进入共享状态）
  → composables/useKeyManager.ts 前端唯一调用后端的地方，共享非秘密状态与错误翻译
  → frontend/wailsjs/            Wails 生成的绑定
  → app.go                       App 导出方法、原生文件对话框、剪贴板
  → internal/keystore/           保管库会话、keys.json 读写、密码派生与加解密
    internal/probe/              向服务商发检测请求
```

`keystore` 和 `probe` 互不依赖，由 `app.go` 串起来。检测时先取得元数据快照、匹配提供商，再在后端按当前文件修订解密 Key 并交给 probe。后端不会通过绑定返回已保存 Key 的明文；新增 / 修改输入仍需由前端传给后端。

## 文件

### 后端

| 文件                          | 作用                                                                                                                                                                                                                                                   |
| ----------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| `main.go`                     | 窗口和资源配置，绑定 `App`，注册 `startup` / `shutdown`                                                                                                                                                                                                |
| `app.go`                      | `GetVaultStatus`、`SetupVault`、`UnlockVault`、`ImportVault`、`ExportVault`；原有 `SaveKey`、`ListKeys`、`UpdateKey`、`CopyKey`、`DeleteKey`、`ListProviderPresets`、`ProbeKey`；返回 `VaultStatus`、`KeyRecord`、`KeyProbeResult`；原生对话框与剪贴板 |
| `internal/keystore/store.go`  | `Store` 状态、解锁 / 关闭、失败等待、文件修订校验、增删改查、重复判定、脱敏、导入导出；`Record` 的元数据快照与修订绑定的 `Reveal`                                                                                                                      |
| `internal/keystore/file.go`   | 路径、`storedKeyRecord`、有界文件读取、旧格式识别、目录权限、密文临时文件与原子发布                                                                                                                                                                    |
| `internal/keystore/crypto.go` | v3 envelope、PBKDF2、AES-GCM、规范 AAD、密码 / 参数 / 记录校验和大小上限                                                                                                                                                                               |
| `internal/probe/probe.go`     | 预设提供商表、检测请求、把响应归类为状态                                                                                                                                                                                                               |

旧的 `protect_windows.go` / `protect_darwin.go` 已移除，新存储不调用 DPAPI 或 macOS 钥匙串。

### 前端

以下路径都在 `frontend/` 下。

| 文件                                | 作用                                                                                                             |
| ----------------------------------- | ---------------------------------------------------------------------------------------------------------------- |
| `src/main.ts`                       | 创建 Vue 应用，注册全局使用的 TDesign 组件                                                                       |
| `src/App.vue`                       | 启动 `initVault`；未解锁时挂载入口，解锁后挂载新增和列表面板；失锁时卸载它们                                     |
| `src/components/VaultGatePanel.vue` | 初始检查、双密码创建、解锁、首次导入、旧版 / 无效文件解释与重新检查；本地密码引用及其清理                        |
| `src/components/AddKeyPanel.vue`    | 标题、刷新、导出加密保管库、新增表单、主界面成功 / 错误提示；卸载时清空草稿                                      |
| `src/components/KeyListPanel.vue`   | 过期检测、按提供商分组 / 折叠 / 排序、表格、编辑 / 复制 / 删除和检测结果；卸载时清空编辑选择                     |
| `src/components/KeyEditDialog.vue`  | 编辑草稿、弹窗错误提示；防重复提交、关闭 / 卸载清理和忽略卸载后的异步结果                                        |
| `src/components/KeyForm.vue`        | 新增和编辑共用输入框、必填校验、禁用时阻止提交                                                                   |
| `src/components/ProviderInput.vue`  | 提供商预设下拉加自由输入                                                                                         |
| `src/composables/useKeyManager.ts`  | 唯一共享状态：保管库状态、列表、预设、提示、忙碌状态、检测结果；全部后端调用、会话代次与中文错误映射，不保存密码 |
| `src/probeStatus.ts`                | 检测状态的类型与中文标签                                                                                         |
| `src/style.css`                     | 字体、底色、面板、提示颜色；组件样式在各自的 `<style scoped>` 里                                                 |
| `wailsjs/`                          | 生成的绑定，不手改，更新方式见 README 的“更新绑定”                                                               |

### 工具与配置

| 文件                                                                                          | 作用                                                                                                                        |
| --------------------------------------------------------------------------------------------- | --------------------------------------------------------------------------------------------------------------------------- |
| `scripts/check.sh`                                                                            | 唯一自动检查入口：格式化、lint、前端打包；可选 macOS universal / Windows amd64 打包及绑定一致性检查，不启动应用、不运行测试 |
| `frontend/package.json`                                                                       | 前端依赖，以及脚本调用的 `fix`、`check` 命令                                                                                |
| `wails.json`                                                                                  | 应用名、输出文件名、前端构建命令                                                                                            |
| `.golangci.yml`                                                                               | Go lint 规则                                                                                                                |
| `frontend/eslint.config.js`、`frontend/.prettierrc.json`、`frontend/.markdownlint-cli2.jsonc` | 前端代码与文档的 lint 和格式规则                                                                                            |
| `frontend/vite.config.ts`、`frontend/tsconfig.json`                                           | 前端构建与类型检查配置                                                                                                      |

## 按需求找代码

### 保管库入口与会话

| 想改的东西                                         | 位置                                                                                                                             |
| -------------------------------------------------- | -------------------------------------------------------------------------------------------------------------------------------- |
| 初次创建、解锁、密码确认、Enter 提交、密码引用清理 | `VaultGatePanel.vue` 的 `submitPassword`、`clearPasswords`；后端 `crypto.go` 的 `validateNewPassword`                            |
| 初始状态、读取列表的时机                           | `useKeyManager.ts` 的 `initVault`、`detectVault`、`loadKeys`；`App.vue`                                                          |
| 失锁后丢弃旧列表 / 检测结果 / 在途响应             | `useKeyManager.ts` 的 `generation`、`isCurrentSession`、`resetSession`、`reportOperationError`、`recheckVault`；各表单的卸载清理 |
| 导入 / 导出和取消对话框                            | `app.go` 的 `ImportVault` / `ExportVault`；`Store.ImportFrom` / `ExportTo`；前端 `importVault` / `exportVault`                   |
| 错误码、原因、认证失败文案                         | `store.go` / `crypto.go` 的错误；`file.go` 的 `vaultIOError`；`useKeyManager.ts` 的 `getErrorMessage`、`vaultReasonMessages`     |
| 入口错误与可重试路径                               | `VaultGatePanel.vue`；`useKeyManager.ts` 的 `vaultError`、`vaultReasonMessage` 和 `detectVault`                                  |
| 进程内同步、失败等待、派生密钥释放                 | `Store.mu`、`Unlock`、`failedUnlockLocked`、`clearSessionLocked`、`Close`；`App.shutdown`                                        |

后端状态为 `uninitialized` / `locked` / `unlocked` / `legacy` / `invalid`，前端另有 `loading`。状态检查不创建文件、不派生密钥。只有明确 `unlocked` 后才请求 `ListKeys` / `ListProviderPresets`。任一记录操作（包括每个并发检测）返回 `ERR_VAULT_LOCKED` 时，前端立即使旧代次失效、清空共享状态并卸载主界面，再查询状态；旧请求不能把列表、提示或检测结果写回新会话。未知错误和 I/O 错误会提供重试入口，不停留在加载状态。

### 过期检测

| 想改的东西                           | 位置                                                                                        |
| ------------------------------------ | ------------------------------------------------------------------------------------------- |
| 增减预设提供商、检测模型或接口地址   | `probe.go` 的 `providerPresets`；README 的预设表                                            |
| 请求内容、超时、响应大小上限         | `probe.go` 的 `probeCompletion` 前半部分                                                    |
| 响应状态判定                         | `probeCompletion` 后半部分；MiniMax 的 `businessCodes`                                      |
| 增减 / 重命名检测状态及中文文案      | `probe.go` 的 `Status` 常量；`probeStatus.ts` 的 `ProbeStatus`、`probeStatusLabels`         |
| 哪些记录会检测、自定义提供商如何处理 | `App.ProbeKey`；`useKeyManager.ts` 的 `isProbeSupported`、`probeState`                      |
| 并行与操作禁用                       | `useKeyManager.ts` 的 `probeKeys`、`isBusy`；各组件的按钮禁用条件（复制仍可在检测期间使用） |
| 结果保留 / 清除                      | `loadKeys`、`updateKey`、`deleteKey`、`resetSession`                                        |
| 表格内结果显示                       | `KeyListPanel.vue` 的 `.probe-result`                                                       |

### 保存、编辑、删除、复制

| 想改的东西                   | 位置                                                         |
| ---------------------------- | ------------------------------------------------------------ |
| 必填校验                     | `KeyForm.vue` 的 `submit`                                    |
| 去首尾空白、生成 ID 和时间   | `Store.Add`（仅 Key 表单字段，主密码不做此处理）             |
| 留空沿用原 Key、无变化不写入 | `Store.Update`；`KeyEditDialog.vue` 的 `isUnchanged`         |
| 重复判定与脱敏规则           | `store.go` 的 `ensureUniqueKeyRecord`、`maskKeyValue`        |
| 删除和确认                   | `Store.Delete`；`KeyListPanel.vue` 的确认气泡                |
| 复制到剪贴板                 | `App.CopyKey`，不返回明文、不自动清理剪贴板                  |
| 写入后刷新失败与中文提示     | `useKeyManager.ts` 的 `refreshAfterWrite`、`getErrorMessage` |
| 修改后端接口                 | `app.go`；重新生成绑定（见 README）；`useKeyManager.ts`      |

### 存储与加密

| 想改的东西                         | 位置                                                                                                                  |
| ---------------------------------- | --------------------------------------------------------------------------------------------------------------------- |
| 数据路径                           | `file.go` 的 `filePath`、`keyStoreBaseDir` 和常量                                                                     |
| 文件与记录结构                     | `crypto.go` 的 `vaultEnvelope`、`kdfParams`、`cipherParams`；`file.go` 的 `storedKeyRecord`                           |
| 参数、Base64、密码、记录和大小校验 | `crypto.go` 的 `decodeEnvelope`、`decodeBase64`、`validateNewPassword`、`decodeRecords`、`validateRecords` 和限制常量 |
| 密码派生、整组加解密、认证元数据   | `deriveKey`、`encryptRecords`、`decryptRecords`、`authenticatedData`                                                  |
| 读取 / 旧版识别 / 原子写入         | `file.go` 的 `inspectLocalVault`、`inspectVault`、`readBoundedFile`、`writeFileAtomically`                            |
| 文件变化导致锁定、写前重检         | `Store.Status`、`requireSessionFileLocked`、`matchesLocked`、`saveLocked`；文件修订和文件身份                         |
| 导入不覆盖、导出加密快照           | `Store.ImportFrom`、`createVaultLocked`、`ExportTo`、`sameExportDestination`                                          |

### 界面

| 想改的东西                         | 位置                                                                                    |
| ---------------------------------- | --------------------------------------------------------------------------------------- |
| 保管库入口布局、状态解释、完整路径 | `VaultGatePanel.vue`                                                                    |
| 分组、排序、折叠、时间格式         | `KeyListPanel.vue` 的 `groupedKeys`、`toggleProvider`、`formatDate`                     |
| 表格列、列宽、行内按钮             | `KeyListPanel.vue` 模板                                                                 |
| 输入框、占位文字、表单布局         | `KeyForm.vue`、`ProviderInput.vue`；主密码独立在 `VaultGatePanel.vue`                   |
| 编辑弹窗                           | `KeyEditDialog.vue`                                                                     |
| 提示位置                           | 入口在 `VaultGatePanel.vue`，主界面在 `AddKeyPanel.vue`，编辑错误在 `KeyEditDialog.vue` |
| 窄窗口布局                         | `style.css` 和组件的 `@media (max-width: 760px)`                                        |
| 原生窗口标题、大小、底色           | `main.go`                                                                               |

## v3 文件约定与生命周期

### 路径与文件格式

平台配置目录下的 `LLM Key Manager/keys.json`：Windows 使用 `%LOCALAPPDATA%`；其他系统调用 `os.UserConfigDir()`，macOS 通常是 `~/Library/Application Support`，Linux 遵循 `XDG_CONFIG_HOME`，未设置时使用 `~/.config`。存储包的 Linux 路径兼容不等于完整 Linux GUI 已获支持；当前检查脚本只覆盖 macOS / Windows 目标。

外层是 JSON 对象，结构如下（Base64 文本为占位示意）：

```json
{
  "version": 3,
  "kdf": {
    "algo": "pbkdf2-sha256",
    "iterations": 600000,
    "salt": "<standard Base64>"
  },
  "cipher": {
    "algo": "aes-256-gcm",
    "nonce": "<standard Base64>"
  },
  "payload": "<standard Base64 ciphertext + tag>"
}
```

- PBKDF2-HMAC-SHA256 输出 32 字节派生密钥。新文件使用 600000 次迭代、32 字节随机盐；读取接受 100000–10000000 次迭代和 16–64 字节盐。
- AES-256-GCM 每次写入生成 12 字节随机 nonce，认证标签 16 字节；`payload` 是密文后接标签的标准 Base64 编码。盐和 nonce 也是规范的标准 Base64。
- 主密码按输入的 UTF-8 字节使用，不裁剪、不做 Unicode 归一化。新密码至少 8 个 Unicode 码点、不能全为空白；最大 4096 字节。
- 解密后的内容是 JSON 数组，每条记录为 `id`、`provider`、`name`、`value`、`createdAt`、`updatedAt`，包括元数据在内全部加密。记录字段需非空、合法 UTF-8，单字段不超过 64 KiB；所有记录的 `id` 必须唯一，重复时返回 `invalid_records`；最多 10000 条。加密文件上限 16 MiB，明文上限 8 MiB。
- GCM 认证失败统一返回 `ERR_VAULT_WRONG_PASSWORD`，无法区分密码错误和损坏 / 篡改。认证成功但记录校验失败返回 `ERR_VAULT_INVALID: invalid_records` 或 `too_many_records` 等固定原因，不暴露明文或解析器内容。

### 规范 AAD

`authenticatedData` 通过 Go 结构体序列化生成紧凑 JSON，固定字段顺序，无空格或换行：

```text
{"version":3,"kdf":{"algo":"pbkdf2-sha256","iterations":600000,"salt":"<stored salt>"},"cipher":{"algo":"aes-256-gcm"}}
```

其中迭代次数和盐取自该文件；版本、全部 KDF 参数和 cipher 算法都参与认证。nonce 不放入 AAD，GCM 本身认证 nonce。外层文件的缩进和字段排列不直接作为 AAD；不要把原始外层 JSON 字节当作 AAD，也不要加入 `payload`。

### 会话、文件发布与可移植性

`Store` 用互斥锁串行化进程内操作。`Setup` 原子创建空保管库并解锁；从锁定状态解锁时，`Unlock` 验证密码及全部记录，已解锁且会话文件未变时则幂等成功，不重新认证传入密码。会话仅缓存派生密钥、公开参数、路径、修订哈希与文件身份等状态，不缓存密码或明文记录池。每次记录操作重新读取 / 解密，并检查文件字节、参数和身份是否仍匹配会话；外部删除、替换或修改使会话失效。`Record.Reveal` 也校验快照修订，避免用旧提供商元数据取出新 Key。没有文件监视器或多进程同步保证，不能并行运行多个实例或编辑活动文件。

仅本地目录项确实缺失才是可创建的 `uninitialized`。现有旧版、无效、不可读、非普通文件（包括符号链接）均不允许创建 / 导入覆盖。已解锁会话中的文件丢失保持锁定状态，不当作全新安装。

`writeFileAtomically` 在目标目录请求以 `0600` 模式创建密文临时文件，Sync / Close 后重检条件。创建 / 导入用 `os.Link` 原子拒绝覆盖，故本地目标文件系统必须支持硬链接；更新 / 导出用 Rename。发布成功后尽力 Sync 父目录，忽略打开 / 同步 / 关闭失败，不把已提交的写入报告为失败；不保证断电持久性。本地保管库目录请求 `0700` 权限，创建或权限调整（`Chmod`）失败返回 `ERR_VAULT_IO`；Windows 对这些模式位的支持有限，不保证与 Unix 等同的访问控制。没有跨进程锁，写前重检不等于完整多写入者协调。

导入只复制通过 envelope 检查的字节，不修改源文件，保持锁定，须再以源密码认证。导出须已解锁，通过文件对话框保存当前加密文件快照，不生成明文或重新设置密码；选择活动文件及其硬链接 / 符号链接别名会明确拒绝，返回 `ERR_VAULT_EXPORT_SAME_FILE`，不覆盖文件，也不报告导出成功。对话框取消返回 `false, nil`，前端不显示成功或失败消息。

`App.shutdown` 取消检测 / 解锁等待并 `Store.Close`，尽力清理持有的派生密钥；失败解锁等待从 500 毫秒递增至 2 秒，不防离线猜测。前端在密码提交、状态变化和卸载时清空密码引用，失锁时清空列表、检测状态与草稿。Go / JS 字符串、运行时 / 加密库的副本不保证擦除，没有 `mlock` / 防 swap 保证。剪贴板照旧，不自动清除。完整的用户安全边界见 [README](../README.md#数据存在哪里有多安全)。

### 旧格式与其他兼容约定

旧文件是 JSON 数组，条目字段为 `id`、`provider`、`name`、`encryptedValue`、`createdAt`、`updatedAt`；Windows 的 Key 密文是 DPAPI 输出，macOS 是 AES-GCM 的 `nonce || ciphertext+tag`，以标准 Base64 保存。旧 macOS 主密钥曾存于登录钥匙串的通用密码项（服务 `llm-key-manager`、账户 `master-key`）。这些信息仅用于解释旧数据依赖，新代码不读取钥匙串、不迁移或解密旧格式。

检测到旧数组就显示 `legacy` 并阻止覆盖。仅备份旧 `keys.json` 不能让新版本解密；需要旧版应用和原设备 / 账户及其解密条件取回 Key，再重新录入到新保管库。不要为升级而删除原文件或钥匙串主密钥。

预设提供商名称仍按保存的名称精确匹配；改名会让已有记录变成“不支持检测”。
