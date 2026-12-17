# 饥荒寻宝盛宴活动助手 · 客户端（售卖版）

Windows 单 exe 成品。用户只看到一件事：**点了按钮，标签一个个由红变绿。**

## 成品形态

```
┌──────────────────────────────────────────────┐
│                                              │
│         （官方活动页，WebView2 内嵌）          │
│                                              │
│                            ┌───────────────┐ │
│                            │ 🦌 寻宝盛宴    │ │
│                            │ ●沙滩木箱  ●浆果│ │
│                            │ ●高鸟蛋   ●兔子 │ │
│                            │ ●姜饼屋  ●金矿脉│ │
│                            │  ……            │ │
│                            │ 免费额度：4 题  │ │
│                            │ [ 开始自动 ]    │ │
│                            └───────────────┘ │
└──────────────────────────────────────────────┘
```

- 窗口打开就是官方页面，用户在窗口里走 Steam 登录（= 内置浏览器）
- 登录后自动拉配方包，HUD 按配方顺序生成标签
- 配色：**绿=已完成 / 蓝=进行中 / 红=待做 / 灰=未解锁**
- 免费用完 4 题 → HUD 里弹二维码

## 构建

```bash
# Windows（需 CGO + MSVC 或 mingw）
go build -ldflags "-s -w -H windowsgui" -o FinderFeast.exe

# 体积：约 10~12MB，单文件；WebView2 用系统自带的，不打进 exe
```

依赖只有一个：`github.com/webview/webview_go`。

## 运行

```bash
FinderFeast.exe -pack https://你的服务器/recipes.core.json
```

不传 `-pack` 时读同目录的 `recipes.core.json`。

## 代码结构

| 文件 | 职责 |
|---|---|
| `main.go` | 窗口、登录检测、配方加载、额度、HUD 桥接 |
| `ui/hud.js` | 浮层面板（标签、按钮、付费弹窗） |
| `ui/engine.js` | 执行引擎（与 `../js/engine.js` 同源，加了宿主回调节点） |
| `ui/preview.html` | 假数据的静态预览，直接双击可看样式 |

## 桥接接口（页面 → Go）

`window.hudHost` 上，Go 用 `w.Bind("hudHost", host)` 暴露：

| 方法 | 时机 |
|---|---|
| `OnReady(url)` | 活动页加载完成（= 登录成功回到活动页） |
| `OnHint(key)` | 每 2.5s 上报当前题（`HintKey`） |
| `OnRiddle(key,status)` | 单题结束（`done` / `fail`） |
| `OnLog(msg)` | 引擎日志 |
| `StartAuto()` / `Paid()` | HUD 按钮 |

## 还没接的部分（M2）

1. **额度与付费必须在服务端**。现在 `state.json` 里的 4 次是本地计数，改个文件就破了，只用于开发联调。
2. 支付流程接口（客户端已在 `askPay()` 里留好位置）：
   ```
   POST {license}/api/pay/create  -> { orderId, qrDataUrl }
   GET  {license}/api/pay/status?orderId=xx -> { paid: true, quota: 999 }
   ```
3. 配方包应带 ed25519 签名，客户端内置公钥校验（防换包）。
4. `Paid()` 现在直接本地解锁，上线前改成"服务端确认后才解锁"。
