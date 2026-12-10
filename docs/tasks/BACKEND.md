# Go 后端剩余任务

## 2026-12-10 后端续接

- 恢复基线 `resume/backend-20261026@acd18687ec7c760da5e155d69ff2fe79d4e75a74`。四组归档成果的九个提交已正常快进至 `origin/resume/backend-20261026`，并以 `git ls-remote` 核实远端完整 SHA 与恢复基线相同。恢复时根及 11 个已登记的历史 worktree 均干净。本地远端跟踪引用仍为 `0512e34`，因为推送进程无 `.git` 写权。
- 共享 Go 窗口采用本轮证据目录 `backend-evidence/go.advisory-lock`；根 index 和迁移编号按任务独占。历史全量结果仅按适用输入复用。

## 当前权威恢复入口：Debian → Arch Linux（2026-11-18）

Arch 工作区已恢复并通过下述环境检查。任务状态仍由本文件条目与 [COMPLETED](COMPLETED.md) 唯一维护。2026-10-26／27 环境记录及其中恢复命令保留为历史。

### 集成检查点与成果筛选

- 唯一 Backend 集成分支为 `resume/backend-20261026`，仓库为 `https://github.com/ZephyrLeeX/RelayNest`。Arch 根工作区 `/home/lijx/Projects/RelayNest` 恢复时 clean，分支及本地远端跟踪 ref 均为 `32e8e1d3a28488c656778d2952a1ecf195e0baae`。该基线的 server tree 为 `3fb1591541b191210e459f5d70f9883988b7e533`，web tree 为 `a93c7865a737912c8833d05df5ebf407b296c378`。本文档提交先在该基线的独立 worktree 留档，具体集成结果以随后独立验收为准。
- Debian 迁移前远端集成 HEAD 为 `2bb6bc3a37af2159932a98046f21410114a365ea`，当时本地／远端 `main` 均为 `01c74a776b0b76fcc6616f60ae637a5a53f18384`。迁移前本地集成 HEAD 为 `27e11901aba321dd78945d452625fcc7b8732432`。当时获准非强制推送集成分支及必要恢复分支的明确 refspec。其余 Debian 原树、分支和工作区盘点如下，保留作历史。
- 根仓库实际 211 个 worktree、184 个本地分支已只读盘点；121 个分支 HEAD 已为集成祖先，63 个其余分支的 `git cherry` 全为负。无尚需迁移的独有业务提交，**本轮必要恢复分支为 0**，不重复上传已集成／等价／过时实现。历史独立克隆 `.worktrees/backend-local` 的 3 个 worktree 均 clean，仅作历史载体；不在该克隆推进第二个目标。
- 根 tracked／index 原为 clean，仅未跟踪 `.worktrees/`；全部活跃／未闭环任务未发现待保存的未提交业务实现。临时历史 worktree 的受控文件删除原样保留；四份未跟踪文件分别为 `/tmp/relaynest-be10-alert-policy-audit-a01/server/internal/push/alert_policy_a01_test.go`、`/tmp/relaynest-be10-alert-policy-reason-audit-a01/server/internal/push/alert_policy_reason_a01_test.go`、`/tmp/relaynest-be10-sync-scoped-reserve-a01/server/internal/push/a01_independent_test.go`、`/tmp/relaynest-be10-sync-worker-a01/server/internal/push/sync_worker_a01_test.go`，均属已闭环历史独立审计，不是待恢复业务 WIP，本轮不上传、不覆盖。
- `/tmp/relaynest-archive-review/report.md` 仍可读取；其旧 Origin Enqueue／OPUSH 待完成结论已被后续独审与准确集成取代，不得据此重复实施或再建恢复分支。

- Debian 迁移时 tmux `codex-test` 为只读空闲、`relaynest-backend-v2` 为 shell、`relaynest-backend` 承载迁移。迁移期间停止态 Codex、空闲 helper 和 systemd 自动续作保持原样。

### 当前任务、授权与验证边界

