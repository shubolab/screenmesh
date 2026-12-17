# ScreenMesh

ScreenMesh 通过自建的 Linux SSH 中转机，把不同网络里的 Windows 电脑和 Mac 放进同一张设备列表。连接 Windows 时自动使用 **RDP**，连接 Mac 时使用系统自带的 **屏幕共享**。

| 版本 | Windows x64 | macOS 通用版 |
| --- | --- | --- |
| 跨平台预览版 | [下载 EXE](https://vibecodingworks.github.io/.github/?latest=screenmesh/windows-x64-preview) | [下载 DMG](https://vibecodingworks.github.io/.github/?latest=screenmesh/macos-preview) |
| macOS 稳定版 | — | [下载 DMG](https://github.com/vibecodingworks/screenmesh/releases/latest/download/ScreenMesh-macOS-Universal.dmg) |

跨平台连接时，两端请安装**同一版本的预览版**，使用同一台 Linux 中转机的同一个 SSH 账户。Windows 和 Mac 都能发起连接。从 Mac 连接 Windows 需要安装微软的 Windows App。Windows 家庭版只能发起连接。两台 Mac 之间的屏幕共享可以使用稳定版。

[跨平台安装与连接说明](https://github.com/vibecodingworks/screenmesh/blob/v0.5.0-rc.1/README.md) · [发布记录与校验和](https://github.com/vibecodingworks/screenmesh/releases)

![ScreenMesh 跨平台预览版的设备列表，同时显示 Windows 的「连接 RDP」和 Mac 的「远程控制」](https://raw.githubusercontent.com/vibecodingworks/screenmesh/v0.5.0-rc.1/docs/images/screenmesh.png)

*跨平台预览版使用示例设备和网络数据。*

## macOS 稳定版使用说明

支持 macOS 13 及以上的 Intel 和 Apple 芯片 Mac。打开 DMG，将 ScreenMesh 拖入「应用程序」文件夹。当前版本使用本地临时签名，未经 Apple 公证。

[查看 macOS 稳定版界面截图](docs/images/screenmesh.png)（设备和网络状态均为示例）。

ScreenMesh 是一个用 SwiftUI、AppKit 和 Go 构建的 macOS Universal App。两台 Mac 使用同一个应用，分别通过 OpenSSH 登录同一个 Linux 账户。首次连接时，应用会自动上传适合该服务器架构的中转程序。无需在 Linux 上安装常驻服务，也无需向公网开放 VNC 端口。

## 快速开始

1. 在两台 Mac 上打开 ScreenMesh，输入同一个 Linux 账户的 SSH 地址。例如 `user@relay.example.com:2222` 或本机 SSH 配置中的别名 `homelab`。两端可以使用各自的密钥。第一次连接时请核对主机指纹。
2. 在被控 Mac 上打开「系统设置 → 通用 → 共享 → 屏幕共享」，指定允许登录的用户，并在 ScreenMesh 中打开「允许本机被控」。
3. 在两端点击「连接」。主控 Mac 的「在线设备」列表会显示被控 Mac。若刚刚更改系统共享设置，可点击刷新按钮。
4. 选择转发模式，点击设备旁的「远程控制」，在系统屏幕共享窗口中使用被控 Mac 的账户登录。结束时先关闭系统屏幕共享窗口，再点击 ScreenMesh 的「停止转发」，让 macOS 有机会正常结束虚拟显示器会话。

两端需要保持在线。设备发现范围由 Linux 账户决定，请只与自己信任的设备共用该账户。

| 模式 | 使用场景 | 网络与权限 |
| --- | --- | --- |
| 兼容转发 | Intel 或 Apple 芯片的 Mac，使用标准屏幕共享 | 通过 SSH 转发 TCP，主控端只监听随机回环端口 |
| UDP 转发 | 用「标准」屏幕共享，适合 Intel 和 Apple 芯片混用 | 用户态加密隧道，免管理员授权。每端独立尝试 IPv6、IPv4 和 SSH 备用通道 |
| UDP 转发 + 苹果高性能（实验性） | 双方使用支持的 Apple 芯片 Mac，在系统里选「高性能」 | 双方授权临时网卡。先验证虚拟地址、路由以及远端 RFB 握手，再打开系统屏幕共享 |

标准 UDP 需要两端使用 ScreenMesh 0.4 或更新版本。苹果高性能需要两端都升级至 0.4.1 或更新版本，可在窗口标题旁核对。主控端勾选「苹果高性能（实验性）」后，在系统屏幕共享里选择「高性能」。先用单台虚拟显示器试连。两端均需使用 Apple 芯片及 macOS 14 或更高版本，能双向传输 UDP 5900–5902。Apple 建议单台 4K 显示器使用 75 Mbps 带宽，且网络需保持低延迟，详见 [Apple 高性能屏幕共享要求](https://support.apple.com/zh-cn/guide/remote-desktop/apdf8e09f5a9/mac)。

### 临时网卡与授权

首次发起高性能连接时，两台 Mac 分别通过系统弹窗授权 ScreenMeshEngine 创建临时网卡。每次停止转发都会关闭本次网卡。两端保持原有中转连接且控制方向不变时，可在停止后 10 分钟内复用本机的辅助进程。ScreenMesh 不保存管理员密码，不安装常驻服务。

点击「结束授权」可立即关闭本机空闲的辅助进程。空闲超时、断开中转机、退出应用或切换高性能控制方向也会结束原授权。需要完全避开管理员弹窗时，使用「兼容转发」，或选择「UDP 转发」并取消勾选高性能，系统屏幕共享选「标准」。

### 连接排查

- 屏幕共享服务在线只说明 Mac 返回了 RFB 握手。系统仍会验证被控 Mac 的登录账户及远程访问权限。
- 当系统显示「屏幕共享」由「远程管理」接管时，请在被控 Mac 上确认该账户已获「观察」和「控制」权限。也可以在确认不再需要远程管理后改用系统屏幕共享。两种系统服务不能同时开启。参考 [Apple 的权限说明](https://support.apple.com/zh-cn/guide/remote-desktop/apd84ce53cb/mac) 和 [共享设置](https://support.apple.com/zh-cn/guide/mac-help/mh11848/mac)。
- 如果显示与 127.0.0.1 的连接失败，检查被控账户和共享权限，再点「停止转发」重新发起连接。本地端口只接受本机连接。旧登录框尚未关闭时，0.4 允许同一设备在当前会话中重试。
- 高性能重连时，请从设备列表重新点击「远程控制」。0.4.1 每次连接会轮换地址，避免旧会话的流量干扰新连接。请勿从系统的最近连接记录打开旧的虚拟地址。
- 任意一端显示「SSH 备用」时，公网 UDP 没有全程建立。高性能模式会限制 SSH 中等待确认的数据量，拥塞时可能丢帧。若操作延迟明显，先用单屏并降低实际分辨率。HiDPI 的「看起来像 1920 × 1080」仍可能传输 4K 画面。

## 系统要求

- Mac 运行 macOS 13 或更高版本。
- 中转机运行 Linux，支持 x86_64 或 ARM64。账户可通过 SSH 执行命令、写入并运行用户缓存中的程序。系统需要 `sh`、`gzip` 和 `sha256sum` 等常用工具。
- 兼容模式下，SSH 加密在中转机终止，请使用可信服务器。UDP 模式使用 WireGuard 保护两端间的流量。中转机会尝试使用 UDP 65526，端口已占用时会选择临时端口。
- 苹果高性能模式在 `10.239.85.0/24` 中选择一对临时点对点地址。若与现有网络冲突，请使用兼容或标准 UDP 转发。

中转程序缓存于 Linux 用户的 `~/.cache/screenmesh-v3/`，随 SSH 会话启动和退出。全部设备下线后可以清理这个目录。

## 构建

在 Mac 上安装 Apple 命令行工具、支持 Intel 和 Apple 芯片的 macOS SDK，以及 Go 1.27.3 工具链。

```sh
git clone https://github.com/vibecodingworks/screenmesh.git
cd screenmesh
./build.sh
open dist/ScreenMesh.app
```

构建脚本将两个架构的 Linux 程序打包进应用，使用本地临时签名。构建产物位于 `dist/`，中间文件位于 `.build/`。

## 发布

将版本标签推送到 GitHub 即可发布。例如，在要发布的提交上执行

```sh
git tag v0.4.2
git push origin v0.4.2
```

[GitHub Actions](https://github.com/vibecodingworks/screenmesh/actions/workflows/release.yml) 会从标签读取版本号，运行 Go 测试，构建并挂载验证 Universal DMG，检查主程序和引擎的双架构及签名。全部通过后，工作流会创建 GitHub Release，附上 DMG 和 SHA-256 校验文件。

支持 `v0.4.2` 和 `0.4.2` 格式。带后缀的标签（如 `v0.4.2-rc.1`）会发布为预发布版，保留现有稳定版下载链接。请为每次发布使用新标签。

只想试打包时，在 Actions 页选择 **Run workflow**，可选填版本号。手动运行仅生成保留 7 天的构建产物。也可以在本机执行 `./build.sh` 后运行 `./scripts/package-dmg.sh`，在 `dist/` 下取回 DMG 和校验文件。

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

若要明确验证公网 UDP，可对 TestViaSSH 设置 SCREENMESH_DIRECT=1，要求两个端点实际通过 UDP 传输，且 SSH 上没有业务载荷。可单独设置 SCREENMESH_FALLBACK=1 强制备用通道。公网测试对丢包敏感，单个数据报丢失就会报告超时。

如需验证临时网络接口，请确保本机屏幕共享能返回 RFB 握手。执行以下命令并在系统弹窗中授权。测试将连续建立两次连接，每次通过新建的真实虚拟网卡和隔离网络栈验证握手与三个 UDP 端口，同时检查第二次是否复用授权。无需登录桌面。

```sh
export SCREENMESH_HELPER="$app/Helpers/ScreenMeshEngine"
(cd engine && GOTOOLCHAIN=go1.27.3 go test -run TestInterface -count=1 -v -timeout=180s .)
```

第三方组件的许可说明见 [NOTICE.txt](NOTICE.txt)。
