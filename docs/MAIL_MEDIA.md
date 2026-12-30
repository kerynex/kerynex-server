# 邮箱验证码和文件存储

邮件与文件独立配置。服务进程直接连接邮件服务与对象存储，无需本地邮件队列或额外文件服务。先升级服务端并执行 PostgreSQL 迁移，再更新客户端。只在专用测试环境使用固定验证码。配置片段、渲染结果、邮件及签名 URL 均应留在仓库外。

## 邮箱

在私有服务配置中设置 `verify.email.provider` 为 `smtp`，将以下字段放入 `verify.email.smtp`。单机模板的 `KERYNEX_SMTP_YAML` 指向仅包含以下字段的私有文件，使用绝对路径和 0600 权限。

```yaml
host: smtp.example.org
port: 587
security: starttls
from: verify@example.org
username: ""
password: ""
```

- 将示例域名替换为已验证域名。认证时同时填写用户名和独立 SMTP 凭据。仅受信任且允许免认证的中继可以同时留空。支持 PLAIN 和 LOGIN。
- `starttls` 默认端口 587，`tls` 默认端口 465。两者均检查证书和主机名，连接最低 TLS 1.2，单次发送限时 15 秒。为发信域配置 SPF、DKIM、DMARC，单独测试目标邮箱的投递和垃圾邮件策略。
- 使用 SES 时保留 `verify.email.provider: ses` 和 `verify.email.ses`。本地 `log` 仅记录发送尝试。外部投递禁止同时设置 `auth.dev_fixed_code`。仅开邮箱时配置 `client.login.email_enabled: true`、`client.login.phone_enabled: false`。
- 登录和找回密码共享配额。随机六位码 5 分钟有效，每个令牌最多 5 次错误，验证成功后原子核销。每个邮箱 60 秒内限发一次，UTC 自然日限发 10 次。每 IP 10 分钟内最多 20 次，整个实例集每天最多 1000 次。投递失败退回该次邮箱配额，保留 IP 和全局计数。多个实例共用 Redis，代理应覆盖请求自带的转发地址。

## 文件

三种后端统一使用 PrepareUpload、签名 PUT、CompleteUpload 和 GetDownloadURL。客户端要求 HTTPS。单次直传最多 100 MiB，中断需重新申请，暂不支持断点续传。单机模板限制业务 RPC 请求体为 256 KiB。

### 单机 RustFS

使用[单机部署配置](../deploy/single/STORAGE.md)可沿用站点 HTTPS 域名，开启两路大文件直传、配额预留、磁盘保护、监控及冷备份。

### MinIO 与 S3

内部连接与客户端签名可以使用不同地址、不同 TLS 设置。以下示例使用回环地址访问本机 MinIO，签名指向独立 HTTPS 文件域名。单机脚本的 `KERYNEX_S3_YAML` 文件仅包含 `minio` 下的字段，另设置 `KERYNEX_S3_ENDPOINT` 和 `KERYNEX_MEDIA_BASE_URL`。

```yaml
minio:
  endpoint: "127.0.0.1:9000"
  bucket: "kerynex"
  use_ssl: false
  ensure_bucket: false
  access_key: ""
  secret_key: ""
media:
  provider: minio
  enabled: true
  public_base_url: "https://files.example.org/kerynex"
  s3:
    presign_endpoint: "files.example.org"
    presign_use_ssl: true
    force_path_style: true
```

