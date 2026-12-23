# 需求迁移核对记录

以 Vela 0.1.0-beta.31（c881563）和 Aether 的 `docs/tasks/11-07-desktop-rewrite` 目录当时磁盘上的十份 Markdown 为基准。此次只核对文档、代码与已有测试断言，未运行产品或重新验收发布包。后续规则从[模块导航](../README.md)进入。

## 已处理的差异

| 旧材料中的问题 | 处理和证据 |
| --- | --- |
| R33、A23 要求错过周期后补测一轮 | [MV-R09、MV-A10](../requirements/model-verification.md)已明确取消。对照[运行计划](../../internal/verification/runtime.go)和[睡眠恢复测试](../../internal/verification/store_test.go)，旧场景归档 |
| R45、A32 和原 5.13 节出现多套设置分类 | 依据[分类调整](../releases/0.1.0-beta.4.md)、[分类定义](../../frontend/src/lib/settings/sections.ts)及用户说明统一入口。保留切换时的草稿和各表单独立保存 |
| 首版说明中的导入导出尚未实现 | 后续已确认完整搬运。将 5.13 细则与 A11 放在[同一处](../requirements/configuration-transfer.md)，可对照[合并与回滚测试](../../internal/app/config_transfer_test.go) |
| 工具参数一律默认保留代号的说明过时 | 按 [P04](../requirements/privacy.md)、[beta.27](../releases/0.1.0-beta.27.md) 和 [ADR 0005](../adr/0005-local-privacy.md)区分新配置与旧开关。原值查看、记录清理归 RR-R06 |
| 上游额度错误可能被误读为立即归零 | [SCH-R11、R12](../requirements/scheduling.md)区分单次错误和独立确认的凭据状态。[额度测试](../../internal/scheduling/quota_test.go)覆盖普通 402、结构化错误、迟到成功、其他 Key 与期满试探 |

## 已核对的其他入口

- [beta.28](../releases/0.1.0-beta.28.md) 至 [beta.30](../releases/0.1.0-beta.30.md) 的更新检查，对照 R55、A37、[检查间隔](../../internal/updates/updates.go)和[成功时间及下载测试](../../internal/updates/updates_test.go)。检查与下载分开。
- [beta.29](../releases/0.1.0-beta.29.md) 至 [beta.31](../releases/0.1.0-beta.31.md) 的上传、网络归因、等待与转移，分别查 SCH-R11 和 RR-R05。分页总数与活跃请求收尾可对照[列表测试](../../internal/records/list_test.go)和[快速请求测试](../../internal/app/fast_records_test.go)。
- 模型编辑和供应商 Key 顺序分别有[编辑回归测试](../../internal/models/review_regression_test.go)与[顺序测试](../../internal/providers/keys_order_test.go)。总览有[加密 Key 名称测试](../../internal/app/overview_test.go)。这些只覆盖对应场景，不能推断整页通过。

## 尚未闭合的范围

- [RR-Q05](../requirements/request-records.md) 的跨模块金额舍入仍需用同一组价格、用量和倍率逐项比对记录、报告及汇总。保留现有金额语义。
- [SCH-Q11](../requirements/scheduling.md) 的完整错误分类与恢复试探仍需逐类核对。本次只澄清额度分支。
- R14 的规模与性能条件见跨模块需求第 6.1 节。首版平台限制仅对应首版，beta.31 已提供 Windows x64 安装包，该版 Windows 实机验收仍无结论。
