# 主控备份与隔离恢复

以下命令在主控宿主机使用同一版 `sbctl`。`server.host.toml` 中的路径指向宿主机文件。备份短暂串行控制库写入以固定两个 WAL 读快照，随后业务可继续写入。清单用主密钥认证两个数据库的摘要并保存运行设置。数据库包含管理数据和流量明细，备份目录仅备份操作账号可读。异地副本应放在加密存储中，主密钥 `/opt/sbctl/config/master.key` 独立保管。节点上的配置、证书私钥和 `/var/lib/sing-box/sbctl` 属于各 VPS 的状态卷，需要另行保存。复制节点卷时使用一致的卷快照或先停止对应节点写入。

## 创建恢复点

### 方式一：容器在线备份脚本（推荐 Compose 部署）

仓库提供了 [backup-docker.sh](backup-docker.sh)，可在不停止容器服务的情况下调用容器内 `sbctl backup` 并将一致性快照写入宿主机 `/opt/sbctl/backups/controller`（映射自容器内 `/data/backups`）；附带 `--verify` 参数还会立即启动临时容器对最新备份执行真实隔离 `restore` + `doctor` 恢复演练：

```sh
sudo bash ops/controller/backup-docker.sh --verify
```

### 方式二：控制台 Web 触发

管理员可在控制台「系统与安全」页面点击「立即创建备份」（调用 `POST /api/v1/system/backup`），在配置的 `backup_dir` 目录中创建带时间戳的一致性快照并实时列出历史备份。

### 方式三：宿主机二进制直接备份

```sh
SBCTL_CONFIG=/opt/sbctl/config/server.host.toml /opt/sbctl/bin/sbctl backup --directory /opt/sbctl/backups/controller
```

输出中的 `directory` 是本次备份路径。未设置 `--keep` 时保留全部备份。每日定时任务默认保留最近 14 份由同一主密钥认证的备份；需要按自己的恢复目标调整间隔和份数。部署时由 root 创建可写目录和定时器，随后用服务账号运行备份。

```sh
install -d -m 0700 -o 10001 -g 10001 /opt/sbctl/backups/controller
install -m 0644 ops/controller/sbctl-backup.service ops/controller/sbctl-backup.timer /etc/systemd/system/
systemctl daemon-reload
systemctl enable --now sbctl-backup.timer
systemctl start sbctl-backup.service
```

确保 UID 10001 能遍历父目录并读取宿主配置与主密钥。首次启用后实际核对备份产物和 `systemctl status sbctl-backup.service`。定时器运行记录可在该单元的 journal 中查看。

## 恢复演练

```sh
/opt/sbctl/bin/sbctl restore --from /path/to/snapshot --to /path/to/new-private-directory --key-file /path/to/separately-held/master.key
```

目标目录必须是尚未创建的新路径。命令验证清单、哈希、数据库完整性和外键，重建流量导出、库存及仅由当时已验证授权生成的已发布订阅；管理员需要重新登录，未消费的注册票据需重新签发。恢复过程不会启动 API、订阅 HTTP 服务或任务执行器。`server.toml` 在恢复全部完成后写入，引用新目录与指定的主密钥。`recovery.json` 记录恢复点时间、源版本和最后审计序号，演练配置默认关闭外部告警投递。先用这一配置运行 `doctor`，核对启用和禁用用户、未完成的撤销、节点 ID、最后账本序号及历史缺口。已发布订阅文件包含代理凭据，隔离目录只应由恢复操作账号访问。

真实切换前先隔离原主控，在任务处理和订阅对外开放前，核对恢复点之后的撤销、授权和订阅链接重置；缺少可信记录时，对受影响授权重新撤销或轮换，并确认节点回执。跨主机恢复后按实际挂载路径和服务 UID 设置所有权，订阅进程只读访问发布目录。定期从异地副本演练并记录实际恢复时长、恢复点与最近一次业务变更之间的时间差。
