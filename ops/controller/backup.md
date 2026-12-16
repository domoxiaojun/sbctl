# 主控备份与隔离恢复

以下命令在主控宿主机使用同一版 `sbctl`。`server.host.toml` 中的路径指向宿主机文件。备份短暂串行控制库写入以固定两个 WAL 读快照，随后业务可继续写入。清单用主密钥认证两个数据库的摘要并保存运行设置。数据库包含管理数据和流量明细，备份目录仅备份操作账号可读。异地副本应放在加密存储中，主密钥 `/opt/sbctl/config/master.key` 独立保管。节点上的配置、证书私钥和 `/var/lib/sing-box/sbctl` 属于各 VPS 的状态卷，需要另行保存。复制节点卷时使用一致的卷快照或先停止对应节点写入。

## 创建恢复点

### 方式一：容器在线备份脚本（推荐 Compose 部署）

仓库提供了 [backup-docker.sh](backup-docker.sh)（运行 `bootstrap-controller.sh` 时会自动复制至 `/opt/sbctl/backup-docker.sh`），可在不停止容器服务的情况下调用容器内 `sbctl backup` 并将一致性快照写入宿主机 `/opt/sbctl/backups/controller`（映射自容器内 `/data/backups`）；附带 `--verify` 参数还会启动只读隔离临时容器（仅挂载单次备份目录、主密钥与隔离临时目录，不挂载任何生产写卷）对最新备份执行真实 `restore` + `doctor` 恢复演练：

```sh
sudo bash /opt/sbctl/backup-docker.sh --verify
```

脚本仅连接宿主机本地 Docker 套接字，要求同一个 Compose 项目只有一个正在运行的 `api`。自定义安装路径时指定对应的 `SBCTL_ROOT`。包括不带 `--verify` 的定时任务在内，备份前均核对 Compose 项目工作目录及实际控制库挂载，避免误操作其他目录下的同名项目。在 Docker 宿主机操作；`--verify` 从这个容器读取实际镜像 ID、备份卷与主密钥挂载，用同一镜像离线验证本次备份，不按 `.env` 中待升级的镜像或 `latest` 重新拉取。只有命令退出码为 0 且出现 `Restore dry-run verification succeeded` 才算演练通过，单独输出备份路径不代表成功。此演练不验证候选版本兼容性或远端节点状态。

新版脚本与主控镜像需配套。隔离恢复及 `doctor` 成功后，脚本才会让主控核对本地快照的清单和双库摘要并保存一份私有验证记录。记录包含恢复点时间、验证时间和本次本地恢复检查耗时；普通备份或失败的演练不会刷新它。验证模式只在成功记录后按 `--keep` 清理，失败会保留候选和原恢复点供检查，请留意备份盘空间。普通备份的保留策略不变；已验证副本被日常轮转淘汰或移除后，不再显示为可用恢复点。读健康状态时只核对记录、清单和文件头，不重新读取整个数据库。此耗时不包含异地下载、节点对账和恢复流量，不等同于灾备 RTO。

### 方式二：控制台 Web 触发

管理员可在控制台「系统与安全」页面点击「立即创建备份」（调用 `POST /api/v1/system/backup`），在配置的 `backup_dir` 目录中创建带时间戳的一致性快照并实时列出历史备份。

### 方式三：Systemd 定时备份（Docker Compose 主控）

默认 [sbctl-backup.service](sbctl-backup.service) 已配置为调用 `/opt/sbctl/backup-docker.sh --keep 14` 通过运行中的 `api` 容器创建在线备份并保留最近 14 份。如仅在非容器环境中直接使用宿主二进制：

```sh
SBCTL_CONFIG=/opt/sbctl/config/server.host.toml /opt/sbctl/bin/sbctl backup --directory /opt/sbctl/backups/controller
```

安装定时任务示例：

```sh
install -d -m 0700 -o 10001 -g 10001 /opt/sbctl/backups/controller
install -m 0644 ops/controller/sbctl-backup.service ops/controller/sbctl-backup.timer /etc/systemd/system/
systemctl daemon-reload
systemctl enable --now sbctl-backup.timer
systemctl start sbctl-backup.service
```