- A2 的准确产品集成检查点为 `resume/backend-20261026@ee62b405e567b5f86c1e9989641a8837cec1ac44`，server tree `c573d6d822b65991c70edb96e1dec777dfd5aa43`。[A2 完整归档](COMPLETED.md#g5-be10-a2-source-read-termination) 记录三向验证、A01 独审及 I01 集成。[A1](COMPLETED.md#g5-be10-a1-source-read-termination) 及此前有限叶的完整证据见各自归档。
- 当前产品集成检查点为 `resume/backend-20261026@595fa7fc5b369e73a6445e135e233a4d998560fe`，完整 tree `d1b8c9723307a1dfcef72adc6bca21b093772303`，server tree `2d7388c06c0ae8fdd19e116d3e221dbda59c2891`，web tree `a93c7865a737912c8833d05df5ebf407b296c378`。全服普通及 Race 各 536 顶层／2949 身份 PASS。注册轮换修复及新验收见 [BE-10-02-OPUSH-ROTATED-CLAIM](COMPLETED.md#g5-be10-opush-rotated-claim)。此前真实 Bot HTTPS 至双 Worker 组合和首次创建验收见 [PUSH-COMPOSE](COMPLETED.md#g5-be10-push-compose) 与 [BOT-API-ALERT-CREATE](COMPLETED.md#g5-be10-bot-api-alert-create)。父 BE-10-02 仍 `running`。
- 后续 `2099129db12d4d2cdbce3b3a32843bdfa4d74b89`、`c91adfb1a95c3406740eb9e6b1905fa615cdcc78` 与 `b02ffd6e3686f755985b8a36451bdc4d3c049dc2` 分别新增 [Bot 基础权限](COMPLETED.md#g5-be03-rotation-matrix)、[推送模式 CAS](COMPLETED.md#g5-be10-push-mode-cas) 与[耗尽／期限](COMPLETED.md#g5-be10-push-exhaustion-expiry) 的组合回归。生产源码及 Web 同值。Bot 包普通与 Race 各 27 顶层／225 身份，最终 cmd 包各 97／508 PASS。
- queued／未领取窗口、全生命周期 source/read／DND、TOCTOU、父组合及 Android global 尚未收口。Webhook 首次接线、Provider 凭据／真实发送、生产生命周期、CAS reply_to／original_reply 决策及发布仍沿各自条目的冻结或待决定状态。0015 已永久占用，仓库当前 SQL 为 0001～0015，0016 未分配。
- 固定 `7ee3d7d26ab69f3ef50f8da2a3be17b14ff6a493` 的全 server 普通及 race 各 518 顶层／2875 身份 PASS，限原受测产品。A1 与 A2 的全 server 普通及 race 均 NOT_RUN；部分矩阵、真实 embed 和证据复用的范围见各自归档。下述 Arch 冒烟检查的范围为恢复环境。

### Arch Linux 恢复顺序与本地材料

1. 在既有 Arch 根工作区核对 `git rev-parse HEAD`、工作区状态和 `resume/backend-20261026`，对照已核实基线与后续独立集成结果。
2. 先读 `AGENTS.md`、`docs/tasks/WORKFLOW.md`、[当前授权与后续门槛](#be10-decisions-20261118)、[A2 归档](COMPLETED.md#g5-be10-a2-source-read-termination)、[BE-10-02-BOT-API-ALERT-CREATE](COMPLETED.md#g5-be10-bot-api-alert-create)及 [BE-10-02-PUSH-COMPOSE](COMPLETED.md#g5-be10-push-compose)，核对实际归档集成和独立复核，再以准确产品基线开展 BE-10-02 剩余范围的只读复评。
3. 准备仓库锁版工具：Go `1.27.3`（`server/go.mod`）、Node `22.23.2`／npm `10.9.8`（`web/mise.toml`／`web/package.json`）；race 需 x86_64 本机 C 工具链及 `CGO_ENABLED=1`。先 `npm --prefix web ci --no-audit --no-fund`、`npm --prefix web run build` 生成真实 embed，再在 `server/` 获取并校验依赖；不得拿占位资源或旧 dist 代替。新环境网络／代理及依赖下载可用性须真实核验。
4. 由当前总调度按权威任务文档和已集成代码接续。旧子 Agent 会话、本地缓存及运行进程无法从 GitHub 恢复。

#### Arch 环境实证（2026-11-18）

- 环境角色 `/root/environment` 在 `32e8e1d3a28488c656778d2952a1ecf195e0baae` 验证通过。沙箱中 `.git` 独立只读挂载，宿主 btrfs 可写。用 Codex app 创建隔离 worktree，再用一次按命令批准的 `require_escalated` 写入 detached 空提交 `3d2a95adfefd75c6a19fac6c453fcd76c2655c88`，父为该基线，提交前后整棵 tree 同值。探针工作树已归档，根仍 clean，写权限仍按命令授权。
- Go 1.27.3 发布包已按官方 SHA256 校验，二进制位于 `/home/lijx/.cache/relaynest-arch-env-20261118/go/bin/go`。Node v22.23.2／npm 10.9.8 的锁文件 `npm ci` 与 Web 构建成功，实际生成 embed 资源。Go `mod download`／`mod verify`、embed 冒烟、SQLite CGO race `TestAlertSourceReadDropUsesPositiveEvidence`、真实 TLS／SQLite `TestAssembledSyncCreateSnapshotsAndReplay` 均 PASS。
- 首轮 `/tmp` 配额导致链接失败，专用 btrfs 缓存复验通过，首轮失败日志已保留。证据清单为 `/tmp/relaynest-arch-env-20261118/SHA256SUMS`，SHA256 为 `65a5c16c34e495343eec329270b2f56a781d6f44dca2ff27ee653c95a63877af`。检查范围限环境恢复与基线冒烟。

不能从 GitHub 直接恢复的本地材料包括：Debian tmux／Agent 运行现场、认证与秘密、代理配置、Go／npm 缓存、构建产物、原始 `/tmp` 审计 overlay／夹具／测试日志及上述四份历史审计测试。必要开发状态、准确源码 SHA、测试／审计结论和限制已由本文与 COMPLETED 版本化；原始证据未上传，不宣称可在新机原字节复核，需原始材料时保留 Debian 或在新机重现。保留所有 Debian 原始树与历史 refs，本次不删除源项目、不创建第二套任务注册系统。

## 历史恢复入口（2026-10-27）

- 当前唯一推进目标为项目根 `/home/codex/projects/RelayNest` / `resume/backend-20261026`。Integrator `/root/push_i01_retry` 核实原根只有未跟踪 `.worktrees/`、无受控用户修改／路径冲突后，从既有本地克隆执行无 force 的本地 fetch，准确导入 `8a1e875730410be49ae810e9ce5a5b84932085f9`，并已安全 switch 到该 resume 分支；导入时 commit／tree 与克隆完全一致，后续本节元数据提交以实际 HEAD 为准。未从 main 重做、未重复 cherry-pick，`main` ref 仍为 `01c74a776b0b76fcc6616f60ae637a5a53f18384`。
- ADMIN 完整 WIP／修复链现已在准确 `665edd785d8784ae0e3304d3d3bdfed2d474f872` 组合取得 A04 PASS、全部必检与 I01 安全 ff，由总调度批准[有限叶完成](COMPLETED.md#g5-be02-admin)；原 `work/backend-admin-resume@92404a1…` 仅保留 source 可达性。`ADMIN-A03-B01` 已因准确组合全服 race PASS 关闭；独立 [STORAGE-BUSY-01 修复](COMPLETED.md#g5-storage-busy-01) 与推送 STORAGE 已 done 的结论不变，父 BE-02 限定范围已另经[独立 R01／A01／I01](COMPLETED.md#g5-be02-compose)完成，其他 HTTP／跨端门槛不自动通过。
- `.worktrees/backend-local@8a1e875…` 现在仅为历史恢复载体，不再并行推进第二个目标；其 Git/index 未被改写。ADMIN 与 baseline 等现有独立 worktree 路径／归属保持不动，仍按原登记的仓库和固定 SHA 检查。原根未跟踪 `.worktrees/` 不得整体 stage，也不删除或覆盖其中现场。
- 下次先在项目根核真实分支／HEAD、dirty、refs 与文档中的未闭环证据；不要再次切回默认 main、克隆新目标或重复应用已有代码。需要的源码实现／审计／修复／精确集成仍使用独立 Agent 和排他工作树；用户本轮已明确“同意”同库共享、可取消的写准入修复，有限子叶 `STORAGE-BUSY-01` 已完成两编号修复、A02 PASS 与 I01 精确合入；ADMIN 已完成准确组合检查、A04 续独审及 I01，父 BE-02 原四项已另经 R01／A01／I01 限定收口；未来能力仍按各自任务执行。未 push、部署或创建 `.codex-task-done`；下方旧环境记录保留作历史证据。

## 历史环境迁移交接（2026-10-26）

用户已明确授权将代码和状态文档备份到 GitHub，随后更换执行环境。本节记录恢复入口与断点；任务状态仍以下方条目及 COMPLETED 为准，不以备份提交代替实施、审计或集成验收。

### 恢复入口

仓库：`https://github.com/ZephyrLeeX/RelayNest`。只推送下列恢复命名空间，不覆盖远端 main/work、不 force、不部署或 Release。实际上传成功以会话最终逐 ref 远端 SHA 核验为准。

| GitHub 恢复分支 | 保存内容／固定代码 |
| --- | --- |
| `recovery/backend-20261026-state` | 从原目标 `a97cfcee014298c64e8468a7b9eb1d007b635e37` 保存的本次交接快照；本提交含 BACKEND／PROGRESS 更新，分支远端 HEAD 即恢复入口 |
| `recovery/backend-20261026-admin-wip` | `8ab66c847bf1a6e0c86592f90994679b6685c7e5`；管理员消息创建的五文件 WIP，未完成完整验证、独审和集成 |
| `recovery/backend-20261026-push-i01` | `47c08a7a3fd7712379d2ef4ba6e86ad897daacb4`；推送存储隔离集成候选，尚未快进原目标或取得 I01 最终 PASS |

原目标功能代码仍为已闭环的现有后端实例绑定等结果，新增迁移只到 0008。候选包含 `77025cfe0a3317a0d0df5a2b97ff1be786a3104b` 和 `47c08a7a3fd7712379d2ef4ba6e86ad897daacb4`；两者分别来自已 A02 PASS 的源 `20b9fffbe8063e25cee60456dc96e53f594866cb` 和 `003c990c08ef606b838ae2715bf1d33d19e7fa00`。源提交身份也由下表恢复分支保留，不能只保存 cherry-pick 后 SHA。

### 新环境接续

在干净的新克隆中获取恢复分支，切到交接快照，并分别恢复两个独立工作树；不要直接在远端默认 main 上重新开发。

```sh
git fetch origin 'refs/heads/recovery/*:refs/remotes/origin/recovery/*'
git switch -c resume/backend-20261026 origin/recovery/backend-20261026-state
git worktree add -b resume/admin-wip ../RelayNest-admin-wip origin/recovery/backend-20261026-admin-wip
git worktree add -b resume/push-i01 ../RelayNest-push-i01 origin/recovery/backend-20261026-push-i01
```

先读取 AGENTS、WORKFLOW 和本文件，核实真实 HEAD、工作树、源提交及排他锁。旧 Agent ID 只作历史证据，当前没有在途执行承诺。既有已完成范围见 COMPLETED，不能重复实现。

1. 优先恢复 BE-10-01-STORAGE 的精确集成：源链已 A02 PASS；候选已无冲突应用两提交，但原目标仍在 a97cfcee014298c64e8468a7b9eb1d007b635e37。中断前仅明确报告锁版 Web 和受影响普通检查 PASS，race／后续组合及目标复核未取得最终结果；新环境必须完成实际必要检查，不得依据候选存在标 done。交接快照是新增元数据提交，与候选分叉；先核范围并保护交接文档，不盲目快进或重复 cherry-pick。
2. BE-02-ADMIN 从已保存 WIP 继续补实现／验证，不从头重做。五文件为 `server/cmd/relaynest/{main.go,main_test.go}`、`server/internal/httpapi/{messages.go,router.go}`、`server/internal/messages/create.go`，合计 376 插入／6 删除；历史仅报告轻量 messages/idempotency PASS，httpapi 曾缺 embed 资源失败后补环境，完整检查无最终交接。全服 race、独立固定 SHA 审计、必要修复和精确集成都未完成。WIP 提交只为保存代码，不能因有提交直接标 review/done；后续审计须覆盖整个 WIP 到最终实现链。
3. 0009 已排他分配给推送存储包，并在源及候选中存在；主恢复基线尚未合入它。恢复闭环前保留该编号，不给其他任务重复分配；后续 0010 仍须实际核号。公共 auth/router/main 和迁移继续串行协调。
4. 固定 Go 1.27.3、Node 22.23.2／npm 10.9.8；旧 `/tmp` 工具、依赖缓存和 Web dist 不随 Git 备份。按仓库锁版要求重新准备，先构建 Web embed 再跑服务端检查。重型 full/cmd/race 同时只跑一项，保留历史超时／SQLite_BUSY 失败及复验事实，不改原断言规避。
5. 全局 G-INSTANCE-RUNTIME／COMPOSITION 含 Android／跨端，仍 pending；BE-01 仅既定现有后端范围已完成。真实附件 HTTP／WS、真机、推送真实注册 HTTP／平台发送、部署等仍按各条目未完成边界处理。本次备份未新跑 Go 测试、不变更任何功能验收结论。

历史 `/tmp` 日志及审计 overlay 未作为源码上传；历史检查摘要和精确源码 SHA 已在本文件／COMPLETED 保存。新环境需要的验证应针对恢复后的真实组合重现，不假称本地临时路径仍存在。

### 原工作分支映射

所有现有本地 codex 分支均以完整 SHA 显式备份到下列恢复 refs，便于按原独审／实施提交追溯：

| 原本地分支 | 完整 SHA | GitHub 恢复分支 |
| --- | --- | --- |
| `codex/be01-auth-f01-20261026` | `39529d3d3f0f5b070af2237d6361025d436de20e` | `recovery/backend-20261026-local/codex/be01-auth-f01-20261026` |
| `codex/be01-auth-i01-20261026` | `1aa0aa9e0c390a46a7293cae56410e0baae8ce71` | `recovery/backend-20261026-local/codex/be01-auth-i01-20261026` |
| `codex/be01-http-20261026` | `891287cf143e4d300c353e24233979077e84e64b` | `recovery/backend-20261026-local/codex/be01-http-20261026` |
| `codex/be01-http-f01-20261026` | `d8706747be5dbd98e91fe4892ab2f3f260e3b35c` | `recovery/backend-20261026-local/codex/be01-http-f01-20261026` |
| `codex/be01-http-i01-20261026` | `cf2c8b49b4b5338e58e4b9d6e9698e5e648bdc31` | `recovery/backend-20261026-local/codex/be01-http-i01-20261026` |
| `codex/be02-admin-20261026` | `8ab66c847bf1a6e0c86592f90994679b6685c7e5` | `recovery/backend-20261026-local/codex/be02-admin-20261026` |
| `codex/be02-bot-20261026` | `907c2a4dbf3a8774bcd438fb22b2381def7394a5` | `recovery/backend-20261026-local/codex/be02-bot-20261026` |
| `codex/be05-storage-20261026` | `064807f9e5e126f48c9360d4d02a40fc209f790e` | `recovery/backend-20261026-local/codex/be05-storage-20261026` |
| `codex/be10-registration-20261026` | `20b9fffbe8063e25cee60456dc96e53f594866cb` | `recovery/backend-20261026-local/codex/be10-registration-20261026` |
| `codex/be10-registration-f01-20261026` | `003c990c08ef606b838ae2715bf1d33d19e7fa00` | `recovery/backend-20261026-local/codex/be10-registration-f01-20261026` |
| `codex/be10-storage-i01-20261026` | `47c08a7a3fd7712379d2ef4ba6e86ad897daacb4` | `recovery/backend-20261026-local/codex/be10-storage-i01-20261026` |

历史 AUTH `d894f14175249bbd17609a0eb3521462577151c8` 同时由 AUTH F01 的祖先链保留；其余所有 detached 代码均由上述提交或恢复入口可达。只保存源码、必要测试和版本化文档；不上传依赖、构建产物、临时数据库、密钥或原始敏感日志。


## Debian 本轮恢复（2026-10-26）

- Recovery `/root/backend_recovery` 核实真实 origin 为 `ZephyrLeeX/RelayNest`，原工作树 `/home/codex/projects/RelayNest` 为干净的 `main@01c74a776b0b76fcc6616f60ae637a5a53f18384`，三个恢复 refs 与交接 SHA 一致；准确恢复基线为 `bde0193a5e1f561cb0b3d30a08bea691fcd499a8`，未从 main 重做。
- 原仓库 `.git` 被执行环境限制为只读，创建 worktree 时无法写 ref。总调度批准在允许写入目录建立完整独立本地克隆 `/home/codex/projects/RelayNest/.worktrees/backend-local`（`--no-hardlinks`，无 alternates），目标分支 `resume/backend-20261026`；ADMIN 隔离树为 `/home/codex/projects/RelayNest/.worktrees/backend-admin` / `work/backend-admin-resume`。下述本地合入仅发生在该独立仓库，原 main 未更新，原受控文件未改，仅出现未跟踪 `.worktrees/`；不得将其整体 stage。
- 先前因原仓库只读，恢复曾以 `.worktrees/backend-local` 为目标并保留 `.worktrees/backend-admin` / `work/backend-admin-resume@92404a1d3fee0b2516133867af585e68a94ce772`；权限解除后已按本文件开头“当前权威恢复入口”将目标迁回项目根。ADMIN 隔离现场继续保留，不再从 main 复制、不重复克隆或 cherry-pick，旧克隆不再作为第二个推进目标。
- 实测工具版本 Go **1.27.3**、Node **22.23.2**、npm **10.9.8**。旧 `/tmp` 证据仍仅作历史；本轮日志为下列实际新运行结果。mise 默认缓存／信任目录只读失败后使用可写临时缓存或已安装锁版二进制，未升级版本。
- 锁版 Web 初次离线 `npm ci` 因 Node `spawnSync EPERM` 失败（独立 `/bin/true` 也复现）；`npm ci --offline --ignore-scripts` 后原 `npm run build`（typecheck＋Vite）PASS，未改锁文件或源码。ADMIN 核对 Web 受控输入同版后复用该真实 dist；生成物与依赖未提交。
- 权限解除前硬阻塞为本地 IPv4／IPv6 loopback socket 监听均 `operation not permitted`；不删除断言、不改超时，不以编译／静态检查替代真实 HTTP＋SQLite。BE-02 父组合等待 ADMIN 通过并精确集成；BE-05-01-HTTP、BE-10-01-HTTP 的真实组合同受 socket 门槛限制，后者还等待 STORAGE I01。暂不新增更多未验证 HTTP WIP，其他下游仍按原依赖与外部门槛执行。
- 原恢复条件：运行环境允许 loopback 监听后，针对各固定 SHA 重跑真实 HTTP＋SQLite、相关普通／race 与必跑组合；取得独立审计 PASS 后才精确集成 ADMIN，STORAGE I01 全部检查通过后才可完成。若要更新原主仓库，仍须其 `.git` 可写；本轮未 push、部署或发布，未创建 `.codex-task-done`。
- 续跑核验（2026-10-26T15:45:51Z，Recovery `/root/resume_check`）：原 main 仍为 `01c74a7…`（仅未跟踪 `.worktrees/`），本地集成树 `1fd63700e75810d4c3c99010c44de0b6a31358b4` 与 ADMIN 树 `c937602975c232c62a20808f3a376a86b2d84795` 均 clean、无 Git lock 文件；锁版二进制版本仍为 Go 1.27.3／Node 22.23.2／npm 10.9.8。最小 Python socket bind/listen 实测 `127.0.0.1` 和 `::1` 均 FAIL（errno 1，`Operation not permitted`），故代码及 I01／ADMIN-A01-B01 阻塞结论未变，未重复实施、集成或重跑必然受阻的重型矩阵，不新增 PASS；三个工作目录均无完成标记。

- 权限解除后进展（2026-10-27，UTC+8）：用户放开权限后，新 Agent 真实 loopback／推送 STORAGE I01 全部通过并完成；ADMIN 原完整 WIP／夹具修复及 SQLITE_BUSY 根因研究均保留在[完成证据](COMPLETED.md#g5-be02-admin)。独立写准入修复已 A02／I01 PASS；额度中断的准确 ADMIN 组合部分日志不冒充 whole PASS，恢复后固定 `665edd7` 全服普通／race／vet／build 完整 PASS，A04 独立六组 PASS、I01 已精确 ff，ADMIN 叶及 BE-02 原四项有限父组合各自独立闭环。0009 永久占用；BE-10-01-HTTP 阶段 2 正在实施验证，未因本父完成提前通过，未 push 或创建完成标记。

推送分支依赖说明：原 BE-10-03 父依赖字段保留；下游只做框架／FCM 的准备或验证时，执行包必须明确消费 [BE-10-03-FCM](BACKEND.md#be-10-03-fcm) 精确独审已集成子结果，OPPO 外部阻塞不传播至 FCM。全范围最终验收仍须两通道分别有证据，OPPO 缺条件保留 blocked／NOT_RUN，不能以 FCM 代验或将父项标完成。

本文件是后端唯一剩余任务入口；BE-01～BE-10 是功能导航，其中 BE-01、BE-02 和 BE-10-03 同时承担旧父任务收口，不能整组派给一次 worker。仅下列 leaf 可独立实施；依赖须完成独立审计和精确集成后才满足。未更新条目保留重组基线 `086fa51d79d7726545a9abbab8feebb25770034e` 的快照；已恢复任务以各条目最新调度证据为准，不从旧快照推定活跃 worker。

需求与接口以 [PRD](../PRD.md)、[架构](../ARCHITECTURE.md)、[技术设计](../TECHNICAL_DESIGN.md) 和 [OpenAPI](../../server/api/openapi.yaml) 为准；这里只保留实施范围和验收，不建立新合同。工程检查、独立提交与 Git 规则见 [CONTRIBUTING](../CONTRIBUTING.md)。Bot Hub 只传输、存储和路由，不执行业务命令/MCP，不增加 Web 聊天/历史或正文推送，不修改 RelayShelf 后端/数据库。

已完成基础统一见 [COMPLETED](COMPLETED.md)：认证/设备、Bot 基础事务、消息事务仓储、幂等存储、实例身份/离线维护和 Bot 内部身份发现。尤其 P05-02-S01 的最终收口为 `e674801f3640508327e102bda37805b687c3108d`，不等于正式消息 HTTP 完成。

每个 leaf 默认只读相关设计局部、列出的主要文件及对应测试；拟定路径不存在时先核对当前等价入口，不凭空新建模块。默认 3～5 主要实现文件；迁移须串行核号。router/main、共用 auth 接口与迁移不能并行覆盖。每项交付记录基线/最终 SHA、真实命令/环境/结果、未测项及遗留问题，独审与集成后才可完成；不以桩、源码推断或局部测试代替组合验收。

共同检查：代码任务在 `server` 运行受影响包 `go test`、相关 `go test -race`、`go vet` 和 gofmt；集成公共 auth/router/main 时补 server build/全包检查及受影响路由非回归。固定 Go 1.27.3，不升级工具链。下文“检查”还列各项专有必验行为；环境不足须明确 NOT_RUN/blocked。测试任务只补交叉回归，发现实现缺陷应形成有限修复项，不能借测试整组重写。

依赖写作 已完成依赖链接 的项均指 [已完成证据锚](COMPLETED.md)，不重新实施旧任务。BE-01/BE-02/BE-10-03 仅在其 leaf 和本节父验收全部满足后供消费者依赖，其他 BE 组号只导航。

## BE-01 完整实例绑定

<a id="be-01"></a>

已完成父范围：[BE-01 现有后端 probe＋八路由的完整验收、G1 窗口与未来路由约束](COMPLETED.md#g5-be01)。全局 G-INSTANCE-RUNTIME／G-INSTANCE-COMPOSITION 仍 pending；Android／真机／未来附件与 WS／代理验收不在本次完成范围。

<a id="be-01-auth"></a>

已完成子项：[BE-01-AUTH Android 实例入口与事务绑定的范围、验收与证据](COMPLETED.md#g5-be01-auth)。

<a id="be-01-http"></a>

### BE-01-HTTP 实例探测与真实路由同快照组合

已完成子项：[范围、完整验收、修复历史与独审／精确集成证据](COMPLETED.md#g5-be01-http)。既定现有后端父范围已完成，见 [BE-01](COMPLETED.md#g5-be01)；全局跨端门槛仍 pending。

<a id="be-01-compose"></a>

已完成子项：[BE-01-COMPOSE 完整验收及 R01／A01／I01 证据](COMPLETED.md#g5-be01-compose)。

## BE-02 正式幂等消息创建与回执

<a id="be-02"></a>

已完成限定父范围：[BE-02 原四项生产 Bot＋Admin HTTP／SQLite 组合的 R01／A01／I01 及方法限制](COMPLETED.md#g5-be02-compose)。只完成当前 plain／markdown 创建与持久化回执；正式 reset HTTP、Webhook、附件／引用／按钮及跨端门槛仍按后续条目执行，不能将未实现能力标 done。

<a id="be-02-bot"></a>

已完成子项：[BE-02-BOT Bot 正式创建 HTTP 的范围、验收与证据](COMPLETED.md#g5-be02-bot)。

<a id="be-02-admin"></a>

已完成子项：[BE-02-ADMIN 有限文本正式 HTTP 的完整 WIP、A04／I01 与范围证据](COMPLETED.md#g5-be02-admin)。父 [BE-02 限定四项组合](COMPLETED.md#g5-be02-compose) 已另经 R01／A01／I01 完成，不扩大子叶或未来功能范围。

## BE-03 Bot生命周期和身份权限收口

<a id="be-03-02"></a>

### BE-03-02 身份权限矩阵回归

- 基础子项 [BE-03-02-ROTATION-MATRIX](COMPLETED.md#g5-be03-rotation-matrix) 已独审和集成，覆盖真实 SQLite 事务中 API／Webhook 凭据的轮换权限。完整 HTTP 和队列验收仍依赖 BE-03-01／03。

- 完成追加依赖（不改变上述开工依赖）：[BE-03-01](BACKEND.md#be-03-01)、[BE-03-03](BACKEND.md#be-03-03)；基础准备可先进行，真实全范围收口必须满足。

- 旧ID：`P04-08`。类型为有限 leaf。状态 `blocked`，基础子项已完成，真实 reset／delete HTTP 与队列组合仍待 BE-03-01／03。
- 依赖：[已完成基线 P04-03](COMPLETED.md#g1)、[已完成基线 P04-04](COMPLETED.md#g1)、[已完成基线 P04-05](COMPLETED.md#g1)、[已完成基线 P04-07](COMPLETED.md#g1)。
- 允许范围：`server/internal/auth/*test*`、`server/internal/bots/*test*`、`server/internal/devices/*test*`，及对应测试。
- 门槛：`G-GIT`；条件未实证不记通过。

只补管理员/Bot/Webhook/send/receive权限、重置/撤销矩阵和AC-02证据。旧前置均为已完成基础；正式reset/delete、租约和队列组合验收还需BE-03-01与BE-03-03真实完成。只改auth/bots/devices对应测试；发现实现缺陷另列有限修复项，不能扩成业务实现。

<a id="be-03-03"></a>

### BE-03-03 启停重置删除的队列集成

- 证据与交接：尚无本步骤新增实施／独审／集成证据；已有历史或WIP见下文。派发时由调度登记 owner、固定基线、路径／锁、工作树／分支；回交实际检查及未测限制、实现／独审／精确集成 SHA。

- 旧ID：`P06-07`；类型：有限 leaf；状态：未开始。
- 依赖：`BE-06-04`、`BE-07-02`、[已完成基线 P04-07](COMPLETED.md#g1)。
- 允许范围：`server/internal/bots/**`、`server/internal/delivery/**`、`server/internal/retention/**`，及对应测试。
- 门槛：`G-GIT`；条件未实证不记通过。

目标：启停暂停/恢复租约与去重；API reset旧代次取消轮询/撤销租约/重排，Webhook reset不影响API租约；旧轮询/ACK拒绝。永久删除级联队列/保护并留tombstone，共享附件不得误删其他Bot引用；同事务和重启故障回滚。

验收：旧轮询/ACK 拒绝。；恢复去重。；永久删除取消保护且不误删其他 Bot 附件。 运行上述允许包的共同检查。

<a id="be-03-01"></a>

### BE-03-01 生命周期完整HTTP

- 证据与交接：尚无本步骤新增实施／独审／集成证据；已有历史或WIP见下文。派发时由调度登记 owner、固定基线、路径／锁、工作树／分支；回交实际检查及未测限制、实现／独审／精确集成 SHA。

- 旧ID：`P04-07-S03`；类型：有限 leaf；状态：未开始。
- 依赖：[已完成基线 P04-07](COMPLETED.md#g1)、`BE-03-03`、[已完成基线 P04-07-PLAN01](COMPLETED.md#g1)、[已完成基线 P04-05-S03](COMPLETED.md#g1)。

正式接入两个凭据reset与DELETE，并验证PATCH启停走完整事务；只改httpapi/bots.go、router.go、cmd/relaynest/main.go及测试，仓储/SQL/auth只读。复用publicRequestSecurity、BotAuthorize、WithAuthorizedWrite，认证/目标/业务/changes/renew同事务；Cookie维持CSRF/同源，Bot凭据无管理权。reset无expected_version请求体，返回对应IssuedAPIToken/IssuedWebhookKey且no-store；普通查询不泄密。DELETE仅冻结confirm_name/expected_version，成功204，取消确认不发请求。

检查：真实路由覆盖Android Bearer、Cookie+CSRF、Bot拒绝、缺失/撤销/跨Bot与事务内失效，失败不续期/不写changes；API reset撤销旧租约/取消轮询并重排，Webhook reset不影响API租约，消息/failed保留。DELETE错名/旧版本无副作用、正确确认完整级联并保tombstone，共享附件不误删的证据来自BE-03-03。运行httpapi/cmd/bots/真实delivery/retention包测试、httpapi/cmd vet及gofmt；缺真实队列/故障组合不得用桩替代。reset内部耗尽等未冻结对外错误映射，实施前核对现有通则；若需新增状态/code/结构，先具体提案确认并串行更新合同，不自行猜。G1用实际已集成契约/接口。

## BE-04 消息读取编辑事件及故障边界

<a id="be-04-01"></a>

已完成既定后端父组合：[BE-04-01 历史分页引用和共享已读](COMPLETED.md#g5-be04-compose)。子项、原目标／验收、父R01首轮fixture FAIL与修正、不同A01及准确e8产品适用性I01完整归档；Android应用／WS／global及其他独立后包仍未据此完成。

<a id="be-04-01-history-storage"></a>
<a id="be-04-01-reference-create"></a>
<a id="be-04-01-read-storage"></a>
<a id="be-04-01-history-http"></a>
<a id="be-04-01-read-http"></a>
<a id="be-04-01-attachment-read"></a>

已完成子项：[历史仓储](COMPLETED.md#g5-be04-history-storage)、[文本回复引用](COMPLETED.md#g5-be04-reference-create)、[共享已读仓储](COMPLETED.md#g5-be04-read-storage)、[历史两GET](COMPLETED.md#g5-be04-history-http)、[共享已读PUT](COMPLETED.md#g5-be04-read-http)、[附件关系读投影](COMPLETED.md#g5-be04-attachment-read)。仅保留稳定链接，原完成证据和各自范围不重复维护。

<a id="be-04-02"></a>

### BE-04-02 应用消息 CAS 编辑

- 2026-12-10 用户确认沿用冻结 OpenAPI 的 `reply_to` 完整替换语义，当前回复关系可清除和替换，保持原始回复快照不可变。完整 HTTP 还需结合编辑幂等、附件替换与权限规则验收。先规划当前回复关系仓储子项，原下方待决描述属于历史检查点。

- 证据与交接：[BE-04-01 既定后端组合](COMPLETED.md#g5-be04-compose)及 [CAS-TEXT-BUTTONS-STORAGE](#be-04-02-cas-text-buttons-storage) 已归档。完整 HTTP 还需编辑幂等和附件关联组合，当前回复仓储见下方子项。

- 旧ID：`P05-04`；类型：有限 leaf；状态：`todo`（父依赖已满足，完整编辑HTTP语义未闭环，非ready）。
- 依赖：[已完成BE-04-01既定后端父组合](COMPLETED.md#g5-be04-compose)。
- 允许范围：`server/internal/messages/**`、`server/migrations/**`，及对应测试。
- 门槛：`G-GIT`；条件未实证不记通过。

目标：只允许应用编辑自身应用消息；保原bot_seq/创建时间/已读语义，revision CAS；正文/按钮与changes同事务，附件引用在BE-05-02组合。Android及Webhook不可编辑。

验收：旧revision冲突。；Android及Webhook不可编辑。；文本/按钮与变更同事务；附件引用集成由 P05-06 收口验收。 运行上述允许包的共同检查。

<a id="be-04-02-cas-text-buttons-storage"></a>

已完成有限子叶：[可信Tx文本／按钮CAS完整source／两轮编号修复／最终A03及准确I01证据](COMPLETED.md#g5-be04-cas-text-buttons-storage)。只保留稳定链接，不代完整BE-04-02公开HTTP、reply语义或附件／callback范围。

#### BE-04-02-CURRENT-REPLY-STORAGE 当前回复关系与消息 CAS

- 状态 `running`（2026-12-10，`todo → ready → running`）。Planner `/root/planner`，独立契约复核与实施 `/root/contract`，基线 `acd18687ec7c760da5e155d69ff2fe79d4e75a74`，隔离树 `codex/backend-be04-current-reply`。已核实最新迁移为 0015，本叶独占 0016、消息编辑及历史投影路径和受迁移计数影响的测试。
- 依赖已归档的 CAS 文本／按钮仓储和共享已读／历史组合。交付当前回复关系替换／清除、真实 SQLite CAS 与回滚、历史 HTTPS 读取投影，保留原始快照及既有编辑调用语义。正式 PATCH、编辑幂等与附件组合继续由父项跟踪。
- 2026-12-10 `running → review`，实现 `df946681633096593db758a7608f4e95db2d80af`。实施全服普通、受影响六包与真实 cmd 组合 Race 均通过，工作树与 Go 窗口已释放。固定 SHA 独审 A01 为 `/root/push_plan`，尚待结论。

- Planner 复评确认，正式 PATCH 所需的当前应用消息附件关系可使用既有 0012 与附件 `ReadyTx`，只在编辑事务替换当前关系。先集成当前回复仓储，再实现附件替换与编辑幂等，随后接真实 PATCH。应用消息目前没有需保护的 `message.created` 投递。回调及投递附件保护由 BE-04-05 和 BE-05-02 继续验收，避免让完整附件父任务成为正式 PATCH 的前置条件。

<a id="be-04-03"></a>

### BE-04-03 标准 JSON Webhook 接入

- 证据与交接：尚无本步骤新增实施／独审／集成证据；已有历史或WIP见下文。派发时由调度登记 owner、固定基线、路径／锁、工作树／分支；回交实际检查及未测限制、实现／独审／精确集成 SHA。

- 旧ID：`P05-09`；类型：有限 leaf；状态：未开始。
- 依赖：[已完成 BE-02 限定父组合](COMPLETED.md#g5-be02-compose)、`BE-05-02`。
- 允许范围：`server/internal/httpapi/webhook*`、`server/internal/messages/**`，及对应测试。
- 门槛：`G-GIT`；条件未实证不记通过。

目标：1. 复用消息创建事务接入独立只发送密钥。；2. 不增加映射/脚本/出站功能。

验收：标准 JSON/未知字段/幂等/超限/停用。；Webhook 不能编辑或下载。 运行上述允许包的共同检查。

<a id="be-04-04"></a>

### BE-04-04 消息附件故障边界回归

- 证据与交接：尚无本步骤新增实施／独审／集成证据；已有历史或WIP见下文。派发时由调度登记 owner、固定基线、路径／锁、工作树／分支；回交实际检查及未测限制、实现／独审／精确集成 SHA。

- 旧ID：`P05-10`；类型：有限 leaf；状态：未开始。
- 依赖：`BE-04-02`、`BE-05-04`、`BE-04-03`、`BE-04-05`。
- 允许范围：`server/internal/messages/*test*`、`server/internal/attachments/*test*`，及对应测试。
- 门槛：`G-GIT`；条件未实证不记通过。

目标：提交/附件恢复/编辑冲突交叉故障：所有已宣称持久成功的数据能恢复，无受保护文件被误回收。

验收：所有声明持久化成功的记录可恢复。；无受保护文件误回收。 运行上述允许包的共同检查。

<a id="be-04-05"></a>

### BE-04-05 按钮回调独立事件与投递

- 证据与交接：尚无本步骤新增实施／独审／集成证据；已有历史或WIP见下文。派发时由调度登记 owner、固定基线、路径／锁、工作树／分支；回交实际检查及未测限制、实现／独审／精确集成 SHA。

- 旧ID：`P05-11`；类型：有限 leaf；状态：未开始。
- 依赖：`BE-04-02`。
- 允许范围：`server/internal/messages/callback*`、`server/internal/delivery/event*`、`server/migrations/**`，及对应测试。
- 门槛：`G-GIT`；条件未实证不记通过。

目标：callback为独立持久快照/事件/投递，父消息和按钮版本校验；编辑不改已提交callback快照。旧版本/失效按钮409 BUTTON_STALE，callback_data原样；一次点击网络重试复用键，再次点击是新事件。

验收：旧版本/失效按钮409。；callback_data原样。；重复点击网络重试复用键。 运行上述允许包的共同检查。

## BE-05 附件完整生命周期

<a id="be-05-01"></a>

### BE-05-01 附件流式上传状态机

已完成既定限定上传父范围：[原验收映射、外URL不抓取R01、不同A01及准确Parent-I01](COMPLETED.md#g5-be05-compose)。STORAGE／HTTP及父组合分别闭环；消息关联、下载、后台恢复／回收、设置API、真机部署及global门槛仍未由此验收，不作为本父循环下游依赖。

<a id="be-05-01-storage"></a>

### BE-05-01-STORAGE 流式持久化状态机准备

已完成子项：[范围、完整验收与独审／精确集成证据](COMPLETED.md#g5-be05-storage)。仅存储准备完成，父BE-05-01限定上传范围也已另行完成；0008 永久占用、写锁已释放，下一编号 0009 须另核。

<a id="be-05-01-http"></a>

### BE-05-01-HTTP 真实上传接线与组合验收

已完成有限叶：[完整源链、不同A01、准确a647新组合I01、真实测试计数与范围限制](COMPLETED.md#g5-be05-http)。只完成真实上传HTTP接线及其组合，[父BE-05-01限定上传组合已完成](COMPLETED.md#g5-be05-compose)，不含下载、绑定、回收、设置HTTP、部署或全局门槛。

<a id="be-05-02"></a>

### BE-05-02 附件关联权限与保护引用

- 完成追加依赖（不改变上述开工依赖）：[已完成 BE-01 现有后端父范围](COMPLETED.md#g5-be01)；基础准备可先进行，真实全范围收口必须满足。

- 证据与交接：尚无本步骤新增实施／独审／集成证据；已有历史或WIP见下文。派发时由调度登记 owner、固定基线、路径／锁、工作树／分支；回交实际检查及未测限制、实现／独审／精确集成 SHA。

- 旧ID：`P05-06`；类型：有限 leaf；状态：未开始。
- 依赖：`BE-04-02`、`BE-05-01`、`BE-04-05`。
- 允许范围：`server/internal/attachments/**`、`server/internal/messages/**`、`server/migrations/**`，及对应测试。
- 门槛：`G-GIT`；条件未实证不记通过。

关联与消息/编辑/投递更新同事务；覆盖ready→关联竞态、引用增减和pending/leased/failed保护。receive-only只能下载已领取事件必需附件，不能任意浏览本Bot附件；跨Bot绑定拒绝。真实HTTP授权消费BE-01完整绑定/BOT01发现，匹配后拒绝不降级，存储故障503；未实现路由不得提前写已验收。

<a id="be-05-03"></a>

### BE-05-03 附件下载 Range 和安全响应

- 完成追加依赖（不改变上述开工依赖）：[已完成 BE-01 现有后端父范围](COMPLETED.md#g5-be01)；基础准备可先进行，真实全范围收口必须满足。

- 证据与交接：尚无本步骤新增实施／独审／集成证据；已有历史或WIP见下文。派发时由调度登记 owner、固定基线、路径／锁、工作树／分支；回交实际检查及未测限制、实现／独审／精确集成 SHA。

- 旧ID：`P05-07`；类型：有限 leaf；状态：未开始。
- 依赖：`BE-05-02`。
- 允许范围：`server/internal/attachments/**`，及对应测试。
- 门槛：`G-GIT`；条件未实证不记通过。

下载先授权资源域再打开文件；覆盖Range/ETag/下载租约、内容类型/安全文件名，路径穿越、symlink和物理路径泄漏拒绝。仅两附件端点按BE-01 Bot-first分流；NoMatch后Android先ID/会话同快照，Matched后停用/能力/资源域/代次拒绝不回退；不得先读Range或附件求BotID。真实HTTP+SQLite+文件组合必须验证资源/下载并发及保护租约释放，不能只做文件单测。

<a id="be-05-04"></a>

### BE-05-04 附件启动恢复与孤儿回收

- 证据与交接：尚无本步骤新增实施／独审／集成证据；已有历史或WIP见下文。派发时由调度登记 owner、固定基线、路径／锁、工作树／分支；回交实际检查及未测限制、实现／独审／精确集成 SHA。

- 旧ID：`P05-08`；类型：有限 leaf；状态：未开始。
- 依赖：`BE-05-03`。
- 允许范围：`server/internal/attachments/**`，及对应测试。
- 门槛：`G-GIT`；条件未实证不记通过。

目标：staging/deleting启动恢复与孤儿扫描；rename成功DB失败、进程退出、缺文件、活动上传保护可恢复且不伪造文件。本项不做消息历史清理。

验收：rename 成功 DB 失败/进程退出/缺文件/活动上传保护可恢复。；无伪造文件。 运行上述允许包的共同检查。

## BE-06 投递租约与失败管理

<a id="be-06-01"></a>

### BE-06-01 原子领取与 Long Polling

- 证据与交接：尚无本步骤新增实施／独审／集成证据；已有历史或WIP见下文。派发时由调度登记 owner、固定基线、路径／锁、工作树／分支；回交实际检查及未测限制、实现／独审／精确集成 SHA。

- 旧ID：`P06-01`；类型：有限 leaf；状态：未开始。
- 依赖：`BE-04-02`、`BE-04-05`。
- 允许范围：`server/internal/delivery/**`，及对应测试。
- 门槛：`G-GIT`；条件未实证不记通过。

目标：原子pending领取、不可预测lease token、多消费者互斥有效租约；Long Poll等待不持写事务，唤醒丢失/断链可取消恢复重领。

验收：多消费者不重复占有效租约。；等待不持写事务。；断链后可重领。 运行上述允许包的共同检查。

<a id="be-06-02"></a>

### BE-06-02 ACK 幂等与受限续约

- 证据与交接：尚无本步骤新增实施／独审／集成证据；已有历史或WIP见下文。派发时由调度登记 owner、固定基线、路径／锁、工作树／分支；回交实际检查及未测限制、实现／独审／精确集成 SHA。

- 旧ID：`P06-02`；类型：有限 leaf；状态：未开始。
- 依赖：`BE-06-01`、`BE-05-02`。
- 允许范围：`server/internal/delivery/**`，及对应测试。
- 门槛：`G-GIT`；条件未实证不记通过。

目标：有效租约ACK/受限renew与完成租约幂等重试，释放保护引用；旧租约/撤销/过期拒绝，同ACK200，续约限额验证；ACK只表接收而非业务成功。

验收：旧租约/撤销/过期拒绝。；同 ACK 200。；续约限额。；ACK 不代表业务成功。 运行上述允许包的共同检查。

<a id="be-06-03"></a>

### BE-06-03 退避失败与重启扫描

- 证据与交接：尚无本步骤新增实施／独审／集成证据；已有历史或WIP见下文。派发时由调度登记 owner、固定基线、路径／锁、工作树／分支；回交实际检查及未测限制、实现／独审／精确集成 SHA。

- 旧ID：`P06-03`；类型：有限 leaf；状态：未开始。
- 依赖：`BE-06-02`。
- 允许范围：`server/internal/delivery/**`，及对应测试。
- 门槛：`G-GIT`；条件未实证不记通过。

目标：仅实际领取消耗尝试，8次实际领取后第8次超时转failed；指数退避/抖动、租约超时扫描、可控时钟与重启恢复，内存唤醒丢失不丢持久任务。

验收：无消费者不耗次数。；第8次超时转失败。；时钟可控。；内存唤醒丢失仍恢复。 运行上述允许包的共同检查。

<a id="be-06-04"></a>

### BE-06-04 失败元数据列表和手动重试

- 证据与交接：尚无本步骤新增实施／独审／集成证据；已有历史或WIP见下文。派发时由调度登记 owner、固定基线、路径／锁、工作树／分支；回交实际检查及未测限制、实现／独审／精确集成 SHA。

- 旧ID：`P06-04`；类型：有限 leaf；状态：未开始。
- 依赖：`BE-06-03`。
- 允许范围：`server/internal/admin/deliver*`、`server/internal/delivery/**`，及对应测试。
- 门槛：`G-GIT`；条件未实证不记通过。

目标：失败列表仅脱敏元数据，禁止正文/附件URL/callback/原始错误；手动重试幂等并推进代次但event_id不变，不能重跑业务或改原持久快照。

验收：不含正文/附件 URL/callback/原始错误。；event_id 不变。；不重跑业务。 运行上述允许包的共同检查。

## BE-07 历史与墓碑清理

<a id="be-07-01"></a>

### BE-07-01 普通历史清理与投递保护

- 证据与交接：尚无本步骤新增实施／独审／集成证据；已有历史或WIP见下文。派发时由调度登记 owner、固定基线、路径／锁、工作树／分支；回交实际检查及未测限制、实现／独审／精确集成 SHA。

- 旧ID：`P06-05`；类型：有限 leaf；状态：未开始。
- 依赖：`BE-06-03`、`BE-05-04`。
- 允许范围：`server/internal/retention/**`、`server/internal/messages/**`，及对应测试。
- 门槛：`G-GIT`；条件未实证不记通过。

目标：默认30天、可控时钟和小批次期限清理；消息tombstone，pending/leased/failed、父消息及附件引用保护，未ACK/failed不删，离线设备不阻塞清理，引用过期可显示。

验收：30天可控时钟。；未 ACK/失败不删除。；离线设备不阻塞。；引用过期可显示。 运行上述允许包的共同检查。

<a id="be-07-02"></a>

### BE-07-02 变更 floor 与幂等墓碑回收

- 证据与交接：尚无本步骤新增实施／独审／集成证据；已有历史或WIP见下文。派发时由调度登记 owner、固定基线、路径／锁、工作树／分支；回交实际检查及未测限制、实现／独审／精确集成 SHA。

- 旧ID：`P06-06`；类型：有限 leaf；状态：未开始。
- 依赖：`BE-07-01`。
- 允许范围：`server/internal/retention/**`、`server/internal/idempotency/**`、`server/internal/sync/cursor*`，及对应测试。
- 门槛：`G-GIT`；条件未实证不记通过。

目标：事件保留/floor单调与最小幂等墓碑回收，受保护键不删，已过期资源410不复活，epoch/floor边界一致；不保留旧正文。

验收：受保护键不删。；过期资源410不复活。；epoch/floor 边界一致。 运行上述允许包的共同检查。

## BE-08 配置健康及并发综合回归

<a id="be-08-01"></a>

### BE-08-01 配置资源控制和系统健康投影

#### BE-08-01-READY-PROBE 生产就绪探针接线

- 状态 `running`（2026-12-10，`todo → ready → running`）。Planner 与实施 `/root/planner`，固定基线 `a0e28d8398d135d419c3e66b59675e902ec202bf`。锁定 `server/cmd/relaynest/{main.go,main_test.go,health_readiness_test.go}`、`server/internal/attachments/{files.go,files_test.go}`。不占迁移、路由或 Sync 文件。
- 已有 HTTPS 健康端点、真实 Store 与附件根可复用。接通 SQLite 实例及附件卷探针，验证各自故障／恢复和原有响应边界。管理员诊断、容量阈值、写压力和其他资源控制由父项继续验收。

- 证据与交接：尚无本步骤新增实施／独审／集成证据；已有历史或WIP见下文。派发时由调度登记 owner、固定基线、路径／锁、工作树／分支；回交实际检查及未测限制、实现／独审／精确集成 SHA。

- 旧ID：`P06-08`；类型：有限 leaf；状态：未开始。
- 依赖：`BE-03-03`、[已完成基线 P04-04](COMPLETED.md#g1)。
- 允许范围：`server/internal/admin/**`、`server/internal/health/**`、`server/internal/httpapi/**`，及对应测试。
- 门槛：`G-GIT`；条件未实证不记通过。

全局设置retention_days/image_max_bytes/file_max_bytes为1～9223372036854775807规范十进制字符串，0非法；默认30天/10485760/52428800。SQLite int64序号在协议中保字符串，不擅改公共Sequence/Attachment.size。专用设置version/expected_version为JSON整数且1～9007199254740991，与设备版本/注册版本分开；CAS、同值递增、updated_at、settings.updated同事务。输入结构400/语义422、旧版409 GLOBAL_SETTINGS_CONFLICT；版本耗尽409 GLOBAL_SETTINGS_VERSION_EXHAUSTED，先输入再CAS再耗尽，禁止回绕/写入/发变更，GET仍可用。缩短保留期限的影响明确；磁盘满/写压力不得成功，检查DB和附件卷，FCM失败不使Hub整体unready。合同已冻结，具体schema/错误以OpenAPI为准。

<a id="be-08-02"></a>

### BE-08-02 投递与清理并发故障回归

- 证据与交接：尚无本步骤新增实施／独审／集成证据；已有历史或WIP见下文。派发时由调度登记 owner、固定基线、路径／锁、工作树／分支；回交实际检查及未测限制、实现／独审／精确集成 SHA。

- 旧ID：`P06-09`；类型：有限 leaf；状态：未开始。
- 依赖：`BE-08-01`、`BE-04-04`。
- 允许范围：`server/internal/delivery/*test*`、`server/internal/retention/*test*`、`server/internal/bots/*test*`，及对应测试。
- 门槛：`G-GIT`；条件未实证不记通过。

目标：租约/清理/下载/编辑/删除交叉并发及重启故障注入，AC-04/05关键状态证据；不得半提交、越权或误回收保护引用。

验收：AC-04/05 关键状态有证据。；无半提交/越权/保护竞态。 运行上述允许包的共同检查。

## BE-09 Hub同步bootstrap及WS

<a id="be-09-01"></a>

### BE-09-01 Hub 增量同步服务端

#### BE-09-01-CHANGE-WINDOW 同一 SQLite 读快照内的变更窗口

- 状态 `running`（2026-12-10，`todo → ready → running`）。Planner 与实施 `/root/planner`；固定基线 `acd18687ec7c760da5e155d69ff2fe79d4e75a74`，隔离树 `codex/backend-be09-change-window`。锁定 `server/internal/sync/change_window.go` 和 `server/internal/sync/change_window_test.go`，无需迁移或公共路由。
- 依赖已集成的 `changes` 生产记录、epoch、floor 和共享已读事务。交付可信读事务内有界变更窗口、固定 H、续页、失效和其他设备通知设置过滤。签名游标、实体与墓碑投影、实际清理及 HTTP 仍由父任务负责。
- 2026-12-10 `running → review`，实现 `b3c2b3c14b6482b8973de2b6de7e346da933bd9b`，工作树与 Go 窗口已释放。实施定向 5／10，通过 sync、changes、storage 三包普通及 CGO Race 各 54／132。首次依赖初始化失败原件保留，锁版依赖缓存复跑通过。独审及集成待执行。

- 完成追加依赖（不改变上述开工依赖）：[已完成 BE-01 现有后端父范围](COMPLETED.md#g5-be01)；基础准备可先进行，真实全范围收口必须满足。

- 证据与交接：尚无本步骤新增实施／独审／集成证据；已有历史或WIP见下文。派发时由调度登记 owner、固定基线、路径／锁、工作树／分支；回交实际检查及未测限制、实现／独审／精确集成 SHA。

- 旧ID：`P08-01`；类型：有限 leaf；状态：未开始。
- 依赖：`BE-07-02`。
- 允许范围：`server/internal/sync/**`，及对应测试。
- 门槛：`G-GIT`；条件未实证不记通过。

当前投影与事件在同一读事务，固定高水位分页，删除事件不导致整批失败，重复消费幂等；所有序号为字符串，epoch/floor和410边界一致。新增Android保护路由必须接入BE-01真实绑定/事务接口后才验收，不以入口单次读ID替代。

<a id="be-09-02"></a>

### BE-09-02 Hub bootstrap 重建协议

- 完成追加依赖（不改变上述开工依赖）：[已完成 BE-01 现有后端父范围](COMPLETED.md#g5-be01)；基础准备可先进行，真实全范围收口必须满足。

- 证据与交接：尚无本步骤新增实施／独审／集成证据；已有历史或WIP见下文。派发时由调度登记 owner、固定基线、路径／锁、工作树／分支；回交实际检查及未测限制、实现／独审／精确集成 SHA。

- 旧ID：`P08-02`；类型：有限 leaf；状态：未开始。
- 依赖：`BE-09-01`、`BE-04-01`。
- 允许范围：`server/internal/sync/**`，及对应测试。
- 门槛：`G-GIT`；条件未实证不记通过。

固定H及创建序列限定，分页令牌和过期按冻结协议，不持跨请求长事务；并发编辑/删除/新建、floor超越均可重建，版本不回退。路由实例绑定消费BE-01同快照接口。

<a id="be-09-03"></a>

### BE-09-03 Hub WS 提示与连接撤销

- 完成追加依赖（不改变上述开工依赖）：[已完成 BE-01 现有后端父范围](COMPLETED.md#g5-be01)；基础准备可先进行，真实全范围收口必须满足。

- 证据与交接：尚无本步骤新增实施／独审／集成证据；已有历史或WIP见下文。派发时由调度登记 owner、固定基线、路径／锁、工作树／分支；回交实际检查及未测限制、实现／独审／精确集成 SHA。

- 旧ID：`P08-03`；类型：有限 leaf；状态：未开始。
- 依赖：`BE-09-01`、[已完成基线 P04-05](COMPLETED.md#g1)、`BE-03-03`。
- 允许范围：`server/internal/realtime/**`、`server/internal/httpapi/ws*`，及对应测试。
- 门槛：`G-GIT`；条件未实证不记通过。

仅Bearer WS，hello/提示合并/心跳/session_revoked，凭据不进URL、消息写仍REST、Web管理不建聊天WS。握手升级发布前验证实例/会话，连接窗口可由增量补齐，慢客户端有界，撤销关闭；消费BE-01完整runtime门禁，存活连接不跨部署搬迁。

## BE-10 正式推送服务端

<a id="be-10-01"></a>

### BE-10-01 Hub 推送注册与设备通知偏好

已完成限定服务器父范围：[原完整验收、R01失败／修正／补证、不同A01及准确新组合I01](COMPLETED.md#g5-be10-compose)。只含服务器注册／偏好／条件解绑及实例边界，发送调度、FCM／OPPO资格与真机、Android正式通知和全局实例门禁未由此完成。

<a id="be-10-01-storage"></a>

### BE-10-01-STORAGE 注册与通知偏好存储准备

已完成子项：[范围、原验收、A01／F01／A02 及 I01 精确组合复验](COMPLETED.md#g5-be10-storage)。存储准备与下方有限 HTTP 各已完成，限定服务器父范围也已另经独立组合完成；0009 永久占用，本包写锁已释放，后续迁移须重新核号。

<a id="be-10-01-http"></a>

### BE-10-01-HTTP 当前设备注册与偏好真实接线

已完成有限叶：[完整源链、A01 两编号／修复／A02 PASS、四提交映射、准确 I01 新组合与精确集成证据](COMPLETED.md#g5-be10-http)。只完成当前设备五 operations，其限定父组合已另行完成；不含发送适配器、FCM／OPPO真机、Android正式通知及全局门禁；原父验收保留，其他任务不自动 done。

<a id="be-10-02"></a>

### BE-10-02 Hub 推送待办合并与调度

#### BE-10-02-PUSH-SOURCE-READ-LIFECYCLE 真实 HTTP 与 SQLite 源消息及已读窗口观察

- 状态 `running`（2026-12-10，`todo → ready → running`），Planner 与实施 `/root/push_plan`，基线 `acd18687ec7c760da5e155d69ff2fe79d4e75a74`，隔离工作树 `codex/backend-be10-source-read-lifecycle` 已挂接。排他路径 `server/cmd/relaynest/push_source_read_lifecycle_test.go`。
- 依赖已归档的源检查 A1/A2、Bot 首创及 HTTPS Push Compose、模式 CAS、耗尽与期限。补证排队、退避、Check 通过后的分阶段观察、fake adapter 在途、返回后和持久化后，并复核双 Store 与迟到结果。不修改生产判定。独审和集成待实施证据。
- 2026-12-10 `running → review`，实现 `7b6e1cbacb89bde743e7c47a08ba027a0741134a`。独立 A01 `/root/planner` 固定源码审查 PASS，无发现。固定定向 Race 11／71 完成，完整 cmd 测试和准确组合 I01 仍待验证。

- 证据与交接：总调度采纳有限拆分，首叶 [PENDING-READ](COMPLETED.md#g5-be10-pending-read) 已done；[JOB-STORAGE](COMPLETED.md#g5-be10-job-storage) 兼容模型／内部预留亦已done、0011永久占用；[SYNC-CREATE-HTTP](COMPLETED.md#g5-be10-sync-create-http)真实生产者亦已done；[SYNC-LEASE-CHECK](#be-10-02-sync-lease-check)可信Tx只读复核已done；[SYNC-ATTEMPT-RESULT](#be-10-02-sync-attempt-result)有限内部尝试／结果叶已done；[SYNC-POSTCOMMIT-ATTEMPT-CHECK](#be-10-02-sync-postcommit-attempt-check)只读叶done；[SYNC-SCOPED-RESERVE](#be-10-02-sync-scoped-reserve)限定预留叶done；[SYNC-WORKER-CORE](#be-10-02-sync-worker-core)有限假adapter叶done；[ALERT-POLICY-READ](#be-10-02-alert-policy-read)只读策略叶done；[ALERT-POLICY-REASON](#be-10-02-alert-policy-reason)typed前置叶done；[ALERT-LEASE-CHECK](#be-10-02-alert-lease-check)只读租约叶done；[ALERT-DND-DROP-STORAGE](#be-10-02-alert-dnd-drop-storage)有限终止叶done、0014永久占用；[SYNC-ENQUEUE-WATERMARK-MERGE](#be-10-02-sync-enqueue-watermark-merge)有限归并叶done；[ALERT-ORIGIN-ENQUEUE-TX](COMPLETED.md#g5-be10-alert-origin-enqueue-tx)原始资格有限叶已done；[ALERT-OPUSH-SCOPED-RESERVE](COMPLETED.md#g5-be10-alert-opush-scoped-reserve)限定预留叶亦已done；[ALERT-OPUSH-ATTEMPT-STORAGE](COMPLETED.md#g5-be10-alert-opush-attempt-storage)内部持久尝试／结果叶亦已done；[ALERT-OPUSH-WORKER-CORE](COMPLETED.md#g5-be10-alert-opush-worker-core)有限fake-only叶亦已done；[ALERT-SOURCE-READ-PROJECTION](COMPLETED.md#g5-be10-alert-source-read-projection)私有只读原因投影叶已done；[ALERT-SOURCE-READ-DROP-STORAGE](COMPLETED.md#g5-be10-alert-source-read-drop-storage)独立持久终止仓储叶已done；[PUSH-SCHEDULER-CORE](COMPLETED.md#g5-be10-push-scheduler-core)内部串行周期叶已done；[A1](COMPLETED.md#g5-be10-a1-source-read-termination)和[A2](COMPLETED.md#g5-be10-a2-source-read-termination)见各自归档，其他窗口／生产生命周期接线仍未完成，0015永久占用、0016未分配，产品／Go锁释放；完整调度／发送等父范围仍未完成。父原完整范围、依赖和验收保留。首叶已完成源检查／不同独审及准确新组合I01，不将父包或未来发送能力标完成。

- 旧ID：`P09-02`；类型：有限分拆收口（不整组派发）；状态：`running`（首叶PENDING-READ有限legacy只读已done，其余父验收仍未完成，父完整运行时尚未完成）。
- 依赖：[已完成 BE-10-01 限定服务器父组合](COMPLETED.md#g5-be10-compose)、[已完成基线 P05-01](COMPLETED.md#g2)。[READ-STORAGE事务仓储已独审／精确集成完成](COMPLETED.md#g5-be04-read-storage)，实际共享已读HTTP已在[BE04父组合](COMPLETED.md#g5-be04-compose)完成；推送策略过滤仍未完成，后包依赖须按真实范围具体核实；此前置完成不自动使整包 ready。
- 允许范围：`server/internal/push/**`，及对应测试。
- 门槛：`G-GIT`；条件未实证不记通过。
- 2026-11-18 职责澄清已获批准。BE-10-02 负责以真实 HTTP、SQLite 和 fake adapter 验证资格生成、终止、租约、重试、状态恢复及必要的端到端组合。生产发送插槽、厂商 SDK／API、凭据安全管理、配置生命周期、静态装配及真实平台环境验证归 [BE-10-03](#be-10-03)。原冻结契约、外部依赖和父验收门槛继续适用。02 的验收证据仅覆盖上述本地组合，03 仍须按原门槛验证真实平台。
- [2026-11-18 当前授权与后续门槛](#be10-decisions-20261118)继续适用。剩余范围见[当前只读复评](#be10-parent-gap-20261120)，新增实施须按现有授权和准入规则登记。[`PUSH-SCHEDULER-CORE`](COMPLETED.md#g5-be10-push-scheduler-core) 已完成内部调度有限验收，生产生命周期装配仍待后续。

消费消息事务待办，按设备合并水位、退避/期限/共享已读过滤；用途sync/alert分开、job记录会话/注册/配置版本、稳定提醒键和期限，水位合并不使旧提醒复活。重试前复核当前DND/已读/配置/注册/期限，模式或注册改变隔离旧job，同设备租约及条件状态防双worker/迟到结果污染。平台受理不是展示或已读ACK，超时为结果不确定，不自动vendor→FCM补响。

先用假adapter验证框架/FCM路径，OPPO外部审核不阻该有限任务；假结果不算厂商真机通过。PUSH-D2/D3已批准切换仅未来新事件、外发在途残余和离线展示限制；本地fencing不能撤回已外发，不以批准替代P02-05验证。发送失败不回滚消息，推送耗尽不进业务failed、不保护普通历史，DND/全部已读任务不复活。

<a id="be10-parent-gap-20261120"></a>

#### 2026-11-20 父范围只读复评与候选测试

- 父保持 `running`，只读复评已完成，本轮未跑 Go。固定 `d2d3265dea267b9fec01b760c082b6d469576f6e`。有限叶均已闭环，[A1](COMPLETED.md#g5-be10-a1-source-read-termination) 实现／归档为 `8ef28b9`／`27e1190`，[A2](COMPLETED.md#g5-be10-a2-source-read-termination) 为 `ee62b405`／`bb56ff5`，[Bot API](COMPLETED.md#g5-be10-bot-api-alert-create) 为 `bcc5d473`／`d2d3265`。复评核对 A2／Bot 的六份宿主 `SHA256SUMS` 清单文件哈希，均与归档匹配。当前产品的 Bot I01 新跑全服普通 527 顶层／2923 身份 PASS，四包全量 race 159／930 经核证复用同值实现证据。当前全服 race 为 `NOT_RUN`。旧 `7ee3d7d` 全服普通及 race 各 518／2875，仅保留为历史，其 `/tmp` 原件在本轮不可读。
- **入口组合缺口。** `server/cmd/relaynest/alert_create_test.go` 的真实 TLS 验证止于待办，`sync_worker_production_test.go` 只驱动 Sync worker 并直接查询 Alert，`alert_drop_production_test.go` 直接调用仓储。`server/internal/push/alertattemptstorage/push_scheduler_test.go` 使用测试内生产者和两个 fake adapter。仍缺同一用例从真实 Bot HTTP，经同一 SQLite 库和内部 Scheduler 驱动双 worker，直到 fake 结果落库的父组合证据。
- **终止和恢复缺口。** A1、A2 仅覆盖分别在 `Begin(nil,nil)`、`Check(false,nil)` 后确认源缺失或共享已读的持久终止。`server/internal/push/alertattemptstorage/push_scheduler_fault_test.go:196–283` 验证 Check 因 DND 拒绝时保留原租约、到期可再派发，并以共享已读终止后不复活为对照。排队／未领取窗口、DND 补偿、其他拒绝补 Drop、mismatch 永久终止和 TOCTOU 继续冻结，任何调整须另行取得精确批准。父验收还需真实入口组合覆盖租约恢复、retry、unknown 禁止跨通道补响、模式 CAS、注册轮换、旧结果隔离、耗尽和期限，并核对发送失败不回滚消息、推送耗尽不进入消息业务 failed、推送不保护普通历史。
- **首个候选测试叶仅供规划，尚未登记 `ready`，未派发或开工。** 建议仅新增 `server/cmd/relaynest/push_compose_test.go`，在启动前取得并登记父 `server/internal/push/**` 范围外的精确路径授权。夹具预置设备资格，经真实 Bot TLS、同一 SQLite、内部 Scheduler／双 worker 和 fake adapter 验证，生产代码零改动。① 双用途待办随首次创建生成，核稳定提醒键、快照、幂等回执和消息业务态。② 在已批准的 A1／A2 窗口经真实共享已读入口触发 READ，核 Alert adapter 零调用、attempt 分别为 0／1、终态越过原租约不复活、silent Sync 继续。③ 对 unknown 以第二个 Store 或重开库验证退避或租约恢复，核无立即重发或跨通道补响，并隔离迟到结果。
- **后续验收门槛。** 继续覆盖源缺失、模式／轮换、耗尽／期限等父矩阵。删源夹具可验证获批窗口内的缺失分支，真实保留期仍依赖 [BE-07-01](#be-07-01)。首个 02 本地 fake 组合可在单独授权后开展，真实保留期、[BE-10-03](#be-10-03) 的生产发送插槽／厂商 API／凭据配置／静态装配／真实平台，以及 Android 真机／AC-08／AC-09／global 各自按原门槛验收。仓储已有明确失效的条件解绑能力，生产发送快照及响应接线归 03。

<a id="be-10-02-push-compose"></a>

#### 2026-11-20 组合验收归档与注册轮换缺口

- [BE-10-02-PUSH-COMPOSE](COMPLETED.md#g5-be10-push-compose) 记录真实 Bot HTTPS、SQLite、内部 Scheduler 双 Worker 与 fake adapter 的有限验收。上方复评保留当时视角，父 BE-10-02 仍 `running`。排队／未领取窗口、DND 补偿、其他拒绝补 Drop、mismatch 永久终止、TOCTOU、模式 CAS 真入口全链、耗尽及期限的父矩阵和跨组件收口，仍沿原门槛。真实保留期依赖 [BE-07-01](#be-07-01)，真实发送及生产生命周期归 [BE-10-03](#be-10-03)，Android 真机／AC-08／AC-09／global 沿原验收。
- `BE10-PUSH-COMPOSE-01` 已关闭，见 [BE-10-02-OPUSH-ROTATED-CLAIM 的独审、集成与全服证据](COMPLETED.md#g5-be10-opush-rotated-claim)。DND Check 拒绝保留租约且可在解除后到期再派发，继续沿用既有行为。

#### 2026-12-08 轮换修复后的父范围复评

独立 Planner `/root/planner` 只读复核 `93674559ac568173cd4bff1e837325de27c7a0d1`。父任务仍 `running`。

| 状态 | 范围、依赖与下一步 |
| --- | --- |
| DONE | [A1](COMPLETED.md#g5-be10-a1-source-read-termination)／[A2](COMPLETED.md#g5-be10-a2-source-read-termination) 的两个活跃租约 source/read 窗口、[真实 HTTPS 双 Worker 组合](COMPLETED.md#g5-be10-push-compose) 和 [注册轮换领取](COMPLETED.md#g5-be10-opush-rotated-claim) 已准确集成。 |
| DONE | [BE-03-02 基础身份权限回归](COMPLETED.md#g5-be03-rotation-matrix) 独立于推送依赖，已按现有授权自动接续并准确集成。 |
| READY | 本次复评范围内，可按现有授权直接开工的有限叶已处理完毕。 |
| NEEDS_USER | queued／未领取、重试后和 Check 到发送之间的 source/read。建议先精确授权只加组合观察用例，再决定是否仅对同事务正向确认缺源／已读的旧 OPush Alert 增加有界终止。 |
| NEEDS_USER | DND Check 补偿、其他拒绝补 Drop、mismatch 永久终止及领取后 TOCTOU。建议先保留现行为，再逐原因决定。DND 补偿需批准明确的内部拒绝原因与同修订复核，并决定跨 DND 结束边界是否保留重试。配置轮换可能影响排序，先用测试观察。已发出的请求与跨网络并发窗口归原 PUSH-D2/D3 和 BE-10-03。 |
| DONE | [模式 CAS](COMPLETED.md#g5-be10-push-mode-cas) 与[耗尽／期限](COMPLETED.md#g5-be10-push-exhaustion-expiry) 已按精确授权完成本地组合验收。真实厂商激活仍依赖 readiness 和 BE-10-03，真实历史保留期仍依赖 BE-07-01。 |
| BLOCKED | 真实保留期与父组合收口依赖 BE-07-01；后者依赖 BE-06-03、BE-05-04，链上 BE-04-02 的 `reply_to` 决策未定。建议保留冻结 OpenAPI 的完整替换语义，另批有限持久化变更；另一选项是明确批准变更契约为现行不可编辑 `reply_to`。 |
| BLOCKED | BE-10-03-FCM 依赖父 BE-10-02 和安全测试账号／真实环境；OPPO 另依赖 FCM、AND-06／P02-05、G-OPPO。真实厂商发送、凭据和生产生命周期依既有授权门槛。 |

#### 2026-12-08 推送父组合的纯测试接续

- [BE-10-02-PUSH-MODE-CAS](COMPLETED.md#g5-be10-push-mode-cas) 已独审、精确集成并归档。真实设置 PUT 已覆盖错版本、从 vendor 切离、在途结果隔离、Sync 和真实装配拒绝 vendor 重入。
- [BE-10-02-PUSH-EXHAUSTION-EXPIRY](COMPLETED.md#g5-be10-push-exhaustion-expiry) 已独审、精确集成并归档。验证真 HTTPS／SQLite 下第八次 unknown 降级、无第九次、期限前／精确／之后及到期在途结果隔离。真实历史保留期仍待 BE-07-01。

<a id="be10-blockers-20261116"></a>
<a id="be10-decisions-20261118"></a>

#### 2026-11-18 当前授权与后续门槛

- [A2 的有限范围、状态历史与验收证据](COMPLETED.md#g5-be10-a2-source-read-termination)。
- **02／03 分工已批准。** 按 [BE-10-02](#be-10-02) 与 [BE-10-03](#be-10-03) 父节执行。冻结契约、外部依赖及父验收门槛沿用原约定。真实发送、部署、生产生命周期及凭据接线仍冻结。

<a id="be-10-02-bot-api-alert-create"></a>

- **Bot API 首次消息的有限接线范围已批准。** 授权范围、路径和验收见 [BE-10-02-BOT-API-ALERT-CREATE](COMPLETED.md#g5-be10-bot-api-alert-create)。Webhook 首次接线、设备 readiness、Worker／Scheduler 生产生命周期、Provider 凭据／真实发送及部署继续冻结，0015 已永久占用，0016 未分配。

#### 2026-11-17 A1 有限完成与当时剩余授权

以下为当时的历史快照，后续授权和当前状态见[2026-11-18 当前授权与后续门槛](#be10-decisions-20261118)。

- 有限A1已 `done`：[唯一完成记录、完整有限验收、6933→8ef、不同A01／准确I01及恢复失败历史](COMPLETED.md#g5-be10-a1-source-read-termination)。唯一例外仅 `Begin(nil,nil)` 后source/read重新判定；产品准确实现 `8ef28b9e8ead5aee4288cbb2bf91b2551c08f1a7`，父BE-10-02仍 `running`。旧7ee全server普通／race及独立证据审查保留在下方20261116历史，不移用于新8ef；新8ef全server普通／race均NOT_RUN。
- 当时剩余授权：Check `(false,nil)` 后source/read重新判定仅为P02建议，状态 `needs_user`，尚未批准、未创建实现叶或授写。若获精确批准，须新有限规划、实现提交、不同独审及准确集成，不能复用A1锁或验收自动放行。DND／其他拒绝补Drop／mismatch、Bot API／Webhook／main、Provider凭据／真实发送、生产生命周期、02-03划界与发布均保持冻结；0015永久占用、0016未分配。
- P02只读复评：Planner `/root/a1_planner`，报告 `/tmp/relaynest-be10-a1-p02-20261117/P02.md` SHA256 `2072a8cc278ebc9c755992173af28b73ff904c33b92281975b22c05bee32eef3`；不同Auditor `/root/a1_auditor` 的P02-A01 **PASS**、无编号问题，报告 `/tmp/relaynest-be10-a1-p02-audit-20261117/P02-A01.md` SHA256 `a7d2efc9bfad2d7d1a96e978a4a96ee01c23cae7c2daf362f845e4161ac3291d`。两者未Go／未重审全manifest，不是新代码审计或实施授权；父组合、queued／未领取窗口、Check拒绝与完整DND仍未收口。
- Metadata `/root/a1_metadata` 按总调度既定结论接收根两任务文档／index唯一写锁，仅归档与本地文档checkpoint；提交交接后释放。实现／审计／集成产品路径、各index及Go窗口已释放；保留既有 `.worktrees/`，不改main／push／systemd／清树。下方20261116记录中的PENDING及旧阶段NOT_RUN为当时历史，不追溯改写。

#### 2026-11-16 续接checkpoint：阻碍调查与完整本地测试

以下 PENDING 与恢复指引按当时状态保留，当前执行以[2026-11-18 当前授权与后续门槛](#be10-decisions-20261118)为准。

- 恢复与实际完成范围：基线 `7ee3d7d26ab69f3ef50f8da2a3be17b14ff6a493`／`resume/backend-20261026`；Planner核三已归档叶的source→canonical、祖先及完整tree同值，第三canonical仍 `67569e8c6be843f57d806be6807665a76072be99`。恢复时tracked／Index clean，仅既有 `.worktrees/`，209个worktree均保留；main仍 `01c74a776b0b76fcc6616f60ae637a5a53f18384`。本轮无新代码、实现候选或代码集成，三叶不重做；父BE-10-02保持running，0015永久占用、0016未分配。
- A／冻结调查：Planner与独立Contract Reviewer确认Begin nil／Check false不补Drop为明确合同；已有DropStorage不自动授权接线，Begin当前DND同事务终止也已完成。现有局部测试能证明取消／故障／重复Drop、旧Release和迟到结果保护，不能替代尚未实现的接线验收。**当前新代码ready=0**；以下三项已提请用户，均仍PENDING，不以无答复或“继续”推定批准。

| 优先级／待决定项 | 精确候选范围与依赖 | 批准后仍须满足的验收 |
|---|---|---|
| P0／最小A1解冻：仅Begin `(nil,nil)` 后source/read终止 | `server/internal/push/opush_alert_worker.go`、`server/internal/push/alertattemptstorage/opush_worker_fault_test.go`（只phase2获批差异）、新 `server/internal/push/alertattemptstorage/opush_worker_source_read_termination_test.go`；Producer／Reserve／Attempt／PROJECTION／DROP-STORAGE均已集成，缺用户契约批准 | 用原lease／完整expected／新有效时刻调用现有DropAlertSourceRead，只missing/read正证据终止；Drop false沿旧恢复，error传播停止。真实COMMIT／SQL／IGNORE／取消故障回滚、attempt不加／adapter=0、终止不复活、无missing/read正证据的其他拒绝零写。额外clock计数准确，phase3旧合同保持；完整worker与scheduler定向普通／race、静态检查、固定SHA独审与准确集成。 |
| P0／02-03里程碑划界 | 原父已写先假adapter验框架，BE-10-03负责类型化生产插槽／SDK／凭据／静态装配／真实环境；待确认按此分工解释后续摘要，未改依赖或父状态 | 02仍需真实HTTP／SQLite＋fake的终止、调度恢复及完整组合；真实Provider与最终产品验收不豁免。不能借澄清启用平台或解除Worker冻结。 |
| P1／Bot API首次消息Alert入队scope | `server/cmd/relaynest/main.go`、新 `server/cmd/relaynest/alert_create_test.go`，确需分离故障验收时最多再新 `server/cmd/relaynest/alert_create_fault_test.go`；既有Sync首次回调／AlertProducer已完成，缺超出父 `internal/push/**` 的精确scope批准 | 同Tx先Sync成功再Alert，任意错误整消息／change／receipt／sync／alert回滚；真实TLS首次／幂等／过滤／SQL／IGNORE／COMMIT与旧sync安全、未就绪vendor拒绝回归及独审。`messages/create.go:157`排除Webhook，本候选只Bot hook；不改readiness=nil、不装worker／Provider或外发。 |

- 保留边界：A1未批准、更未批准Check false／DND补偿；Begin／Check仓储、四字段fake envelope、取消／error／panic后不后台cleanup、不Release／续租／立即重试等旧合同保持。mismatch永久终止无授权，继续no-op。全时段DND／queued观察、TOCTOU、Webhook生产接线及父完整组合仍未完成，不造新Worker／包装层绕过。
- B／Provider调查：已确认最小提示、六结果、accepted≠展示ACK、unknown不删注册／不跨通道补响、明确失效按原快照条件解绑和在途不可撤回原则；现Envelope仍fake-only，PushTarget／条件解绑能力不等于已接成生产秘密桥。尚缺生产request／原job目标解析、固定SDK/API及错误映射、配置项、凭据安全注入与轮换、初始化关闭／在途排空及失败恢复契约；项目账号／权限／目标机／出网及OPPO资格未提供或未核实，不声称其绝对不存在。BE-10-03仍依父、未偷开；真实Provider、手机及生产装配／发送NOT_RUN，本轮禁止启用真实发送。
- C／术语与历史：scheduler的7／28指7个顶层Test／28个含父子层级身份，不是比例或全服；Implementer普通／race实际跑，A01与I01各重跑普通，I01 race只同值核证复用。历史11／86限定 `^TestOPushAlertWorker` 家族，1／3为mixedscope顶层定向；旧阶段当时“最终完整家族race未重跑”的事实保留，不倒改旧stage。三叶各自未跑全套的历史亦保留；本轮当前完整结果另记如下。
- **本轮实际完整测试PASS**：Test Agent `/root/test_admission` 在固定上述HEAD、server tree `2fbb528954d08fc8ecc1415f4996b794c9455c29`、Go1.27.3及三件真实锁版embed执行 `go test -json -count=1 -p=1 ./...`，自然exit0／299.558秒；再执行 `go test -json -count=1 -p=1 -race -timeout=30m ./...`，自然exit0／3485.112秒、无DATA RACE。各19测试包、518顶层／2875身份PASS、0测试fail／skip；第20个主模块migrations包无测试，非测试跳过。race每包30分钟是根事前批准的显式命令预算，不冒充默认10分钟命令，不改断言／内部timeout／fixture。
- 当前完整结果实际覆盖最终Worker11／86、Scheduler7／28、Drop7／59；输入HEAD／server及CI／env／embed和normal2971／race2982／tool12／source237文件pre-post零漂移。因此**受测7ee3d7d产品的“当前完整server race未运行”限制已解除**；旧stage未跑事实仍保留。两个日志各有一个动态UUID测试名差异，初次身份集合全等的辅助汇总断言失败保留于 `aggregation-attempt01.json`；独立证据审查确认仅精确UUID位置归一化、无遗漏，不是测试失败、未改结果。本轮未新跑mod verify／vet／build／gofmt／Web重建／CI，旧静态证据不写成新跑；完整本地Go不等于真实Provider或生产生命周期通过。
- 独立证据审查A01：不同Auditor对固定受测HEAD／server tree、原始JSON、包／身份、自然退出、39项manifest及当前闭包核验PASS，无编号问题；Auditor未运行Go、不是代码候选审计。测试窗口已释放，无待集成代码，不需代码Integrator；Metadata本次仅写本任务文档。
- 调查证据：Planner `/tmp/relaynest-be10-resume-plan-20261116/PLAN.md`（SHA256 `ba03ee4ac4dbc85031a3de46962b873a454bb24f37427b7ce3eec599d940e3ae`）；独立契约 `/tmp/relaynest-be10-contract-review-20261116.md`（`daf6a6c3fa315c361a3eaa58bbe51871050d07dd3e087983142bcd7680db74ba`）；测试准入 `/tmp/relaynest-be10-test-admission-20261116-r01/C-admission.md`（`35039794e6b737f0911a3fda258a6640e9cda4396aeb1072d4481d0178542c82`）及 `admission-evidence.json`（`d651f0a0ad0366319a5c8ab16bdd8927462b6fb4faab99a571b274fc6bddaa04`）。
- 完整测试证据：`/tmp/relaynest-be10-full-tests-20261116-r01/FULL-VALIDATION.md`（SHA256 `0b3284ce3b75318b3a4b14cc087f32d6225a31cbe8b738bdbe09ca4c6a6df088`）、`handoff.json`（`8e2a5816abe679dac17e894fb3b7eac5e3f5d8ec1bd2e644c7a2db7bf0663fb7`）、`final-verification.json`（`18500e1731cca5a9428301c7043c9f8f0568cf3cf8e0c38c9ed8bd269d429d88`）和39项 `index.json`（`83e09268dab437e499870ad4ffa82ec72cc48cbf46157b477b2830691410f0c3`）；独立 `/tmp/relaynest-be10-full-test-evidence-audit-20261116/A01.md`（`193688ef61b4a33ffee9b1d85dcfe6f40d041889152d13a809c2a11c9b1e52cb`）及 `verification.json`（`4961bd734898d2eea7090a786ea116652b211829d468e3d1a436681643b80b81`）。原始普通／race日志hash与全部命令、身份见上述manifest，失败辅助汇总证据保留。
- 准确续接：以本次Metadata实际提交SHA恢复，先核HEAD／本节证据／三叶唯一归档和所有锁释放，再收取A1、02-03划界、Bot first-create scope三项精确决定；只有明确获批、依赖／测试／独审／路径锁全部满足才登记ready，一次一条受控流水线。无答复则本轮停于调查／验证／checkpoint，不强造第四叶，不把局部needs_user或外部blocked泛化整个Backend。受控文件／Index提交后应clean，仅既有 `.worktrees/`；不改main分支、不清树／push／恢复systemd／真实发送。

<a id="be10-checkpoint-20261116"></a>

#### 2026-11-16 Backend Orchestrator 上一轮历史checkpoint

- 三有限叶各经独立Implementer→不同Auditor A01 PASS→不同Integrator I01 PASS→Metadata归档，无Fixer：PROJECTION source `d7d9da60bebabf568486e354c90d89abae61bb74`→canonical `b0b71fdd24309bbdb28a8b8cc11efa36522fde22`；DROP-STORAGE source `351135b6603c473f7992acb59efc89fda6d65e13`→canonical `b02d1b9334d09f8832a5b53b3d1d13a1be360a69`；SCHEDULER source `b182c44c869dea8ca72fb931eb0f81fe463b403a`→canonical `67569e8c6be843f57d806be6807665a76072be99`。本次Metadata提交仅两任务文档，后续基线以实际回报SHA为准；父BE-10-02保持running，不重复任一已归档叶或旧WORKER-CORE A01／I01。
- 准确验证界限：PROJECTION定向policy普通／race各20／154、消费者各12／126；DROP新增普通／race各7／59、兼容各3／38；SCHEDULER普通／race各7／28，静态质量均按各归档stage实际执行／同值复用区分。三叶均未跑全套普通／全套race，旧WORKER历史最终普通11／86、修改前完整race11／86、最终定向race1／3 PASS及最终完整race未重跑分别保留，不称whole／CI。源码／各index／Go占用均释放，现有所有worktree保留，未push／systemd；0015永久占用、0016未分配，main保持 `01c74a776b0b76fcc6616f60ae637a5a53f18384`。
- Planner只读核查的生产缺口：main配置尚无scheduler interval／worker TTL／provider凭据，device readiness仍nil，首次消息仅EnqueueSyncTx；不得用fake／noop填空接main或把内部循环当生产就绪。真实adapter配置／权限／外部环境／资格尚未核实具备，FCM父依赖未满足、OPPO另缺平台资格，不能提前激活。调度core已done，生产生命周期、source/read终止接线、DND全时段、TOCTOU、真实发送和最终组合仍未完成。
- 局部待决定：旧worker Begin nil／Check false时补source/read或DND Drop会改变冻结合同，该路径needs_user／blocked；mismatch永久终止无明确授权，继续no-op。BE-04-02 CAS的reply_to／original_reply差异仍needs_user，不替用户决定。以上不代表整个Backend blocked。
- 下轮恢复：先核实际HEAD、上述三叶唯一归档与所有锁释放，避免重复；优先明确终止接线的精确合同决定，或只读核BE-08-01全局设置内部CAS能否合法拆分（整体仍依赖BE-03-03，尚未验证、不授写）。本轮因上下文负担保存准确checkpoint后停止，无已verified ready的第4叶，不新建完整流水线、定时续作或systemd自动恢复。

<a id="be-10-02-push-scheduler-core"></a>

#### BE-10-02-PUSH-SCHEDULER-CORE sync／opush内部串行周期调度

已完成有限叶：[完整范围／验收、source、不同A01 PASS及准确I01与未测限制](COMPLETED.md#g5-be10-push-scheduler-core)。canonical `67569e8c6be843f57d806be6807665a76072be99`；仅三新增文件，内部两个真实worker配fakeadapter串行周期、取消／重入／error／panic清理完成，不改旧worker或补Drop。普通／race各7／28 PASS，A01与I01分别新跑普通7／28，I01 race只核同值复用非重跑；全套普通／race及生产生命周期／真实平台未跑，WORKER-CORE最终完整race未重跑限制保持。父仍running，源码／index／Go已释放，0015占用、0016未分配。

<a id="be-10-02-alert-source-read-drop-storage"></a>

#### BE-10-02-ALERT-SOURCE-READ-DROP-STORAGE 明确源缺失／共享已读的独立持久终止

已完成有限叶：[完整范围／验收、source、不同A01 PASS及准确I01与失败／未测限制](COMPLETED.md#g5-be10-alert-source-read-drop-storage)。canonical `b02d1b9334d09f8832a5b53b3d1d13a1be360a69`，仅四授权路径；原租约／身份／expected／期限守卫下missing/read可永久终止，mismatch／unread零写，错误回滚。I01新普通7／59及质量PASS，race／兼容仅同值核证复用非重跑；本叶全套普通／race未跑，WORKER-CORE最终完整race未重跑边界保持。仅独立仓储，无Begin／Check／worker接线或全时段承诺，父仍running；0015永久占用、0016未分配，源码／index／Go已释放。

<a id="be-10-02-alert-source-read-projection"></a>

#### BE-10-02-ALERT-SOURCE-READ-PROJECTION alert源消息与共享已读的私有只读原因投影

已完成有限叶：[完整范围／验收、source、不同A01 PASS及准确I01与历史限制](COMPLETED.md#g5-be10-alert-source-read-projection)。canonical `b0b71fdd24309bbdb28a8b8cc11efa36522fde22`；仅三源码路径，冻结三原因／bool／DND顺序保持，不是永久drop授权。I01新普通20／154及质量PASS，policy race与消费者矩阵仅同值核证复用；本叶全套普通／race均未跑，WORKER-CORE最终完整race未重跑限制保留。0015永久占用、0016未分配，源码／index／Go锁释放；source/read永久终止、DND全时段捕获、调度／真实发送／TOCTOU与父组合仍未完成；独立[DROP-STORAGE](COMPLETED.md#g5-be10-alert-source-read-drop-storage)现已done，仍不代表实际调用链接线完成。

<a id="be10-next-after-attempt-r01"></a>

#### BE10-NEXT-AFTER-ATTEMPT-R01 下一有限后端叶规划

规划已结束，所选有限worker叶现已独审／准确集成完成；[正式执行包、规划交接及全部调度历史](COMPLETED.md#g5-be10-alert-opush-worker-core)随本叶归档，不另制造研究任务或重做已完成依赖。

<a id="be-10-02-alert-opush-worker-core"></a>

#### BE-10-02-ALERT-OPUSH-WORKER-CORE 完整opush alert内部单步假adapter编排

已完成有限fake-only叶：[完整规划／范围／接口／验收、source、不同A01 PASS与准确I01及全部历史限制](COMPLETED.md#g5-be10-alert-opush-worker-core)。准确canonical `bff95e13890a1d2759ba834b4672745a31ae7eb1`；四新增路径，生产117／测试748行，动态结果按stage精确复用，非最终whole／完整race新跑或CI。0015永久占用、0016未分配，本叶无DDL，产品／index／Go锁已释放。只内部真实仓储单步fake编排，不接main／HTTP／SDK／真实send／平台激活；原 Check 拒绝的到期恢复路径有 [A2](COMPLETED.md#g5-be10-a2-source-read-termination) 批准的有限终止例外。全时段 DND／source-read 终止、TOCTOU 与最终真实发送仍为父范围缺口，父BE-10-02／Android global未完成，CAS reply待决。

<a id="be10-next-r01"></a>

#### BE10-NEXT-R01 已完成OPUSH后的下一有限叶规划

已完成只读研究：[ALERT-ATTEMPT-RESULT-CONTRACT-R01 原范围、固定51ce28c适用核验、不同A01 PASS及授权更正链](COMPLETED.md#g5-be10-next-r01)。不是功能实现或动态PASS；后续有限实施按下列准入执行，不再重复派相同研究。原建议额外用户DDL确认已由正式补充更正：既有父行为持续授权足够，迁移号和实际写锁仍待根登记。

<a id="be-10-02-alert-opush-attempt-storage"></a>

#### BE-10-02-ALERT-OPUSH-ATTEMPT-STORAGE 完整opush alert内部持久尝试与结果

已完成有限内部持久叶：[完整范围／验收、源链、A01／F01／不同A02关闭编号、准确I01与全部历史限制](COMPLETED.md#g5-be10-alert-opush-attempt-storage)。准确canonical `784d6602817d5be08178522d74d2c163e1dcaec8`，A01-001 CLOSED；0015永久占用、0016未分配，产品／index／Go锁已释放。只完成原eligible完整opush alert的Begin／即时Check／六typed结果内部闭环，不完成worker／HTTP接线／真实send／资格激活、全时段DND／source-read终止、平台／Android global或父BE-10-02，CAS reply待决保持。

<a id="be-10-02-pending-read"></a>

#### BE-10-02-PENDING-READ 现有同步待办可信事务只读投影与水位归并

已完成有限legacy只读叶：[完整源链、不同A01及准确745d新组合I01、历史失败与范围限制](COMPLETED.md#g5-be10-pending-read)。仅可信Tx内legacy同步hint归并，输出有界、扫描未界定；不含完整snapshot／claim／策略／生产HTTP非零targets或发送，不完成父BE-10-02。未来JOB0011 mixed legacy＋sync＋alert兼容仍待准确I01实际验证。

<a id="be-10-02-job-storage"></a>

#### BE-10-02-JOB-STORAGE 兼容持久模型与原子内部租约预留

已完成有限兼容持久模型＋内部租约叶：[完整34b→74f→c145、A01需修／F01／不同A02关闭编号及准确0e98混合I01](COMPLETED.md#g5-be10-job-storage)。0011首次准确canonical集成并永久占用，旧SQL1～10不变、实施／集成锁已释放。内部预留非最终发送资格，不完成生产HTTP非零接线、策略／worker／平台或父BE-10-02；真实mixed legacy＋sync＋alert已按实际API组合验证。

<a id="be-10-02-sync-create-http"></a>

#### BE-10-02-SYNC-CREATE-HTTP 既有双入口首次创建事务生成完整sync待办

已完成有限生产者叶：[完整f2→35e、不同A01及准确cfa新组合I01、全部失败／复验与范围](COMPLETED.md#g5-be10-sync-create-http)。两入口真实TLS／注册HTTP首次创建同事务形成完整sync快照，幂等命中不补写；0012新并集定向／全服普通／十一包race／vet／build全PASS。仅此叶done，策略／租约发送前复核／worker／adapter／平台与父BE10-02仍未完成，无DDL／迁移号占用。

<a id="be-10-02-sync-lease-check"></a>

#### BE-10-02-SYNC-LEASE-CHECK 已预留完整sync租约的可信事务只读复核

已完成有限只读复核叶：[完整八节点源链、A01～A07／F1～F6闭环及准确含CAS组合I01](COMPLETED.md#g5-be10-sync-lease-check)。最终source `b13d82aa85ffe1c9c54fa8518f6d6460dbc359ed`，七源提交准确映射后候选 `4289bebb713bd22fd193dc9e32a93b3e8daf61a1`，I01最小21／97、全服386／1750、四包race155／564、新cmd定向race2／6及vet／build／格式全部PASS；196产品＋3真实embed／五份原overlay及联合夹具前后同值。只读Check不是最终发送资格，不领取／续租／扣attempt／发送，无DDL；DND／READ／源清理不擅作silent sync禁令。父BE10-02策略／worker／adapter／平台与Android global仍未完成，CAS完整HTTP／reply仍待用户决定；下一[ATTEMPT-RESULT](#be-10-02-sync-attempt-result)已done并准确集成，0013永久占用；本只读叶不占迁移号。Go及本叶产品锁已释放。

<a id="be-10-02-sync-attempt-result"></a>

#### BE-10-02-SYNC-ATTEMPT-RESULT 完整sync内部尝试与typed结果的有界重试持久闭环

已完成有限内部叶：[完整源链、原验收、A01两P2／F1／A02关闭及精确I01新跑与复用证据](COMPLETED.md#g5-be10-sync-attempt-result)。准确canonical产品`0e01b88aa7e93af899b7534208ff0e251f4a4760`，206输入与被审最终8ca同值；0013永久占用，SQL1～12保持，产品／Go锁释放。仅内部attempt／typed结果／有界重试，不含worker／alert／adapter／真实send／平台／Android或global，父BE-10-02仍未完成；历史FAIL与NOT_RUN边界见归档。

<a id="be-10-02-sync-postcommit-attempt-check"></a>

#### BE-10-02-SYNC-POSTCOMMIT-ATTEMPT-CHECK 已提交sync attempt的只读即时复核

已完成有限只读叶：[完整source、原验收、不同A01及精确I01新跑／复用与历史限制](COMPLETED.md#g5-be10-sync-postcommit-attempt-check)。单source c6f准确映射canonical `7efebf8ed3b8f0c42333aad1f4783ee98a1028a6`，210输入同值；I01新最小33／270 PASS，其余required与独立边界精确复用，非全CI。只读检查不代表最终发送资格／外发原子性，父worker／真实发送／平台与global未完成，0013永久占用，产品／Go锁释放。

<a id="be-10-02-sync-scoped-reserve"></a>

#### BE-10-02-SYNC-SCOPED-RESERVE 保持通用兼容的sync限定内部预留

已完成有限内部叶：[完整source／原验收、不同A01及精确I01新跑与复用／历史限制](COMPLETED.md#g5-be10-sync-scoped-reserve)。c201准确映射canonical `2cc95a5f0cee02a3c039dc4e0f50aa809d1b76b7`，211输入同值；I01新通用＋Sync22／56 PASS，其余required／A01边界精确复用，非完整CI。仅限定内部预留，不含worker／真实send／平台；父未完成，0013永久占用，产品／Go锁释放。

<a id="be-10-02-sync-worker-core"></a>

#### BE-10-02-SYNC-WORKER-CORE 假typed adapter驱动的有限sync Step闭环

已完成有限内部叶：[完整source／原验收、不同A01最终race独立证据与精确I01／补充限制](COMPLETED.md#g5-be10-sync-worker-core)。0d508准确映射canonical `6113767418f9299cf0c18464db0d094b67948314`，214＋mise＝215输入同值；I01新native10／79 PASS，其余required精确复用，A01最终15／87含完整5组8补充身份。旧普通prehash／历史环境记录限制保留，不伪称全CI。仅内部Step＋测试fake，父／真实send／平台／global未完，产品／Go锁释放，0013永久占用。

<a id="be-10-02-alert-policy-read"></a>

#### BE-10-02-ALERT-POLICY-READ 原alert快照的可信事务只读策略投影

已完成有限只读叶：[完整源链／原验收、不同A01及准确I01新跑／精确复用／历史限制](COMPLETED.md#g5-be10-alert-policy-read)。0a7801ec准确映射canonical `2e8897afb216db2278bf443c9a3c442025f955ba`，218输入同值；I01新min7／56 PASS，source完整push race75／439等及A01边界精确复用，旧whole／六包适用性单列，不冒新full／七race整体PASS。仅策略投影、不持久DND丢资格或最终dispatch，父未完，0013永久占用，产品／Go锁释放。

<a id="be-10-02-alert-policy-reason"></a>

#### BE-10-02-ALERT-POLICY-REASON 保持bool兼容的内部typed策略原因

已完成有限前置叶：[完整source／原验收、不同A01及准确I01新跑／精确复用／历史范围](COMPLETED.md#g5-be10-alert-policy-reason)。55e0890准确映射canonical `d4a7c0f07feb36d38dd58d38018e0120bd385a95`，219输入同值；I01新16／128 PASS，source／A01矩阵精确复用，full push NOT_RUN只精确引用历史未影响范围。typed原因非永久drop／跨Tx许可，父未完，产品／Go锁释放，0013永久占用。

<a id="be-10-02-alert-lease-check"></a>

#### BE-10-02-ALERT-LEASE-CHECK 已预留alert租约的可信事务只读复核

已完成有限只读叶：[完整共享抽取源链／原验收、不同A01及准确I01／原增强FAIL与范围限制](COMPLETED.md#g5-be10-alert-lease-check)。0c6fc4a3准确映射canonical `d08d39ec11ec1f07319e413bd0af3e186d49357a`；I01新native19／194与221输入同值，source228／audit230精确复用范围单列，旧812／97身份零遗漏，不冒原600s增强矩阵PASS。仅原alert lease当前性，不policy／最终send，父未完，产品／Go锁释放，0013永久占用。

<a id="be-10-02-alert-dnd-drop-storage"></a>

#### BE-10-02-ALERT-DND-DROP-STORAGE 已预留alert命中DND的不可逆内部终止

已完成有限持久叶：[完整原验收／8提交映射、A01～A05／F1～F7闭环及精确I01新跑／闭包复用／全部历史](COMPLETED.md#g5-be10-alert-dnd-drop-storage)。准确canonical `4abd54d64868c0143c109df6e054f758340c2f43`，I01新历史普通／race6／27、DND＋sync11／78及质量检查PASS，15包原生race闭包精确复用充分，不冒新whole／CI。0014已canonical永久占用，0013及SQL1～13保持；当时0015未分配，现已由attempt叶永久占用、0016未分配；产品／Go锁释放。仅实际预留DND alert不可逆终止，父BE10-02仍未完成，真实发送／平台／全局门槛不放行。

<a id="be-10-02-sync-enqueue-watermark-merge"></a>

#### BE-10-02-SYNC-ENQUEUE-WATERMARK-MERGE 同消息事务的sync水位归并

已完成有限归并叶：[完整源链／原验收、不同A01及精确I01新跑／闭包复用／全部历史](COMPLETED.md#g5-be10-sync-enqueue-watermark-merge)。单source1e104准确-x canonical `d52164e385b26b4500f33ee508cda6850f8c0382`，I01新历史各6／27、native21／114及质量PASS，16包闭包精确reuse覆盖456／2389，非新whole／CI。本叶SQL1～14不变，0014永久占用；当时0015未配，现已由attempt叶永久占用、0016未分配；产品／Go锁释放，父仍未完成。

<a id="be-10-02-alert-origin-enqueue-tx"></a>

#### BE-10-02-ALERT-ORIGIN-ENQUEUE-TX 首次消息事务的原始app alert资格生产

已完成有限生产叶：[完整源链／原验收、A01／F1／V01／A02编号关闭及精确I01新组合／历史复用与全部限制](COMPLETED.md#g5-be10-alert-origin-enqueue-tx)。准确 canonical `1d7bcf0c448e515c52c45ec559f88aa1d85009bb`，I01新普通／race各6／60及质量PASS，18包普通467／2534仅精确历史reuse；五native race历史缺18个race-tag事前hash及generated-overlay-testmain逐stage记录缺项等限制见归档，不冒新whole／CI。仅可信first-create事务内部资格生产，main／Webhook真实接线、平台发送、Android／global及父BE-10-02仍未完，CAS reply待决保持；本叶无新DDL，0014永久占用；当时0015未配，现已由attempt叶永久占用、0016未分配。A产品／Go锁已释放；下方OPUSH亦已完成准确组合并释放Go，后续窗口由根另授。

<a id="be-10-02-alert-opush-scoped-reserve"></a>

#### BE-10-02-ALERT-OPUSH-SCOPED-RESERVE 完整opush alert限定内部预留

已完成有限预留叶：[完整原范围／验收、源链、不同A01及准确I01组合与全部历史限制](COMPLETED.md#g5-be10-alert-opush-scoped-reserve)。source `11a150a475966b82ce88e04a0079fda7655a155c` 准确一次映射 canonical `53a71f52550115efdc8d39dc41e363178bcdb26a`，含既有Producer的新普通／race各joint3／3、scope16／37、OPUSH6／19及质量PASS；native闭包测试后确认为事前union子集，非事前枚举。旧whole／完整native race仅历史引用，不宣称含Producer完整闭包EXACT_MATCH或新whole／CI。父BE-10-02、最终发送／平台／Android global及CAS reply仍未完成；本reserve叶无DDL，0014永久占用；0015已由[attempt叶](COMPLETED.md#g5-be10-alert-opush-attempt-storage)canonical永久占用、0016未分配。实施／审计／集成写锁及Go窗口均释放给根，后续有限任务另行派发。

<a id="be10-preflight-a01"></a>

#### BE10-PREFLIGHT-A01 非零同步待办的真实会话期限预检

原CHANGES_REQUIRED及发现 **BE10-PREFLIGHT-A01-01** 已经F01、不同A02及准确I01闭环，编号关闭；[原四过期FAIL、harness失败、真实六例控制与完整关闭证据](COMPLETED.md#g5-be10-preflight-f01)保留。HTTP仍nil targets，无平台外发验收。

<a id="be10-preflight-f01"></a>

#### BE10-PREFLIGHT-F01 修复非零待办的会话期限单位

已完成有限修复叶：[完整源链、A02与准确20f新组合I01、编号关闭及范围限制](COMPLETED.md#g5-be10-preflight-f01)。root已准确集成，后包可消费修复；不完成生产HTTP非零接线、BE-10-02完整调度或平台发送。

<a id="be-10-03"></a>

### BE-10-03 推送适配父收口（FCM／OPPO）

- 2026-11-18 职责澄清已获批准。BE-10-03 负责生产发送插槽、厂商 SDK／API、凭据安全管理、配置生命周期、静态装配及真实平台环境验证。[BE-10-02](#be-10-02) 负责以真实 HTTP、SQLite 和 fake adapter 验证资格生成、终止、租约、重试、状态恢复及必要的端到端组合。原冻结契约、外部依赖和父验收门槛继续适用。02 的验收证据仅覆盖其本地组合，03 仍须按原门槛验证真实平台。真实发送、部署、生产生命周期及凭据接线仍冻结。

- 完成追加依赖（不改变上述开工依赖）：[BE-10-03-FCM](BACKEND.md#be-10-03-fcm)、[BE-10-03-OPPO](BACKEND.md#be-10-03-oppo)；基础准备可先进行，真实全范围收口必须满足。

- 证据与交接：尚无本步骤新增实施／独审／集成证据；已有历史或WIP见下文。派发时由调度登记 owner、固定基线、路径／锁、工作树／分支；回交实际检查及未测限制、实现／独审／精确集成 SHA。

- 旧ID：`P09-03`；类型：父收口，不整组派发；状态：未开始。
- 依赖：`BE-10-02`、[已完成基线 P02-04](COMPLETED.md#a2)。
- 允许范围：`server/internal/push/**`，及对应测试。
- 门槛：`G-FCM`、`G-GIT`；条件未实证不记通过。

同一旧卡保留两个可分别派发的有限分支，不能把FCM通过写成双adapter完成：先做类型化插槽/静态装配与FCM；OPPO为可选、外部条件未满足时blocked的独立分支，依 [ANDROID 的AND-06](ANDROID.md) 对P02-05现行鉴权/单推/错误表及实测证据，不阻框架/FCM。分支没有新合同或自动激活资格；父项只在两分支按适用发布范围分别有证据后收口。

框架/FCM锁SDK/API并安全加载凭据，核心不含厂商请求字段；adapter只收通用提示/必要元数据，不传业务消息模型，无正文/附件URL/秘密，不把服务端秘密装进APK。OPPO按已批准PUSH-D1文案及D2/D3边界，实施前核官方当前接口，不能编造外部结果。

输出区分平台受理、明确失效、暂态、限流、配置错、结果不确定；未知/格式/鉴权错误不无条件删注册。明确失效按发送快照条件解绑单通道，绝不删除会话/设备/新token；稳定提醒键重试，超时不跨通道补响，不承诺恰好一次。桩覆盖限流/鉴权/未知/已受理后超时/轮换迟到失败；FCM与OPPO分别记录版本、环境、真实证据，OPPO无环境明确blocked。

<a id="be-10-03-fcm"></a>

### BE-10-03-FCM 类型化插槽、静态装配与FCM适配

- 证据与交接：尚无本步骤新增实施／独审／集成证据；已有历史或WIP见下文。派发时由调度登记 owner、固定基线、路径／锁、工作树／分支；回交实际检查及未测限制、实现／独审／精确集成 SHA。

- 旧ID：`P09-03` 拆分叶；类型：有限 leaf；状态：未开始。
- 开工依赖：`BE-10-02`、[已完成基线 P02-04](COMPLETED.md#a2)。
- 门槛：`G-FCM`、`G-GIT`。

server/internal/push/**：T9.3类型化插槽/静态装配、FCM最小data载荷、安全凭据加载、错误分类；核心无厂商字段。限定框架+FCM，不等待OPPO资格。

外部条件：测试服务账号安全加载；SDK/API固定版本及真实环境证据。

验收：

- [ ] 无正文/URL/服务端秘密。
- [ ] 按明确无效响应与发送快照版本条件解绑对应通道，不删设备会话/新token；暂态/未知/鉴权错误不无条件删除。
- [ ] 桩覆盖限流、鉴权、未知、受理后超时、注册轮换迟到失败；真实provider版本/环境证据单列，必需未测blocked。
- [ ] 稳定提醒键重试，超时不跨通道补响，不保证恰好一次；独审最终实现SHA及精确集成。

检查：运行受影响 push 包普通／race、vet、gofmt 与真实 HTTP/SQLite 调度组合；固定SDK/API及实际 provider 环境分别记录，缺必须条件记 blocked／NOT_RUN。沿用父项完整验收及通道边界，不用桩代替真实厂商结果。

<a id="be-10-03-oppo"></a>

### BE-10-03-OPPO OPPO适配及独立平台验收

- 完成门槛角色：`G-OPPO` 须通过后父项／消费者才能收口。

- 证据与交接：尚无本步骤新增实施／独审／集成证据；已有历史或WIP见下文。派发时由调度登记 owner、固定基线、路径／锁、工作树／分支；回交实际检查及未测限制、实现／独审／精确集成 SHA。

- 旧ID：`P09-03` 拆分叶；类型：有限 leaf；状态：受阻（缺平台资格／权限与实测证据，只阻本分支）。
- 开工依赖：`BE-10-03-FCM`、`AND-06`。
- 门槛：`G-FCM`、`G-GIT`。

server/internal/push/**：基于已查证平台接口独立OPPO适配；PUSH-D1固定通用标题正文及D2/D3显式选择、未知结果不跨通道回退等边界。缺账号/审核只阻本分支，不要求现在开户，不编造接口/资格。

外部条件：P02-05现行鉴权/单推/错误表与实测证据；获准测试/正式权限（依本次目标）。

验收：

- [ ] 无正文/URL/服务端秘密。
- [ ] 按明确无效响应与发送快照版本条件解绑对应通道，不删设备会话/新token；暂态/未知/鉴权错误不无条件删除。
- [ ] 桩覆盖限流、鉴权、未知、受理后超时、注册轮换迟到失败；真实provider版本/环境证据单列，必需未测blocked。
- [ ] 稳定提醒键重试，超时不跨通道补响，不保证恰好一次；独审最终实现SHA及精确集成。

检查：运行受影响 push 包普通／race、vet、gofmt 与真实 HTTP/SQLite 调度组合；固定SDK/API及实际 provider 环境分别记录，缺必须条件记 blocked／NOT_RUN。沿用父项完整验收及通道边界，不用桩代替真实厂商结果。
