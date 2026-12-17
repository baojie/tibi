# tibi

[English](README.md) | 中文

**tibi**（题壁）的名字来自唐宋人在客栈、寺庙、驿站墙上题诗的习惯：写在墙上，路过的人都能读。它是一个自己架设的图床兼文本分享服务：在任何程序里把图片、截图、代码或文件发给它，拿到一个可以分享的链接。

一个 Go 程序，一个 SQLite 数据库文件，上传的文件放在本地硬盘或 S3 兼容的对象存储里。不用注册账号，没有 JavaScript 框架，也不向外回传任何数据。

## 能做什么

- **图片**：PNG、JPEG、GIF、WebP、AVIF；默认去掉照片里的元数据（包括拍摄位置）；自动生成缩略图；iPhone 的 HEIC 照片转换后可以直接看。有可以嵌入网页的直链（`/aZ3k9QxP.png`）。
- **文本和代码**：自动识别语言并高亮，渲染 Markdown，自动转换 GBK 等旧编码；很长的日志在页面上只显示一部分，点一下看全文。
- **任意文件**：视频和音频直接在页面上播放，可以拖动进度；其他文件按原名下载。
- **控制分享范围**：过期时间、私有条目、自定义短链接、阅后即焚、限时分享链接、合集（相册）、在别人的文本上另存一份新版本。
- **端到端加密**：在你的电脑上加密，在对方的浏览器里解密；密钥在链接的 `#` 后面，不会发给服务器。
- **搜索**：搜自己传过的文本，支持中文。
- **多用户**：一个服务给家人、几个同事一起用，由管理员添加；条目、空间上限和 token 各自分开，不开放注册。
- **控制费用**：用对象存储时可以限制每天的流量、防盗链、给用户和 token 设空间上限；有 Prometheus 指标；可以整体导出、导入。
- **断点续传**：几个 GB 的大文件也能传（tus 协议）。
- **默认安全**：用户上传的内容不会在浏览器里执行（HTML、SVG、JS 只当文本显示或下载），有严格的 CSP，不让搜索引擎收录。

## 客户端

命令行（`tibi up photo.png`、`cat log | tibi paste`）、curl、网页（按 Ctrl+V 贴截图）、Chrome 扩展、Android App（在系统分享菜单里选 tibi）、ShareX、Flameshot、PicGo、看图软件 ACDSeeN，以及通过 MCP 接入的 AI 助手（`tibi mcp`）。见 [docs/CLIENTS.md](docs/CLIENTS.md)（英文）。

## 安装

**要在自己的服务器上架设，照 [中文安装指南](docs/INSTALL.zh.md) 一步步做**：从一台 Ubuntu 服务器开始，包括 nginx、HTTPS、多用户、备份、升级和卸载。

