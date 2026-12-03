# Mozia 网关跟进 main：功能差异与决策台账

目标：尽可能使用 `main` 的能力和实现，同时保持 Mozia 已对客户、运营人员及其他服务作出的承诺。判断单位是“同一请求、同一配置、同一份存量数据，升级前后结果怎样”，不是保留了哪一边的文件。

**取舍原则（业务方确认，2026-11-20）**：升级时，`main` 的新能力只要能等价替代 Mozia 旧实现，就直接采用并淘汰重复实现，记录依据和验收条件，不逐项请示。保留的是客户能完成的操作、对外接口、实际价格和权限边界，不是旧页面、配置格式或适配器。只有替代会改变客户体验（含已有链接、在途任务、余额能否提交）、价格或权限时，才列为 `Q` 请业务方拍板。未知是否等价时先查代码、用例和配置，不把猜测当作冲突。

**网关用户权限通则（业务方确认，2026-11-24，Q22）**：“所有网关用户权限相关的都同意采用main”。凡 `main` 已定义的网关操作和数据可见性，直接采用其角色、凭据类型与范围、资源归属和字段可见性；即使比 Mozia 旧规则更宽或更窄，也只记录差异，不再逐项请示。以服务端实际授权为准，不以菜单是否显示为准。`main` 没有对应规则的 Mozia 专用能力不凭空放宽：Q09/Q10 的服务身份、可信 Host 与租户归属、资金凭据及钱包来源仍按各自决定。权限通则不改变客户价格或模型 API 回包（D27）。

