# 已归档历史运维脚本（Legacy Host Scripts）

本目录保存早期**基于宿主机二进制与受限 SSH** 架构的运维脚本，**已由当前主控容器编排方案全面替代**，请勿在生产冷启动时使用：

- `prepare_control.sh`：早期用于初始化宿主 `/opt/sbctl` 二进制运行环境。现已被 [../controller/bootstrap-controller.sh](../controller/bootstrap-controller.sh)（零宿主二进制、一键自动化容器初始化与权限加固）替代。
- `verify-node.sh`：早期在主控宿主机上通过固定域名联调测试节点的验收脚本。现已由零 SSH 的内置 `sbctl acceptance`、CI 流水线 `compose-onboarding.yml` 及控制台内置在线「节点检查 / TLS 巡检」替代。
