# macOS 签名与公证

0.5.0-rc.1 和 0.5.0-rc.2 的应用和引擎使用临时签名，DMG 未签名，也没有公证票据。RC.2 的 Mac 安装包来自[同一标签提交的试构建](https://github.com/vibecodingworks/screenmesh/actions/runs/50243477624)，经验证后手动补发。`codesign --verify --deep --strict` 能验证包内文件的完整性，临时签名也能通过这项检查。正式发布时还需要验证开发者身份、Apple 公证结果和 Gatekeeper 的评估结果。

## 配置 GitHub Actions

需要有效的 Apple Developer Program 团队资格。在「钥匙串访问」的「我的证书」中找到 **Developer ID Application**，确认展开后有对应私钥。将证书连同私钥导出为带密码的 `.p12` 文件。Apple Development、Developer ID Installer 和单独的 `.cer` 文件都不能用于此流程。

在仓库 **Settings → Secrets and variables → Actions** 配置以下 Secrets。仅允许可信维护者修改发布工作流和推送发布标签。不要把凭据写入代码、日志或聊天。

| Secret | 内容 |
| --- | --- |
| `MACOS_CERTIFICATE_BASE64` | 上述 `.p12` 文件的 Base64 编码 |
| `MACOS_CERTIFICATE_PASSWORD` | 导出 `.p12` 时设置的密码 |
| `APPLE_TEAM_ID` | 对应证书的 10 位开发者团队 ID |
| `APPLE_ID` | 有权为该团队提交公证的 Apple 账户邮箱 |
| `APPLE_APP_SPECIFIC_PASSWORD` | 在 [Apple 账户](https://account.apple.com/)「登录与安全」中生成的 App 专用密码，切勿使用账户登录密码 |

在仓库根目录也可以用 GitHub CLI 配置证书，其他四项通过 `gh secret set 名称` 交互输入。将证书保存在仓库之外。

```sh
base64 -i "$HOME/Keys/DeveloperID.p12" | gh secret set MACOS_CERTIFICATE_BASE64
```

签名步骤在 GitHub 托管的 macOS 运行器上创建临时钥匙串，导入证书并保存公证凭据。脚本退出时清理临时文件和钥匙串。只有签名步骤接收上述 Secrets。

## 试打包与发布

1. 将包含修复的工作流合入默认分支。在 Actions 的 **ScreenMesh desktop installers → Run workflow** 中选择可信的修复提交所在分支，填入预览版本号并勾选 `notarize`。这会向 Apple 提交 DMG，不创建 Release。不勾选时只生成临时签名测试包。
2. 从构建产物下载 DMG 和同名校验文件，按下文验收。确认通过后，在同一提交上推送新标签，例如 `v0.5.0-rc.3`。标签构建会重新签名、公证和验证。已发布的标签请勿复用。
3. 标签发布会校验签名步骤输出的 SHA-256，确保上传的是附票后验证过的 DMG。凭据配置不完整、签名失败、公证未获 `Accepted`、附票失败或 Gatekeeper 拒绝时，整个发布都会停止。请勿手动上传测试包。

仓库尚未配置上述任何 Apple 凭据时，预发布标签只会自动发布 Windows 安装包和校验文件，正式版标签会构建失败。工作流只会向 GitHub Release 上传通过签名与公证验证的 DMG。

## 在 Mac 上单独签名

本机钥匙串已安装证书和私钥时可以直接制作正式 DMG，无需导出 `.p12`。用 `security find-identity -v -p codesigning` 确认该团队有一个有效的 Developer ID Application 身份。确保 `xcrun --find notarytool` 和 `xcrun --find stapler` 都能找到工具。首次运行时按提示输入 Apple 账户、团队 ID 和 App 专用密码。

```sh
xcrun notarytool store-credentials screenmesh
export APPLE_TEAM_ID=ABCDEFGHIJ  # 换成自己的团队 ID
export NOTARY_PROFILE=screenmesh
./build.sh
./scripts/test-macos-signing.sh
./scripts/package-dmg.sh --release
```

本机构建使用 `ui/Info.plist` 中的版本。脚本先为镜像内的引擎和应用依次签名，启用 Hardened Runtime 并附安全时间戳，再为压缩后的 DMG 签名。按 [Apple 的打包说明](https://developer.apple.com/documentation/xcode/packaging-mac-software-for-distribution)，只提交最外层 DMG，获批后将票据附到 DMG。独立的 `dist/ScreenMesh.app` 保留临时签名，验收时请检查镜像里的应用。

公证等待上限为 30 分钟。提交失败时可用日志中的提交 ID 运行 `xcrun notarytool log 提交ID --keychain-profile screenmesh`。超时后 Apple 可能仍在处理，可先用 `notarytool info` 查询。CI 的临时钥匙串已删除时，需使用同一团队的本地凭据。

## 验收最终安装包

在包含 DMG 和校验文件的目录运行以下命令。挂载点使用新建的临时目录，避免误检其他已挂载版本。

```sh
(
  set -e
  dmg=ScreenMesh-macOS-Universal.dmg
  shasum -a 256 -c "$dmg.sha256"
  codesign --verify --strict --verbose=2 "$dmg"
  xcrun stapler validate "$dmg"
  spctl --assess --type open --context context:primary-signature -vv "$dmg"
  mountpoint=$(mktemp -d)
  hdiutil attach -readonly -nobrowse -mountpoint "$mountpoint" "$dmg"
  trap 'hdiutil detach "$mountpoint" && rmdir "$mountpoint"' EXIT
  codesign --verify --deep --strict --verbose=2 "$mountpoint/ScreenMesh.app"
  spctl --assess --type execute -vv "$mountpoint/ScreenMesh.app"
)
```

最后在未安装过 ScreenMesh 的 Mac 上，用浏览器下载发布包，正常拖入「应用程序」并首次启动。确认没有「Apple 无法验证」的拦截。保留系统默认的 Gatekeeper 和下载隔离设置。参考 [Apple 公证说明](https://developer.apple.com/documentation/security/notarizing-macos-software-before-distribution)。
