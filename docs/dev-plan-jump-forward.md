# 跳板机 + 端口转发实施计划（预览分支）

> 设计已由用户确认：跳板只存连接 ID、一层防环；转发三型（本地/远程/动态 SOCKS），
> 连接后自动启、断开自动停，失败不拖垮连接；磁盘口径改已用/总量。

**Goal:** 连接可经另一条已保存连接作跳板拨号，并按规则做端口转发。

**Architecture:** `store.Connection` 加 `JumpID` 与 `Forwards` 字段（旧配置无字段兼容）；
`sshconn.Config` 加 `Jump *Config` 与 `Forwards`，`Dial` 先拨跳板客户端再经其
`direct-tcpip` 拨目标，转发监听挂在 `Session` 上随 `Close` 停；表单加跳板下拉与
转发规则行编辑，转发状态显示在监控列顶部小节。

**Tech Stack:** Go、golang.org/x/crypto/ssh、MyGo。

## Global Constraints

- 不推远端、不升版，main 不动；粗细全 Regular、字号规范、左紧右松不变。
- 凭据不复制：跳板凭据按其连接 ID 从钥匙串现取；配置文件不存密码。
- 跳板不能再带跳板（防环）；主机密钥对跳板与目标分别确认。

## Review Focus

- 跳板被删/软删/带跳板时连接的人话报错。
- 转发监听端口被占：连接照常，状态区显示失败。
- 旧 config.json 无新字段照常读、写回不丢未知字段。
- 远程转发服务器拒绝（AllowTcpForwarding 关）时状态可见。
- SOCKS 域名目标、IPv6 目标握手。

### Task 1: store 字段与校验
- [ ] 失败测试：旧 JSON 兼容、转发规则校验、跳板候选排除自己/已删/带跳板
- [ ] 实现 `ForwardRule`、`JumpID`、`Validate` 扩展、`JumpCandidates`
### Task 2: sshconn 跳板拨号
- [ ] 失败测试：内存假 SSH 服务两台，目标只经跳板 direct-tcpip 可达；跳板失败错误可区分
- [ ] `Dial` 拆 `dialClient`，跳板链路与错误包装，`Session.Close` 关跳板
### Task 3: sshconn 端口转发
- [ ] 失败测试：本地转发通路、SOCKS5 握手到回声服务、远程转发通路、端口占用不拖垮连接
- [ ] 三型转发启动/停止，`Session.ForwardStatus`
### Task 4: 表单与状态 UI
- [ ] 连接表单跳板下拉、转发规则增删改行；保存/连接解析跳板凭据
- [ ] 监控列转发状态小节；截图表单与状态
### Task 5: 磁盘口径与文档
- [ ] 磁盘表改已用/总量，表头/断言/docs/README 同步
- [ ] vet + 全量 test + 截图，预览 zip，分支 commit
