# 在自己的服务器上安装 tibi

这份指南从一台 Ubuntu 服务器开始，一步步装好 tibi：用自己的域名打开、能上传、有备份。会用终端就够，不需要懂 Go。

照做大约半小时。命令里的 `tibi.example.com` 都换成你自己的域名。

**需要准备**

- 一台 Ubuntu 24.04 或 22.04 的服务器，能用 `sudo`。1 核 CPU、1 GB 内存够用。
- 一个域名（子域名即可），DNS 里加好 A 记录，指向服务器的 IP。服务器没有 IPv6 就不要加 AAAA 记录。
- 防火墙（包括云服务商控制台里的）放行 TCP 80 和 443。

**先认识三个词**

- **条目**：你上传的一个文件或一段文字，每个条目有一个链接。谁拿到链接谁就能打开，除非设成私有。
- **token**：一串以 `tibi_` 开头的密钥，上传和管理时用，相当于密码。tibi 没有网页注册和登录。
- **用户**：token 的主人。一个用户可以有多个 token，比如手机一个、电脑一个。不同用户互相看不到对方的列表。

## 1. 下载并核对

在服务器上运行。版本号到[发布页](https://github.com/baojie/tibi/releases)看最新的：

```sh
VER=0.2.0
ARCH=$(dpkg --print-architecture)      # amd64 或 arm64
cd /tmp
curl -fLO https://github.com/baojie/tibi/releases/download/v$VER/tibi_${VER}_linux_$ARCH.deb
curl -fLO https://github.com/baojie/tibi/releases/download/v$VER/checksums.txt
sha256sum -c --ignore-missing checksums.txt
```

最后一条要显示 `tibi_…_linux_….deb: OK`。不是 `OK` 就删掉重新下载，不要安装。

## 2. 安装

```sh
sudo apt update
sudo apt install --no-install-recommends ./tibi_${VER}_linux_$ARCH.deb \
     libheif-examples libheif-plugin-libde265
```

后两个小工具把 iPhone 照片（HEIC）转成浏览器能看的 JPEG。`--no-install-recommends` 不能省，否则会装上另一套功能相同的工具，多占约 150 MB 硬盘。

如果看到一行 `Download is performed unsandboxed as root`，不用管，不影响安装。

装好后有这些东西：

| 位置 | 是什么 |
|---|---|
| `/usr/bin/tibi` | 程序，服务端和命令行客户端是同一个 |
| `/etc/tibi/server.toml` | 配置文件 |
| `/var/lib/tibi/` | 全部数据：数据库 `tibi.db`、上传的文件 `blobs/`、分享链接的签名密钥 `secret.key` |
| 系统服务 `tibi` | 以专门的系统用户 `tibi` 运行，只监听本机 8070 端口 |

## 3. 改配置

```sh
sudo nano /etc/tibi/server.toml
```

至少改 `base_url`，写你的完整网址，要带 `https://`，末尾不要斜杠。硬盘小的服务器再调低两个上限，并让条目默认到期删除。**`[storage]` 上面的部分**改成这样：

```toml
listen = "127.0.0.1:8070"
base_url = "https://tibi.example.com"
data_dir = "/var/lib/tibi"
default_expires = "30d"              # 默认保留 30 天；写 "never" 则永久保留
max_upload_bytes = 52428800          # 普通上传的单文件上限：50 MB
max_resumable_bytes = 209715200      # 大文件（断点续传）的上限：200 MB；不写则是 2 GB
blob_delivery = "proxy"
convert_heic = true
heic_converter = "auto"
default_locale = "zh-CN"              # 浏览器没说明语言时，网页用中文
```

- `max_resumable_bytes` 和 `default_locale` 原来没有，要自己加。**必须加在 `[storage]` 那一行的上面**，加在下面不起作用。
- `default_expires` 只管上传时没指定期限的条目，单个条目可以另选期限。

启动，并设成开机自动运行：

```sh
sudo systemctl enable --now tibi
curl http://127.0.0.1:8070/healthz
```

看到 `ok` 就是启动了。没有的话看日志：`sudo journalctl -u tibi -n 30`。

再给自己设一个总量上限，避免硬盘被写满（第一个用户叫 `owner`，就是你）：

```sh
df -h /var/lib/tibi                                  # 看硬盘还剩多少
sudo -u tibi tibi admin user quota owner 2GiB
```

这里的 `sudo -u tibi` 不能省：管理命令要以 `tibi` 这个系统用户运行，否则新建的文件服务可能读写不了。

> **想放很多文件？** 可以把文件放到对象存储（Backblaze B2、Cloudflare R2、AWS S3 等），硬盘上只留数据库，见[附录 A](#附录-a文件放到对象存储)。可以现在就配，也可以以后再搬。

## 4. 域名和 HTTPS

装 nginx（已经有就跳过）和申请证书的工具：

```sh
sudo apt install nginx certbot
```

下面只**新增一个**配置文件，不动服务器上已有的网站。

### 4.1 先让 80 端口认识这个域名

```sh
sudo mkdir -p /var/www/letsencrypt
sudo nano /etc/nginx/sites-available/tibi
```

写入：

```nginx
server {
    listen 80;
    listen [::]:80;
    server_name tibi.example.com;

    location /.well-known/acme-challenge/ { root /var/www/letsencrypt; }
    location / { return 301 https://$host$request_uri; }
}
```

启用：

```sh
sudo ln -s /etc/nginx/sites-available/tibi /etc/nginx/sites-enabled/tibi
sudo nginx -t && sudo systemctl reload nginx
```

`nginx -t` 报错时，`&&` 后面的重新加载不会执行，已有网站不受影响。

### 4.2 申请证书

```sh
sudo certbot certonly --webroot -w /var/www/letsencrypt -d tibi.example.com \
     --deploy-hook "systemctl reload nginx"
```

第一次用会问邮箱和是否同意条款。证书 90 天到期，certbot 会自动续期，续完自动让 nginx 换上新证书。

### 4.3 看 443 端口现在归谁

```sh
sudo grep -rnE "ssl_preread|proxy_protocol" /etc/nginx/
```

- **没有任何输出**：绝大多数服务器是这种，照 4.4 做。
- **有输出**：这台服务器在 443 上按域名分流（常见于和代理软件共用 443），照 4.5 做。

### 4.4 打开 HTTPS（普通情况）

再次编辑 `/etc/nginx/sites-available/tibi`，在文件**末尾添加**：

```nginx
server {
    listen 443 ssl;
    listen [::]:443 ssl;
    server_name tibi.example.com;

    ssl_certificate     /etc/letsencrypt/live/tibi.example.com/fullchain.pem;
    ssl_certificate_key /etc/letsencrypt/live/tibi.example.com/privkey.pem;

    client_max_body_size 60m;          # 要比 max_upload_bytes 大一点
    proxy_read_timeout 300s;

    location / {
        proxy_pass http://127.0.0.1:8070;
        proxy_http_version 1.1;
        proxy_set_header Host $host;
        proxy_set_header X-Forwarded-For $remote_addr;
        proxy_set_header X-Forwarded-Proto $scheme;
    }
}
```

```sh
sudo nginx -t && sudo systemctl reload nginx
curl https://tibi.example.com/healthz
```

看到 `ok` 就通了，跳到第 5 步。

### 4.5 打开 HTTPS（443 已按域名分流）

这种服务器上，443 由 nginx 的 `stream` 部分接收，再按域名转给不同的本机端口；网站监听的是本机端口，**不能再写 `listen 443`**，否则端口冲突，nginx 重启后起不来，所有网站一起断。`nginx -t` 查不出这个错误，所以要自己看清楚。

先看已有网站是怎么写的：

```sh
sudo grep -rnE "^\s*(listen|server_name|set_real_ip_from|real_ip_header)\b" /etc/nginx/
sudo grep -rn -A12 "ssl_preread_server_name" /etc/nginx/
```

把 4.4 那段加到文件末尾，但两行 `listen` 换成**和已有网站一模一样**的写法。例如已有网站写的是：

```nginx
    listen 127.0.0.1:4443 ssl http2 proxy_protocol;
```

tibi 也写这一行，端口和后面的词都照抄。

再看第二条命令显示的 `map`：里面有一行 `default`。如果 `default` 指向的就是已有网站的那个端口，tibi 的域名会自动走到那里，不用改；如果不是，在 `map` 里加一行，指向那个端口：

```nginx
    tibi.example.com   127.0.0.1:4443;
```

改之前先备份，改完先检查再加载：

```sh
sudo cp -a /etc/nginx /root/nginx-backup-$(date +%F)
sudo nginx -t && sudo systemctl reload nginx
curl https://tibi.example.com/healthz
```

最后打开原来的几个网站，确认都正常。

## 5. 给自己建 token

```sh
sudo -u tibi tibi admin token create --name my-laptop --scopes upload,delete,read_private
```

屏幕上那串 `tibi_…` **只显示这一次**，马上存进密码管理器。丢了就吊销，重新建一个。

`--scopes` 是权限：

| 权限 | 能做什么 |
|---|---|
| `upload` | 上传，看自己的列表 |
| `delete` | 删除 |
| `read_private` | 打开自己名下的所有私有条目 |
| `admin` | 能操作所有用户的条目，一般用不到，不要给别人 |

手机、浏览器扩展这类容易丢的地方，单独建一个只有 `upload` 的 token。

## 6. 试传一次

**浏览器**：打开 `https://tibi.example.com/upload`，粘贴 token（浏览器会记住），然后拖一个文件进去，或者按 Ctrl+V 贴一张截图。得到的链接用手机打开试试。`/recent` 能看到传过的东西。

**命令行**：在自己的电脑上装 tibi。macOS 用 Homebrew：

```sh
brew install baojie/tap/tibi
```

Linux 装同一个 `.deb` 就行，不要启用服务；Windows 从发布页下载 zip。然后：

```sh
tibi login                     # 依次填网址和 token
echo "你好" | tibi              # 传一段文字，打印出链接
tibi up 照片.jpg                # 传一个文件
tibi up -e 1d 临时.pdf          # 只保留一天
tibi ls                        # 最近的条目
```

浏览器扩展、Android、截图软件等见 [CLIENTS.md](CLIENTS.md)（英文）。

## 7. 给别人开用户

给每个人建一个用户，再给他建 token：

```sh
sudo -u tibi tibi admin user add bob --quota 1GiB
sudo -u tibi tibi admin token create --user bob --name bob-phone --scopes upload
sudo -u tibi tibi admin user list
```

把网址和 token 用安全的方式发给对方，对方从第 6 步开始用。你们互相看不到列表，也改不了、删不掉对方的东西；拿到链接的人照常能打开。但你管着服务器，能读到所有数据。

有了第二个用户后，建 token 必须写 `--user`，给自己建就写 `--user owner`。

```sh
sudo -u tibi tibi admin token list                  # 所有 token
sudo -u tibi tibi admin token revoke bob-phone      # 吊销一个 token
sudo -u tibi tibi admin user quota bob 5GiB         # 改上限
sudo -u tibi tibi admin user disable bob            # 停用：他的 token 立即全部失效，已传的保留
sudo -u tibi tibi admin user enable bob             # 恢复
```

## 8. 备份

导出成一个文件，里面有全部条目、合集、用户、token（只有哈希，看不出原文）和签名密钥。服务不用停：

```sh
sudo install -d -o tibi -g tibi -m 700 /var/backups/tibi
sudo -u tibi tibi admin export --out /var/backups/tibi/tibi-$(date +%F).tar.zst
```

**备份要拿到别的机器上**，留在同一块硬盘上防不了硬盘坏。在自己的电脑上运行（文件名换成实际的）：

```sh
ssh 你的服务器 "sudo cat /var/backups/tibi/tibi-2026-01-31.tar.zst" > tibi-2026-01-31.tar.zst
```

备份里有私有内容，要收好。它差不多和全部文件一样大，硬盘小的话拿走后就从服务器上删掉。

**恢复**到一台新服务器：先做完第 1–4 步，**不要上传任何东西**，把备份放到新服务器的 `/var/lib/tibi/` 下，然后：

```sh
sudo chown tibi: /var/lib/tibi/tibi-2026-01-31.tar.zst
sudo systemctl stop tibi
sudo -u tibi tibi admin import /var/lib/tibi/tibi-2026-01-31.tar.zst
sudo systemctl start tibi
sudo rm /var/lib/tibi/tibi-2026-01-31.tar.zst
```

原来的链接和 token 都照常能用。域名要和以前一样，所以记得把 DNS 指向新服务器。

## 9. 升级

照第 1 步下载新版本并核对，然后：

```sh
sudo systemctl stop tibi
sudo cp -a /var/lib/tibi/tibi.db /var/lib/tibi/tibi.db.bak      # 留一份数据库
sudo apt install --no-install-recommends ./tibi_${VER}_linux_$ARCH.deb
sudo systemctl start tibi
tibi version
curl https://tibi.example.com/healthz
```

- 如果 `apt` 问配置文件要用哪个版本，直接回车，保留你自己的。
- 数据库会自动升级。从 0.1.x 升上来，原有的 token 和条目都归 `owner`，token 照常能用。
- 升级前看一眼 [CHANGELOG](../CHANGELOG.md)。想退回旧版本，先看 [DEPLOY.md](DEPLOY.md#several-users) 里的 “Rolling back”。

## 10. 卸载

```sh
sudo apt purge tibi
sudo rm /etc/nginx/sites-enabled/tibi /etc/nginx/sites-available/tibi
sudo nginx -t && sudo systemctl reload nginx
sudo certbot delete --cert-name tibi.example.com
```

到这里数据还在 `/var/lib/tibi/`，重新安装就能接着用。**确定不要了**再删，删了就找不回来：

```sh
sudo rm -rf /var/lib/tibi /var/backups/tibi /etc/tibi
sudo deluser --system tibi
```

## 常见问题

**打开网站显示 502 Bad Gateway。** nginx 正常，tibi 没在运行。看 `sudo systemctl status tibi` 和 `sudo journalctl -u tibi -n 30`，多半是配置文件写错了，日志里会说哪一行。

**申请证书失败。** 多半是域名还没指向这台服务器，或 80 端口没放行。用 `getent hosts tibi.example.com` 看域名解析到哪个 IP。域名有 AAAA 记录而服务器没有 IPv6，也会失败，删掉那条记录。

**上传时报 413。** 看返回的内容：是 nginx 的网页，说明 `client_max_body_size` 太小；是 tibi 的提示，说明超过了单文件上限或用户的总量上限，提示里有具体数字。

**上传时报 401。** token 抄错了、被吊销了，或者用户被停用了。用 `sudo -u tibi tibi admin token list` 看状态。

**链接打开是 `http://localhost:8070/…`。** `base_url` 没改，改完 `sudo systemctl restart tibi`。

**改了配置没反应。** 要重启：`sudo systemctl restart tibi`。还没用的话，看是不是写到了 `[storage]` 下面。

**硬盘快满了。** `sudo -u tibi tibi admin stats` 看用了多少。`tibi ls` 找出不要的，`tibi rm ID` 删掉。删除的条目一天后才真正清出硬盘。长期的办法是缩短 `default_expires`、设用户上限，或改用对象存储。

**删掉的文件，别人还能打开一会儿。** 浏览器和 CDN（比如 Cloudflare）会把公开的文件存一段时间，默认最多 1 小时，过后自然失效。想缩短，在 `server.toml` 里加 `public_max_age = 600`（单位秒）后重启。用了 Cloudflare 而且急着撤下的，到 Cloudflare 后台按网址清缓存。私有条目从来不会被缓存。

**会被搜索引擎收录吗？** 不会，tibi 要求搜索引擎不收录。但链接等于钥匙，拿到的人都能看。不想这样就设成私有（`tibi up -p`），或加密上传（`tibi up --encrypt`），加密后连服务器上也看不到内容。

## 附录 A：文件放到对象存储

数据库始终留在服务器上，只有上传的文件放到对象存储。几家的写法：

| | `endpoint` | `region` | `use_path_style` | 实测过吗 |
|---|---|---|---|---|
| Backblaze B2 | `s3.us-west-004.backblazeb2.com` | `us-west-004` | `false` | 实测过 |
| MinIO（自己架设） | `http://127.0.0.1:9000` | `us-east-1` | `true` | 实测过 |
| AWS S3 | `s3.us-east-1.amazonaws.com` | `us-east-1` | `false` | 未实测，接口相同 |
| Cloudflare R2 | `<账户 ID>.r2.cloudflarestorage.com` | `auto` | `false` | 未实测，接口相同 |
| 阿里云 OSS | `s3.oss-cn-hangzhou.aliyuncs.com` | `cn-hangzhou` | `false` | **未实测** |

### 国内用户怎么选

- **服务器在国外**：选 B2 或 R2，离服务器近的地域。浏览器只和你的服务器打交道，访问者能不能直接连上对象存储没有关系（前提是 `blob_delivery` 保持 `"proxy"`）。
- **服务器在国内**：连国外的对象存储往往又慢又不稳。硬盘够就用本地硬盘，最省事；家里或公司有 NAS、空闲机器，可以架 MinIO。
- **阿里云 OSS**：还没有人用 tibi 在真正的 OSS 上跑过，下面几条是根据官方文档整理的。想试的话先用空的存储桶，别放重要文件：
  - `endpoint` 要用 `s3.oss-地域.aliyuncs.com`，不是平常的 `oss-地域.aliyuncs.com`；服务器在同一地域时用内网地址 `s3.oss-地域-internal.aliyuncs.com`。必须走 HTTPS，不要写 `http://`。
  - `use_path_style` 必须是 `false`。
  - 存储桶不要开版本控制，否则删掉的文件可能还占着空间、继续计费。
  - tibi 只能通过上面那种 `aliyuncs.com` 地址连存储桶，不支持给存储桶绑定的自有域名。有说法称较新的账号在中国内地地域必须用自有域名，我们在阿里云文档里没能核实；如果你的账号是这样，tibi 暂时用不了。

### 配置步骤

以 Backblaze B2 为例，其他几家照上表换掉 `endpoint`、`region` 和 `use_path_style`。

1. 建一个**私有**的存储桶，记下页面上的 Endpoint，比如 `s3.us-west-004.backblazeb2.com`，中间的 `us-west-004` 就是 region。
2. 建一个只能读写这个桶的 Application Key，得到 keyID 和 applicationKey。
3. 密钥写进单独的文件：

   ```sh
   sudo install -o root -g tibi -m 640 /dev/null /etc/tibi/env
   sudo nano /etc/tibi/env
   ```

   ```
   TIBI_S3_ACCESS_KEY=你的keyID
   TIBI_S3_SECRET_KEY=你的applicationKey
   ```

4. `/etc/tibi/server.toml` **末尾**加上（`backend` 先不要改）：

   ```toml
   [storage.s3]
   endpoint = "s3.us-west-004.backblazeb2.com"
   region = "us-west-004"
   bucket = "你的桶名"
   use_path_style = false
   ```

5. 把已经传过的文件搬过去（还没传过东西也可以运行，顺便检查密钥对不对）：

   ```sh
   sudo -u tibi sh -c 'set -a; . /etc/tibi/env; tibi admin blobs migrate --to s3'
   ```

6. 把 `[storage]` 下面的 `backend = "fs"` 改成 `backend = "s3"`，重启：

   ```sh
   sudo systemctl restart tibi
   sudo journalctl -u tibi -n 5
   ```

   tibi 启动时会试写一个小文件，密钥或桶名不对，日志里会直接说。

用了对象存储以后，所有 `tibi admin …` 命令都要先读密钥，写成：

```sh
sudo -u tibi sh -c 'set -a; . /etc/tibi/env; tibi admin user list'
```

搬完确认旧链接都能打开后，`/var/lib/tibi/blobs/` 可以删掉腾地方。对象存储按流量收费，想设每天的流量上限，见 [DEPLOY.md](DEPLOY.md#limits-and-cost-control) 的 `max_total_bytes_per_day`。
