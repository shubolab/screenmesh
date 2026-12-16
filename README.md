# ScreenMesh

通过一台 Linux 中转机，让不同网络中的 Mac 互相发现，并用 macOS 自带的「屏幕共享」远程操作。

**[下载 macOS Universal 安装包](https://github.com/shubolab/screenmesh/releases/latest/download/ScreenMesh-macOS-Universal.dmg)** · [版本说明与 SHA-256 校验文件](https://github.com/shubolab/screenmesh/releases/latest)

支持 macOS 13 及以上的 Intel 和 Apple 芯片 Mac。打开 DMG，将 ScreenMesh 拖入「应用程序」文件夹。当前版本使用本地临时签名，未经 Apple 公证。

![ScreenMesh 主窗口，展示 SSH 中转机、在线 Mac 列表和两种转发模式](docs/images/screenmesh.png)

*截图取自原生应用的预览窗口，设备和网络状态均为示例。*

ScreenMesh 是一个用 SwiftUI、AppKit 和 Go 构建的 macOS Universal App。两台 Mac 使用同一个应用，分别通过 OpenSSH 登录同一个 Linux 账户。首次连接时，应用会自动上传适合该服务器架构的中转程序。无需在 Linux 上安装常驻服务，也无需向公网开放 VNC 端口。

## 快速开始

1. 在两台 Mac 上打开 ScreenMesh，输入同一个 Linux 账户的 SSH 地址。例如 `user@relay.example.com:2222` 或本机 SSH 配置中的别名 `homelab`。两端可以使用各自的密钥。第一次连接时请核对主机指纹。
2. 在被控 Mac 上打开「系统设置 → 通用 → 共享 → 屏幕共享」，指定允许登录的用户，并在 ScreenMesh 中打开「允许本机被控」。
3. 在两端点击「连接」。主控 Mac 的「在线设备」列表会显示被控 Mac。若刚刚更改系统共享设置，可点击刷新按钮。
4. 选择转发模式，点击设备旁的「远程控制」，在系统屏幕共享窗口中使用被控 Mac 的账户登录。用完点击「停止转发」。

两端需要保持在线。设备发现范围由 Linux 账户决定，请只与自己信任的设备共用该账户。

| 模式 | 使用场景 | 网络与权限 |
| --- | --- | --- |
| 兼容转发 | Intel 或 Apple 芯片的 Mac，使用标准屏幕共享 | 通过 SSH 转发 TCP，主控端只监听随机回环端口 |
| UDP 转发 | 需要双向 UDP 的屏幕共享会话 | 两端需授权临时网络接口。优先使用原生 UDP，受限时通过 SSH 转送数据报 |

苹果的「高性能」选项要求两端均使用 Apple 芯片并运行 macOS 14 或更高版本，具体限制见 [Apple 屏幕共享类型说明](https://support.apple.com/zh-cn/guide/mac-help/mchl1883115d/mac)。

## 系统要求

- Mac 运行 macOS 13 或更高版本。
- 中转机运行 Linux，支持 x86_64 或 ARM64。账户可通过 SSH 执行命令、写入并运行用户缓存中的程序。系统需要 `sh`、`gzip` 和 `sha256sum` 等常用工具。
- 兼容模式下，SSH 加密在中转机终止，请使用可信服务器。UDP 模式使用 WireGuard 保护两端间的流量。中转机会尝试使用 UDP 65526，端口已占用时会选择临时端口。
- UDP 模式使用临时点对点地址 `10.239.85.1` 和 `10.239.85.2`。现有网络使用这两个地址时建议选择兼容转发。

中转程序缓存于 Linux 用户的 `~/.cache/screenmesh-v3/`，随 SSH 会话启动和退出。全部设备下线后可以清理这个目录。

## 构建

在 Mac 上安装 Apple 命令行工具、支持 Intel 和 Apple 芯片的 macOS SDK，以及 Go 1.27.3 工具链。

```sh
git clone https://github.com/shubolab/screenmesh.git
cd screenmesh
./build.sh
open dist/ScreenMesh.app
```

构建脚本将两个架构的 Linux 程序打包进应用，使用本地临时签名。构建产物位于 `dist/`，中间文件位于 `.build/`。

## 测试

本地测试包含地址解析、虚拟网络端口限制和回环网络上的 UDP 转发。

```sh
cd engine
GOTOOLCHAIN=go1.27.3 go test -race -count=1 -v .
```

以下集成测试从仓库根目录启动，需要先构建应用。将 `homelab` 替换为你的 SSH 别名。设备发现测试还要求本机已开启屏幕共享，它会读取 RFB 握手，不会登录桌面。

```sh
export SCREENMESH_SSH=homelab
app="$PWD/dist/ScreenMesh.app/Contents"
python3 test_discovery.py "$app/Helpers/ScreenMeshEngine" "$SCREENMESH_SSH"
export SCREENMESH_AGENTS="$app/Resources"
(cd engine && GOTOOLCHAIN=go1.27.3 go test -race -run TestViaSSH -count=1 -v -timeout=90s .)
```

如需验证临时网络接口，执行以下命令并在系统弹窗中授权。

```sh
export SCREENMESH_HELPER="$app/Helpers/ScreenMeshEngine"
(cd engine && GOTOOLCHAIN=go1.27.3 go test -run TestInterface -count=1 -v -timeout=180s .)
```

第三方组件的许可说明见 [NOTICE.txt](NOTICE.txt)。
