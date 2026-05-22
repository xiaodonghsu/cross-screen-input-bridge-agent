# InputBridge PC Agent

InputBridge PC 端负责启动 WebSocket 服务，将连接地址显示为二维码，并把手机端发送的文本模拟键盘输入到当前 PC 光标处。

## 运行

```powershell
go run .
```

默认地址：

```text
ws://<局域网IP>:12345/inputbridge
```

如果电脑存在多个局域网 IPv4 地址，启动时会列出选项，选择二维码里使用的 IP。服务本身仍默认监听全部网卡。

启动后会同时开启 UDP 发现服务，默认与 WebSocket 使用相同端口：

```text
udp://0.0.0.0:12345
```

小程序向该端口发送任意 UDP 发现包后，PC 端会立即回包：

```json
{"ip":"192.168.3.1","wsPort":12345,"path":"inputbridge","deviceName":"PC-NAME"}
```

回包由标准 JSON UTF-8 编码生成，不包含 BOM。

可配置端口和 path：

```powershell
go run . -port 23456 -path input
```

UDP 发现端口可单独配置：

```powershell
go run . -port 23456 -discovery-port 12345
```

也可以直接指定监听 IP，此时不会再弹出选择：

```powershell
go run . -host 192.168.3.1
```

使用随机可用端口：

```powershell
go run . -port 0
```

默认关闭详细调试日志。开启后会输出握手请求、客户端地址、消息类型、消息长度、关闭码和 ACK 写回结果：

```powershell
go run . -debug
```

## WebSocket 消息格式

客户端与 PC 端的 WebSocket 消息统一使用 JSON：

```json
{
  "type": "text",
  "content": "你好 InputBridge"
}
```

`type=text` 时，`content` 必须是字符串，PC 端会通过 Windows `SendInput` 输入到当前光标所在位置。

`type=key` 时，`content` 可以是单个按键：

```json
{
  "type": "key",
  "content": "enter"
}
```

也可以是组合键：

```json
{
  "type": "key",
  "content": ["ctrl", "enter"]
}
```

常用按键包括：`enter`、`backspace`、`tab`、`esc`、`space`、`delete`、`left`、`right`、`up`、`down`、`home`、`end`、`pageup`、`pagedown`、`ctrl`、`shift`、`alt`、`win`、`a-z`、`0-9`、`f1-f12`。
