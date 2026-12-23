# Vela 业务与需求导航

第一次了解产品，先读[业务对象与请求流程](product/overview.md)。查某个功能时，按下表进入对应正文。表中 R、A 为[跨模块需求和验收](requirements/plan.md)的原编号，带模块前缀的编号在各自文件中查找。

| 想了解的问题 | 规则与验收入口 |
| --- | --- |
| 客户端用什么地址、密钥和协议，哪些请求可以转发 | [网关](requirements/plan.md#gateway) R07–R08、R34–R40、R52、R54，A36 |
| 模型如何命名、定价、同步目录 | [模型管理 MM](requirements/model-management.md) 第 3、6 节 |
| 供应商怎样关联模型、指定请求名和 Key 权限，余额与倍率从哪里来 | [供应商 PM](requirements/provider-management.md) 第 3、6 节 |
| 先选谁、何时等待或切换、何时恢复 | [调度 SCH](requirements/scheduling.md) R07–R12、第 6 节 |
| 如何检测模型、解读报告、运行定时计划 | [模型验证 MV](requirements/model-verification.md) 第 3、6 节 |
| 哪些内容允许发出、还原或拦截 | [隐私保护 P01–P05](requirements/privacy.md)及文末验收 |
| 如何查请求、费用和脱敏对照，删除正文有什么影响 | [使用记录 RR](requirements/request-records.md) 第 3、6 节及 [RR-R06 补充](requirements/request-records.md#privacy-records) |
| 总览统计、提醒和历史实体归属 | [跨模块需求](requirements/plan.md#overview) R09、R19–R22、R44，[总览页面](requirements/ui-prototype.md#overview-page) |
| 如何设置端口、代理、刷新、数据保留和窗口行为 | [设置](requirements/plan.md#settings) R41–R45、A29–A32 |
| 两台电脑间搬运哪些配置，重复导入如何处理 | [配置搬运与 A11](requirements/configuration-transfer.md)、R45、R53 |
| 桌面启动、后台、退出、升级和凭据保护 | [桌面与更新](requirements/plan.md#desktop) R36、R43、R53、R55，A37 |
| 窗口与列表如何适配 | [共享页面 PL](requirements/page-layout.md)、[列宽 LC](requirements/list-column-layout.md)、[界面约定与原型记录](requirements/ui-prototype.md) |

## 怎样判断一条规则是否有效

- 在负责该行为的模块维护已确认规则和可观察的验收结果。公共约束留在跨模块需求中，其他文档引用。变更时一起核对关联入口、例外、失败结果和旧数据处理。
- 专项正文中明确替代的旧条款只供追溯。候选、待核对、原型模拟和历史授权不作为现行要求。遇到没有确认依据的冲突，记录差异，保留已确认范围。
- [本次核对记录](archive/reconciliation.md)说明已处理的差异和仍需核实的事项。旧 Aether 的桌面重写目录保留迁移前资料，后续在 Vela 维护。
- 查设计依据看[架构概览](architecture-overview.md)与 [ADR](adr/)。查实际交付看[供应商](provider-management-delivery.md)、[总览](overview-delivery.md)、[调度](tasks/scheduling-migration.md)、[模型验证](model-verification-delivery.md)、[使用记录](request-records-delivery.md)、[配置搬运](configuration-transfer-delivery.md)、[公测准备](public-beta-delivery.md)和[各版本说明](releases/)。
- 追溯早期取舍见[重写背景与决策](archive/rewrite.md)和[原型功能对照](archive/feature-coverage.md)。旧 Aether 路径相对于原仓库根目录，查阅当前需求无需打开旧仓库。
