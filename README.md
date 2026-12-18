# ScreenMesh

ScreenMesh 通过自建的 Linux SSH 中转机，把不同网络里的 Windows 电脑和 Mac 放进同一张设备列表。连接 Windows 时自动使用 **RDP**，连接 Mac 时使用系统自带的 **屏幕共享**。

| 版本 | Windows x64 | macOS 通用版 |
| --- | --- | --- |
| 跨平台预览版 | [下载 EXE](https://vibecodingworks.github.io/.github/?latest=screenmesh/windows-x64-preview) | [下载 DMG](https://vibecodingworks.github.io/.github/?latest=screenmesh/macos-preview) |
| macOS 稳定版 | — | [下载 DMG](https://github.com/vibecodingworks/screenmesh/releases/latest/download/ScreenMesh-macOS-Universal.dmg) |

预览版按平台分别更新。跨平台连接需要双方使用 0.5.0 系列或更新版本。两台 Mac 之间的屏幕共享也可以使用稳定版。

[发布记录与 SHA-256 校验文件](https://github.com/vibecodingworks/screenmesh/releases) · [macOS 0.4.1 稳定版使用说明](https://github.com/vibecodingworks/screenmesh/blob/v0.4.1/README.md)

![ScreenMesh 共用界面，包含 Mac、Windows 和关闭被控的设备](docs/images/screenmesh.png)

*截图使用示例设备和网络数据。右上角的毫秒数是 SSH 设备列表查询耗时，无法用它推算屏幕端到端延迟。*

## 安装

| 系统 | 安装包 | 安装和运行 |
| --- | --- | --- |
| macOS 13 及以上，Intel 和 Apple 芯片 | `ScreenMesh-macOS-Universal.dmg` | 打开 DMG，将 ScreenMesh 拖入「应用程序」。请留意发布说明中的签名与公证状态。 |
| Windows 10/11 x64 | `ScreenMesh-Windows-x64-Setup.exe` | 按当前用户安装。需要系统的 OpenSSH 客户端和 [WebView2 运行时](https://developer.microsoft.com/microsoft-edge/webview2/)。安装包未签名。 |

[0.5.0-rc.2](https://github.com/vibecodingworks/screenmesh/releases/tag/v0.5.0-rc.2) 提供 macOS 通用版和 Windows x64 安装包。升级或卸载前请完全退出旧版。对于常驻后台的版本，请在 Mac 菜单栏或 Windows 系统托盘中选择「退出 ScreenMesh」。

**macOS 预览版使用临时签名。** 0.5.0-rc.1 和 0.5.0-rc.2 均未经 Apple 公证，首次打开时 macOS 可能提示无法验证开发者。请保留系统默认的 Gatekeeper 和下载隔离设置。

Mac 使用 AppKit 和 WKWebView，Windows 使用 WebView2。两端加载同一份界面，使用 Go 引擎。Linux 中转程序随应用提供，在首次连接时通过 SSH 自动上传。无需安装常驻服务或向公网开放 3389、5900。

## 快速开始

1. 在每台电脑上填写指向同一 Linux 账户的 SSH 别名（如 `home`）或地址（如 `user@relay.example.com`）。**无需输入 `ssh` 前缀**。自定义端口写成 `user@relay.example.com:2222`。也可以粘贴 `ssh home` 或 `ssh -p 2222 user@relay.example.com`，点击连接时会自动整理为地址。默认读取系统 SSH 配置，也可在右上角的「设置」中选择本机私钥。首次连接需核对主机指纹。
2. 在被控电脑上开启系统服务，并在 ScreenMesh 中打开「允许本机被控」。新安装默认只作主控。被控 Mac 在「系统设置 → 通用 → 共享」开启屏幕共享。被控 Windows 在「设置 → 系统 → 远程桌面」开启服务，允许登录用户，保留网络级别身份验证。Windows 家庭版只可作主控，详见 [Microsoft 系统要求](https://learn.microsoft.com/en-us/windows-server/remote/remote-desktop-services/remotepc/remote-desktop-allow-access)。
3. 两端点「连接」，等待几秒。关闭被控的设备仍会显示，连接按钮置灰。刚修改共享设置时在被控端点击刷新。建议两端都升级到 0.5.0，旧 Mac 客户端无法发起 RDP。
4. 点设备旁的「连接 RDP」或「远程控制」，按提示使用被控电脑的凭据登录。结束时先关闭远程桌面窗口，再点「停止转发」。在 Windows 内置查看器中可直接点「结束控制」。

| 主控端 | 被控端 | 打开的客户端 | 转发 |
| --- | --- | --- | --- |
| Mac | Windows | [微软 Windows App](https://apps.apple.com/app/id1295203466)，需单独安装 | RDP，TCP 3389 经 SSH |
| Windows | Windows | 系统自带的 [mstsc](https://learn.microsoft.com/en-us/windows-server/administration/windows-commands/mstsc) | RDP，TCP 3389 经 SSH |
| Mac | Mac | macOS「屏幕共享」 | 标准（自动）或苹果高性能 |
| Windows | Mac | 内置 noVNC 查看器，连接 Mac 系统屏幕共享 | RFB，TCP 5900 经 SSH |

- Windows 目标只接收 RDP。当前仅支持默认 TCP 3389，未转发 RDP 的 UDP 通道。RDP 是系统登录会话，可能锁定被控电脑本地屏幕。连接地址是临时回环端口，证书名称可能与地址不同。先独立核实目标身份和证书。ScreenMesh 不会替你跳过证书检查。
- 在 Windows 连接 Mac 时，按弹窗指定的认证方式登录。若仅提示 VNC 密码，使用独立的 VNC 专用密码，切勿输入 Mac 登录密码。请阅读 [Apple 关于第三方 VNC 的说明](https://support.apple.com/zh-cn/guide/remote-desktop/apde0dd523e/mac)。应用不会修改系统共享权限。
- 机器各自连接 SSH 中转机，所有设备保持在线才可使用。不同 Linux 账户之间隔离。同一账户的使用者能够运行该账户下的命令和接触转发的数据，只应与可信设备共用。桌面连接仍需通过被控系统的认证。退出 ScreenMesh 会断开该机的转发。
- Windows 版的 UI 和内置查看器使用随机回环端口及每次启动生成的随机路径。桌面凭据在查看器中仅用于本次认证。

## 后台运行和断线重连

ScreenMesh 常驻 Mac 菜单栏或 Windows 系统托盘，隐藏 Dock 或任务栏图标。**点窗口关闭按钮只收起主窗口**，设备发现、SSH 隧道和已有转发会继续运行。

- **Mac** 点击菜单栏的双窗口图标，选择「显示主窗口」或「退出 ScreenMesh」。
- **Windows** 左键点击托盘图标显示窗口，右键打开菜单。若系统托盘不可用，应用保留普通窗口和任务栏图标，此时关闭窗口会退出。
- 再次从「应用程序」或开始菜单打开 ScreenMesh 也能找回主窗口。要结束连接，可以在主窗口点「断开」，或从菜单退出应用。

Mac 和 Windows 都在右上角的「设置」中提供两个独立的开关，默认关闭。

- **开机自启** 在当前用户登录系统后在后台启动 ScreenMesh。若系统还需要批准，请按界面提示打开系统设置。待批准的启动项也可以移除。
- **启动时自动连接中转机** 在成功连接过一次后可开启。每次启动应用时使用上次成功的 SSH 地址和密钥配置，按需提示登录。应用不保存密码。该选项不会改变「允许本机被控」，也不会自动打开远程桌面。

SSH 隧道在线时会定期发送心跳并刷新设备列表。网络中断后，应用会依次等待 3、6、12、24 秒再重试，之后每次等待 30 秒，直至恢复或点击「取消重连」。开机自动连接遇到网络尚未就绪也会重试。手动首次 SSH 连接失败会直接提示。

后台重试不会反复弹出密码框。若需要重新输入密码、解锁密钥或核对指纹，请检查提示后手动连接。重连成功后设备列表会自动恢复，之前的远程桌面需要在列表中重新打开。主动断开或退出应用会停止重试。

## 检查更新

ScreenMesh 启动时会检查一次 [GitHub Releases](https://github.com/vibecodingworks/screenmesh/releases)，之后每 24 小时检查一次。也可在「设置」底部点击「检查更新」。发现新版后，主窗口版本号旁和菜单栏或托盘菜单会出现入口，点击后在浏览器中查看发布说明和安装包。应用不会自动下载安装，也不会因为检查失败中断 SSH。

正式版和本地测试版只提示新的正式版。预览版还会提示后续预览。更新检查无需登录 GitHub，SSH 地址、密钥和设备列表均不会用于更新请求。

## Mac 之间的屏幕共享

| 模式 | 使用场景 | 网络与权限 |
| --- | --- | --- |
| 标准（自动） | Intel 或 Apple 芯片的 Mac，在系统里选「标准」 | 无需管理员授权。优先用 WireGuard 加密隧道，自动选择 UDP 或 SSH 备用通道。旧版对端不支持该隧道时直接用 SSH 转发 TCP |
| 苹果高性能（实验性） | 双方使用支持的 Apple 芯片 Mac，在系统里选「高性能」 | 双方授权临时网卡。先验证虚拟地址、路由以及远端 RFB 握手，再打开系统屏幕共享 |

「标准（自动）」合并了原来的「兼容转发」和「标准 · UDP」。双方使用 ScreenMesh 0.4 或更新版本时，UDP 受限会自动改由 SSH 承载加密流量，UDP 恢复后会切回。遇到兼容问题，可在主控 Mac 的「设置」中打开「标准模式仅用 SSH 转发」，直接用 SSH 转发 TCP。此开关只在本次运行期间有效。

苹果高性能需要两端都升级至 0.4.1 或更新版本，可在窗口标题旁核对。主控端选择「苹果高性能 · 实验性」后，在系统屏幕共享里选择「高性能」。先用单台虚拟显示器试连。两端均需使用 Apple 芯片及 macOS 14 或更高版本，能双向传输 UDP 5900–5902。Apple 建议单台 4K 显示器使用 75 Mbps 带宽，且网络需保持低延迟，详见 [Apple 高性能屏幕共享要求](https://support.apple.com/zh-cn/guide/remote-desktop/apdf8e09f5a9/mac)。

### 临时网卡与授权

首次发起高性能连接时，两台 Mac 分别通过系统弹窗授权 ScreenMeshEngine 创建临时网卡。每次停止转发都会关闭本次网卡。两端保持原有中转连接且控制方向不变时，可在停止后 10 分钟内复用本机的辅助进程。ScreenMesh 不保存管理员密码，不安装常驻服务。

点击「结束授权」可立即关闭本机空闲的辅助进程。空闲超时、断开中转机、退出应用或切换高性能控制方向也会结束原授权。使用「标准（自动）」无需授权临时网卡。

### 连接排查

- 屏幕共享服务在线只说明 Mac 返回了 RFB 握手。系统仍会验证被控 Mac 的登录账户及远程访问权限。
- 当系统显示「屏幕共享」由「远程管理」接管时，请在被控 Mac 上确认该账户已获「观察」和「控制」权限。也可以在确认不再需要远程管理后改用系统屏幕共享。两种系统服务不能同时开启。参考 [Apple 的权限说明](https://support.apple.com/zh-cn/guide/remote-desktop/apd84ce53cb/mac) 和 [共享设置](https://support.apple.com/zh-cn/guide/mac-help/mh11848/mac)。
- 如果显示与 127.0.0.1 的连接失败，检查被控账户和共享权限，再点「停止转发」重新发起连接。本地端口只接受本机连接。旧登录框尚未关闭时，0.4 允许同一设备在当前会话中重试。
- 高性能重连时，请从设备列表重新点击「远程控制」。0.4.1 每次连接会轮换地址，避免旧会话的流量干扰新连接。请勿从系统的最近连接记录打开旧的虚拟地址。
- 任意一端显示「SSH 备用」时，公网 UDP 没有全程建立。高性能模式会限制 SSH 中等待确认的数据量，拥塞时可能丢帧。若操作延迟明显，先用单屏并降低实际分辨率。HiDPI 的「看起来像 1920 × 1080」仍可能传输 4K 画面。

## 系统要求

- Mac 运行 macOS 13 或更高版本。
- 中转机运行 Linux，支持 x86_64 或 ARM64。账户可通过 SSH 执行命令、写入并运行用户缓存中的程序。系统需要 `sh`、`gzip` 和 `sha256sum` 等常用工具。
- 仅通过 SSH 转发 TCP 时，SSH 加密在中转机终止，请使用可信服务器。WireGuard 隧道即使使用 SSH 备用通道也会保留两端之间的加密。中转机会尝试使用 UDP 65526，端口已占用时会选择临时端口。
- 苹果高性能模式在 `10.239.85.0/24` 中选择一对临时点对点地址。若与现有网络冲突，请使用标准模式。

中转程序缓存于 Linux 用户的 `~/.cache/screenmesh-v3/`，随 SSH 会话启动和退出。全部设备下线后可以清理这个目录。

## 构建

在 Mac 上安装 Apple 命令行工具、支持 Intel 和 Apple 芯片的 macOS SDK，以及 Go 1.27.3 工具链。构建 Windows 安装包另需 Node.js 22、npm、Python 3 和 NSIS（`brew install makensis`）。

```sh
git clone https://github.com/vibecodingworks/screenmesh.git
cd screenmesh
./build.sh
./scripts/package-dmg.sh
./scripts/package-windows.sh
```

构建脚本将两个架构的 Linux 程序打包进应用。以上命令生成的 `dist/ScreenMesh.app` 和 `dist/ScreenMesh-macOS-Universal-adhoc.dmg` 仅供本地测试，使用临时签名。中间文件位于 `.build/`。

## 发布

发布 macOS 安装包前，先按 [macOS 签名与公证](docs/macos-release.md) 配置凭据并完成试打包。仓库尚未配置任何 Apple 凭据时，预发布标签仅发布 Windows 安装包及校验文件，正式版仍要求完成公证。在包含新工作流的提交上推送新标签，例如

```sh
git tag v0.5.0
git push origin v0.5.0
```

[GitHub Actions](https://github.com/vibecodingworks/screenmesh/actions/workflows/release.yml) 会从标签读取版本号，运行 Go 测试，为引擎、应用和 DMG 签名，提交公证并将票据附到 DMG。挂载后会验证双架构、签名和 Gatekeeper 评估结果。同一流程会打包 Windows x64 安装程序，测试共享界面，并在 Windows 上检查安装、窗口启动和卸载。全部通过后，工作流会核对最终文件的 SHA-256，创建 GitHub Release，附上两端安装包及校验文件。

支持 `v0.5.0` 和 `0.5.0` 格式。带后缀的标签（如 `v0.5.0-rc.1`）会发布为预发布版，保留现有稳定版下载链接。请为每次发布使用新标签。

在 Actions 页选择 **Run workflow** 可试打包。默认使用临时签名，勾选 `notarize` 会真实签名并提交 Apple 公证。两种手动运行都只保存 7 天构建产物，不创建 Release。

## 测试

本地测试包含协议分流、地址解析、虚拟网络端口限制和回环网络上的 UDP 转发。打包 Windows 版本后可在 Mac 上使用 Chromium 测试两端共用界面、WebSocket 来源限制和模拟 Mac 登录框。

```sh
(cd engine && GOTOOLCHAIN=go1.27.3 go test -race -count=1 -v .)
(cd ui && SCREENMESH_CHROME="/Applications/Google Chrome.app/Contents/MacOS/Google Chrome" GOTOOLCHAIN=go1.27.3 go test -race -count=1 -v .)
```

以下集成测试从仓库根目录启动，需要先构建应用。将 `homelab` 替换为你的 SSH 别名。设备发现测试还要求本机已开启屏幕共享，它会读取 RFB 握手，不会登录桌面。

```sh
export SCREENMESH_SSH=homelab
app="$PWD/dist/ScreenMesh.app/Contents"
python3 test_discovery.py "$app/Helpers/ScreenMeshEngine" "$SCREENMESH_SSH"
export SCREENMESH_AGENTS="$app/Resources"
(cd engine && GOTOOLCHAIN=go1.27.3 go test -race -run ViaSSH -count=1 -v -timeout=120s .)
```

`TestDiscoveryMatrixViaSSH` 使用真实中转和模拟设备身份，检查互相发现、错误协议拒绝和双向收发。`TestRDPProxyViaSSH` 使用本机回环 3389 的临时回显服务检查代理。端口占用时跳过。测试未登录实际的 Windows 桌面。

若要明确验证公网 UDP，可对 TestViaSSH 设置 SCREENMESH_DIRECT=1，要求两个端点实际通过 UDP 传输，且 SSH 上没有业务载荷。可单独设置 SCREENMESH_FALLBACK=1 强制备用通道。公网测试对丢包敏感，单个数据报丢失就会报告超时。

如需验证临时网络接口，请确保本机屏幕共享能返回 RFB 握手。执行以下命令并在系统弹窗中授权。测试将连续建立两次连接，每次通过新建的真实虚拟网卡和隔离网络栈验证握手与三个 UDP 端口，同时检查第二次是否复用授权。无需登录桌面。

```sh
export SCREENMESH_HELPER="$app/Helpers/ScreenMeshEngine"
(cd engine && GOTOOLCHAIN=go1.27.3 go test -run TestInterface -count=1 -v -timeout=180s .)
```

第三方组件的许可说明见 [NOTICE.txt](NOTICE.txt)。Windows 安装包的 `Resources/NOTICE.txt` 还包含 WebView2、noVNC 和相关依赖的许可及源码链接。