程序、`.deb` 安装包和校验和在[发布页](https://github.com/baojie/tibi/releases)；Docker 镜像是 `ghcr.io/baojie/tibi`；macOS 和 Linux 可以用 Homebrew：`brew install baojie/tap/tibi`；有 Go 环境也可以 `go install github.com/baojie/tibi/cmd/tibi@latest`。全部配置项见 [docs/DEPLOY.md](docs/DEPLOY.md)（英文）。

## 快速试用（从源码）

```sh
go build -o tibi ./cmd/tibi

export TIBI_DATA_DIR=./data TIBI_BASE_URL=http://127.0.0.1:8070
./tibi admin token create --name laptop --scopes upload --config ""   # token 只显示这一次
./tibi serve --config "" &

./tibi login                      # 填服务器网址和 token
./tibi up photo.png               # → http://127.0.0.1:8070/aZ3k9QxP
echo hello | ./tibi               # 也可以从标准输入读
curl -H "Authorization: Bearer $TOKEN" --data-binary @file.bin \
     "http://127.0.0.1:8070/api/v1/items?filename=file.bin"
```

## 存储后端

上传的文件默认放在服务器本地硬盘（`data_dir/blobs`），也可以放到 S3 兼容的对象存储。数据库始终留在服务器上。

```toml
# /etc/tibi/server.toml
[storage]
backend = "s3"          # "fs" 是本地硬盘，默认值，文件在 data_dir/blobs

[storage.s3]
endpoint = "s3.us-west-004.backblazeb2.com"
region = "us-west-004"
bucket = "my-tibi"
use_path_style = false
```

| | `endpoint` | `region` | `use_path_style` | 实测过吗 |
|---|---|---|---|---|
| 本地硬盘 | — | — | — | 实测过 |
| AWS S3 | `s3.us-east-1.amazonaws.com` | `us-east-1` | `false` | 未实测，接口相同 |
| Backblaze B2 | `s3.us-west-004.backblazeb2.com` | `us-west-004` | `false` | 实测过 |
| Cloudflare R2 | `<账户 ID>.r2.cloudflarestorage.com` | `auto` | `false` | 未实测，接口相同 |
| MinIO | `http://127.0.0.1:9000` | `us-east-1` | `true` | 实测过 |
| 阿里云 OSS | `s3.oss-cn-hangzhou.aliyuncs.com` | `cn-hangzhou` | `false` | **未实测**，先看[注意事项](docs/INSTALL.zh.md#国内用户怎么选) |

`endpoint` 和 `region` 都换成你自己的地域，存储桶要设成**私有**。密钥放在环境变量里；用 `.deb` 安装的写进 `/etc/tibi/env`（权限 0640，属主 `root:tibi`）：

```sh
TIBI_S3_ACCESS_KEY=…
TIBI_S3_SECRET_KEY=…
```

tibi 每次启动都会试着写入、读取、删除一个小文件，失败就不启动，所以密钥或桶名写错了，看日志马上就知道。

本地硬盘上已经有文件的话：先填好 `[storage.s3]`，`backend` 仍留着 `"fs"`，运行下面的命令复制过去，再改成 `"s3"` 并重启。原来的链接不变：

```sh
sudo -u tibi sh -c 'set -a; . /etc/tibi/env; tibi admin blobs migrate --to s3'
```

更多内容见 [docs/DEPLOY.md](docs/DEPLOY.md#blob-storage)（英文）：B2 的详细步骤、存储桶的版本控制、让浏览器直接从对象存储下载、限制流量费用。

## 链接格式

| 链接 | 含义 |
|---|---|
| `/{id}` | 查看页面 |
| `/{id}.{ext}` | 原始文件（可嵌入网页） |
| `/{id}/raw` | 原始文件 |
| `/{id}/dl` | 下载 |
| `/c/{id}` | 合集 |
| `/s/{slug}` | 自定义短链接 |

## 文档

除了安装指南，其他文档目前是英文。

| | |
|---|---|
| [docs/INSTALL.zh.md](docs/INSTALL.zh.md) | 中文安装指南 |
| [docs/DEPLOY.md](docs/DEPLOY.md) | 安装、配置、存储、限额、监控、备份 |
| [docs/CLIENTS.md](docs/CLIENTS.md) | 命令行和各种客户端 |
| [docs/API.md](docs/API.md) | HTTP API（由 [api/openapi.yaml](api/openapi.yaml) 生成，服务上也有一份：`/api/v1/openapi.yaml`） |
| [docs/SECURITY.md](docs/SECURITY.md) | 安全模型、端到端加密能防什么和不能防什么、怎么报告漏洞 |
| [CONTRIBUTING.md](CONTRIBUTING.md) | 编译、测试、参与修改 |
| [CHANGELOG.md](CHANGELOG.md) | 各版本的变化 |

## 开发

```sh
go test ./...                 # 全部测试，用本地硬盘
scripts/test-s3.sh ./...      # 再用 S3 兼容存储测一遍（需要 Docker）
scripts/e2e/run.sh            # 浏览器测试：上传页、解密、Chrome 扩展
android/scripts/emulator-test.sh   # 在模拟器上测 Android App
```

## 许可证

tibi 是自由软件，采用 [GNU Affero 通用公共许可证 v3.0](LICENSE)（AGPL-3.0-only）：你可以运行、研究、修改和分发它；如果把修改过的版本作为服务提供给别人用，必须向他们提供源代码。

附带的第三方代码：[highlight.js](https://highlightjs.org/) 11.11.1（BSD-3-Clause，`web/static/vendor/highlight.LICENSE`），用来在浏览器里高亮解密后的文本。