## 主密钥离线轮换（`rotate-key`）

先创建并验证一致备份，再停止主控 API、Worker、同步进程和定时备份，保持停机直到密钥与数据库核对完成。旧备份恢复时仍需要对应的旧密钥，请把旧密钥单独加密保存至备份过期。

默认 Compose 以 UID 10001 运行，密钥是只读的单文件挂载，不能在该挂载点原子替换文件。以下操作在 Linux 宿主机以 root 执行，使用与主控同版本的原生发行二进制。示例适用于默认安装路径。将密钥移入同一文件系统下仅 UID 10001 可写的临时目录，保持配置目录和运行时挂载权限不变。

```sh
set -eu
cd /opt/sbctl
test ! -e config/.rotation
install -d -m 0700 -o 10001 -g 10001 config/.rotation
sed -e 's|^control_db = .*|control_db = "/opt/sbctl/data/control/control.db"|' \
    -e 's|^key_file = .*|key_file = "/opt/sbctl/config/.rotation/master.key"|' \
    config/server.toml > config/.rotation/offline.toml
chown 10001:10001 config/.rotation/offline.toml
chmod 0600 config/.rotation/offline.toml
mv config/master.key config/.rotation/master.key
sudo -u '#10001' -g '#10001' env SBCTL_CONFIG=/opt/sbctl/config/.rotation/offline.toml \
    /opt/sbctl/bin/sbctl rotate-key --generate
```

轮换先保存旧密钥与含新密钥的私有恢复文件，再将敏感字段、密钥指纹和会话注销一起提交，最后切换密钥。若中途失败，保持停机，不要再次移动原密钥。检查 `config/.rotation/master.key.rotation` 是否存在。存在时排除磁盘空间或权限问题后，使用上面同一条 sudo 命令，将 `--generate` 换为 `--recover`。恢复命令依据控制库指纹选择已提交的密钥，返回 `rotated=false` 表示数据库尚未切换，可重新轮换。没有恢复文件时，密钥可能已经切换，也可能尚未开始，请用下面的检查核对。不要删除恢复文件来跳过检查。

```sh
set -eu
cd /opt/sbctl
test ! -e config/.rotation/master.key.rotation
test ! -e config/master.key
sudo -u '#10001' -g '#10001' env SBCTL_CONFIG=/opt/sbctl/config/.rotation/offline.toml \
    /opt/sbctl/bin/sbctl doctor
mv config/.rotation/master.key config/master.key
```

将 `config/.rotation/master.key.bak.*` 安全转存后清理临时配置和空目录。重新创建 API 容器，让只读挂载指向新文件，再恢复同步、Worker 和定时备份。确认旧会话失效、管理员可重新登录、订阅可读取，并创建新恢复点。

## 恢复演练

```sh
/opt/sbctl/bin/sbctl restore --from /path/to/snapshot --to /path/to/new-private-directory --key-file /path/to/separately-held/master.key
```

目标目录必须是尚未创建的新路径。命令验证清单、哈希、数据库完整性和外键，重建流量导出、库存及仅由当时已验证授权生成的已发布订阅；管理员需要重新登录，未消费的注册票据需重新签发。恢复过程不会启动 API、订阅 HTTP 服务或任务执行器。`server.toml` 在恢复全部完成后写入，引用新目录与指定的主密钥。`recovery.json` 记录恢复点时间、源版本和最后审计序号，演练配置默认关闭外部告警投递。先用这一配置运行 `doctor`，核对启用和禁用用户、未完成的撤销、节点 ID、最后账本序号及历史缺口。已发布订阅文件包含代理凭据，隔离目录只应由恢复操作账号访问。

真实切换前先隔离原主控，在任务处理和订阅对外开放前，核对恢复点之后的撤销、授权和订阅链接重置；缺少可信记录时，对受影响授权重新撤销或轮换，并确认节点回执。跨主机恢复后按实际挂载路径和服务 UID 设置所有权，订阅进程只读访问发布目录。定期从异地副本演练并记录实际恢复时长、恢复点与最近一次业务变更之间的时间差。