**进度（2026-11-25）**：Q01 至 Q23 均已确认，D01 至 D38 均已完成源码与行为核对，当前已无待业务方拍板的 `Q` 项。Q03（统一任务超时）与 Q23（过期平台输入素材提交前拦截）已在本地工作树实施并通过定向测试，未合并或部署。Q09 的跨服务迁移由 [#39](https://github.com/MoziaVerse/mozia-api/issues/39) 跟踪，Q10 的 Mega 调用方尚未切换。Q17 赠送积分禁购套餐见 [#40](https://github.com/MoziaVerse/mozia-api/issues/40)；Q18 历史余额暂不处理，另见 [#41](https://github.com/MoziaVerse/mozia-api/issues/41)。Q19 按停机切换。整体进入独立集成分支合入 `upstream/main`（`185e1e51a`）及逐模块落地验收阶段。

**本轮收尾与实施（2026-11-25）**：业务方确认 Q23，已在工作树补齐平台输入素材预签名与有效期前置校验及定向回归测试；同时完成自带资金 Key 全链路隔离（D36）、构建／单前端嵌入／优雅停机与 H3 探针保留（D37）、`3a407cc9b..185e1e51a` 其余 6 个上游增量复核（D38），功能差异与冲突台账全部闭环。

## 1. 比较的是哪两份代码

| 角色 | 固定提交 | 依据 |
| --- | --- | --- |
| 最近共同祖先 | `12fc010060232e9cf03e947dace7dc521c61c1d9` | 2026-06-30；不是 Mozia 开始做定制的日期。部分更早的定制通过历史合并保留在 Mozia 一侧。 |
| 引入方 `main` | `3a407cc9b064fe79a4ffac4146b2690c465dc929` | 没有本地 `main` 分支；建账时 `origin/main` 与 `upstream/main` 同一提交。本轮复查本地跟踪引用：`origin/main` 未变，`upstream/main` 已到 `185e1e51a`，领先 9 个提交。这 9 个提交另作增量复核，不计入下列固定基线统计。 |
| 升级对象 `mozia` | `a026d0470aef33e1e4911c2c340abdb3302e6389` | 本地 `mozia` 与远端 `origin/mozia` 同一提交。 |

双方独有提交分别为 **706 / 322**（含合并提交，不等于功能数）。从共同祖先看，启用重命名检测后，`main` 变更 **3,252** 个文件，`mozia` 变更 **543** 个。三方合并预演报告 **172 个冲突路径**：内容冲突 123、修改/删除 37、文件位置 10、双方新增 2。前端占 74 个（旧 `classic` 14、旧 `default` 7、新 `web/src` 53），其余 98 个。**未报冲突不等于功能兼容**：例如面板登录凭据换了，某些调用方的文件本身不冲突。

复查方式（不切换分支、不改工作树；最后一条有冲突时返回 1，首行为树 ID，其后才是冲突路径）：

```sh
git merge-base --all a026d0470 3a407cc9b
git rev-list --left-right --count 3a407cc9b...a026d0470
git -c diff.renameLimit=5000 diff -M --shortstat 12fc01006 3a407cc9b
git -c diff.renameLimit=5000 diff -M --shortstat 12fc01006 a026d0470
git log --reverse --topo-order --oneline 12fc01006..3a407cc9b
git -c merge.renameLimit=5000 merge-tree --write-tree --name-only --no-messages a026d0470 3a407cc9b
```

## 2. 从最早的冲突开始：同一个 Seedance 请求会不会变价？

分叉后上游按拓扑正序的前两个提交 `c8491b41b`、`e514db20f` 都改了豆包：前者让分辨率与参考视频共同决定倍率，后者加入 4K 档位与请求参数。之后 `eb48396d5` 引入任务插件；在今天的 `main` 上，应核查 `plugins/tasks/doubao/plugin.js` 的 `videoInputRatio`、`extractUsage`，不是把六月的旧 Go 文件再移植一遍。

固定请求：官方豆包渠道，标准版 `doubao-seedance-2-0-260128`（不是 fast 版），走传统倍率路径，不使用 Mozia 显式任务定价。表中只列**适配器提供的倍率**，不是最终售价、实际扣款或供应商成本：

| 输出规格 | 有无参考视频 | `mozia` | `main` |
| --- | --- | ---: | ---: |
| 720p | 无 | 1 | 1 |
| 720p | 有 | 28/46 | 28/46 |
| 1080p | 无 | 1 | 51/46 |
| 1080p | 有 | 28/46 | 31/46 |
| 4K | 无 | 1（旧估算不区分分辨率） | 26/46 |

Mozia 证据：`relay/channel/task/doubao/adaptor.go` 的 `EstimateBilling` 和同目录 `constants.go`；`relay/relay_task.go` 先判断 `hasTaskBillingConfig`，显式规则与适配器估算是二选一。`relay/channel/task/mulerun/billing.go` 的时长、分辨率倍率是另一渠道的契约。旧适配器没有区分 4K 的估算，**不证明**旧部署已经能生成 4K。这里没有查询生产渠道配置或账单。

| 编号 / 状态 | 决策或建议 | 如何验收 |
| --- | --- | --- |
| D01 · 技术决定 | 接收上游豆包协议能力；保留 Mozia 显式任务定价的优先级。不把同名模型在豆包、Mulerun、Cool 三条渠道上的营业规则合并，也不在显式价格上再乘一次插件倍率。 | 用相同请求分别跑传统倍率、显式任务价、私有渠道三种情况；逐项核对用量、预扣、结算、退款。 |
| **Q01 · 已确认（2026-11-20）** | 业务方答复：“采用main分支的标准”。升级后新提交的官方豆包任务，凡走默认倍率，无论渠道是存量还是新增，均按 `main` 计算；不为存量保留旧倍率。已有显式任务价格仍按 D01 优先，本决定不追溯已结算账单。 | 用同一笔 1080p 无参考视频请求对算：存量和新增渠道的默认倍率均为 `51/46`；显式定价不叠乘。发布前核对预扣与结算差额；升级时已经提交但未结算的任务，单独验证其原计费上下文。 |

## 3. 第一轮已能确定的边界

| 编号 / 状态 | 两边的行为与决定 | 最小验收（尚未运行） |
| --- | --- | --- |
| D02 · 技术决定：渠道编号 | `main` 的 `constant/channel.go` 新增 Sub2API、New API、Task Plugin、vLLM、SGLang，编号 59–63；Mozia 在 `constant/channel_mozia.go` 单独注册 200–208。编号不重叠，两组都保留，**不改数据库里的渠道类型**。注册、协议分派和表单选项仍需逐个接回，不能只拼常量。 | 用已有 200–208 渠道记录验证加载、选路和适配器；同时验证 59–63 新建后可选且分派正确。 |
| D03 · 技术决定：认证与权限（按 Q22 修订） | 采用上游访问 JWT、刷新 Cookie 和可撤销会话（`controller/user.go:writeLoginResponse`、`middleware/auth.go:classifyDashboardCredential`），登录、刷新、退出和前端一起迁。标准网关操作完全按 `main` 授权，不再与旧 Mozia 权限取交集。仅对无主线对应的运营操作按 D10 保留人员授权并限制个人令牌范围。SSO 的 `sub`、Mega 与代理商服务凭据不是面板凭据。 | 标准管理路由按主线角色和 PAT 范围验收；Mozia 专用钱包只读运营员不能调额；撤销会话后不能刷新；租户管理仍校验 Host 与成员。旧会话按 Q07 一次性重登。 |
| D04 · 技术决定：视频入口 | `main:router/video-router.go` 已将共享 `/v1/video/generations` 接入插件选择；`/v1/videos` 等协议还有插件路由。采用上游共享分派，保留火山原生列表、按历史任务 ID 查询、下载 GET/HEAD 等对外能力，不重复注册路由。签发新链接按 Q04，不保留旧签发器用于新链接。 | 用升级前已成功且产物可用的任务 ID 查询、下载；旧链接按原期限、新链接按 Q04 验收。维护时按 Q19 结束的任务应查到失败，不应返回可下载产物或重复扣款。 |
| D05 · 技术决定：协议转换 | 上游已把共享 DTO/转换迁到独立 `relaykit`。Mozia 在 `docs/claude-protocol-backport-20260908.md` 已记录逐项回移，包括 Claude 工具索引、思考历史和 Responses 流式事件。以上游当前实现为起点，以两边的行为用例决定留下哪些补丁，不维护两套相同转换器，也不把历史记录当成本次验证结果。 | 核对多轮工具 ID/索引、显式 `false`/`0`、缓存用量、流式事件顺序，并验证 Mozia 的思考设置和公开模型名未丢失。 |

### Q02 · 已确认（2026-11-20）：只维护 main 前端

Mozia 的 `setting/system_setting/theme.go` 和 `common/constants.go` **默认值均为 `classic`**；这不是对线上实际主题的判断。`router/web-router.go` 按主题选静态文件。上游 `31d70fca3` 移除了 Classic；当前 `main.go` 只嵌入 `web/dist`。若直接取上游构建，保留旧主题配置并不能让 Classic 继续工作。

Mozia 相对基线改过 15 个 Classic 文件。已在 `web/default` 找到额度策略（两套界面调用同一个 `/api/mozia/quota-policy/`）、合并中途 system 消息开关、Claude 会话亲和、管理员请求体详情，以及隐藏 `category:` 内部标签的对应实现。**找到对应代码不等于新界面已经等价**，还要按角色逐项试用，包括渠道选择、原链接和设置保存。

业务方答复：“是，只维护main的前端。”升级版本只构建并提供 `main` 的 `web/` 前端。不保留 Classic 构建、主题切换或单独维护旧 `web/default`；历史配置即使仍为 `classic`，也应进入同一个新版控制台。停用的是旧界面，不是 Mozia 的业务功能：把仍需使用的操作迁入上游前端，标准网关能力按 Q22、专用业务按相应权限验收后再切换。验收至少覆盖写入额度策略、保存渠道设置、查看脱敏日志，以及旧入口能否到达新版对应页面。面板重新登录另见 Q07。

### 视频在途任务：升级不能把已受理的任务当作新订单

| 编号 / 状态 | 两边的行为与决定 | 最小验收（尚未运行） |
| --- | --- | --- |
| D06 · 技术决定：沿用原任务身份和价格 | 两边 `model/task.go:GetUpstreamTaskID` 都优先使用已保存的上游 ID，旧记录缺此字段时回退 `TaskID`。能由 `main` 插件正常接续的任务沿用原 ID；不能接续的按 Q19 在维护时收尾，不再为在途记录补历史平台适配器，也不重新提交。保留原计费快照（含 `TieredSnapshot`、显式单价、换算、附加费和倍率）；Q01 不改历史价格。 | 可接续的任务按原价结算；维护时结束的任务用原公开 ID 查到失败。重复处理或迟到终态不产生第二笔扣退。 |
| D07 · 技术决定：本地渠道读取故障不是上游返回 404 | 日常轮询读取渠道配置时，`main:service/task_polling.go:updateVideoTasks` 的 `CacheGetChannel` 错误分支批量写 `FAILURE`，未调用退款；Mozia 跳过本轮。保留这项不区分新旧任务的本地故障保护。Q19 讨论的是上游查询或维护窗口主动结束任务，不要求维护人员等待本地故障恢复。 | 验证临时本地读取故障不改变客户账单；维护时主动判失败则单独核对原预扣，不能把批量状态更新当作已退款。 |

**Q03 · 已确认并在工作树实施（2026-11-20）：采用 main 的统一超时，删除火山原生任务豁免。** 业务方答复：“根据main的来，删除我们的更改。”本项针对超时扫描：`common/init.go` 的默认值由 1,440 分钟改为 4,320 分钟（72 小时），`model/task.go:GetTimedOutUnfinishedTasks` 不再排除火山原生平台；显式 `TASK_TIMEOUT_MINUTES` 仍优先，0 仍禁用。没有删除火山原生接口，也没有改变收到供应商终态时的正常结算。

工作树验证：`go test ./service -run '^TestNativeVideoTerminalBillingIsAppliedOnce$' -count=1` 通过；71 小时的任务可正常结算或取消，73 小时未完成的任务超时退款，重复扫描和迟到的成功响应均不产生第二笔账。上线注意：扫描按原提交时间计算，**已在途**且超过配置阈值的火山原生任务也会被处理，供应商仍可能完成并收费。发布前应先盘点这些任务与实际环境变量。

历史数据另查：两边“不退款的旧任务”分界常量实际分别是 2025-02-22 和 2026-02-22 UTC（Mozia 的注释与数值不一致）。发布前只读盘点这段期间是否存在未结、已预扣任务；不能因采用新的默认超时就顺带取消其退款资格。

**D08 · 技术决定（未实施）：重试涨价先补预扣，不绕过 Mozia 的渠道和额度限制。** `main` 的 `55e2ae54d` 在再次向供应商提交前，复用原计费会话检查新金额，只补正差额；`mozia:relay/relay_task.go` 在已有计费会话时跳过该预扣。接入上游检查，同时保留 `service/channel_select.go` 的目标渠道限制和原钱包来源；补扣不足就不发第二次请求。验收：同一请求先预扣 100、重试需要 150 时最多再预扣 50；余额不足不触发供应商提交，最终失败按原来源退款，不产生两笔完整预扣。

### Q04 · 已确认（2026-11-20）：新视频下载链接使用 main，自部署 H3 走插件

- **新签发**：升级后既有视频业务新签发的网关免登录下载链接统一由 `main:service/task_artifact_access.go` 的 `BuildTaskArtifactContentURL` 生成，不保留 24 小时有效期，也不另写签发器。签名绑定公开任务 ID 和单个产物；任何持有链接的人都可下载仍可用的产物。无固定到期时间不代表网关承诺永久保存文件。
- **已签发**：旧链接继续按原签名和原到期时间验签，不延长、不提前作废。停止所有旧格式签发后，等最后一批旧链接到期再移除旧下载入口的验签兼容。不是把旧 `SignedVideoURLTTL` 改成无限长。供应商直接签发的 URL 不在此决策内。
- **自部署 H3**：通过 `main` 的任务插件接入。插件负责向 H3 提交、轮询、声明产物并提供取件方式；对客户返回网关生成的产物链接，不把工作节点地址或凭据交给客户端。固定的 `main` 提交中没有现成 H3 插件，需在插件宿主集成后对接；现有 207 的 JSON 与 208 的 VDN multipart 协议及历史任务归属分别验收，不因迁移而重提任务。
- **验收**：新链接在第 25 小时且文件仍可用时 GET/HEAD 成功；换任务或产物不能沿用同一签名；已丢弃结果不可取，底层文件不存在不能成功下载。旧链接在原截止时间后仍失效。对照 `main:router/task-router.go`、`controller/task.go:TaskArtifactContent` 及 `controller/plugin_protocol.go` 的网关产物 URL 注入。

### 模型定价：替换配置工具，单独核对会改账的规则

**D09 · 技术决定（待集成）：优先使用 main 的定价编辑器与任务计价表达式。** `main` 已有模型定价面板、任务价格矩阵和按插件/模型覆盖的规则。`pkg/billingexpr/expr.md` 的 Task Usage Expressions 说明，插件可声明计量字段，任务按 `u(...)` 取值；例如每秒价、按分辨率/参考视频分档的每百万 token 价，都可在字段齐全时用一条规则表达。使用主线编辑器和主线结算能力，不为保留 `mozia:pkg/taskbilling` 的配置格式而维护两套编辑器或双重收费。D01 保的是显式单价和优先级，不要求保留原引擎。

迁移验收以**同一配置、同一请求和同一份供应商用量**对算：覆盖按次、按秒（含小数时长与取整）、参考视频双单价、附加费、分组/用户倍率及已有在途快照；核对报价、预扣、最终账单、调价权限及对外价格 API。每类证明等价后即可替换，不需要再请示。渠道采购成本、官方展示价、代理商客户价和收益不是同一笔钱，不因主线支持“设置模型售价”而一并删除。

**Q05 · 已确认（2026-11-20，待集成）：豆包视频新任务按 main 的用量结算。** 业务方答复：“采用main”。升级后新提交、使用显式 token 单价的豆包视频任务采用 `main:plugins/tasks/doubao/plugin.js:extractUsageOnComplete`：成功响应中优先取有效正数 `completion_tokens`，否则回退至有效正数 `total_tokens`。不改已配置的单价、倍率，不重算历史账单。验收：同一响应 `total_tokens=10000`、`completion_tokens=8000`，新任务按 8,000 结算；输出 token 缺失或为 0 时按 10,000。升级前已提交的任务仍走原用量口径（总量优先）和原计费快照，不因在升级后完成而改价。此决定不包括提交时的预扣门槛。

**Q06 · 已确认（2026-11-20，待集成）：豆包视频新任务按 main 的插件估算用量预扣。** 业务方答复：“采用main”。升级后新提交、按显式 token 单价计费的豆包视频，使用 `main:plugins/tasks/doubao/plugin.js:extractUsage` 按时长、分辨率估算用量，再按配置价格预扣，不再固定按 250,000 token 预扣。不对已提交的在途任务重新预扣；最终扣费仍按 Q05 的实际用量。验收：同一单价和倍率下，标准版 Seedance 的 5 秒 720p 按 108,000 token 预扣，10 秒 1080p 按 486,000 token 预扣；余额足够可提交，不足时不创建供应商任务。

### Q07 · 已确认（2026-11-20，待集成）：旧网关控制台用户重新登录一次

业务方答复：“接受”。采用 `main:docs/authentication.md` 的升级行为：提前公告，升级后用户下次进入网关控制台时重新登录一次。Mozia 的 `controller/user.go:setupLogin` 原先保存 Gin `session`；新版签发访问令牌和 `new_api_refresh` Cookie，不建立旧 Cookie 换取新会话的兼容入口。验收：仅持旧 Cookie 无法访问受保护面板；重新登录后仍是原账户，角色不因重登改变，具体操作按 Q22 授权；新会话可刷新、可撤销。

本项只涉及网关控制台的浏览器会话，不要求轮换模型调用 API Key、改变其他应用的 SSO 登录态或重发服务端凭据。个人管理令牌（PAT）不是浏览器会话：上游另有新版首次启动后 30 天的旧 PAT 过渡期，其调用方和迁移应单独核对。

### Q08 · 已确认（2026-11-20，待集成）：旧个人管理令牌按 main 的期限退役

业务方答复：“接受，并采用main的规则”。新版首次启动时为整个实例记录退役日（`LegacyAccessTokenRetireAt`），不按用户登录时间计算，也不因重启顺延。旧 PAT 在 30 天过渡期内可用、可撤销、不可新发；到期后受保护的面板接口拒绝旧 PAT（401 `ACCESS_TOKEN_LEGACY_RETIRED`），不为 Root 或自动化脚本延长期限。上线前盘点调用方，在截止前完成新凭据切换。上游依据：`model/user_access_token.go`、`docs/authentication.md` 的升级注意事项。

Mozia 的 `middleware/root_auth.go`、`middleware/sso_auth.go` 的令牌路径直接调用旧 `ValidateAccessToken`；仅替换调用方的令牌字符串并不能让这里支持新版 PAT。集成时须盘点并适配仍走这些路径的服务端调用，保留 Root、授权范围及 SSO 目标身份校验。`middleware/reseller_service_auth.go` 使用的四类独立服务凭据和模型调用 API Key 不属于此次退役范围。验收：新凭据在旧令牌停用前即可完成必要操作、不能越权；到期后旧 PAT 被拒，重启不恢复。尚未核实哪些生产任务仍持有旧 PAT。

**D10 · 技术决定（待集成）：Mozia 专用管理路由复用 main 的 PAT 路由声明。** `router/api-router.go` 已区分钱包查询与调额、额度策略读写、任务限制读写、用户倍率读写；`router/supplier-router.go` 区分查看渠道与发布供应商路由。对没有主线对应的操作采用 `main:middleware/access_token_routes.go` 的 `DeclareAccessTokenPermissionRoute`，令牌范围复用已有权限，不另设宽泛的“管理”权限。专用操作保留原人员授权；未声明的操作不能由新版 PAT 调用。有主线对应的操作直接采用主线规则（Q22）。验收：专用路由的只读运营员 PAT 能读不能写；撤回人员权限后，原令牌也不能再读。

### Q09 · 已确认（2026-11-23，待集成及调用方迁移）：仅授权后端可以代用户操作

`main` 没有 Mozia 的 `/api/sso/*` 服务端接口，Q08 的 PAT 期限不能决定这里应信任谁。现行 `middleware/sso_auth.go` 接受 Root 面板会话或旧 Root PAT，验证调用方后以服务端提供的 OIDC `sub` 定位目标账户；`router/api-router.go` 中的 `/funded-token` 还要求独立资金凭据。

业务方答复：“同意 Q09。”目标状态为**只允许经过授权的后端服务持专用凭据调用**；个人 Root 会话、新旧 PAT 均不能直接代用户操作。保留服务端验证后的 OIDC `sub` 归属和资金操作的额外校验，不复用代理商凭据。主线合并不等于调用方已迁移，也不延长 Q08 的旧 PAT 期限。[合并后迁移清单](q09-sso-service-migration.md)已提交至 [MoziaVerse/mozia-api#39](https://github.com/MoziaVerse/mozia-api/issues/39)，生产切换并验收通过后才关闭工单。

### Root 管理接口：哪些可以跟 main，哪些有独立调用方？

**D11 · 技术决定（待集成）：共用的系统维护操作沿用 main 的 Root 角色和逐接口授权。** 两边的 `/api/performance`、`/api/system-task`、`/api/system-info` 都要求 Root；`main:middleware/access_token_routes.go` 对查询与维护分别声明 `ops:read`、`ops:write`。直接接入上游新操作，包括查询节点同步状态、清理失效节点和系统任务历史。日志清理沿用 `POST /api/system-task/log-cleanup`：Mozia 的 `web/default` 和 `main` 的 `web` 都已调它；仓内已知调用同步 `DELETE /api/log/` 的是 Classic。按 Q02 不移植 Classic 按钮和同步删除实现；上线前核对是否有仓外脚本，有则先迁移。验收：Root 的只读 PAT 能查询任务，不能发起清理；具有写范围的非 Root 仍不能清理；同一截止时间的清理任务可查询执行结果。

**D12 · 技术决定（待集成）：保留两份业务数据及其接口，不用 main 的普通供应商和模型目录顶替。** `mozia:model/vendor_filing.go` 按供应商保存备案主体、编号等字段；`model/openrouter_model_meta.go` 按模型保存上下文长度、模态、价格等对外展示元数据。`main` 的供应商/模型 CRUD 不能直接替代这两组接口的返回契约。迁移前后用同一条备案和同一个模型核对 Mega 的详情、元数据预填及公开 `GET /api/openrouter/models` 的响应；不把公开读取接口改成内部管理接口，也不把展示价格当成网关扣费规则。

| Mozia 的 Root 专用入口 | 查到的调用方和主线差异 | 集成边界 |
| --- | --- | --- |
| `/api/mozia/vendor-filing`、`/api/mozia/openrouter-model` | `mozia:router/api-router.go:SetMoziaManagerRouter` 都使用 `RootOnlyAuth`，接受 Root 会话或旧 Root PAT。Mega `bf5bfb008` 的 `apps/server/src/routes/mozia.ts` 对两组均有增删改查，另有元数据预填；`apps/server/src/lib/http.ts:moziaApiFetch` 使用配置的管理令牌，与调用代理商接口的 `moziaMegaServiceFetch` 不同。 | 有跨仓调用方，不能按“前端已改用 main”删除或直接切成仅登录会话。调用身份见 Q10。这里只核了源码，未核生产配置或流量。 |
| `/api/mozia/user-model-redirect`（含 `/targets`） | 同样使用 `RootOnlyAuth`，但已知调用方是网关控制台 `web/default/src/features/mozia-settings/api.ts`，不是上述两组 Mega 接口。 | 保留 Root 管理、存量规则和稳定规则 ID；不把修改条件路由的权限随 Q10 授予 Mega。自动化是否仍需 PAT，随供应商路由专题核实。 |
| `GET /api/authz/admins`、`PUT /api/authz/admins/:id` | Mozia 仅允许 Root 管理普通管理员的权限，写入只提交权限矩阵。`main` 的 `/api/authz` 只有目录，但 `controller/user.go:UpdateUser` 确实能改 `admin_permissions`：需要目标用户资料及绑定目标的额外安全验证，成功后通知节点同步权限。 | 不能把“上游无同名 URL”判成丢功能，也不能把旧页面的两字段请求直接交给通用用户更新。单独核对授权时的验证体验、普通管理员目标限制、其他资料不被修改及多节点撤权；Q10 不决定此项。 |

### Q10 · 已确认（2026-11-23，待集成及调用方迁移）：Mega 用独立服务凭据维护备案和模型元数据

业务方答复：“同意”。人工操作保留 Root 登录；Mega 后端使用专用服务凭据，只能读写供应商备案与 OpenRouter 模型元数据，不再依赖签发人的个人 Root PAT。保留 Mega 现有页面和网关接口；不复用或扩大代理商、SSO、资金凭据，不向浏览器发放凭据。区别于 Q09，这里是维护平台数据，不是代表用户操作。

**切换与验收**：先盘点这些接口的调用方，让网关支持专用凭据，再切换 Mega 的这两组请求；不替换 Mega 其他请求共用的管理令牌。最迟在 Q08 的旧 PAT 退役日前完成切换与验收。验证 Root 登录仍可人工操作，Mega 的读写、删除、预填仍可用；撤销专用凭据后不能再用，该凭据不能改条件路由、授予管理员权限或代用户操作。切换后新旧个人 PAT 均不能直接调用这两组管理接口；`main:middleware/auth.go:enforceAccessTokenRoute` 有旧 PAT 过渡分支，个人凭据路径须显式限制为已登录会话，不能只省略 PAT 路由声明。未实施，未并入 Q09 工单。

### Q11 · 已确认（2026-11-23，待集成）：Root 授予或撤销运营管理员权限时采用 main 的二次验证

例：Root 把一名运营员从“只能查钱包”改为“可以调额”。在 `mozia`，控制台调用 `PUT /api/authz/admins/:id`，登录后可直接保存；`controller/authz.go:UpdateManagedAdminPermissions` 只写该普通管理员的权限，不要求额外验证。`main` 的用户编辑器只在权限发生变化时附上权限矩阵；服务端 `controller/user.go:UpdateUser` 收到矩阵后，在写入前检查一次性证明（`admin.user.update`，绑定目标用户 ID）。仅查看权限无需这一步。

业务方答复：“同意”。授予和撤销权限都需要操作者再验证一次；不要求所有人另设一种新因子，验证方式跟随 `main:service/security_verification.go` 及该 Root 账户的可用方式。新版 Root PAT 也不能单凭令牌写入，须有 `user:write` 范围及自身的有效证明；旧 PAT 不支持这种证明。若兼容旧的写接口，同样执行验证，不保留免验证入口。

**验收（待实施）**：Root 查看权限不触发验证；修改时取消验证、证明属于另一名管理员或已用过，权限均不变；验证成功只改目标普通管理员的指定权限，不改余额、分组或其他资料。普通管理员不能给自己或同事授权；撤权后在另一节点确认原操作也被拒绝。此处仅对照源码和上游已有测试，未执行集成测试。

### D13 · 技术决定（待集成）：复用 main 的渠道约束，保留 Mozia 条件路由的硬限制

`main:dto/channel_constraints.go` 已能表达锁定渠道、合并同一渠道的重试限制；`service/channel_select.go:SelectChannelForRequest` 先处理锁定，再考虑会话亲和与普通候选。这替代了 Mozia 为传递锁定而借用令牌指定渠道标记的做法，但不能代替业务授权或供应商容量检查。

- **首次选择**：按 `mozia:middleware/distributor.go` 对原请求只匹配一次，保留原公开模型名、规则 ID 和目标；源模型和目标模型均须通过令牌及代理商授权，目标须在可用分组、模型、端点和插件候选内。沿用上游插件过滤，不把锁定本身当作授权。只改模型、不指定渠道的规则不引入渠道锁。
- **冲突与失败**：条件规则锁 A，而令牌指定 B 时，沿用 Mozia 的 403，不按 `main:ResolvedPin` 的优先级悄悄选一方。即使亲和记录偏好 B 或允许重试，也不能改投 B。目标禁用或不在可用分组时，保留原条件路由的不可用结果；没有 Mozia 条件锁的请求不因此失去上游的正常选路能力。
- **供应商准入**：`mozia:service/supplier_routing.go:SelectSupplierChannel` 将候选限于锁定渠道；保留容量和能力检查。以 A、B 两条可用渠道验收：若 A 所属资源池已满，不调用 B；若 A 绑定纯文本池，带视频的请求不能因锁定 A 获准。保留既有规则 ID，升级不重写客户配置，也不重放已送出的内容。

本轮在当前 Mozia 工作树运行 `go test ./router ./service -run '^(TestConditionalRoutingLocksChannelAndPreservesRequest|TestSupplierVideoAdmissionPreservesTextOnlyLimit)$' -count=1`，两项均通过，覆盖条件锁定、冲突拒绝及纯文本池拒绝视频。这是合并前的行为基线；未验证集成后的插件选路或真实资源池满载。

### Q12 · 已确认（2026-11-23，待集成）：存量和新模型 API Key 的基础模型授权覆盖 main 识别的变体

这里是**调用模型的 API Key**，不是 Q08–Q11 的面板 PAT。以未指定渠道的普通文本请求为例：同一把 Key 的白名单只有 `claude-3-7-sonnet`，请求 `claude-3-7-sonnet-thinking`。`mozia:middleware/distributor.go` 按 `FormatMatchingModelName` 查表，这一名称不折叠，因此拒绝。`main:middleware/distributor.go:TokenModelLimitAllows` 还查基础模型名，因此该请求及 `claude-3-7-sonnet@thinking:on` 均可通过 **Key 的这一层**。反过来，只列 `claude-3-7-sonnet-thinking` 的 Key 并不会自动获得基础模型。依据：`main:middleware/distributor_test.go:TestTokenModelLimitAllowsLegacyAliasAndModifierVariant`。

业务方答复：“同意”。存量和新 Key 统一按 `main` 匹配；只继承上游认可的模型别名、修饰形式，不按名称前缀放行任意模型。接受已有基础模型授权因此变宽；不扩展代理商授权、渠道能力、余额或配额，也不改变定价规则。验收分别覆盖基础名、只授权别名、未授权的不同模型，以及 Key 允许变体但代理商不允许时仍被拒绝。本轮未查生产 Key 白名单。

### D14 · 技术决定（待集成）：采用 main 的会话模式和重试记录，保留供应商准入及会话隔离

本项讨论**没有 D13 硬锁**的文本请求。会话亲和是后续请求偏好哪个渠道；供应商准入决定这个渠道当下能否接单。两者不能互相代替。

- **会话范围**：沿用 `main:service/request_policy.go:EffectiveSessionMode` 的 `off`（不读写绑定）、`prefer`（优先原渠道）和 `strict`（严格绑定）。保留 `mozia:service/channel_affinity.go` 支持的用户筛选、Claude 会话标识和按 API Key 隔离；已有规则不能因升级扩大适用人群，也不能把不同 Key 的同名会话合在一起。旧配置解释存在一项可见差异，见 Q13。
- **实际派发和写回**：沿用 `mozia:controller/relay.go:getChannel` 的供应商健康与容量检查；观察模式的推荐不代表实际调用。供应商管理的请求若预选 A、实际在 B 成功，只能将 B 作为本次成功渠道写回；失败或中断不能仅凭 HTTP 200 刷新绑定。复用 `main:service/request_policy.go:MarkRequestPolicySuccess` 的流式终态判断，`off` 始终不写。此决定不改变客户售价或供应商报价。
- **重试停止条件**：接入 `main:service/relay_error.go:DecideRelayRetry` 的决策记录，同时保留 `mozia:controller/relay.go:shouldRetry` 的约束。供应商规则的尝试次数已耗尽、请求已取消、响应已开始写出或错误明确不可重试，都不能因被归为“渠道错误”再派发。验收：首个供应商已经写出流式内容后断开，第二个供应商收到的请求数必须为零。

合并前验证：在 Mozia 工作树运行 `go test ./service ./controller -run '^(TestChannelAffinity_ClaudeSessionIsolationAndFallback|TestSupplierRetryBoundsPrecedeChannelErrorFastPath)$' -count=1`，两项通过。前者验证会话与 API Key 隔离，后者验证已输出、已取消或次数耗尽时不重试；它们不验证合并后的供应商准入，也不是 Q13 的端到端测试。

### Q13 · 已确认（2026-11-23，待集成）：旧的“不重试”规则严格按 main 处理失效会话绑定

固定场景：旧规则 `skip_retry_on_failure=true`，没有显式 `session_mode`；会话已绑定 A，下一次请求到达前 A 被停用，B 可用，没有令牌或条件规则指定渠道。`mozia:middleware/distributor.go:Distribute` 发现 A 不可用后继续选路，**本次请求就可能在 B 完成**。`main` 把该旧配置解释为 `strict`；`service/channel_select.go:SelectChannelForRequest` 命中失效绑定即返回 **503**（`strict_session_binding_unavailable`），本次不调用 B。这发生在向上游发送之前，并非 A 收到请求后的失败重试。

业务方答复：“严格按照main”。对上述存量规则直接使用 `main` 的 `strict` 语义，不保留同请求切换到 B 的兼容逻辑。按默认设置 `keep_on_channel_disabled=false`，此次会清除失效绑定；下一个独立请求可重新选路，不保证一定成功。显式配置为保留绑定时，不因这次失败清除。`prefer` 或未指定模式且 `skip_retry_on_failure=false` 时，本次仍可回退到合格渠道；首次没有绑定也不会仅因 `strict` 返回上述 503。验收分别检查返回状态、绑定是否保留及 B 实际收到的请求数。未盘点生产中命中这类规则的流量。

### D15 · 技术决定（待集成）：按 Key 的可用分组选路，区分客户价格与采购成本

- **候选分组**：复用 `main:service/group.go:GetRequestAutoGroups`。未自定义列表的旧 Key 继承全局 Auto 顺序；自定义列表按顺序、当前权限及数量上限筛选，撤权后筛空不能回退到全局列表。首次选路、亲和命中、D13 的条件锁和重试都使用同一份有效候选。升级前另查一种存量差异：`mozia:GetUserAutoGroup` 允许出现在全局 Auto 且用户有权但缺少基础倍率的组；`main:IsUserSelectableGroup` 会过滤。先盘点是否有这类配置，不擅自补价或删组；显式倍率 `0` 不等于未配置。
- **普通重试与供应商重试不是同一价格规则**：普通重试保留 `mozia:relay/helper/price.go:RefreshUserModelRatio` 按实际渠道计算的用户倍率；接入 `main` 的分阶表达式预扣时只应用一次最终倍率。供应商调度真正接管（非观察）时，`mozia:service/supplier_routing.go:InitSupplierRouting` 记录本次分组、冻结客户价格，候选仍限该组；内部换池或换渠道不改客户单价，采购成本按实际尝试及渠道报价快照另记。例：初始客户倍率 0.75，备选渠道有 0.25 的专属倍率，受管换渠道后仍是 0.75；普通重试则按实际命中的配置计算，不据此承诺客户最终用量不变。

合并前验证：Mozia 工作树的 `TestRefreshUserModelRatioUsesRetryChannelForFinalSettlement`、`TestSupplierRetryPreservesCustomerPrice` 和 `TestSupplierProcurementSummaryPermissionAndRetryCosts` 均通过。它们验证重试倍率、客户价格冻结和采购成本统计，不覆盖 Q14 的钱包补扣，也不代表集成验收已完成。

### Q14 · 已确认（2026-11-23，待集成）：保留 main 的普通文本跨组重试补扣，允许钱包欠费

仅讨论**已经建立普通钱包计费会话、按表达式计价的文本请求**。按 `main:service/tiered_settle.go:PrepareTieredBillingForSelectedGroup`，选到更贵的组会先用 `Reserve` 补差。上游测试 `TestPrepareTieredBillingForSelectedGroupTopUpArrearsAllowsNegativeBalance` 的例子：已预扣 50,000 额度，钱包还剩 20,000；新组需预扣 100,000。`main` 补扣 50,000，余额到 **−30,000**，允许继续；若最终实际消费 80,000，返还 20,000 后余额仍为 **−10,000**。这不是首次余额不足时也可下单；D08 异步任务的提交前补扣、图片、订阅、自带资金令牌及供应商冻结售价不在此问范围内。

业务方答复：“保留main”。采用上述 `main` 行为：对符合条件的请求补足预扣差额，普通钱包可变为负数，不因钱包余额不足阻止本次重试；最终仍按实际消费多退少补。不采用“余额不足即停发”的建议，不把这条规则扩展为新请求可赊账，也不放宽模型的资金来源限制。`mozia` 的普通文本重试现只刷新倍率和估算快照，带请求 ID 的钱包扣款还要求允许的来源余额足够，因此这项决定尚未落地。

### D16 · 技术决定（待集成）：欠费、退款和实付金额按原请求对账

`main:service/funding_source.go` 的普通钱包按总额扣退；`mozia:model/mozia_wallet.go` 的预扣记录保存请求 ID、允许来源、扣款顺序和各来源已用额度。退款按与原扣款相反的顺序退回；`GetMoziaWalletView` 按各来源求和，不是直接展示 `users.quota`。因此仅扣总余额会让客户看到的余额与实际可用额度不一致。

集成时保留来源快照。把同一请求中“已从余额扣除”和“尚未支付”的部分区分记录，保证钱包净额、未偿金额与流水能对平，不把欠款伪记成充值消费。按 Q14 的例子：起始有 70,000，预扣总额升到 100,000 后欠 30,000；若最终只用 80,000，就冲减欠款 20,000，仍欠 10,000。若请求完全失败、实际消费为零，则冲销全部 30,000 欠款，把实际扣过的 70,000 原路退回，而非发放 100,000 可用额度。两例均假设没有其他资金变动；重复处理同一退款不得多退。保留这些结果，不预定必须新建哪张表。

合并前验证：`go test ./model -run '^(TestMoziaWalletReservationUsesPaidOnlyPolicy|TestGetMoziaWalletConsumptionNetsRefundAgainstConsume)$' -count=1` 通过，覆盖仅付费额度可用时的扣退和部分退款后的净消费。这两项不覆盖负余额；上述欠费、全退及重复退款仍是集成验收项。

### Q15 · 已确认（2026-11-23，待集成）：原请求允许赠送额度时，后来到账的赠送额度自动抵欠

`main` 的普通钱包只有一个余额，入账会自然提高净余额；它不区分 Mozia 的赠送、充值和历史额度。Q14 决定了能不能欠，不等于决定以后哪一类额度能还。对原模型**仅允许付费额度**的请求，继续禁止用赠送额度抵欠；这沿用原权限，无需重新决定。

业务方答复：“同意”。以原请求的资金来源快照为准：对已经结算、且允许赠送额度的欠款，后来到账的赠送额度自动抵扣，不算作第二笔消费。例如仅有一笔 10,000 欠款，到账 6,000 赠送额度后，欠款剩 4,000，这 6,000 不再可花；若原请求仅允许付费额度，则欠款仍为 10,000，6,000 仍记在赠送来源，可用于允许该来源的模型。两种情况分别验收欠款和可用赠送余额，不能只比总额。

### D17 · 技术决定（待集成）：抵欠只还原请求的欠款，不重记消费或代理商收益

- **客户入账明细**：`mozia:model/mozia_wallet_history.go:GetMoziaWalletHistory` 展示赠送、充值等入账，不把预扣释放当作新入账。赠送 6,000 并全部抵欠时，只记一次赠送，让客户能区分到账 6,000、用于抵欠 6,000、可用赠送增加 0；不向客户返回内部备注或关联请求明细。
- **客户消费统计**：`model/mozia_wallet.go:GetMoziaWalletConsumption` 当前按来源和流水时间统计 `consume` 与 `refund` 的净额。后续清偿只更新原请求的未偿金额及资金来源归属，不再增加该请求的总消费，不把赠送额计入付费消费。跨月验收：上月已计入的用量不因本月抵欠再计一次；同一笔赠送重复通知也只抵一次。
- **代理商报表**：`model/reseller_usage.go:ListResellerUsage` 只汇总 `settled` 请求；`controller/reseller_usage.go:resellerUsageEarnings` 报告实际客户价与批发价的差额，不是已收现金或可提现余额。抵欠不创建第二笔请求结算，不重新取价，也不是退款。例：原请求客户价 80,000、批发价 60,000，随后赠送抵欠 6,000，报表仍为一笔请求、价差 20,000。真正全额退款时，按原请求移出汇总。

合并前在 Mozia 工作树运行 `go test ./model ./controller ./router -run '^(TestGetMoziaWalletConsumptionNetsRefundAgainstConsume|TestSSOMoziaWalletHistory|TestResellerSettlementLifecycleIsIdempotentAndFrozen|TestResellerUsageEarningsContract)$' -count=1`，四项通过。覆盖既有明细、净消费、结算幂等和收益口径；没有验证尚未实现的自动抵欠。

### D18 · 技术决定（待集成）：采用 main 的充值防重复入账，保留 Mozia 的付费来源

`main:model/topup.go:RechargeEpay` 将订单状态和钱包加额放在同一事务，付款前和实际入账时均检查额度上限；`main:model/redemption.go:Redeem` 仅让成功把兑换码从可用改为已用的事务加额。接入这些检查，保留 Mozia 对充值、兑换码记为 `paid` 的流水。同一事务内总余额和付费来源各增加一次，不连续执行两套加额。验收：同一订单重复回调或同一码并发兑换只入账一次；若入账失败，不能留下已完成的本地订单或已经核销的兑换码。

### Q16 · 已确认（2026-11-23，待集成）：普通网关管理员可按用户或按套餐重置用量

业务方答复：“根据main的来。”采用 `main:router/api-router.go` 的 `AdminAuth()`：管理员可重置指定用户在某套餐下的所有有效订阅，也可重置该套餐下所有用户的有效订阅。批量操作不要求 Root；两个新入口均不额外要求 Mozia 的 `GeneralAdminAccess`。使用新版 PAT 时还须具备 `billing:write`（`main:middleware/access_token_routes.go`）。Q16 当时只决定这两个重置入口；按后来确认的 Q22，其余主线已有的套餐管理入口也逐条采用主线授权，不叠加旧门槛。购套餐能用哪些钱仍由 Q17 决定。

验收：普通管理员能执行两种重置；非管理员即使 PAT 带 `billing:write` 也不能操作，管理员的新版 PAT 缺该 scope 同样不能操作。仅命中指定范围内 `status=active` 且 `end_time > 当前时间` 的订阅，其他用户（单用户操作时）、其他套餐、已到期或已取消的订阅均不变。保留 `main:controller/subscription.go` 的操作审计、重置订阅数、受影响用户数和各受影响用户的管理日志。

### D19 · 技术决定（待集成）：重置用量不续期，到期降组沿用 main

- **手动重置**：采用 `main:model/subscription.go:resetUserSubscriptionTx`。只将已用额度清零；按 `resolveAdvanceResetTime`，省略 `advance_reset_time` 默认按当前时间及套餐规则重算周期，显式 `false` 保留原重置时间。两种方式都不改总额度、订阅结束时间、用户分组或钱包。集成时复用 `main:model/subscription_reset_test.go` 的范围和周期用例，并核对钱包与分组不变。
- **自然到期**：两边 `ExpireDueSubscriptions` 的降组条件一致：仍有带升级组的有效订阅就保留当前组；否则按最近到期且有分组变更信息的订阅处理。显式降级组优先；未指定时，仅在当前组仍等于该订阅的升级组时恢复购买前分组，避免覆盖之后的人工调组。采用 `main` 在事务提交后按数据库现值刷新分组缓存的做法。验收覆盖两个订阅错开到期，以及未配置降级组时管理员中途改组。

### Q17 · 已确认（2026-11-24，待集成）：赠送积分不能用于购买套餐或补差

两边的 `POST /api/subscription/balance/pay` 都只在套餐允许余额购买且总余额足够时扣款（零价不扣）。`PurchaseSubscriptionWithBalance` 在同一事务内扣 `users.quota`、创建订阅并写成功订单。`main` 只有总余额，没有资金来源顺序；Mozia 也只扣总额，未同步扣 `gift/paid/legacy`。`syncMoziaLegacyBalanceForUserTx` 只补总额高于分项合计的正差，不会修复反方向的差额；因此购买后按来源展示的钱包可能仍显示购买前金额。这是源码发现，未核查存量账户。

业务方答复：“不能用赠送积分购买套餐。”针对升级后新发起的余额购套餐，赠送积分既不能全额支付，也不能与充值余额拼单。例：不含其他余额时，赠送 100，或充值 60 + 赠送 60，均不能买价值 80 的套餐；充值 100 + 赠送 60 则可购买，完成后充值剩 20、赠送仍为 60。原先建议的“赠送优先”不采用。此决定不影响已经购买的订阅、零价套餐、模型消费或 Q15 已确认的抵欠规则。

实施与验收由 [MoziaVerse/mozia-api#40](https://github.com/MoziaVerse/mozia-api/issues/40) 跟踪：保留 `main` 的价格换算校验和行锁，服务端检查可支付来源；总额、来源流水、订单和订阅同一事务成功或回滚，不允许 Q14 式透支。界面明确提示赠送积分不可支付套餐。历史差额先核对订单，不倒推重扣。建单不等于规则已上线。

### D20 · 技术决定（待集成）：订阅额度耗尽时按 main 回退，钱包仍按模型限制扣款

两边的 `service/billing_session.go:NewBillingSession` 和 `model/subscription.go:UserActiveSubscriptionsAllowWalletOverflow` 条件一致。采用 `main`：在“订阅优先”模式下，订阅额度不足且所有有效未到期订阅都允许钱包回退，才尝试钱包；任何一份有效订阅禁止回退就不扣钱包。“仅订阅”不会转扣钱包；没有有效订阅的“订阅优先”请求直接尝试钱包。这些都是模型调用，不是 Q17 的套餐购买。

回退到钱包只是更换支付方式，不改变模型可用的资金来源。保留 Mozia 的按来源预扣，不使用 `main` 仅按总余额跳过预扣的优化。例：订阅已耗尽且允许回退，客户只有赠送 100、请求需预扣 20；若模型仅收付费额度，请求应失败、赠送余额仍为 100。若模型允许赠送且其他授权均满足，则可按既有策略从赠送额度预扣。集成时还需验证：一份有效订阅禁止回退、另一份允许时，两种模型都不扣钱包。Mozia 的 `TestBillingRejectionLogsAndRollback`、`TestMoziaWalletReservationUsesPaidOnlyPolicy` 已通过；覆盖既有来源约束、失败回滚和钱包不足转用订阅，不代替上述反方向回退的集成验收。

### Q18 · 已决定延期（2026-11-24）：本轮不处理历史余额，单独跟踪是否退役

业务方说明目前几乎没有用户持有历史余额；这是业务判断，未查生产账。**本轮保持现状**：不新增 `legacy` 购套餐资格或限制，不清零、不迁移、不改历史账。Q17 明确禁止的是赠送积分；[#40](https://github.com/MoziaVerse/mozia-api/issues/40) 已移除“发布前确认历史余额资格”的验收条件。

未来是否退役由 [MoziaVerse/mozia-api#41](https://github.com/MoziaVerse/mozia-api/issues/41) 跟踪，尚未决定删除。届时再只读核对非零余额、未结算扣退及仍会读写该来源的路径；例如 `syncMoziaLegacyBalanceForUserTx` 仍可能把总额与分项的正差记为 `legacy`。即使某次盘点全为零，也不等于可以删除历史流水。

### D21 · 技术决定（按 Q19 修订，待集成）：保留 H3 新业务插件，不做在途迁移适配

`mozia:relay/relay_adaptor_mozia.go` 将 `207` 和 `208` 分别交给 H3 JSON 和 VDN multipart 适配器。两者**提交格式不同，查询格式相同**：`VDNTaskAdaptor` 复用 `TaskAdaptor.FetchTask` 和 `ParseTaskResult`，按原上游 ID 查询，`conditioning`、`waiting_decode` 等仍是进行中。`main:service/task_polling.go` 按已存的 `task.Platform` 选择插件；`main:relay/relay_adaptor.go:ResolveTaskPluginForPlatform` 的内置映射没有 `207`、`208`。只装新插件，不建立旧标识的对应关系，后台就找不到这些任务的查询适配器。

原拟为了这批在途记录新增旧平台映射，Q19 已取消该要求。不为存量任务单设轮询器、改写平台或补造插件状态。Q04 的新业务仍需接通两种提交格式、H3 进行中状态和网关取件；D02 保留渠道配置编号与此不冲突。先前四项 Mozia 测试只验证旧渠道注册及状态解析，不代表新插件已经可用。

### Q19 · 已确认（2026-11-24，待集成）：停机切换，新旧任务统一按 main 判定失败

业务方答复：“全都根据main的来，更新时我会停机维护，或者直接判断失败。”不再为升级前提交的 H3 或其他私有视频保留旧等待规则。凡进入 `main` 单任务轮询的记录，不分提交时间：上游 HTTP `404`/`410` 立即判失败；网络错误、`429`、`5xx` 等连续达到 `TASK_POLL_MAX_FAILURES` 时判失败（默认 20 次，非正值禁用次数上限；有效的进行中状态清零）。`TASK_TIMEOUT_MINUTES` 仍按 Q03 独立生效，默认 72 小时，并非必须等满 72 小时才允许失败。

**维护做法**：停接新任务，让能完成的自然收尾；切换时仍未完成且不能直接接续的，可按失败结束，不重提、不重新预扣，也不保证交付随后才生成的结果。`main` 找不到适配器时只返回错误，不会自动替维护人员完成这一步。收尾只针对仍未终结的原记录，保留公开 ID 和失败原因，按原计费记录核对应退预扣，只退一次；已成功或已结算记录不动，Q04 已签链接仍按原期限取件。验收以“客户能查到终态、账款可核对、再跑不重复扣退”为准，不以新旧网关并行轮询为前提。

### D22 · 技术决定（待集成）：私有渠道复用主线轮询和下载，只适配供应商协议

以下是升级后**新提交任务**仍需要的能力，不是要恢复一套旧轮询系统。按固定提交核对 `mozia:relay/channel/` 的适配器和 `main:plugins/tasks/sora/plugin.js`，即使客户都用同一个视频入口，上游的查询路径、成功状态和取件方式也不一定相同：

| 渠道 | 插件必须保留的差异 |
| --- | --- |
| 200 / 205 · GlobalAiOpc | 普通渠道查 `/v1/result/{id}`，Model Center 查 `/v2/model-center/tasks/{id}`；成功还要能取到结果地址。 |
| 201 · Mulerun；202 · Cool | Mulerun 用提交时的动作选择查询端点，结果可能是视频、图片或音频；Cool 查 `/v1/cool/task/{id}`，从 `result.url` 取件。不能一律按 Sora 的视频结果解析。 |
| 203 / 204 · Seedance；206 · ArtsAPI | 203 和 206 查 `/v1/video/generations/{id}`，204 查 `/v1/videos/{id}`；206 还返回结算用量。203/204 优先使用供应商返回的直链，无直链时才到原渠道的对应路径取 `/content`。 |

统一采用 `main:controller/task.go:TaskArtifactContent` 的 GET/HEAD 入口和 Q04 的签名。供应商直链不附渠道凭据；需要鉴权的文件由插件在原渠道取件。主线给无插件执行记录的旧视频使用已存结果地址、不带凭据，不能据此认定旧记录里只有网关代理地址的文件也能取到；这类**已成功**的样本仍按 Q04 验证，不纳入维护判失败名单。五项 Mozia 定向测试通过，覆盖两类 GlobalAiOpc 查询、Mulerun 首个结果、ArtsAPI 用量和旧下载地址选择；未验证集成后的插件或生产数据。

### D23 · 技术决定（待集成）：Claude 与 Responses 的共用转换采用 main

`mozia:relay/channel/claude/adaptor.go` 先把 Responses 请求转成 Chat，再转 Claude。改用 `main` 的 `service.ConvertRequest` 和 RelayKit 注册的 Responses → Claude 请求转换；流式响应复用 `ClaudeResponsesStreamHandler` 和主线的转换状态，不保留 Mozia 的第二套转换器。以下结论来自固定提交的离线验证，而非沿用 9 月回移文档的结论：

- **工具调用**：先有思考和文本，再有两个工具时，Claude 内容块 `2/3` 在 Chat 中应是工具 `0/1`。在 `main` 中倒序送入两个工具的参数片段，得到 `1/0`，没有串到另一工具。Responses 的参数聚合、推理摘要生命周期也有主线用例。重试时索引从零开始仍作为集成验收项。
- **显式参数**：在普通、未启用思考的 Responses → Claude 测例里，`stream:false`、`top_p:0` 均保留，`parallel_tool_calls:false` 映射为 `disable_parallel_tool_use:true`。两个函数工具分别传 `strict:false` 与 `strict:true`，均抵达最终 Claude 请求。这里必须核对完整 `ConvertRequest` 输出：`request_registry.go:executeRequestSteps` 在转换后会重新挂上工具定义，单读中间转换函数会误判。两边的 Chat/Responses DTO 零值往返测试亦通过；不据此推断所有模型都接受所有零值参数。

### D24 · 技术决定（待集成）：在主线转换器上保留三项现有流式契约

| 客户可观察的行为 | 固定 main 与 Mozia 的实测差异 | 集成验收 |
| --- | --- | --- |
| SDK 能按顺序组装文本 | `main` 的 Claude → Responses 样本有 `response.output_text.delta`，却没有 `response.content_part.added` / `.done`。Mozia 的 `TestClaudeBackportStreamLifecycle` 验证先声明文本块再写入增量。 | 在主线共用输出器补齐文本块的开始和结束，各一次；不重复创建主线已有的推理摘要块。 |
| 签名不是模型生成的文本 | `signature_delta` 在 `main` 的 Claude → Chat 流中贡献一个换行，Mozia 不输出该增量。两者都不应把签名原文当作推理。 | 原生 Claude Messages 保留原签名事件；转 Chat/Responses 时不凭签名多出一个字符。 |
| 断流不能报成功 | 对已收到 `message_delta.stop_reason=end_turn`、却在 `message_stop` 前 EOF 的样本，`main` 的 Responses 处理器发出 `response.completed`；Mozia 返回错误、不发完成事件。 | 保留实际收到 `message_stop` 的检查；缺失时不向 SDK 宣称成功，正常结束时只发一次完成事件。此项只定客户端终态，不替 Q20 决定收费。 |

验证范围：两边的定向 Go 测试、固定 `main` 快照的 RelayKit 流式样例及内存 HTTP/SSE 对照；未调用生产服务或收费模型，未做新版本 SDK 或钱包端到端验收。

### Q20 · 已确认（2026-11-24，待集成）：Claude 已输出内容后明确报错，按 main 结算已报告用量

仅讨论**普通按 token 计价的文本请求**：客户端使用流式 `/v1/responses`，上游为 Claude Messages。给两版适配器送入同一段 HTTP 200 流：`message_start` 报告 **12 个输入、1 个输出 token**，随即送出一段文本，最后收到上游 `error`（服务繁忙），没有 `message_stop`。

- **Mozia**：适配器返回错误、不返回结算用量。该次不进入 `relay/responses_handler.go` 的文本结算；若整次请求最终失败，`controller/relay.go` 走原预扣退款路径。
- **main**：`ClaudeResponsesStreamHandler` 成功写出 `response.failed`，不发 `response.completed`，但将已报告的 **12 输入、1 输出**作为用量返回。`ConsumeResponsesQuota` 随后走正常文本结算。这不是“按 13 个同价 token 扣费”：输入和输出分别按原价计算。上述适配器结果已实测，结算和退款调用链已核对源码，未实际扣钱包。

**决定：采用 `main`。** 客户端收到 `response.failed`，不发 `response.completed`；只对上游已报告的输入、输出分别按原价结算一次。多预扣的差额按原资金来源退回，不另收失败费，不追溯历史账单。验收同时看客户端终态、来源流水和代理商结算，不能把 `response.failed` 单独当作全退或重复收费的依据。不把本决定套用到未发上游、无可核实用量、仅有 EOF、客户端断线、固定按次或异步视频；D24 的流式终态要求不变。

### D25 · 技术决定（待集成）：OpenAI 客户端显示总输入，网关按供应商分项结算

采用 `main` RelayKit 的转换及 `service/billing_usage.go:effectiveBillingUsage`：有可用的供应商计费用量快照时，倍率和表达式结算均用它；没有快照才用适配器返回的用量。不要把转换后给 OpenAI 客户端看的总输入再当成纯文本输入。Mozia 的代理商结算也应沿用同一份计费用量、原零售与批发倍率，不另按客户端的数字再算一次；此项尚待集成验收。

- **同一个 Claude 响应**：普通输入 1,000，缓存读取 2,000，写入 1,000（5 分钟 400、1 小时 600），输出 100。两版的 Chat `prompt_tokens` 和 Responses `input_tokens` 均为 **4,000**，`total_tokens` 为 **4,100**。普通倍率或分项齐全的示例价格均实扣 **3,300** 额度。`main` 的 Chat 回包还把写入总数放到 `prompt_tokens_details.cache_write_tokens`；原有 `cached_creation_tokens` 仍在，两个字段是同一笔写入。
- **时长按供应商区分**：Claude 原生写入区分 5 分钟与 1 小时，不套用 12 小时价。`main` 另支持 OpenAI 用量中的 30 分钟 / 12 小时写入；其专用测试在倍率和未单列 `cc12h` 的表达式下算出相同费用。这里只确认能力与适用协议，不据此改写存量模型的价格配置。

### Q21 · 已确认（2026-11-24，待集成）：升级后新请求的 Claude 缓存统一按 main 计费

同一份价格配置、同一供应商用量分别走两版 `ClaudeHandler` → `PostTextConsumeQuota`。以下是**测试账户的实际额度差额**，不是 token 数或线上报价。样本使用 D25 的用量，除非行内另有说明；分组倍率 1、无代理商和工具附加费、每计价单位 500,000 额度。分项表达式的每百万 token 单价为：输入 2、输出 8、读取 0.2、5 分钟写 2.5、1 小时写 4。

| 场景 | `mozia` 实扣 | `main` 实扣 | 差异原因 |
| --- | ---: | ---: | --- |
| 表达式只写了输入和输出，没写缓存项 | 1,400 | 4,760 | 旧版未把缓存加回输入；主线把读取和短写入按输入价计，未单列的 1 小时写入按短写入价的 1.6 倍，短写入也未单列时以输入价为基准。实际输入仍为 4,000，不是给客户端多报 token。 |
| 缓存三项都**显式定为零价** | 1,400 | 1,400 | `cr * 0 + cc * 0 + cc1h * 0` 与省略三项不同；两版都只收普通输入和输出。 |
| 写入总数 1,000，只标出 600 为 1 小时；表达式已分项定价 | 2,800 | 3,300 | 主线把未标明时长的 400 按 5 分钟写入；旧版的表达式没算这 400。 |
| 同上，再设实际输入满 3,900 就进入双倍价档 | 2,800 | 6,600 | 旧版 `len` 为 3,600；主线按实际数量计为 4,000，达到配置的门槛。1.6 是计价权重，不加入 `len`。 |
| 普通倍率，无普通输入或输出，只上报 2,000 缓存读取 | 0 | 200 | 主线按已报告的读取收费，不因普通 token 为零而免单。对照：没有任何用量、也无附加费时，两版均为 0。 |

**决定：采用 `main`，包括使用既有价格配置的升级后新请求，不追溯历史账单。** 显式费率（含零价）继续生效；不把“没写缓存项”视为“缓存免费”。上游未标明时长的写入余量按 5 分钟归类，实际数量用于 `len` 分档；仅有已报告缓存用量也按配置计费。Q20 对失败响应的适用范围不变。上线前盘点实际启用的 Claude 表达式，特别是省略缓存项或依赖 `len` 分档的模型。

验证：两个固定提交的临时副本各通过 **9 个非流式样例**，逐例断言内存 HTTP 回包、SQLite 中恰好一笔消费日志以及测试账户余额差额；另跑了主线用量快照、未分时长写入、长效写入和流式快照定向测试。未读取生产配置、未调用外部模型；未验收实际预扣退款、代理商对账或全量测试。

### D26 · 技术决定（待集成）：用 main 的工具转换，补齐 DeepSeek / Kimi 多轮对话

对两个固定提交的 OpenAI 兼容渠道调用 `Adaptor.ConvertClaudeRequest`，检查最终发给上游的 JSON。测试四个公开名：DeepSeek V4 Flash、Pro，Kimi K3，以及渠道映射到同一个 `kimi-k3` 的 `moonshotai/kimi-k3-new`。每个名字分别测试 `adaptive` 加 `medium` 和只给 `disabled`。同一轮含两段已返回的思考文本、一段带缓存提示的说明、一次工具调用和对应结果。

| 核对项 | 两版的实际行为 | 合并决定 |
| --- | --- | --- |
| 工具调用与结果 | 两版均保留工具 ID、参数和对应的结果，禁用并行正确转为 `parallel_tool_calls:false`。主线另有通过的图片工具结果、并行结果保持相邻的测试；两边的 Kimi 消息级 `tools` 用例均通过。 | 直接用主线转换，不为工具定义、结果或动态工具消息保留第二份实现。 |
| 下一轮会收到什么 | Mozia 按顺序连接两段思考为 `reasoning_content`，将这几个目标模型的纯文本助理说明作为字符串发送；主线缺少 `reasoning_content`，说明以内容块数组发送。工具成功关联，并不证明历史完整。 | 在主线转换路径保留上述目标的回放契约。只传请求里实际带回的思考文本；不补造缺失思考，不把签名变成文本，不为拼字符串丢掉真实图像或工具结果。 |
| 本轮思考设置 | `adaptive + medium`：主线发 `reasoning_effort:medium`，不发 `thinking`；Mozia 对 DeepSeek 发 `thinking.type:enabled`、对 Kimi 不发，两者 effort 均为 `high`。只给 `disabled`：主线发 effort `none`；Mozia 对 DeepSeek 显式关闭、不发 effort，对 Kimi 两项都不发。 | 在已适配的目标模型出口保留其字段和力度映射，不改其他模型的默认设置。不把主线 DeepSeek 原生渠道支持模型名后缀等同于这个 OpenAI 兼容渠道的请求体已等价。 |

依据：`mozia:service/convert.go`、`relay/channel/openai/claude_compat_test.go`；`main:relay/channel/openai/adaptor.go`、`relaykit/relayconvert/internal/claude_messages/to_oai_chat_req.go`。集成验收要从首轮响应组装下一轮工具结果，再核对真实发送的请求；本轮做了两版离线对照，没有调用供应商，也不据此断言某家线上一定会拒绝哪种字段。

### D27 · 技术决定（待集成）：API 回包保留公开模型名，主线诊断保留上游原值

固定样例中，客户请求 `public/chat`，渠道映射到 `fixture-mapped`，上游响应声明 `fixture-returned`。在普通 Chat 回包和含文本增量的 SSE 回包中，Mozia 的协议 `model` 都是 `public/chat`，主线返回 `fixture-returned`。两版都原样保留正文中的同名字符串，使用量也一致。

保留 `mozia:middleware/distributor.go` 在重定向与映射前记下的公开名；`main:relay/common/response_model.go:ObserveResponseModel` 仍在改写前采集真实返回名，供排障使用，不参与计价、授权或下次选路。仅在写给客户端时改已有的协议元数据（包括嵌套的 `message.model`、`response.model` 等），不改文本、工具参数或用户自定义元数据，也不为没有模型字段的事件补字段。Mozia 的跨重试保留公开名、JSON 路径和流式输出测试，以及主线的转换前采集、重试重置和不采集合成模型名测试均通过；合并后须用同一请求同时断言回包与诊断。

### Q22 · 已确认（2026-11-24，待集成）：本人及模型 Key 的用量日志按 main 显示模型名

使用 D27 的三个虚构名字，走 `GenerateTextOtherInfo` → `RecordConsumeLog`，再从 SQLite 分别通过 `GetUserLogs`、`GetLogByTokenId` 读取同一笔日志。两版的日志主模型都为 `public/chat`，区别在于日志详情：

- **Mozia**：映射名在 `admin_info` 中，账户本人和该模型 Key 的日志都不返回它，也没有实际返回名。**main**：映射名和实际返回名均出现在这两种用户可见的日志里，字段是 `upstream_model_name`、`response_model`。这是后端数据的区别，不是控制台是否展示列的区别。
- **决定：采用 `main`，不采纳“仅管理员可见”的建议。** 当主线实际记录了这两个字段，账户本人可在自己的日志（含获准的个人导出）中看到它们；模型 API Key 只能看到该 Key 的日志。看见名字不等于获准读取他人日志、请求体、渠道配置或采购价。历史记录按其原存储层级展示，不为缺失的名字补写历史；D27 的模型 API 回包仍只显示客户请求的公开名。
- **验收**：比较同一笔请求的模型 API 回包、本人日志、Key 日志及本人导出；应既能看到主线公开的诊断字段，又不能借此看到其他账户或 Key 的记录。前一轮 SQLite 实测覆盖两种日志查询；导出和历史字段另见 D28–D29。

### D28 · 技术决定（待集成）：用量日志列表和导出使用 main 的角色与字段规则

| 入口 | 谁可以读 | 返回什么 |
| --- | --- | --- |
| `/api/log/self`、`/api/log/self/export` | 本人会话，或有 `usage:read` 的新版个人管理令牌（PAT） | 只按认证账户查。即使 Root 使用本人的入口，也只返回个人可见字段。Q22 两个模型字段及主线公开的 `stream_status` 有记录就返回；`admin_info`、`audit_info`、`root_info` 不返回。 |
| `/api/log/token` | 模型 API Key（`TokenAuthReadOnly`），不是面板 PAT | 只查该 Key 的最近日志，使用与本人相同的字段规则；不因此取得导出或查询同账户其他 Key 的权利。 |
| `/api/log/`、`/api/log/export` | 管理员或 Root；新版 PAT 另需 `log:read` | 可查全站。普通管理员可见 `admin_info`、`audit_info`，不能见 `root_info`；Root 管理视图可见三者。标准入口不再叠加 Mozia 的 `GeneralAdminAccess`。独有的请求体字段另见 D29。 |

普通用户个人导出默认开启（`log_setting.user_export_enabled`）；关闭后管理员仍能导出，管理员走个人入口仍只见本人。普通用户查个人日志、所有角色导出，每次查询的**时间跨度**默认最多 365 天（`log_setting.max_range_days`），不是自动删除 365 天前的记录。默认不填起点时从所查终点向前取窗口。导出逐行返回 NDJSON，同一账户一次一个导出；无 Redis 时锁仅在本进程内有效。

依据：`main:router/api-router.go`、`middleware/access_token_routes.go`、`controller/log.go`、`model/log.go:StreamUserLogs/StreamAllLogs`、`setting/operation_setting/log_setting.go`。**已验证**：主线临时副本用两名虚构用户写入 SQLite；经实际模型名采集和日志构造后，普通用户和 Root 的个人导出均只含本人记录及 Q22 两个字段；管理员全站导出可见管理员信息，只有 Root 全站导出可见 Root 信息。主线现有的导出开关、时间跨度、同账户互斥、角色分层及 PAT 路由声明测试通过。未连生产日志；数据库矩阵本轮只跑 SQLite。

### D29 · 技术决定（待集成）：保留 Mozia 的请求体诊断，不把它变成可导出的客户数据

- **存量和新写入同样保护。** Mozia 将脱敏后的客户端 JSON 放在 `other.request_body` 顶层，个人和 Key 查询时删除；主线 `model/log_other.go:formatLogOtherJSON` 不认识这个私有旧字段。新记录不再写入公开层；旧记录在服务端读取时按同一规则过滤，无须重写整张日志表。保留既有 JSON 脱敏和超限省略（1.5 MiB），脱敏不代表正文适合公开。
- **标准日志按 D28 开放，正文按原用途开放。** 只有原本获准诊断的管理员（`GeneralAdminAccess`）或 Root 可在管理列表／详情查看该字段；不得用这项私有权限挡住主线的普通日志。本人列表、模型 Key、个人导出均不返回正文；主线没有对应的请求体导出能力，全站批量导出也不新增正文。集成验收覆盖新旧两种存储形状、撤销诊断权限的管理员、Root 的个人视图，并确认公开的模型名未被误删。
- **调用结果不是消费记录。** Mozia 的 `LogTypeRequestOutcome=8` 是私有分析数据，主线没有此类型。保留专用调用分析和已授权的管理查询，不将这类行并入个人列表、Key 日志、个人导出或默认全站用量列表／导出。不能让一笔请求因同时有消费行和结果行而多算一次。Mozia 的请求体脱敏、超限处理、个人视图剔除、分析字段白名单、结果行隔离及分析路由权限的基线测试已通过；合并后还须用同一批旧记录验证主线读取和导出。

### D30 · 技术决定（待集成）：新登录和操作走 main 的审计表，历史不回填

Mozia 原把登录和管理操作写入用量表 `logs`（类型 7、3）。采用 `main:model/log.go`、`model/audit_log.go`：新审计事件只写 `audit_logs`，业务消费、充值和退款仍是用量日志。历史记录留在原用量查询入口，仍受原表清理策略影响；新版审计查询不拼接旧表，不根据当前角色猜测当时是谁操作。发布说明应写清查询入口；维护前备份，不把“未回填”解释为“可以删历史”。

本人审计 `/api/audit/self` 由服务端限定账户，新版 PAT 需 `usage:read`；全站 `/api/audit` 要求管理员角色及 `audit:read` 人员授权，新版 PAT 也须获该范围，`log:read` 不代替它。非 Root 只可查操作发生时角色为普通用户或管理员的审计事件；Root 和未知操作角色的事件只有 Root 可查，Root 的个人入口仍不返回管理专属字段。主线 SQLite 审计可见性、角色变更后快照不变、用量清理不删除新审计、原表升级两次保留旧登录记录的测试已通过；不是对生产历史量或保留期的验证。

### D31 · 技术决定（待集成）：保留视频输入素材 API，不用成品下载机制代替

`mozia:router/material-router.go` 的 `POST /v1/sd/upload`、`POST /v1/sd/upload_url` 接受模型 API Key，分别接收文件和 URL，有限流。固定 `main` 没有这两个操作，`/v1/files` 的上传路由也是 `RelayNotImplemented`。保留现有入口、URL 导入检查和两种存储行为：配置平台对象存储时返回 `file_url` 等素材信息；未配置时按分组走原 Cool 服务，不将其响应改写成平台链接。

平台对象存储的**输入**链接有独立期限：公网默认 7 天，H3 JSON 工作节点的内网取件链接默认 24 小时，有效配置优先。外部素材地址不改成平台签名。**输出**成品才按 Q04 由网关签发下载链接。Mozia 用测试存储通过了上传、URL 导入、签名、Cool 回退及 H3 输入地址转换用例；没有连接真实存储或工作节点，也尚未接入主线插件。

### Q23 · 已确认并在工作树实施（2026-11-25）：已过期的平台输入素材用于新 H3 任务时直接拒绝并要求重传

例如：客户上传一张参考图，使用默认配置，第 8 天才拿原链接发起一笔**新**视频任务。原先 H3 JSON 提交路径在派发时只按域名和桶路径匹配对象并重新签发工作节点取件链接，不校验原公网链接的 S3 预签名或截止时间（`mozia:relay/channel/moziah3/adaptor.go:BuildRequestBody`、`service/material_storage.go`）。`main` 无对应素材授权或续期功能；不能由 Q22 或成品下载的 Q04 推导答案。

业务方答复：“同意Q23”。**已落地规则**：新任务提交时，在预扣费和向上游发起请求之前校验平台素材链接的预签名与有效期；链接已过期即返回 400（`material_url_expired`），提示客户重新上传或从仍可访问的来源重新导入，无签名或篡改时间／有效期的本平台对象链接同样拒绝（`invalid_material_url`），不创建上游任务、不产生钱包或自带资金 Key 扣款，不做自动续期。提交时有效、已被受理的任务在派发时换取独立的工作节点取件链接，不因随后公网链接到期而重新判失败。外部 URL、VDN 直接上传的文件及 Q04 的成品下载链接均不受影响。工作树已覆盖有效重签、第 8 天过期零扣费拦截、篡改时间防绕过及受理后公网链接到期四类用例；合并到插件架构时沿用同一前置校验。

### D32 · 技术决定（待集成）：H3 共用主线轮询与取件，保留两种提交协议

| 渠道 | 不能被通用视频插件改变的行为 | 复用与补足 |
| --- | --- | --- |
| 207 · H3 JSON | 文生、首尾帧、参考素材三种模式不同；无帧的 `fl2va` 降为 `t2va`。时长允许 4–15 秒的小数；首尾帧次序、参考音视频和显式 `false`/`0` 均保留。 | 插件按原协议生成 JSON。平台输入素材按 Q23 在预扣费前验签并拦截过期链接；有效链接沿用 D31 在派发时换取工作节点地址，不将该地址返回客户。 |
| 208 · VDN | 客户可送 JSON 或表单；支持纯文本、仅首帧、仅尾帧、首尾两帧。上游始终要 multipart，`seed=0` 与未填要区分。固定输出是 345 帧 / 24 fps，即 14.375 秒；这是计费用量，不改显式单价，也不把固定规格当成可调上游参数。 | 已上传的帧由主线 `parts[].fileRef` 转发，纯文本见 D33。客户以 URL 或图片 data URL 给帧时，按 Q23 先拦截过期或无效的平台素材链接，再按下载策略取件、验图片类型和大小，上游拿到的是**文件字节**。主线的 `fileRef` 只能引用本次上传，不能用地址字符串代替文件。集成时保留这段输入处理、每帧 10 MiB 及 multipart 21 MiB 限制，不要求旧客户端改格式。 |

两种渠道均须从受理响应取得非空上游 ID；客户拿网关公开 ID，网关按原渠道查状态。H3 的 `conditioning`、`waiting_decode` 等是进行中；`completed` 才声明视频产物。取件通常由网关在原渠道取 `/v1/videos/{上游ID}/content`，对客签名仍按 Q04。不要另建轮询器，也不要把这套规则套到无认证的外部结果地址。依据：`mozia:relay/channel/moziah3/{adaptor.go,vdn.go}`、`controller/video_proxy.go`；`main:docs/plugin-api/v1.md`、`relay/channel/task/jsplugin/adaptor.go`。Mozia 两种请求体、首尾帧、可选 seed、小数时长、受理与状态、签名回包的定向用例已通过；尚无集成后的 H3 插件端到端结果。

### D33 · 技术决定（待引入）：采用固定基线之后的三项上游任务修复

以下三项属于 `3a407cc9b..185e1e51a` 的 9 个后续提交，**不是**固定 `origin/main` 已有的能力，也不改变第 1 节的冲突统计。

| 上游提交 | 验证结果与决定 |
| --- | --- |
| `5cc159213` · JSON 转纯文本 multipart | 同一个只有模型名与提示词的 JSON，在固定基线的插件宿主组装上游表单时会因没有入站 multipart boundary 而失败。上游修复后会生成正确的新 boundary，直接采用，不在 VDN 插件重复造表单。此修复**没有**把 URL 或 data URL 变成文件。 |
| `4407b8470` · 100% 进度仍可轮询 | 非终态任务即使报告 100% 也应继续轮询或进入超时处理。采用上游按状态筛选的修复，H3 `waiting_decode` 不因进度满格而被漏掉；已终态的任务不因本条重复扣退。 |
| `48f9df96e` · 私有渠道成品取件 | 插件为已配置渠道生成的、带凭据且与渠道基址同源的取件请求，复用该渠道的网络客户端；重定向也须同源。无凭据请求和旧结果地址仍执行主线下载策略，不为 H3 放宽全局规则。 |

验证版本：在独立的 `48f9df96e` 快照上跑过文本／上传文件两种表单、100% 非终态轮询及 SQLite 查询、私有渠道取件与渠道代理用例。没有向 H3 或真实存储发请求。其余六个提交已在 D38 完成核对并一并纳入。

### D34 · 技术决定（待集成）：使用 main 的启动迁移，补回 Mozia 的表和运行时保护

`main:model/main.go` 的主节点启动会迁移会话、插件等表并初始化旧 PAT 退役日；`InitLogDB` 在日志库建独立审计表。`mozia:model/main.go` 还负责钱包分项及流水、代理商、SSO、供应商和素材等模型，并在主节点迁移 `MigrateSupplierResources` 后注册 `RegisterSupplierChannelGuards`；非主节点也需注册这些渠道写入保护。保留这些步骤，不复制两套通用迁移。主线在 MySQL/PostgreSQL 启动时会先检查现存 `users` 表的 `quota`、`used_quota`、`aff_quota`、`aff_history` 是否为 64 位；不合格就在维护窗口先处理，不跳过预检。该检查不覆盖 Mozia 的钱包分项，也不授权改动 Q18 历史余额。

**SQLite 演练**：用 `a026d0470` 新建库，写入合成账户、付费 100／赠送 30、钱包预留、SSO 归属、代理商域名及结算、供应商渠道、自带资金 Key、素材与任务。停写后备份，用纯 `3a407cc9b` 连续运行两次 `InitDB` 和 `InitLogDB`。选定业务值与任务快照均保持，新的会话、插件、审计表和退役日已建立。反过来在**空库**只运行主线时，比 Mozia 空库少建 **25 张 Mozia 专用表**；因此旧库能启动不能代替新装验收。合并版本须同时验证新装、原地升级及工作节点实际拒绝违规渠道修改。

### D35 · 上线阻断（待集成）：旧任务写回时不能丢客户模型名和结算关联

对同一份旧库各取副本，让两版真实的 `model.Task.UpdateWithStatus` 将一笔合成任务从排队推进到 20%。两版都写入成功并保留上游任务 ID；**只有纯主线**在写回 JSON 时丢掉了 `properties.public_model_name`、`private_data.wallet_reservation_request_id`、`reseller_settlement_request_id`、`billing_settlement_pending` 及嵌套的 `billing_context.task_billing_mode`。独立的钱包预留行和代理商结算行还在，丢的是任务找到原账的依据。该实验没有执行实际扣退，不能据此断言客户已被错扣。

**合并条件**：在主线任务结构与状态写入路径保留这些业务字段及 D06 的价格快照，同时保留主线自己的执行和插件状态。用一笔从旧库读出的任务验收“写进度，再按原预留结算或退款”，核对客户公开模型名、资金来源、代理商原结算及重复通知幂等。Q19 仍允许维护时将无法接续的任务判失败，但必须在原结算信息仍完整时收尾；不能先让纯主线写进度再靠猜测退款。

**还原结果**：把已升级并写过进度的 SQLite 副本用升级前的备份覆盖，再用原 Mozia 版本启动。样本的业务值和原排队快照与备份逐项一致，`PRAGMA integrity_check` 返回 `ok`。这只验证了停写的 SQLite 测试库；放流之后不能靠还原旧快照抹掉新订单。未测试 MySQL/PostgreSQL 的物理还原、独立日志库或生产流量，仍是发布前验收项。

### D36 · 技术决定（待集成）：自带资金 Key 全链路只动令牌余额，常规令牌接口保留防篡改与防误删

`mozia` 的自带资金令牌（`tokens.self_funded=true`，权益包专用 Key）没有主线对应概念，其 `remain_quota` 即已购权益余额。核对请求准入、预扣、重试补差、结算、退款及令牌管理接口与 `main` 的交互边界：

- **准入与计费隔离**：保留 `service/mozia_wallet.go:EnforceMoziaQuotaPolicy` 对自带资金 Key 的豁免（不受账户钱包 `gift/paid/legacy` 来源策略拦截），以及 `service/billing_session.go:NewBillingSession` 优先创建 `TokenFunding`、禁用信任旁路、拒绝无限额度配置。预扣和发送前增量预留（含 Q14 普通钱包允许负余额的文本跨组重试、首组免预扣切付费组、WSS 增量 `Reserve` 及 D08 任务重试 `ReserveBeforeSubmit`）一律走 `model.DecreaseSelfFundedTokenQuota` 的数据库原子条件扣减（`WHERE id = ? AND self_funded = ? AND remain_quota >= ?`）：余量不足直接返回 403，既不回落账户钱包或订阅，也不允许预扣透支成负数。异步任务沿用 `BillingSourceToken`（按 D35 在任务状态写回中保留），`taskAdjustFunding` 不碰钱包；Redis 增量同步改接 `main:model/token.go:cacheApplyTokenQuotaDelta` 的守卫式更新，不再调用已移除的 `cacheDecrTokenQuota`。
- **令牌接口防护**：保留 `controller/token.go` 的三道边界——普通 `POST /api/token/`（含 SSO 代调）强制忽略 `self_funded=true`；`DELETE /api/token/:id` 与 `POST /api/token/batch` 保留 `selfFundedDeleteGuard` 拒绝删除自带资金令牌；`PUT /api/token/` 对自带资金令牌只用 `UpdateColumns` 更新名称、IP 白名单、分组、跨组重试以及 `main` 新增的 `allow_user_quota_query`、`auto_groups`，不整行回写覆盖并发扣减中的 `remain_quota`，同时接入 `main` 的令牌操作审计。签发、调额与幂等撤销仍只走 `/api/sso/funded-token` 及额外资金凭据（Q09）。工作树 13 项定向测试（`TestSelfFundedToken_*`、`TestAddToken_IgnoresSelfFundedEvenWithSSO`、`TestRevokeSelfFundedToken_*`、`TestAdjustSelfFundedToken_*`）已通过基线验证。

### D37 · 技术决定（待集成）：采用 main 的单前端嵌入、优雅停机与构建流水线，补回 H3 探针与任务限流

- **构建与前端嵌入**：按 Q02 采用 `main` 的 `Dockerfile`、`main.go` 与 `router/web-router.go`：只构建并嵌入 `web/dist`，在 `go mod download` 前复制本地子模块 `relaykit/go.mod`、`tokenkit/go.mod`，启用 `moejs` PGO 编译；接入 `MigrateRetiredFrontendOptions`、插件子命令（`new-api plugin`）、插件路由分派、`TRUSTED_PROXIES` 及 `SESSION_COOKIE_SECURE` / `SESSION_COOKIE_TRUSTED_URL`。国内镜像源（`GOPROXY`、npm registry）改为可选 `ARG` 构建参数，默认与上游一致。
- **优雅停机与 Mozia 后台能力**：接入 `main.go` 的 `SIGINT`/`SIGTERM` 监听、`srv.Shutdown` 优雅停机（`SHUTDOWN_TIMEOUT_SECONDS`，默认 120 秒）及停机前 `model.SaveQuotaDataCache()`，与 Q19 的停机维护流程衔接；同时补回 `main` 没有的三处运行期入口：主节点启动 `service.StartH3WorkerProbeTask()`（队列采集、回填 `start_time`、假活告警，兼容存量 `207` 与新建 H3 JSON 任务插件渠道）、客户端查询 `GET /v1/video/queue`（`controller.GetVideoQueueStatus`），以及任务预扣费前的 `service.CheckTaskSubmitLimit`（运行并发、排队、分钟频率、日消费与连续失败冷却，管理端走 D10 的 `/api/mozia/task-limit`）。

### D38 · 技术决定（待引入）：其余六个上游增量提交一并纳入，统一以 `185e1e51a` 为集成基线

复核 `3a407cc9b..185e1e51a` 中除 D33 以外的其余 6 个提交：

| 上游提交 | 内容与兼容性核对 | 决定 |
| --- | --- | --- |
| `b2d12187a`、`185e1e51a` | 请求插件媒体并行 WebP 压缩，升级 `moego v0.1.0-alpha.5` 并统一正则库（标签 `relaykit/v0.3.8`）。不涉及账务、渠道选路或权限。 | 直接纳入，避免挑拣 D33 时拆分 `go.mod` 与 `relaykit` 依赖图。 |
| `329e899eb` | 修复图片任务插件参数覆盖、隔离渠道请求头并记录重试次数（`#8027`）。与 D14 重试约束、D22/D32 插件宿主方向一致。 | 直接纳入；集成时确认不破坏供应商路由的重试上限。 |
| `a85f7e844`、`ac1330c5c` | RelayKit 按模型族前缀匹配并封顶 Gemini 4 思考档位（`#8412`）；Kling 4.0 补充 `4:3` / `3:4` 尺寸映射（`#8348`）。纯模型协议更新。 | 直接纳入。 |
| `8542c9d64` | 修复模型广场 `/api/pricing` 暴露私有分组标签与性能指标，管理端改由独立接口按 `ops:read` 读取全站性能数据。符合 Q22 权限通则，不影响 D12 公开 `/api/openrouter/models` 或代理商价格接口。 | 直接纳入。 |

至此 `3a407cc9b..185e1e51a` 的全部 9 个增量提交均已核实无冲突风险，代码集成直接以 `upstream/main`（`185e1e51a`）为合并目标提交，不再停留在 `3a407cc9b` 再打零散补丁。

## 4. 集成实施清单

以上 Q01–Q23 与 D01–D38 已覆盖全部冲突域，无待业务方拍板事项。下表作为独立集成分支的代码合并与逐模块验收清单：

| 集成域 | main 带入基线（`185e1e51a`） | Mozia 必须保留与回归验收 |
| --- | --- | --- |
| 任务插件与在途任务 | 内置任务驱动插件化、供应商插件、请求插件、共享端点及 D33/D38 修复 | H3 输入与取件按 D31–D33，过期／篡改输入按 Q23 提交前拦截；H3 探针与任务提交限流按 D37；其他私有渠道按 D21/D22。成品按 Q04 取件，在途按 Q19 和 D35 使用原账收尾。 |
| 路由与模型可用性 | 上游渠道选择、亲和回退、基础模型变体匹配（Q12）及 `strict` 绑定（Q13） | 动态供应商资源池路由（`supplier_routing`）及旧条件参数路由（`user_model_redirect`）已按业务决定（2026-11-26/27）整体移除，选路直接复用 `main` 标准行为，后续参数路由按新架构重做。 |
| 文本、多模态与流式协议 | RelayKit、模型参数、缓存用量、流式修复、新供应商支持 | `relaykit/relayconvert` 及响应模型名重映射（`ApplyUserVisibleModel` / `ReplaceResponseModel`）已整体还原对齐 `main`；仅在 `openai` 渠道保留响应体 `cached_tokens` 归一化（D25/Q21）及 Claude 报错已报告用量结算（Q20）。 |
| 钱包、定价与代理商结算 | 分阶表达式、文本跨组重试负余额补扣（Q14）、防重复充值兑换（D18）、套餐重置（Q16/D19） | 赠送/充值/历史来源对账与自动抵欠（D16/Q15/D17）、禁赠金购套餐（Q17/#40）、订阅回退来源约束（D20）、自带资金 Key 全链路隔离（D36）、显式任务价与代理商收益冻结（D01/D09）。 |
| 身份、服务 API 与控制台 | 访问 JWT / 刷新 Cookie（Q07）、新版 PAT 范围与 30 天退役（Q08）、权限变更二次验证（Q11） | 标准网关权限采用 `main`（Q22/D03），专用路由接入 PAT 声明（D10/D11），备案与 OpenRouter 元数据保留（D12/Q10），`/api/sso/*` 专用服务凭据迁移（Q09/#39），租户可信 Host 与客户归属不变。 |
| 管理界面、日志与观测 | 单前端 `web/`（Q02）、新价格与渠道界面、独立 `audit_logs`（D30）与日志导出（D28） | 按 Q22、D28–D30 验收个人/管理日志与导出、脱敏请求体隔离（D29）；`LogTypeRequestOutcome=8` 调用分析已随动态路由池一并下线（查询侧仅保留对存量 `type=8` 历史行的排除过滤）；将配额策略、备案/元数据等必须入口迁入 `web/src`。 |
| 构建、存储与发布 | 单前端 Dockerfile、Go PGO、节点主题同步、优雅停机（D37） | 启动迁移补齐 Mozia 专用业务表（D34），修复 `Task.UpdateWithStatus` 保留结算与公开模型字段（D35），执行停机备份、三类数据库与独立日志库回归验证。 |

## 5. 渠道适配器与协议层收敛及后续待办记录（2026-11-26 ～ 2026-11-27）

为确保上游内置渠道适配器与 `relaykit` 协议转换层尽可能与 `main` 保持零差异，仅通过新增独立适配器或插件承载私有定制，已确认并执行以下收敛与后续待办：

- **已还原至 `main` 的内置渠道与协议文件**：
  - 12 个老渠道响应写出函数（`aws`/`baidu`/`cloudflare`/`cohere`/`coze`/`dify`/`minimax`/`mokaai`/`palm`/`tencent`/`xunfei`/`zhipu`）、`claude` 渠道（`relay-claude.go`、`relay_responses.go`）、`openai` 渠道的 `adaptor.go` / `audio.go` / `relay_realtime.go` / `strip_reasoning.go`（整个 `openai` 渠道仅保留 `usage.prompt_tokens_details.cached_tokens` 与 `usage.cached_tokens` 缓存 token 归一化）、公共 `relay/channel/adapter.go`、`relay/channel/task/taskcommon/helpers.go`，以及图生图公共校验/处理文件（`relay/image_handler.go`、`relay/helper/valid_request.go`、`relaykit/dto/openai_image.go`）。
  - `relaykit/relayconvert/` 全套协议互转器、`relaykit/dto/{channel_settings.go,openai_request.go,openai_response.go}` 及渠道 `merge_inline_system_message` 开关已 100% 还原对齐 `upstream/main`（删除过渡期 `docs/claude-protocol-backport-20260908.md`、`claude_compat_test.go` 及历史回移测试 `dto/kimi_tools_test.go`、`service/convert_stream_test.go`、`service/convert_usage_test.go`）。
  - 公共出口及任务/日志侧的「响应模型名重映射」（`ApplyUserVisibleModel` / `ReplaceResponseModel` / `PublicModelName` / `applyUserVisibleModelToLog`）已全部移除，`common/gin.go`、`service/http.go`、`relay/helper/common.go`、`service/channel_select.go` 恢复与 `main` 完全一致。
- **已下线移除模块**：
  - 动态供应商路由池（`supplier_routing` / `supplier_resources` 全链路前后端与数据模型迁移）及配套调用分析报表（`call_analytics` / `RequestOutcome` 写入中间件）；
  - 旧条件参数路由（`user_model_redirect` / `/api/mozia/user-model-redirect` 全套前后端、`route_condition`、`distributor.go` 选路钩子与 `stripThinkingForModelRedirect`）；
  - 已停用的 6 个旧 Go 视频/多模态渠道及配套回退链路：`200 Globalaiopc`、`201 Mulerun`（含 `scripts/refresh_mulerun_studio.sh` 与 `common/api_type_mozia.go`，`common/api_type.go` 及 `relay.GetAdaptor` 已 100% 恢复对齐 `main`）、`202 Cool`（含素材上传未配对象存储时的 `/v1/cool/upload*` 代理回退与 `CopyChannel` 的 `material_only` 参数）、`203 SeedanceCompatible-Gen`、`205 Globalaiopc-ModelCenter`、`208 MoziaH3-VDN`（含 `vdn.go` 与 `decideTaskRetry` 特判）；
  - `204 SeedanceCompatible-Videos`、`206 Artsapi` 与 `207 MoziaH3` 的旧 Go `TaskAdaptor`（`relay/channel/seedance/`、`relay/channel/artsapi/`、`relay/channel/moziah3/`、`relay/relay_adaptor_mozia.go`）及 `relay/relay_task.go` / `dto/video.go` 中的私有 `PublicVideoTaskResponse` 代码已整体移除（`relay/relay_task.go`、`dto/video.go` 与 `resolveNativeTaskAdaptor` 已恢复对齐 `main`），统一迁入内置 JS 任务插件 `plugins/tasks/seedance/plugin.js`、`plugins/tasks/artsapi/plugin.js` 与 `plugins/tasks/moziah3/plugin.js`；
  - OpenRouter 模型元数据功能整体下线：已移除 `mozia-api` 侧的 `OpenRouterModelMeta` 数据模型、`/api/mozia/openrouter-model/*` 管理接口及 `/api/openrouter/models` 展示目录接口，并同步移除 `mozia-mega` 侧的页面与代理路由；
  - 跨仓鉴权统一收敛至 Root Scoped PAT（2026-12-01 更新）：不再新增 `MOZIA_SSO_SERVICE_TOKEN` 或 `MOZIA_MEGA_CATALOG_SERVICE_TOKEN` 环境变量，网关在「安全与访问」新增 Root 专属 `sso_bridge:read/write` 与 `vendor_filing:read/write` 令牌权限范围，`matrix` 与 `mozia-mega` 统一通过 `MOZIA_API_ADMIN_TOKEN=nap_*` 调用 `/api/sso/*`、`/api/mozia/vendor-filing/*` 及受管后台接口（`/api/sso/funded-token*` 仍额外强制校验 `X-SSO-Funding-Key`）；
  - 退役三钱包中的 `legacy`（历史额度，[#41](https://github.com/MoziaVerse/mozia-api/issues/41)）：启动时幂等执行 `MigrateMoziaLegacyWalletToGift` 将存量 `legacy` 余额及未结预留 `legacy_quota` 合并至 `gift`（赠送额度），钱包精简为 `gift` / `paid` 双桶，套餐余额购买仅扣 `paid`；
  - 模型定价全面切换为 `main` 计费表达式并支持存量渠道渐进迁移：整体移除 `pkg/taskbilling`（`TaskBilling`）、`VideoInputRatio` 与 `ReferenceVideoPrice`（保留 `user_model_ratio`、`channel_cost_pricing`、`official_pricing`），内置插件对齐 `main` `usageSchema` 表达式计费，并提供 `GET/POST /api/mozia/channels/migrate-task-plugins`、`MOZIA_AUTO_MIGRATE_PLUGIN_CHANNELS` 及 Mozia Settings 页面将存量 `204/206/207` 渠道逐步迁移为 `type=61 (TaskPlugin)`；
  - 合并 `origin/mozia` 新增的 5 个 Prometheus 监控提交（`pkg/metrics`、`/metrics`、`monitoring/feishu-webhook`），保持下线 `LogTypeRequestOutcome=8` 落库；代理商（`reseller_*`）模块暂按现状保留并由 [#44](https://github.com/MoziaVerse/mozia-api/issues/44) 跟踪后续重构；
  - 三类数据库启动迁移与二次重启幂等已在本地 SQLite、PostgreSQL、MySQL 实跑通过（覆盖空库新装、独立日志库、存量 `mozia` 表结构原地升级、`legacy -> gift` 钱包合并、`204/206/207 -> 61` 渠道迁移及 D35 任务状态写回保留结算关联字段）；
  - 废弃旧 `PublicVideoAddress` 界面配置项（启动时仅单向回退注入 `main` 的 `TaskPublicAddress`）。
- **视频、生图与语音插件化收口说明**：
  - `artsapi` 与 `moziah3` 两个内置任务插件除接入标准 `/v1/videos`（`openai_video`）与 `/v1/responses`（`openai_responses`）外，直接通过 `meta.routes` 声明暴露 `POST /v1/video/generations` 与 `GET /v1/video/generations/:task_id`（扁平响应契约：MoziaH3 返回网关签名产物地址 `/v1/tasks/:id/artifacts/video/content?access=...`，ArtsAPI 返回上游直链），宿主 `router/plugin-router.go` 通过 `pluginHandoffRoutes` 优先向插件路由转交（存量 `platform="206"` / `"207"` 任务无缝兼容），不再侵入 `relay_task.go`；`seedance` 任务插件绑定 `channelTypes: [204]`，承接 `/v1/videos` 与 `/v1/responses` 及存量 `platform="204"` 任务。
  - 自部署生图已新增内置任务插件 `plugins/tasks/qwen-image/plugin.js`（声明 `protocols: ["openai_image"]`），支持 `POST /v1/images/generations` 与 `POST /v1/images/edits`（含 `url`/`url[]` 远程图片、显式 `0`/空字符串参数保留及同步 Base64 `immediate` 直返）。
  - 自部署语音合成已新增内置供应商插件 `plugins/tasks/matrix-tts/plugin.js`（`meta.relay` 声明 `/v1/audio/speech` + `converter: "plugin"`，覆盖 `matrix-tts-v1`、`voxcpm2`、`index-tts-v2` 请求归一化与 FastAPI 错误解包），并在 `relay/channel/openai/audio.go:OpenaiTTSHandler` 非流式写出前补齐 `Content-Length` 响应头及基于实际 `Content-Type` 的音频时长解析。
  - 火山方舟原生列表 `GET /api/v3/contents/generations/tasks` 与删除 `DELETE /api/v3/contents/generations/tasks/:task_id`（原 `controller/volcengine_video.go`）：经生产访问日志与数据库核查零外部依赖后已整体下线（[#48](https://github.com/MoziaVerse/mozia-api/issues/48)），`POST /api/v3/contents/generations/tasks` 与 `GET /api/v3/contents/generations/tasks/:task_id` 完全由内置 `doubao` 任务插件承接。
- **后续仍待实现的插件与协议评估清单**：
  1. **[Request Plugin] 参数条件路由与关闭思考剥离重构**：旧条件参数路由（`user_model_redirect`）与关闭思考剥离能力（原 `hide_reasoning_when_disabled`）已全部下线，后续结合 `main` 的请求处理插件（Request Plugin 的 `request` / `outbound` / `ingress` / `reply` 钩子，参考内置 `auto-reasoning`、`param-override`）及选路约束重新设计实现。
  2. **[协议实测评估已完成，[#46](https://github.com/MoziaVerse/mozia-api/issues/46)] Claude Code 调用国产模型实测与旧适配清理**：`relaykit` 的 Claude ↔ OpenAI 转换已完全恢复为 `main` 标准实现并移除全部历史回移残留；线上 15 个在售国产文本模型（DeepSeek / Kimi / Qwen / GLM）已完成多轮工具调用、并行工具与 `thinking` 回传实测验证，无须网关定制协议代码。

## 6. 发布前数据盘点与延期观察待办（先记账，稍后再议）

1. **生产环境变量与配置核对（发布前必查）**
   - 在网关「安全与访问」以 Root 账户创建最小权限 `nap_*` Scoped PAT 并同步至调用方 `MOZIA_API_ADMIN_TOKEN`：`matrix` 包含 `sso_bridge:read/write` 与所需管理范围，`mozia-mega` 包含 `vendor_filing:read/write` 与所需管理范围；无需配置 `MOZIA_SSO_SERVICE_TOKEN` 或 `MOZIA_MEGA_CATALOG_SERVICE_TOKEN`。
   - 核查任务配置项：`TaskPublicAddress`（替代旧 `PublicVideoAddress`）、`TASK_TIMEOUT_MINUTES`（未显式设置时默认已改为 4,320 分钟 / 72 小时），以及按需渐进执行 `204/206/207 -> 61` 任务插件渠道迁移（控制台「Mozia 设置 → 任务插件渠道迁移」、API `POST /api/mozia/channels/migrate-task-plugins` 或环境变量 `MOZIA_AUTO_MIGRATE_PLUGIN_CHANNELS`）。
   - 如开启 Prometheus 指标抓取，按需配置 `METRICS_BEARER_TOKEN`。
2. **存量生产数据只读盘点与维护窗口收尾**
   - **火山原生超期在途任务（Q03）**：只读盘点提交已超过 72 小时的未完成火山原生任务（升级启动后会被统一超时扫描退款）。
   - **2025-02-22 ～ 2026-02-22 历史未结任务**：只读核对是否存在未结、已预扣旧任务，避免因新旧分界常量差异影响退款资格。
   - **存量 Claude 分阶计价表达式（Q21）**：盘点省略缓存分项（`cr` / `cc` / `cc1h`）或依赖 `len` 分档阈值的模型表达式，确认按 `main` 新口径计费符合预期。
   - **全局 Auto 缺基础倍率分组（D15）**：盘点全局 Auto 列表中是否有未配置基础倍率的分组（`main` 的 `IsUserSelectableGroup` 会过滤）。
   - **停机切换收尾（Q19）**：停机窗口内让可完成任务自然收尾，无法接续的在途任务按原计费上下文判失败并核对单次退款幂等。
3. **延期与观察清理项（不阻塞上线）**
   - **火山原生列表/删除接口下线（已完成，[#48](https://github.com/MoziaVerse/mozia-api/issues/48)）**：确认生产零外部依赖后，已整体移除 `controller/volcengine_video.go` 及配套旧兼容适配器。
   - **代理商模块重构**：按 [#44](https://github.com/MoziaVerse/mozia-api/issues/44) 在后续迭代中对 `reseller_*` 多租户模块进行统一重构。
   - **工单闭环**：生产切换并回归验收通过后关闭 [#39](https://github.com/MoziaVerse/mozia-api/issues/39)、[#40](https://github.com/MoziaVerse/mozia-api/issues/40) 与 [#41](https://github.com/MoziaVerse/mozia-api/issues/41)。
