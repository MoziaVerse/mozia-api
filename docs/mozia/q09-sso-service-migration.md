# 合并后跟进 Q09：将 `/api/sso/*` 与 `/api/mozia/vendor-filing/*` 统一收敛至 Root Scoped PAT（`nap_*`）

执行进度与验收记录以 [MoziaVerse/mozia-api#39](https://github.com/MoziaVerse/mozia-api/issues/39) 为准。依据：[决策台账 Q08、Q09、Q10](main-integration-decisions.md)。

截止条件：在升级版本首次启动后的 30 天旧 PAT 过渡期结束前完成生产切换，不从合并日重新计时。**不能仅因网关代码合并而关闭。**

- [x] 盘点 Matrix 后端、Mega 控制台、运营发放服务、脚本等实际调用方，记录所用接口、负责人及切换顺序。只记录凭据用途，不记录密钥值。
  - 已完成 `matrix` 与 `mozia-mega` 跨仓调用收敛：不再引入独立的 `MOZIA_SSO_SERVICE_TOKEN` 或 `MOZIA_MEGA_CATALOG_SERVICE_TOKEN` 环境变量，统一由 Root 账户在网关「安全与访问」页面创建最小权限的 `nap_*` Scoped PAT（`sso_bridge:read/write` 用于 `/api/sso/*` + `X-SSO-SUB`，`vendor_filing:read/write` 用于 `/api/mozia/vendor-filing/*`），并移除已退役的 `MOZIA_API_ADMIN_ID` / `New-Api-User`。
- [x] 网关侧完成 Root 专属 Scoped PAT scope 注册与路由声明（`service/access_token_scope.go`、`middleware/access_token_routes.go`、`middleware/sso_auth.go`）；非 Root 令牌、缺少对应 scope 的 `nap_*` 令牌及旧无范围 PAT 一律拒绝。
- [ ] 在测试环境验证：授权后端只能持具备 `sso_bridge:read/write` 的 Root `nap_*` PAT 并以服务端已验证的 OIDC `sub` 操作对应账户；缺失或无效的身份信息不能选中其他用户。`/api/sso/funded-token` 的签发、调整、撤销仍须同时通过额外的 `X-SSO-Funding-Key` 资金授权。
- [ ] 协调生产切换：先确保网关就绪并在「安全与访问」签发对应范围的 Root `nap_*` PAT，再更新 `matrix` 与 `mozia-mega` 的 `MOZIA_API_ADMIN_TOKEN`，验证钱包查询、API Key 管理、资金令牌操作与供应商备案 CRUD。
- [ ] 确认无生产调用方依赖旧路径，处理不再使用的旧凭据，更新部署与轮换文档，记录验收日期后关闭工单。

网关入口：`router/api-router.go`、`middleware/sso_auth.go`、`middleware/sso_funding_auth.go`、`middleware/access_token_routes.go`、`service/access_token_scope.go`。