- 使用专用存储身份，提前建桶。对 AWS S3 设置 `provider: s3`、桶所在的 `minio.region`、HTTPS 区域端点及 `minio.use_ssl: true`，一般使用 `force_path_style: false`。必须设置公开头像前缀 `media.public_base_url`。`media.s3.presign_endpoint` 只填主机名和可选端口，省略时使用存储端点。CloudFront 仍可用于私有下载，上传签名应指向可处理 PUT 的存储端点。
- 对象存储须支持 SigV4、签名 Content-Length、条件 PUT 与条件复制。上传携带 `If-None-Match: *`，浏览器根据请求体生成 Content-Length。CORS 需允许实际客户端来源、PUT、GET、HEAD、Content-Type 和 If-None-Match。不要把客户端令牌或 Cookie 发往存储端点。
- 本机使用独立文件域名和证书，仅代理桶 API。保留原始 Host、路径、查询参数、长度和条件头。限制请求体为 100 MiB，关闭请求体磁盘缓冲，管理端口只允许内网访问。直传仍消耗本机公网带宽和磁盘。私有桶只允许匿名读取 public/，服务身份需能读写暂存区、在桶内复制并删除过期文件。
- 本地端到端套件可用 `KERYNEX_E2E_STORAGE_CA` 指定测试文件域名的受信 CA 文件。该设置只影响测试存储请求。

### 阿里云 OSS

选择 `media.provider: oss` 时设置 `media.public_base_url` 为公开头像地址前缀，例如 `https://files.example.org`。将以下字段放入 `media.oss`。单机模板使用 `KERYNEX_MEDIA_BASE_URL` 和 `KERYNEX_OSS_YAML`，后者为以下独立片段的绝对路径。

```yaml
region: cn-hangzhou
bucket: example-media
endpoint: https://oss-cn-hangzhou.aliyuncs.com
internal_endpoint: https://oss-cn-hangzhou-internal.aliyuncs.com
access_key: ""
secret_key: ""
```

1. 使用专用私有桶和最小权限服务身份，在私有配置中填入服务凭据。使用不带桶名的区域地址。仅在服务器能到达同地域内网时设置内网地址。客户端始终使用公网 HTTPS。
2. 仅允许匿名读取 `public/` 头像。禁止匿名列举、写入及读取 `private/`、`staging/`。限制应用身份到需要的前缀，允许签发 PUT、读元数据、读取、复制和删除。使用独立文件域名，避免与主站共享 Cookie。
3. 为桌面端实际来源设置桶 CORS，允许 PUT、GET、HEAD 和请求头 `Content-Type`、`x-oss-forbid-overwrite`。检查打包后渲染器的 Origin。禁用网关和客户端日志中的签名查询串。为 `staging/` 设置额外的过期规则。开启版本控制时，为非当前版本配置生命周期规则。
4. 客户端先请求 PrepareUpload，文件内容直接发往对象存储。直传时使用有 5 分钟时限、绑定长度与内容类型的 PUT。客户端禁止重定向，不携带业务令牌。15 分钟内调用 CompleteUpload，服务检查会话归属、长度、类型和头像文件头，按 ETag 条件复制到最终位置。直传失败时重新申请会话。

## 权限、配额与回收

- 消息附件最大 100 MiB，头像最大 5 MiB。每账号每分钟最多申请上传 30 次、请求确认 240 次、请求下载签名 120 次。上传按声明大小预扣，首笔起 24 小时限 1 GiB，放弃或失败也计入。网关通用限流另行生效。
- 新消息仅能引用发送者自己上传的私有文件及缩略图。编辑不能更换附件。下载者必须为上传者，或仍可读取对应消息。撤回、个人删除或移出群后不能再凭该消息取得链接。已签发的链接最多仍有效 5 分钟。已下载副本无法远程收回。
- 消息引用索引用于校验附件下载权限。无消息引用时，只有上传者可以申请下载链接。切换存储前请迁移对象并核对引用索引。
- 清理进程空闲时每 15 秒检查一次，每批最多 100 个任务，满批后等待 100 毫秒继续处理。首次检查在申请上传 20 分钟后，回收暂存副本和未完成上传。已确认文件至少保留 25 小时，随后回收无引用文件和已替换头像。仍有消息或头像引用的对象保留，7 天后再查。删除失败通常 15 分钟后重试。个人删除不能触发其他成员仍需使用的文件回收。监控 `media_cleanup` 到期积压和重试数。
