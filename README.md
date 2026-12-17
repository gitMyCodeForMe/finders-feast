# 饥荒寻宝盛宴活动助手（Finder's Feast 自动领取）
## 下载

> 客户端启动时会自动检查 `https://zhforweb.work/ff/version.json`，有新版本自动下载并替换重启（sha256 校验）。


- 最新版（Windows）：[Releases](https://github.com/gitMyCodeForMe/finders-feast/releases)
- 直接下载：[FinderFeast-v1.0.2-win64.exe](https://github.com/gitMyCodeForMe/finders-feast/releases/download/v1.0.2/FinderFeast-v1.0.2-win64.exe)


> 代码已开源：[github.com/gitMyCodeForMe/finders-feast](https://github.com/gitMyCodeForMe/finders-feast)
>
> 完整配方包（JSON）为付费内容，**不在本仓库内**。

针对 `https://findersfeast.klei.com/` 的活动自动化：登录后自动拉配方、逐题完成，界面只显示"哪些绿了"。

```
product/     客户端（Windows 单 exe，WebView2 + 浮层 HUD）
server/      授权服务（配方分包 + 订单 + 微信支付）
packs/       sample.json = 前 4 题（免费）；完整包在服务端
js/          浏览器引擎（调试用，与客户端内嵌的是同一份）
client/      命令行客户端（开发 / 排障用）
```

## 它怎么工作

活动页是服务端状态机：`POST /State` 取状态、`POST /Clickamajob {Page,PanelID,X,Y}` 点击（X/Y 是面板百分比）。当前谜题在 `State.JS` 的 `HintKey` 里。

客户端把官方页面装进 WebView2，用户在里面正常登录 Steam，再往页面注入引擎按配方点击——所以**不需要单独处理 Cookie**。

## 商业模式

| 层 | 做法 |
|---|---|
| 免费 | 前 4 题（服务端 `freeKeys` 名单） |
| 付费 | 微信 Native 扫码（2.9 元）→ 回调 / 人工确认 → 发 license |
| 配方 | **服务端裁剪后下发**：未付费的客户端根本拿不到后面的题 |
| 防盗 | license = HMAC(device + 期限)；完整配方包只存在于服务器 |

## 构建

```bash
# 客户端（Windows，需 CGO + MSVC / mingw）
cd product && go build -ldflags "-s -w -H windowsgui" -o FinderFeast.exe

# 服务端（Linux）
cd server && GOOS=linux GOARCH=amd64 go build -ldflags "-s -w" -o ff-server
```

## 服务端部署

```bash
install -m755 ff-server /root/ff/ff-server
install -m600 config.example.json /etc/ff/config.json   # 填自己的密钥
cp packs/recipes.core.json /root/ff/pack.json           # 完整包，不进仓库

systemctl enable ff --now

# 反代：把 /ff 指到 127.0.0.1:8790，见 server/deploy/patch_ff.py
```

接口：

```
GET  /pack?license=...            取配方（未付费只给免费题）
POST /api/pay/create?device=...   下单 -> { order, amount, mode, qr|codeUrl }
GET  /api/pay/status?order=...    查询 -> { status, license? }
POST /wxpay/notify                微信回调（自动模式）
GET  /admin/orders?key=...        待确认订单（人工模式）
POST /admin/confirm?key=&order=   人工确认到账
```

## 已知限制

- 微信**自动**下单需要：商户 API 私钥 + 证书序列号（以 `apiclient_cert.pem` 里为准，别抄错）+ 绑定的 appid。缺任一项退化为"人工确认"模式
- 反代层的 `express.json()` 会吃掉 POST body：`/ff` 已加入白名单（`server/deploy/patch_ff_body.py`），下单接口同时兼容 `?device=`、`X-Device`
- 未配置 `platformCert` 时回调只校验"能否用 APIv3 密钥解出明文"（伪造需要拿到 APIv3 密钥）；建议补上平台证书做签名校验
- 活动规则每天变，出新题只更新服务端 `pack.json`，客户端不用发版

## License

MIT（见 LICENSE）。完整配方包不属于开源范围。
