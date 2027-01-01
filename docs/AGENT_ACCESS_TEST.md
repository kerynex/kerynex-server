# Agent 授权与话题联合验收

使用独立的测试服务、存储桶和客户端配置。消息存储和同步日志分别在全 PostgreSQL、全 ScyllaDB 下各跑一次。两组使用独立账号、设备缓存和 Agent 去重目录。运行结束销毁测试数据。报告只记录步骤、结果和脱敏编号，不记录令牌、正文或签名地址。

## 服务端回归

集成套件中的 `TestAgentAttachmentScope` 检查同群两份文件的读取与下载签发权限，覆盖撤销和移出后重新入群。`TestSafetyFiles` 还检查附件许可、到期和已签发链接。使用 Docker 和 Go 在临时副本中执行。

```sh
python3 scripts/test-integration.py --message postgres --update postgres
python3 scripts/test-integration.py --message scylla --update scylla
```

## 三端联调

1. 在本地服务创建测试群，加入启用 WebSocket 的专用 Agent。为 [Go 示例](https://github.com/kerynex/kerynex-x/tree/main/examples/scoped-agent) 配置服务、私有状态目录和可信的文件下载源 `KERYNEX_FILE_ORIGIN`。凭据只通过受控的进程环境传入。桌面端、Android 和 CLI 用同一测试用户的不同会话登录。
2. 由测试用户发送两份内容和大小不同的小文件，每份小于 1 MiB。记录会话编号 C、两条消息 A 和 B。CLI 先运行 `message cursor` 记录游标。用 Agent 会话尝试读取 A、B 并调用 `MediaService.GetDownloadURL`，均应拒绝。
3. 桌面右键 A，改选 B，单独确认附件许可，核对接收方、编号、文件名和一小时时限。先取消并核对两条消息的授权列表均为空，再重复操作并确认。只允许读取和下载 B。核对内容后丢弃链接。
4. 等待示例 Agent 在 B 的话题内回复文件字节数，记回复为 R。Android 从消息进入话题，桌面重启并重新登录后从历史进入。CLI 用用户会话执行以下命令，将示例变量替换成实际编号。

```sh
kerynex-cli message grants --conversation "$C" --id "$B"
kerynex-cli message history --conversation "$C" --thread "$B"
kerynex-cli message source --conversation "$C" --id "$R"
kerynex-cli message watch --conversation "$C" --sn "$SN" --once
```

5. 核对 R 的根和直接父消息均为 B。向 R 回复时复用同一客户端消息编号重试，新增消息的根仍为 B，直接父消息为 R。按最后处理的游标恢复订阅，已处理记录不应重复。保留状态目录重启 Agent 并重新授权 B，确认 R 只有一条。
6. 在 Android 的「安全与支持」查看来源并撤销 B。刷新桌面和 CLI，核对授权消失。Agent 再次读取来源和申请下载应失败。重新授权后将 Agent 移出再邀请回来，旧授权仍应无效。另用明确提及 Agent 的文本检查授权前无响应、授权后出现话题回复，并从 Android 系统通知进入对应话题。
7. 验收以拒绝后续读取和新链接签发为准。已签发链接可能持续到过期，已经下载的副本无法远程收回。详见[授权运维](SAFETY.md)。
