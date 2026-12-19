# SignPath Foundation 免费代码签名

本项目使用 [SignPath Foundation](https://signpath.org/) 为 Windows 客户端提供免费的可信 Authenticode 签名，消除“无签名 / 未知发布者”提示。

## 申请（项目所有者操作一次）

1. 打开 https://signpath.org/apply ，用项目仓库信息申请：
   - 仓库：`https://github.com/gitMyCodeForMe/finders-feast`
   - 许可证：MIT
   - 说明项目是开源 Windows 客户端，构建由 GitHub Actions 完成
2. 审核通过后登录 SignPath，完成：
   - 在 Organization 中添加 GitHub.com Trusted Build System，并关联到 Project
   - 安装 SignPath GitHub App 并授权本仓库（用于校验构建来源）
   - 创建/确认 signing policy（默认可用 `release-signing`）
   - 创建 Artifact Configuration，slug 建议 `finder-feast-exe`，内容粘贴 `signpath/artifact-configuration.xml`

## 配置 GitHub（项目所有者操作一次）

在仓库 Settings → Secrets and variables → Actions 中设置：

| 类型 | 名称 | 值 |
|---|---|---|
| Secret | `SIGNPATH_API_TOKEN` | SignPath 后台生成的 API Token |
| Variable | `SIGNPATH_ORGANIZATION_ID` | SignPath Organization ID |
| Variable | `SIGNPATH_PROJECT_SLUG` | SignPath Project slug |
| Variable | `SIGNPATH_SIGNING_POLICY_SLUG` | 可选，默认 `release-signing` |
| Variable | `SIGNPATH_ARTIFACT_CONFIGURATION_SLUG` | 可选，默认 `finder-feast-exe` |

## 触发签名构建

- 在 GitHub Actions 页面手动运行 `Build Windows client (signed via SignPath Foundation)`，或推送 `v*` tag 触发。
- 流程：GitHub 托管 runner 用 Go + zig 交叉编译 `FinderFeast.exe` → 上传未签名 artifact → 提交 SignPath 签名请求 → 下载签名后的 `FinderFeast.exe` 到 `FinderFeast-signed` artifact。
- 下载 signed artifact 后，把签名后的 exe 上传到服务器 `releases/` 并更新 `version.json`（sha256 同步更新）。

## 说明

- Windows 上“已签名”需要 SignPath 申请审核通过、且完成上面的 Secrets/Variables 配置后才会生效；仅添加工作流还不会自动获得证书。
- 签名后的客户端仍会读取专属推广码占位符 `REF-________`（服务端按等长字节替换），构建流程已保留。
