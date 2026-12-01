# 合并后跟进 Q09：将 `/api/sso/*` 调用方迁移到专用服务凭据

执行进度与验收记录以 [MoziaVerse/mozia-api#39](https://github.com/MoziaVerse/mozia-api/issues/39) 为准。依据：[决策台账 Q08、Q09](main-integration-decisions.md)。

截止条件：在升级版本首次启动后的 30 天旧 PAT 过渡期结束前完成生产切换，不从合并日重新计时。**不能仅因网关代码合并而关闭。**

- [x] 盘点 Matrix 后端、运营发放服务、脚本等实际调用方，记录所用接口、负责人及切换顺序。只记录凭据用途，不记录密钥值。
  - 已完成 `matrix` 仓全量调用改造：`createUserApi`、`mozia-api-admin`（`/api/sso/user/topup`、`/api/sso/user/wallet`）、`scenario-pack-gateway`（`/api/sso/*` 分支，含 `/api/sso/funded-token*`）及 `backfill-instance-gateway-token.ts` 均已切换为 `MOZIA_SSO_SERVICE_TOKEN` + `X-SSO-SUB`；其余网关管理调用与 `mozia-mega` 的 `moziaApiFetch` 已同步切换为规范化 `Bearer nap_*` Scoped PAT 并移除已退役的 `MOZIA_API_ADMIN_ID` / `New-Api-User`。
- [x] 确认网关支持专用服务凭据并准备发放、轮换与撤销流程；不复用模型 API Key、个人 PAT、代理商或资金凭据。
- [ ] 在测试环境验证：授权后端只能以服务端已验证的 OIDC `sub` 操作对应账户；缺失或无效的身份信息不能选中其他用户。`/api/sso/funded-token` 的签发、调整、撤销仍须通过额外的资金授权。
- [ ] 协调生产切换：先确保网关就绪，再切换各调用方，最后关闭旧鉴权路径。验证钱包查询、API Key 管理和资金令牌操作；确认个人 Root 会话、新旧 PAT 和已撤销的服务凭据均不能调用代用户接口。
- [ ] 确认无生产调用方依赖旧路径，处理不再使用的凭据，更新部署与轮换文档，记录验收日期后关闭工单。

网关入口：`router/api-router.go`、`middleware/sso_auth.go`、`middleware/sso_funding_auth.go`。
